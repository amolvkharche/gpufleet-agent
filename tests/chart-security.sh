#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
args=(--set prometheus.url=http://prometheus.monitoring.svc:9090 --set backend.endpoint=https://example.invalid/ingest)
allow=(--set 'networkPolicy.backend.cidrs[0]=192.0.2.10/32')
helm lint charts/agent "${args[@]}" "${allow[@]}"
render=$(helm template gpufleet-agent charts/agent -n gpufleet-system "${args[@]}" "${allow[@]}")
if grep -Eq '^kind: (Role|RoleBinding|ClusterRole|ClusterRoleBinding|Service|Ingress|Secret)$' <<< "$render"; then
  echo 'unexpected privileged or exposed resource'; exit 1
fi
test "$(grep -c 'automountServiceAccountToken: false' <<< "$render")" = 2
grep -q 'readOnlyRootFilesystem: true' <<< "$render"
grep -q 'allowPrivilegeEscalation: false' <<< "$render"
grep -q 'readOnly: true' <<< "$render"
grep -q 'ingress: \[\]' <<< "$render"
grep -q '192.0.2.10/32' <<< "$render"
if helm template gpufleet-agent charts/agent "${args[@]}" >/dev/null 2>&1; then echo 'missing CIDRs did not fail'; exit 1; fi
if helm template gpufleet-agent charts/agent "${args[@]}" --set 'networkPolicy.backend.cidrs[0]=0.0.0.0/0' >/dev/null 2>&1; then echo 'unrestricted IPv4 CIDR did not fail'; exit 1; fi
if helm template gpufleet-agent charts/agent "${args[@]}" --set 'networkPolicy.backend.cidrs[0]=::/0' >/dev/null 2>&1; then echo 'unrestricted IPv6 CIDR did not fail'; exit 1; fi
if helm template gpufleet-agent charts/agent "${args[@]}" "${allow[@]}" --set networkPolicy.backend.port=0 >/dev/null 2>&1; then echo 'invalid port did not fail'; exit 1; fi
helm template gpufleet-agent charts/agent "${args[@]}" --set networkPolicy.enabled=false >/dev/null
echo 'Chart security assertions passed'
