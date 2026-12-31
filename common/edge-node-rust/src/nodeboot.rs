use crate::agent;
use std::collections::{HashMap, VecDeque};
use std::env;
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::oneshot;

#[cfg(unix)]
use std::ffi::CString;
#[cfg(unix)]
use std::os::unix::ffi::OsStrExt;
#[cfg(unix)]
use std::os::unix::fs::PermissionsExt;

/// Certificate output layout required by a specific desktop display backend.
#[derive(Debug, Clone)]
pub enum CertLayout {
    /// Single combined cert+key PEM file (e.g. `/etc/ssl/app/novnc.pem`).
    CombinedPem { path: PathBuf, cn: String },
    /// Separate cert and key files (e.g. `/etc/ssl/app/kasm.crt` + `/etc/ssl/app/kasm.key`).
    SplitFiles {
        cert_path: PathBuf,
        key_path: PathBuf,
        cn: String,
    },
}

/// Static specification for a desktop node edition (noVNC / KasmVNC).
#[derive(Debug, Clone)]
pub struct NodeSpec {
    pub edition_name: &'static str,
    pub target_user: &'static str,
    pub default_uid: u32,
    pub default_gid: u32,
    pub home_dir: &'static str,
    pub healthcheck_vnc_port: u16,
    pub cert_layout: CertLayout,
    pub extra_root_dirs: Vec<String>,
    pub extra_chown_dirs: Vec<String>,
    pub extra_user_dirs: Vec<String>,
}

/// Runtime parameters resolved after privilege drop and passed to display backend hooks.
#[derive(Debug, Clone)]
pub struct DesktopRuntime {
    pub uid: u32,
    pub gid: u32,
    pub home_dir: PathBuf,
    pub resolution: String,
    pub width: u32,
    pub height: u32,
    pub chrome_res: String,
    pub chrome_pos: String,
    pub homepage: String,
    pub chrome_args: Vec<String>,
    pub extra_args: Vec<String>,
    pub cert_layout: CertLayout,
}

#[derive(Default)]
struct RegistryState {
    pids: Vec<u32>,
    waiters: HashMap<u32, oneshot::Sender<i32>>,
    recently_reaped: VecDeque<(u32, i32)>,
}

/// Tracks child processes and provides native PID 1 SIGCHLD + waitpid(-1, WNOHANG) zombie reaping
/// plus graceful SIGTERM -> wait -> SIGKILL container shutdown (replacing dumb-init).
#[derive(Clone)]
pub struct ProcessRegistry {
    is_pid1: bool,
    reaper_active: Arc<AtomicBool>,
    shutting_down: Arc<AtomicBool>,
    state: Arc<Mutex<RegistryState>>,
}

impl Default for ProcessRegistry {
    fn default() -> Self {
        #[cfg(unix)]
        let is_pid1 = std::process::id() == 1;
        #[cfg(not(unix))]
        let is_pid1 = false;

        Self {
            is_pid1,
            reaper_active: Arc::new(AtomicBool::new(false)),
            shutting_down: Arc::new(AtomicBool::new(false)),
            state: Arc::new(Mutex::new(RegistryState::default())),
        }
    }
}

impl ProcessRegistry {
    pub fn is_pid1(&self) -> bool {
        self.is_pid1
    }

    pub fn track(&self, pid: Option<u32>) {
        if let Some(p) = pid {
            if p > 1 {
                if let Ok(mut guard) = self.state.lock() {
                    if !guard.pids.contains(&p) {
                        guard.pids.push(p);
                    }
                }
            }
        }
    }

    #[cfg(unix)]
    fn decode_wait_status(status: libc::c_int) -> i32 {
        if libc::WIFEXITED(status) {
            libc::WEXITSTATUS(status)
        } else if libc::WIFSIGNALED(status) {
            128 + libc::WTERMSIG(status)
        } else {
            -1
        }
    }

    #[cfg(unix)]
    fn reap_once(&self) -> (usize, bool) {
        let mut reaped_count = 0usize;
        let mut no_children = false;

        loop {
            let mut status: libc::c_int = 0;
            let pid = unsafe { libc::waitpid(-1, &mut status, libc::WNOHANG) };
            if pid > 0 {
                reaped_count += 1;
                let pid_u32 = pid as u32;
                let code = Self::decode_wait_status(status);
                if let Ok(mut guard) = self.state.lock() {
                    guard.pids.retain(|&p| p != pid_u32);
                    if let Some(tx) = guard.waiters.remove(&pid_u32) {
                        let _ = tx.send(code);
                    } else {
                        guard.recently_reaped.push_back((pid_u32, code));
                        while guard.recently_reaped.len() > 64 {
                            guard.recently_reaped.pop_front();
                        }
                    }
                }
            } else if pid == 0 {
                break;
            } else {
                let err = std::io::Error::last_os_error().raw_os_error();
                if err == Some(libc::EINTR) {
                    continue;
                }
                if err == Some(libc::ECHILD) {
                    no_children = true;
                }
                break;
            }
        }

        (reaped_count, no_children)
    }

    /// Starts the PID 1 SIGCHLD + waitpid(-1, WNOHANG) zombie reaper task.
    /// Must be invoked once all short synchronous pre-launch commands (e.g. vncpasswd/dbus-launch) finish.
    pub fn start_pid1_reaper(&self) {
        #[cfg(unix)]
        {
            if !self.is_pid1 {
                return;
            }
            if self.reaper_active.swap(true, Ordering::SeqCst) {
                return;
            }
            // Initial sweep for any short-lived forkers (e.g. autocutsel -fork)
            let _ = self.reap_once();

            let this = self.clone();
            tokio::spawn(async move {
                use tokio::signal::unix::{signal, SignalKind};
                let mut sigchld = match signal(SignalKind::child()) {
                    Ok(s) => Some(s),
                    Err(_) => None,
                };
                let mut safety_tick = tokio::time::interval(Duration::from_secs(5));
                safety_tick.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);

                loop {
                    if this.shutting_down.load(Ordering::SeqCst) {
                        break;
                    }
                    if let Some(ref mut chld) = sigchld {
                        tokio::select! {
                            _ = chld.recv() => {}
                            _ = safety_tick.tick() => {}
                        }
                    } else {
                        safety_tick.tick().await;
                    }
                    if this.shutting_down.load(Ordering::SeqCst) {
                        break;
                    }
                    let _ = this.reap_once();
                }
            });
        }
    }

    /// Waits for a spawned `std::process::Child` without racing against the PID 1 zombie reaper.
    pub async fn wait_child(&self, mut child: std::process::Child) -> i32 {
        let pid = child.id();
        if self.reaper_active.load(Ordering::SeqCst) {
            let rx_opt = {
                if let Ok(mut guard) = self.state.lock() {
                    if let Some(pos) = guard.recently_reaped.iter().position(|(p, _)| *p == pid) {
                        let (_, code) = guard.recently_reaped.remove(pos).unwrap();
                        return code;
                    }
                    let (tx, rx) = oneshot::channel::<i32>();
                    guard.waiters.insert(pid, tx);
                    Some(rx)
                } else {
                    None
                }
            };
            // Drop `child` handle (on Unix dropping std::process::Child does NOT kill or wait on it)
            drop(child);
            if let Some(rx) = rx_opt {
                return rx.await.unwrap_or(-1);
            }
            return -1;
        }

        tokio::task::spawn_blocking(move || {
            child.wait().ok().and_then(|s| s.code()).unwrap_or(-1)
        })
        .await
        .unwrap_or(-1)
    }

    /// Spawns a short helper command (e.g. `xprop`) and returns whether it exited with status 0.
    pub async fn command_succeeded(&self, mut cmd: Command) -> bool {
        match cmd.spawn() {
            Ok(child) => self.wait_child(child).await == 0,
            Err(_) => false,
        }
    }

    /// Zombie-proof liveness check for a direct child PID (works both before and after PID 1 reaper starts).
    pub fn is_child_alive(&self, pid: u32) -> bool {
        if pid <= 1 {
            return false;
        }
        #[cfg(unix)]
        {
            if self.reaper_active.load(Ordering::SeqCst) {
                let _ = self.reap_once();
                let tracked = self
                    .state
                    .lock()
                    .map(|g| g.pids.contains(&pid))
                    .unwrap_or(false);
                return tracked && unsafe { libc::kill(pid as libc::pid_t, 0) == 0 };
            }
            let mut status: libc::c_int = 0;
            let rc = unsafe { libc::waitpid(pid as libc::pid_t, &mut status, libc::WNOHANG) };
            if rc == 0 {
                return true;
            }
            if rc > 0 {
                if let Ok(mut guard) = self.state.lock() {
                    guard.pids.retain(|&p| p != pid);
                }
                return false;
            }
            false
        }
        #[cfg(not(unix))]
        {
            true
        }
    }

    /// Gracefully terminates all container child processes (SIGTERM -> wait up to 3s -> SIGKILL).
    pub async fn graceful_shutdown(&self) {
        self.shutting_down.store(true, Ordering::SeqCst);

        #[cfg(unix)]
        {
            if self.is_pid1 {
                // PID 1 kill(-1, SIGTERM) signals every process in the container except PID 1 itself
                unsafe {
                    libc::kill(-1, libc::SIGTERM);
                }
                for _ in 0..30 {
                    let (_, no_children) = self.reap_once();
                    if no_children {
                        return;
                    }
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
                unsafe {
                    libc::kill(-1, libc::SIGKILL);
                }
                tokio::time::sleep(Duration::from_millis(100)).await;
                let _ = self.reap_once();
                return;
            }

            let pids: Vec<u32> = self
                .state
                .lock()
                .map(|g| g.pids.clone())
                .unwrap_or_default();
            for pid in &pids {
                if *pid > 1 {
                    unsafe {
                        libc::kill(*pid as libc::pid_t, libc::SIGTERM);
                    }
                }
            }
            tokio::time::sleep(Duration::from_millis(500)).await;
            for pid in &pids {
                if *pid > 1 {
                    unsafe {
                        libc::kill(*pid as libc::pid_t, libc::SIGKILL);
                    }
                }
            }
        }
    }
}

/// Edition-specific display server lifecycle hooks implemented by `chromium-novnc` and `chromium-kasmvnc`.
pub trait DisplayDriver: Send + Sync {
    /// Optional root-phase hook before privilege drop (e.g. hardlinking `/usr/share/novnc/index.html`).
    fn root_prepare(&self, _spec: &NodeSpec) {}

    /// Optional non-root preparation before spawning Xvnc (e.g. writing `kasmvnc.yaml`, copying `fcitx5` configs).
    fn user_prepare(&self, _rt: &DesktopRuntime) {}

    /// Spawns the VNC/X11 server (`Xvnc :0`), registers its PID, and returns it for liveness monitoring.
    fn spawn_vnc(&self, rt: &DesktopRuntime, procs: &ProcessRegistry) -> Option<u32>;

    /// Hook called once `/tmp/.X11-unix/X0` is ready (e.g. `novnc_proxy` / `vncconfig`, or `dbus-launch` / `fcitx5`).
    fn after_x11_ready(&self, _rt: &DesktopRuntime, _procs: &ProcessRegistry) {}

    /// Returns the human-readable `[Ready]` banner line printed to stdout.
    fn ready_banner(
        &self,
        rt: &DesktopRuntime,
        cdp_forward_port: Option<u16>,
        edge_wss_port: u16,
    ) -> String;
}

/// Checks if an executable exists in `$PATH`.
pub fn command_exists(bin: &str) -> bool {
    if bin.contains('/') {
        return Path::new(bin).is_file();
    }
    let path_var = env::var("PATH").unwrap_or_else(|_| "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin".to_string());
    for dir in path_var.split(':') {
        if dir.is_empty() {
            continue;
        }
        let candidate = Path::new(dir).join(bin);
        if candidate.is_file() {
            return true;
        }
    }
    false
}

/// Copies `src` to `dst` only if `dst` does not already exist (or when `overwrite` is true).
pub fn copy_if_missing(src: &str, dst: &Path, overwrite: bool) {
    if !overwrite && dst.exists() {
        return;
    }
    if Path::new(src).is_file() {
        if let Some(parent) = dst.parent() {
            let _ = fs::create_dir_all(parent);
        }
        let _ = fs::copy(src, dst);
    }
}

fn set_mode(path: &Path, mode: u32) {
    #[cfg(unix)]
    {
        let _ = fs::set_permissions(path, fs::Permissions::from_mode(mode));
    }
    #[cfg(not(unix))]
    {
        let _ = (path, mode);
    }
}

fn current_uid_gid() -> (u32, u32) {
    #[cfg(unix)]
    unsafe {
        (libc::geteuid(), libc::getegid())
    }
    #[cfg(not(unix))]
    {
        (1000, 1000)
    }
}

fn non_empty_file(p: &Path) -> bool {
    fs::metadata(p)
        .map(|m| m.is_file() && m.len() > 0)
        .unwrap_or(false)
}

fn match_wildcard(name: &str, pattern: &str) -> bool {
    let n = name.to_ascii_lowercase();
    let p = pattern.to_ascii_lowercase();
    if let Some((prefix, suffix)) = p.split_once('*') {
        n.starts_with(prefix) && n.ends_with(suffix) && n.len() >= prefix.len() + suffix.len()
    } else {
        n == p
    }
}

fn scan_certs_dir(certs_dir: &Path) -> (Option<PathBuf>, Option<PathBuf>) {
    let mut entries: Vec<(String, PathBuf)> = Vec::new();
    if let Ok(rd) = fs::read_dir(certs_dir) {
        for entry in rd.flatten() {
            let path = entry.path();
            if non_empty_file(&path) {
                if let Some(name) = path.file_name().and_then(|s| s.to_str()) {
                    entries.push((name.to_string(), path));
                }
            }
        }
    }
    entries.sort_by(|a, b| a.0.cmp(&b.0));

    let env_cert = env::var("SSL_CERT_FILE")
        .ok()
        .map(|s| PathBuf::from(s.trim()))
        .filter(|p| !p.as_os_str().is_empty() && non_empty_file(p));

    let cert_patterns = [
        "fullchain*.pem",
        "fullchain*.crt",
        "fullchain",
        "cert*.pem",
        "tls.crt",
        "*.crt",
        "*.pem",
    ];
    let cert_file = env_cert.or_else(|| {
        for pat in cert_patterns {
            for (name, path) in &entries {
                let low = name.to_ascii_lowercase();
                if low == "privkey.pem" || low == "key.pem" || low.contains("privkey") {
                    continue;
                }
                if match_wildcard(name, pat) {
                    return Some(path.clone());
                }
            }
        }
        None
    });

    let env_key = env::var("SSL_KEY_FILE")
        .ok()
        .map(|s| PathBuf::from(s.trim()))
        .filter(|p| !p.as_os_str().is_empty() && non_empty_file(p));

    let key_patterns = [
        "privkey*.pem",
        "privkey*.key",
        "privkey",
        "key*.pem",
        "tls.key",
        "*.key",
    ];
    let key_file = env_key.or_else(|| {
        for pat in key_patterns {
            for (name, path) in &entries {
                if match_wildcard(name, pat) {
                    return Some(path.clone());
                }
            }
        }
        None
    });

    (cert_file, key_file)
}

fn generate_self_signed_pem(cn: &str) -> Result<(String, String), String> {
    let ck = rcgen::generate_simple_self_signed(vec![
        cn.to_string(),
        "localhost".to_string(),
        "127.0.0.1".to_string(),
        "0.0.0.0".to_string(),
    ])
    .map_err(|e| format!("rcgen self-signed cert failed: {}", e))?;
    Ok((ck.cert.pem(), ck.key_pair.serialize_pem()))
}

fn prepare_certificates(layout: &CertLayout, scan_external: bool) {
    if scan_external {
        let (cert_src, key_src) = scan_certs_dir(Path::new("/certs"));
        if let (Some(c_path), Some(k_path)) = (cert_src, key_src) {
            if let (Ok(c_raw), Ok(k_raw)) = (fs::read(&c_path), fs::read(&k_path)) {
                println!("[SSL] 成功检测到外部域名/宝塔证书（绝不修改宿主机 /certs 属主）:");
                println!("       -> 公钥 (Cert): {}", c_path.display());
                println!("       -> 私钥 (Key) : {}", k_path.display());
                match layout {
                    CertLayout::CombinedPem { path, .. } => {
                        if let Some(parent) = path.parent() {
                            let _ = fs::create_dir_all(parent);
                        }
                        if let Ok(mut f) = fs::File::create(path) {
                            let _ = f.write_all(&c_raw);
                            if !c_raw.ends_with(b"\n") {
                                let _ = f.write_all(b"\n");
                            }
                            let _ = f.write_all(&k_raw);
                        }
                        set_mode(path, 0o600);
                        return;
                    }
                    CertLayout::SplitFiles {
                        cert_path,
                        key_path,
                        ..
                    } => {
                        if let Some(parent) = cert_path.parent() {
                            let _ = fs::create_dir_all(parent);
                        }
                        let _ = fs::write(cert_path, &c_raw);
                        let _ = fs::write(key_path, &k_raw);
                        set_mode(cert_path, 0o644);
                        set_mode(key_path, 0o600);
                        return;
                    }
                }
            }
        }
    }

    match layout {
        CertLayout::CombinedPem { path, cn } => {
            if non_empty_file(path) {
                return;
            }
            println!("[SSL] 未检测到外部证书，使用 Rust rcgen 生成自签 SAN 证书...");
            if let Ok((cert_pem, key_pem)) = generate_self_signed_pem(cn) {
                if let Some(parent) = path.parent() {
                    let _ = fs::create_dir_all(parent);
                }
                let combined = format!("{}\n{}", cert_pem, key_pem);
                let _ = fs::write(path, combined.as_bytes());
                set_mode(path, 0o600);
            }
        }
        CertLayout::SplitFiles {
            cert_path,
            key_path,
            cn,
        } => {
            if non_empty_file(cert_path) && non_empty_file(key_path) {
                return;
            }
            println!("[SSL] 未检测到外部证书，使用 Rust rcgen 生成自签 SAN 证书...");
            if let Ok((cert_pem, key_pem)) = generate_self_signed_pem(cn) {
                if let Some(parent) = cert_path.parent() {
                    let _ = fs::create_dir_all(parent);
                }
                let _ = fs::write(cert_path, cert_pem.as_bytes());
                let _ = fs::write(key_path, key_pem.as_bytes());
                set_mode(cert_path, 0o644);
                set_mode(key_path, 0o600);
            }
        }
    }
}

#[cfg(unix)]
fn lchown_recursive(root: &Path, uid: u32, gid: u32) -> bool {
    let Ok(meta) = fs::symlink_metadata(root) else {
        return true;
    };
    let mut all_ok = true;
    if let Ok(cpath) = CString::new(root.as_os_str().as_bytes()) {
        let rc = unsafe { libc::lchown(cpath.as_ptr(), uid, gid) };
        if rc != 0 {
            all_ok = false;
        }
    }
    if meta.is_dir() {
        if let Ok(rd) = fs::read_dir(root) {
            for entry in rd.flatten() {
                if !lchown_recursive(&entry.path(), uid, gid) {
                    all_ok = false;
                }
            }
        }
    }
    all_ok
}

#[cfg(unix)]
fn lookup_user_ids(username: &str, default_uid: u32, default_gid: u32) -> (u32, u32) {
    if let Ok(cname) = CString::new(username) {
        unsafe {
            let pw = libc::getpwnam(cname.as_ptr());
            if !pw.is_null() {
                return ((*pw).pw_uid, (*pw).pw_gid);
            }
        }
    }
    (default_uid, default_gid)
}

#[cfg(unix)]
fn drop_privileges_single_threaded(spec: &NodeSpec) -> Result<(), String> {
    let (uid, gid) = lookup_user_ids(spec.target_user, spec.default_uid, spec.default_gid);

    // Chown only container-owned runtime paths, NEVER touching host /certs!
    let mut targets = vec![
        PathBuf::from("/data"),
        PathBuf::from(spec.home_dir),
        PathBuf::from("/etc/ssl/app"),
    ];
    for extra in &spec.extra_chown_dirs {
        targets.push(PathBuf::from(extra));
    }
    let mut chown_warn = false;
    for t in &targets {
        if t.exists() && !lchown_recursive(t, uid, gid) {
            chown_warn = true;
        }
    }
    if chown_warn {
        println!("[WARN] (Root阶段) 部分目录 chown 失败（如 NFS root_squash 或只读挂载），将在降权后执行真实写入探测");
    }

    match &spec.cert_layout {
        CertLayout::CombinedPem { path, .. } => set_mode(path, 0o600),
        CertLayout::SplitFiles { key_path, .. } => set_mode(key_path, 0o600),
    }

    if let Ok(cuser) = CString::new(spec.target_user) {
        unsafe {
            let _ = libc::initgroups(cuser.as_ptr(), gid as libc::gid_t);
        }
    }
    let rc_gid = unsafe { libc::setgid(gid) };
    if rc_gid != 0 {
        return Err(format!("setgid({}) failed", gid));
    }
    let rc_uid = unsafe { libc::setuid(uid) };
    if rc_uid != 0 {
        return Err(format!("setuid({}) failed", uid));
    }

    env::set_var("HOME", spec.home_dir);
    env::set_var("USER", spec.target_user);
    env::set_var("LOGNAME", spec.target_user);
    Ok(())
}

fn clean_stale_locks() {
    for p in [
        "/tmp/.X0-lock",
        "/tmp/.X11-unix/X0",
        "/data/SingletonLock",
        "/data/SingletonCookie",
        "/data/SingletonSocket",
    ] {
        let _ = fs::remove_file(p);
    }
}

fn parse_resolution(raw: &str) -> (u32, u32) {
    let mut parts = raw.trim().split('x');
    let w = parts
        .next()
        .and_then(|s| s.parse::<u32>().ok())
        .filter(|&v| v >= 320)
        .unwrap_or(1920);
    let h = parts
        .next()
        .and_then(|s| s.parse::<u32>().ok())
        .filter(|&v| v >= 240)
        .unwrap_or(1080);
    (w, h)
}

fn split_shell_args(input: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut cur = String::new();
    let mut in_single = false;
    let mut in_double = false;
    let mut escaped = false;

    for ch in input.chars() {
        if escaped {
            cur.push(ch);
            escaped = false;
            continue;
        }
        match ch {
            '\\' if !in_single => escaped = true,
            '\'' if !in_double => in_single = !in_single,
            '"' if !in_single => in_double = !in_double,
            c if c.is_whitespace() && !in_single && !in_double => {
                if !cur.is_empty() {
                    out.push(std::mem::take(&mut cur));
                }
            }
            c => cur.push(c),
        }
    }
    if !cur.is_empty() {
        out.push(cur);
    }
    out
}

fn parse_cdp_forward_port() -> Option<u16> {
    match env::var("CDP_FORWARD_PORT") {
        Ok(raw) => {
            let v = raw.trim();
            if v.is_empty() {
                return None;
            }
            match v.to_ascii_lowercase().as_str() {
                "0" | "false" | "no" | "off" | "none" | "disable" | "disabled" => None,
                "1" | "true" | "yes" | "on" => Some(9223),
                other => match other.parse::<u16>() {
                    Ok(0) => None,
                    Ok(port) => Some(port),
                    Err(_) => {
                        println!(
                            "[WARN] 忽略无效的 CDP_FORWARD_PORT='{}'，已禁用 CDP TCP 转发",
                            v
                        );
                        None
                    }
                },
            }
        }
        Err(_) => None,
    }
}

async fn run_cdp_tcp_forwarder(listen_port: u16) {
    let bind_addr = format!("0.0.0.0:{}", listen_port);
    match TcpListener::bind(&bind_addr).await {
        Ok(listener) => {
            println!(
                "[CDP Forward] Rust 原生转发已启动: 0.0.0.0:{} -> 127.0.0.1:9222",
                listen_port
            );
            loop {
                let Ok((mut inbound, _)) = listener.accept().await else {
                    continue;
                };
                tokio::spawn(async move {
                    if let Ok(mut outbound) = TcpStream::connect("127.0.0.1:9222").await {
                        let _ = tokio::io::copy_bidirectional(&mut inbound, &mut outbound).await;
                    }
                });
            }
        }
        Err(e) => {
            println!(
                "[WARN] [CDP Forward] 监听 0.0.0.0:{} 失败: {}",
                listen_port, e
            );
        }
    }
}

fn detect_dev_shm_kb() -> Option<u64> {
    #[cfg(unix)]
    {
        let cpath = CString::new("/dev/shm").ok()?;
        unsafe {
            let mut st: libc::statvfs = std::mem::zeroed();
            if libc::statvfs(cpath.as_ptr(), &mut st) == 0 {
                let total_bytes = (st.f_blocks as u64).saturating_mul(st.f_frsize as u64);
                return Some(total_bytes / 1024);
            }
        }
    }
    None
}

fn prepare_desktop_configs(home_dir: &Path, extra_user_dirs: &[String]) {
    let base_dirs = [
        home_dir.join(".vnc"),
        home_dir.join(".config/openbox"),
        home_dir.join(".config/tint2"),
        home_dir.join(".cache/openbox"),
        home_dir.join(".cache/fontconfig"),
        PathBuf::from("/etc/ssl/app"),
        PathBuf::from("/tmp/crashpad"),
    ];
    for d in &base_dirs {
        let _ = fs::create_dir_all(d);
    }
    for d in extra_user_dirs {
        let _ = fs::create_dir_all(d);
    }

    copy_if_missing(
        "/etc/xdg/openbox/rc.xml",
        &home_dir.join(".config/openbox/rc.xml"),
        false,
    );

    let openbox_lang = env::var("OPENBOX_LANG").unwrap_or_else(|_| "zh".to_string());
    let menu_dst = home_dir.join(".config/openbox/menu.xml");
    if openbox_lang.trim().eq_ignore_ascii_case("en")
        && Path::new("/etc/xdg/openbox/menu.en.xml").is_file()
    {
        copy_if_missing("/etc/xdg/openbox/menu.en.xml", &menu_dst, true);
    } else {
        copy_if_missing("/etc/xdg/openbox/menu.xml", &menu_dst, false);
    }

    let tint2_dst = home_dir.join(".config/tint2/tint2rc");
    copy_if_missing("/etc/xdg/tint2/tint2rc", &tint2_dst, false);
    if env::var("PANEL_POSITION")
        .unwrap_or_else(|_| "bottom".to_string())
        .trim()
        .eq_ignore_ascii_case("top")
    {
        if let Ok(content) = fs::read_to_string(&tint2_dst) {
            let updated: Vec<String> = content
                .lines()
                .map(|line| {
                    if let Some(rest) = line.strip_prefix("panel_position = bottom ") {
                        format!("panel_position = top {}", rest)
                    } else if line == "border_sides = T" {
                        "border_sides = B".to_string()
                    } else {
                        line.to_string()
                    }
                })
                .collect();
            let _ = fs::write(&tint2_dst, updated.join("\n") + "\n");
        }
    }
}

fn managed_policy_dirs() -> [&'static str; 3] {
    [
        "/etc/chromium/policies/managed",
        "/etc/opt/chrome/policies/managed",
        "/etc/opt/edge/policies/managed",
    ]
}

fn write_managed_policy(filename: &str, policy_json: &str) {
    for pd in managed_policy_dirs() {
        let dir_path = Path::new(pd);
        if fs::create_dir_all(dir_path).is_ok() {
            let file_path = dir_path.join(filename);
            if fs::write(&file_path, format!("{}\n", policy_json)).is_ok() {
                set_mode(&file_path, 0o644);
            }
        }
    }
}

fn configure_browser_policies() {
    let translate_enabled = !matches!(
        env::var("CHROME_TRANSLATE_ENABLED")
            .unwrap_or_default()
            .trim()
            .to_ascii_lowercase()
            .as_str(),
        "0" | "false" | "no" | "off"
    );
    let translate_policy = serde_json::json!({
        "TranslateEnabled": translate_enabled
    })
    .to_string();
    write_managed_policy("translate.json", &translate_policy);

    // Clean UX policies for Microsoft Edge (skip first-run wizard, sidebar, shopping/news clutter)
    if command_exists("microsoft-edge-stable")
        || command_exists("microsoft-edge")
        || Path::new("/etc/opt/edge").exists()
    {
        let edge_clean_policy = serde_json::json!({
            "HideFirstRunExperience": true,
            "HubsSidebarEnabled": false,
            "ShowRecommendationsEnabled": false,
            "PromotionalTabsEnabled": false,
            "EdgeShoppingAssistantEnabled": false,
            "NewTabPageContentEnabled": false,
            "DefaultBrowserSettingEnabled": false,
            "BrowserSignin": 0
        })
        .to_string();
        let edge_dir = Path::new("/etc/opt/edge/policies/managed");
        if fs::create_dir_all(edge_dir).is_ok() {
            let edge_file = edge_dir.join("edge-clean.json");
            if fs::write(&edge_file, format!("{}\n", edge_clean_policy)).is_ok() {
                set_mode(&edge_file, 0o644);
            }
        }
    }

    let raw = env::var("DOWNLOADS_DIR").unwrap_or_else(|_| "/downloads".to_string());
    let dir = raw.trim().trim_end_matches('/');
    let effective = if dir.is_empty() { "/downloads" } else { dir };

    // Only enforce when explicitly set via DOWNLOADS_DIR or when /downloads exists
    if env::var("DOWNLOADS_DIR").is_err() && !Path::new(effective).is_dir() {
        return;
    }
    if !effective.starts_with('/') {
        eprintln!(
            "[WARN] DOWNLOADS_DIR 必须为绝对路径，已忽略: {}",
            effective
        );
        return;
    }
    if effective == "/data" || effective.starts_with("/data/") {
        eprintln!(
            "[WARN] 下载目录 {} 位于 /data 下：启动时 lchown_recursive(\"/data\") 会递归修改其属主，建议改为独立的 /downloads 挂载",
            effective
        );
    }

    // Create mountpoint only if absent; NEVER call lchown_recursive on host-mounted downloads!
    let _ = fs::create_dir_all(effective);

    let policy_json = serde_json::json!({
        "DownloadDirectory": effective,
        "DefaultDownloadDirectory": effective,
        "PromptForDownloadLocation": false
    })
    .to_string();

    write_managed_policy("downloads.json", &policy_json);
    println!(
        "[Init] (Root阶段) 已配置浏览器默认下载目录策略: {}（未对下载目录执行递归 chown）",
        effective
    );
}

fn check_data_writable(uid: u32, gid: u32) -> bool {
    let data_path = Path::new("/data");
    if !data_path.is_dir() {
        eprintln!("[ERROR] /data 目录不存在 (UID={}, GID={})", uid, gid);
        return false;
    }
    let probe = data_path.join(".rw_probe");
    match fs::write(&probe, b"ok") {
        Ok(_) => {
            let _ = fs::remove_file(&probe);
            true
        }
        Err(e) => {
            eprintln!("[ERROR] /data 无法写入 (UID={}, GID={}): {}", uid, gid, e);
            eprintln!(
                "[ERROR] 请确保挂载专属子目录并检查宿主机磁盘空间/权限 (chown -R {}:{} / SELinux :Z)",
                uid, gid
            );
            false
        }
    }
}

/// Main entry function invoked by thin `chromium-novnc` and `chromium-kasmvnc` binaries.
/// Performs root initialization and privilege drop BEFORE starting the multi-threaded Tokio runtime.
pub fn run_node(spec: NodeSpec, driver: impl DisplayDriver + 'static) {
    let _ = rustls::crypto::ring::default_provider().install_default();

    let args: Vec<String> = env::args().collect();
    if args.iter().any(|a| a == "--version") {
        println!(
            "{} v{} (rust-native, edge-node-core)",
            spec.edition_name,
            env!("CARGO_PKG_VERSION")
        );
        return;
    }
    if args.iter().any(|a| a == "--self-test") {
        if let Err(e) = generate_self_signed_pem(spec.edition_name) {
            eprintln!("[SELF-TEST] rcgen failed: {}", e);
            std::process::exit(1);
        }
        println!(
            "{} (Rust v{}, edge-node-core) self-test OK",
            spec.edition_name,
            env!("CARGO_PKG_VERSION")
        );
        return;
    }
    if let Some(pos) = args.iter().position(|a| a == "--healthcheck") {
        let vnc_port = args
            .get(pos + 1)
            .and_then(|s| s.parse::<u16>().ok())
            .unwrap_or(spec.healthcheck_vnc_port);
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .expect("failed to build healthcheck runtime");
        let code = rt.block_on(agent::run_healthcheck(vnc_port));
        std::process::exit(code);
    }

    // ================= Phase 1: Single-threaded Root Init & Safe Drop (replaces entrypoint.sh + gosu + openssl) =================
    let (euid, _) = current_uid_gid();
    if euid == 0 {
        println!(
            "[Init] (Root阶段) {} 正在执行纯 Rust 权限自愈与证书扫描，随后降权至 {}...",
            spec.edition_name, spec.target_user
        );
        let root_dirs = [
            "/tmp/.X11-unix",
            "/data",
            "/etc/ssl/app",
            "/tmp/crashpad",
        ];
        for d in root_dirs {
            let _ = fs::create_dir_all(d);
        }
        let home = Path::new(spec.home_dir);
        for sub in [
            ".vnc",
            ".config",
            ".config/openbox",
            ".config/tint2",
            ".cache/openbox",
            ".cache/fontconfig",
        ] {
            let _ = fs::create_dir_all(home.join(sub));
        }
        for d in &spec.extra_root_dirs {
            let _ = fs::create_dir_all(d);
        }

        set_mode(Path::new("/tmp"), 0o1777);
        set_mode(Path::new("/tmp/.X11-unix"), 0o1777);
        set_mode(Path::new("/tmp/crashpad"), 0o1777);
        clean_stale_locks();

        driver.root_prepare(&spec);
        prepare_certificates(&spec.cert_layout, true);
        configure_browser_policies();

        #[cfg(unix)]
        if let Err(e) = drop_privileges_single_threaded(&spec) {
            eprintln!("[ERROR] Root 降权失败: {}", e);
            std::process::exit(1);
        }
    }

    // ================= Phase 2: Non-root Environment Setup & Async Tokio Supervisor =================
    let (uid, gid) = current_uid_gid();
    let home_dir = PathBuf::from(spec.home_dir);

    env::set_var("HOME", spec.home_dir);
    env::set_var("USER", spec.target_user);
    env::set_var("LOGNAME", spec.target_user);
    env::set_var("XDG_CONFIG_HOME", home_dir.join(".config"));
    env::set_var("XDG_CACHE_HOME", home_dir.join(".cache"));
    env::set_var("DISPLAY", ":0");
    env::set_var("NO_AT_BRIDGE", "1");

    if !check_data_writable(uid, gid) {
        std::process::exit(1);
    }

    prepare_desktop_configs(&home_dir, &spec.extra_user_dirs);
    clean_stale_locks();
    // When started directly with `--user 1000:1000`, also scan ACL-readable /certs before rcgen fallback
    prepare_certificates(&spec.cert_layout, euid != 0);

    let resolution = env::var("RESOLUTION")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "1920x1080".to_string());
    let (width, height) = parse_resolution(&resolution);
    let chrome_win_h = if height > 236 { height - 36 } else { height };
    let panel_pos = env::var("PANEL_POSITION").unwrap_or_else(|_| "bottom".to_string());
    let chrome_pos = if panel_pos.trim().eq_ignore_ascii_case("top") {
        "0,36".to_string()
    } else {
        "0,0".to_string()
    };
    let homepage = env::var("HOMEPAGE")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "about:blank".to_string());
    let chrome_args = split_shell_args(&env::var("CHROME_ARGS").unwrap_or_default());
    let extra_args: Vec<String> = args.into_iter().skip(1).collect();

    let runtime_info = DesktopRuntime {
        uid,
        gid,
        home_dir,
        resolution,
        width,
        height,
        chrome_res: format!("{},{}", width, chrome_win_h),
        chrome_pos,
        homepage,
        chrome_args,
        extra_args,
        cert_layout: spec.cert_layout.clone(),
    };

    driver.user_prepare(&runtime_info);

    let tokio_rt = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .expect("failed to build tokio multi-thread runtime");

    tokio_rt.block_on(async_supervisor_main(spec, runtime_info, driver));
}

async fn wait_for_x11_socket(
    procs: &ProcessRegistry,
    xvnc_pid: Option<u32>,
    max_wait_ms: u64,
) -> bool {
    let steps = (max_wait_ms / 100).max(1);
    for _ in 0..steps {
        if let Some(pid) = xvnc_pid {
            if !procs.is_child_alive(pid) {
                return false;
            }
        }
        if Path::new("/tmp/.X11-unix/X0").exists() {
            return true;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    Path::new("/tmp/.X11-unix/X0").exists()
        && xvnc_pid.map(|p| procs.is_child_alive(p)).unwrap_or(true)
}

fn has_dri_render_node() -> bool {
    let Ok(entries) = fs::read_dir("/dev/dri") else {
        return false;
    };
    entries.flatten().any(|entry| {
        let is_render_node = entry
            .file_name()
            .to_str()
            .map(|name| name.starts_with("renderD"))
            .unwrap_or(false);
        is_render_node
            && fs::OpenOptions::new()
                .read(true)
                .write(true)
                .open(entry.path())
                .is_ok()
    })
}

fn resolve_browser_binary() -> String {
    if let Ok(custom) = env::var("CHROME_BIN") {
        let trimmed = custom.trim();
        if !trimmed.is_empty() && command_exists(trimmed) {
            return trimmed.to_string();
        }
    }
    for candidate in [
        "microsoft-edge-stable",
        "microsoft-edge",
        "google-chrome-stable",
        "google-chrome",
        "chromium",
        "chromium-browser",
    ] {
        if command_exists(candidate) {
            return candidate.to_string();
        }
    }
    "chromium".to_string()
}

fn resolve_browser_lang() -> Option<String> {
    let raw = env::var("CHROME_LANG")
        .ok()
        .filter(|s| !s.trim().is_empty())
        .or_else(|| env::var("LANG").ok().filter(|s| !s.trim().is_empty()))?;
    let base = raw
        .trim()
        .split('.')
        .next()
        .unwrap_or("")
        .split('@')
        .next()
        .unwrap_or("")
        .trim();
    if base.is_empty() || base.eq_ignore_ascii_case("C") || base.eq_ignore_ascii_case("POSIX") {
        return None;
    }
    Some(base.replace('_', "-"))
}

fn resolve_chromium_gpu_flags(chrome_args: &[String]) -> Vec<&'static str> {
    let user_overrides_gpu = chrome_args.iter().any(|arg| {
        arg == "--disable-gpu" || arg.starts_with("--use-gl=") || arg.starts_with("--use-angle=")
    });
    if user_overrides_gpu {
        return Vec::new();
    }

    let mode = env::var("CHROME_GPU_MODE")
        .unwrap_or_default()
        .trim()
        .to_ascii_lowercase();
    match mode.as_str() {
        "disable" | "off" | "none" => vec!["--disable-gpu"],
        "hardware" | "hw" | "gpu" => vec!["--ignore-gpu-blocklist"],
        "swiftshader" | "sw" | "software" => vec![
            "--ignore-gpu-blocklist",
            "--use-gl=angle",
            "--use-angle=swiftshader",
            "--enable-unsafe-swiftshader",
        ],
        _ => {
            if has_dri_render_node() {
                vec!["--ignore-gpu-blocklist"]
            } else {
                vec![
                    "--ignore-gpu-blocklist",
                    "--use-gl=angle",
                    "--use-angle=swiftshader",
                    "--enable-unsafe-swiftshader",
                ]
            }
        }
    }
}

async fn async_supervisor_main(
    spec: NodeSpec,
    rt: DesktopRuntime,
    driver: impl DisplayDriver + 'static,
) {
    let procs = ProcessRegistry::default();

    // 1. Spawn VNC / X11 display server and wait up to 10s for /tmp/.X11-unix/X0 while monitoring Xvnc liveness
    let mut xvnc_pid = driver.spawn_vnc(&rt, &procs);
    if !wait_for_x11_socket(&procs, xvnc_pid, 10_000).await {
        eprintln!(
            "[ERROR] {} X11 Display :0 未能在 10 秒内就绪 (Xvnc PID={:?})，请检查上方 Xvnc 日志！",
            spec.edition_name, xvnc_pid
        );
    }

    // 2. Common X11 desktop helpers (short synchronous setup before PID 1 reaper starts)
    if command_exists("xsetroot") {
        let _ = Command::new("xsetroot")
            .args(["-solid", "#0b1120"])
            .env("DISPLAY", ":0")
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
    }
    if command_exists("numlockx") {
        let _ = Command::new("numlockx")
            .arg("on")
            .env("DISPLAY", ":0")
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
    }
    if command_exists("autocutsel") {
        if let Ok(child) = Command::new("autocutsel")
            .arg("-fork")
            .env("DISPLAY", ":0")
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
        {
            procs.track(Some(child.id()));
        }
    }

    // 3. Edition-specific X11 services (novnc_proxy/vncconfig or dbus-launch/fcitx5)
    driver.after_x11_ready(&rt, &procs);

    // 3.5 Activate native PID 1 SIGCHLD + waitpid(-1, WNOHANG) zombie reaper (replaces dumb-init)
    if procs.is_pid1() {
        procs.start_pid1_reaper();
        println!(
            "[Init] {} 已启用 Rust 原生 PID 1 僵尸进程回收器 (SIGCHLD + waitpid)",
            spec.edition_name
        );
    }

    // 4. Openbox WM + wait for _NET_SUPPORTING_WM_CHECK
    if command_exists("openbox") {
        if let Ok(child) = Command::new("openbox").env("DISPLAY", ":0").spawn() {
            procs.track(Some(child.id()));
        }
        if command_exists("xprop") {
            for _ in 0..50 {
                let mut xcmd = Command::new("xprop");
                xcmd.args(["-root", "_NET_SUPPORTING_WM_CHECK"])
                    .env("DISPLAY", ":0")
                    .stdout(Stdio::null())
                    .stderr(Stdio::null());
                if procs.command_succeeded(xcmd).await {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(100)).await;
            }
        } else {
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
    }

    // 5. tint2 toolbar watchdog
    if command_exists("tint2") {
        let tint2_cfg = rt.home_dir.join(".config/tint2/tint2rc");
        let tint2_procs = procs.clone();
        tokio::spawn(async move {
            loop {
                if let Ok(child) = Command::new("tint2")
                    .arg("-c")
                    .arg(&tint2_cfg)
                    .env("DISPLAY", ":0")
                    .stdout(Stdio::null())
                    .stderr(Stdio::null())
                    .spawn()
                {
                    tint2_procs.track(Some(child.id()));
                    let _ = tint2_procs.wait_child(child).await;
                }
                tokio::time::sleep(Duration::from_secs(2)).await;
            }
        });
        if command_exists("xprop") {
            for _ in 0..30 {
                let mut xcmd = Command::new("xprop");
                xcmd.args(["-name", "tint2"])
                    .env("DISPLAY", ":0")
                    .stdout(Stdio::null())
                    .stderr(Stdio::null());
                if procs.command_succeeded(xcmd).await {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(100)).await;
            }
        } else {
            tokio::time::sleep(Duration::from_millis(800)).await;
        }
    }

    // 6. Optional pure-Rust CDP TCP forwarder (replaces socat completely)
    let edge_wss_port: u16 = env::var("EDGE_WSS_PORT")
        .ok()
        .and_then(|s| s.trim().parse::<u16>().ok())
        .filter(|&p| p > 0)
        .unwrap_or(9443);
    env::set_var("EDGE_WSS_PORT", edge_wss_port.to_string());

    let cdp_fwd_port = parse_cdp_forward_port();
    if let Some(port) = cdp_fwd_port {
        tokio::spawn(run_cdp_tcp_forwarder(port));
    }

    println!("{}", driver.ready_banner(&rt, cdp_fwd_port, edge_wss_port));

    // 7. In-process Rust Edge Agent watchdog task when HUB_URL is set
    tokio::spawn(agent::run_agent_watchdog());

    // 8. Chromium supervised loop + graceful SIGTERM/SIGINT handler
    let mut extra_shm_flag: Option<&'static str> = None;
    if let Some(shm_kb) = detect_dev_shm_kb() {
        if shm_kb < 524_288 && !rt.chrome_args.iter().any(|a| a == "--disable-dev-shm-usage") {
            println!(
                "[WARN] 检测到 /dev/shm 仅 {}MB (< 512MB)，自动追加 --disable-dev-shm-usage（建议启动时配置 --shm-size=\"2gb\"）",
                shm_kb / 1024
            );
            extra_shm_flag = Some("--disable-dev-shm-usage");
        }
    }

    let gpu_flags = resolve_chromium_gpu_flags(&rt.chrome_args);
    let ignore_cert_errors = matches!(
        env::var("CHROME_IGNORE_CERT_ERRORS")
            .unwrap_or_default()
            .trim()
            .to_ascii_lowercase()
            .as_str(),
        "1" | "true" | "yes" | "on"
    );
    let agent_mode = !matches!(
        env::var("CHROME_AGENT_MODE")
            .unwrap_or_default()
            .trim()
            .to_ascii_lowercase()
            .as_str(),
        "0" | "false" | "no" | "off"
    );

    let disable_extensions = matches!(
        env::var("CHROME_DISABLE_EXTENSIONS")
            .unwrap_or_default()
            .trim()
            .to_ascii_lowercase()
            .as_str(),
        "1" | "true" | "yes" | "on"
    );
    let browser_bin = resolve_browser_binary();
    let browser_lang = resolve_browser_lang();

    let launch_targets: Vec<String> = if rt.extra_args.is_empty() {
        vec![rt.homepage.clone()]
    } else {
        rt.extra_args.clone()
    };

    println!(
        "Starting {} under {} (non-root UID={}) with local-only CDP 127.0.0.1:9222...",
        browser_bin, spec.edition_name, rt.uid
    );

    let procs_for_sig = procs.clone();
    let chrome_loop = async move {
        let mut backoff_secs: u64 = 2;
        loop {
            // Ensure X11 Display :0 and Xvnc are alive before starting Chromium (prevents blind 2s crash-loops)
            let x11_ok = Path::new("/tmp/.X11-unix/X0").exists()
                && xvnc_pid.map(|p| procs.is_child_alive(p)).unwrap_or(false);
            if !x11_ok {
                eprintln!(
                    "[WARN] [X11] 检测到 Xvnc 或 /tmp/.X11-unix/X0 不可用 (PID={:?})，正在尝试拉起 Xvnc...",
                    xvnc_pid
                );
                let _ = fs::remove_file("/tmp/.X0-lock");
                let _ = fs::remove_file("/tmp/.X11-unix/X0");
                xvnc_pid = driver.spawn_vnc(&rt, &procs);
                if !wait_for_x11_socket(&procs, xvnc_pid, 10_000).await {
                    eprintln!(
                        "[ERROR] [X11] Xvnc 拉起失败，{} 秒后重试（暂不启动 Chromium 以防死循环）...",
                        backoff_secs
                    );
                    tokio::time::sleep(Duration::from_secs(backoff_secs)).await;
                    backoff_secs = (backoff_secs * 2).min(15);
                    continue;
                }
                backoff_secs = 2;
            }

            for lock in [
                "/data/SingletonLock",
                "/data/SingletonCookie",
                "/data/SingletonSocket",
            ] {
                let _ = fs::remove_file(lock);
            }

            let started_at = Instant::now();
            let mut cmd = Command::new(&browser_bin);
            cmd.args([
                "--no-sandbox",
                "--test-type",
                "--disable-infobars",
                "--crash-dumps-dir=/tmp/crashpad",
                "--password-store=basic",
                "--disable-sync",
                "--disable-default-apps",
                "--no-first-run",
                "--no-default-browser-check",
                "--remote-debugging-port=9222",
                "--remote-allow-origins=*",
                "--start-maximized",
                "--user-data-dir=/data",
            ]);
            if disable_extensions {
                cmd.arg("--disable-extensions");
            }
            if let Some(ref lang) = browser_lang {
                if !rt.chrome_args.iter().any(|a| a.starts_with("--lang=")) {
                    cmd.arg(format!("--lang={}", lang));
                }
            }
            if browser_bin.contains("edge")
                && !rt
                    .chrome_args
                    .iter()
                    .any(|a| a.starts_with("--disable-features="))
            {
                cmd.arg("--disable-features=msEdgeStartupBoost,msImplicitSignin,msEdgeAccountConsistency");
            }
            if !rt
                .chrome_args
                .iter()
                .any(|a| a.starts_with("--disable-blink-features="))
            {
                cmd.arg("--disable-blink-features=AutomationControlled");
            }
            cmd.args(&gpu_flags);
            if agent_mode {
                cmd.args([
                    "--disable-background-timer-throttling",
                    "--disable-backgrounding-occluded-windows",
                    "--disable-renderer-backgrounding",
                    "--disable-ipc-flooding-protection",
                    "--disable-hang-monitor",
                ]);
            }
            if ignore_cert_errors {
                cmd.args([
                    "--ignore-certificate-errors",
                    "--allow-running-insecure-content",
                ]);
            }
            cmd.arg(format!("--window-size={}", rt.chrome_res));
            cmd.arg(format!("--window-position={}", rt.chrome_pos));
            if let Some(shm) = extra_shm_flag {
                cmd.arg(shm);
            }
            cmd.args(&rt.chrome_args);
            cmd.args(&launch_targets);

            match cmd.spawn() {
                Ok(child) => {
                    procs.track(Some(child.id()));
                    let code = procs.wait_child(child).await;
                    let ran_secs = started_at.elapsed().as_secs();
                    if ran_secs >= 15 {
                        backoff_secs = 2;
                    } else {
                        backoff_secs = (backoff_secs * 2).min(15);
                    }
                    println!(
                        "[Chromium] 进程已退出 (exit={}, 运行 {}s)，{} 秒后自动拉起...",
                        code, ran_secs, backoff_secs
                    );
                }
                Err(e) => {
                    backoff_secs = (backoff_secs * 2).min(15);
                    eprintln!("[Chromium] 启动失败: {}，{} 秒后重试...", e, backoff_secs);
                }
            }
            tokio::time::sleep(Duration::from_secs(backoff_secs)).await;
        }
    };

    #[cfg(unix)]
    {
        use tokio::signal::unix::{signal, SignalKind};
        let mut sigterm =
            signal(SignalKind::terminate()).expect("failed to register SIGTERM handler");
        let mut sigint =
            signal(SignalKind::interrupt()).expect("failed to register SIGINT handler");

        tokio::select! {
            _ = chrome_loop => {}
            _ = sigterm.recv() => {
                println!("[Shutdown] 收到 SIGTERM，正在优雅停止子进程...");
                procs_for_sig.graceful_shutdown().await;
            }
            _ = sigint.recv() => {
                println!("[Shutdown] 收到 SIGINT，正在优雅停止子进程...");
                procs_for_sig.graceful_shutdown().await;
            }
        }
    }

    #[cfg(not(unix))]
    {
        tokio::select! {
            _ = chrome_loop => {}
            _ = tokio::signal::ctrl_c() => {
                println!("[Shutdown] 收到退出信号，正在停止...");
                procs_for_sig.graceful_shutdown().await;
            }
        }
    }
}
