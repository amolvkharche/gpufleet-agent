package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Test the production expressions in the Prometheus engine. No exporter or
// running server is required. CI installs the verified promtool binary.
func TestPromQLCompatibility(t *testing.T) {
	tool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("install promtool to evaluate PromQL")
	}
	type sample struct{ labels, values string }
	type check struct {
		index    int
		expected map[string]float64
	}
	test := func(name string, inputs []sample, checks []check) {
		t.Run(name, func(t *testing.T) {
			var s strings.Builder
			s.WriteString("rule_files: []\nevaluation_interval: 1m\ntests:\n- interval: 1m\n  input_series:\n")
			for _, in := range inputs {
				fmt.Fprintf(&s, "  - series: '%s'\n    values: '%s'\n", in.labels, in.values)
			}
			s.WriteString("  promql_expr_test:\n")
			for _, c := range checks {
				fmt.Fprintf(&s, "  - expr: '%s'\n    eval_time: 5m\n", queries[c.index].expr)
				if len(c.expected) == 0 {
					s.WriteString("    exp_samples: []\n")
					continue
				}
				s.WriteString("    exp_samples:\n")
				for model, val := range c.expected {
					fmt.Fprintf(&s, "    - labels: '{modelName=%q}'\n      value: %g\n", model, val)
				}
			}
			path := filepath.Join(t.TempDir(), "dcgm.yaml")
			if err := os.WriteFile(path, []byte(s.String()), 0600); err != nil {
				t.Fatal(err)
			}
			if output, err := exec.Command(tool, "test", "rules", path).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, output)
			}
		})
	}
	single := func(i int, v float64) check { return check{i, map[string]float64{"H100": v}} }
	same := []check{single(0, 96), single(1, 96), single(2, 1024), single(3, 275), single(4, 70)}
	test("exporter_4_10", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100"}`, "0.96x5"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100"}`, "1073741824x5"},
		{`DCGM_FI_DEV_BOARD_POWER_WATTS{modelName="H100"}`, "275x5"},
		{`DCGM_FI_DEV_GPU_TEMP_CELSIUS{modelName="H100"}`, "70x5"},
	}, same)
	test("legacy", []sample{
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100"}`, "96x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100"}`, "1024x5"},
		{`DCGM_FI_DEV_POWER_USAGE{modelName="H100"}`, "275x5"},
		{`DCGM_FI_DEV_GPU_TEMP{modelName="H100"}`, "70x5"},
	}, same)
	test("mixed_fleet_and_dual_names", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a",DCGM_FI_SYSTEM_DRIVER_VERSION="new"}`, "0.96x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a",DCGM_FI_DRIVER_VERSION="old"}`, "11x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="b"}`, "40x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="A100",UUID="c"}`, "1x5"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100",UUID="a"}`, "1572864x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100",UUID="a"}`, "900x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100",UUID="b"}`, "2.5x5"},
	}, []check{{0, map[string]float64{"H100": 68, "A100": 1}}, {1, map[string]float64{"H100": 96, "A100": 1}}, single(2, 2)})
	test("zero_is_measured", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100"}`, "0x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100"}`, "55x5"},
	}, []check{single(0, 0), single(1, 0), {2, nil}})
	test("stale_invalid_missing", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100"}`, "0.96 0.96 0.96 _ _ _"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="A100"}`, "NaN NaN NaN NaN NaN NaN"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100"}`, "-1x5"},
		{`DCGM_FI_DEV_GPU_TEMP_CELSIUS{modelName="H100"}`, "9223372036854775794x5"},
	}, []check{{0, nil}, {1, nil}, {2, nil}, {3, nil}, {4, nil}})
	test("fallback_and_peak", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100"}`, "NaN NaN NaN NaN NaN NaN"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100"}`, "20 20 30 40 50 60"},
	}, []check{single(0, 40), single(1, 60)})
}

func TestPartialModelCoverage(t *testing.T) {
	end := time.Unix(1800, 0).UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		var rows []map[string]any
		add := func(model, v string) {
			rows = append(rows, map[string]any{"metric": map[string]string{"modelName": model}, "value": []any{end.Unix(), v}})
		}
		if strings.Contains(q, "GPU_UTIL_RATIO") {
			add("NVIDIA_H100_80GB_HBM3", "96")
			add("A100", "0")
		}
		if strings.Contains(q, "FB_USED_BYTES") {
			add("A100", "32")
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": rows}})
	}))
	defer server.Close()
	b, err := collect(context.Background(), newClient(), server.URL, end)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(b.Errors, "memory_used_mean_mib") || len(b.Metrics) != 5 {
		t.Fatalf("missing coverage signal: %+v", b)
	}
	if !slices.Contains(b.Metrics, summary{"A100", "gpu_util_mean_percent", 0}) || !slices.Contains(b.Metrics, summary{"H100", "gpu_util_mean_percent", 96}) {
		t.Fatal(b.Metrics)
	}
	for _, m := range b.Metrics {
		if m.Model == "H100" && m.Metric == "memory_used_mean_mib" {
			t.Fatal("invented memory reading")
		}
	}
}
