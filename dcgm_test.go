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
				for labels, val := range c.expected {
					fmt.Fprintf(&s, "    - labels: '{%s}'\n      value: %g\n", labels, val)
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
	single := func(i int, v float64) check { return check{i, map[string]float64{`UUID="a",modelName="H100"`: v}} }
	same := []check{single(0, 96), single(1, 96), single(2, 1024), single(3, 275), single(4, 70)}
	test("exporter_4_10", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a"}`, "0.96x5"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100",UUID="a"}`, "1073741824x5"},
		{`DCGM_FI_DEV_BOARD_POWER_WATTS{modelName="H100",UUID="a"}`, "275x5"},
		{`DCGM_FI_DEV_GPU_TEMP_CELSIUS{modelName="H100",UUID="a"}`, "70x5"},
	}, same)
	test("legacy", []sample{
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a"}`, "96x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100",UUID="a"}`, "1024x5"},
		{`DCGM_FI_DEV_POWER_USAGE{modelName="H100",UUID="a"}`, "275x5"},
		{`DCGM_FI_DEV_GPU_TEMP{modelName="H100",UUID="a"}`, "70x5"},
	}, same)
	test("mixed_fleet_and_dual_names", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a",DCGM_FI_SYSTEM_DRIVER_VERSION="new"}`, "0.96x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a",job="old",instance="b",DCGM_FI_DRIVER_VERSION="old"}`, "11x5"},
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a",job="second",instance="x",pod="p"}`, "0.96x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="b"}`, "40x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="b",job="second",pod="p"}`, "20x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="A100",UUID="c"}`, "1x5"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100",UUID="a"}`, "1572864x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100",UUID="a"}`, "900x5"},
		{`DCGM_FI_DEV_FB_USED{modelName="H100",UUID="b"}`, "2.5x5"},
	}, []check{
		{0, map[string]float64{`UUID="a",modelName="H100"`: 96, `UUID="b",modelName="H100"`: 40, `UUID="c",modelName="A100"`: 1}},
		{1, map[string]float64{`UUID="a",modelName="H100"`: 96, `UUID="b",modelName="H100"`: 40, `UUID="c",modelName="A100"`: 1}},
		{2, map[string]float64{`UUID="a",modelName="H100"`: 1.5, `UUID="b",modelName="H100"`: 2.5}},
	})
	test("zero_is_measured", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a"}`, "0x5"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a",instance="legacy"}`, "55x5"},
	}, []check{single(0, 0), single(1, 0), {2, nil}})
	test("stale_invalid_missing", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a"}`, "0.96 0.96 0.96 _ _ _"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="A100",UUID="c"}`, "NaN NaN NaN NaN NaN NaN"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100",UUID="a"}`, "-1x5"},
		{`DCGM_FI_DEV_GPU_TEMP_CELSIUS{modelName="H100",UUID="a"}`, "9223372036854775794x5"},
	}, []check{{0, nil}, {1, nil}, {2, nil}, {3, nil}, {4, nil}})
	test("invalid_samples_cannot_average_to_zero", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a"}`, "0 -0.5 0.5 0 0 0"},
		{`DCGM_FI_DEV_FB_USED_BYTES{modelName="H100",UUID="a"}`, "0 -1 1 0 0 0"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a"}`, "12x5"},
	}, []check{single(0, 12), single(1, 12), {2, nil}})
	test("fallback_and_peak", []sample{
		{`DCGM_FI_DEV_GPU_UTIL_RATIO{modelName="H100",UUID="a"}`, "NaN NaN NaN NaN NaN NaN"},
		{`DCGM_FI_DEV_GPU_UTIL{modelName="H100",UUID="a"}`, "20 20 30 40 50 60"},
	}, []check{single(0, 40), single(1, 60)})
}

type reading struct{ id, model, value string }

func collectReadings(t *testing.T, readings map[string][]reading) batch {
	t.Helper()
	end := time.Unix(1800, 0).UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rows []map[string]any
		for _, sample := range readings[r.URL.Query().Get("query")] {
			labels := map[string]string{"modelName": sample.model, "UUID": sample.id}
			rows = append(rows, map[string]any{"metric": labels, "value": []any{end.Unix(), sample.value}})
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": rows}})
	}))
	defer server.Close()
	b, err := collect(context.Background(), newClient(), server.URL, end)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPartialModelCoverage(t *testing.T) {
	util := []reading{{"a", "NVIDIA_H100_80GB_HBM3", "96"}, {"b", "A100", "0"}}
	b := collectReadings(t, map[string][]reading{
		queries[0].expr: util,
		queries[1].expr: util,
		queries[2].expr: {{"b", "A100", "32"}},
	})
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

func TestDeviceCoverageAndDeduplication(t *testing.T) {
	util := []reading{
		{"private-a", "NVIDIA H100", "90"},
		{"private-a", "H100", "50"},
		{"private-b", "NVIDIA H100 80GB HBM3", "0"},
	}
	b := collectReadings(t, map[string][]reading{
		queries[0].expr: util,
		queries[1].expr: util,
		queries[2].expr: {{"private-a", "H100", "32"}, {"private-c", "H100", "64"}},
		queries[3].expr: {{"private-c", "H100", "250"}},
	})
	h := b.Coverage["H100"]
	if len(b.Coverage) != 1 || h.Observed != 3 || !b.TelemetryIncomplete {
		t.Fatalf("missing partial coverage: %+v", b)
	}
	for i, want := range []int{2, 2, 2, 1, 0} {
		name := queries[i].name
		if got, ok := h.Reporting[name]; !ok || got != want || !slices.Contains(b.Errors, name) {
			t.Errorf("expected %d reporting for %s: %+v", want, name, b)
		}
	}
	want := []summary{
		{"H100", "gpu_util_mean_percent", 45},
		{"H100", "gpu_util_max_percent", 90},
		{"H100", "memory_used_mean_mib", 48},
		{"H100", "power_mean_watts", 250},
	}
	if !slices.Equal(b.Metrics, want) {
		t.Fatal(b.Metrics)
	}
	data, err := json.Marshal(b)
	if err != nil || strings.Contains(string(data), "private-") {
		t.Fatal("unsafe payload")
	}
}

func TestUnusableIdentityAndValues(t *testing.T) {
	for _, bad := range []reading{
		{"", "H100", "100"}, {"  ", "H100", "100"}, {"a", "H100", "101"}, {"a", "H100", "NaN"},
	} {
		rows := make(map[string][]reading)
		for _, q := range queries {
			rows[q.expr] = []reading{{"a", "H100", "0"}}
		}
		rows[queries[0].expr] = append(rows[queries[0].expr], bad)
		b := collectReadings(t, rows)
		if !b.TelemetryIncomplete || b.Coverage["H100"].Observed != 1 ||
			!slices.Equal(b.Errors, []string{"gpu_util_mean_percent", "allocatable_logical_resources", "scheduled_container_gpu_requests"}) ||
			!slices.Contains(b.Metrics, summary{"H100", "gpu_util_mean_percent", 0}) {
			t.Errorf("invalid row %+v: %+v", bad, b)
		}
	}
	b := collectReadings(t, map[string][]reading{
		queries[0].expr: {{"a", "H100", "50"}},
		queries[2].expr: {{"a", "A100", "100"}},
	})
	if len(b.Metrics) != 0 || !b.TelemetryIncomplete || len(b.Coverage) != 1 || b.Coverage["unknown"].Observed != 1 {
		t.Fatalf("ambiguous UUID assigned to a model: %+v", b)
	}
}
