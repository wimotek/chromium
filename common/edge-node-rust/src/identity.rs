use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use base64::Engine;
use rand::RngCore;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::env;
use std::fs;
use std::net::{IpAddr, UdpSocket};
use std::path::Path;
use std::time::Duration;
use uuid::Uuid;

#[cfg(unix)]
use std::os::unix::fs::PermissionsExt;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NodeIdentity {
    pub node_uuid: String,
    pub fingerprint: String,
    pub edge_wss_secret: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NodeEndpoints {
    pub public_ipv4: Option<String>,
    pub public_ipv4_port: Option<u16>,
    pub public_ipv6: Option<String>,
    pub public_ipv6_port: Option<u16>,
}

fn generate_urlsafe_secret(num_bytes: usize) -> String {
    let mut buf = vec![0u8; num_bytes];
    rand::thread_rng().fill_bytes(&mut buf);
    URL_SAFE_NO_PAD.encode(buf)
}

fn set_mode_600(path: &Path) {
    #[cfg(unix)]
    {
        let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
    }
}

pub fn detect_egress_ip(is_ipv6: bool) -> Option<String> {
    let (bind_addr, target) = if is_ipv6 {
        ("[::]:0", "[2001:4860:4860::8888]:80")
    } else {
        ("0.0.0.0:0", "8.8.8.8:80")
    };

    let sock = UdpSocket::bind(bind_addr).ok()?;
    let _ = sock.set_read_timeout(Some(Duration::from_millis(500)));
    sock.connect(target).ok()?;
    let local_ip = sock.local_addr().ok()?.ip();
    if local_ip.is_loopback() || local_ip.is_unspecified() {
        return None;
    }
    Some(local_ip.to_string())
}

pub async fn detect_public_ipv4_http(client: &reqwest::Client) -> Option<String> {
    for url in ["https://api.ipify.org", "http://icanhazip.com"] {
        if let Ok(resp) = client
            .get(url)
            .timeout(Duration::from_millis(1800))
            .send()
            .await
        {
            if resp.status().is_success() {
                if let Ok(text) = resp.text().await {
                    let ip = text.trim();
                    if let Ok(IpAddr::V4(_)) = ip.parse::<IpAddr>() {
                        return Some(ip.to_string());
                    }
                }
            }
        }
    }
    None
}

pub fn ensure_identity(data_dir: &Path) -> NodeIdentity {
    let _ = fs::create_dir_all(data_dir);
    let id_file = data_dir.join(".edge_identity.json");
    let env_name = env::var("NODE_NAME").unwrap_or_default().trim().to_string();

    if id_file.exists() {
        if let Ok(raw) = fs::read_to_string(&id_file) {
            if let Ok(mut parsed) = serde_json::from_str::<NodeIdentity>(&raw) {
                let name_matches = env_name.is_empty() || parsed.node_uuid == env_name;
                if name_matches && !parsed.node_uuid.is_empty() && !parsed.fingerprint.is_empty() {
                    if parsed.edge_wss_secret.trim().is_empty() {
                        parsed.edge_wss_secret = generate_urlsafe_secret(32);
                        if let Ok(serialized) = serde_json::to_string(&parsed) {
                            let _ = fs::write(&id_file, serialized);
                            set_mode_600(&id_file);
                        }
                    }
                    return parsed;
                }
            }
        }
    }

    let node_uuid = if !env_name.is_empty() {
        env_name
    } else if let Some(ip) = detect_egress_ip(false) {
        format!("Node-{}", ip)
    } else {
        let host = fs::read_to_string("/etc/hostname")
            .unwrap_or_default()
            .trim()
            .to_string();
        if !host.is_empty() {
            format!("Node-{}", &host[..host.len().min(8)])
        } else {
            let short = Uuid::new_v4().simple().to_string();
            format!("Node-{}", &short[..8])
        }
    };

    let raw_key = format!("{}-{}", node_uuid, Uuid::new_v4());
    let mut hasher = Sha256::new();
    hasher.update(raw_key.as_bytes());
    let digest = hex::encode(hasher.finalize());
    let fingerprint = format!("sha256:{}", &digest[..32]);
    let edge_wss_secret = generate_urlsafe_secret(32);

    let ident = NodeIdentity {
        node_uuid,
        fingerprint,
        edge_wss_secret,
    };

    if let Ok(serialized) = serde_json::to_string(&ident) {
        let _ = fs::write(&id_file, serialized);
        set_mode_600(&id_file);
    }

    ident
}

pub fn load_session_ticket(data_dir: &Path) -> Option<String> {
    let ticket_file = data_dir.join(".edge_session_ticket");
    let val = fs::read_to_string(ticket_file).ok()?;
    let trimmed = val.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}

pub fn save_session_ticket(data_dir: &Path, ticket: Option<&str>) {
    let Some(t) = ticket.map(str::trim).filter(|s| !s.is_empty()) else {
        return;
    };
    let ticket_file = data_dir.join(".edge_session_ticket");
    if fs::write(&ticket_file, t).is_ok() {
        set_mode_600(&ticket_file);
    }
}

fn non_empty_env(keys: &[&str]) -> Option<String> {
    for k in keys {
        if let Ok(v) = env::var(k) {
            let trimmed = v.trim();
            if !trimmed.is_empty() {
                return Some(trimmed.to_string());
            }
        }
    }
    None
}

fn parse_port_env(keys: &[&str], default_port: u16) -> u16 {
    non_empty_env(keys)
        .and_then(|s| s.parse::<u16>().ok())
        .filter(|&p| p > 0)
        .unwrap_or(default_port)
}

pub async fn collect_node_endpoints(
    default_port: u16,
    http_client: &reqwest::Client,
) -> NodeEndpoints {
    let mut public_ipv4 = non_empty_env(&["EDGE_AGENT_PUBLIC_IPV4", "PUBLIC_IPV4"]);
    let public_ipv4_port = parse_port_env(
        &["EDGE_AGENT_PUBLIC_IPV4_PORT", "PUBLIC_IPV4_PORT"],
        default_port,
    );

    let mut public_ipv6 = non_empty_env(&["EDGE_AGENT_PUBLIC_IPV6", "PUBLIC_IPV6"]);
    let public_ipv6_port = parse_port_env(
        &["EDGE_AGENT_PUBLIC_IPV6_PORT", "PUBLIC_IPV6_PORT"],
        default_port,
    );

    let auto_detect = env::var("AUTO_DETECT_PUBLIC_IP")
        .unwrap_or_else(|_| "true".to_string())
        .trim()
        .to_lowercase();
    let do_auto = matches!(auto_detect.as_str(), "1" | "true" | "yes" | "on");

    if do_auto {
        if public_ipv4.is_none() {
            public_ipv4 = detect_public_ipv4_http(http_client)
                .await
                .or_else(|| detect_egress_ip(false));
        }
        if public_ipv6.is_none() {
            public_ipv6 = detect_egress_ip(true);
        }
    }

    NodeEndpoints {
        public_ipv4_port: public_ipv4.as_ref().map(|_| public_ipv4_port),
        public_ipv4,
        public_ipv6_port: public_ipv6.as_ref().map(|_| public_ipv6_port),
        public_ipv6,
    }
}

/// Returns `None` (smart auto), `Some(true)` (force reverse), or `Some(false)` (force public_wss).
pub fn parse_reverse_tunnel_mode() -> Option<bool> {
    let val = non_empty_env(&["REVERSE_TUNNEL", "EDGE_AGENT_REVERSE_TUNNEL"])?;
    match val.to_lowercase().as_str() {
        "auto" | "none" => None,
        "1" | "true" | "yes" | "on" | "y" => Some(true),
        "0" | "false" | "no" | "off" | "n" => Some(false),
        _ => None,
    }
}
