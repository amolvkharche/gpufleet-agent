# gpufleet-agent

A lightweight Kubernetes agent for **gpufleet.cloud** that summarizes GPU usage and capacity without requiring Kubernetes API permissions.

## How it works

The agent queries your existing Prometheus for metrics from NVIDIA DCGM Exporter and kube-state-metrics. It summarizes utilization, memory, power and temperature by GPU model, along with cluster-wide GPU requests and capacity. Summaries exclude credentials, GPU UUIDs and raw workload labels.

```mermaid
flowchart TD
    subgraph Customer["Customer Kubernetes cluster"]
        DCGM["DCGM Exporter"] --> P["Existing Prometheus"]
        KSM["kube-state-metrics"] --> P
        P --> A["gpufleet-agent"]
        K["Existing access-key Secret"] -->|connected only| A
        A -->|dry-run only| L["Container stdout"]
    end
    A -->|connected HTTPS summaries| API["Configured ingestion API"]
```

- **Dry-run** prints a JSON summary to stdout immediately and every five minutes. It needs no access key or backend.
- **Connected** (default) sends summaries to your HTTPS endpoint every five minutes, starting at the next five-minute UTC boundary.

## Installation

Run these commands from the repository root with Helm and kubectl configured for your cluster. Replace the example Prometheus URL with yours.

### Dry-run

```sh
helm upgrade --install gpufleet-agent ./charts/agent \
  --namespace gpufleet-system --create-namespace \
  --set dryRun=true \
  --set prometheus.url=http://prometheus.monitoring.svc:9090

kubectl -n gpufleet-system logs -f deployment/gpufleet-agent
```

### Connected

Replace the key file path and HTTPS endpoint below. Skip namespace creation if it already exists.

```sh
kubectl create namespace gpufleet-system
kubectl -n gpufleet-system create secret generic gpufleet-credentials \
  --from-file=access-key=/secure/path/cluster-access-key

helm upgrade --install gpufleet-agent ./charts/agent \
  --namespace gpufleet-system \
  --set dryRun=false \
  --set prometheus.url=http://prometheus.monitoring.svc:9090 \
  --set backend.endpoint=https://example.invalid/ingest
```
