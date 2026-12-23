use crate::cdp::get_local_cdp_base;
use crate::identity::{
    collect_node_endpoints, ensure_identity, load_session_ticket, parse_reverse_tunnel_mode,
    save_session_ticket, NodeEndpoints,
};
use crate::metrics::EdgeMetricsTracker;
use crate::wss_server;
use serde_json::{json, Value};
use std::collections::HashMap;
use std::env;
use std::net::TcpStream;
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

fn now_secs() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

fn env_port(keys: &[&str], default_val: u16) -> u16 {
    for k in keys {
        if let Ok(v) = env::var(k) {
            if let Ok(p) = v.trim().parse::<u16>() {
                if p > 0 {
                    return p;
                }
            }
        }
    }
    default_val
}

async fn check_hub_can_reach_me(
    http_client: &reqwest::Client,
    hub_url: &str,
    probe_port: u16,
    endpoints: &NodeEndpoints,
    node_uuid: &str,
    join_token: Option<&str>,
    session_ticket: Option<&str>,
) -> Value {
    let detect_api = format!("{}/api/nodes/detect-mode", hub_url);
    let payload = json!({
        "node_uuid": node_uuid,
        "wss_port": probe_port,
        "cdp_port": probe_port,
        "public_ipv4": endpoints.public_ipv4,
        "public_ipv4_port": endpoints.public_ipv4_port,
        "public_ipv6": endpoints.public_ipv6,
        "public_ipv6_port": endpoints.public_ipv6_port,
    });

    let mut req = http_client
        .post(&detect_api)
        .json(&payload)
        .timeout(Duration::from_secs(6));
    if let Some(jt) = join_token.filter(|s| !s.trim().is_empty()) {
        req = req.header("X-Join-Token", jt.trim());
        req = req.header("Authorization", format!("Bearer {}", jt.trim()));
    }
    if let Some(st) = session_ticket.filter(|s| !s.trim().is_empty()) {
        req = req.header("X-Session-Ticket", st.trim());
    }

    match req.send().await {
        Ok(resp) if resp.status().is_success() => {
            if let Ok(body) = resp.json::<Value>().await {
                return body;
            }
        }
        Ok(resp) if resp.status().as_u16() == 405 => {
            let mut get_url = format!("{}?wss_port={}&node_uuid={}", detect_api, probe_port, urlencoding::encode(node_uuid));
            if let Some(ref v4) = endpoints.public_ipv4 {
                get_url.push_str(&format!("&public_ipv4={}", urlencoding::encode(v4)));
            }
            if let Some(ref v6) = endpoints.public_ipv6 {
                get_url.push_str(&format!("&public_ipv6={}", urlencoding::encode(v6)));
            }
            let mut get_req = http_client.get(&get_url).timeout(Duration::from_secs(6));
            if let Some(jt) = join_token.filter(|s| !s.trim().is_empty()) {
                get_req = get_req.header("X-Join-Token", jt.trim());
                get_req = get_req.header("Authorization", format!("Bearer {}", jt.trim()));
            }
            if let Some(st) = session_ticket.filter(|s| !s.trim().is_empty()) {
                get_req = get_req.header("X-Session-Ticket", st.trim());
            }
            if let Ok(get_resp) = get_req.send().await {
                if get_resp.status().is_success() {
                    if let Ok(body) = get_resp.json::<Value>().await {
                        return body;
                    }
                }
            }
        }
        Ok(resp) => {
            println!(
                "⚠️ [Network Detect] Hub 探测接口异常状态: {}",
                resp.status()
            );
        }
        Err(e) => {
            println!("⚠️ [Network Detect] Hub 探测接口调用异常: {}", e);
        }
    }

    json!({
        "can_direct": false,
        "network_mode": "reverse",
        "network_profile": "nat4_reverse",
        "detected_ip": endpoints.public_ipv4.clone().unwrap_or_default(),
        "recommended_port": probe_port,
        "recommended_endpoint": Value::Null,
    })
}

#[allow(clippy::too_many_arguments)]
async fn execute_http_auto_register(
    http_client: &reqwest::Client,
    hub_url: &str,
    node_uuid: &str,
    fingerprint: &str,
    cdp_port: u16,
    wss_port: u16,
    edge_wss_secret: &str,
    endpoints: &NodeEndpoints,
    detect_result: &Value,
    data_dir: &PathBuf,
) -> Option<Value> {
    let api_url = format!("{}/api/nodes/auto-register", hub_url);
    let join_token = env::var("JOIN_TOKEN").unwrap_or_default().trim().to_string();
    let node_name = env::var("NODE_NAME")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| node_uuid.to_string());
    let group_name = env::var("NODE_GROUP")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "默认分组".to_string());
    let session_ticket = load_session_ticket(data_dir);

    let net_mode = detect_result
        .get("network_mode")
        .and_then(Value::as_str)
        .unwrap_or("direct");

    let payload = json!({
        "node_uuid": node_uuid,
        "fingerprint": fingerprint,
        "public_key_fingerprint": fingerprint,
        "join_token": if join_token.is_empty() { Value::Null } else { Value::String(join_token.clone()) },
        "cluster_join_token": if join_token.is_empty() { Value::Null } else { Value::String(join_token.clone()) },
        "name": node_name,
        "group_name": group_name,
        "client_type": "desktop",
        "conn_type": "public_wss",
        "cdp_port": cdp_port,
        "remote_cdp_port": cdp_port,
        "wss_port": wss_port,
        "edge_wss_secret": edge_wss_secret,
        "public_ipv4": endpoints.public_ipv4,
        "public_ipv4_port": endpoints.public_ipv4_port,
        "public_ipv6": endpoints.public_ipv6,
        "public_ipv6_port": endpoints.public_ipv6_port,
        "network_mode": net_mode,
        "recommended_endpoint": detect_result.get("recommended_endpoint").cloned().unwrap_or(Value::Null),
        "ipv4_reachable": detect_result.get("ipv4_reachable").cloned().unwrap_or(Value::Null),
        "ipv6_reachable": detect_result.get("ipv6_reachable").cloned().unwrap_or(Value::Null),
        "session_ticket": session_ticket,
    });

    println!(
        "📡 [WSS Direct Register] 正在向 Hub 上报公网 WSS 直连节点: {} (WSS端口: {}, mode={})",
        api_url, wss_port, net_mode
    );

    let mut req = http_client
        .post(&api_url)
        .json(&payload)
        .timeout(Duration::from_secs(8));
    if !join_token.is_empty() {
        req = req.header("X-Join-Token", &join_token);
        req = req.header("Authorization", format!("Bearer {}", join_token));
    }
    if let Some(ref st) = session_ticket {
        req = req.header("X-Session-Ticket", st);
    }

    match req.send().await {
        Ok(resp) if resp.status().is_success() => {
            if let Ok(body) = resp.json::<Value>().await {
                let hub_conn_type = body.get("conn_type").and_then(Value::as_str).unwrap_or("");
                let hub_appr = body
                    .get("approval_status")
                    .and_then(Value::as_i64)
                    .unwrap_or(-1);
                let hub_nid = body.get("node_id").and_then(Value::as_i64).unwrap_or(0);
                let hub_ep = body
                    .get("recommended_endpoint")
                    .and_then(Value::as_str)
                    .unwrap_or("");
                println!(
                    "✅ [WSS Direct Register] 登记响应: 200 (node_id={}, conn_type={}, approval_status={}, endpoint={})",
                    hub_nid, hub_conn_type, hub_appr, hub_ep
                );
                if hub_appr == 0 {
                    println!("⏳ [WSS Direct Register] 节点处于 Hub TOFU 待审批隔离区，请前往后台批准或检查 JOIN_TOKEN！");
                }
                if let Some(ticket) = body.get("session_ticket").and_then(Value::as_str) {
                    save_session_ticket(data_dir, Some(ticket));
                }
                return Some(body);
            }
        }
        Ok(resp) => {
            let st = resp.status();
            let text = resp.text().await.unwrap_or_default();
            println!(
                "⚠️ [WSS Direct Register] 登记异常响应: {} {}",
                st,
                &text[..text.len().min(200)]
            );
        }
        Err(e) => {
            println!("❌ [WSS Direct Register] 登记受阻: {}", e);
        }
    }
    None
}

/// Probes local Chromium CDP (`127.0.0.1:9222/json/version`) and the VNC web port (`127.0.0.1:<vnc_port>`).
pub async fn run_healthcheck(vnc_port: u16) -> i32 {
    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(3))
        .build()
    {
        Ok(c) => c,
        Err(_) => return 1,
    };

    let cdp_ok = client
        .get("http://127.0.0.1:9222/json/version")
        .send()
        .await
        .map(|r| r.status().is_success())
        .unwrap_or(false);

    if !cdp_ok {
        return 1;
    }

    let addr = format!("127.0.0.1:{}", vnc_port);
    let Ok(sock_addr) = addr.parse() else {
        return 1;
    };
    let vnc_ok = TcpStream::connect_timeout(&sock_addr, Duration::from_secs(3)).is_ok();

    if vnc_ok { 0 } else { 1 }
}

fn is_direct_mode(det: &Value) -> bool {
    if det.get("can_direct").and_then(Value::as_bool).unwrap_or(false)
        || det.get("ipv4_reachable").and_then(Value::as_bool).unwrap_or(false)
        || det.get("ipv6_reachable").and_then(Value::as_bool).unwrap_or(false)
    {
        return true;
    }
    matches!(
        det.get("network_mode").and_then(Value::as_str).unwrap_or(""),
        "public_wss" | "direct_dual" | "direct_ipv4" | "direct_ipv6" | "direct"
    )
}

/// Runs the Hub edge node agent (public WSS server + smart NAT detect + reverse tunnel fallback).
pub async fn run_agent_session() {
    let _ = rustls::crypto::ring::default_provider().install_default();

    let hub_url = env::var("HUB_URL")
        .unwrap_or_default()
        .trim()
        .trim_end_matches('/')
        .to_string();
    if hub_url.is_empty() {
        println!("[Edge Client] 未配置 HUB_URL，跳过边缘入网流程。");
        return;
    }

    let cdp_port = env_port(&["CDP_PORT"], 9222);
    let edge_wss_host = env::var("EDGE_WSS_HOST")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "::".to_string());
    let edge_wss_port = env_port(&["EDGE_WSS_PORT"], 9443);
    // Avoid generic EXTERNAL_PORT (often injected as web UI port like 3000 by PaaS/templates).
    let ext_wss_port = env_port(&["EDGE_WSS_EXTERNAL_PORT"], edge_wss_port);

    let data_dir = PathBuf::from(
        env::var("DATA_DIR")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .unwrap_or_else(|| "/data".to_string()),
    );

    let ident = ensure_identity(&data_dir);
    let join_token = env::var("JOIN_TOKEN")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let node_name = env::var("NODE_NAME")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| ident.node_uuid.clone());
    let group_name = env::var("NODE_GROUP")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "默认分组".to_string());

    let http_client = match reqwest::Client::builder()
        .danger_accept_invalid_certs(true)
        .timeout(Duration::from_secs(8))
        .build()
    {
        Ok(c) => c,
        Err(e) => {
            eprintln!("❌ [Edge Client] 构建 HTTP 客户端失败: {}", e);
            return;
        }
    };

    let endpoints = collect_node_endpoints(ext_wss_port, &http_client).await;
    let tunnel_mode = parse_reverse_tunnel_mode();
    let metrics = EdgeMetricsTracker::new();

    println!(
        "📋 [Rust Edge Node v{}] 名称: {} | 本地CDP: 127.0.0.1:{} | 对外WSS端口: {} | IPv4: {:?}:{:?} | IPv6: {:?}:{:?} | 模式: {:?}",
        env!("CARGO_PKG_VERSION"),
        node_name,
        cdp_port,
        ext_wss_port,
        endpoints.public_ipv4,
        endpoints.public_ipv4_port,
        endpoints.public_ipv6,
        endpoints.public_ipv6_port,
        tunnel_mode
    );

    // Wait for local 127.0.0.1:9222 Chromium readiness
    for _ in 0..15 {
        let local_url = get_local_cdp_base(&http_client, cdp_port).await;
        if let Ok(resp) = http_client
            .get(format!("{}/json/version", local_url))
            .timeout(Duration::from_secs(2))
            .send()
            .await
        {
            if resp.status().is_success() {
                println!("✅ [CDP Ready] 本地 Chromium 调试端口已就绪 ({})！", local_url);
                break;
            }
        }
        tokio::time::sleep(Duration::from_secs(1)).await;
    }

    let mut use_public_wss = false;
    let mut detect_res = json!({});
    let mut wss_handle: Option<wss_server::PublicWssHandle> = None;
    let last_inbound = Arc::new(AtomicU64::new(now_secs()));

    if tunnel_mode == Some(true) {
        println!("⚙️ [Edge Mode] reverse_tunnel=True ➔ 【强制 WSS 反向穿透】");
    } else {
        match wss_server::start_public_wss_servers(
            &edge_wss_host,
            edge_wss_port,
            cdp_port,
            ident.edge_wss_secret.clone(),
            join_token.clone(),
            &data_dir,
            last_inbound.clone(),
            metrics.clone(),
            http_client.clone(),
        )
        .await
        {
            Ok(h) => wss_handle = Some(h),
            Err(e) => println!("⚠️ [Edge WSS Server] 启动失败 ({})，将回退反向隧道", e),
        }

        if wss_handle.is_some() {
            if tunnel_mode == Some(false) {
                println!(
                    "⚙️ [Edge Mode] reverse_tunnel=False ➔ 【强制公网 WSS 直连 (端口: {})】",
                    ext_wss_port
                );
                let rec_ep = match (&endpoints.public_ipv6, &endpoints.public_ipv4) {
                    (Some(v6), None) => Some(format!("[{}]:{}", v6, ext_wss_port)),
                    (_, Some(v4)) => Some(format!("{}:{}", v4, ext_wss_port)),
                    _ => None,
                };
                let mode = if endpoints.public_ipv6.is_some() && endpoints.public_ipv4.is_none() {
                    "direct_ipv6"
                } else {
                    "direct_ipv4"
                };
                detect_res = json!({
                    "network_mode": mode,
                    "network_profile": "direct",
                    "ipv4_reachable": endpoints.public_ipv4.is_some(),
                    "ipv6_reachable": endpoints.public_ipv6.is_some(),
                    "recommended_endpoint": rec_ep,
                });
                use_public_wss = true;
            } else {
                println!(
                    "🧠 [Edge Mode] 自动网络检测 ➔ 上传 IP 与 WSS 端口 :{}，由 Hub 执行 TCP 三次握手判定...",
                    ext_wss_port
                );
                let cached_ticket = load_session_ticket(&data_dir);
                detect_res = check_hub_can_reach_me(
                    &http_client,
                    &hub_url,
                    ext_wss_port,
                    &endpoints,
                    &ident.node_uuid,
                    join_token.as_deref(),
                    cached_ticket.as_deref(),
                )
                .await;
                let net_mode = detect_res
                    .get("network_mode")
                    .and_then(Value::as_str)
                    .unwrap_or("reverse_tunnel");
                if is_direct_mode(&detect_res) {
                    let rec_ep = detect_res
                        .get("recommended_endpoint")
                        .and_then(Value::as_str)
                        .unwrap_or("");
                    println!(
                        "🎯 [Smart Check] Hub 探测成功！network_mode={}, recommended_wss={}",
                        net_mode, rec_ep
                    );
                    println!("   -> 自动判定为【公网 WSS 直连模式】：Hub 将主动直连本节点加密 WSS 端口！");
                    use_public_wss = true;
                } else {
                    println!(
                        "🛡️ [Smart Check] Hub 探测不可达: network_mode={} (无公网/NAT4/防火墙未放行 :{})",
                        net_mode, ext_wss_port
                    );
                    println!("   -> 关闭入站监听，自动切换为【NAT4 出站 WSS 反向穿透模式】！");
                    if let Some(h) = wss_handle.take() {
                        h.stop().await;
                    }
                }
            }
        }
    }

    // 1. Public WSS heartbeat loop with auto-fallback
    if use_public_wss {
        let hb_interval = env::var("DIRECT_HEARTBEAT_SECONDS")
            .ok()
            .and_then(|s| s.parse::<u64>().ok())
            .unwrap_or(60)
            .max(5);

        loop {
            let reg_res = execute_http_auto_register(
                &http_client,
                &hub_url,
                &ident.node_uuid,
                &ident.fingerprint,
                cdp_port,
                ext_wss_port,
                &ident.edge_wss_secret,
                &endpoints,
                &detect_res,
                &data_dir,
            )
            .await;

            let pending_tofu = reg_res
                .as_ref()
                .and_then(|r| r.get("approval_status"))
                .and_then(Value::as_i64)
                == Some(0);
            let sleep_sec = if pending_tofu { 5 } else { hb_interval };
            tokio::time::sleep(Duration::from_secs(sleep_sec)).await;

            let idle_secs = now_secs().saturating_sub(last_inbound.load(Ordering::Relaxed));
            if tunnel_mode.is_none() && !pending_tofu && idle_secs > 180 {
                let cached_ticket = load_session_ticket(&data_dir);
                let re_det = check_hub_can_reach_me(
                    &http_client,
                    &hub_url,
                    ext_wss_port,
                    &endpoints,
                    &ident.node_uuid,
                    join_token.as_deref(),
                    cached_ticket.as_deref(),
                )
                .await;
                if !is_direct_mode(&re_det) {
                    println!("⚠️ [Auto Fallback] 节点 WSS 端口已不可达，自动降级为 WSS 反向穿透！");
                    break;
                }
                detect_res = re_det;
            }
        }

        if let Some(h) = wss_handle.take() {
            h.stop().await;
        }
    }

    // 2. NAT4 / Reverse WSS tunnel main loop
    let mut headers = HashMap::new();
    headers.insert("X-Node-UUID".to_string(), ident.node_uuid.clone());
    headers.insert("X-Node-Fingerprint".to_string(), ident.fingerprint.clone());
    headers.insert(
        "X-Node-Name".to_string(),
        urlencoding::encode(&node_name).into_owned(),
    );
    headers.insert(
        "X-Node-Group".to_string(),
        urlencoding::encode(&group_name).into_owned(),
    );
    headers.insert("X-CDP-Port".to_string(), cdp_port.to_string());
    headers.insert("X-External-Port".to_string(), ext_wss_port.to_string());
    headers.insert("X-Client-Type".to_string(), "desktop".to_string());
    if let Some(ref jt) = join_token {
        headers.insert("X-Join-Token".to_string(), jt.clone());
        headers.insert("Authorization".to_string(), format!("Bearer {}", jt));
    }
    if let Some(st) = load_session_ticket(&data_dir) {
        headers.insert("X-Session-Ticket".to_string(), st);
    }

    let mut handshake_payload = json!({
        "node_uuid": ident.node_uuid,
        "public_key_fingerprint": ident.fingerprint,
        "join_token": join_token,
        "session_ticket": load_session_ticket(&data_dir),
        "name": node_name,
        "group": group_name,
        "port": cdp_port,
        "wss_port": ext_wss_port,
        "external_port": ext_wss_port,
        "nat_type": if tunnel_mode == Some(true) { "nat4" } else { "unknown" },
    });

    if let Some(obj) = handshake_payload.as_object_mut() {
        if tunnel_mode == Some(true) {
            obj.insert("reverse_tunnel".to_string(), Value::Bool(true));
        } else {
            if let Some(ref v4) = endpoints.public_ipv4 {
                obj.insert("public_ipv4".to_string(), Value::String(v4.clone()));
                if let Some(p) = endpoints.public_ipv4_port {
                    obj.insert("public_ipv4_port".to_string(), json!(p));
                }
            }
            if let Some(ref v6) = endpoints.public_ipv6 {
                obj.insert("public_ipv6".to_string(), Value::String(v6.clone()));
                if let Some(p) = endpoints.public_ipv6_port {
                    obj.insert("public_ipv6_port".to_string(), json!(p));
                }
            }
        }
    }

    let base_ws_url = hub_url
        .replacen("https://", "wss://", 1)
        .replacen("http://", "ws://", 1);
    let tunnel_url = format!(
        "{}/api/nodes/reverse-tunnel?node_uuid={}&node_name={}&group_name={}&client_type=desktop&fingerprint={}",
        base_ws_url,
        urlencoding::encode(&ident.node_uuid),
        urlencoding::encode(&node_name),
        urlencoding::encode(&group_name),
        urlencoding::encode(&ident.fingerprint),
    );

    println!(
        "🚀 [Rust Edge Client] 启动反向 WSS 隧道主循环 -> 目标: {}",
        tunnel_url
    );
    crate::tunnel::run_tunnel_client(
        tunnel_url,
        headers,
        handshake_payload,
        cdp_port,
        &data_dir,
        metrics,
        http_client,
    )
    .await;
}

/// Runs the Hub edge agent in an infinite watchdog loop whenever `HUB_URL` is configured.
pub async fn run_agent_watchdog() {
    let hub_url = env::var("HUB_URL").unwrap_or_default().trim().to_string();
    if hub_url.is_empty() {
        return;
    }
    println!(
        "[Edge] 检测到 HUB_URL 配置 ({})，启动内置 Rust Agent 异步守护任务...",
        hub_url
    );
    loop {
        run_agent_session().await;
        println!("[Edge Watchdog] ⚠️ Edge Agent 会话退出，3 秒后自动重连...");
        tokio::time::sleep(Duration::from_secs(3)).await;
    }
}

/// CLI entrypoint for standalone `edge-node-client` binary.
pub async fn run_standalone_cli() {
    let _ = rustls::crypto::ring::default_provider().install_default();

    let args: Vec<String> = env::args().collect();
    if args.iter().any(|a| a == "--self-test") {
        println!(
            "edge-node-client (Rust v{}) self-test OK",
            env!("CARGO_PKG_VERSION")
        );
        return;
    }
    if args.iter().any(|a| a == "--version") {
        println!("wimotek-edge-node-client-rust {}", env!("CARGO_PKG_VERSION"));
        return;
    }
    if let Some(pos) = args.iter().position(|a| a == "--healthcheck") {
        let vnc_port = args
            .get(pos + 1)
            .and_then(|s| s.parse::<u16>().ok())
            .unwrap_or(6080);
        let code = run_healthcheck(vnc_port).await;
        std::process::exit(code);
    }

    run_agent_session().await;
}
