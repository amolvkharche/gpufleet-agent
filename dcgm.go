package main

import "fmt"

type metricQuery struct {
	name, expr string
	max        float64
}

// Normalize each series *inside* Prometheus, before grouping by model.
// A new metric wins for the same series, even when its actual value is zero.
// The driver label was renamed in 4.9. Preserve every other distinguishing
// label, including per-device, MIG, workload and scrape target labels.
func dcgmQuery(name, agg, modern, scale, legacy string, max float64) metricQuery {
	series := func(field, unitConversion string) string {
		// A range function's result timestamp is the query time. Check the
		// underlying sample separately so old data cannot mask a missing scrape.
		return fmt.Sprintf("(((%s_over_time(%s[5m])%s >= 0) <= %g) and (timestamp(%s) > time() - 120))",
			agg, field, unitConversion, max, field)
	}
	expr := fmt.Sprintf("%s by (modelName) (%s or ignoring (DCGM_FI_DRIVER_VERSION, DCGM_FI_SYSTEM_DRIVER_VERSION) %s)",
		agg, series(modern, scale), series(legacy, ""))
	return metricQuery{name, expr, max}
}

var queries = []metricQuery{
	dcgmQuery("gpu_util_mean_percent", "avg", "DCGM_FI_DEV_GPU_UTIL_RATIO", " * 100", "DCGM_FI_DEV_GPU_UTIL", 100),
	dcgmQuery("gpu_util_max_percent", "max", "DCGM_FI_DEV_GPU_UTIL_RATIO", " * 100", "DCGM_FI_DEV_GPU_UTIL", 100),
	dcgmQuery("memory_used_mean_mib", "avg", "DCGM_FI_DEV_FB_USED_BYTES", " / 1048576", "DCGM_FI_DEV_FB_USED", 2e6),
	dcgmQuery("power_mean_watts", "avg", "DCGM_FI_DEV_BOARD_POWER_WATTS", "", "DCGM_FI_DEV_POWER_USAGE", 1e5),
	dcgmQuery("temperature_max_celsius", "max", "DCGM_FI_DEV_GPU_TEMP_CELSIUS", "", "DCGM_FI_DEV_GPU_TEMP", 150),
}
