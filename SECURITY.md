# Security policy

gpufleet-agent is a lightweight, outbound-only GPU FinOps summary collector for gpufleet.cloud. This is a pre-production release. Report suspected vulnerabilities through the repository owner’s private reporting channel when the repository is published. Do not post credentials or customer data in public issues.

## Security boundaries

- Zero Kubernetes API permissions: the chart creates a dedicated ServiceAccount with automatic token mounting disabled at both ServiceAccount and Pod levels. No RBAC roles or bindings.
- Read-only, non-root runtime (UID/GID 65532), seccomp RuntimeDefault, all capabilities dropped, no privilege escalation, no host networking or host mounts.
- The only mounted credential is the customer-provided cluster access key, projected read-only with mode 0440. It is reread each batch and never sent to Prometheus or included in telemetry. Revoke suspected compromised keys server-side.
- HTTPS delivery with certificate verification and TLS 1.2 minimum. No HTTP redirects, inherited HTTP proxy, remote commands, listener, or inbound service.
- Default deny ingress and explicit DNS, monitoring, and ingestion egress. NetworkPolicy requires a compatible CNI; other additive policies and some node-local traffic can weaken isolation. Standard policies use IPs and selectors, not DNS names. Maintain actual endpoint CIDRs or use a dedicated TLS-terminating ingestion gateway approved by the customer. A generic HTTP CONNECT proxy is not supported.
- Metrics are queried through a customer-controlled endpoint. Use a read-only restricted query proxy or isolated Prometheus tenant with just approved metrics; a full Prometheus API exposes more data to a compromised process. The default example uses private HTTP; use HTTPS for untrusted networks. A cluster with multiple tenant/cluster series requires a dedicated scoped endpoint to prevent data mixing.
- The agent uses DCGM UUIDs only in memory during collection to deduplicate devices. The outbound coverage fields contain per-model counts. Raw UUIDs and Prometheus warnings stay out of logs and payloads.
- No arbitrary query endpoints, raw time series, logs, environment values, node/pod names, namespace names, UUIDs, or arbitrary label values in telemetry. Numeric summaries and normalized model/resource names can still be sensitive. The access key is available to the agent process by design, and compromise of the process or node can expose it.
- Response limits, deadlines, no redirects and bounded retries reduce resource exhaustion risk; the agent cannot guarantee complete prevention of denial of service or covert channels.

## Release controls

CI runs go test -race, go vet, govulncheck, Helm security assertions, container build, and Trivy scans. Use a verified image digest in customer values; the development example and Dockerfile base images use tags until a registry and release process are established. Inspect CI reports, produce a signed image and SBOM before a production launch, and update tools and base images regularly. No image or chart is published by this package.

## Backend requirements (future)

Generate unique, high-entropy revocable access keys per cluster. Bind tenant and cluster on the server from the credential, scope the key to ingestion only, rate limit and validate all payloads, deduplicate by tenant/cluster/batch ID, never log the key, enforce tenant isolation, set retention/deletion rules. No backend exists in this repository.
