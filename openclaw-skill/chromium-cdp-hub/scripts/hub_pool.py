#!/usr/bin/env python3
"""OpenClaw helper CLI for Chromium Sync Hub (single-user & multi-tenant SaaS).

Supports dual-mode CDP routing:
  - Mode 1 (gateway): Connect to a single unified endpoint (/cdp/gateway/ws or /mcp);
    Hub performs routing, pre-connect probing, circuit breaking, stickiness, and failover.
  - Mode 2 (self-pick): Observable client-side selection with 5 strategies
    (random, round_robin, weighted_round_robin, least_connections, health_first)
    plus the 3 mandatory safeguards: pre-connect probe, 3-state circuit breaker,
    and session stickiness.
"""

import argparse
import json
import os
import random
import ssl
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple


STATE_FILE = Path(os.environ.get("CHROMIUM_HUB_ROUTER_STATE", "/tmp/.chromium_hub_router_state.json"))
CIRCUIT_FAIL_THRESHOLD = int(os.environ.get("CHROMIUM_HUB_FAIL_THRESHOLD", "3"))
CIRCUIT_COOLDOWN_SEC = int(os.environ.get("CHROMIUM_HUB_COOLDOWN_SEC", "30"))
STICKY_TTL_SEC = int(os.environ.get("CHROMIUM_HUB_STICKY_TTL_SEC", "1800"))
PROBE_TIMEOUT_SEC = float(os.environ.get("CHROMIUM_HUB_PROBE_TIMEOUT_SEC", "3"))

STRATEGIES = [
    "random",
    "round_robin",
    "weighted_round_robin",
    "least_connections",
    "health_first",
]


def _normalize_strategy(raw: str) -> str:
    s = (raw or "health_first").strip().lower().replace("-", "_")
    if s in STRATEGIES:
        return s
    return "health_first"


def _get_env_config() -> Dict[str, Any]:
    hub_url = (os.environ.get("CHROMIUM_HUB_URL") or "").strip().rstrip("/")
    api_key = (os.environ.get("CHROMIUM_HUB_API_KEY") or "").strip()
    insecure = (os.environ.get("CHROMIUM_HUB_INSECURE") or "").strip().lower() in {"1", "true", "yes"}
    if not hub_url:
        raise SystemExit("Missing env CHROMIUM_HUB_URL (e.g. https://hub.example.com)")
    if not api_key:
        raise SystemExit("Missing env CHROMIUM_HUB_API_KEY")
    return {"hub_url": hub_url, "api_key": api_key, "insecure": insecure}


def _ssl_context(insecure: bool) -> Optional[ssl.SSLContext]:
    if not insecure:
        return None
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    return ctx


def _load_state() -> Dict[str, Any]:
    if STATE_FILE.exists():
        try:
            data = json.loads(STATE_FILE.read_text(encoding="utf-8"))
            if isinstance(data, dict):
                data.setdefault("rr", {})
                data.setdefault("wrr", {})
                data.setdefault("circuits", {})
                data.setdefault("sticky", {})
                return data
        except Exception:
            pass
    return {"rr": {}, "wrr": {}, "circuits": {}, "sticky": {}}


def _save_state(state: Dict[str, Any]) -> None:
    try:
        STATE_FILE.write_text(json.dumps(state, ensure_ascii=False, indent=2), encoding="utf-8")
    except Exception:
        pass


def _circuit_state(state: Dict[str, Any], node_id: int) -> Tuple[bool, str]:
    rec = state.get("circuits", {}).get(str(node_id))
    if not rec:
        return True, "closed"
    cur = rec.get("state", "closed")
    if cur == "open":
        opened_at = float(rec.get("opened_at", 0))
        if time.time() - opened_at >= CIRCUIT_COOLDOWN_SEC:
            rec["state"] = "half_open"
            return True, "half_open"
        return False, "open"
    return True, cur


def _record_success(state: Dict[str, Any], node_id: int, latency_ms: float) -> None:
    key = str(node_id)
    rec = state.setdefault("circuits", {}).setdefault(key, {"state": "closed", "failures": 0, "ewma_ms": latency_ms})
    rec["state"] = "closed"
    rec["failures"] = 0
    rec["ewma_ms"] = round(0.7 * float(rec.get("ewma_ms", latency_ms)) + 0.3 * latency_ms, 1)
    rec["last_ok_at"] = time.time()


def _record_failure(state: Dict[str, Any], node_id: int, err: str) -> str:
    key = str(node_id)
    rec = state.setdefault("circuits", {}).setdefault(key, {"state": "closed", "failures": 0, "ewma_ms": 0})
    rec["failures"] = int(rec.get("failures", 0)) + 1
    rec["last_error"] = err[:160]
    if rec.get("state") == "half_open" or rec["failures"] >= CIRCUIT_FAIL_THRESHOLD:
        rec["state"] = "open"
        rec["opened_at"] = time.time()
    return str(rec["state"])


def _health_score(node: Dict[str, Any], state: Dict[str, Any]) -> float:
    if "health_score" in node and isinstance(node["health_score"], (int, float)):
        return float(node["health_score"])
    score = 100.0
    rec = state.get("circuits", {}).get(str(node.get("id")), {})
    if rec.get("state") == "open":
        score -= 80.0
    elif rec.get("state") == "half_open":
        score -= 25.0
    score -= float(rec.get("failures", 0)) * 12.0
    lat = float(node.get("avg_latency_ms") or rec.get("ewma_ms") or 0)
    if lat > 0:
        score -= min(30.0, lat / 40.0)
    conns = float(node.get("active_conns") or 0)
    score -= min(25.0, conns * 4.0)
    return round(max(0.0, min(100.0, score)), 1)


def _http_json(
    method: str,
    url: str,
    api_key: str,
    insecure: bool = False,
    payload: Optional[Dict[str, Any]] = None,
    headers_extra: Optional[Dict[str, str]] = None,
    timeout: float = 15,
) -> Tuple[Any, Dict[str, str]]:
    headers = {"X-API-Key": api_key, "Accept": "application/json"}
    if headers_extra:
        headers.update(headers_extra)
    data_bytes = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        data_bytes = json.dumps(payload, ensure_ascii=False).encode("utf-8")

    req = urllib.request.Request(url, data=data_bytes, headers=headers, method=method.upper())
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=_ssl_context(insecure)) as resp:
            raw = resp.read().decode("utf-8")
            resp_headers = {k.lower(): v for k, v in resp.headers.items()}
            return (json.loads(raw) if raw else {}), resp_headers
    except urllib.error.HTTPError as he:
        body = he.read().decode("utf-8", errors="replace")
        raise RuntimeError(f"HTTP {he.code} calling {url}: {body}")
    except urllib.error.URLError as ue:
        raise RuntimeError(f"Request failed calling {url}: {ue.reason}")


def fetch_nodes(cfg: Dict[str, Any], scope: str = "all", online_only: bool = True) -> List[Dict[str, Any]]:
    query = urllib.parse.urlencode({"online_only": "true" if online_only else "false", "scope": scope})
    url = f"{cfg['hub_url']}/api/v1/nodes?{query}"
    data, _ = _http_json("GET", url, cfg["api_key"], insecure=cfg["insecure"])
    return data.get("nodes", [])


def probe_node(cfg: Dict[str, Any], node: Dict[str, Any]) -> Tuple[bool, float, str]:
    base = node.get("cdp_http_base") or node.get("cdp_http") or f"{cfg['hub_url']}/cdp/{node['id']}"
    url = f"{base.rstrip('/')}/json/version"
    start = time.time()
    try:
        _http_json("GET", url, cfg["api_key"], insecure=cfg["insecure"], timeout=PROBE_TIMEOUT_SEC)
        return True, round((time.time() - start) * 1000.0, 1), ""
    except Exception as exc:
        return False, round((time.time() - start) * 1000.0, 1), str(exc)


def _node_cdp_urls(cfg: Dict[str, Any], node: Dict[str, Any]) -> Tuple[str, str]:
    ws_url = node.get("preferred_cdp_url") or node.get("cdp_ws") or f"{cfg['hub_url'].replace('http', 'ws')}/cdp/{node['id']}/ws"
    http_url = node.get("cdp_http_base") or node.get("cdp_http") or f"{cfg['hub_url']}/cdp/{node['id']}"
    return ws_url, http_url


def _order_candidates(nodes: List[Dict[str, Any]], strategy: str, scope: str, state: Dict[str, Any]) -> List[Dict[str, Any]]:
    if not nodes:
        return []
    strat = _normalize_strategy(strategy)
    if strat == "random":
        pool = list(nodes)
        random.shuffle(pool)
        return pool
    if strat == "round_robin":
        idx = int(state.setdefault("rr", {}).get(scope, 0)) % len(nodes)
        state["rr"][scope] = (idx + 1) % len(nodes)
        return nodes[idx:] + nodes[:idx]
    if strat == "weighted_round_robin":
        expanded: List[Dict[str, Any]] = []
        for n in nodes:
            w = max(1, min(10, int(n.get("weight") or 1)))
            expanded.extend([n] * w)
        idx = int(state.setdefault("wrr", {}).get(scope, 0)) % len(expanded)
        state["wrr"][scope] = (idx + 1) % len(expanded)
        ordered: List[Dict[str, Any]] = []
        seen = set()
        for item in expanded[idx:] + expanded[:idx]:
            nid = item["id"]
            if nid not in seen:
                seen.add(nid)
                ordered.append(item)
        return ordered
    if strat == "least_connections":
        return sorted(nodes, key=lambda n: (int(n.get("active_conns") or 0), -_health_score(n, state)))
    # health_first (default)
    return sorted(nodes, key=lambda n: (-_health_score(n, state), int(n.get("active_conns") or 0)))


def select_node_with_safeguards(
    cfg: Dict[str, Any],
    nodes: List[Dict[str, Any]],
    strategy: str,
    scope: str,
    session_id: str = "",
    do_probe: bool = True,
) -> Dict[str, Any]:
    if not nodes:
        raise SystemExit(f"No matching online nodes found for scope={scope}")
    strat = _normalize_strategy(strategy)
    state = _load_state()
    by_id = {int(n["id"]): n for n in nodes}

    sticky_hit = False
    failover_from = 0
    session_reset = False

    # 1. Session stickiness check (never switch nodes inside a task unless unhealthy/open)
    if session_id:
        entry = state.get("sticky", {}).get(session_id)
        if entry and time.time() - float(entry.get("ts", 0)) < STICKY_TTL_SEC:
            pinned_id = int(entry.get("node_id", 0))
            pinned = by_id.get(pinned_id)
            if pinned is not None:
                allowed, c_state = _circuit_state(state, pinned_id)
                if allowed:
                    if not do_probe:
                        sticky_hit = True
                        return {
                            "node": pinned,
                            "strategy": strat,
                            "sticky_hit": True,
                            "circuit_state": c_state,
                            "health_score": _health_score(pinned, state),
                            "failover_from": 0,
                            "session_reset": False,
                        }
                    ok, lat, err = probe_node(cfg, pinned)
                    if ok:
                        _record_success(state, pinned_id, lat)
                        entry["ts"] = time.time()
                        _save_state(state)
                        return {
                            "node": pinned,
                            "strategy": strat,
                            "sticky_hit": True,
                            "circuit_state": "closed",
                            "probe_latency_ms": lat,
                            "health_score": _health_score(pinned, state),
                            "failover_from": 0,
                            "session_reset": False,
                        }
                    _record_failure(state, pinned_id, err)
            failover_from = pinned_id
            session_reset = True

    # 2. Candidate ordering with circuit breaker filter & pre-connect probe
    ordered = _order_candidates(nodes, strat, scope, state)
    eligible = []
    skipped_open = []
    for n in ordered:
        allowed, c_state = _circuit_state(state, int(n["id"]))
        if allowed and int(n["id"]) != failover_from:
            eligible.append((n, c_state))
        else:
            skipped_open.append(int(n["id"]))

    if not eligible:
        _save_state(state)
        raise SystemExit(f"All candidate nodes unavailable or circuit-open (skipped={skipped_open})")

    last_err = ""
    for n, c_state in eligible:
        nid = int(n["id"])
        if not do_probe:
            if session_id:
                state.setdefault("sticky", {})[session_id] = {"node_id": nid, "ts": time.time()}
            _save_state(state)
            return {
                "node": n,
                "strategy": strat,
                "sticky_hit": sticky_hit,
                "circuit_state": c_state,
                "health_score": _health_score(n, state),
                "failover_from": failover_from,
                "session_reset": session_reset,
            }
        ok, lat, err = probe_node(cfg, n)
        if ok:
            _record_success(state, nid, lat)
            if session_id:
                state.setdefault("sticky", {})[session_id] = {"node_id": nid, "ts": time.time()}
            _save_state(state)
            return {
                "node": n,
                "strategy": strat,
                "sticky_hit": sticky_hit,
                "circuit_state": "closed",
                "probe_latency_ms": lat,
                "health_score": _health_score(n, state),
                "failover_from": failover_from,
                "session_reset": session_reset,
            }
        _record_failure(state, nid, err)
        last_err = f"Node#{nid}: {err}"

    _save_state(state)
    raise SystemExit(f"All candidate nodes failed pre-connect probe ({last_err})")


def normalize_playwright_cookies(raw_items: Any) -> List[Dict[str, Any]]:
    if isinstance(raw_items, dict):
        raw_items = raw_items.get("cookies", [])
    if not isinstance(raw_items, list):
        return []
    out: List[Dict[str, Any]] = []
    for c in raw_items:
        if not isinstance(c, dict):
            continue
        name = c.get("name")
        value = c.get("value")
        domain = c.get("domain")
        if not name or value is None or not domain:
            continue
        item: Dict[str, Any] = {
            "name": str(name),
            "value": str(value),
            "domain": str(domain),
            "path": str(c.get("path") or "/"),
            "secure": bool(c.get("secure", False)),
            "httpOnly": bool(c.get("httpOnly", False)),
        }
        if c.get("expires") and isinstance(c.get("expires"), (int, float)) and float(c["expires"]) > 0:
            item["expires"] = float(c["expires"])
        same_site = str(c.get("sameSite") or "").strip()
        if same_site in {"Strict", "Lax", "None"}:
            item["sameSite"] = same_site
        out.append(item)
    return out


def cmd_list(args: argparse.Namespace) -> None:
    cfg = _get_env_config()
    nodes = fetch_nodes(cfg, scope=args.scope, online_only=args.online_only)
    state = _load_state()
    summary = []
    for n in nodes:
        ws_url, http_url = _node_cdp_urls(cfg, n)
        _, c_state = _circuit_state(state, int(n["id"]))
        summary.append(
            {
                "id": n["id"],
                "name": n["name"],
                "access_role": n.get("access_role", "owner"),
                "status": n.get("status"),
                "health_score": _health_score(n, state),
                "circuit_state": n.get("circuit_state") or c_state,
                "avg_latency_ms": n.get("avg_latency_ms", 0),
                "active_conns": n.get("active_conns", 0),
                "weight": n.get("weight", 1),
                "preferred_cdp_url": ws_url,
                "cdp_http_base": http_url,
            }
        )
    print(
        json.dumps(
            {
                "total": len(summary),
                "scope": args.scope,
                "strategies": STRATEGIES,
                "gateway": {
                    "cdp_http": f"{cfg['hub_url']}/cdp/gateway",
                    "cdp_ws": f"{cfg['hub_url'].replace('http', 'ws')}/cdp/gateway/ws",
                    "mcp": f"{cfg['hub_url']}/mcp",
                    "llms_txt": f"{cfg['hub_url']}/llms.txt",
                    "openapi": f"{cfg['hub_url']}/openapi.json",
                },
                "nodes": summary,
            },
            ensure_ascii=False,
            indent=2,
        )
    )


def cmd_pick(args: argparse.Namespace) -> None:
    cfg = _get_env_config()
    strat = _normalize_strategy(args.strategy)

    # Mode 1: Unified Gateway (Hub handles routing, probing, circuit breaker, stickiness & failover)
    if args.mode == "gateway":
        q = urllib.parse.urlencode(
            {k: v for k, v in {"strategy": strat, "session_id": args.session_id, "scope": args.scope}.items() if v}
        )
        ver_url = f"{cfg['hub_url']}/cdp/gateway/json/version" + (f"?{q}" if q else "")
        data, hdrs = _http_json("GET", ver_url, cfg["api_key"], insecure=cfg["insecure"], timeout=15)
        ws_url = data.get("webSocketDebuggerUrl") or f"{cfg['hub_url'].replace('http', 'ws')}/cdp/gateway/ws"
        target_url = f"{cfg['hub_url']}/cdp/gateway" if args.url_type == "http" else ws_url
        bound = False
        if args.bind_profile:
            res = subprocess.run(
                ["openclaw", "browser", "create-profile", "--name", args.bind_profile, "--cdp-url", target_url],
                capture_output=True,
                text=True,
            )
            if res.returncode != 0:
                raise SystemExit(f"openclaw browser create-profile failed: {res.stderr.strip() or res.stdout.strip()}")
            bound = True
        print(
            json.dumps(
                {
                    "mode": "gateway",
                    "node_id": hdrs.get("x-cdp-node-id"),
                    "strategy": hdrs.get("x-cdp-strategy", strat),
                    "sticky_hit": hdrs.get("x-cdp-sticky-hit") == "true",
                    "circuit_state": hdrs.get("x-cdp-circuit-state", "closed"),
                    "failover_from": hdrs.get("x-cdp-failover-from") or None,
                    "session_reset": hdrs.get("x-cdp-session-reset") == "true",
                    "cdp_ws_url": ws_url,
                    "cdp_http_base": f"{cfg['hub_url']}/cdp/gateway",
                    "bound_profile": args.bind_profile if bound else None,
                },
                ensure_ascii=False,
                indent=2,
            )
        )
        return

    # Mode 2: Client Self-Pick with observable strategy + 3 mandatory safeguards
    nodes = fetch_nodes(cfg, scope=args.scope, online_only=True)
    picked = select_node_with_safeguards(
        cfg,
        nodes,
        strategy=strat,
        scope=args.scope,
        session_id=args.session_id,
        do_probe=not args.no_probe,
    )
    node = picked["node"]
    ws_url, http_url = _node_cdp_urls(cfg, node)
    target_url = http_url if args.url_type == "http" else ws_url

    bound = False
    if args.bind_profile:
        res = subprocess.run(
            ["openclaw", "browser", "create-profile", "--name", args.bind_profile, "--cdp-url", target_url],
            capture_output=True,
            text=True,
        )
        if res.returncode != 0:
            raise SystemExit(f"openclaw browser create-profile failed: {res.stderr.strip() or res.stdout.strip()}")
        bound = True

    print(
        json.dumps(
            {
                "mode": "self-pick",
                "node_id": node["id"],
                "name": node["name"],
                "access_role": node.get("access_role", "owner"),
                "strategy": picked["strategy"],
                "sticky_hit": picked["sticky_hit"],
                "circuit_state": picked["circuit_state"],
                "health_score": picked["health_score"],
                "probe_latency_ms": picked.get("probe_latency_ms"),
                "failover_from": picked["failover_from"] or None,
                "session_reset": picked["session_reset"],
                "cdp_ws_url": ws_url,
                "cdp_http_base": http_url,
                "bound_profile": args.bind_profile if bound else None,
            },
            ensure_ascii=False,
            indent=2,
        )
    )


def cmd_cookies(args: argparse.Namespace) -> None:
    cfg = _get_env_config()
    if args.action == "export":
        data, _ = _http_json("GET", f"{cfg['hub_url']}/api/v1/nodes/{args.node_id}/cookies", cfg["api_key"], insecure=cfg["insecure"])
        if args.out:
            Path(args.out).write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
            print(json.dumps({"status": "ok", "saved_to": args.out, "total_cookies": data.get("total_cookies", len(data.get("cookies", [])))}))
        else:
            print(json.dumps(data, ensure_ascii=False, indent=2))
    elif args.action == "import":
        raw = json.loads(Path(args.infile).read_text(encoding="utf-8"))
        cookies = raw.get("cookies", []) if isinstance(raw, dict) else raw
        res, _ = _http_json(
            "POST",
            f"{cfg['hub_url']}/api/v1/nodes/{args.node_id}/cookies",
            cfg["api_key"],
            insecure=cfg["insecure"],
            payload={"cookies": cookies},
        )
        print(json.dumps(res, ensure_ascii=False, indent=2))


def cmd_sync(_: argparse.Namespace) -> None:
    cfg = _get_env_config()
    res, _ = _http_json("POST", f"{cfg['hub_url']}/api/v1/sync", cfg["api_key"], insecure=cfg["insecure"])
    print(json.dumps(res, ensure_ascii=False, indent=2))


def cmd_crawl(args: argparse.Namespace) -> None:
    try:
        from playwright.sync_api import sync_playwright
    except ImportError as exc:
        raise SystemExit(f"Playwright is required for 'crawl' ({exc}). Install via: pip install playwright")

    cfg = _get_env_config()
    strat = _normalize_strategy(args.strategy)

    pw_cookies: List[Dict[str, Any]] = []
    if args.mode == "cookie":
        if args.cookie_file:
            raw = json.loads(Path(args.cookie_file).read_text(encoding="utf-8"))
            pw_cookies = normalize_playwright_cookies(raw)
        elif args.cookie_source_node:
            raw, _ = _http_json(
                "GET",
                f"{cfg['hub_url']}/api/v1/nodes/{args.cookie_source_node}/cookies",
                cfg["api_key"],
                insecure=cfg["insecure"],
            )
            pw_cookies = normalize_playwright_cookies(raw)
        else:
            raise SystemExit("--mode cookie requires either --cookie-file or --cookie-source-node")

    if args.router_mode == "gateway":
        q = urllib.parse.urlencode(
            {k: v for k, v in {"strategy": strat, "session_id": args.session_id, "api_key": cfg["api_key"]}.items() if v}
        )
        cdp_ws = f"{cfg['hub_url'].replace('http', 'ws')}/cdp/gateway/ws?{q}"
        with sync_playwright() as p:
            browser = p.chromium.connect_over_cdp(cdp_ws, timeout=args.timeout_ms)
            context = browser.new_context()
            try:
                if pw_cookies:
                    context.add_cookies(pw_cookies)
                page = context.new_page()
                page.goto(args.url, wait_until=args.wait_until, timeout=args.timeout_ms)
                if args.wait_ms > 0:
                    page.wait_for_timeout(args.wait_ms)
                if args.save_state:
                    Path(args.save_state).write_text(json.dumps(context.storage_state(), ensure_ascii=False, indent=2), encoding="utf-8")
                print(
                    json.dumps(
                        {
                            "status": "ok",
                            "router_mode": "gateway",
                            "strategy": strat,
                            "session_id": args.session_id or None,
                            "injected_cookies": len(pw_cookies),
                            "title": page.title(),
                            "final_url": page.url,
                            "text_excerpt": page.inner_text("body")[: args.max_chars],
                        },
                        ensure_ascii=False,
                        indent=2,
                    )
                )
                return
            finally:
                context.close()
                browser.close()

    # Mode 2: observable selection with pre-probe, circuit breaker & session stickiness
    nodes = fetch_nodes(cfg, scope=args.scope, online_only=True)
    picked = select_node_with_safeguards(
        cfg,
        nodes,
        strategy=strat,
        scope=args.scope,
        session_id=args.session_id,
        do_probe=True,
    )
    first = picked["node"]
    rest = [n for n in nodes if int(n["id"]) != int(first["id"])]
    ordered = [first] + _order_candidates(rest, strat, args.scope, _load_state())

    state = _load_state()
    last_err = None
    with sync_playwright() as p:
        for idx, node in enumerate(ordered):
            nid = int(node["id"])
            allowed, _ = _circuit_state(state, nid)
            if idx > 0 and not allowed:
                continue
            cdp_ws, _ = _node_cdp_urls(cfg, node)
            try:
                start = time.time()
                browser = p.chromium.connect_over_cdp(cdp_ws, timeout=args.timeout_ms)
                context = browser.new_context()
                try:
                    if pw_cookies:
                        context.add_cookies(pw_cookies)
                    page = context.new_page()
                    page.goto(args.url, wait_until=args.wait_until, timeout=args.timeout_ms)
                    if args.wait_ms > 0:
                        page.wait_for_timeout(args.wait_ms)
                    if args.save_state:
                        Path(args.save_state).write_text(json.dumps(context.storage_state(), ensure_ascii=False, indent=2), encoding="utf-8")
                    _record_success(state, nid, round((time.time() - start) * 1000.0, 1))
                    if args.session_id:
                        state.setdefault("sticky", {})[args.session_id] = {"node_id": nid, "ts": time.time()}
                    _save_state(state)
                    print(
                        json.dumps(
                            {
                                "status": "ok",
                                "router_mode": "self-pick",
                                "strategy": strat,
                                "sticky_hit": picked["sticky_hit"] if idx == 0 else False,
                                "failover_from": picked["failover_from"] or (first["id"] if idx > 0 else None),
                                "session_reset": picked["session_reset"] or idx > 0,
                                "node_id": node["id"],
                                "node_name": node["name"],
                                "access_role": node.get("access_role", "owner"),
                                "injected_cookies": len(pw_cookies),
                                "title": page.title(),
                                "final_url": page.url,
                                "text_excerpt": page.inner_text("body")[: args.max_chars],
                            },
                            ensure_ascii=False,
                            indent=2,
                        )
                    )
                    return
                finally:
                    context.close()
                    browser.close()
            except Exception as exc:
                _record_failure(state, nid, str(exc))
                _save_state(state)
                last_err = f"Node#{nid}: {exc}"
                continue

    raise SystemExit(f"All candidate nodes failed ({last_err})")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Chromium CDP Hub CLI for OpenClaw")
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_list = sub.add_parser("list", help="List visible nodes with health & circuit state")
    p_list.add_argument("--scope", choices=["all", "owned", "leased"], default=os.environ.get("CHROMIUM_HUB_SCOPE", "all"))
    p_list.add_argument("--online-only", action="store_true", default=True)
    p_list.add_argument("--include-offline", dest="online_only", action="store_false")
    p_list.set_defaults(func=cmd_list)

    p_pick = sub.add_parser("pick", help="Pick a node (Mode 1 gateway or Mode 2 observable self-pick)")
    p_pick.add_argument("--mode", choices=["gateway", "self-pick"], default="self-pick")
    p_pick.add_argument("--scope", choices=["all", "owned", "leased"], default=os.environ.get("CHROMIUM_HUB_SCOPE", "all"))
    p_pick.add_argument("--strategy", choices=STRATEGIES + ["round-robin"], default="health_first")
    p_pick.add_argument("--session-id", default="", help="Sticky session key to keep tasks pinned to one node")
    p_pick.add_argument("--no-probe", action="store_true", help="Skip pre-connect /json/version probe")
    p_pick.add_argument("--url-type", choices=["ws", "http"], default="ws")
    p_pick.add_argument("--bind-profile", default="", help="Optional OpenClaw browser profile name to update")
    p_pick.set_defaults(func=cmd_pick)

    p_cookies = sub.add_parser("cookies", help="Export or import cookies on an owned idle node")
    p_cookies.add_argument("action", choices=["export", "import"])
    p_cookies.add_argument("--node-id", type=int, required=True)
    p_cookies.add_argument("--out", default="", help="Output JSON path for export")
    p_cookies.add_argument("--in", dest="infile", default="", help="Input JSON path for import")
    p_cookies.set_defaults(func=cmd_cookies)

    p_sync = sub.add_parser("sync", help="Trigger Hub cookie sync policies")
    p_sync.set_defaults(func=cmd_sync)

    p_crawl = sub.add_parser("crawl", help="Run isolated anonymous or cookie-authenticated web scrape")
    p_crawl.add_argument("--url", required=True)
    p_crawl.add_argument("--mode", choices=["anon", "cookie"], default="anon")
    p_crawl.add_argument("--router-mode", choices=["gateway", "self-pick"], default="gateway")
    p_crawl.add_argument("--scope", choices=["all", "owned", "leased"], default=os.environ.get("CHROMIUM_HUB_SCOPE", "all"))
    p_crawl.add_argument("--strategy", choices=STRATEGIES + ["round-robin"], default="health_first")
    p_crawl.add_argument("--session-id", default="", help="Sticky session ID within a multi-step task")
    p_crawl.add_argument("--cookie-file", default="", help="Local cookies.json or Playwright storage_state.json")
    p_crawl.add_argument("--cookie-source-node", type=int, default=0, help="Owned idle node ID to fetch cookies from")
    p_crawl.add_argument("--save-state", default="", help="Save refreshed Playwright storage_state JSON here")
    p_crawl.add_argument("--wait-until", choices=["load", "domcontentloaded", "networkidle"], default="domcontentloaded")
    p_crawl.add_argument("--wait-ms", type=int, default=1500)
    p_crawl.add_argument("--timeout-ms", type=int, default=30000)
    p_crawl.add_argument("--max-chars", type=int, default=4000)
    p_crawl.set_defaults(func=cmd_crawl)

    return parser


def main() -> None:
    parser = build_parser()
    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
