# Demo Observability Backends (Kubernetes — DEMO ONLY)

> **WARNING — DEMO ONLY:** These manifests deploy **unauthenticated, single-replica, ephemeral-storage** observability backends into a dedicated `alloydbomni-otel-demo` namespace so you can follow the Quickstart end-to-end immediately. **Do not use these manifests in production.**

All four manifests match the default `*.alloydbomni-otel-demo.svc.cluster.local` endpoints in [`../../common/exporters/`](../../common/exporters/), so they work out of the box from any `${NAMESPACE}` with zero URL edits.

| Demo Manifest | Matching Gateway Overlay | UI Access (`port-forward`) |
| :--- | :--- | :--- |
| [`otlp.yaml`](otlp.yaml) | [`../overlays/otlp/`](../overlays/otlp/kustomization.yaml) | `kubectl -n alloydbomni-otel-demo logs -f deploy/otlp-sink` |
| [`prometheus-loki.yaml`](prometheus-loki.yaml) | [`../overlays/prometheus-loki/`](../overlays/prometheus-loki/kustomization.yaml) | `kubectl -n alloydbomni-otel-demo port-forward svc/grafana 3000:3000` (`http://localhost:3000`, Prometheus & Loki pre-provisioned) |
| [`elasticsearch.yaml`](elasticsearch.yaml) | [`../overlays/elasticsearch/`](../overlays/elasticsearch/kustomization.yaml) | `kubectl -n alloydbomni-otel-demo port-forward svc/kibana 5601:5601` (`http://localhost:5601`) |
| [`kafka.yaml`](kafka.yaml) | [`../overlays/kafka/`](../overlays/kafka/kustomization.yaml) | `kubectl -n alloydbomni-otel-demo port-forward svc/kafka-ui 8080:8080` (`http://localhost:8080`, switch Key Serde to Base64/Hex) |

## Cleanup

Delete the dedicated demo namespace to remove all demo backend resources cleanly:

```bash
kubectl delete namespace alloydbomni-otel-demo
```
