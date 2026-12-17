# OpenTelemetry Integration Samples for AlloyDB Omni

This directory contains sample OpenTelemetry Collector and Fluent Bit configurations for exporting PostgreSQL logs and [AlloyDB Omni metrics](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/reference/omni-metrics) to any OpenTelemetry-compatible observability backend. The included manifests cover a few common backends as **representative examples** (generic OTLP, Google Cloud, Elasticsearch/OpenSearch, Prometheus + Grafana Loki, and Apache Kafka) — this is not an exhaustive list; you can swap in any exporter from the [OpenTelemetry Collector exporters catalog](https://opentelemetry.io/docs/collector/components/#exporters).

| Directory | Description |
| :--- | :--- |
| [`common/`](common/) | Shared OpenTelemetry Collector configs used by **both** Kubernetes and Linux: the 62-metric aggregation pipelines ([`contrib/aggregations.yaml`](common/contrib/aggregations.yaml) and [`google/aggregations.yaml`](common/google/aggregations.yaml)) and minimal, auth-agnostic backend exporter snippets ([`exporters/`](common/exporters/)). |
| [`k8s/`](k8s/README.md) | `Sidecar` CR for Fluent Bit (`fluentbit-sidecar.yaml`), Kustomize overlays (`overlays/<backend>/`) composing [`base/`](k8s/base/) + [`common/`](common/), and optional **demo-only** backends ([`demo-backends/`](k8s/demo-backends/README.md)). |
| [`linux/`](linux/README.md) | Host Fluent Bit + `otelcol-contrib` configs, Linux Central Gateway platform files (`platform-contrib.yaml`, `platform-google.yaml`) paired with [`common/`](common/) via native OTel `--config`, and optional **demo-only** `podman kube play` backends ([`demo-backends/`](linux/demo-backends/README.md)). |

## Aggregated Metrics Reference (AlloyDB Omni vs. AlloyDB for PostgreSQL)

In addition to exporting all raw per-node [AlloyDB Omni metrics](https://docs.cloud.google.com/alloydb/omni/kubernetes/current/docs/reference/omni-metrics) (`alloydb_omni_*`) untouched, the gateway manifests generate **62 per-instance (`_per_dbinstance_*`) metrics** aligned with [AlloyDB for PostgreSQL Cloud Monitoring metrics](https://cloud.google.com/monitoring/api/metrics_gcp#gcp-alloydb) *(except [`k8s/overlays/openshift-redhat/`](k8s/overlays/openshift-redhat/config.yaml), which exports raw metrics only)*. All aggregated metrics are exported as Gauges grouped by `dbnamespace`, `dbcluster`, `dbcluster_type`, `dbinstance`, and `dbinstance_type` (plus the metric-specific labels listed below).

### Derived Ratios (3 metrics — `0..1` scale)

| Aggregated AlloyDB Omni Metric | Calculation | AlloyDB for PostgreSQL Counterpart (`alloydb.googleapis.com/...`) |
| :--- | :--- | :--- |
| `alloydb_omni_node_cpu_utilization_ratio_per_dbinstance_mean` | `mean(rate(cpu_usage) / (cpu_mcpu / 1000))` | `instance/cpu/average_utilization` |
| `alloydb_omni_node_cpu_utilization_ratio_per_dbinstance_max` | `max(rate(cpu_usage) / (cpu_mcpu / 1000))` | `instance/cpu/maximum_utilization` |
| `alloydb_omni_database_postgresql_chill_cache_hit_ratio_per_dbinstance` | `sum(rate(chill_cache_num_hits)) / sum(rate(chill_cache_get_entry_calls))` | `instance/postgres/ultrafastcache_hitrate` |

### Gauges (15 metrics)

| Aggregated AlloyDB Omni Metric | Aggregation | Extra Preserved Labels | AlloyDB for PostgreSQL Counterpart (`alloydb.googleapis.com/...`) |
| :--- | :--- | :--- | :--- |
| `alloydb_omni_node_cpu_vcpus_per_dbinstance_min` | `min(cpu_mcpu) / 1000` | — | `instance/cpu/vcpus` |
| `alloydb_omni_memory_available_byte_per_dbinstance_min` | `min` | — | `instance/memory/min_available_memory` |
| `alloydb_omni_database_postgresql_up_per_dbinstance_sum` | `sum` | — | `instance/postgres/instances` |
| `alloydb_omni_database_postgresql_max_connections_per_dbinstance_max` | `max` | — | `instance/postgres/connections_limit` |
| `alloydb_omni_database_postgresql_backends_per_dbinstance_sum` | `sum` | — | `instance/postgres/total_connections` |
| `alloydb_omni_database_postgresql_backends_per_dbinstance_mean` | `mean` | — | `instance/postgres/average_connections` |
| `alloydb_omni_database_postgresql_backends_for_top_databases_per_dbinstance_sum` | `sum` | `database` | `database/postgresql/backends_for_top_databases` |
| `alloydb_omni_instance_postgresql_backends_by_state_per_dbinstance_sum` | `sum` | `state` | `instance/postgresql/backends_by_state` |
| `alloydb_omni_instance_postgresql_backends_for_top_applications_per_dbinstance_sum` | `sum` | `application_name` | `instance/postgresql/backends_for_top_applications` |
| `alloydb_omni_database_postgresql_tuples_per_dbinstance_max` | `max` | `database`, `state` | `database/postgresql/tuples` |
| `alloydb_omni_database_postgresql_vacuum_oldest_transaction_age_per_dbinstance_max` | `max` | `type` | `database/postgresql/vacuum/oldest_transaction_age` |
| `alloydb_omni_database_postgresql_vacuum_transaction_id_utilization_percentage_per_dbinstance_max` | `max` | — | `database/postgresql/vacuum/transaction_id_utilization` |
| `alloydb_omni_instance_postgresql_replication_flush_lag_ms_per_dbinstance_max` | `max` | `application_name`, `client_addr` | `instance/postgres/replication/network_lag` |
| `alloydb_omni_instance_postgresql_replication_replay_lag_ms_per_dbinstance_max` | `max` | `application_name`, `client_addr` | `instance/postgres/replication/maximum_lag`, `instance/postgres/replication/maximum_secondary_lag` |
| `alloydb_omni_instance_postgresql_replication_state_per_dbinstance_sum` | `sum` | `application_name`, `client_addr`, `state` | `instance/postgres/replication/replicas` |

### Counter Rates (44 metrics — per-second `sum(rate(counter))`)

| Aggregated AlloyDB Omni Metric | Extra Preserved Labels | AlloyDB for PostgreSQL Counterpart (`alloydb.googleapis.com/...`) |
| :--- | :--- | :--- |
| `alloydb_omni_instance_postgresql_new_connections_count_rate_per_dbinstance_sum` | — | `instance/postgresql/new_connections_count` |
| `alloydb_omni_database_postgresql_new_connections_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/new_connections_for_top_databases` |
| `alloydb_omni_instance_postgresql_committed_transactions_count_rate_per_dbinstance_sum` | — | `instance/postgres/commit_count` *(+ component of `transaction_count`)* |
| `alloydb_omni_database_postgresql_committed_transactions_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/committed_transactions_for_top_databases` |
| `alloydb_omni_instance_postgresql_rolledback_transactions_count_rate_per_dbinstance_sum` | — | `instance/postgres/abort_count` *(+ component of `transaction_count`)* |
| `alloydb_omni_database_postgresql_rolledback_transactions_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/rolledback_transactions_for_top_databases` |
| `alloydb_omni_database_postgresql_statements_executed_count_rate_per_dbinstance_sum` | `database`, `operation_type` | `database/postgresql/statements_executed_count` |
| `alloydb_omni_instance_postgresql_deadlock_count_rate_per_dbinstance_sum` | — | `instance/postgresql/deadlock_count` |
| `alloydb_omni_database_postgresql_deadlock_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/deadlock_count_for_top_databases` |
| `alloydb_omni_instance_postgresql_tuples_returned_count_rate_per_dbinstance_sum` | — | `instance/postgresql/returned_tuples_count` |
| `alloydb_omni_database_postgresql_tuples_returned_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/returned_tuples_count_for_top_databases` |
| `alloydb_omni_instance_postgresql_tuples_fetched_count_rate_per_dbinstance_sum` | — | `instance/postgresql/fetched_tuples_count` |
| `alloydb_omni_database_postgresql_tuples_fetched_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/fetched_tuples_count_for_top_databases` |
| `alloydb_omni_instance_postgresql_tuples_inserted_count_rate_per_dbinstance_sum` | — | `instance/postgresql/inserted_tuples_count` *(+ `written_tuples_count`)* |
| `alloydb_omni_database_postgresql_tuples_inserted_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/inserted_tuples_count_for_top_databases` *(+ `written_tuples_count_*`)* |
| `alloydb_omni_instance_postgresql_tuples_updated_count_rate_per_dbinstance_sum` | — | `instance/postgresql/updated_tuples_count` *(+ `written_tuples_count`)* |
| `alloydb_omni_database_postgresql_tuples_updated_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/updated_tuples_count_for_top_databases` *(+ `written_tuples_count_*`)* |
| `alloydb_omni_instance_postgresql_tuples_deleted_count_rate_per_dbinstance_sum` | — | `instance/postgresql/deleted_tuples_count` *(+ `written_tuples_count`)* |
| `alloydb_omni_database_postgresql_tuples_deleted_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/deleted_tuples_count_for_top_databases` *(+ `written_tuples_count_*`)* |
| `alloydb_omni_instance_postgresql_blks_read_count_rate_per_dbinstance_sum` | — | `instance/postgresql/blks_read` |
| `alloydb_omni_database_postgresql_blks_read_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/blks_read_for_top_databases` |
| `alloydb_omni_instance_postgresql_blks_hit_count_rate_per_dbinstance_sum` | — | `instance/postgresql/blks_hit` |
| `alloydb_omni_database_postgresql_blks_hit_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/blks_hit_for_top_databases` |
| `alloydb_omni_instance_postgresql_temp_bytes_written_count_rate_per_dbinstance_sum` | — | `instance/postgresql/temp_bytes_written_count` |
| `alloydb_omni_database_postgresql_temp_bytes_written_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/temp_bytes_written_for_top_databases` |
| `alloydb_omni_instance_postgresql_temp_files_written_count_rate_per_dbinstance_sum` | — | `instance/postgresql/temp_files_written_count` |
| `alloydb_omni_database_postgresql_temp_files_written_for_top_databases_count_rate_per_dbinstance_sum` | `database` | `database/postgresql/temp_files_written_for_top_databases` |
| `alloydb_omni_instance_postgresql_wait_count_rate_per_dbinstance_sum` | `externally_visible`, `wait_event_name`, `wait_event_type` | `instance/postgresql/wait_count` |
| `alloydb_omni_instance_postgresql_wait_time_us_rate_per_dbinstance_sum` | `externally_visible`, `wait_event_name`, `wait_event_type` | `instance/postgresql/wait_time` |
| `alloydb_omni_database_postgresql_insights_aggregate_execution_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `user` | `database/postgresql/insights/aggregate/execution_time` |
| `alloydb_omni_database_postgresql_insights_aggregate_io_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `io_type`, `user` | `database/postgresql/insights/aggregate/io_time` |
| `alloydb_omni_database_postgresql_insights_aggregate_lock_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `lock_type`, `user` | `database/postgresql/insights/aggregate/lock_time` |
| `alloydb_omni_database_postgresql_insights_aggregate_row_count_rate_per_dbinstance_sum` | `client_addr`, `database`, `user` | `database/postgresql/insights/aggregate/row_count` |
| `alloydb_omni_database_postgresql_insights_aggregate_shared_blk_access_count_rate_per_dbinstance_sum` | `access_type`, `client_addr`, `database`, `user` | `database/postgresql/insights/aggregate/shared_blk_access_count` |
| `alloydb_omni_database_postgresql_insights_perquery_execution_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `query_hash`, `querystring`, `user` | `database/postgresql/insights/perquery/execution_time` |
| `alloydb_omni_database_postgresql_insights_perquery_io_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `io_type`, `query_hash`, `querystring`, `user` | `database/postgresql/insights/perquery/io_time` |
| `alloydb_omni_database_postgresql_insights_perquery_lock_time_us_rate_per_dbinstance_sum` | `client_addr`, `database`, `lock_type`, `query_hash`, `querystring`, `user` | `database/postgresql/insights/perquery/lock_time` |
| `alloydb_omni_database_postgresql_insights_perquery_row_count_rate_per_dbinstance_sum` | `client_addr`, `database`, `query_hash`, `querystring`, `user` | `database/postgresql/insights/perquery/row_count` |
| `alloydb_omni_database_postgresql_insights_perquery_shared_blk_access_count_rate_per_dbinstance_sum` | `access_type`, `client_addr`, `database`, `query_hash`, `querystring`, `user` | `database/postgresql/insights/perquery/shared_blk_access_count` |
| `alloydb_omni_database_postgresql_insights_pertag_execution_time_us_rate_per_dbinstance_sum` | `action`, `application`, `client_addr`, `controller`, `database`, `db_driver`, `framework`, `route`, `tag_hash`, `user` | `database/postgresql/insights/pertag/execution_time` |
| `alloydb_omni_database_postgresql_insights_pertag_io_time_us_rate_per_dbinstance_sum` | `action`, `application`, `client_addr`, `controller`, `database`, `db_driver`, `framework`, `io_type`, `route`, `tag_hash`, `user` | `database/postgresql/insights/pertag/io_time` |
| `alloydb_omni_database_postgresql_insights_pertag_lock_time_us_rate_per_dbinstance_sum` | `action`, `application`, `client_addr`, `controller`, `database`, `db_driver`, `framework`, `lock_type`, `route`, `tag_hash`, `user` | `database/postgresql/insights/pertag/lock_time` |
| `alloydb_omni_database_postgresql_insights_pertag_row_count_rate_per_dbinstance_sum` | `action`, `application`, `client_addr`, `controller`, `database`, `db_driver`, `framework`, `route`, `tag_hash`, `user` | `database/postgresql/insights/pertag/row_count` |
| `alloydb_omni_database_postgresql_insights_pertag_shared_blk_access_count_rate_per_dbinstance_sum` | `access_type`, `action`, `application`, `client_addr`, `controller`, `database`, `db_driver`, `framework`, `route`, `tag_hash`, `user` | `database/postgresql/insights/pertag/shared_blk_access_count` |
