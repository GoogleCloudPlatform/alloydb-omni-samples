# OpenTelemetry Integration Samples for AlloyDB Omni on Kubernetes

This directory contains production-validated manifests for exporting PostgreSQL logs (`postgresql.log`, `postgresql.internal`, `postgresql.audit`) and AlloyDB Omni Prometheus metrics (`:9187`) to OpenTelemetry-compatible observability backends.

## Architecture

1. **Tier 1 — Per-Pod Logging Sidecar (`fluentbit-sidecar.yaml`)**: Runs Fluent Bit (`3.1.9`) alongside AlloyDB Omni primary and HA standby database containers using the `Sidecar` custom resource. Tails `/obs/diagnostic/` with persistent SQLite offsets on `/obs/`, collapses multi-line PostgreSQL DDL/audit entries via a `multiline-postgres` parser, injects Kubernetes Downward API labels (`dbnamespace`, `dbcluster`, `dbinstance`, `dbnode`), preserves `Guaranteed` Pod QoS (`requests == limits`), and forwards logs over OTLP/HTTP (`:4318`) with `Retry_Limit False`.
2. **Tier 2 — Central OpenTelemetry Collector Gateway (`otel-gateway-*.yaml`)**: Discovers all `monitoring-agent` Services (`alloydbomni.internal.dbadmin.goog/task-type=monitoring`) across primary, HA standby, and read pool instances, aggregates 104 AlloyDB Omni metric families into `_per_dbinstance_*` and `_per_dbcluster_*` rollups via `metricstransform`, and exports logs and metrics to your chosen backend.

> **Note:** In AlloyDB Omni Kubernetes operator 1.10.0, `spec.primarySpec.sidecarRef` injects the logging sidecar into Primary and HA Standby pods (`enableStandbyAsReadReplica: true`), while standalone `DBInstance` read pool pods export Prometheus metrics (`:9187`) only.

## Files

| File | Description |
| :--- | :--- |
| [`fluentbit-sidecar.yaml`](fluentbit-sidecar.yaml) | Shared Fluent Bit `ConfigMap` (`fluentbit-otel-sidecar-config`) and `Sidecar` CR (`fluentbit-otel-sidecar`). |
| [`otel-gateway-otlp.yaml`](otel-gateway-otlp.yaml) | Central OTel Collector Gateway exporting via OTLP gRPC (`:4317`) and OTLP/HTTP (`:4318`) (compatible with Datadog, Splunk, Dynatrace, New Relic, Grafana Tempo/Mimir/Loki, etc.). |
| [`otel-gateway-gcp.yaml`](otel-gateway-gcp.yaml) | Central OTel Collector Gateway exporting to Google Cloud Logging and Cloud Monitoring (`googlecloud` exporter; supports both GKE Workload Identity and service account key). |
| [`otel-gateway-elasticsearch.yaml`](otel-gateway-elasticsearch.yaml) | Central OTel Collector Gateway exporting to Elasticsearch 8.x / OpenSearch Data Streams (`logs-alloydbomni-default*` and `metrics-prometheusreceiver-default*`). |
| [`otel-gateway-prometheus.yaml`](otel-gateway-prometheus.yaml) | Central OTel Collector Gateway exposing a Prometheus scrape endpoint (`:9187`) and optional `prometheusremotewrite` push. |
| [`otel-gateway-loki.yaml`](otel-gateway-loki.yaml) | Central OTel Collector Gateway exporting logs to Grafana Loki via native OTLP (`/otlp`) or legacy push (`/loki/api/v1/push`). |
| [`otel-gateway-openshift-redhat.yaml`](otel-gateway-openshift-redhat.yaml) | OpenShift-certified Central OTel Collector Gateway using the Red Hat build of OpenTelemetry (`registry.redhat.io/rhosdt/opentelemetry-collector-rhel9`, `restricted-v2` SCC, raw metrics + OTLP logs). |

## OpenShift Notes (`restricted-v2` SCC & Red Hat Build)

*   **Logging Sidecar (`fluentbit-sidecar.yaml`)**: Uses `docker.io/fluent/fluent-bit:3.1.9` with `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, and `capabilities.drop: ["ALL"]` (no hardcoded UID/GID), so it works unmodified on both GKE/vanilla Kubernetes and OpenShift `restricted-v2` SCC while preserving `Guaranteed` Pod QoS.
*   **Red Hat build of OpenTelemetry (`otel-gateway-openshift-redhat.yaml`)**: Recommended on OpenShift when a Red Hat–certified collector image (`registry.redhat.io/rhosdt/opentelemetry-collector-rhel9`) is required. It supports `otlp_grpc`, `otlp_http` (recommended for OpenShift Logging / LokiStack / Loki 3.x), `prometheus`, `prometheus_remote_write`, and `googlecloud` exporters under `restricted-v2` SCC, but does **not** include the `metricstransform` processor or `elasticsearch` exporter.
*   **Upstream `opentelemetry-collector-contrib` on OpenShift**: If you need the 104-metric `metricstransform` `_per_dbinstance_*` / `_per_dbcluster_*` rollups or the `elasticsearch` exporter on OpenShift, use one of the 5 `otel-gateway-*.yaml` manifests and remove the `fsGroup: 10001` line (OpenShift `restricted-v2` assigns `fsGroup` automatically).

## Quickstart

1. Replace placeholder values (`default` namespace, `dbcluster-sample`, `<YOUR_GCP_PROJECT_ID>`, backend endpoints, and credentials) in the manifests you select.
2. Deploy the Central OTel Collector Gateway for your backend (for example, OTLP):

   ```bash
   kubectl apply -f opentelemetry/otel-gateway-otlp.yaml
   ```

3. Deploy the Fluent Bit logging sidecar `ConfigMap` and `Sidecar` CR:

   ```bash
   kubectl apply -f opentelemetry/fluentbit-sidecar.yaml
   ```

4. Reference `fluentbit-otel-sidecar` in your `DBCluster` manifest under `spec.primarySpec.sidecarRef`:

   ```yaml
   spec:
     primarySpec:
       sidecarRef:
         name: fluentbit-otel-sidecar
   ```
