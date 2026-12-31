#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

prom=(--set prometheus.url=http://prometheus.monitoring.svc:9090)
connected=("${prom[@]}" --set backend.endpoint=https://example.invalid/ingest)
dry=("${prom[@]}" --set dryRun=true)

fail() { echo "$*" >&2; exit 1; }
require_line() { grep -Fq -- "$1" <<< "$render" || fail "$name missing $1"; }
reject_pattern() {
  if grep -Eq -- "$1" <<< "$render"; then fail "$name contains forbidden pattern $1"; fi
}

check_chart() {
  local name=$1 mode=$2 render control
  shift 2
  echo "Checking $name"
  helm lint charts/agent "$@"
  render=$(helm template gpufleet-agent charts/agent -n gpufleet-system "$@")
  # CI scans the same manifests that passed these assertions.
  if [[ -n ${MANIFEST_DIR:-} ]]; then
    printf '%s\n' "$render" > "$MANIFEST_DIR/$name.yaml"
  fi

  [[ $(grep '^kind:' <<< "$render" | sort) == $'kind: Deployment\nkind: ServiceAccount' ]] || fail "$name unexpected resource set"
  reject_pattern 'host(Network|PID|IPC): true|hostPath:|serviceAccountToken:'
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
    reject_pattern 'BACKEND_ENDPOINT|example\.invalid|volumeMounts:|volumes:|secret:|secretName:|credentials|access-key'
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
}

expect_failure() {
  local reason=$1
  shift
  if helm template gpufleet-agent charts/agent "$@" >/dev/null 2>&1; then
    fail "chart accepted $reason"
  fi
}

check_chart connected false "${connected[@]}"
check_chart dry-run true "${dry[@]}"
check_chart dry-run-no-credentials true "${dry[@]}" --set existingSecret=null --set backend=null
# Switching an existing release to dry-run must also remove configured delivery paths.
check_chart dry-run-overrides true "${connected[@]}" --set dryRun=true

expect_failure 'missing Prometheus URL' --set dryRun=true
expect_failure 'invalid dryRun type' "${connected[@]}" --set-string dryRun=false
expect_failure 'missing backend' "${prom[@]}"
expect_failure 'insecure backend' "${prom[@]}" --set backend.endpoint=http://example.invalid
expect_failure 'empty Secret name' "${connected[@]}" --set existingSecret=
echo 'Chart security assertions passed'
