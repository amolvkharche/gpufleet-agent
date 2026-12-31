package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const agentVersion = "0.2.4"
const window = 5 * time.Minute
const responseLimit = 2 << 20
const keyPath = "/var/run/gpufleet/credentials/access-key"

type summary struct {
	Model  string  `json:"model"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}
type batch struct {
	Schema              string                   `json:"schema_version"`
	ID                  string                   `json:"batch_id"`
	Start               time.Time                `json:"window_start"`
	End                 time.Time                `json:"window_end"`
	Metrics             []summary                `json:"metrics"`
	Coverage            map[string]modelCoverage `json:"telemetry_coverage"`
	TelemetryIncomplete bool                     `json:"telemetry_incomplete"`
	Requested           map[string]int64         `json:"scheduled_container_gpu_requests,omitempty"`
	Allocatable         map[string]int64         `json:"allocatable_logical_resources,omitempty"`
	Errors              []string                 `json:"unavailable_sources,omitempty"`
}
type row struct {
	Metric map[string]string
	Value  []json.RawMessage
}
type queryResponse struct {
	Status    string
	Warnings  []string
	IsPartial bool `json:"isPartial"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []row
	}
}

func newClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			MaxIdleConns:    4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second,
			MaxConnsPerHost:        2,
			MaxResponseHeaderBytes: 32 << 10,
			// Do not inherit proxy settings or forward credentials through redirects.
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var client = newClient()

func endpoint(raw string, secure bool) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && (secure || u.Scheme != "http")) {
		return nil, errors.New("invalid endpoint configuration")
	}
	return u, nil
}

// Secrets are read from the projected volume each batch, allowing rotation.
func readKey(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", errors.New("access key unavailable")
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(data) > 4096 {
		return "", errors.New("invalid access key")
	}
	key := strings.TrimSpace(string(data))
	if len(key) == 0 {
		return "", errors.New("invalid access key")
	}
	for _, c := range key {
		if c < 33 || c > 126 {
			return "", errors.New("invalid access key")
		}
	}
	return key, nil
}

// Transport errors can include the full URL and query. Only emit fixed
// categories and numeric HTTP status codes, never the underlying error.
func prometheusFailure(reason string) error {
	slog.Warn("Prometheus query failed", "reason", reason)
	return errors.New(reason)
}

func prometheusIOFailure(err error) error {
	var dns *net.DNSError
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		return prometheusFailure("timeout")
	case errors.As(err, &dns):
		return prometheusFailure("dns_failure")
	default:
		return prometheusFailure("connection_failure")
	}
}

func query(ctx context.Context, c *http.Client, base, q string, end time.Time) ([]row, error) {
	u, e := endpoint(base, false)
	if e != nil {
		return nil, e
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/query"
	u.RawPath = ""
	u.RawQuery = url.Values{"query": {q}, "time": {strconv.FormatInt(end.Unix(), 10)}}.Encode()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, errors.New("query request failed")
	}
	r, e := c.Do(req)
	if e != nil {
		return nil, prometheusIOFailure(e)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		slog.Warn("Prometheus query failed", "reason", "http_error", "status", r.StatusCode)
		return nil, fmt.Errorf("metrics HTTP %d", r.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(r.Body, responseLimit+1))
	if e != nil {
		return nil, prometheusIOFailure(e)
	}
	if len(data) > responseLimit {
		return nil, prometheusFailure("invalid_response")
	}
	var result queryResponse
	if json.Unmarshal(data, &result) != nil || result.Status != "success" || result.Data.ResultType != "vector" || result.Data.Result == nil || len(result.Data.Result) > 2048 {
		return nil, prometheusFailure("invalid_response")
	}
	// A successful HTTP response can still omit entire targets. Never log
	// server warnings, which can contain arbitrary labels or query details.
	if result.IsPartial || len(result.Warnings) > 0 {
		return nil, prometheusFailure("partial_response")
	}
	return result.Data.Result, nil
}

func number(r row, end time.Time) (float64, bool) {
	if len(r.Value) != 2 {
		return 0, false
	}
	var timestamp *float64
	var value string
	if json.Unmarshal(r.Value[0], &timestamp) != nil || json.Unmarshal(r.Value[1], &value) != nil {
		return 0, false
	}
	// Instant query results should have the requested evaluation timestamp.
	if timestamp == nil || math.Abs(*timestamp-float64(end.Unix())) > 1 {
		return 0, false
	}
	v, e := strconv.ParseFloat(value, 64)
	return v, e == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// Map only recognized model labels to a fixed vocabulary; never export arbitrary label strings.
var modelPattern = regexp.MustCompile(`(?i)^(?:(?:NVIDIA|Tesla|GRID)[ -]+)?(A100|A30|A10G|A10|A40|H100|H200|H800|B100|B200|B300|L40S|L40|L4|T4|V100|RTX PRO 6000|RTX 4090|RTX 5090)(?:[ -](?:SXM[23456]?|PCI[Ee]|HBM3[Ee]?|NVL|[0-9]{2,3}GB|Blackwell|Server Edition))*$`)

func modelName(raw string) string {
	m := modelPattern.FindStringSubmatch(strings.ReplaceAll(strings.TrimSpace(raw), "_", " "))
	if len(m) == 0 {
		return "unknown"
	}
	return strings.ToUpper(m[1])
}

var migPattern = regexp.MustCompile(`^nvidia_com_mig_([1-9][0-9]?)g_([1-9][0-9]{0,2})gb(_(?:me|gfx))?(_shared)?$`)

func resourceName(s string) string {
	switch s {
	case "nvidia_com_gpu", "nvidia.com/gpu":
		return "nvidia.com/gpu"
	case "nvidia_com_gpu_shared", "nvidia.com/gpu.shared":
		return "nvidia.com/gpu.shared"
	}
	// kube-state-metrics normalizes extended-resource labels.
	m := migPattern.FindStringSubmatch(s)
	if len(m) == 0 {
		return ""
	}
	suffix := strings.ReplaceAll(m[3], "_", "+")
	if m[4] != "" {
		suffix += ".shared"
	}
	return "nvidia.com/mig-" + m[1] + "g." + m[2] + "gb" + suffix
}

const gpuSelector = `resource=~"nvidia_com_(gpu(_shared)?|mig_.*)"`
const allocExpr = `sum by(resource)(max by(node,resource)(kube_node_status_allocatable{` + gpuSelector + `} and (timestamp(kube_node_status_allocatable{` + gpuSelector + `}) > time()-120)))`
const activePods = `(max by(namespace,pod,uid)(kube_pod_status_phase{phase=~"Pending|Running|Unknown"} and (timestamp(kube_pod_status_phase{phase=~"Pending|Running|Unknown"}) > time()-120)) == 1)`
const requestExpr = `sum by(resource)(max by(namespace,pod,uid,container,node,resource)(kube_pod_container_resource_requests{` + gpuSelector + `,node!=""} and (timestamp(kube_pod_container_resource_requests{` + gpuSelector + `,node!=""}) > time()-120)) and on(namespace,pod,uid) ` + activePods + `)`

// Prove the request metric and phase join work on other scheduled containers.
// Any visible GPU request excluded by freshness or the join makes zero unsafe.
const otherRequests = `kube_pod_container_resource_requests{resource=~"cpu|memory",node!="",namespace!="",pod!="",uid!="",container!=""}`
const requestCoverageExpr = `count((` + otherRequests + ` >= 0 < +Inf) and (timestamp(` + otherRequests + `) > time()-120) and on(namespace,pod,uid) ` + activePods + `) unless on() kube_pod_container_resource_requests{` + gpuSelector + `}`

var errNoSamples = errors.New("no resource samples")

func inventory(ctx context.Context, c *http.Client, p, expr string, end time.Time) (map[string]int64, error) {
	rows, e := query(ctx, c, p, expr, end)
	if e != nil {
		return nil, e
	}
	out := map[string]int64{}
	for _, r := range rows {
		name := resourceName(r.Metric["resource"])
		v, ok := number(r, end)
		if name == "" || !ok || v > 1e9 || math.Trunc(v) != v {
			return nil, prometheusFailure("invalid_response")
		}
		if _, exists := out[name]; exists {
			return nil, prometheusFailure("invalid_response")
		}
		out[name] = int64(v)
	}
	if len(out) == 0 {
		return nil, errNoSamples
	}
	return out, nil
}

func scheduledRequests(ctx context.Context, c *http.Client, p string, end time.Time, allocatable map[string]int64) (map[string]int64, error) {
	requests, err := inventory(ctx, c, p, requestExpr, end)
	if err != errNoSamples || len(allocatable) == 0 {
		return requests, err
	}
	rows, err := query(ctx, c, p, requestCoverageExpr, end)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errNoSamples
	}
	count, ok := number(rows[0], end)
	if len(rows) != 1 || rows[0].Metric == nil || len(rows[0].Metric) != 0 || !ok || count <= 0 || math.Trunc(count) != count {
		return nil, prometheusFailure("invalid_response")
	}
	requests = make(map[string]int64, len(allocatable))
	for resource := range allocatable {
		requests[resource] = 0
	}
	return requests, nil
}

func collect(ctx context.Context, c *http.Client, p string, end time.Time) (batch, error) {
	id := make([]byte, 16)
	if _, e := rand.Read(id); e != nil {
		return batch{}, e
	}
	b := batch{Schema: "1", ID: hex.EncodeToString(id), Start: end.Add(-window), End: end, Metrics: []summary{}}
	collectDCGM(ctx, c, p, end, &b)
	var e error
	b.Allocatable, e = inventory(ctx, c, p, allocExpr, end)
	if e != nil {
		b.Errors = append(b.Errors, "allocatable_logical_resources")
	}
	b.Requested, e = scheduledRequests(ctx, c, p, end, b.Allocatable)
	if e != nil {
		b.Errors = append(b.Errors, "scheduled_container_gpu_requests")
	}
	return b, nil
}

func send(ctx context.Context, c *http.Client, raw, key string, b batch) error {
	u, e := endpoint(raw, true)
	if e != nil {
		return e
	}
	data, e := json.Marshal(b)
	if e != nil {
		return errors.New("payload encoding failed")
	}
	for i := 0; i < 3; i++ {
		req, e := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(data))
		if e != nil {
			return errors.New("delivery request failed")
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		r, e := c.Do(req)
		if e == nil {
			r.Body.Close()
			if r.StatusCode >= 200 && r.StatusCode < 300 {
				return nil
			}
			if r.StatusCode < 500 && r.StatusCode != 429 {
				return fmt.Errorf("delivery HTTP %d", r.StatusCode)
			}
		}
		if i < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<i) * time.Second):
			}
		}
	}
	return errors.New("delivery failed")
}

func printSummaries(ctx context.Context, c *http.Client, p string, stdout io.Writer) {
	ticker := time.NewTicker(window)
	defer ticker.Stop()
	end := time.Now()
	for ctx.Err() == nil {
		// Match the whole-second evaluation time sent to Prometheus.
		b, err := collect(ctx, c, p, end.UTC().Truncate(time.Second))
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("collection failed")
		} else if json.NewEncoder(stdout).Encode(b) != nil {
			slog.Warn("summary output failed")
		}
		select {
		case <-ctx.Done():
			return
		case end = <-ticker.C:
		}
	}
}

func run(ctx context.Context, c *http.Client, stdout io.Writer, keyFile string) error {
	p := os.Getenv("PROMETHEUS_URL")
	if _, e := endpoint(p, false); e != nil {
		return errors.New("invalid Prometheus configuration")
	}
	if raw, ok := os.LookupEnv("DRY_RUN"); ok {
		dryRun, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("invalid DRY_RUN configuration")
		}
		if dryRun {
			slog.Info("agent started in dry-run mode", "version", agentVersion)
			printSummaries(ctx, c, p, stdout)
			return nil
		}
	}
	backend := os.Getenv("BACKEND_ENDPOINT")
	if _, e := endpoint(backend, true); e != nil {
		return errors.New("invalid backend configuration")
	}
	slog.Info("agent started", "version", agentVersion)
	for {
		// Take a completed window after each boundary. Skip missed windows instead of accumulating data.
		end := time.Now().UTC().Truncate(window).Add(window)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Until(end)):
		}
		key, e := readKey(keyFile)
		if e != nil {
			slog.Warn("access key unavailable or invalid")
			continue
		}
		b, e := collect(ctx, c, p, end)
		if e != nil {
			slog.Warn("collection failed")
			continue
		}
		if e = send(ctx, c, backend, key, b); e != nil {
			slog.Warn("summary delivery failed", "status", e.Error())
		} else {
			slog.Info("summary delivered", "batch_id", b.ID)
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := run(ctx, client, os.Stdout, keyPath); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}
