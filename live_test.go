//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLivePrometheus(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprint(w, `DCGM_FI_DEV_GPU_UTIL_RATIO{UUID="anon1",modelName="NVIDIA H100"} 0.96
DCGM_FI_DEV_GPU_UTIL_RATIO{UUID="anon1",modelName="NVIDIA H100",exporter="duplicate"} 0.96
DCGM_FI_DEV_GPU_UTIL{UUID="anon1",modelName="NVIDIA H100",exporter="legacy"} 6
DCGM_FI_DEV_GPU_UTIL{UUID="anon3",modelName="H100"} 40
DCGM_FI_DEV_FB_USED_BYTES{UUID="anon1",modelName="NVIDIA H100"} 1073741824
DCGM_FI_DEV_BOARD_POWER_WATTS{UUID="anon1",modelName="NVIDIA H100"} 275
DCGM_FI_DEV_GPU_TEMP_CELSIUS{UUID="anon1",modelName="NVIDIA H100"} 70
DCGM_FI_DEV_GPU_UTIL{UUID="anon2",modelName="NVIDIA A100"} 0
kube_pod_container_resource_requests{node="n",pod="p",container="c",uid="u",namespace="test",resource="nvidia_com_gpu"} 1
kube_pod_status_phase{pod="p",uid="u",namespace="test",phase="Running"} 1
kube_node_status_allocatable{node="n",resource="nvidia_com_gpu"} 3
`)
	}))
	defer fixture.Close()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := l.Addr().String()
	l.Close()
	p := t.TempDir()
	yaml := "global:\n  scrape_interval: 1s\n  scrape_timeout: 900ms\nscrape_configs:\n- job_name: test\n  static_configs:\n  - targets: ['" + strings.TrimPrefix(fixture.URL, "http://") + "']\n"
	if err := os.WriteFile(p+"/p.yml", []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	proc := exec.CommandContext(ctx, "prometheus", "--web.listen-address="+addr, "--config.file="+p+"/p.yml", "--storage.tsdb.path="+p+"/tsdb")
	proc.Stderr = os.Stderr
	if e := proc.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { cancel(); proc.Wait() }()
	for i := 0; i < 20; i++ {
		time.Sleep(time.Second)
		b, err := collect(ctx, newClient(), "http://"+addr, time.Now().UTC().Truncate(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if len(b.Metrics) == 0 {
			continue
		}
		buf, _ := json.Marshal(b)
		t.Log(string(buf))
		want := []summary{
			{"H100", "gpu_util_mean_percent", 68},
			{"H100", "gpu_util_max_percent", 96},
			{"H100", "memory_used_mean_mib", 1024},
			{"H100", "power_mean_watts", 275},
			{"H100", "temperature_max_celsius", 70},
			{"A100", "gpu_util_mean_percent", 0},
			{"A100", "gpu_util_max_percent", 0},
		}
		for _, m := range want {
			if !slices.Contains(b.Metrics, m) {
				t.Errorf("missing summary %+v", m)
			}
		}
		h := b.Coverage["H100"]
		if len(b.Metrics) != len(want) || !b.TelemetryIncomplete || h.Observed != 2 ||
			h.Reporting["gpu_util_mean_percent"] != 2 || h.Reporting["memory_used_mean_mib"] != 1 ||
			b.Allocatable["nvidia.com/gpu"] != 3 || b.Requested["nvidia.com/gpu"] != 1 ||
			!slices.Equal(b.Errors, []string{"memory_used_mean_mib", "power_mean_watts", "temperature_max_celsius"}) ||
			strings.Contains(string(buf), "anon") {
			t.Fatal("live result mismatch")
		}
		return
	}
	t.Fatal("Prometheus did not produce a sample")
}
