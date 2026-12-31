# gpufleet-agent v0.2.2

Open-source, privacy-first GPU FinOps agent for **gpufleet.cloud**. A single Go Deployment queries existing Prometheus, DCGM Exporter and kube-state-metrics. Five-minute model-level metrics and logical GPU request/capacity summaries go to a configurable HTTPS API. Raw time series remain in the customer environment.

## Architecture

```mermaid
flowchart TD
    subgraph Customer["Customer Kubernetes cluster"]
        DCGM["DCGM Exporter"] --> P["Existing Prometheus"]
        KSM["kube-state-metrics"] --> P
        P --> A["gpufleet-agent"]
        K["Existing access-key Secret"] --> A
    end
    A -->|HTTPS summaries| API["gpufleet.cloud ingestion API (future)"]
```

Zero Kubernetes RBAC permissions and no ServiceAccount token. No host privileges, local database, listener, or extra monitoring stack. See [SECURITY.md](SECURITY.md) and [API contract](docs/api-contract.md).

## Monitoring prerequisites

| Component | Required? | Purpose |
|---|---|---|
| DCGM Exporter | Yes for utilization/health metrics | Exposes NVIDIA GPU telemetry, often already deployed by GPU Operator. |
| kube-state-metrics | Yes for logical GPU allocation summaries | Exposes Kubernetes resource and Pod-state metrics. |
| Prometheus-compatible query endpoint | Yes | Scrapes both exporters and provides historical range aggregations using PromQL. |
| Grafana | No | The separate gpufleet.cloud dashboard will display summaries. |

If the customer already runs a compatible monitoring stack, reuse it. If it lacks Prometheus or kube-state-metrics, provision just those missing components separately with customer approval. The chart never installs monitoring infrastructure or assumes GPU Operator alone provides stored metrics. DCGM metrics available depend on the GPU, driver and exporter configuration.

Check existing services and scrape targets before installing:

```sh
kubectl get svc -A | grep -E 'prometheus|dcgm|kube-state-metrics'
```

Run these queries from the customer's Prometheus expression browser:

```promql
count by (__name__) ({__name__=~"DCGM_FI_DEV_GPU_UTIL(_RATIO)?|DCGM_FI_DEV_FB_USED(_BYTES)?|DCGM_FI_DEV_BOARD_POWER_WATTS|DCGM_FI_DEV_POWER_USAGE|DCGM_FI_DEV_GPU_TEMP(_CELSIUS)?"})
kube_node_status_allocatable{resource=~"nvidia_com_.*"}
kube_pod_container_resource_requests{resource=~"nvidia_com_.*"}
kube_pod_status_phase
```

A service existing does not prove Prometheus scrapes its targets. Check Targets and verify returned series have the correct resource labels. A GPU-free cluster or a cluster without scheduled GPU workloads may legitimately return empty results. The agent flags missing data rather than reporting zero. Use Prometheus or a compatible endpoint such as customer-owned VictoriaMetrics if it implements the required API and query semantics.

## DCGM Exporter compatibility

The same chart works with legacy counters and the [4.9+ defaults](https://github.com/NVIDIA/dcgm-exporter/releases/tag/4.9.0). Prometheus handles conversion per series before grouping by model. No exporter version setting or additional monitoring stack is needed if the existing endpoint already serves these series.

| Summary unit | 4.9+ default counter | Conversion | Legacy counter |
|---|---|---|---|
| Mean and peak GPU utilization, % | `DCGM_FI_DEV_GPU_UTIL_RATIO` | Multiply by 100 | `DCGM_FI_DEV_GPU_UTIL` |
| Mean memory used, MiB | `DCGM_FI_DEV_FB_USED_BYTES` | Divide by 1,048,576 | `DCGM_FI_DEV_FB_USED` |
| Mean board power, W | `DCGM_FI_DEV_BOARD_POWER_WATTS` | Unchanged | `DCGM_FI_DEV_POWER_USAGE` |
| Peak temperature, °C | `DCGM_FI_DEV_GPU_TEMP_CELSIUS` | Unchanged | `DCGM_FI_DEV_GPU_TEMP` |

A ratio of 0.96 produces 96%. A legacy value of 1 remains 1%. A reading of 1,073,741,824 bytes produces 1,024 MiB. A measured zero remains zero. An empty response produces no reading. Treat absent model/metric pairs as unknown in the dashboard and exclude them from idle or savings calculations.

### Device identity and coverage

Preserve the DCGM `UUID` and `modelName` labels through scraping and relabeling. Use device-level series from a single cluster. The agent skips rows without a usable UUID and flags the metric. If a restricted proxy uses a query allowlist, update it for the five expressions in [dcgm.go](dcgm.go).

1. Prometheus checks each series over five minutes. It rejects invalid ranges and requires a source sample less than 120 seconds old. Use a shorter scrape interval, such as 30 seconds.
2. For each UUID and metric, a valid modern series wins over legacy, even at zero. When exporters disagree within the selected format, the highest valid window summary wins. This deterministic choice can bias results upward. Differences in scrape, driver or workload labels do not increase a device’s weight.
3. The agent groups UUIDs by normalized model family. Each reporting UUID contributes once to a mean. Peaks use the highest reading. For example, two exporters reporting 96% for one H100 and a second H100 at 40% produce a 68% mean and a 96% peak. Only aggregate values and counts leave the cluster.

The [payload](docs/api-contract.md) includes `telemetry_coverage` by model. Compare each metric's `reporting_devices` count with `observed_devices`, the distinct UUIDs seen across all five DCGM results. If one of two H100s reports memory, its value is retained with coverage of 1/2. If neither reports, coverage is 0/2 and the memory summary is absent. Check `telemetry_incomplete` and `unavailable_sources` before using partial results.

Coverage cannot reveal devices absent from every query or gaps between scrapes. A UUID shared by several MIG instances or workloads contributes once. Per-Pod exporter series may represent only part of the device load. Avoid using them for billing. A mid-window upgrade may leave only part of the window under the preferred name.

## Container releases

Pushing a new `vMAJOR.MINOR.PATCH` tag runs the [release workflow](.github/workflows/release.yaml). It builds `linux/amd64` and `linux/arm64` images and scans both with Trivy for HIGH and CRITICAL vulnerabilities and secrets. Only after both scans pass does it publish a single multi-platform image to GHCR. For example, `v0.2.2` maps to `ghcr.io/gpufleet-cloud/gpufleet-agent:0.2.2`.

## Local installation

Prerequisites: the customer has a single-cluster Prometheus-compatible query endpoint containing DCGM and kube-state-metrics, a valid TLS ingestion endpoint, and a CNI enforcing NetworkPolicy. The cloud API and hosted Helm repo are not yet available.

Create the namespace and provision the cluster-specific access key through a secure mechanism, e.g. an existing secret manager or a protected file (do not embed it on the command line).

```sh
kubectl create namespace gpufleet-system
kubectl -n gpufleet-system create secret generic gpufleet-credentials \
  --from-file=access-key=/secure/path/cluster-access-key
```

Set the configuration in a local values file. If the release is unpublished or your cluster cannot pull the default GHCR image, override `image` with a build in an accessible registry. Replace the example URL and IP address, and adjust Prometheus and DNS pod selectors for your CNI and cluster. The example address is documentation-only and cannot reach a real backend.

```yaml
image: ghcr.io/gpufleet-cloud/gpufleet-agent:0.2.2
existingSecret: gpufleet-credentials
prometheus:
  url: http://prometheus.monitoring.svc:9090
backend:
  endpoint: https://YOUR_BACKEND/ingest
networkPolicy:
  backend:
    cidrs: ["192.0.2.10/32"]
```

```sh
helm upgrade --install gpufleet-agent ./charts/agent \
  --namespace gpufleet-system -f customer-values.yaml
kubectl -n gpufleet-system get pods
kubectl -n gpufleet-system logs deployment/gpufleet-agent
```

The agent reads the key again each window; Kubernetes volume update propagation can take time. Rotate and revoke via the future backend; use a Deployment restart if immediate file refresh is required. Never grant the agent API access to rotate its own key.

The chart denies inbound traffic and permits only explicitly selected DNS and Prometheus pods/ports and configured backend CIDRs/port. NodeLocal DNS, service IP translation and external Prometheus may require additional explicit CIDRs/port changes. Do not disable the policy unless equivalent customer-owned restrictions are enforced. TLS is enforced for ingestion; the metrics endpoint may use HTTP within a trusted network, or HTTPS with a certificate trusted by the image.

### Upgrade from v0.2.0 or v0.2.1

Remove the old `image` override to use the chart default or point it to your own 0.2.2 build. Run the Helm upgrade command above. Verify that DCGM series include `UUID` and any strict schema 1 receiver accepts the two new coverage fields. The Secret, NetworkPolicy, RBAC-free configuration and metric units are unchanged.

### Upgrade from v0.1.0

Use Helm upgrade with the new chart, values and image. The original Deployment selector is retained. Helm should remove the obsolete ClusterRole and ClusterRoleBinding that belonged to the release. Verify they are gone and delete any old separately managed bindings through approved administrator procedures. Verify the running pod has no Kubernetes API token and that its credential volume is read-only.

## Data and limitations

- Logical resource inventory and scheduled regular-container requests are snapshots from kube-state-metrics. MIG and time-sliced resources are never treated as physical GPU counts. Actual allocations, independent physical inventory, DRA, init containers, per-workload data, exact idle duration and cost calculations are not implemented.
- Model variants with the same family are combined. Unrecognized families become `unknown`. A UUID with conflicting normalized models counts once under `unknown`, with all readings withheld.
- The agent rejects query responses with warnings or a partial-result flag. Each response is limited to 2 MiB and 2,048 rows. DCGM rows are now per UUID and raw model, so large fleets can reach this limit sooner.
- Kubernetes snapshots also require samples less than 120 seconds old. Empty request results can mean zero requests or missing data, so they remain unknown.
- The agent drops failed batches after at most three delivery attempts (401/403 are not retried within the batch). It checks credentials again at the next window. No persistent queue or backfill.
- Resource requests/limits are targets only. The code bounds response sizes and uses sequential requests, but large deployments need memory and load measurements.
- This version has no health listener or probes to minimize network surface. Process failure is restarted by Kubernetes. Production readiness requires real-cluster testing, CI scans, a signed image and an independent review.
- No SaaS backend, customer portal, pricing, cost or recommendation engine is included.

## Development

```sh
promtool --version  # CI uses 3.5.0. PromQL tests skip locally if missing.
go test -race -count=1 ./...
go test -tags integration -run TestLivePrometheus -count=1 .  # optional local prometheus binary
go vet ./...
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
govulncheck ./...
bash tests/chart-security.sh
docker build -t gpufleet-agent:0.2.2 .
```

Apache 2.0 licensed. No external Go runtime dependencies.
