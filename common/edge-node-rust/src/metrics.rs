use serde_json::{json, Value};
use std::sync::atomic::{AtomicI64, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

/// Reads cumulative non-loopback RX/TX byte counters from Linux `/proc/net/dev`.
pub fn read_container_nic_bytes() -> (u64, u64) {
    let content = match std::fs::read_to_string("/proc/net/dev") {
        Ok(c) => c,
        Err(_) => return (0, 0),
    };

    let mut rx_total: u64 = 0;
    let mut tx_total: u64 = 0;

    for line in content.lines().skip(2) {
        let Some((iface_raw, stats)) = line.split_once(':') else {
            continue;
        };
        let iface = iface_raw.trim();
        if iface.is_empty() || iface == "lo" {
            continue;
        }
        let cols: Vec<&str> = stats.split_whitespace().collect();
        if cols.len() >= 9 {
            if let Ok(rx) = cols[0].parse::<u64>() {
                rx_total = rx_total.saturating_add(rx);
            }
            if let Ok(tx) = cols[8].parse::<u64>() {
                tx_total = tx_total.saturating_add(tx);
            }
        }
    }

    (rx_total, tx_total)
}

#[derive(Debug, Clone, Copy)]
pub struct MetricsSnapshot {
    cur_nic_rx: u64,
    cur_nic_tx: u64,
    cur_cdp_rx: u64,
    cur_cdp_tx: u64,
}

pub struct EdgeMetricsTracker {
    baseline: Mutex<(u64, u64, u64, u64)>,
    cdp_rx_total: AtomicU64,
    cdp_tx_total: AtomicU64,
    active_streams: AtomicI64,
}

impl EdgeMetricsTracker {
    pub fn new() -> Arc<Self> {
        let (nic_rx, nic_tx) = read_container_nic_bytes();
        Arc::new(Self {
            baseline: Mutex::new((nic_rx, nic_tx, 0, 0)),
            cdp_rx_total: AtomicU64::new(0),
            cdp_tx_total: AtomicU64::new(0),
            active_streams: AtomicI64::new(0),
        })
    }

    pub fn add_cdp_rx(&self, bytes: u64) {
        self.cdp_rx_total.fetch_add(bytes, Ordering::Relaxed);
    }

    pub fn add_cdp_tx(&self, bytes: u64) {
        self.cdp_tx_total.fetch_add(bytes, Ordering::Relaxed);
    }

    pub fn inc_streams(&self) {
        self.active_streams.fetch_add(1, Ordering::Relaxed);
    }

    pub fn dec_streams(&self) {
        let _ = self
            .active_streams
            .fetch_update(Ordering::Relaxed, Ordering::Relaxed, |v| {
                Some((v - 1).max(0))
            });
    }

    /// Samples delta metrics without advancing baseline until `commit` is called after send succeeds.
    pub fn sample_report(&self) -> (Value, MetricsSnapshot) {
        let (cur_nic_rx, cur_nic_tx) = read_container_nic_bytes();
        let cur_cdp_rx = self.cdp_rx_total.load(Ordering::Relaxed);
        let cur_cdp_tx = self.cdp_tx_total.load(Ordering::Relaxed);
        let active = self.active_streams.load(Ordering::Relaxed).max(0);

        let (last_nic_rx, last_nic_tx, last_cdp_rx, last_cdp_tx) = {
            let guard = self.baseline.lock().unwrap();
            *guard
        };

        let net_rx_delta = if cur_nic_rx >= last_nic_rx {
            cur_nic_rx - last_nic_rx
        } else {
            cur_nic_rx
        };
        let net_tx_delta = if cur_nic_tx >= last_nic_tx {
            cur_nic_tx - last_nic_tx
        } else {
            cur_nic_tx
        };
        let cdp_rx_delta = cur_cdp_rx.saturating_sub(last_cdp_rx);
        let cdp_tx_delta = cur_cdp_tx.saturating_sub(last_cdp_tx);

        let payload = json!({
            "type": "metrics_report",
            "net_rx_delta": net_rx_delta,
            "net_tx_delta": net_tx_delta,
            "cdp_rx_delta": cdp_rx_delta,
            "cdp_tx_delta": cdp_tx_delta,
            "active_streams": active,
        });

        let snap = MetricsSnapshot {
            cur_nic_rx,
            cur_nic_tx,
            cur_cdp_rx,
            cur_cdp_tx,
        };
        (payload, snap)
    }

    pub fn commit(&self, snap: MetricsSnapshot) {
        let mut guard = self.baseline.lock().unwrap();
        *guard = (
            snap.cur_nic_rx,
            snap.cur_nic_tx,
            snap.cur_cdp_rx,
            snap.cur_cdp_tx,
        );
    }
}
