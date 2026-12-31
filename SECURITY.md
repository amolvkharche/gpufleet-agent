# Security policy

gpufleet-agent is a lightweight, outbound-only GPU FinOps summary collector for gpufleet.cloud. This is a pre-production release. Report suspected vulnerabilities through the repository owner’s private reporting channel when the repository is published. Do not post credentials or customer data in public issues.

## Security boundaries

- Zero Kubernetes API permissions: the chart creates a dedicated ServiceAccount with automatic token mounting disabled at both ServiceAccount and Pod levels. No RBAC roles or bindings.
- Read-only, non-root runtime (UID/GID 65532), seccomp RuntimeDefault, all capabilities dropped, no privilege escalation, no host networking or host mounts.
- Connected mode (`dryRun: false`, the default) projects the customer-provided cluster access key read-only with mode 0440. The agent rereads the key each batch and sends it only in the HTTPS ingestion Authorization header. A compromised process or node could expose the key. Revoke suspected compromised keys server-side.
- Dry-run (`dryRun: true`) omits the credential volume, mount and backend environment variable. The agent queries Prometheus, skips key reads and backend delivery, and writes aggregate JSON to stdout immediately and every five minutes. Container log collectors may forward this output externally. Check log destinations, access controls and retention before enabling dry-run.
- HTTPS delivery uses certificate verification and TLS 1.2 minimum. No HTTP redirects, inherited HTTP proxy, remote commands, listener, or inbound service.
- Metrics are queried through a customer-controlled endpoint. Use a read-only restricted query proxy or isolated Prometheus tenant with just approved metrics; a full Prometheus API exposes more data to a compromised process. The default example uses private HTTP; use HTTPS for untrusted networks. A cluster with multiple tenant/cluster series requires a dedicated scoped endpoint to prevent data mixing.
- Both modes use the same aggregate schema. DCGM UUIDs are used only in memory to deduplicate devices. Coverage fields contain per-model counts. Credentials, UUIDs, raw workload labels, endpoints, raw time series and Prometheus warnings stay out of summaries and agent logs. Numeric summaries and normalized model/resource names can still be sensitive.
- Response limits, deadlines, no redirects and bounded retries reduce resource exhaustion risk; the agent cannot guarantee complete prevention of denial of service or covert channels.

## NetworkPolicy and upgrades

**Starting with v0.2.3, `networkPolicy.enabled` defaults to `false`.** The chart applies no ingress or egress restrictions by default. An upgrade using the new defaults can remove an existing chart-managed policy. To preserve it, explicitly set `networkPolicy.enabled: true` before upgrading and keep approved backend CIDRs in connected mode. Otherwise verify equivalent customer-managed controls.

With the policy enabled, the chart denies ingress and allows egress to selected DNS and Prometheus destinations. Connected mode additionally requires `networkPolicy.backend.cidrs` and allows the configured ingestion port to those addresses. Dry-run never adds this rule. Keep CIDRs narrow and current. A customer-approved TLS ingestion gateway can provide a stable address. A generic HTTP CONNECT proxy is unsupported.

Enforcement requires a compatible CNI. Other additive policies and some node-local traffic can weaken isolation. Verify the effective rules for the agent Pod, including DNS and service address translation.

## Release controls

CI runs go test -race, go vet, govulncheck, Helm security assertions, container build, and Trivy scans. Use a verified image digest in customer values; the development example and Dockerfile base images use tags until a registry and release process are established. Inspect CI reports, produce a signed image and SBOM before a production launch, and update tools and base images regularly. No image or chart is published by this package.

## Backend requirements (future)

Generate unique, high-entropy revocable access keys per cluster. Bind tenant and cluster on the server from the credential, scope the key to ingestion only, rate limit and validate all payloads, deduplicate by tenant/cluster/batch ID, never log the key, enforce tenant isolation, set retention/deletion rules. No backend exists in this repository.
