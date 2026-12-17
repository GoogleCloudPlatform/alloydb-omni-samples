# OpenTelemetry Integration Samples for AlloyDB Omni on Linux (RPM Orchestrator)

This directory contains sample Fluent Bit and OpenTelemetry Collector configs for exporting PostgreSQL logs (`postgresql-*.log`, `postgresql-*.internal`, and `postgresql-*.audit`) and [AlloyDB Omni metrics](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/reference/omni-metrics) (`:9187`) from multi-node AlloyDB Omni Linux RPM orchestrator clusters (RHEL 9 / Rocky Linux 9) to OpenTelemetry-compatible observability backends. The Central Gateway reuses the shared aggregation and exporter configs from [`../common/`](../common/) via native OTel Collector multi-`--config` composition.

## Quickstart

Run all commands below from `opentelemetry/linux/`:

```bash
cd opentelemetry/linux
```

### 1. Deploy on the Central Gateway VM

Deploy the Central Gateway VM **before** starting the database VM agents so incoming scrapes and logs connect immediately without startup retry backlogs. The Central Gateway merges **three** modular config files natively via `--config`:
1. Shared aggregations (`../common/{contrib,google}/aggregations.yaml`)
2. Linux gateway platform config (`platform-{contrib,google}.yaml`)
3. Chosen backend exporter (`../common/exporters/<backend>/exporter.yaml`)

#### Standard backends (OTLP, Elasticsearch, Prometheus + Loki, Kafka)

1. Install `otelcol-contrib` (`0.114.0`) and create the persistent queue directory:

   ```bash
   sudo dnf install -y https://github.com/open-telemetry/opentelemetry-collector-releases/releases/download/v0.114.0/otelcol-contrib_0.114.0_linux_amd64.rpm
   sudo mkdir -p /var/lib/otelcol-contrib/queue
   sudo chown -R otelcol-contrib:otelcol-contrib /var/lib/otelcol-contrib
   ```

2. **(Optional — Demo Only)** To test end-to-end without an existing backend, install `podman` (from the stock RHEL 9 / Rocky Linux 9 AppStream repo; only needed for demo backends) and start one **unauthenticated, ephemeral-storage demo backend** on `127.0.0.1` (see [`demo-backends/`](demo-backends/README.md); **do not use in production**):

   ```bash
   sudo dnf install -y podman
   sudo podman kube play demo-backends/prometheus-loki.yaml
   ```

3. Copy the three config files (for example, `prometheus-loki` from [Files & Backend Exporters](#files--backend-exporters)):

   ```bash
   sudo cp ../common/contrib/aggregations.yaml               /etc/otelcol-contrib/aggregations.yaml
   sudo cp platform-contrib.yaml                             /etc/otelcol-contrib/platform.yaml
   # If using a demo backend from Step 2 (prometheus-loki, elasticsearch, or kafka):
   sed 's/[a-z-]*\.alloydbomni-otel-demo\.svc\.cluster\.local/127.0.0.1/g' \
     ../common/exporters/prometheus-loki/exporter.yaml \
     | sudo tee /etc/otelcol-contrib/exporter.yaml >/dev/null
   # Note: for demo-backends/otlp.yaml, rewrite to 127.0.0.1:14317 (not :4317, which is the gateway's own receiver):
   # sed 's/otlp-sink\.alloydbomni-otel-demo\.svc\.cluster\.local:4317/127.0.0.1:14317/g' \
   #   ../common/exporters/otlp/exporter.yaml | sudo tee /etc/otelcol-contrib/exporter.yaml >/dev/null
   # (Or for your own production backend, copy exporter.yaml directly and edit endpoints/TLS/auth.)
   ```

4. Configure `otelcol-contrib.service` to load all three files via `/etc/otelcol-contrib/otelcol-contrib.conf`, validate, and start:

   ```bash
   echo 'OTELCOL_OPTIONS="--config=/etc/otelcol-contrib/aggregations.yaml --config=/etc/otelcol-contrib/platform.yaml --config=/etc/otelcol-contrib/exporter.yaml"' \
     | sudo tee /etc/otelcol-contrib/otelcol-contrib.conf

   sudo otelcol-contrib validate \
     --config=/etc/otelcol-contrib/aggregations.yaml \
     --config=/etc/otelcol-contrib/platform.yaml \
     --config=/etc/otelcol-contrib/exporter.yaml

   sudo systemctl enable --now otelcol-contrib
   sudo systemctl restart otelcol-contrib
   ```

   *(Teardown demo backend when finished: `sudo podman kube down demo-backends/prometheus-loki.yaml` — optionally run `sudo podman volume prune -f` if you want to remove unused Podman volumes on the host.)*

#### Google Cloud backend (`otelcol-google` RPM)

1. Add the official Google-built OpenTelemetry Collector YUM repository and install `otelcol-google`:

   ```bash
   sudo tee /etc/yum.repos.d/otelcol-google.repo <<'EOF'
   [otelcol-google]
   name=Google-built OpenTelemetry Collector
   baseurl=https://us-yum.pkg.dev/projects/cloud-ops-agents-artifacts/google-cloud-opentelemetry-collector-yum
   enabled=1
   gpgcheck=1
   repo_gpgcheck=0
   gpgkey=https://dl.google.com/linux/linux_signing_key.pub
   EOF

   sudo dnf install -y otelcol-google
   sudo mkdir -p /var/lib/otelcol-google/queue
   sudo chown -R otelcol-google:otelcol-google /var/lib/otelcol-google
   ```

2. Copy the three config files, replace `${GCP_PROJECT_ID}` in `/etc/otelcol-google/exporter.yaml`, and configure authentication (Compute Engine VM service account ADC, or `GOOGLE_APPLICATION_CREDENTIALS` via a `systemd` drop-in for on-premises VMs):

   ```bash
   sudo cp ../common/google/aggregations.yaml    /etc/otelcol-google/aggregations.yaml
   sudo cp platform-google.yaml                  /etc/otelcol-google/platform.yaml
   GCP_PROJECT_ID=my-gcp-project envsubst '${GCP_PROJECT_ID}' \
     < ../common/exporters/gcp/exporter.yaml | sudo tee /etc/otelcol-google/exporter.yaml >/dev/null

   echo 'OTELCOL_OPTIONS="--config=/etc/otelcol-google/aggregations.yaml --config=/etc/otelcol-google/platform.yaml --config=/etc/otelcol-google/exporter.yaml"' \
     | sudo tee /etc/otelcol-google/otelcol-google.conf

   sudo otelcol-google validate \
     --config=/etc/otelcol-google/aggregations.yaml \
     --config=/etc/otelcol-google/platform.yaml \
     --config=/etc/otelcol-google/exporter.yaml

   sudo systemctl enable --now otelcol-google
   sudo systemctl restart otelcol-google
   ```

### 2. Deploy on Each Database VM

1. Add the Fluent Bit YUM repository and install `fluent-bit` (`3.1.9`) and `otelcol-contrib` (`0.114.0`):

   ```bash
   sudo tee /etc/yum.repos.d/fluent-bit.repo <<'EOF'
   [fluent-bit]
   name=Fluent Bit
   baseurl=https://packages.fluentbit.io/centos/9/
   gpgcheck=1
   gpgkey=https://packages.fluentbit.io/fluentbit.key
   repo_gpgcheck=0
   enabled=1
   EOF

   sudo dnf install -y fluent-bit-3.1.9
   sudo dnf install -y https://github.com/open-telemetry/opentelemetry-collector-releases/releases/download/v0.114.0/otelcol-contrib_0.114.0_linux_amd64.rpm
   ```

2. Copy the host files into place and set permissions:

   ```bash
   sudo cp alloydb-otel.env /etc/default/alloydb-otel
   sudo cp fluent-bit.conf parsers.conf enrich.lua /etc/fluent-bit/
   sudo chown -R root:postgres /etc/fluent-bit
   sudo chmod 0750 /etc/fluent-bit
   sudo chmod 0640 /etc/fluent-bit/fluent-bit.conf /etc/fluent-bit/parsers.conf /etc/fluent-bit/enrich.lua
   sudo cp otelcol-host.yaml /etc/otelcol-contrib/config.yaml
   ```

3. Edit `/etc/default/alloydb-otel` to set `DB_CLUSTER`, `DB_CLUSTER_TYPE`, `DB_INSTANCE`/`DB_INSTANCE_TYPE` (for read pools), and `OTEL_GATEWAY_HOST`.
4. Create the Fluent Bit state/buffer directory and configure `systemd` drop-ins for both agents so `HOSTNAME=%H` (used for the `dbnode` label) and `/etc/default/alloydb-otel` are exported:

   ```bash
   sudo install -d -o postgres -g postgres -m 0750 /var/lib/fluent-bit /var/lib/fluent-bit/storage
   sudo mkdir -p /etc/systemd/system/fluent-bit.service.d /etc/systemd/system/otelcol-contrib.service.d

   sudo tee /etc/systemd/system/fluent-bit.service.d/override.conf <<'EOF'
   [Service]
   User=postgres
   Group=postgres
   Environment="HOSTNAME=%H"
   EnvironmentFile=/etc/default/alloydb-otel
   Restart=on-failure
   RestartSec=5
   CPUQuota=50%
   MemoryMax=512M
   EOF

   sudo tee /etc/systemd/system/otelcol-contrib.service.d/override.conf <<'EOF'
   [Service]
   Environment="HOSTNAME=%H"
   EnvironmentFile=/etc/default/alloydb-otel
   Restart=on-failure
   RestartSec=5
   CPUQuota=20%
   MemoryMax=256M
   EOF
   ```

5. Reload `systemd`, enable, and restart both services:

   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now fluent-bit otelcol-contrib
   sudo systemctl restart fluent-bit otelcol-contrib
   ```

> **Note:** Keep `batch/metrics.timeout` and `TruncateTime(Now(), Duration(...))` in `aggregations.yaml` aligned with `scrape_interval` in `otelcol-host.yaml` (default `60s` in these samples).

## Files & Backend Exporters

### Per-Database-VM Host Files

| File | Target Path on DB VM | Description |
| :--- | :--- | :--- |
| [`alloydb-otel.env`](alloydb-otel.env) | `/etc/default/alloydb-otel` | Per-group cluster metadata (`DB_CLUSTER`, `DB_CLUSTER_TYPE`, `DB_INSTANCE`, `DB_INSTANCE_TYPE`, and Central Gateway host/ports). |
| [`fluent-bit.conf`](fluent-bit.conf) | `/etc/fluent-bit/fluent-bit.conf` | Fluent Bit pipeline tailing `.log`, `.internal`, and `.audit` files and forwarding over OTLP/HTTP. |
| [`parsers.conf`](parsers.conf) | `/etc/fluent-bit/parsers.conf` | Multi-line PostgreSQL parser (`multiline-postgres`). |
| [`enrich.lua`](enrich.lua) | `/etc/fluent-bit/enrich.lua` | Lua enrichment filter attaching `dbnamespace`, `dbcluster`, `dbinstance`, `dbnode`, and `log_type`. |
| [`otelcol-host.yaml`](otelcol-host.yaml) | `/etc/otelcol-contrib/config.yaml` | Local metrics scraper (`127.0.0.1:9187`) forwarding `alloydb_omni_*` metrics to the Central Gateway. |

### Central Gateway Files (Linux Platform + Shared `../common/`)

> **Note:** The exporter snippets below are **representative examples** for a few common backends, not an exhaustive list. Each exporter file is minimal and auth-agnostic; configure endpoints, TLS, and authentication per your deployment (or swap in any exporter from the [OpenTelemetry Collector exporters catalog](https://opentelemetry.io/docs/collector/components/#exporters)).

| File | Collector RPM | Description |
| :--- | :--- | :--- |
| [`platform-contrib.yaml`](platform-contrib.yaml) + [`../common/contrib/aggregations.yaml`](../common/contrib/aggregations.yaml) | `otelcol-contrib` | Shared Linux OTLP receivers, host attribute normalization, retry queue, and 62 `_per_dbinstance_*` aggregations. |
| [`platform-google.yaml`](platform-google.yaml) + [`../common/google/aggregations.yaml`](../common/google/aggregations.yaml) | `otelcol-google` | Same pipeline using `otelcol-google` RPM syntax (`cumulative_to_delta`, `delta_to_rate`, `metrics_transform`). |
| [`../common/exporters/otlp/exporter.yaml`](../common/exporters/otlp/exporter.yaml) | `otelcol-contrib` | Generic OTLP gRPC (`:4317`) exporter (Datadog, Splunk, Dynatrace, New Relic, Grafana stack, etc.). |
| [`../common/exporters/gcp/exporter.yaml`](../common/exporters/gcp/exporter.yaml) | `otelcol-google` | Google Cloud Logging (`alloydb-omni`) and Cloud Monitoring (`workload.googleapis.com`). |
| [`../common/exporters/elasticsearch/exporter.yaml`](../common/exporters/elasticsearch/exporter.yaml) | `otelcol-contrib` | Elasticsearch 8.x / OpenSearch exporter (`logs-alloydbomni-default` and `metrics-prometheusreceiver-default` data streams). |
| [`../common/exporters/prometheus-loki/exporter.yaml`](../common/exporters/prometheus-loki/exporter.yaml) | `otelcol-contrib` | Grafana OSS stack — Prometheus Remote Write (`add_metric_suffixes: false`) + Grafana Loki 3.x native OTLP (`/otlp`). |
| [`../common/exporters/kafka/exporter.yaml`](../common/exporters/kafka/exporter.yaml) | `otelcol-contrib` | Apache Kafka exporter (`alloydb-omni-logs` and `alloydb-omni-metrics`, `otlp_json`, `snappy`, `max_message_bytes: 10000000`). |
| [`demo-backends/`](demo-backends/README.md) | `podman` (demo only) | Optional **demo-only** (no-auth, ephemeral) backends (`otlp`, `prometheus-loki`, `elasticsearch`, `kafka`) runnable via stock `podman kube play`. |

## Environment Assumptions & Customization

Review these defaults before deploying on your VMs:

* **Log directory layout (`/obs/*/alloydbomni/*/postgresql-*.{log,internal,audit}`):** `fluent-bit.conf` assumes the default `ObsDisk` mount at `/obs`. If `ObsDisk` is mounted elsewhere or not used (`<DATA_DISK_PATH>/*/log/postgresql-*.log`), check `SHOW log_directory;` in `psql` and update `Path` in `fluent-bit.conf`. `enrich.lua` extracts `dbcluster` from `/<cluster>/alloydbomni/.../` and falls back to `DB_CLUSTER` from `/etc/default/alloydb-otel` if your path layout differs.
* **Cluster metadata & gateway IP (`/etc/default/alloydb-otel`):** Defaults to `DB_NAMESPACE=default`, `DB_CLUSTER=dbcluster-sample`, `DB_CLUSTER_TYPE=Primary`, `DB_INSTANCE=n/a`, `DB_INSTANCE_TYPE=n/a`, `OTEL_GATEWAY_HOST=10.0.1.50`. Customize per node group (especially **Read Pool nodes**: `DB_INSTANCE=<READ_POOL_NAME>`, `DB_INSTANCE_TYPE=ReadPool`; **DR secondary clusters**: `DB_CLUSTER_TYPE=Secondary`) and load it with `EnvironmentFile=/etc/default/alloydb-otel` on both `fluent-bit.service` and `otelcol-contrib.service`.
* **Transport security (`Tls Off` / `insecure: true`):** Sample configs leave DB-to-gateway OTLP and backend exporters unencrypted for initial lab setup. For production, uncomment the TLS/mTLS blocks in `fluent-bit.conf`, `otelcol-host.yaml`, and `platform-*.yaml`, restrict inbound `4317/tcp` and `4318/tcp` on the gateway firewall to your database VM subnet, and configure TLS/auth in `exporter.yaml` per your backend.
* **Fluent Bit OS user & disk paths:** Assumes `fluent-bit.service` runs as `User=postgres` / `Group=postgres` (to read PostgreSQL logs cleanly under SELinux Enforcing) with `/var/lib/fluent-bit` and `/var/lib/fluent-bit/storage` owned by `postgres:postgres` (1 GiB filesystem buffer), and the gateway queue directory (`/var/lib/otelcol-contrib/queue` or `/var/lib/otelcol-google/queue`) pre-created so in-flight retry queues survive gateway restarts within the exporter retry window (`max_elapsed_time: 300s`; note `prometheusremotewrite` uses in-memory retry).
* **Local monitor endpoint (`127.0.0.1:9187`) & resource limits:** Update `targets` in `otelcol-host.yaml` if `alloydbomni_monitor` listens on a non-default address or port. Note that `alloydb_omni_node_cpu_mcpu` (and therefore `cpu_utilization_ratio_per_dbinstance_*` and `cpu_vcpus_per_dbinstance_min`) requires CPU limits to be configured on your `DBCluster` / `DBInstance` spec (`resources.cpu` / `resources.memory`) so the orchestrator applies cgroup limits—do not hand-edit database `systemd` unit drop-ins.

## Architecture

1. **Tier 1 — Per-Database-VM Host Agents (`fluent-bit.conf`, `parsers.conf`, `enrich.lua`, `otelcol-host.yaml`, `alloydb-otel.env`)**:
   - **Fluent Bit (`fluent-bit.service`)** tails `/obs/*/alloydbomni/*/postgresql-*.{log,internal,audit}` with persistent SQLite offsets under `/var/lib/fluent-bit/`, collapses multi-line PostgreSQL entries (`multiline-postgres`), extracts `dbcluster` dynamically via `enrich.lua` (with `DB_CLUSTER` fallback), and forwards logs over OTLP/HTTP (`:4318`) with `Retry_Limit False`.
   - **Local OpenTelemetry Collector (`otelcol-contrib.service`)** scrapes local `alloydbomni_monitor` (`127.0.0.1:9187`), keeps `alloydb_omni_*` metrics, attaches host/cluster metadata from `/etc/default/alloydb-otel`, and pushes over OTLP/gRPC (`:4317`) to the Central Gateway VM.
2. **Tier 2 — Central OpenTelemetry Collector Gateway VM (`platform-*.yaml` + `../common/`)**:
   - Receives OTLP logs (`:4318`) and metrics (`:4317`) from all database VMs, branches raw per-node metrics via `forward` while computing [62 AlloyDB Cloud–aligned `_per_dbinstance_*` aggregations](../README.md#aggregated-metrics-reference-alloydb-omni-vs-alloydb-for-postgresql) (15 gauges, 44 rate-converted counters, and 3 derived `0..1` ratios for CPU utilization and Chill Cache hit rate), persists outbound retries on disk (`file_storage/queue`), and exports to your chosen observability backend.

### Two-Tier Architecture

A single Central OpenTelemetry Collector Gateway VM can serve **multiple DBClusters** out of the box: each database VM tags its logs and metrics with its own `dbnamespace`, `dbcluster`, and `dbinstance` (via `enrich.lua` and `/etc/default/alloydb-otel`), and the gateway's `_per_dbinstance_*` metric aggregations isolate each cluster and instance automatically.

```mermaid
flowchart LR
    subgraph DBClusters["Tier 1: Database VMs (Multiple DBClusters — Zero Inbound Telemetry Ports)"]
        subgraph ClusterA["DBCluster A (1 Primary + Multiple Standbys)"]
            subgraph VMA1["Primary VM"]
                PGA1["PostgreSQL\n/obs/*/alloydbomni/*"]
                FBA1["fluent-bit.service\n(tail + enrich.lua)"]
                MONA1["alloydbomni_monitor\n(127.0.0.1:9187)"]
                OTA1["otelcol-contrib.service\n(local scraper)"]
                PGA1 --> FBA1
                MONA1 --> OTA1
            end
            subgraph VMA2["Standby VMs (1..N)"]
                PGA2["PostgreSQL\n/obs/*/alloydbomni/*"]
                FBA2["fluent-bit.service\n(tail + enrich.lua)"]
                MONA2["alloydbomni_monitor\n(127.0.0.1:9187)"]
                OTA2["otelcol-contrib.service\n(local scraper)"]
                PGA2 --> FBA2
                MONA2 --> OTA2
            end
        end
        subgraph ClusterB["DBCluster B (1 Primary + Multiple Standbys)"]
            subgraph VMB1["Primary & Standby VMs"]
                PGB1["PostgreSQL\n/obs/*/alloydbomni/*"]
                FBB1["fluent-bit.service\n(tail + enrich.lua)"]
                MONB1["alloydbomni_monitor\n(127.0.0.1:9187)"]
                OTB1["otelcol-contrib.service\n(local scraper)"]
                PGB1 --> FBB1
                MONB1 --> OTB1
            end
        end
    end

    subgraph GatewayVM["Tier 2: Single Central OpenTelemetry Collector Gateway VM"]
        GW["otelcol-contrib / otelcol-google\n(systemd service)"]
        Q["Persistent Retry Queue\n(/var/lib/otelcol-*/queue)"]
        GW --- Q
    end

    subgraph Backends["Observability Backends (Choose One — or Mix & Match)"]
        B1["Generic OTLP\n(Datadog, Splunk, New Relic, etc.)"]
        B2["Google Cloud\n(Cloud Logging & Monitoring)"]
        B3["Elasticsearch / OpenSearch"]
        B4["Grafana Stack\n(Prometheus + Loki)"]
        B5["Apache Kafka"]
    end

    FBA1 -- "OTLP/HTTP :4318" --> GW
    FBA2 -- "OTLP/HTTP :4318" --> GW
    FBB1 -- "OTLP/HTTP :4318" --> GW
    OTA1 -- "OTLP/gRPC :4317" --> GW
    OTA2 -- "OTLP/gRPC :4317" --> GW
    OTB1 -- "OTLP/gRPC :4317" --> GW
    GW --> B1
    GW --> B2
    GW --> B3
    GW --> B4
    GW --> B5
```

### Central Gateway OpenTelemetry Pipeline

```mermaid
flowchart LR
    subgraph OTelVM["Single Central OTel Collector Gateway VM"]
        subgraph Metrics["Metrics Pipeline"]
            MR["Receive metrics from DB VMs\n(OTLP :4317, every 60s)"]
            MF["Keep AlloyDB Omni\nmetrics only"]
            MRAW["Raw Per-Node Metrics\n(pass through untouched)"]
            MAGG["Per-Instance Aggregations\n(15 gauges, 44 counter rates,\n3 CPU & cache ratios)"]
            MR --> MF
            MF --> MRAW
            MF --> MAGG
        end

        subgraph Logs["Logs Pipeline"]
            LR["Receive logs from Fluent Bit\n(OTLP :4318)"]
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

The gateway passes three `--config` files (`aggregations.yaml`, `platform.yaml`, `exporter.yaml`) that OpenTelemetry Collector deep-merges at startup:

* **`metrics/ingest`**: `otlp` (`:4317`) → `memory_limiter` → `filter/keep_omni_metrics` → `forward` connector.
* **`metrics/raw`**: `forward` → `resource/normalize_metrics` → `batch/raw` (`send_batch_max_size: 4096`, `10s`) → backend exporter (raw per-node cumulative counters and gauges stay untouched).
* **`metrics/agg`**: `forward` → `filter/drop_no_value` (drops `FLAG_NO_RECORDED_VALUE` staleness markers) → `cumulativetodelta` (`initial_value: drop`, `max_staleness: 5m`) → `filter/drop_stale_delta` (guards 60s refresh jitter) → `deltatorate` → `metricsgeneration/cpu_per_node` → `transform/scale_cpu_util` (`0..1` ratio) → `resource/normalize_metrics` → `batch/metrics` (`60s`) → `groupbyattrs/metrics` → `transform/align_metrics` (`60s`) → `metricstransform` (61 per-instance rules + 2 internal Chill Cache helpers) → `groupbyattrs/per_dbinstance` → `metricsgeneration/chill_cache` (weighted `0..1` hit ratio) → `transform/restore_dbinstance_attrs` (restores grouping labels & scales `cpu_mcpu` → `cpu_vcpus`) → `filter/keep_agg_only` (emits only the 62 `_per_dbinstance_*` metrics) → `batch/agg_export` → backend exporter. *(In `common/google/aggregations.yaml`, `otelcol-google` uses underscore names: `cumulative_to_delta`, `delta_to_rate`, `metrics_transform`.)*
* **`logs`**: `otlp` (`:4318`) → `memory_limiter` → `groupbyattrs/logs` → `transform/preserve_log_labels` → `batch/logs` → backend exporter.

</details>

## Splitting or Mixing and Matching Backends

Every exporter config exports **both metrics and logs** by default. Because the metrics pipelines (`service.pipelines.metrics/ingest`, `metrics/raw`, `metrics/agg`) and logs pipeline (`service.pipelines.logs`) are independent inside the OpenTelemetry Collector, you can customize your gateway configs to:

* **Mix and match backends (edit `/etc/otelcol-{contrib,google}/exporter.yaml` only):** Combine any two `common/exporters/*/exporter.yaml` snippets—for example, send **logs to Grafana Loki** (`otlphttp/loki`) and **metrics to Elasticsearch / ELK** (`elasticsearch`), or **metrics to Prometheus** (`prometheusremotewrite`) and **logs to Elasticsearch** (`elasticsearch`).
* **Export a single signal:** Because OTel deep-merges all three `--config` files (`aggregations.yaml`, `platform.yaml`, `exporter.yaml`), remove an unused pipeline from both its defining file and `exporter.yaml` (or route it to the built-in `nop` exporter on `otelcol-contrib`):
  * *Metrics-only:* Remove `service.pipelines.logs` from both `/etc/otelcol-{contrib,google}/aggregations.yaml` and `/etc/otelcol-{contrib,google}/exporter.yaml` (optionally remove signal-dedicated exporters such as `otlphttp/loki` or `kafka/logs`, but keep shared exporters like `otlp`, `googlecloud`, or `elasticsearch`).
  * *Logs-only:* Remove the entire `service.pipelines` block (including the `pipelines:` key, so a `null` map does not overwrite `logs`) from `/etc/otelcol-{contrib,google}/platform.yaml`, remove `metrics/raw` and `metrics/agg` from `/etc/otelcol-{contrib,google}/aggregations.yaml`, and remove `metrics/raw` and `metrics/agg` from `/etc/otelcol-{contrib,google}/exporter.yaml` (optionally remove signal-dedicated exporters such as `prometheusremotewrite` or `kafka/metrics`).
