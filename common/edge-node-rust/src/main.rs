#[tokio::main]
async fn main() {
    edge_node_core::agent::run_standalone_cli().await;
}
