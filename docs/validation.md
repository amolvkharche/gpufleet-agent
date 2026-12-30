# v0.2.1 validation, 30 December 2026

The checked release files for DCGM Exporter 4.8.4, 4.9.0 and 4.10.0 use the counter names listed in the README. The tests use simulated telemetry.

| Check | Observed result |
|---|---|
| Go 1.27.5 race tests | 13 top-level tests passed, including six PromQL fixture subtests |
| promtool 3.5.0 | Current and legacy names, mixed devices, overlap, real zero, stale or missing samples, invalid readings and fallback passed |
| Prometheus 3.5.0 on loopback | A temporary server scraped the simulated exporters and evaluated all seven production queries through the Go collector |
| Go vet and static builds | Passed for vet and both Linux amd64 and arm64 builds |
| Helm 3.19.5 | Chart lint, rendering, security assertions and negative configuration tests passed |
| govulncheck 1.11.0 | No known vulnerabilities reported |
| Trivy 0.77.0 | No misconfigurations reported for the rendered Kubernetes manifests. Repository secret scan reported no findings |

## Integration observations

The local Prometheus test included H100 ratio 0.96 alongside a conflicting legacy value on the same series. The upload summary retained 96% for mean and peak. It converted 1,073,741,824 bytes to 1,024 MiB, retained 275 W and 70 °C, and kept an actual legacy A100 zero. The A100 memory reading was absent and the metric flagged as partially unavailable. The collector also returned one scheduled request and two allocatable logical resources. No private UUID was present in the summary.

## Boundaries

No live customer cluster, GPU hardware, NVIDIA exporter process, CNI enforcement, container image build or image scan was tested. No GitHub Actions run, publication or SaaS ingestion occurred. Hardware and customer-specific relabeling, partial scrapes and mixed-version deployment transitions still need verification. The 120-second sample freshness threshold assumes a shorter scrape interval. Query results cannot reveal devices missing from every source. Review the README before using the summaries.
