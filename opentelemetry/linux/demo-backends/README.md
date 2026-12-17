# Demo Observability Backends (Linux — DEMO ONLY)

> **WARNING — DEMO ONLY:** These manifests run **unauthenticated, ephemeral-storage** observability backends on `127.0.0.1` of your Central Gateway VM using stock RHEL 9 / Rocky Linux 9 `podman` (`podman kube play`)—no extra RPM repositories or `docker-compose` required. While the OpenTelemetry Collector Gateway itself runs as a native RPM (`otelcol-contrib` / `otelcol-google`), using ephemeral Podman containers for the demo backends avoids installing third-party backend RPMs or Java runtimes onto your host OS. **Do not use these manifests in production.**

## Usage

1. Install `podman` (from the stock RHEL 9 / Rocky Linux 9 AppStream repo; only needed for demo backends) and start **one** demo backend from `opentelemetry/linux/demo-backends/` on the Central Gateway VM:

   ```bash
   sudo dnf install -y podman
   sudo podman kube play <manifest>.yaml
   ```

2. When copying the matching [`../../common/exporters/`](../../common/exporters/) file to `/etc/otelcol-contrib/exporter.yaml`, point the demo hostname to `127.0.0.1`:

   ```bash
   # For prometheus-loki, elasticsearch, or kafka:
   sed 's/[a-z-]*\.alloydbomni-otel-demo\.svc\.cluster\.local/127.0.0.1/g' \
     ../../common/exporters/prometheus-loki/exporter.yaml \
     | sudo tee /etc/otelcol-contrib/exporter.yaml >/dev/null

   # For otlp (uses port 14317 to avoid the gateway's own :4317 receiver):
   sed 's/otlp-sink\.alloydbomni-otel-demo\.svc\.cluster\.local:4317/127.0.0.1:14317/g' \
     ../../common/exporters/otlp/exporter.yaml \
     | sudo tee /etc/otelcol-contrib/exporter.yaml >/dev/null
   ```

| Demo Manifest | Listening Endpoints (`127.0.0.1`) | Inspect / UI Access (via SSH tunnel) |
| :--- | :--- | :--- |
| [`otlp.yaml`](otlp.yaml) | OTLP gRPC `:14317` | `sudo podman logs -f alloydbomni-demo-otlp-otlp-sink` |
| [`prometheus-loki.yaml`](prometheus-loki.yaml) | Prometheus `:9090`, Loki `:3100`, Grafana `:3000` | `ssh -L 3000:127.0.0.1:3000 <gateway-vm>` → `http://127.0.0.1:3000` |
| [`elasticsearch.yaml`](elasticsearch.yaml) | Elasticsearch `:9200`, Kibana `:5601` | `ssh -L 5601:127.0.0.1:5601 <gateway-vm>` → `http://127.0.0.1:5601` |
| [`kafka.yaml`](kafka.yaml) | Kafka `:9092`, Kafka UI `:8080` | `ssh -L 8080:127.0.0.1:8080 <gateway-vm>` → `http://127.0.0.1:8080` (switch Key Serde to Base64/Hex) |

## Cleanup

Stop and remove the demo Pod cleanly:

```bash
sudo podman kube down <manifest>.yaml
# Optional (removes all unused Podman volumes on the host if you later edit a demo manifest):
# sudo podman volume prune -f
```
