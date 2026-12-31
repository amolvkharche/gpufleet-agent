# Proposed ingestion API (schema 1)

In connected mode the agent POSTs JSON to the configured HTTPS endpoint with a cluster-specific bearer token in the Authorization header. The receiver derives the tenant and cluster from the credential, validates the payload and deduplicates batch IDs per authenticated cluster. The key never appears in JSON. The agent checks the HTTP status and ignores the response body.

Dry-run mode writes the same JSON object as one line on stdout and skips delivery. Its first five-minute window ends at startup. Connected windows end on five-minute UTC boundaries.

## Example with partial coverage

Both H100s reported utilization and temperature. Only one reported memory and neither reported power.

```json
{
  "schema_version": "1",
  "batch_id": "56d59f654d1842eab9dd144681fbd34b",
  "window_start": "2026-12-30T04:00:00Z",
  "window_end": "2026-12-30T04:05:00Z",
  "metrics": [
    {"model":"H100","metric":"gpu_util_mean_percent","value":68},
    {"model":"H100","metric":"gpu_util_max_percent","value":96},
    {"model":"H100","metric":"memory_used_mean_mib","value":1024},
    {"model":"H100","metric":"temperature_max_celsius","value":70}
  ],
  "telemetry_coverage": {
    "H100": {
      "observed_devices": 2,
      "reporting_devices": {
        "gpu_util_mean_percent": 2,
        "gpu_util_max_percent": 2,
        "memory_used_mean_mib": 1,
        "power_mean_watts": 0,
        "temperature_max_celsius": 2
      }
    }
  },
  "telemetry_incomplete": true,
  "allocatable_logical_resources": {"nvidia.com/gpu":2},
  "scheduled_container_gpu_requests": {"nvidia.com/gpu":1},
  "unavailable_sources": ["memory_used_mean_mib", "power_mean_watts"]
}
```

## Reading a batch

- The five keys in `reporting_devices` are the allowed metric names. Values in `metrics` already use the units in those names. The agent converts ratios to percent and bytes to MiB before aggregation. Never rescale them at ingestion.
- A measured zero contributes to the summary and reporting count. A missing row is unknown. Exclude it from idle and savings calculations. Each reporting UUID has equal weight in the mean. A peak is the highest reported value.
- Version 0.2.2 adds `telemetry_coverage` and `telemetry_incomplete`. Their absence in earlier batches means coverage is unknown. Coverage keys use the same normalized model families as summaries, including `unknown`. No individual device identifiers, raw samples, workload names or arbitrary labels are sent.
- `observed_devices` counts distinct nonempty UUIDs returned across DCGM queries for a model in this window. Each integer in `reporting_devices` counts those with an accepted reading for that metric. A count of zero means the corresponding summary is omitted. Conflicting model assignments count once under `unknown` and contribute no readings.
- `telemetry_incomplete` is true when any DCGM query fails, any returned row is rejected, or any observed device lacks a metric. If no devices are observed, coverage is `{}`, metrics is `[]`, and all five metrics are flagged. `unavailable_sources` lists each affected metric once, even when valid partial summaries are present. Kubernetes inventory failures appear separately in that list and do not set the DCGM flag.
- Coverage describes the devices visible in the five query results. It cannot detect devices filtered out of every query or certify continuous scrapes over the five-minute window. DCGM and kube-state-metrics require a source sample less than 120 seconds old. Kubernetes counts describe logical capacity and scheduled regular-container requests. They cannot establish physical inventory, measured allocations or GPU hours.
