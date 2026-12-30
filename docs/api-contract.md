# Proposed ingestion API (schema 1)

POST configured HTTPS endpoint with Authorization: Bearer <cluster-specific access key> and Content-Type: application/json. The backend derives tenant and cluster from the credential. It must deduplicate batch IDs per authenticated cluster. The key is never part of the JSON. The response body is ignored; only the status code is evaluated.

Example (illustrative):
```json
{
  "schema_version": "1",
  "batch_id": "56d59f654d1842eab9dd144681fbd34be",
  "window_start": "2026-12-30T04:00:00Z",
  "window_end": "2026-12-30T04:05:00Z",
  "metrics": [
    {"model":"H100","metric":"gpu_util_mean_percent","value":96},
    {"model":"H100","metric":"gpu_util_max_percent","value":96},
    {"model":"H100","metric":"memory_used_mean_mib","value":1024},
    {"model":"H100","metric":"temperature_max_celsius","value":70}
  ],
  "allocatable_logical_resources": {"nvidia.com/gpu":8},
  "scheduled_container_gpu_requests": {"nvidia.com/gpu":6},
  "unavailable_sources": ["power_mean_watts"]
}
```
Allowed metric names: gpu_util_mean_percent, gpu_util_max_percent, memory_used_mean_mib, power_mean_watts, temperature_max_celsius. Model labels are normalized to fixed family names or unknown. Resource counts are integer logical capacities and scheduled regular-container requests, not physical counts, GPU hours or measured allocations. Values use explicit metric-name units. Unavailable sources are omitted and flagged. No raw samples, UUIDs, pod/node/namespace names, or arbitrary labels. Five-minute window DCGM summaries have no completeness guarantee; KSM snapshots require source samples within 120 seconds of the end. No workload attribution. The receiver must validate and authorize this schema.


## Compatibility and missing data

The agent converts ratio and byte counters in PromQL, preserving the original units in schema 1. Never rescale the uploaded values. A numeric zero is a measured value. A missing row is unknown. Render it as unavailable and exclude it from cost-saving estimates. If a model is present for only some metrics, the missing metric name is flagged in `unavailable_sources`. Other models can still have valid values for that metric. No model inventory can be inferred for an entirely silent device. Neither complete scrape coverage nor the exact number of physical devices is implied.
