use crate::cdp::{handle_cdp_command, StreamMap};
use crate::metrics::EdgeMetricsTracker;
use futures_util::{SinkExt, StreamExt};
use rustls::pki_types::{CertificateDer, PrivateKeyDer};
use socket2::{Domain, Protocol, Socket, Type};
use std::collections::HashMap;
use std::env;
use std::fs;
use std::io::BufReader;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};
use std::path::Path;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use subtle::ConstantTimeEq;
use tokio::net::TcpListener;
use tokio::sync::{mpsc, watch, Mutex};
use tokio_rustls::TlsAcceptor;
use tokio_tungstenite::tungstenite::handshake::server::{ErrorResponse, Request, Response};
use tokio_tungstenite::tungstenite::http::StatusCode;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::Message;

#[cfg(unix)]
use std::os::unix::fs::PermissionsExt;

pub struct PublicWssHandle {
    shutdown_tx: watch::Sender<bool>,
    tasks: Vec<tokio::task::JoinHandle<()>>,
}

impl PublicWssHandle {
    pub async fn stop(self) {
        let _ = self.shutdown_tx.send(true);
        for task in self.tasks {
            task.abort();
        }
    }
}

fn ct_equal(a: &str, b: &str) -> bool {
    let ab = a.as_bytes();
    let bb = b.as_bytes();
    ab.len() == bb.len() && bool::from(ab.ct_eq(bb))
}

fn load_certs_and_key_from_pem(
    cert_pem: &[u8],
    key_pem: &[u8],
) -> Result<(Vec<CertificateDer<'static>>, PrivateKeyDer<'static>), String> {
    let mut cert_reader = BufReader::new(cert_pem);
    let certs: Vec<CertificateDer<'static>> = rustls_pemfile::certs(&mut cert_reader)
        .collect::<Result<Vec<_>, _>>()
        .map_err(|e| format!("parse cert PEM failed: {}", e))?;

    if certs.is_empty() {
        return Err("no certificates found in PEM".to_string());
    }

    let mut key_reader = BufReader::new(key_pem);
    let key = rustls_pemfile::private_key(&mut key_reader)
        .map_err(|e| format!("parse private key PEM failed: {}", e))?
        .ok_or_else(|| "no private key found in PEM".to_string())?;

    Ok((certs, key))
}

fn resolve_node_tls_config(data_dir: &Path) -> Result<Arc<rustls::ServerConfig>, String> {
    let novnc_pem = Path::new("/etc/ssl/app/novnc.pem");
    let kasm_crt = Path::new("/etc/ssl/app/kasm.crt");
    let kasm_key = Path::new("/etc/ssl/app/kasm.key");

    let (certs, key) = if novnc_pem.exists() {
        let raw = fs::read(novnc_pem).map_err(|e| e.to_string())?;
        load_certs_and_key_from_pem(&raw, &raw)?
    } else if kasm_crt.exists() && kasm_key.exists() {
        let c = fs::read(kasm_crt).map_err(|e| e.to_string())?;
        let k = fs::read(kasm_key).map_err(|e| e.to_string())?;
        load_certs_and_key_from_pem(&c, &k)?
    } else {
        let fallback_pem = data_dir.join(".edge_wss.pem");
        let raw = if fallback_pem.exists()
            && fs::metadata(&fallback_pem).map(|m| m.len()).unwrap_or(0) > 0
        {
            fs::read(&fallback_pem).map_err(|e| e.to_string())?
        } else {
            let ck = rcgen::generate_simple_self_signed(vec![
                "edge-wss".to_string(),
                "localhost".to_string(),
                "127.0.0.1".to_string(),
            ])
            .map_err(|e| format!("rcgen self-signed cert failed: {}", e))?;
            let combined = format!("{}\n{}", ck.cert.pem(), ck.key_pair.serialize_pem());
            let _ = fs::create_dir_all(data_dir);
            let _ = fs::write(&fallback_pem, combined.as_bytes());
            #[cfg(unix)]
            {
                let _ = fs::set_permissions(&fallback_pem, fs::Permissions::from_mode(0o600));
            }
            combined.into_bytes()
        };
        load_certs_and_key_from_pem(&raw, &raw)?
    };

    let cfg = rustls::ServerConfig::builder()
        .with_no_client_auth()
        .with_single_cert(certs, key)
        .map_err(|e| format!("build rustls ServerConfig failed: {}", e))?;

    Ok(Arc::new(cfg))
}

fn bind_tcp_socket(addr: SocketAddr, v6_only: Option<bool>) -> Result<TcpListener, String> {
    let domain = match addr {
        SocketAddr::V4(_) => Domain::IPV4,
        SocketAddr::V6(_) => Domain::IPV6,
    };
    let sock = Socket::new(domain, Type::STREAM, Some(Protocol::TCP))
        .map_err(|e| format!("socket create failed: {}", e))?;
    sock.set_reuse_address(true)
        .map_err(|e| format!("SO_REUSEADDR failed: {}", e))?;
    if let Some(only) = v6_only {
        sock.set_only_v6(only)
            .map_err(|e| format!("IPV6_V6ONLY({}) failed: {}", only, e))?;
    }
    sock.bind(&addr.into())
        .map_err(|e| format!("bind {} failed: {}", addr, e))?;
    sock.listen(1024)
        .map_err(|e| format!("listen {} failed: {}", addr, e))?;
    sock.set_nonblocking(true)
        .map_err(|e| format!("nonblocking failed: {}", e))?;

    let std_listener: std::net::TcpListener = sock.into();
    TcpListener::from_std(std_listener).map_err(|e| format!("tokio TcpListener failed: {}", e))
}

fn create_dualstack_listeners(host: &str, port: u16) -> Result<Vec<TcpListener>, String> {
    let normalized = host.trim().trim_matches(|c| c == '[' || c == ']');
    if !matches!(normalized, "" | "::" | "auto" | "dual") {
        let ip: IpAddr = normalized
            .parse()
            .map_err(|e| format!("invalid EDGE_WSS_HOST '{}': {}", normalized, e))?;
        return Ok(vec![bind_tcp_socket(SocketAddr::new(ip, port), None)?]);
    }

    let v6_any = SocketAddr::new(IpAddr::V6(Ipv6Addr::UNSPECIFIED), port);
    if let Ok(dual) = bind_tcp_socket(v6_any, Some(false)) {
        return Ok(vec![dual]);
    }

    let v4_any = SocketAddr::new(IpAddr::V4(Ipv4Addr::UNSPECIFIED), port);
    if let (Ok(l4), Ok(l6)) = (
        bind_tcp_socket(v4_any, None),
        bind_tcp_socket(v6_any, Some(true)),
    ) {
        return Ok(vec![l4, l6]);
    }

    Ok(vec![bind_tcp_socket(v4_any, None)?])
}

fn now_secs() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

pub async fn start_public_wss_servers(
    host: &str,
    port: u16,
    cdp_port: u16,
    edge_wss_secret: String,
    join_token: Option<String>,
    data_dir: &Path,
    last_inbound: Arc<AtomicU64>,
    metrics: Arc<EdgeMetricsTracker>,
    http_client: reqwest::Client,
) -> Result<PublicWssHandle, String> {
    let tls_cfg = resolve_node_tls_config(data_dir)?;
    let acceptor = TlsAcceptor::from(tls_cfg);
    let listeners = create_dualstack_listeners(host, port)?;

    let addrs: Vec<String> = listeners
        .iter()
        .filter_map(|l| l.local_addr().ok().map(|a| a.to_string()))
        .collect();
    println!(
        "🛡️ [Edge WSS Server] 已就绪（Rust 原生双栈 TLS+密钥鉴权）: {:?}",
        addrs
    );

    let (shutdown_tx, shutdown_rx) = watch::channel(false);
    let mut tasks = Vec::new();
    let metrics_interval = env::var("METRICS_REPORT_INTERVAL_SECONDS")
        .ok()
        .and_then(|s| s.parse::<u64>().ok())
        .unwrap_or(10)
        .max(5);

    for listener in listeners {
        let acceptor = acceptor.clone();
        let secret = edge_wss_secret.clone();
        let jtok = join_token.clone();
        let last_in = last_inbound.clone();
        let metrics = metrics.clone();
        let http_client = http_client.clone();
        let mut rx = shutdown_rx.clone();

        let task = tokio::spawn(async move {
            loop {
                tokio::select! {
                    _ = rx.changed() => {
                        if *rx.borrow() {
                            break;
                        }
                    }
                    accepted = listener.accept() => {
                        let Ok((stream, _peer)) = accepted else { continue; };
                        let acceptor = acceptor.clone();
                        let secret = secret.clone();
                        let jtok = jtok.clone();
                        let last_in = last_in.clone();
                        let metrics = metrics.clone();
                        let http_client = http_client.clone();

                        tokio::spawn(async move {
                            let Ok(tls_stream) = acceptor.accept(stream).await else {
                                return;
                            };

                            let mut ws_cfg = WebSocketConfig::default();
                            ws_cfg.max_message_size = Some(100 * 1024 * 1024);
                            ws_cfg.max_frame_size = Some(100 * 1024 * 1024);

                            let ws_res = tokio_tungstenite::accept_hdr_async_with_config(
                                tls_stream,
                                |req: &Request, resp: Response| -> Result<Response, ErrorResponse> {
                                    let hdr = req.headers();
                                    let presented_edge = hdr
                                        .get("x-edge-auth")
                                        .and_then(|v| v.to_str().ok())
                                        .unwrap_or("")
                                        .trim();
                                    let mut presented_bearer = hdr
                                        .get("authorization")
                                        .and_then(|v| v.to_str().ok())
                                        .unwrap_or("")
                                        .trim();
                                    if presented_bearer.len() >= 7
                                        && presented_bearer[..7].eq_ignore_ascii_case("bearer ")
                                    {
                                        presented_bearer = presented_bearer[7..].trim();
                                    }
                                    let presented_join = hdr
                                        .get("x-join-token")
                                        .and_then(|v| v.to_str().ok())
                                        .unwrap_or("")
                                        .trim();

                                    let mut ok = false;
                                    if !presented_edge.is_empty() && ct_equal(presented_edge, &secret) {
                                        ok = true;
                                    } else if !presented_bearer.is_empty() && ct_equal(presented_bearer, &secret) {
                                        ok = true;
                                    } else if let Some(ref jt) = jtok {
                                        if !presented_join.is_empty() && ct_equal(presented_join, jt) {
                                            ok = true;
                                        }
                                    }

                                    if ok {
                                        Ok(resp)
                                    } else {
                                        let err_resp = tokio_tungstenite::tungstenite::http::Response::builder()
                                            .status(StatusCode::UNAUTHORIZED)
                                            .body(Some("Unauthorized Edge WSS Client".to_string()))
                                            .unwrap();
                                        Err(err_resp)
                                    }
                                },
                                Some(ws_cfg),
                            ).await;

                            let Ok(ws_stream) = ws_res else { return; };

                            last_in.store(now_secs(), Ordering::Relaxed);
                            let connected_at = std::time::Instant::now();
                            println!("🔐 [Edge WSS Server] Hub 鉴权直连已建立！正在桥接本地 127.0.0.1:{} ...", cdp_port);

                            let (mut ws_write, mut ws_read) = ws_stream.split();
                            let (out_tx, mut out_rx) = mpsc::unbounded_channel::<String>();
                            let (write_err_tx, mut write_err_rx) = tokio::sync::oneshot::channel::<String>();
                            let ws_streams: StreamMap = Arc::new(Mutex::new(HashMap::new()));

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

                            let reporter_tx = out_tx.clone();
                            let reporter_metrics = metrics.clone();
                            let reporter_task = tokio::spawn(async move {
                                let mut interval = tokio::time::interval(Duration::from_secs(metrics_interval));
                                interval.tick().await;
                                loop {
                                    interval.tick().await;
                                    let (payload, snap) = reporter_metrics.sample_report();
                                    if reporter_tx.send(payload.to_string()).is_err() {
                                        break;
                                    }
                                    reporter_metrics.commit(snap);
                                }
                            });

                            let mut disconnect_reason = "未知原因".to_string();
                            loop {
                                let item = tokio::select! {
                                    w_err = &mut write_err_rx => {
                                        disconnect_reason = w_err.unwrap_or_else(|_| "写入任务异常退出".to_string());
                                        break;
                                    }
                                    res = tokio::time::timeout(Duration::from_secs(90), ws_read.next()) => {
                                        match res {
                                            Ok(Some(it)) => it,
                                            Ok(None) => {
                                                disconnect_reason = "对端关闭连接 (EOF / TCP 断开)".to_string();
                                                break;
                                            }
                                            Err(_) => {
                                                disconnect_reason = "90s 未收到 Hub 数据或心跳".to_string();
                                                break;
                                            }
                                        }
                                    }
                                };
                                match item {
                                    Ok(Message::Text(txt)) => {
                                        last_in.store(now_secs(), Ordering::Relaxed);
                                        let s = txt.to_string();
                                        if s == "pong" || s.contains("\"type\":\"pong\"") || s.contains("\"type\": \"pong\"") {
                                            continue;
                                        }
                                        if s.contains("\"type\":\"ping\"") || s.contains("\"type\": \"ping\"") {
                                            if let Ok(ping_msg) = serde_json::from_str::<serde_json::Value>(&s) {
                                                let mut pong = serde_json::json!({
                                                    "type": "pong",
                                                    "ts": now_secs(),
                                                });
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
                                    Ok(Message::Ping(_)) | Ok(Message::Pong(_)) => {
                                        last_in.store(now_secs(), Ordering::Relaxed);
                                    }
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

                            println!(
                                "ℹ️ [Edge WSS Server] Hub 直连会话断开: {} (持续 {}s)",
                                disconnect_reason,
                                connected_at.elapsed().as_secs()
                            );
                            reporter_task.abort();
                            writer_task.abort();
                            let mut guard = ws_streams.lock().await;
                            for (_, tx) in guard.drain() {
                                let _ = tx.send(None);
                            }
                        });
                    }
                }
            }
        });
        tasks.push(task);
    }

    Ok(PublicWssHandle { shutdown_tx, tasks })
}
