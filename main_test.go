package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

// fakeProm serves query_range from the demo dataset and enforces
// Prometheus' 11,000 points-per-series limit, so chunking is exercised.
func fakeProm(t *testing.T, series []tuner.Series, calls *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		if r.URL.Path != "/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"status":"error","errorType":"unauthorized","error":"missing token"}`)
			return
		}
		start, _ := strconv.ParseFloat(r.Form.Get("start"), 64)
		end, _ := strconv.ParseFloat(r.Form.Get("end"), 64)
		step, _ := strconv.ParseFloat(r.Form.Get("step"), 64)
		if (end-start)/step+1 > 11000 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":"error","errorType":"bad_data","error":"exceeded maximum resolution of 11,000 points per timeseries"}`)
			return
		}
		type res struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		}
		var out []res
		for _, s := range series {
			rr := res{Metric: s.Labels}
			for i, ts := range s.T {
				sec := float64(ts) / 1000
				if sec >= start && sec <= end {
					rr.Values = append(rr.Values, [2]any{sec, strconv.FormatFloat(s.V[i], 'f', -1, 64)})
				}
			}
			if len(rr.Values) > 0 {
				out = append(out, rr)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": "matrix", "result": out},
		})
	}))
}

func TestSweepEndToEnd(t *testing.T) {
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	series, incidents := tuner.DemoData(end, time.Minute)
	var calls int32
	srv := fakeProm(t, series, &calls)
	defer srv.Close()

	dir := t.TempDir()
	rules := filepath.Join(dir, "rules.yml")
	os.WriteFile(rules, []byte("groups:\n- name: n\n  rules:\n  - alert: HighCPU\n    expr: "+strings.ReplaceAll(tuner.DemoQuery, "\n", " ")+"\n"), 0o644)
	var csv strings.Builder
	csv.WriteString("start,end,name\n")
	for _, inc := range incidents {
		fmt.Fprintf(&csv, "%s,%s,%s\n", inc.Start.Format(time.RFC3339), inc.End.Format(time.RFC3339), inc.Name)
	}
	incFile := filepath.Join(dir, "incidents.csv")
	os.WriteFile(incFile, []byte(csv.String()), 0o644)

	var stdout, stderr strings.Builder
	err := runBacktest([]string{
		"--prometheus-url", srv.URL, "--rules", rules, "--alert", "HighCPU",
		"--incidents", incFile, "--end", end.Format(time.RFC3339), "--range", "30d",
		"--header", "Authorization: Bearer s3cret", "--format", "json",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if calls < 5 {
		t.Fatalf("expected chunked queries, got %d calls", calls)
	}
	var out struct {
		Series    int `json:"series"`
		Suggested struct {
			Caught int    `json:"incidents_caught"`
			For    string `json:"for"`
		} `json:"suggested"`
		Today struct {
			Alerts int `json:"alerts"`
		} `json:"today"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
		t.Fatalf("%v\n%s", err, stdout.String())
	}
	if out.Series != 3 || out.Suggested.Caught != len(incidents) || out.Suggested.For == "0s" || out.Today.Alerts < 100 {
		t.Fatalf("unexpected result: %+v", out)
	}

	// auth errors surface Prometheus' message
	err = runBacktest([]string{"--prometheus-url", srv.URL, "--expr", "x > 1"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "missing token") {
		t.Fatalf("expected auth error, got %v", err)
	}
}

func TestDemoRuns(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := runDemo(nil, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Suggested") || !strings.Contains(stdout.String(), "no incident missed") {
		t.Fatalf("demo output:\n%s", stdout.String())
	}
}

func TestDemoSLORuns(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := runDemo([]string{"--scenario", "slo"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "> 14.4") || !strings.Contains(stdout.String(), "Suggested") {
		t.Fatalf("slo demo output:\n%s", stdout.String())
	}
	if err := runDemo([]string{"--scenario", "nope"}, &stdout, &stderr); err == nil {
		t.Fatal("expected error for unknown scenario")
	}
}

func TestNoDataHintForRatios(t *testing.T) {
	if m := noDataMessage(`sum(rate(errors[5m])) / sum(rate(total[5m]))`); !strings.Contains(m, "or vector(0)") {
		t.Fatalf("ratio query should get the vector(0) hint: %s", m)
	}
	if m := noDataMessage(`node_load1`); strings.Contains(m, "hint") {
		t.Fatalf("plain query should not get the hint: %s", m)
	}
}

func TestHelpIsShortAndAdvancedIsComplete(t *testing.T) {
	var out, errb strings.Builder
	_ = runBacktest([]string{"-h"}, &out, &errb)
	if strings.Contains(errb.String(), "--for-values") || !strings.Contains(errb.String(), "--incidents") {
		t.Fatalf("short help:\n%s", errb.String())
	}
	errb.Reset()
	_ = runBacktest([]string{"--help-advanced"}, &out, &errb)
	if !strings.Contains(errb.String(), "--for-values") || !strings.Contains(errb.String(), "--header") {
		t.Fatalf("advanced help:\n%s", errb.String())
	}
}
