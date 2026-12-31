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

### Find the Prometheus Service

List candidate Services and inspect the one serving the Prometheus query API.

```sh
kubectl get svc -A | grep -i prometheus
kubectl -n monitoring get svc prometheus -o wide
kubectl -n monitoring get endpointslices -l kubernetes.io/service-name=prometheus
```

Use the Service name, namespace and **Service port** to form `http://<service>.<namespace>.svc:<port>`. For example, a Service named `prometheus` in `monitoring` on port `9090` gives `http://prometheus.monitoring.svc:9090`. Names vary by installation. Choose the Prometheus server Service even if the operator and exporters have similar names.

Set `prometheus.url` (`PROMETHEUS_URL`) to the base URL. The agent appends `/api/v1/query`. Use an endpoint scoped to one cluster, use HTTPS on untrusted networks and keep credentials out of the URL.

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

## Troubleshooting

Check `kubectl -n gpufleet-system logs deployment/gpufleet-agent --tail=50`. Prometheus warnings use fixed reasons and omit URLs, queries, credentials and labels.

| Log reason | What to check |
| --- | --- |
| `dns_failure` | Verify the Service name and namespace and allow DNS egress from the agent namespace. |
| `connection_failure` | Check the Service port, ready endpoints, HTTP/HTTPS scheme, TLS trust and egress rules. |
| `timeout` | Check network reachability and Prometheus query latency. The client timeout is 15 seconds. |
| `http_error` | Check the logged status code. Verify query access for 401/403, the base path for 404 and server health for 5xx. |
| `invalid_response` or `partial_response` | Check for a proxy returning HTML, malformed or oversized results, Prometheus warnings or partial data. |

If a summary lists `unavailable_sources`, check scrape targets and try these queries in Prometheus. Each counts series with samples less than 120 seconds old.

```promql
count(timestamp(kube_node_status_allocatable{resource=~"nvidia_com_(gpu(_shared)?|mig_.*)"}) > time() - 120)
count(timestamp(kube_pod_container_resource_requests{node!=""}) > time() - 120)
count((kube_pod_status_phase{phase=~"Pending|Running|Unknown"} == 1) and (timestamp(kube_pod_status_phase) > time() - 120))
```

For `scheduled_container_gpu_requests`, the agent keeps explicit zeros. When the GPU query is empty, it reports zero for known allocatable GPU resources only if fresh scheduled CPU or memory requests match fresh active pod phases by namespace, pod and UID, and no unmatched GPU requests are visible.

An empty result or `up=1` alone cannot establish zero. Treat unavailable requests as unknown. Check kube-state-metrics filters and relabeling, especially if they could drop GPU series while retaining CPU and memory requests.

For missing GPU utilization, check that DCGM Exporter exposes `DCGM_FI_DEV_GPU_UTIL_RATIO` or `DCGM_FI_DEV_GPU_UTIL` with a nonempty `UUID`.
