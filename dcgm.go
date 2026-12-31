package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

type metricQuery struct {
	name, expr string
	max        float64
	peak       bool
}

// Collapse exporter, driver and workload labels before selecting the modern
// metric by UUID. Keep modelName for local normalization and conflict checks.
func dcgmQuery(name, agg, modern, scale, legacy string, max float64) metricQuery {
	series := func(field, unitConversion string) string {
		// Check the entire range. Invalid samples can cancel out in a mean,
		// and max_over_time alone can ignore NaNs. "and" keeps its left value.
		mean := fmt.Sprintf("(avg_over_time(%s[5m])%s >= 0)", field, unitConversion)
		peak := fmt.Sprintf("(max_over_time(%s[5m])%s <= %g)", field, unitConversion, max)
		first, second := mean, peak
		if agg == "max" {
			first, second = peak, mean
		}
		// Check source freshness separately from the range evaluation time.
		return fmt.Sprintf("max by (UUID, modelName) (%s and %s and (min_over_time(%s[5m]) >= 0) and (timestamp(%s) > time() - 120))",
			first, second, field, field)
	}
	expr := series(modern, scale) + " or on (UUID) " + series(legacy, "")
	return metricQuery{name, expr, max, agg == "max"}
}

var queries = []metricQuery{
	dcgmQuery("gpu_util_mean_percent", "avg", "DCGM_FI_DEV_GPU_UTIL_RATIO", " * 100", "DCGM_FI_DEV_GPU_UTIL", 100),
	dcgmQuery("gpu_util_max_percent", "max", "DCGM_FI_DEV_GPU_UTIL_RATIO", " * 100", "DCGM_FI_DEV_GPU_UTIL", 100),
	dcgmQuery("memory_used_mean_mib", "avg", "DCGM_FI_DEV_FB_USED_BYTES", " / 1048576", "DCGM_FI_DEV_FB_USED", 2e6),
	dcgmQuery("power_mean_watts", "avg", "DCGM_FI_DEV_BOARD_POWER_WATTS", "", "DCGM_FI_DEV_POWER_USAGE", 1e5),
	dcgmQuery("temperature_max_celsius", "max", "DCGM_FI_DEV_GPU_TEMP_CELSIUS", "", "DCGM_FI_DEV_GPU_TEMP", 150),
}

type modelCoverage struct {
	Observed  int            `json:"observed_devices"`
	Reporting map[string]int `json:"reporting_devices"`
}

// Device identities are only kept for one window and never serialized.
type device struct {
	model    string
	conflict bool
	values   map[string]float64
}

func collectDCGM(ctx context.Context, c *http.Client, p string, end time.Time, b *batch) {
	devices := make(map[string]*device)
	incomplete := make(map[string]bool)
	for _, q := range queries {
		rows, err := query(ctx, c, p, q.expr, end)
		if err != nil {
			incomplete[q.name] = true
			continue
		}
		for _, r := range rows {
			id := strings.TrimSpace(r.Metric["UUID"])
			if id == "" {
				incomplete[q.name] = true
				continue
			}
			model := modelName(r.Metric["modelName"])
			d := devices[id]
			if d == nil {
				d = &device{model: model, values: make(map[string]float64)}
				devices[id] = d
			} else if d.model != model {
				d.conflict = true
			}
			v, ok := number(r, end)
			if !ok || v > q.max {
				incomplete[q.name] = true
				continue
			}
			// Model aliases can still yield several rows for one UUID.
			// Assignment also records a genuine zero as present.
			d.values[q.name] = max(d.values[q.name], v)
		}
	}

	b.summarizeDCGM(devices, incomplete)
}

func (b *batch) summarizeDCGM(devices map[string]*device, incomplete map[string]bool) {
	// Group only after all queries so a device missing one metric is
	// still counted in that metric's denominator. Keep sums reproducible.
	groups := make(map[string][]*device)
	for _, id := range slices.Sorted(maps.Keys(devices)) {
		d := devices[id]
		if d.conflict {
			d.model = "unknown"
			d.values = nil
		}
		groups[d.model] = append(groups[d.model], d)
	}
	b.Coverage = make(map[string]modelCoverage)
	for _, model := range slices.Sorted(maps.Keys(groups)) {
		group := groups[model]
		coverage := modelCoverage{Observed: len(group), Reporting: make(map[string]int)}
		for _, q := range queries {
			var value float64
			count := 0
			for _, d := range group {
				v, ok := d.values[q.name]
				if !ok {
					continue
				}
				count++
				if q.peak {
					value = max(value, v)
				} else {
					value += v
				}
			}
			coverage.Reporting[q.name] = count
			if count < len(group) {
				incomplete[q.name] = true
			}
			if count == 0 {
				continue
			}
			if !q.peak {
				value /= float64(count)
			}
			b.Metrics = append(b.Metrics, summary{Model: model, Metric: q.name, Value: value})
		}
		b.Coverage[model] = coverage
	}
	for _, q := range queries {
		if len(devices) == 0 || incomplete[q.name] {
			b.TelemetryIncomplete = true
			b.Errors = append(b.Errors, q.name)
		}
	}
}
