# OpenTelemetry Integration Samples for AlloyDB Omni on Kubernetes

This directory contains Kustomize manifests and Fluent Bit sidecar configs for exporting PostgreSQL logs (`postgresql.log`, `postgresql.internal`, and `postgresql.audit` — see [Configure log rotation](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/configure-log-rotation)) and [AlloyDB Omni metrics](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/reference/omni-metrics) (`:9187`) to OpenTelemetry-compatible observability backends. The shared aggregation and exporter configs live in [`../common/`](../common/) so Kubernetes and Linux stay in sync.

> For Linux RPM orchestrator (RHEL 9 / Rocky Linux 9) deployments, see [`../linux/README.md`](../linux/README.md).

## Quickstart

1. Set your target namespace (the namespace where your `DBCluster` runs):

   ```bash
   export NAMESPACE=default   # change to your DBCluster namespace
   ```

2. **(Optional — Demo Only)** To test end-to-end immediately without an existing observability backend, deploy one of the **unauthenticated, ephemeral-storage demo backends** from [`demo-backends/`](demo-backends/README.md) (for example, `prometheus-loki` — includes Prometheus, Loki 3.x, and Grafana with datasources pre-provisioned). **Do not use `demo-backends/` in production:**

   ```bash
   kubectl apply -f opentelemetry/k8s/demo-backends/prometheus-loki.yaml
   ```

3. Generate the complete, merged gateway manifest for your matching backend overlay from [Overlays & Backend Setup](#overlays--backend-setup) (for example, `prometheus-loki` or `otlp`):

   ```bash
   kubectl kustomize opentelemetry/k8s/overlays/prometheus-loki \
     | envsubst '${NAMESPACE}' > otel-gateway.yaml
   ```

   *(For **Google Cloud**, no demo backend is needed—export `GCP_PROJECT_ID` so the Workload Identity annotation and `googlecloud` exporter project are populated:)*

   ```bash
   export GCP_PROJECT_ID=my-gcp-project
   kubectl kustomize opentelemetry/k8s/overlays/gcp \
     | envsubst '${NAMESPACE} ${GCP_PROJECT_ID}' > otel-gateway.yaml
   ```

4. **If targeting your own production backend** (non-GCP overlays), open `otel-gateway.yaml` to replace the `.alloydbomni-otel-demo.` default endpoint URL and add TLS and authentication. **If using a demo backend from Step 2** (or `overlays/gcp` after setting up IAM below), apply directly:

   ```bash
   kubectl apply -f otel-gateway.yaml
   ```

5. Generate and apply the Fluent Bit logging sidecar `ConfigMap` and `Sidecar` CR (always pass `'${NAMESPACE}'` to `envsubst` so Fluent Bit's `$log` key is preserved):

   ```bash
   envsubst '${NAMESPACE}' < opentelemetry/k8s/fluentbit-sidecar.yaml > fluentbit-sidecar.yaml
   kubectl apply -f fluentbit-sidecar.yaml
   ```

6. Reference `alloydbomni-fluentbit-sidecar` in your `DBCluster` manifest under `spec.primarySpec.sidecarRef`:

   ```yaml
   spec:
     primarySpec:
       sidecarRef:
         name: alloydbomni-fluentbit-sidecar
   ```

7. *(If using a demo backend)* Open the demo UI (for example, Grafana with Prometheus & Loki pre-wired) and remove the demo namespace when finished:

   ```bash
   kubectl -n alloydbomni-otel-demo port-forward svc/grafana 3000:3000
   # Open http://localhost:3000 -> Explore
   # Cleanup demo backend: kubectl delete namespace alloydbomni-otel-demo
   ```

## Overlays & Backend Setup

> **Note:** These overlays are **representative examples** for a few common backends, not an exhaustive list. Exporter endpoints, TLS, and authentication depend on how your observability backend is deployed—each sample provides a minimal, auth-agnostic exporter config; add TLS/auth and any required Kubernetes `Secret`s per your backend's OpenTelemetry exporter docs (or swap in any exporter from the [OpenTelemetry Collector exporters catalog](https://opentelemetry.io/docs/collector/components/#exporters)).

| Overlay | Shared Exporter Config | What to Customize in Generated `otel-gateway.yaml` |
| :--- | :--- | :--- |
| [`overlays/otlp/`](overlays/otlp/kustomization.yaml) | [`common/exporters/otlp/exporter.yaml`](../common/exporters/otlp/exporter.yaml) | Replace `endpoint`; configure TLS and auth `headers` per [OTLP exporter docs](https://github.com/open-telemetry/opentelemetry-collector/tree/main/exporter/otlpexporter). |
| [`overlays/gcp/`](overlays/gcp/kustomization.yaml) | [`common/exporters/gcp/exporter.yaml`](../common/exporters/gcp/exporter.yaml) | Uses [`otelcol-google:0.166.0`](https://docs.cloud.google.com/stackdriver/docs/instrumentation/google-built-otel). On GKE, create (or update `patch.yaml` to match) GSA `otel-gateway@${GCP_PROJECT_ID}.iam.gserviceaccount.com`, grant it project roles `roles/logging.logWriter` and `roles/monitoring.metricWriter`, and bind `roles/iam.workloadIdentityUser` on that GSA to `serviceAccount:${GCP_PROJECT_ID}.svc.id.goog[${NAMESPACE}/alloydbomni-otel-gateway-sa]`. Outside GKE, remove the ServiceAccount annotation and mount a `GOOGLE_APPLICATION_CREDENTIALS` Secret. |
| [`overlays/elasticsearch/`](overlays/elasticsearch/kustomization.yaml) | [`common/exporters/elasticsearch/exporter.yaml`](../common/exporters/elasticsearch/exporter.yaml) | Replace `endpoints`; configure `api_key` or `user`/`password` and TLS per [Elasticsearch exporter docs](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/elasticsearchexporter). *(In OTel data-stream mode, metrics write to `metrics-prometheusreceiver-default`.)* |
| [`overlays/prometheus-loki/`](overlays/prometheus-loki/kustomization.yaml) | [`common/exporters/prometheus-loki/exporter.yaml`](../common/exporters/prometheus-loki/exporter.yaml) | Replace Prometheus Remote Write URL (`--web.enable-remote-write-receiver` enabled) and Loki 3.x `/otlp` URL; add TLS, bearer auth, or multi-tenant `X-Scope-OrgID` as needed. |
| [`overlays/kafka/`](overlays/kafka/kustomization.yaml) | [`common/exporters/kafka/exporter.yaml`](../common/exporters/kafka/exporter.yaml) | Replace `brokers`; add `auth.tls` / `auth.sasl` per [Kafka exporter docs](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/kafkaexporter). *(Switch Kafka UI Key Serde to Base64/Hex to inspect resource-hash keys.)* |
| [`overlays/openshift-contrib/`](overlays/openshift-contrib/kustomization.yaml) | Extends `overlays/otlp` (swap to any overlay) | Removes `fsGroup: 10001` for OpenShift `restricted-v2` SCC while keeping all 62 metric aggregations. |
| [`overlays/openshift-redhat/`](overlays/openshift-redhat/kustomization.yaml) | [`overlays/openshift-redhat/config.yaml`](overlays/openshift-redhat/config.yaml) | OpenShift-certified [Red Hat build of OpenTelemetry](https://docs.redhat.com/en/documentation/red_hat_build_of_opentelemetry/) (`rhosdt`, `restricted-v2` SCC); single-file `config.yaml` exporting raw per-node metrics and logs via `otlp_grpc` by default (`prometheusremotewrite`, `otlphttp`, and `kafka` are also supported; `metricstransform` and `elasticsearch` are not included in `rhosdt`). |

### Supporting Files

* [`fluentbit-sidecar.yaml`](fluentbit-sidecar.yaml): Shared Fluent Bit `ConfigMap` (`alloydbomni-fluentbit-sidecar-config`) and `Sidecar` CR (`alloydbomni-fluentbit-sidecar`).
* [`base/`](base/): Shared Kubernetes RBAC (`ServiceAccount`, `Role`, `RoleBinding`), 10Gi queue PVC, `Service`, `Deployment`, and Kubernetes Prometheus Service Discovery config (`platform.yaml`).
* [`demo-backends/`](demo-backends/README.md): Optional **demo-only** (no-auth, ephemeral) backends (`otlp`, `prometheus-loki`, `elasticsearch`, `kafka`) in namespace `alloydbomni-otel-demo` matching the default exporter URLs.
* [`../common/`](../common/): Shared 62-metric aggregation configs (`contrib/aggregations.yaml`, `google/aggregations.yaml`) and backend `exporters/` reused by both Kubernetes and Linux.

## Environment Assumptions & Customization

Review these defaults before applying your generated `otel-gateway.yaml` and `fluentbit-sidecar.yaml`:

* **Namespace (`${NAMESPACE}`):** All manifests are parameterized with `${NAMESPACE}` across `metadata.namespace`, `RoleBinding` subjects, Prometheus service discovery (`kubernetes_sd_configs.namespaces`), and Fluent Bit's gateway host (`alloydbomni-otel-gateway.${NAMESPACE}.svc.cluster.local`). Always render with `envsubst '${NAMESPACE}'` (never bare `envsubst`, which would strip Fluent Bit's `$log`).
  * **Monitoring multiple namespaces from one gateway:** Change `Role`/`RoleBinding` to `ClusterRole`/`ClusterRoleBinding` (set `roleRef.kind: ClusterRole` and remove `metadata.namespace` from both cluster-scoped objects while keeping `subjects[0].namespace`), remove the entire `namespaces:` block under `kubernetes_sd_configs`, and deploy `fluentbit-sidecar.yaml` in each `DBCluster` namespace pointing `Host` to `alloydbomni-otel-gateway.<GATEWAY_NAMESPACE>.svc.cluster.local` (`Sidecar` CRs are namespace-scoped).
* **Default `StorageClass` (`ReadWriteOnce`, `10Gi`):** `alloydbomni-otel-gateway-queue-pvc` uses your cluster's default `StorageClass`. If your cluster has no default `StorageClass`, add `storageClassName: <YOUR_STORAGE_CLASS>` to the PVC in `otel-gateway.yaml`.
* **`fsGroup: 10001` (OpenShift `restricted-v2` SCC):** `base/deployment.yaml` sets `fsGroup: 10001` for PVC write access on GKE/vanilla Kubernetes. On OpenShift, use `overlays/openshift-contrib` (or `overlays/openshift-redhat`) which removes `fsGroup` automatically.
* **Cluster discovery scope:** By default, `relabel_configs` discovers **all** `DBCluster`s in `${NAMESPACE}` (`regex: .+`); narrow the regex in `otel-gateway.yaml` if you want to monitor a subset.
* **Backend endpoints, TLS & auth:** Exporter samples intentionally omit dummy `Secret`s and default to placeholder URLs with `tls.insecure: true` for initial setup. Edit the generated `otel-gateway.yaml` to set real endpoints, enable TLS, and mount any credential `Secret`s required by your backend.

## Architecture

1. **Tier 1 — Per-Database-Pod Logging Sidecar (`fluentbit-sidecar.yaml`)**: Runs Fluent Bit (`docker.io/fluent/fluent-bit:3.1.9`) alongside each AlloyDB Omni database container using the [`Sidecar`](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/kubernetes-sidecar-container) custom resource. Tails `/obs/diagnostic/` with persistent SQLite offsets on `/obs/`, collapses multi-line PostgreSQL DDL/audit entries via a `multiline-postgres` parser, injects Kubernetes Downward API labels (`dbnamespace`, `dbcluster`, `dbinstance`, `dbnode`), preserves `Guaranteed` Pod QoS (`requests == limits`), and forwards logs over OTLP/HTTP (`:4318`) with `Retry_Limit False`.
2. **Tier 2 — Per-Namespace OpenTelemetry Collector Gateway (`overlays/*`)**: Discovers all [AlloyDB Omni monitoring service endpoints](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/manage#monitor) (`alloydbomni.internal.dbadmin.goog/task-type=monitoring`) across primary and standby pods using namespace-scoped RBAC (`Role` / `RoleBinding`), scrapes on a `60s` cadence matching `alloydbomni-monitor`, branches raw per-node metrics via `forward` while computing [62 AlloyDB Cloud–aligned `_per_dbinstance_*` aggregations](../README.md#aggregated-metrics-reference-alloydb-omni-vs-alloydb-for-postgresql) (15 gauges, 44 rate-converted counters, and 3 derived `0..1` ratios for CPU utilization and Chill Cache hit rate), and exports logs and metrics to your observability backend.

### Two-Tier Architecture

A single `alloydbomni-otel-gateway` Deployment and shared `alloydbomni-fluentbit-sidecar` CR can serve **multiple DBClusters** in the same namespace out of the box (logs and `_per_dbinstance_*` metric aggregations are automatically isolated by `dbnamespace`, `dbcluster`, and `dbinstance`).

```mermaid
flowchart LR
    subgraph DBClusters["Tier 1: Database Pods (Multiple DBClusters in Namespace)"]
        subgraph ClusterA["DBCluster A (1 Primary + Multiple Standbys)"]
            subgraph PodA1["Primary Pod"]
                PGA1["PostgreSQL\n/obs/diagnostic/*"]
                FBA1["Fluent Bit Sidecar\n(tail + enrich.lua)"]
                MONA1["Monitoring Exporter\n(:9187 /metrics)"]
                PGA1 --> FBA1
            end
            subgraph PodA2["Standby Pods (1..N)"]
                PGA2["PostgreSQL\n/obs/diagnostic/*"]
                FBA2["Fluent Bit Sidecar\n(tail + enrich.lua)"]
                MONA2["Monitoring Exporter\n(:9187 /metrics)"]
                PGA2 --> FBA2
            end
        end
        subgraph ClusterB["DBCluster B (1 Primary + Multiple Standbys)"]
            subgraph PodB1["Primary & Standby Pods"]
                PGB1["PostgreSQL\n/obs/diagnostic/*"]
                FBB1["Fluent Bit Sidecar\n(tail + enrich.lua)"]
                MONB1["Monitoring Exporter\n(:9187 /metrics)"]
                PGB1 --> FBB1
            end
        end
    end

    subgraph Gateway["Tier 2: Single Central OTel Collector Gateway"]
        OTEL["alloydbomni-otel-gateway Deployment\n(otelcol-contrib / otelcol-google /\nRed Hat OTel)"]
        PVC["Persistent Retry Queue\n(RWO PVC: file_storage/queue)"]
        OTEL --- PVC
    end

    subgraph Backends["Observability Backends (Choose One — or Mix & Match)"]
        B1["Generic OTLP\n(Datadog, Splunk, New Relic, etc.)"]
        B2["Google Cloud\n(Cloud Logging & Monitoring)"]
        B3["Elasticsearch / OpenSearch"]
        B4["Grafana Stack\n(Prometheus + Loki)"]
        B5["Apache Kafka"]
    end

    FBA1 -- "OTLP/HTTP :4318" --> OTEL
    FBA2 -- "OTLP/HTTP :4318" --> OTEL
    FBB1 -- "OTLP/HTTP :4318" --> OTEL
    OTEL -- "Scrape :9187" --> MONA1
    OTEL -- "Scrape :9187" --> MONA2
    OTEL -- "Scrape :9187" --> MONB1
    OTEL --> B1
    OTEL --> B2
    OTEL --> B3
    OTEL --> B4
    OTEL --> B5
```

### OpenTelemetry Collector Internal Pipeline

```mermaid
flowchart LR
    subgraph OTelPod["Single OTel Collector Gateway Pod"]
        subgraph Metrics["Metrics Pipeline"]
            MR["Auto-discover & scrape :9187\n(every 60s)"]
            MF["Keep AlloyDB Omni\nmetrics only"]
            MRAW["Raw Per-Node Metrics\n(pass through untouched)"]
            MAGG["Per-Instance Aggregations\n(15 gauges, 44 counter rates,\n3 CPU & cache ratios)"]
            MR --> MF
            MF --> MRAW
            MF --> MAGG
        end

        subgraph Logs["Logs Pipeline"]
            LR["Receive logs from Fluent Bit\n(OTLP :4318 / :4317)"]
            LP["Enrich & batch\n(cluster / instance / node labels)"]
            LR --> LP
        end

        subgraph Exporters["Exporters (Retry Queue)"]
            E["OTLP · Google Cloud · Elasticsearch\nPrometheus + Loki · Kafka"]
        end

        MRAW --> E
        MAGG --> E
        LP --> E
    end
```

<details>
<summary>Detailed processor pipeline across <code>aggregations.yaml</code> + <code>platform.yaml</code> + <code>exporter.yaml</code> (click to expand)</summary>

The gateway passes three `--config` files (`aggregations.yaml`, `platform.yaml`, `exporter.yaml`) that OpenTelemetry Collector deep-merges at startup *(except `overlays/openshift-redhat`, which uses a single raw-only `config.yaml`)*:

* **`metrics/ingest`**: `prometheus` (Kubernetes Service Discovery on `:9187`, `scrape_interval: 60s`) → `memory_limiter` → `filter/keep_omni_metrics` → `forward` connector.
* **`metrics/raw`**: `forward` → `resource/normalize_metrics` → `batch/raw` (`send_batch_max_size: 4096`, `10s`) → backend exporter (raw per-node cumulative counters and gauges stay untouched).
* **`metrics/agg`**: `forward` → `filter/drop_no_value` (drops `FLAG_NO_RECORDED_VALUE` staleness markers) → `cumulativetodelta` (`initial_value: drop`, `max_staleness: 5m`) → `filter/drop_stale_delta` (guards 60s refresh jitter) → `deltatorate` → `metricsgeneration/cpu_per_node` → `transform/scale_cpu_util` (`0..1` ratio) → `resource/normalize_metrics` → `batch/metrics` (`60s`) → `groupbyattrs/metrics` → `transform/align_metrics` (`60s`) → `metricstransform` (61 per-instance rules + 2 internal Chill Cache helpers) → `groupbyattrs/per_dbinstance` → `metricsgeneration/chill_cache` (weighted `0..1` hit ratio) → `transform/restore_dbinstance_attrs` (restores grouping labels & scales `cpu_mcpu` → `cpu_vcpus`) → `filter/keep_agg_only` (emits only the 62 `_per_dbinstance_*` metrics) → `batch/agg_export` → backend exporter. *(In `overlays/gcp`, `otelcol-google` uses underscore names: `cumulative_to_delta`, `delta_to_rate`, `metrics_transform`.)*
* **`logs`**: `otlp` (`:4318` / `:4317`) → `memory_limiter` → `groupbyattrs/logs` → `transform/preserve_log_labels` → `batch/logs` → backend exporter.

</details>

## Splitting or Mixing and Matching Backends

Every overlay exports **both metrics and logs** by default. Because the metrics pipelines (`service.pipelines.metrics/ingest`, `metrics/raw`, `metrics/agg`) and logs pipeline (`service.pipelines.logs`) are independent inside the OpenTelemetry Collector, you can edit your generated `otel-gateway.yaml` to:

* **Mix and match backends (edit `exporter.yaml` only):** Combine any two `common/exporters/*/exporter.yaml` snippets—for example, route **logs to Grafana Loki** (`otlphttp/loki`) and **metrics to Elasticsearch / ELK** (`elasticsearch`), or **metrics to Prometheus** (`prometheusremotewrite`) and **logs to Elasticsearch** (`elasticsearch`).
* **Export a single signal:** Because OTel deep-merges all three ConfigMaps (`aggregations.yaml`, `platform.yaml`, `exporter.yaml`), remove an unused pipeline from both its defining ConfigMap and `exporter.yaml` (or route it to the built-in `nop` exporter on `otelcol-contrib`). *(For `overlays/openshift-redhat`, remove `metrics` or `logs` directly from its single `config.yaml`.)*
  * *Metrics-only:* Remove `service.pipelines.logs` from both `aggregations.yaml` and `exporter.yaml` (optionally remove signal-dedicated exporters such as `otlphttp/loki` or `kafka/logs`, but keep shared exporters like `otlp`, `googlecloud`, or `elasticsearch`).
  * *Logs-only:* Remove the entire `service.pipelines` block (including the `pipelines:` key, so a `null` map does not overwrite `logs`) from `platform.yaml`, remove `metrics/raw` and `metrics/agg` from `aggregations.yaml`, and remove `metrics/raw` and `metrics/agg` from `exporter.yaml` (optionally remove signal-dedicated exporters such as `prometheusremotewrite` or `kafka/metrics`).

## OpenShift Notes (`restricted-v2` SCC & Red Hat Build)

* **Logging Sidecar (`fluentbit-sidecar.yaml`)**: Uses `docker.io/fluent/fluent-bit:3.1.9` with `runAsNonRoot: true`, `privileged: false`, `allowPrivilegeEscalation: false`, `seccompProfile: RuntimeDefault`, and `capabilities.drop: ["ALL"]` (no hardcoded UID/GID), so it works unmodified on both GKE/vanilla Kubernetes and OpenShift `restricted-v2` SCC while preserving `Guaranteed` Pod QoS.
* **Red Hat build of OpenTelemetry (`overlays/openshift-redhat`)**: Recommended when a Red Hat–certified collector image (`registry.redhat.io/rhosdt/opentelemetry-collector-rhel9`) is required. It has limited exporter and processor support compared to the upstream collector—see the [Red Hat build of OpenTelemetry documentation](https://docs.redhat.com/en/documentation/red_hat_build_of_opentelemetry/) for supported components.
* **Upstream `opentelemetry-collector-contrib` on OpenShift (`overlays/openshift-contrib`)**: Automatically removes `fsGroup: 10001` from the Deployment (OpenShift `restricted-v2` assigns `fsGroup` automatically) while retaining all 62 metric aggregations. Swap `../otlp` in `overlays/openshift-contrib/kustomization.yaml` to any other overlay (`../gcp`, `../prometheus-loki`, `../elasticsearch`, `../kafka`) if needed.
