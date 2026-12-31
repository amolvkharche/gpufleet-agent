# v0.2.2 local validation, 30 December 2026

| Check | Observed result |
|---|---|
| Go 1.27.5 | Standard and race suites passed. The race run with the integration tag passed all 16 top-level tests and seven PromQL subtests with no skips. |
| promtool 3.5.0 | Passed both naming schemes, mixed exporters, conflicting and duplicate readings, unit conversions, measured zero, stale and invalid data, fallback and peaks. |
| Prometheus 3.5.0 on loopback | Scraped simulated telemetry and evaluated all seven production queries through the collector. |
| Go vet and static builds | Vet passed with and without the integration tag. Linux amd64 and arm64 builds passed with CGO disabled. |
| Helm 4.2.3 | Chart lint passed with an optional icon recommendation. Rendering, security assertions and negative configuration tests passed. |

## Integration observations

Two series reported a utilization ratio of 0.96 for the same H100. A legacy exporter also reported 6% for that UUID. Another H100 reported 40%. The mean was 68% and the peak was 96%. One of the two reported memory, power and temperature. The agent retained 1,024 MiB, 275 W and 70 °C and flagged those metrics as incomplete.

The A100 reported a genuine zero for utilization and no other metrics. Its utilization summaries were zero and its other summaries were absent. The payload contained one scheduled request, three allocatable logical resources and no fixture UUIDs.

## Limits

These tests used simulated exporters. They did not exercise GPU hardware, a customer cluster, real MIG or time-sharing configurations, CNI enforcement or a SaaS receiver. The per-device query size and Prometheus load need measurement on large fleets. No container build, image scan, vulnerability scan, publication or hosted CI run was performed for this validation.
