use crate::cdp::{handle_cdp_command, StreamMap};
use crate::identity::{load_session_ticket, save_session_ticket};
use crate::metrics::EdgeMetricsTracker;
use futures_util::{SinkExt, StreamExt};
use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{DigitallySignedStruct, Error as TlsError, SignatureScheme};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::env;
use std::path::Path;
use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use tokio::sync::{mpsc, oneshot, Mutex};
use tokio::time::timeout;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::header::{HeaderName, HeaderValue};
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::Connector;

/// Custom TLS verifier supporting Hub self-signed certificates (mirrors Python `ssl.CERT_NONE`).
#[derive(Debug)]
struct NoCertVerifier;

impl ServerCertVerifier for NoCertVerifier {
    fn verify_server_cert(
        &self,
        _end_entity: &CertificateDer<'_>,
        _intermediates: &[CertificateDer<'_>],
        _server_name: &ServerName<'_>,
        _ocsp_response: &[u8],
        _now: UnixTime,
    ) -> Result<ServerCertVerified, TlsError> {
        Ok(ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, TlsError> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn verify_tls13_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, TlsError> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        vec![
            SignatureScheme::RSA_PKCS1_SHA256,
            SignatureScheme::RSA_PKCS1_SHA384,
            SignatureScheme::RSA_PKCS1_SHA512,
            SignatureScheme::ECDSA_NISTP256_SHA256,
            SignatureScheme::ECDSA_NISTP384_SHA384,
            SignatureScheme::ECDSA_NISTP521_SHA512,
            SignatureScheme::RSA_PSS_SHA256,
            SignatureScheme::RSA_PSS_SHA384,
            SignatureScheme::RSA_PSS_SHA512,
            SignatureScheme::ED25519,
        ]
    }
}

fn build_insecure_tls_connector() -> Connector {
    let cfg = rustls::ClientConfig::builder()
        .dangerous()
        .with_custom_certificate_verifier(Arc::new(NoCertVerifier))
        .with_no_client_auth();
    Connector::Rustls(Arc::new(cfg))
}

pub async fn run_tunnel_client(
    tunnel_url: String,
    headers: HashMap<String, String>,
    mut handshake_payload: Value,
    cdp_port: u16,
    data_dir: &Path,
    metrics: Arc<EdgeMetricsTracker>,
    http_client: reqwest::Client,
) {
    let is_wss = tunnel_url.starts_with("wss://");
    let metrics_interval = env::var("METRICS_REPORT_INTERVAL_SECONDS")
        .ok()
        .and_then(|s| s.parse::<u64>().ok())
        .unwrap_or(10)
        .max(5);

    let mut backoff_sec: u64 = 2;

    loop {
        if let Some(latest_ticket) = load_session_ticket(data_dir) {
            if let Some(obj) = handshake_payload.as_object_mut() {
                obj.insert("session_ticket".to_string(), Value::String(latest_ticket));
            }
        }

        println!("🔌 [Tunnel] 正在建立反向 WebSocket 隧道: {} ...", tunnel_url);

        let mut req = match tunnel_url.as_str().into_client_request() {
            Ok(r) => r,
            Err(e) => {
                println!("❌ [Tunnel] 无效隧道 URL ({}): {}", tunnel_url, e);
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
                backoff_sec = (backoff_sec * 2).min(30);
                continue;
            }
        };

        for (k, v) in &headers {
            if let (Ok(hn), Ok(hv)) = (
                HeaderName::from_bytes(k.as_bytes()),
                HeaderValue::from_str(v),
            ) {
                req.headers_mut().insert(hn, hv);
            }
        }

        let mut ws_cfg = WebSocketConfig::default();
        ws_cfg.max_message_size = Some(100 * 1024 * 1024);
        ws_cfg.max_frame_size = Some(100 * 1024 * 1024);

        let connector = if is_wss {
            Some(build_insecure_tls_connector())
        } else {
            None
        };

        let dial_start = Instant::now();
        let connect_res = timeout(
            Duration::from_secs(10),
            tokio_tungstenite::connect_async_tls_with_config(req, Some(ws_cfg), true, connector),
        )
        .await;

        let ws_stream = match connect_res {
            Ok(Ok((ws, _))) => ws,
            Ok(Err(e)) => {
                println!(
                    "⚠️ [Tunnel 异常中断] {}，将在 {} 秒后自动重连...",
                    e, backoff_sec
                );
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
                backoff_sec = (backoff_sec * 2).min(30);
                continue;
            }
            Err(_) => {
                println!(
                    "⚠️ [Tunnel 连接超时] 将在 {} 秒后自动重连...",
                    backoff_sec
                );
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
                backoff_sec = (backoff_sec * 2).min(30);
                continue;
            }
        };

        let connected_at = Instant::now();
        println!(
            "✅ [Tunnel] 底层隧道建立成功 (握手耗时 {}ms)！正在上传节点身份与网络信息...",
            dial_start.elapsed().as_millis()
        );
        let (mut ws_write, mut ws_read) = ws_stream.split();

        if let Err(e) = ws_write
            .send(Message::Text(handshake_payload.to_string().into()))
            .await
        {
            println!("⚠️ [Tunnel] 握手发送失败: {}，{}s 后重连...", e, backoff_sec);
            tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
            backoff_sec = (backoff_sec * 2).min(30);
            continue;
        }

        let raw_resp = match timeout(Duration::from_secs(10), ws_read.next()).await {
            Ok(Some(Ok(Message::Text(txt)))) => txt.to_string(),
            Ok(other) => {
                println!(
                    "⚠️ [Tunnel] 未收到预期握手文本应答 ({:?})，{}s 后重连...",
                    other.map(|r| r.is_ok()),
                    backoff_sec
                );
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
                backoff_sec = (backoff_sec * 2).min(30);
                continue;
            }
            Err(_) => {
                println!("⚠️ [Tunnel] 等待 Hub 握手应答超时，{}s 后重连...", backoff_sec);
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
                backoff_sec = (backoff_sec * 2).min(30);
                continue;
            }
        };

        println!("📥 [Hub 握手应答] {}", raw_resp);
        let resp: Value = serde_json::from_str(&raw_resp).unwrap_or_else(|_| json!({}));
        let status = resp.get("status").and_then(Value::as_str).unwrap_or("");

        if let Some(ticket) = resp.get("session_ticket").and_then(Value::as_str) {
            save_session_ticket(data_dir, Some(ticket));
        }

        if resp.get("network_mode").is_some() {
            println!(
                "🧭 [网络判定回传] network_mode={} | profile={} | recommended={}",
                resp.get("network_mode")
                    .and_then(Value::as_str)
                    .unwrap_or(""),
                resp.get("network_profile")
                    .and_then(Value::as_str)
                    .unwrap_or(""),
                resp.get("recommended_endpoint")
                    .and_then(Value::as_str)
                    .unwrap_or("null")
            );
        }

        match status {
            "ok" => {
                println!("🎉 [认证放行] 节点已被 Hub 信任放行！WSS 反向长连通道就绪！");
                backoff_sec = 2;
            }
            "pending_tofu" => {
                println!("⏳ [TOFU 隔离] 节点已接入待审队列，等待管理员在后台点击 [认领并信任] ...");
            }
            "denied" => {
                println!(
                    "❌ [准入拒绝] Hub 拒绝接入: {}，10 秒后重试...",
                    resp.get("reason").and_then(Value::as_str).unwrap_or("")
                );
                let _ = ws_write.close().await;
                tokio::time::sleep(Duration::from_secs(10)).await;
                continue;
            }
            _ => {}
        }

        let (out_tx, mut out_rx) = mpsc::unbounded_channel::<String>();
        let (write_err_tx, mut write_err_rx) = oneshot::channel::<String>();
        let ws_streams: StreamMap = Arc::new(Mutex::new(HashMap::new()));
        let last_rtt_ms = Arc::new(AtomicI64::new(0));
        let logged_first_rtt = Arc::new(AtomicI64::new(0));

        let writer_task = tokio::spawn(async move {
            while let Some(msg) = out_rx.recv().await {
                match tokio::time::timeout(
                    Duration::from_secs(15),
                    ws_write.send(Message::Text(msg.into())),
                )
                .await
                {
                    Ok(Ok(())) => {}
                    Ok(Err(e)) => {
                        let _ = write_err_tx.send(format!("写入失败: {}", e));
                        break;
                    }
                    Err(_) => {
                        let _ = write_err_tx.send("写入超时 (15s)".to_string());
                        break;
                    }
                }
            }
        });

        let hb_tx = out_tx.clone();
        let hb_rtt = last_rtt_ms.clone();
        let heartbeat_task = tokio::spawn(async move {
            let mut interval = tokio::time::interval(Duration::from_secs(5));
            interval.tick().await;
            loop {
                interval.tick().await;
                let now_ms = SystemTime::now()
                    .duration_since(UNIX_EPOCH)
                    .map(|d| d.as_millis() as u64)
                    .unwrap_or(0);
                let mut ping_msg = json!({
                    "action": "ping",
                    "client_ts_ms": now_ms,
                });
                let rtt = hb_rtt.load(Ordering::Relaxed);
                if rtt > 0 {
                    ping_msg["latency_ms"] = json!(rtt);
                }
                if hb_tx.send(ping_msg.to_string()).is_err() {
                    break;
                }
            }
        });

        let rep_tx = out_tx.clone();
        let rep_metrics = metrics.clone();
        let rep_rtt = last_rtt_ms.clone();
        let reporter_task = tokio::spawn(async move {
            let mut interval = tokio::time::interval(Duration::from_secs(metrics_interval));
            interval.tick().await;
            loop {
                interval.tick().await;
                let (mut payload, snap) = rep_metrics.sample_report();
                let rtt = rep_rtt.load(Ordering::Relaxed);
                if rtt > 0 {
                    if let Some(obj) = payload.as_object_mut() {
                        obj.insert("latency_ms".to_string(), json!(rtt));
                    }
                }
                if rep_tx.send(payload.to_string()).is_err() {
                    break;
                }
                rep_metrics.commit(snap);
            }
        });

        let mut disconnect_reason = "未知原因".to_string();
        loop {
            let next_item = tokio::select! {
                w_err = &mut write_err_rx => {
                    disconnect_reason = w_err.unwrap_or_else(|_| "写入任务异常退出".to_string());
                    break;
                }
                res = tokio::time::timeout(Duration::from_secs(60), ws_read.next()) => {
                    match res {
                        Ok(Some(it)) => it,
                        Ok(None) => {
                            disconnect_reason = "对端关闭连接 (EOF / TCP 断开)".to_string();
                            break;
                        }
                        Err(_) => {
                            disconnect_reason = "60s 未收到 Hub 数据或心跳应答 (半开连接超时)".to_string();
                            break;
                        }
                    }
                }
            };
            match next_item {
                Ok(Message::Text(txt)) => {
                    let s = txt.to_string();
                    if s.contains("\"status\":\"approved\"") || s.contains("\"status\": \"approved\"")
                    {
                        if let Ok(app_msg) = serde_json::from_str::<Value>(&s) {
                            if let Some(ticket) =
                                app_msg.get("session_ticket").and_then(Value::as_str)
                            {
                                save_session_ticket(data_dir, Some(ticket));
                            }
                        }
                        println!(
                            "✨ [TOFU 审核通过] 管理员已在后台批准该节点，正式激活业务通信！"
                        );
                        continue;
                    }
                    if s == "pong" || s.contains("\"type\":\"pong\"") || s.contains("\"type\": \"pong\"") {
                        if let Ok(pong_msg) = serde_json::from_str::<Value>(&s) {
                            if let Some(sent_ms) = pong_msg.get("client_ts_ms").and_then(Value::as_u64) {
                                let now_ms = SystemTime::now()
                                    .duration_since(UNIX_EPOCH)
                                    .map(|d| d.as_millis() as u64)
                                    .unwrap_or(0);
                                if now_ms >= sent_ms {
                                    let raw_rtt = (now_ms - sent_ms) as i64;
                                    if raw_rtt < 60_000 {
                                        let rtt = raw_rtt.max(1);
                                        let prev = last_rtt_ms.load(Ordering::Relaxed);
                                        let smoothed = if prev > 0 {
                                            (prev * 6 + rtt * 4 + 5) / 10
                                        } else {
                                            rtt
                                        };
                                        last_rtt_ms.store(smoothed, Ordering::Relaxed);
                                        if logged_first_rtt.swap(1, Ordering::Relaxed) == 0 {
                                            println!("📶 [Tunnel] 首次心跳 RTT 测得: {}ms", rtt);
                                        }
                                    }
                                }
                            }
                        }
                        continue;
                    }
                    if s.contains("\"type\":\"ping\"") || s.contains("\"type\": \"ping\"") {
                        if let Ok(ping_msg) = serde_json::from_str::<Value>(&s) {
                            let mut pong = json!({
                                "type": "pong",
                                "ts": SystemTime::now()
                                    .duration_since(UNIX_EPOCH)
                                    .map(|d| d.as_secs())
                                    .unwrap_or(0),
                            });
                            if let Some(ts_ns) = ping_msg.get("server_ts_ns") {
                                pong["server_ts_ns"] = ts_ns.clone();
                            }
                            if let Some(ts_ms) = ping_msg.get("client_ts_ms") {
                                pong["client_ts_ms"] = ts_ms.clone();
                            }
                            let _ = out_tx.send(pong.to_string());
                            continue;
                        }
                    }
                    tokio::spawn(handle_cdp_command(
                        out_tx.clone(),
                        http_client.clone(),
                        cdp_port,
                        s,
                        ws_streams.clone(),
                        metrics.clone(),
                    ));
                }
                Ok(Message::Ping(_)) | Ok(Message::Pong(_)) => continue,
                Ok(Message::Close(frame)) => {
                    disconnect_reason = match frame {
                        Some(cf) => format!("收到关闭帧 (code={:?}, reason={})", cf.code, cf.reason),
                        None => "收到关闭帧 (无状态码/原因)".to_string(),
                    };
                    break;
                }
                Err(e) => {
                    disconnect_reason = format!("读取异常: {}", e);
                    break;
                }
                _ => {}
            }
        }

        heartbeat_task.abort();
        reporter_task.abort();
        writer_task.abort();
        let mut guard = ws_streams.lock().await;
        for (_, tx) in guard.drain() {
            let _ = tx.send(None);
        }

        println!(
            "⚠️ [Tunnel 断开] 原因: {} (本次持续 {}s)，将在 {} 秒后自动重连...",
            disconnect_reason,
            connected_at.elapsed().as_secs(),
            backoff_sec
        );
        tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
        backoff_sec = (backoff_sec * 2).min(30);
    }
}
