#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

prom=(--set prometheus.url=http://prometheus.monitoring.svc:9090)
connected=("${prom[@]}" --set backend.endpoint=https://example.invalid/ingest)
dry=("${prom[@]}" --set dryRun=true)
policy=(--set networkPolicy.enabled=true)
allow=(--set 'networkPolicy.backend.cidrs[0]=192.0.2.10/32')

fail() { echo "$*" >&2; exit 1; }
require_line() { grep -Fq -- "$1" <<< "$render" || fail "$name missing $1"; }
reject_pattern() {
  if grep -Eq -- "$1" <<< "$render"; then fail "$name contains forbidden pattern $1"; fi
}

check_chart() {
  local name=$1 mode=$2 restricted=$3 render control
  shift 3
  echo "Checking $name"
  helm lint charts/agent "$@"
  render=$(helm template gpufleet-agent charts/agent -n gpufleet-system "$@")
  # CI scans the same manifests that passed these assertions.
  if [[ -n ${MANIFEST_DIR:-} ]]; then
    printf '%s\n' "$render" > "$MANIFEST_DIR/$name.yaml"
  fi

  reject_pattern '^kind: (Role|RoleBinding|ClusterRole|ClusterRoleBinding|Service|Ingress|Secret)$|host(Network|PID|IPC): true|hostPath:|serviceAccountToken:'
  require_line 'kind: ServiceAccount'
  require_line 'kind: Deployment'
  require_line 'serviceAccountName: gpufleet-agent'
  [[ $(grep -c 'automountServiceAccountToken: false' <<< "$render") == 2 ]] || fail "$name token automount"
  for control in 'enableServiceLinks: false' 'runAsNonRoot: true' 'runAsUser: 65532' \
      'runAsGroup: 65532' 'fsGroup: 65532' 'type: RuntimeDefault' 'privileged: false' \
      'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' 'drop: [ALL]' \
      'name: PROMETHEUS_URL' 'value: "http://prometheus.monitoring.svc:9090"'; do
    require_line "$control"
  done
  require_line 'name: DRY_RUN'
  require_line "value: \"$mode\""
  if [[ $mode == true ]]; then
    reject_pattern 'BACKEND_ENDPOINT|example\.invalid|volumeMounts:|volumes:|secret:|secretName:|credentials|access-key|192\.0\.2\.10|port: 443'
  else
    require_line 'name: BACKEND_ENDPOINT'
    require_line 'value: "https://example.invalid/ingest"'
    require_line 'secretName: "gpufleet-credentials"'
    require_line 'key: access-key'
    require_line 'path: access-key'
    require_line 'defaultMode: 0440'
    require_line 'mountPath: /var/run/gpufleet/credentials'
    require_line 'readOnly: true'
  fi
  if [[ $restricted == false ]]; then
    reject_pattern '^kind: NetworkPolicy$'
    return
  fi
  require_line 'kind: NetworkPolicy'
  require_line 'policyTypes: [Ingress, Egress]'
  require_line 'ingress: []'
  require_line 'kubernetes.io/metadata.name: "kube-system"'
  require_line 'k8s-app: kube-dns'
  require_line 'protocol: UDP, port: 53'
  require_line 'protocol: TCP, port: 53'
  require_line 'kubernetes.io/metadata.name: "monitoring"'
  require_line 'app.kubernetes.io/name: prometheus'
  require_line 'port: 9090'
  if [[ $mode == true ]]; then
    [[ $(grep -c '^  - to:' <<< "$render") == 2 ]] || fail 'unexpected dry-run egress'
  else
    require_line 'cidr: "192.0.2.10/32"'
    require_line 'port: 443'
    [[ $(grep -c '^  - to:' <<< "$render") == 3 ]] || fail 'unexpected connected egress'
  fi
}

expect_failure() {
  local reason=$1
  shift
  if helm template gpufleet-agent charts/agent "$@" >/dev/null 2>&1; then
    fail "chart accepted $reason"
  fi
}

check_chart connected false false "${connected[@]}"
check_chart dry-run true false "${dry[@]}"
check_chart connected-policy false true "${connected[@]}" "${policy[@]}" "${allow[@]}"
check_chart dry-run-policy true true "${dry[@]}" "${policy[@]}" \
  --set existingSecret=null --set backend=null --set networkPolicy.backend=null
# Switching an existing release to dry-run must also remove configured delivery paths.
check_chart dry-run-overrides true true "${connected[@]}" --set dryRun=true "${policy[@]}" "${allow[@]}"

expect_failure 'missing Prometheus URL' --set dryRun=true
expect_failure 'invalid dryRun type' "${connected[@]}" --set-string dryRun=false
expect_failure 'missing backend' "${prom[@]}"
expect_failure 'insecure backend' "${prom[@]}" --set backend.endpoint=http://example.invalid
expect_failure 'empty Secret name' "${connected[@]}" --set existingSecret=
expect_failure 'missing backend CIDRs' "${connected[@]}" "${policy[@]}"
expect_failure 'invalid port' "${connected[@]}" "${policy[@]}" "${allow[@]}" --set networkPolicy.backend.port=0
for cidr in 0.0.0.0/0 ::/0; do
  expect_failure 'unrestricted backend' "${connected[@]}" "${policy[@]}" --set "networkPolicy.backend.cidrs[0]=$cidr"
  for target in dns prometheus; do
    expect_failure "unrestricted $target" "${dry[@]}" "${policy[@]}" --set "networkPolicy.$target.cidrs[0]=$cidr"
  done
done
echo 'Chart security assertions passed'
