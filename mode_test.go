package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func metricsResponse(t *testing.T, r *http.Request) *http.Response {
	t.Helper()
	if r.Method != "GET" || r.URL.Host != "prometheus" || r.URL.Path != "/api/v1/query" || r.Header.Get("Authorization") != "" {
		t.Fatal("unexpected destination, method or credentials on metrics request")
	}
	timestamp := r.URL.Query().Get("time")
	body := fmt.Sprintf(`{"status":"success","data":{"resultType":"vector","result":[
		{"metric":{"modelName":"NVIDIA H100","UUID":"private-gpu","pod":"private-pod","namespace":"private-ns","resource":"nvidia_com_gpu"},"value":[%s,"2"]}]}}`, timestamp)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDryRun(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://prometheus")
	t.Setenv("DRY_RUN", "true")
	keyFile := filepath.Join(t.TempDir(), "key")
	for _, backend := range []string{"", "https://backend/ingest"} {
		t.Setenv("BACKEND_ENDPOINT", backend)
		if backend != "" {
			// Even leftover connected-mode settings must never cause a POST.
			if err := os.WriteFile(keyFile, []byte("private-key"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(37 * time.Second) // start away from a UTC window boundary
			start := time.Now().UTC()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute+time.Second)
			defer cancel()
			var stdout bytes.Buffer
			calls := 0
			c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return metricsResponse(t, r), nil
			})}
			if err := run(ctx, c, &stdout, keyFile); err != nil {
				t.Fatal(err)
			}
			if calls != 2*(len(queries)+2) || strings.Contains(stdout.String(), "private-") {
				t.Fatal("unexpected requests or sensitive output")
			}
			for _, end := range []time.Time{start, start.Add(5 * time.Minute)} {
				var b batch
				line, err := stdout.ReadBytes('\n')
				if err != nil || json.Unmarshal(line, &b) != nil || !b.End.Equal(end) || !b.Start.Equal(end.Add(-5*time.Minute)) {
					t.Fatal("expected one JSON line at startup and every five minutes")
				}
				if b.TelemetryIncomplete || len(b.Metrics) != len(queries) || b.Coverage["H100"].Observed != 1 ||
					b.Allocatable["nvidia.com/gpu"] != 2 || b.Requested["nvidia.com/gpu"] != 2 {
					t.Fatal("incomplete dry-run summary")
				}
			}
			if stdout.Len() != 0 {
				t.Fatal("unexpected extra output")
			}
		})
	}
}

func TestConnectedByDefault(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://prometheus")
	t.Setenv("BACKEND_ENDPOINT", "https://backend/ingest")
	t.Setenv("DRY_RUN", "")
	if err := os.Unsetenv("DRY_RUN"); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("private-key"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(37 * time.Second)
		end := time.Now().UTC().Truncate(5 * time.Minute).Add(5 * time.Minute)
		ctx, cancel := context.WithDeadline(t.Context(), end.Add(time.Second))
		defer cancel()
		var stdout bytes.Buffer
		posts := 0
		c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if !time.Now().Equal(end) {
				t.Fatal("connected mode must wait for the next UTC window")
			}
			if r.Method != "POST" {
				return metricsResponse(t, r), nil
			}
			posts++
			if r.URL.String() != "https://backend/ingest" || r.Header.Get("Authorization") != "Bearer private-key" {
				t.Fatal("unexpected delivery endpoint or authentication")
			}
			body, err := io.ReadAll(r.Body)
			r.Body.Close()
			var b batch
			if err != nil || bytes.Contains(body, []byte("private-")) || json.Unmarshal(body, &b) != nil ||
				!b.End.Equal(end) || len(b.Metrics) != len(queries) {
				t.Fatal("invalid or unsafe delivery")
			}
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		})}
		if err := run(ctx, c, &stdout, keyFile); err != nil || posts != 1 || stdout.Len() != 0 {
			t.Fatal("expected one connected delivery and no stdout")
		}
	})
}

func TestModeConfiguration(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct{ mode, prometheus, backend string }{
		{"true", "", ""},
		{"false", "http://prometheus", ""},
		{"false", "http://prometheus", "http://backend"},
		{"typo", "http://prometheus", "https://backend"},
	} {
		t.Setenv("DRY_RUN", tc.mode)
		t.Setenv("PROMETHEUS_URL", tc.prometheus)
		t.Setenv("BACKEND_ENDPOINT", tc.backend)
		if err := run(ctx, newClient(), io.Discard, ""); err == nil {
			t.Errorf("accepted invalid configuration %+v", tc)
		}
	}
}
