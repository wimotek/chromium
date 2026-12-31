use edge_node_core::nodeboot::{
    command_exists, run_node, CertLayout, DesktopRuntime, DisplayDriver, NodeSpec, ProcessRegistry,
};
use std::env;
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

#[cfg(unix)]
use std::os::unix::fs::PermissionsExt;

struct EdgeNoVncDriver;

impl EdgeNoVncDriver {
    fn pem_path(rt: &DesktopRuntime) -> PathBuf {
        match &rt.cert_layout {
            CertLayout::CombinedPem { path, .. } => path.clone(),
            CertLayout::SplitFiles { cert_path, .. } => cert_path.clone(),
        }
    }
}

impl DisplayDriver for EdgeNoVncDriver {
    fn root_prepare(&self, _spec: &NodeSpec) {
        let vnc_html = Path::new("/usr/share/novnc/vnc.html");
        let idx_html = Path::new("/usr/share/novnc/index.html");
        if vnc_html.is_file() {
            let _ = fs::remove_file(idx_html);
            let _ = fs::hard_link(vnc_html, idx_html);
        }
    }

    fn user_prepare(&self, rt: &DesktopRuntime) {
        if let Ok(pw) = env::var("VNC_PASSWORD") {
            if !pw.is_empty() && command_exists("vncpasswd") {
                if let Ok(mut child) = Command::new("vncpasswd")
                    .arg("-f")
                    .stdin(Stdio::piped())
                    .stdout(Stdio::piped())
                    .stderr(Stdio::null())
                    .spawn()
                {
                    if let Some(mut stdin) = child.stdin.take() {
                        let _ = stdin.write_all(format!("{}\n", pw).as_bytes());
                    }
                    if let Ok(out) = child.wait_with_output() {
                        if out.status.success() && !out.stdout.is_empty() {
                            let pw_path = rt.home_dir.join(".vnc/passwd");
                            if fs::write(&pw_path, &out.stdout).is_ok() {
                                #[cfg(unix)]
                                {
                                    let _ = fs::set_permissions(
                                        &pw_path,
                                        fs::Permissions::from_mode(0o600),
                                    );
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    fn spawn_vnc(&self, rt: &DesktopRuntime, procs: &ProcessRegistry) -> Option<u32> {
        let pw_path = rt.home_dir.join(".vnc/passwd");
        let has_pw = env::var("VNC_PASSWORD")
            .map(|p| !p.is_empty())
            .unwrap_or(false)
            && pw_path.is_file();

        let auth_args: Vec<String> = if has_pw {
            vec![
                "-SecurityTypes".into(),
                "VncAuth".into(),
                "-PasswordFile".into(),
                pw_path.to_string_lossy().into_owned(),
            ]
        } else {
            vec!["-SecurityTypes".into(), "None".into()]
        };

        let mut cmd = Command::new("Xvnc");
        cmd.args([":0", "-geometry", &rt.resolution, "-depth", "24"]);
        cmd.args(&auth_args);
        cmd.args([
            "-AcceptCutText=1",
            "-SendCutText=1",
            "-SendPrimary=0",
            "-SetPrimary=1",
        ]);
        match cmd.spawn() {
            Ok(child) => {
                let pid = child.id();
                procs.track(Some(pid));
                Some(pid)
            }
            Err(e) => {
                eprintln!("[ERROR] [Edge/noVNC] 拉起 Xvnc 失败: {}", e);
                None
            }
        }
    }

    fn after_x11_ready(&self, rt: &DesktopRuntime, procs: &ProcessRegistry) {
        if command_exists("vncconfig") {
            if let Ok(child) = Command::new("vncconfig")
                .arg("-nowin")
                .env("DISPLAY", ":0")
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
            {
                procs.track(Some(child.id()));
            }
        }

        if let Ok(child) = Command::new("/usr/share/novnc/utils/novnc_proxy")
            .args([
                "--vnc",
                "127.0.0.1:5900",
                "--listen",
                "6080",
                "--web",
                "/usr/share/novnc",
            ])
            .spawn()
        {
            procs.track(Some(child.id()));
        }

        let pem = Self::pem_path(rt);
        if pem.is_file() {
            let pem_str = pem.to_string_lossy();
            if let Ok(child) = Command::new("/usr/share/novnc/utils/novnc_proxy")
                .args([
                    "--vnc",
                    "127.0.0.1:5900",
                    "--listen",
                    "6443",
                    "--cert",
                    pem_str.as_ref(),
                    "--web",
                    "/usr/share/novnc",
                ])
                .spawn()
            {
                procs.track(Some(child.id()));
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
                "[Ready] Microsoft Edge noVNC(UID={}) HTTP :6080, HTTPS :6443, Local CDP 127.0.0.1:9222, Rust CDP Forward :{}, Edge WSS :{}",
                rt.uid, port, edge_wss_port
            ),
            None => format!(
                "[Ready] Microsoft Edge noVNC(UID={}) HTTP :6080, HTTPS :6443, Local CDP 127.0.0.1:9222 (CDP转发未启用), Edge WSS :{}",
                rt.uid, edge_wss_port
            ),
        }
    }
}

fn main() {
    let spec = NodeSpec {
        edition_name: "chromium-edge",
        target_user: "appuser",
        default_uid: 1000,
        default_gid: 1000,
        home_dir: "/home/appuser",
        healthcheck_vnc_port: 6080,
        cert_layout: CertLayout::CombinedPem {
            path: PathBuf::from("/etc/ssl/app/novnc.pem"),
            cn: "edge-novnc".to_string(),
        },
        extra_root_dirs: vec![
            "/usr/share/novnc".to_string(),
            "/etc/opt/edge/policies/managed".to_string(),
        ],
        extra_chown_dirs: Vec::new(),
        extra_user_dirs: Vec::new(),
    };

    run_node(spec, EdgeNoVncDriver);
}
