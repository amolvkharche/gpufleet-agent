# v0.2.3 local validation, 31 December 2026

| Check | Observed result |
|---|---|
| Go 1.27.5 | Standard and race suites passed. The race run with the integration tag passed all 19 top-level tests and seven PromQL subtests with no skips. |
| Mode selection and timing | A simulated clock verified dry-run collection at startup and five minutes later, and default connected delivery at the next UTC boundary. Dry-run made only Prometheus requests even with leftover backend and key settings. |
| Connected delivery | Local TLS tests passed for bearer authentication, success, retries, redirect refusal and certificate validation. |
| promtool 3.5.0 | Passed both naming schemes, mixed exporters, conflicting and duplicate readings, unit conversions, measured zero, stale and invalid data, fallback and peaks. |
| Prometheus 3.5.0 on loopback | Scraped simulated telemetry and evaluated all seven production queries through the collector. |
| Go vet and static builds | Vet passed with and without the integration tag. Linux amd64 and arm64 builds passed with CGO disabled. |
| Helm 3.19.5 and 4.2.3 | Lint and security assertions passed for both modes with policy enabled and disabled, plus dry-run with leftover connected values. Negative configuration tests passed. Helm recommended an optional icon. Linting without values also reported the required URL placeholders. |
| Container | The untagged Linux amd64 image built with version label 0.2.3 and user 65532:65532. |
| Security and CI | govulncheck 1.11.0 found no vulnerabilities. Trivy 0.77.0 passed the repository secret scan and the HIGH/CRITICAL checks for all five manifests and the local amd64 image. actionlint passed. |

## Integration observations

The compiled Linux amd64 agent ran against loopback Prometheus with only `DRY_RUN=true` and `PROMETHEUS_URL` set. Synthetic recording rules produced a startup JSON line with an H100 mean of 68%, peak of 96%, one scheduled request and two allocatable resources. Missing memory, power and temperature were flagged. No fixture identifiers appeared on stdout or stderr.

The separate exporter integration test exercised the shared collector with partial coverage and duplicates.

Two series reported a utilization ratio of 0.96 for the same H100. A legacy exporter also reported 6% for that UUID. Another H100 reported 40%. The mean was 68% and the peak was 96%. One of the two reported memory, power and temperature. The agent retained 1,024 MiB, 275 W and 70 °C and flagged those metrics as incomplete.

The A100 reported a genuine zero for utilization and no other metrics. Its utilization summaries were zero and its other summaries were absent. The payload contained one scheduled request, three allocatable logical resources and no fixture UUIDs.

## Limits

These tests used simulated exporters and local receivers. They did not exercise GPU hardware, a Kubernetes cluster, real MIG or time-sharing configurations, CNI enforcement or a SaaS receiver. The five-minute cadence used simulated time. The arm64 binary was cross-compiled only. Large-fleet query size and Prometheus load remain unmeasured. No hosted CI run or publication was performed.
