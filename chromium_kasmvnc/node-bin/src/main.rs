use edge_node_core::nodeboot::{
    command_exists, copy_if_missing, run_node, CertLayout, DesktopRuntime, DisplayDriver, NodeSpec,
    ProcessRegistry,
};
use std::env;
use std::fs;
use std::io::Write;
use std::path::PathBuf;
use std::process::{Command, Stdio};

struct KasmVncDriver;

impl KasmVncDriver {
    fn cert_and_key(rt: &DesktopRuntime) -> (PathBuf, PathBuf) {
        match &rt.cert_layout {
            CertLayout::SplitFiles {
                cert_path,
                key_path,
                ..
            } => (cert_path.clone(), key_path.clone()),
            CertLayout::CombinedPem { path, .. } => (path.clone(), path.clone()),
        }
    }

    fn run_kasmvncpasswd(user: &str, pw: &str, mode_flag: Option<&str>) -> bool {
        let bin = if command_exists("kasmvncpasswd") {
            "kasmvncpasswd"
        } else if command_exists("vncpasswd") {
            "vncpasswd"
        } else {
            return false;
        };
        let mut cmd = Command::new(bin);
        cmd.args(["-u", user]);
        if let Some(flag) = mode_flag {
            cmd.arg(flag);
        }
        if let Ok(mut child) = cmd
            .stdin(Stdio::piped())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
        {
            if let Some(mut stdin) = child.stdin.take() {
                let _ = stdin.write_all(format!("{}\n{}\n", pw, pw).as_bytes());
            }
            if let Ok(status) = child.wait() {
                return status.success();
            }
        }
        false
    }

    fn ensure_kasmpasswd(user: &str, pw: &str) -> bool {
        Self::run_kasmvncpasswd(user, pw, Some("-wo"))
            || Self::run_kasmvncpasswd(user, pw, Some("-w"))
            || Self::run_kasmvncpasswd(user, pw, None)
    }
}

impl DisplayDriver for KasmVncDriver {
    fn user_prepare(&self, rt: &DesktopRuntime) {
        if command_exists("fcitx5") {
            copy_if_missing(
                "/etc/xdg/fcitx5/profile",
                &rt.home_dir.join(".config/fcitx5/profile"),
                false,
            );
            copy_if_missing(
                "/etc/xdg/fcitx5/config",
                &rt.home_dir.join(".config/fcitx5/config"),
                false,
            );
        }

        // Write KasmVNC 1.3.3 standard DLP clipboard & TLS config
        let (cert, key) = Self::cert_and_key(rt);
        let yaml = format!(
            "network:\n  websocket_port: 6901\n  ssl:\n    require_ssl: true\n    pem_certificate: \"{}\"\n    pem_key: \"{}\"\ndata_loss_prevention:\n  clipboard:\n    server_to_client:\n      enabled: true\n      size: unlimited\n      primary_clipboard_enabled: false\n    client_to_server:\n      enabled: true\n      size: unlimited\n",
            cert.display(),
            key.display()
        );
        let _ = fs::write(rt.home_dir.join(".vnc/kasmvnc.yaml"), yaml);

        // Prepare ~/.kasmpasswd synchronously before PID 1 reaper starts
        let vnc_user = env::var("VNC_USER")
            .ok()
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "kasm-user".to_string());
        let vnc_pw = env::var("VNC_PASSWORD").unwrap_or_default();
        if !vnc_pw.is_empty() {
            if Self::ensure_kasmpasswd(&vnc_user, &vnc_pw) {
                println!("[KasmVNC] HTTP Basic 密码认证已启用 (User={})", vnc_user);
            } else {
                println!("[WARN] [KasmVNC] 写入 ~/.kasmpasswd 失败，将回退为无密码模式");
            }
        } else {
            // KasmVNC 1.3.3 may still require ~/.kasmpasswd to exist even when -disableBasicAuth is set
            let passwd_file = rt.home_dir.join(".kasmpasswd");
            if !passwd_file.is_file() {
                let _ = Self::ensure_kasmpasswd(&vnc_user, "kasmvnc_noauth_placeholder");
            }
            println!("[KasmVNC] VNC_PASSWORD 未设置，启用免密访问 (-disableBasicAuth)");
        }
    }

    fn spawn_vnc(&self, rt: &DesktopRuntime, procs: &ProcessRegistry) -> Option<u32> {
        let vnc_pw = env::var("VNC_PASSWORD").unwrap_or_default();
        let disable_basic_auth = vnc_pw.is_empty() || !rt.home_dir.join(".kasmpasswd").is_file();

        let (cert, key) = Self::cert_and_key(rt);
        let cert_str = cert.to_string_lossy();
        let key_str = key.to_string_lossy();
        println!("[KasmVNC] 正在拉起 Xvnc 服务 (:0, UID={})...", rt.uid);

        let mut cmd = Command::new("Xvnc");
        cmd.args([
            ":0",
            "-geometry",
            &rt.resolution,
            "-depth",
            "24",
            "-interface",
            "0.0.0.0",
            "-websocketPort",
            "6901",
            "-rfbport",
            "-1",
            "-cert",
            cert_str.as_ref(),
            "-key",
            key_str.as_ref(),
            "-sslOnly",
            "1",
            "-FrameRate",
            "30",
        ]);
        if std::path::Path::new("/usr/share/kasmvnc/www").is_dir() {
            cmd.args(["-httpd", "/usr/share/kasmvnc/www"]);
        }
        if disable_basic_auth {
            cmd.arg("-disableBasicAuth");
        }

        match cmd.spawn() {
            Ok(child) => {
                let pid = child.id();
                procs.track(Some(pid));
                Some(pid)
            }
            Err(e) => {
                eprintln!("[ERROR] [KasmVNC] 拉起 Xvnc 失败: {}", e);
                None
            }
        }
    }

    fn after_x11_ready(&self, _rt: &DesktopRuntime, procs: &ProcessRegistry) {
        if command_exists("dbus-launch") {
            if let Ok(out) = Command::new("dbus-launch")
                .arg("--sh-syntax")
                .env("DISPLAY", ":0")
                .output()
            {
                if out.status.success() {
                    let text = String::from_utf8_lossy(&out.stdout);
                    for line in text.lines() {
                        if let Some(rest) = line.strip_prefix("DBUS_SESSION_BUS_ADDRESS=") {
                            let val = rest
                                .trim_end_matches(';')
                                .trim_matches('\'')
                                .trim_matches('"');
                            if !val.is_empty() {
                                env::set_var("DBUS_SESSION_BUS_ADDRESS", val);
                            }
                        }
                    }
                }
            }
        }

        if command_exists("fcitx5") {
            if let Ok(child) = Command::new("fcitx5")
                .arg("-d")
                .env("DISPLAY", ":0")
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
            {
                procs.track(Some(child.id()));
                env::set_var("GTK_IM_MODULE", "fcitx");
                env::set_var("QT_IM_MODULE", "fcitx");
                env::set_var("XMODIFIERS", "@im=fcitx");
                env::set_var("SDL_IM_MODULE", "fcitx");
            }
        }
    }

    fn ready_banner(
        &self,
        rt: &DesktopRuntime,
        cdp_forward_port: Option<u16>,
        edge_wss_port: u16,
    ) -> String {
        match cdp_forward_port {
            Some(port) => format!(
                "[Ready] KasmVNC(UID={}) Web HTTPS :6901, Local CDP 127.0.0.1:9222, Rust CDP Forward :{}, Edge WSS :{}",
                rt.uid, port, edge_wss_port
            ),
            None => format!(
                "[Ready] KasmVNC(UID={}) Web HTTPS :6901, Local CDP 127.0.0.1:9222 (CDP转发未启用), Edge WSS :{}",
                rt.uid, edge_wss_port
            ),
        }
    }
}

fn main() {
    let spec = NodeSpec {
        edition_name: "chromium-kasmvnc",
        target_user: "kasm-user",
        default_uid: 1000,
        default_gid: 1000,
        home_dir: "/home/kasm-user",
        healthcheck_vnc_port: 6901,
        cert_layout: CertLayout::SplitFiles {
            cert_path: PathBuf::from("/etc/ssl/app/kasm.crt"),
            key_path: PathBuf::from("/etc/ssl/app/kasm.key"),
            cn: "kasm-user".to_string(),
        },
        extra_root_dirs: vec!["/etc/kasmvnc".to_string()],
        extra_chown_dirs: vec!["/etc/kasmvnc".to_string()],
        extra_user_dirs: vec!["/home/kasm-user/.config/fcitx5".to_string()],
    };

    run_node(spec, KasmVncDriver);
}
