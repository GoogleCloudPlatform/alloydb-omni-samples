# OpenTelemetry Integration Samples for AlloyDB Omni on Kubernetes

This directory contains reference manifests for exporting PostgreSQL logs (`postgresql.log`, `postgresql.internal`, and `postgresql.audit` — see [Configure log rotation](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/configure-log-rotation)) and [AlloyDB Omni metrics](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/reference/omni-metrics) (`:9187`) to OpenTelemetry-compatible observability backends. Because the [OpenTelemetry Collector](https://opentelemetry.io/docs/collector/) supports highly flexible pipelines, processors, and exporters, adapt these manifests as needed for your environment.

## Architecture

1. **Tier 1 — Per-Database-Pod Logging Sidecar (`fluentbit-sidecar.yaml`)**: Runs Fluent Bit (`docker.io/fluent/fluent-bit:3.1.9`) alongside AlloyDB Omni primary and HA standby database containers using the [`Sidecar`](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/kubernetes-sidecar-container) custom resource. Tails `/obs/diagnostic/` with persistent SQLite offsets on `/obs/`, collapses multi-line PostgreSQL DDL/audit entries via a `multiline-postgres` parser, injects Kubernetes Downward API labels (`dbnamespace`, `dbcluster`, `dbinstance`, `dbnode`), preserves `Guaranteed` Pod QoS (`requests == limits`), and forwards logs over OTLP/HTTP (`:4318`) with `Retry_Limit False`.
2. **Tier 2 — Per-Namespace OpenTelemetry Collector Gateway (`otel-gateway-*.yaml`)**: Discovers all [AlloyDB Omni monitoring service endpoints](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/manage#monitor) (`alloydbomni.internal.dbadmin.goog/task-type=monitoring`) across primary, HA standby, and read pool instances using namespace-scoped RBAC (`Role` / `RoleBinding`), aggregates AlloyDB Omni metrics into `_per_dbinstance_*` and `_per_dbcluster_*` rollups, and exports logs and metrics to your OTLP-compatible observability backend.

> **Note:** In AlloyDB Omni Kubernetes operator 1.10.0, `spec.primarySpec.sidecarRef` injects the logging sidecar into Primary and HA Standby pods (`enableStandbyAsReadReplica: true`), while standalone `DBInstance` read pool pods export Prometheus metrics (`:9187`) only.

## Files

| File | Description |
| :--- | :--- |
| [`fluentbit-sidecar.yaml`](fluentbit-sidecar.yaml) | Shared Fluent Bit `ConfigMap` (`fluentbit-otel-sidecar-config`) and `Sidecar` CR (`fluentbit-otel-sidecar`). |
| [`otel-gateway-otlp.yaml`](otel-gateway-otlp.yaml) | OTel Collector Gateway exporting via OTLP gRPC (`:4317`) and OTLP/HTTP (`:4318`) (Datadog, Splunk, Dynatrace, New Relic, Grafana Tempo/Mimir/Loki, etc.). |
| [`otel-gateway-gcp.yaml`](otel-gateway-gcp.yaml) | [Google-built OpenTelemetry Collector](https://docs.cloud.google.com/stackdriver/docs/instrumentation/google-built-otel) (`otelcol-google:0.166.0`) exporting logs to Cloud Logging and metrics/rollups to Cloud Monitoring (defaults to GKE Workload Identity; includes inline comments for explicit service account key mode). |
| [`otel-gateway-elasticsearch.yaml`](otel-gateway-elasticsearch.yaml) | OTel Collector Gateway exporting logs and metrics to Elasticsearch 8.x / OpenSearch. |
| [`otel-gateway-prometheus.yaml`](otel-gateway-prometheus.yaml) | OTel Collector Gateway exporting metrics and rollups via Prometheus Remote Write (`prometheusremotewrite`). |
| [`otel-gateway-loki.yaml`](otel-gateway-loki.yaml) | OTel Collector Gateway exporting logs to Grafana Loki 3.x via native OTLP HTTP (`/otlp`). |
| [`otel-gateway-kafka.yaml`](otel-gateway-kafka.yaml) | OTel Collector Gateway exporting logs (`alloydb-omni-logs`) and metrics/rollups (`alloydb-omni-metrics`) to Apache Kafka (`otlp_json`, `snappy` compression). |
| [`otel-gateway-openshift-redhat.yaml`](otel-gateway-openshift-redhat.yaml) | OpenShift-certified OTel Collector Gateway using the [Red Hat build of OpenTelemetry](https://docs.redhat.com/en/documentation/red_hat_build_of_opentelemetry/) (`registry.redhat.io/rhosdt/opentelemetry-collector-rhel9`, `restricted-v2` SCC). |
| [`otel-gateway-openshift-contrib.yaml`](otel-gateway-openshift-contrib.yaml) | OpenShift `restricted-v2` SCC variant using upstream `otel/opentelemetry-collector-contrib` (no hardcoded `fsGroup`; includes metric aggregation rules). |

## OpenShift Notes (`restricted-v2` SCC & Red Hat Build)

* **Logging Sidecar (`fluentbit-sidecar.yaml`)**: Uses `docker.io/fluent/fluent-bit:3.1.9` with `runAsNonRoot: true`, `privileged: false`, `allowPrivilegeEscalation: false`, `seccompProfile: RuntimeDefault`, and `capabilities.drop: ["ALL"]` (no hardcoded UID/GID), so it works unmodified on both GKE/vanilla Kubernetes and OpenShift `restricted-v2` SCC while preserving `Guaranteed` Pod QoS.
* **Red Hat build of OpenTelemetry (`otel-gateway-openshift-redhat.yaml`)**: Recommended on OpenShift when a Red Hat–certified collector image (`registry.redhat.io/rhosdt/opentelemetry-collector-rhel9`) is required. It has limited exporter and processor support compared to the upstream collector—see the [Red Hat build of OpenTelemetry documentation](https://docs.redhat.com/en/documentation/red_hat_build_of_opentelemetry/) for supported components.
* **Upstream `opentelemetry-collector-contrib` on OpenShift (`otel-gateway-openshift-contrib.yaml`)**: If the functionality or exporter you need is not supported in the Red Hat–certified image, start from `otel-gateway-openshift-contrib.yaml` (or remove the hardcoded `fsGroup: 10001` line from any other `otel-gateway-*.yaml` manifest, since OpenShift `restricted-v2` assigns `fsGroup` automatically) while keeping `runAsNonRoot: true`, `privileged: false`, `allowPrivilegeEscalation: false`, and `capabilities.drop: ["ALL"]`.

## Quickstart

1. Replace placeholder values (`default` namespace, `dbcluster-sample`, `<YOUR_GCP_PROJECT_ID>`, backend endpoints, Kafka brokers, and credentials) in the manifests you select.
2. Deploy the OTel Collector Gateway for your backend (for example, OTLP):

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
