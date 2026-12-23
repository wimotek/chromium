use crate::metrics::EdgeMetricsTracker;
use chrono::NaiveDateTime;
use futures_util::{SinkExt, StreamExt};
use serde_json::{json, Value};
use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::sync::{mpsc, Mutex};
use tokio::time::timeout;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::Message;

pub type OutboundTx = mpsc::UnboundedSender<String>;
pub type StreamMap = Arc<Mutex<HashMap<String, mpsc::UnboundedSender<Option<String>>>>>;

pub async fn get_local_cdp_base(http_client: &reqwest::Client, cdp_port: u16) -> String {
    let mut candidates = vec![9222u16];
    if !candidates.contains(&cdp_port) {
        candidates.push(cdp_port);
    }

    for p in candidates {
        let base = format!("http://127.0.0.1:{}", p);
        if let Ok(resp) = http_client
            .get(format!("{}/json/version", base))
            .timeout(Duration::from_millis(1200))
            .send()
            .await
        {
            if resp.status().is_success() {
                return base;
            }
        }
    }
    format!("http://127.0.0.1:{}", cdp_port)
}

async fn resolve_target_ws_url(
    http_client: &reqwest::Client,
    cdp_port: u16,
    prefer_page: bool,
) -> Result<String, String> {
    let local_base = get_local_cdp_base(http_client, cdp_port).await;

    if prefer_page {
        if let Ok(resp) = http_client
            .get(format!("{}/json/list", local_base))
            .timeout(Duration::from_secs(3))
            .send()
            .await
        {
            if let Ok(targets) = resp.json::<Vec<Value>>().await {
                for t in targets {
                    if t.get("type").and_then(Value::as_str) == Some("page") {
                        if let Some(ws_url) =
                            t.get("webSocketDebuggerUrl").and_then(Value::as_str)
                        {
                            return Ok(ws_url.to_string());
                        }
                    }
                }
            }
        }
    }

    let ver_resp = http_client
        .get(format!("{}/json/version", local_base))
        .timeout(Duration::from_secs(3))
        .send()
        .await
        .map_err(|e| format!("local CDP /json/version unreachable: {}", e))?;

    let ver_json: Value = ver_resp
        .json()
        .await
        .map_err(|e| format!("invalid /json/version JSON: {}", e))?;

    ver_json
        .get("webSocketDebuggerUrl")
        .and_then(Value::as_str)
        .map(ToString::to_string)
        .ok_or_else(|| "missing webSocketDebuggerUrl".to_string())
}

async fn resolve_specific_target_ws_url(
    http_client: &reqwest::Client,
    cdp_port: u16,
    target_path: Option<&str>,
) -> Result<String, String> {
    if let Some(raw) = target_path.map(str::trim).filter(|s| !s.is_empty()) {
        if raw.starts_with("/devtools/") && !raw.contains("..") {
            let local_base = get_local_cdp_base(http_client, cdp_port).await;
            let ws_base = local_base.replacen("http://", "ws://", 1);
            return Ok(format!("{}{}", ws_base, raw));
        }
    }
    resolve_target_ws_url(http_client, cdp_port, false).await
}

async fn connect_local_cdp_ws(
    ws_url: &str,
) -> Result<
    tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>,
    String,
> {
    let mut cfg = WebSocketConfig::default();
    cfg.max_message_size = Some(100 * 1024 * 1024);
    cfg.max_frame_size = Some(100 * 1024 * 1024);

    let (ws, _) = timeout(
        Duration::from_secs(8),
        tokio_tungstenite::connect_async_with_config(ws_url, Some(cfg), false),
    )
    .await
    .map_err(|_| "connect local CDP timeout".to_string())?
    .map_err(|e| format!("connect local CDP error: {}", e))?;

    Ok(ws)
}

async fn send_cdp_command<S>(
    ws: &mut S,
    method: &str,
    params: Option<Value>,
    req_id: u64,
) -> Result<Value, String>
where
    S: futures_util::Stream<Item = Result<Message, tokio_tungstenite::tungstenite::Error>>
        + futures_util::Sink<Message, Error = tokio_tungstenite::tungstenite::Error>
        + Unpin,
{
    let mut msg = json!({
        "id": req_id,
        "method": method,
    });
    if let Some(p) = params {
        msg["params"] = p;
    }

    ws.send(Message::Text(msg.to_string().into()))
        .await
        .map_err(|e| format!("CDP send error: {}", e))?;

    let deadline = tokio::time::Instant::now() + Duration::from_secs(4);
    while tokio::time::Instant::now() < deadline {
        let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
        match timeout(remaining, ws.next()).await {
            Ok(Some(Ok(Message::Text(txt)))) => {
                if let Ok(resp) = serde_json::from_str::<Value>(&txt) {
                    if resp.get("id").and_then(Value::as_u64) == Some(req_id) {
                        return Ok(resp.get("result").cloned().unwrap_or_else(|| json!({})));
                    }
                }
            }
            Ok(Some(Ok(_))) => continue,
            Ok(Some(Err(e))) => return Err(format!("CDP recv error: {}", e)),
            Ok(None) => return Err("CDP connection closed".to_string()),
            Err(_) => break,
        }
    }
    Ok(json!({}))
}

pub async fn extract_all_cookies(
    http_client: &reqwest::Client,
    cdp_port: u16,
) -> Result<Vec<Value>, String> {
    // Strategy 1: Page target first
    if let Ok(page_ws_url) = resolve_target_ws_url(http_client, cdp_port, true).await {
        if let Ok(mut ws) = connect_local_cdp_ws(&page_ws_url).await {
            let _ = send_cdp_command(&mut ws, "Network.enable", None, 201).await;
            if let Ok(res) = send_cdp_command(&mut ws, "Network.getAllCookies", None, 202).await {
                if let Some(arr) = res.get("cookies").and_then(Value::as_array) {
                    if !arr.is_empty() {
                        return Ok(arr.clone());
                    }
                }
            }
        }
    }

    // Strategy 2: Browser main /json/version endpoint fallback
    let main_ws_url = resolve_target_ws_url(http_client, cdp_port, false).await?;
    let mut ws = connect_local_cdp_ws(&main_ws_url).await?;
    let _ = send_cdp_command(&mut ws, "Network.enable", None, 101).await;
    if let Ok(res) = send_cdp_command(&mut ws, "Network.getAllCookies", None, 102).await {
        if let Some(arr) = res.get("cookies").and_then(Value::as_array) {
            if !arr.is_empty() {
                return Ok(arr.clone());
            }
        }
    }
    if let Ok(res) = send_cdp_command(&mut ws, "Storage.getCookies", None, 103).await {
        if let Some(arr) = res.get("cookies").and_then(Value::as_array) {
            return Ok(arr.clone());
        }
    }
    Ok(vec![])
}

fn wildcard_match(text: &str, pattern: &str) -> bool {
    let t: Vec<char> = text.chars().collect();
    let p: Vec<char> = pattern.chars().collect();
    let (mut ti, mut pi) = (0usize, 0usize);
    let (mut star_idx, mut match_idx) = (None, 0usize);

    while ti < t.len() {
        if pi < p.len() && (p[pi] == '?' || p[pi] == t[ti]) {
            ti += 1;
            pi += 1;
        } else if pi < p.len() && p[pi] == '*' {
            star_idx = Some(pi);
            match_idx = ti;
            pi += 1;
        } else if let Some(s) = star_idx {
            pi = s + 1;
            match_idx += 1;
            ti = match_idx;
        } else {
            return false;
        }
    }
    while pi < p.len() && p[pi] == '*' {
        pi += 1;
    }
    pi == p.len()
}

fn parse_cleanup_terms(raw: Option<&Value>) -> Vec<String> {
    let Some(val) = raw else {
        return vec![];
    };
    let mut items = Vec::new();
    match val {
        Value::Array(arr) => {
            for item in arr {
                if let Some(s) = item.as_str() {
                    items.push(s.trim().to_lowercase());
                }
            }
        }
        Value::String(s) => {
            for part in s.replace(['\r', ';', ','], "\n").split('\n') {
                items.push(part.trim().to_lowercase());
            }
        }
        _ => {}
    }

    let mut seen = HashSet::new();
    let mut out = Vec::new();
    for it in items {
        if !it.is_empty() && seen.insert(it.clone()) {
            out.push(it);
        }
    }
    out
}

fn match_cleanup_domain(dom: &str, pat: &str) -> bool {
    let d = dom.trim().to_lowercase();
    let d = d.trim_start_matches('.');
    let p = pat.trim().to_lowercase();
    if d.is_empty() || p.is_empty() {
        return false;
    }
    if let Some(rest) = p.strip_prefix("*.") {
        let base = rest.trim_start_matches('.');
        return d == base || d.ends_with(&format!(".{}", base));
    }
    if p.contains('*') {
        return wildcard_match(d, &p);
    }
    let cp = p.trim_start_matches('.');
    d == cp || d.ends_with(&format!(".{}", cp))
}

fn match_cleanup_kw(text: &str, kw: &str) -> bool {
    let t = text.to_lowercase();
    let k = kw.trim().to_lowercase();
    if t.is_empty() || k.is_empty() {
        return false;
    }
    if k.contains('*') {
        wildcard_match(&t, &k)
    } else {
        t.contains(&k)
    }
}

fn parse_cutoff_ts(raw: &str) -> Option<f64> {
    let s = raw.trim();
    if s.is_empty() {
        return None;
    }
    for fmt in ["%Y-%m-%d %H:%M:%S", "%Y-%m-%dT%H:%M", "%Y-%m-%d"] {
        if let Ok(dt) = NaiveDateTime::parse_from_str(s, fmt) {
            return Some(dt.and_utc().timestamp() as f64);
        }
        if fmt == "%Y-%m-%d" {
            if let Ok(d) = chrono::NaiveDate::parse_from_str(s, fmt) {
                if let Some(dt) = d.and_hms_opt(0, 0, 0) {
                    return Some(dt.and_utc().timestamp() as f64);
                }
            }
        }
    }
    None
}

fn select_cleanup_targets(
    raw_cookies: &[Value],
    exclude_domains: Option<&Value>,
    cleanup_rules: &Value,
    explicit_targets: &[Value],
) -> Vec<Value> {
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs_f64())
        .unwrap_or(0.0);

    let cutoff_ts = cleanup_rules
        .get("expires_before")
        .and_then(Value::as_str)
        .and_then(parse_cutoff_ts);

    let within_days = cleanup_rules
        .get("expiring_within_days")
        .and_then(Value::as_i64)
        .unwrap_or(0)
        .max(0) as f64;

    let clean_exc = parse_cleanup_terms(exclude_domains);
    let cleanup_enabled = cleanup_rules
        .get("enabled")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let cleanup_expired = cleanup_rules
        .get("expired")
        .and_then(Value::as_bool)
        .unwrap_or(true);
    let session_only = cleanup_rules
        .get("session_only")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let cleanup_doms = if cleanup_enabled {
        parse_cleanup_terms(cleanup_rules.get("domains"))
    } else {
        vec![]
    };
    let cleanup_kws = if cleanup_enabled {
        parse_cleanup_terms(cleanup_rules.get("keywords"))
    } else {
        vec![]
    };
    let kw_scope = cleanup_rules
        .get("keyword_scope")
        .and_then(Value::as_str)
        .unwrap_or("name_domain");

    let mut selected: HashMap<(String, String, String), Value> = HashMap::new();

    for t in explicit_targets {
        let name = t.get("name").and_then(Value::as_str).unwrap_or("");
        let dom = t.get("domain").and_then(Value::as_str).unwrap_or("");
        let url = t.get("url").and_then(Value::as_str).unwrap_or("");
        let path = t.get("path").and_then(Value::as_str).unwrap_or("/");
        if !name.is_empty() && (!dom.is_empty() || !url.is_empty()) {
            let mut item = json!({ "name": name, "path": path });
            if !dom.is_empty() {
                item["domain"] = Value::String(dom.to_string());
            } else {
                item["url"] = Value::String(url.to_string());
            }
            selected.insert((name.to_string(), dom.to_string(), path.to_string()), item);
        }
    }

    for c in raw_cookies {
        let name = c.get("name").and_then(Value::as_str).unwrap_or("");
        let dom = c.get("domain").and_then(Value::as_str).unwrap_or("");
        let low_dom = dom.to_lowercase();
        let low_dom_clean = low_dom.trim_start_matches('.');
        let path = c.get("path").and_then(Value::as_str).unwrap_or("/");
        let val = c.get("value").and_then(Value::as_str).unwrap_or("");
        let exp = c.get("expires").and_then(Value::as_f64);
        let has_exp = exp.map(|e| e > 0.0).unwrap_or(false);

        let mut hit = false;
        if !clean_exc.is_empty()
            && clean_exc
                .iter()
                .any(|exc| low_dom_clean.contains(exc) || match_cleanup_domain(low_dom_clean, exc))
        {
            hit = true;
        } else if has_exp && exp.unwrap() <= now && cleanup_expired {
            hit = true;
        } else if cleanup_enabled {
            if !cleanup_doms.is_empty()
                && cleanup_doms
                    .iter()
                    .any(|pat| match_cleanup_domain(low_dom_clean, pat))
            {
                hit = true;
            } else if session_only && !has_exp {
                hit = true;
            } else if let Some(cut) = cutoff_ts {
                if has_exp && exp.unwrap() < cut {
                    hit = true;
                }
            }
            if !hit && within_days > 0.0 && has_exp && exp.unwrap() <= (now + within_days * 86400.0)
            {
                hit = true;
            }
            if !hit && !cleanup_kws.is_empty() {
                let mut fields = vec![name];
                if kw_scope == "name_domain" || kw_scope == "all" {
                    fields.push(low_dom_clean);
                }
                if kw_scope == "all" {
                    fields.push(val);
                }
                if cleanup_kws
                    .iter()
                    .any(|kw| fields.iter().any(|f| match_cleanup_kw(f, kw)))
                {
                    hit = true;
                }
            }
        }

        if hit && !name.is_empty() && !dom.is_empty() {
            selected.insert(
                (name.to_string(), dom.to_string(), path.to_string()),
                json!({ "name": name, "domain": dom, "path": path }),
            );
        }
    }

    selected.into_values().collect()
}

pub async fn bridge_cdp_ws_stream(
    outbound_tx: OutboundTx,
    http_client: reqwest::Client,
    cdp_port: u16,
    stream_id: String,
    req_id: Value,
    target_path: Option<String>,
    mut inbound_rx: mpsc::UnboundedReceiver<Option<String>>,
    metrics: Arc<EdgeMetricsTracker>,
) {
    metrics.inc_streams();

    let result: Result<(), String> = async {
        let local_ws_url =
            resolve_specific_target_ws_url(&http_client, cdp_port, target_path.as_deref()).await?;
        let cdp_ws = connect_local_cdp_ws(&local_ws_url).await?;

        if !req_id.is_null() {
            let _ = outbound_tx.send(
                json!({
                    "req_id": req_id,
                    "status": "ok",
                    "ok": true,
                    "stream_id": stream_id,
                })
                .to_string(),
            );
        }

        let (mut cdp_write, mut cdp_read) = cdp_ws.split();

        let tx_out = outbound_tx.clone();
        let sid_a = stream_id.clone();
        let metrics_a = metrics.clone();
        let mut cdp_to_hub = tokio::spawn(async move {
            while let Some(msg) = cdp_read.next().await {
                match msg {
                    Ok(Message::Text(text)) => {
                        metrics_a.add_cdp_tx(text.len() as u64);
                        let frame = json!({
                            "type": "cdp_ws_frame",
                            "stream_id": sid_a,
                            "data": text.as_str(),
                        });
                        if tx_out.send(frame.to_string()).is_err() {
                            break;
                        }
                    }
                    Ok(Message::Binary(bin)) => {
                        let text = String::from_utf8_lossy(&bin);
                        metrics_a.add_cdp_tx(text.len() as u64);
                        let frame = json!({
                            "type": "cdp_ws_frame",
                            "stream_id": sid_a,
                            "data": text.as_ref(),
                        });
                        if tx_out.send(frame.to_string()).is_err() {
                            break;
                        }
                    }
                    Ok(Message::Close(_)) | Err(_) => break,
                    _ => {}
                }
            }
        });

        let metrics_b = metrics.clone();
        let mut hub_to_cdp = tokio::spawn(async move {
            while let Some(item) = inbound_rx.recv().await {
                let Some(payload) = item else {
                    break;
                };
                metrics_b.add_cdp_rx(payload.len() as u64);
                if cdp_write.send(Message::Text(payload.into())).await.is_err() {
                    break;
                }
            }
        });

        tokio::select! {
            _ = &mut cdp_to_hub => { hub_to_cdp.abort(); }
            _ = &mut hub_to_cdp => { cdp_to_hub.abort(); }
        }
        Ok(())
    }
    .await;

    if let Err(err) = result {
        if !req_id.is_null() {
            let _ = outbound_tx.send(
                json!({
                    "req_id": req_id,
                    "status": "error",
                    "ok": false,
                    "error": err,
                    "stream_id": stream_id,
                })
                .to_string(),
            );
        }
        let _ = outbound_tx.send(
            json!({
                "type": "cdp_ws_error",
                "stream_id": stream_id,
                "error": err,
            })
            .to_string(),
        );
    }

    metrics.dec_streams();
    let _ = outbound_tx.send(
        json!({
            "type": "cdp_ws_close",
            "stream_id": stream_id,
        })
        .to_string(),
    );
}

pub async fn handle_cdp_command(
    outbound_tx: OutboundTx,
    http_client: reqwest::Client,
    cdp_port: u16,
    cmd_text: String,
    ws_streams: StreamMap,
    metrics: Arc<EdgeMetricsTracker>,
) {
    let Ok(cmd) = serde_json::from_str::<Value>(&cmd_text) else {
        return;
    };

    let msg_type = cmd.get("type").and_then(Value::as_str).unwrap_or("");
    let action = cmd.get("action").and_then(Value::as_str).unwrap_or("");
    let req_id = cmd.get("req_id").cloned().unwrap_or(Value::Null);
    let payload = cmd.get("payload").cloned().unwrap_or_else(|| json!({}));

    if msg_type == "network_update" || msg_type == "network_probe_result" {
        println!(
            "🌐 [Hub 网络回传] network_mode={} | profile={} | endpoint={}",
            cmd.get("network_mode").and_then(Value::as_str).unwrap_or(""),
            cmd.get("network_profile")
                .and_then(Value::as_str)
                .unwrap_or(""),
            cmd.get("recommended_endpoint")
                .and_then(Value::as_str)
                .unwrap_or("")
        );
        return;
    }

    let op = if !msg_type.is_empty() { msg_type } else { action };

    if op == "cdp_ws_open" {
        if let Some(stream_id) = cmd
            .get("stream_id")
            .or_else(|| payload.get("stream_id"))
            .and_then(Value::as_str)
        {
            let target_path = cmd
                .get("target_path")
                .or_else(|| cmd.get("target"))
                .or_else(|| payload.get("target_path"))
                .or_else(|| payload.get("target"))
                .and_then(Value::as_str)
                .map(ToString::to_string);

            let (tx, rx) = mpsc::unbounded_channel();
            {
                let mut guard = ws_streams.lock().await;
                guard.insert(stream_id.to_string(), tx);
            }
            tokio::spawn(bridge_cdp_ws_stream(
                outbound_tx,
                http_client,
                cdp_port,
                stream_id.to_string(),
                req_id,
                target_path,
                rx,
                metrics,
            ));
        } else if !req_id.is_null() {
            let _ = outbound_tx.send(
                json!({
                    "req_id": req_id,
                    "status": "error",
                    "ok": false,
                    "error": "missing stream_id",
                })
                .to_string(),
            );
        }
        return;
    }

    if op == "cdp_ws_frame" {
        if let Some(stream_id) = cmd.get("stream_id").and_then(Value::as_str) {
            let data = cmd
                .get("data")
                .or_else(|| cmd.get("payload"))
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            let tx_opt = {
                let guard = ws_streams.lock().await;
                guard.get(stream_id).cloned()
            };
            if let Some(tx) = tx_opt {
                let _ = tx.send(Some(data));
            }
        }
        return;
    }

    if op == "cdp_ws_close" {
        if let Some(stream_id) = cmd.get("stream_id").and_then(Value::as_str) {
            let tx_opt = {
                let mut guard = ws_streams.lock().await;
                guard.remove(stream_id)
            };
            if let Some(tx) = tx_opt {
                let _ = tx.send(None);
            }
        }
        return;
    }

    if msg_type == "ping" || action == "ping" {
        let _ = outbound_tx.send(json!({"type": "pong"}).to_string());
        return;
    }

    match action {
        "fetch_cookies" => match extract_all_cookies(&http_client, cdp_port).await {
            Ok(cookies) => {
                println!("🍪 [CDP] 捕获并推回 {} 条真实 Cookie", cookies.len());
                let _ = outbound_tx.send(
                    json!({
                        "req_id": req_id,
                        "status": "ok",
                        "cookies": cookies,
                    })
                    .to_string(),
                );
            }
            Err(e) => {
                println!("❌ [CDP] 抓取失败: {}", e);
                let _ = outbound_tx.send(
                    json!({
                        "req_id": req_id,
                        "status": "error",
                        "message": e,
                    })
                    .to_string(),
                );
            }
        },
        "inject_cookies" => {
            let to_inject = payload
                .get("cookies")
                .and_then(Value::as_array)
                .cloned()
                .unwrap_or_default();
            let count = to_inject.len();
            let res: Result<(), String> = async {
                let target_ws = resolve_target_ws_url(&http_client, cdp_port, true).await?;
                let mut ws = connect_local_cdp_ws(&target_ws).await?;
                let _ = send_cdp_command(&mut ws, "Network.enable", None, 301).await;
                let _ = send_cdp_command(
                    &mut ws,
                    "Network.setCookies",
                    Some(json!({ "cookies": to_inject })),
                    302,
                )
                .await?;
                Ok(())
            }
            .await;

            match res {
                Ok(()) => {
                    let _ = outbound_tx.send(
                        json!({
                            "req_id": req_id,
                            "status": "ok",
                            "injected_count": count,
                        })
                        .to_string(),
                    );
                }
                Err(e) => {
                    let _ = outbound_tx.send(
                        json!({
                            "req_id": req_id,
                            "status": "error",
                            "message": e,
                        })
                        .to_string(),
                    );
                }
            }
        }
        "purge_cookies" => {
            let exclude_domains = payload.get("exclude_domains");
            let cleanup_rules = payload
                .get("cleanup_rules")
                .cloned()
                .unwrap_or_else(|| json!({}));
            let explicit_targets = payload
                .get("targets")
                .and_then(Value::as_array)
                .cloned()
                .unwrap_or_default();

            let res: Result<usize, String> = async {
                let raw_cookies = extract_all_cookies(&http_client, cdp_port).await?;
                let to_delete = select_cleanup_targets(
                    &raw_cookies,
                    exclude_domains,
                    &cleanup_rules,
                    &explicit_targets,
                );
                if to_delete.is_empty() {
                    return Ok(0);
                }
                let target_ws = resolve_target_ws_url(&http_client, cdp_port, true).await?;
                let mut ws = connect_local_cdp_ws(&target_ws).await?;
                let _ = send_cdp_command(&mut ws, "Network.enable", None, 401).await;
                let mut deleted = 0usize;
                for (idx, item) in to_delete.into_iter().enumerate() {
                    let _ = send_cdp_command(
                        &mut ws,
                        "Network.deleteCookies",
                        Some(item),
                        500 + idx as u64,
                    )
                    .await;
                    deleted += 1;
                }
                println!("🧹 [CDP] 已执行全局清理策略: 删除 {} 条 Cookie", deleted);
                Ok(deleted)
            }
            .await;

            match res {
                Ok(purged_count) => {
                    let _ = outbound_tx.send(
                        json!({
                            "req_id": req_id,
                            "status": "ok",
                            "purged_count": purged_count,
                        })
                        .to_string(),
                    );
                }
                Err(e) => {
                    let _ = outbound_tx.send(
                        json!({
                            "req_id": req_id,
                            "status": "error",
                            "message": e,
                        })
                        .to_string(),
                    );
                }
            }
        }
        "get_version" | "cdp_version" => {
            let local_base = get_local_cdp_base(&http_client, cdp_port).await;
            match http_client
                .get(format!("{}/json/version", local_base))
                .timeout(Duration::from_secs(3))
                .send()
                .await
            {
                Ok(resp) => match resp.json::<Value>().await {
                    Ok(v) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "ok", "ok": true, "version": v, "data": v }).to_string(),
                        );
                    }
                    Err(e) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                                .to_string(),
                        );
                    }
                },
                Err(e) => {
                    let _ = outbound_tx.send(
                        json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                            .to_string(),
                    );
                }
            }
        }
        "get_list" | "cdp_list" => {
            let local_base = get_local_cdp_base(&http_client, cdp_port).await;
            match http_client
                .get(format!("{}/json/list", local_base))
                .timeout(Duration::from_secs(3))
                .send()
                .await
            {
                Ok(resp) => match resp.json::<Value>().await {
                    Ok(v) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "ok", "ok": true, "targets": v, "data": v }).to_string(),
                        );
                    }
                    Err(e) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                                .to_string(),
                        );
                    }
                },
                Err(e) => {
                    let _ = outbound_tx.send(
                        json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                            .to_string(),
                    );
                }
            }
        }
        "cdp_http" => {
            let path = cmd
                .get("path")
                .or_else(|| payload.get("path"))
                .and_then(Value::as_str)
                .unwrap_or("/json/version");
            let allowed = matches!(path, "/json/version" | "/json/list" | "/json" | "/json/protocol");
            if !allowed {
                let _ = outbound_tx.send(
                    json!({ "req_id": req_id, "status": "error", "ok": false, "error": "unsupported cdp_http path" })
                        .to_string(),
                );
                return;
            }
            let local_base = get_local_cdp_base(&http_client, cdp_port).await;
            match http_client
                .get(format!("{}{}", local_base, path))
                .timeout(Duration::from_secs(5))
                .send()
                .await
            {
                Ok(resp) => match resp.json::<Value>().await {
                    Ok(v) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "ok", "ok": true, "data": v })
                                .to_string(),
                        );
                    }
                    Err(e) => {
                        let _ = outbound_tx.send(
                            json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                                .to_string(),
                        );
                    }
                },
                Err(e) => {
                    let _ = outbound_tx.send(
                        json!({ "req_id": req_id, "status": "error", "ok": false, "error": e.to_string(), "message": e.to_string() })
                            .to_string(),
                    );
                }
            }
        }
        _ => {}
    }
}
