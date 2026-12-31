package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrometheusErrorLogging(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	for _, tc := range []struct {
		reason string
		err    error
		status int
		body   string
	}{
		{"dns_failure", &net.DNSError{Name: "private-host", Err: "private-query"}, 0, ""},
		{"connection_failure", errors.New("private-credential"), 0, ""},
		{"timeout", context.DeadlineExceeded, 0, ""},
		{"http_error status=403", nil, 403, "private-credential"},
		{"invalid_response", nil, 200, "private-response"},
		{"invalid_response", nil, 200, `{"status":"success","data":{"resultType":"vector","result":null}}`},
		{"partial_response", nil, 200, `{"status":"success","warnings":["private-label"],"data":{"resultType":"vector","result":[]}}`},
	} {
		logs.Reset()
		c := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		_, err := query(t.Context(), c, "https://private-host/private-path", `private-query{pod="private-label"}`, time.Now())
		if err == nil || !strings.Contains(logs.String(), "Prometheus query failed") || !strings.Contains(logs.String(), "reason="+tc.reason) {
			t.Errorf("expected %s, got %q", tc.reason, logs.String())
		}
		if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), "https://") {
			t.Error("sensitive data in Prometheus logs")
		}
	}
}

func TestEndpointValidation(t *testing.T) {
	for _, s := range []string{"http://example.com", "https://u:p@example.com", "https://example.com?key=secret", "https://example.com#fragment", "file:///tmp/x", ""} {
		if _, e := endpoint(s, true); e == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, e := endpoint("https://example.com/ingest", true); e != nil {
		t.Fatal(e)
	}
}
func TestSecretRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	for _, k := range []string{"first", "second"} {
		if e := os.WriteFile(p, []byte(k), 0600); e != nil {
			t.Fatal(e)
		}
		v, e := readKey(p)
		if e != nil || v != k {
			t.Fatal("key read failed")
		}
	}
	for _, k := range []string{"", "bad\nkey", strings.Repeat("x", 4097)} {
		if e := os.WriteFile(p, []byte(k), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := readKey(p); e == nil {
			t.Fatal("invalid key accepted")
		}
	}
}
func TestAllowlist(t *testing.T) {
	if m := modelName("NVIDIA H100 80GB HBM3"); m != "H100" {
		t.Fatal(m)
	}
	if m := modelName("sensitive-pod-name"); m != "unknown" {
		t.Fatal(m)
	}
	if r := resourceName("nvidia_com_mig_1g_5gb"); r != "nvidia.com/mig-1g.5gb" {
		t.Fatal(r)
	}
	if r := resourceName("nvidia_com_gpu_shared"); r != "nvidia.com/gpu.shared" {
		t.Fatal(r)
	}
	if resourceName("nvidia_com_mig_secret") != "" {
		t.Fatal("unexpected resource accepted")
	}
}
func TestCollectionPrivacy(t *testing.T) {
	end := time.Unix(1800, 0).UTC()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("key sent to Prometheus")
		}
		if r.URL.Path != "/api/v1/query" {
			t.Error("wrong endpoint")
		}
		q := r.URL.Query().Get("query")
		labels := map[string]string{"modelName": "NVIDIA H100", "pod": "private-pod", "UUID": "private-uuid", "namespace": "private-ns"}
		value := "42"
		if strings.Contains(q, "kube_") {
			labels["resource"] = "nvidia_com_gpu"
			value = "2"
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": []any{map[string]any{"metric": labels, "value": []any{end.Unix(), value}}}}})
	}))
	defer s.Close()
	b, e := collect(context.Background(), newClient(), s.URL, end)
	if e != nil {
		t.Fatal(e)
	}
	if b.TelemetryIncomplete || b.Coverage["H100"].Observed != 1 || len(b.Metrics) != len(queries) || b.Allocatable["nvidia.com/gpu"] != 2 || b.Requested["nvidia.com/gpu"] != 2 {
		t.Fatalf("unexpected batch %+v", b)
	}
	data, _ := json.Marshal(b)
	if strings.Contains(string(data), "private-") {
		t.Fatal("metadata leakage")
	}
}
func TestMissingAndStale(t *testing.T) {
	end := time.Unix(1800, 0).UTC()
	for _, payload := range []string{
		`{"status":"success","data":{"resultType":"vector","result":[]}}`,
		`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"modelName":"H100","UUID":"a"},"value":[100,"42"]}]}}`,
		`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"modelName":"H100","UUID":"a"},"value":[1800,"NaN"]}]}}`,
		`{"status":"success","warnings":["partial"],"data":{"resultType":"vector","result":[{"metric":{"modelName":"H100","UUID":"a"},"value":[1800,"0"]}]}}`,
		`{"status":"success","isPartial":true,"data":{"resultType":"vector","result":[{"metric":{"modelName":"H100","UUID":"a"},"value":[1800,"0"]}]}}`,
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(payload)) }))
		b, e := collect(context.Background(), newClient(), s.URL, end)
		s.Close()
		if e != nil || !b.TelemetryIncomplete || len(b.Metrics) != 0 || len(b.Errors) != len(queries)+2 || b.Allocatable != nil {
			t.Fatal("missing data reported as available")
		}
	}
}
func TestOversize(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("x", responseLimit+1))) }))
	defer s.Close()
	if _, e := query(context.Background(), newClient(), s.URL, "q", time.Now()); e == nil {
		t.Fatal("accepted oversized response")
	}
}
func TestAuthAndNoRetry401(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing auth")
		}
		w.WriteHeader(401)
	}))
	defer s.Close()
	if e := send(context.Background(), s.Client(), s.URL, "test", batch{}); e == nil || calls.Load() != 1 {
		t.Fatal("expected one unauthorized request")
	}
}
func TestNoRedirect(t *testing.T) {
	var calls atomic.Int32
	dest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer dest.Close()
	src := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	c := src.Client()
	c.CheckRedirect = client.CheckRedirect
	if e := send(context.Background(), c, src.URL, "test", batch{}); e == nil || calls.Load() != 0 {
		t.Fatal("redirect followed")
	}
}
func TestUntrustedTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS request accepted") }))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if e := send(ctx, newClient(), s.URL, "test", batch{}); e == nil {
		t.Fatal("untrusted TLS accepted")
	}
}
func TestSuccessfulDelivery(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing auth")
		}
		var p batch
		if json.NewDecoder(r.Body).Decode(&p) != nil || p.ID != "batch-1" {
			t.Error("bad payload")
		}
		w.WriteHeader(204)
	}))
	defer s.Close()
	if e := send(context.Background(), s.Client(), s.URL, "test", batch{ID: "batch-1"}); e != nil {
		t.Fatal(e)
	}
}

func TestRetryKeepsBatchIdentity(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p batch
		if json.NewDecoder(r.Body).Decode(&p) != nil || p.ID != "retry-id" {
			t.Error("batch identity changed")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer s.Close()
	if e := send(context.Background(), s.Client(), s.URL, "test", batch{ID: "retry-id"}); e != nil || calls.Load() != 2 {
		t.Fatal("retry failed", e)
	}
}
