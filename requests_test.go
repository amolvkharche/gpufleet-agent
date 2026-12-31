package main

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRequestCoveragePromQL(t *testing.T) {
	tool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("install promtool to evaluate PromQL")
	}
	const cpu = `kube_pod_container_resource_requests{resource="cpu",node="n",namespace="ns",pod="p",uid="u",container="c"}`
	const phase = `kube_pod_status_phase{namespace="ns",pod="p",uid="u",phase="Running"}`
	const gpu = `kube_pod_container_resource_requests{resource="nvidia_com_gpu",node="n",namespace="ns",pod="g",uid="g",container="c"}`
	const fresh, stale = "1x5", "1x3 _ _"
	var rules strings.Builder
	rules.WriteString("rule_files: []\ntests:\n")
	for _, tc := range []struct {
		name, cpu, phase, gpu, expected string
	}{
		{"fresh requests and phases", fresh, fresh, "", "[{labels: '{}', value: 1}]"},
		{"up only", "", "", "", "[]"},
		{"missing requests", "", fresh, "", "[]"},
		{"stale requests", stale, fresh, "", "[]"},
		{"invalid requests", "NaN NaN NaN NaN NaN NaN", fresh, "", "[]"},
		{"missing phase", fresh, "", "", "[]"},
		{"stale phase", fresh, stale, "", "[]"},
		{"GPU phase missing", fresh, fresh, fresh, "[]"},
		{"stale GPU requests", fresh, fresh, stale, "[]"},
	} {
		fmt.Fprintf(&rules, "- name: %s\n  interval: 1m\n  input_series:\n", tc.name)
		for series, values := range map[string]string{`up{job="kube-state-metrics"}`: fresh, cpu: tc.cpu, phase: tc.phase, gpu: tc.gpu} {
			if values != "" {
				fmt.Fprintf(&rules, "  - series: '%s'\n    values: '%s'\n", series, values)
			}
		}
		fmt.Fprintf(&rules, "  promql_expr_test:\n  - expr: '%s'\n    eval_time: 5m\n    exp_samples: %s\n", requestCoverageExpr, tc.expected)
	}
	path := filepath.Join(t.TempDir(), "requests.yaml")
	if err := os.WriteFile(path, []byte(rules.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(tool, "test", "rules", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
}

func TestScheduledRequests(t *testing.T) {
	const gpu = `{"metric":{"resource":"nvidia_com_gpu"},"value":[1800,"2"]}`
	const capacity = gpu + `,{"metric":{"resource":"nvidia_com_mig_1g_5gb"},"value":[1800,"3"]}`
	const valid = `{"metric":{},"value":[1800,"1"]}`
	const stale = `{"metric":{"resource":"nvidia_com_gpu"},"value":[1600,"1"]}`
	for _, tc := range []struct {
		name, alloc, requests, coverage string
		want                            map[string]int64
	}{
		{"idle", capacity, "", valid, map[string]int64{"nvidia.com/gpu": 0, "nvidia.com/mig-1g.5gb": 0}},
		{"positive", capacity, gpu, "", map[string]int64{"nvidia.com/gpu": 2}},
		{"explicit zero", "", strings.Replace(gpu, `"2"`, `"0"`, 1), "", map[string]int64{"nvidia.com/gpu": 0}},
		{"missing capacity", "", "", valid, nil},
		{"missing requests", gpu, "", "", nil},
		{"failed requests", gpu, "failure", valid, nil},
		{"malformed requests", gpu, "null", valid, nil},
		{"stale requests", gpu, stale, valid, nil},
		{"mixed stale requests", gpu, gpu + "," + stale, valid, nil},
		{"duplicate requests", gpu, gpu + "," + gpu, valid, nil},
		{"failed coverage", gpu, "", "failure", nil},
		{"stale coverage", gpu, "", `{"metric":{},"value":[1600,"1"]}`, nil},
		{"zero coverage", gpu, "", `{"metric":{},"value":[1800,"0"]}`, nil},
		{"unexpected labels", gpu, "", `{"metric":{"job":"private-ksm"},"value":[1800,"1"]}`, nil},
		{"ambiguous coverage", gpu, "", valid + "," + valid, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var rows string
				switch r.URL.Query().Get("query") {
				case allocExpr:
					rows = tc.alloc
				case requestExpr:
					rows = tc.requests
				case requestCoverageExpr:
					if tc.requests != "" || tc.alloc == "" {
						t.Fatal("unexpected coverage query")
					}
					rows = tc.coverage
				}
				if rows == "failure" {
					return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
				}
				body := `{"status":"success","data":{"resultType":"vector","result":[` + rows + `]}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			b, err := collect(t.Context(), c, "http://prometheus", time.Unix(1800, 0))
			unavailable := slices.Contains(b.Errors, "scheduled_container_gpu_requests")
			if err != nil || !maps.Equal(b.Requested, tc.want) || unavailable != (tc.want == nil) {
				t.Fatalf("requests=%v unavailable=%v err=%v", b.Requested, unavailable, err)
			}
		})
	}
}
