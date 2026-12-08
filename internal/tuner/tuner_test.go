package tuner

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseComparison(t *testing.T) {
	cases := []struct {
		expr, query, op string
		thr             float64
		wantErr         bool
	}{
		{expr: `node_load1 > 4`, query: "node_load1", op: ">", thr: 4},
		{expr: `rate(errors_total{job="api", code=~"5.."}[5m]) >= 0.05`, query: `rate(errors_total{job="api", code=~"5.."}[5m])`, op: ">=", thr: 0.05},
		{expr: `0.9 < avg by (x) (up{a!="b"})`, query: `avg by (x) (up{a!="b"})`, op: ">", thr: 0.9},
		{expr: "sum(rate(x[5m]))\n  /\nsum(rate(y[5m])) > 1e-3", query: "sum(rate(x[5m]))\n  /\nsum(rate(y[5m]))", op: ">", thr: 0.001},
		{expr: `up == 0`, query: "up", op: "==", thr: 0},
		{expr: `label_replace(m, "a", "$1", "b", "(>.*)") < 10`, query: `label_replace(m, "a", "$1", "b", "(>.*)")`, op: "<", thr: 10},
		{expr: `a > 1 and b > 2`, wantErr: true},
		{expr: `a > b`, wantErr: true},
		{expr: `rate(x[5m])`, wantErr: true},
		{expr: `a > bool 1`, wantErr: true},
		{expr: `(a > 1`, wantErr: true},
	}
	for _, c := range cases {
		got, err := ParseComparison(c.expr)
		if c.wantErr {
			if err == nil {
				t.Errorf("%q: expected error, got %+v", c.expr, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", c.expr, err)
			continue
		}
		if got.Query != c.query || got.Op != c.op || got.Threshold != c.thr {
			t.Errorf("%q: got %+v", c.expr, got)
		}
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0": 0, "0s": 0, "30s": 30 * time.Second, "5m": 5 * time.Minute,
		"1h30m": 90 * time.Minute, "7d": 7 * 24 * time.Hour, "2w": 14 * 24 * time.Hour,
	} {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "5", "m5", "1.5h"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

const rulesYAML = `groups:
  - name: node
    interval: 1m
    rules:
      - record: instance:cpu:ratio
        expr: avg(rate(x[5m]))
      - alert: HighCPU
        expr: |
          100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m])))
            > 85
        for: 10m
        labels:
          severity: page
      - alert: "InstanceDown"
        expr: 'up{job="node"} == 0'   # simple
        for: 5m
      - labels:
          severity: ticket
        alert: DiskFilling
        expr: node_filesystem_avail_bytes
          / node_filesystem_size_bytes < 0.1
`

func TestFindAlert(t *testing.T) {
	r, err := FindAlert(rulesYAML, "HighCPU")
	if err != nil {
		t.Fatal(err)
	}
	if r.For != 10*time.Minute || !strings.Contains(r.Expr, "> 85") || !strings.HasPrefix(r.Expr, "100 *") {
		t.Fatalf("HighCPU: %+v", r)
	}
	r, err = FindAlert(rulesYAML, "InstanceDown")
	if err != nil {
		t.Fatal(err)
	}
	if r.Expr != `up{job="node"} == 0` || r.For != 5*time.Minute {
		t.Fatalf("InstanceDown: %+v", r)
	}
	r, err = FindAlert(rulesYAML, "DiskFilling")
	if err != nil {
		t.Fatal(err)
	}
	if r.Expr != "node_filesystem_avail_bytes / node_filesystem_size_bytes < 0.1" || r.For != 0 {
		t.Fatalf("DiskFilling: %+v", r)
	}
	if _, err := FindAlert(rulesYAML, "Nope"); err == nil {
		t.Fatal("expected not found")
	}
}

// series builds a 1m-step series from values; NaN-free, gaps via skip.
func mkSeries(vals []float64, skip map[int]bool) Series {
	s := Series{Labels: map[string]string{"instance": "a"}}
	for i, v := range vals {
		if skip[i] {
			continue
		}
		s.T = append(s.T, int64(i)*60_000)
		s.V = append(s.V, v)
	}
	return s
}

func TestSimulateForSemantics(t *testing.T) {
	cmp := Comparison{Query: "x", Op: ">", Threshold: 10}
	//          0  1   2   3   4   5  6   7   8   9  10
	vals := []float64{0, 20, 20, 20, 0, 20, 0, 20, 20, 20, 20}
	s := []Series{mkSeries(vals, nil)}

	if eps := Simulate(s, cmp, 10, 0, time.Minute); len(eps) != 3 {
		t.Fatalf("for=0: want 3 episodes, got %d", len(eps))
	}
	// for=2m: run 1..3 fires at 3; run 5..5 never; run 7..10 fires at 9.
	eps := Simulate(s, cmp, 10, 2*time.Minute, time.Minute)
	if len(eps) != 2 || eps[0].Start != 3*60_000 || eps[1].Start != 9*60_000 {
		t.Fatalf("for=2m: got %+v", eps)
	}
	if eps[0].End != 4*60_000 {
		t.Fatalf("resolve time: got %d", eps[0].End)
	}
	// for=90s rounds up to the next evaluation, like Prometheus.
	if eps := Simulate(s, cmp, 10, 90*time.Second, time.Minute); len(eps) != 2 || eps[0].Start != 3*60_000 {
		t.Fatalf("for=90s: got %+v", eps)
	}
	// a missing sample breaks the run (series absent => alert resolves)
	gappy := []Series{mkSeries([]float64{20, 20, 20, 20, 20}, map[int]bool{2: true})}
	if eps := Simulate(gappy, cmp, 10, time.Minute, time.Minute); len(eps) != 2 {
		t.Fatalf("gap: want 2 episodes, got %+v", eps)
	}
}

func TestSweepRecommendsWithIncidents(t *testing.T) {
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	series, incidents := DemoData(end, time.Minute)
	cmp, err := ParseComparison(DemoQuery)
	if err != nil {
		t.Fatal(err)
	}
	start := time.UnixMilli(series[0].T[0])
	stop := time.UnixMilli(series[0].T[len(series[0].T)-1])
	rep, err := Sweep(series, Options{
		Cmp: cmp, Thresholds: AutoThresholds(series, cmp),
		Fors: []time.Duration{0, time.Minute, 5 * time.Minute, 10 * time.Minute},
		Step: time.Minute, Start: start, End: stop, Incidents: incidents, Lead: 15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	cur, rec := rep.Results[rep.Current], rep.Results[rep.Recommended]
	if rec.Caught != len(incidents) {
		t.Fatalf("recommended should catch all %d incidents, got %d", len(incidents), rec.Caught)
	}
	if rec.Alerts*10 > cur.Alerts {
		t.Fatalf("recommended should be >90%% quieter: current %d, recommended %d", cur.Alerts, rec.Alerts)
	}
	if rec.For == 0 {
		t.Fatalf("expected a non-zero for to filter short spikes, got %+v", rec)
	}

	var b strings.Builder
	rep.WriteMarkdown(&b)
	if !strings.Contains(b.String(), "**Recommended**") {
		t.Fatal("markdown missing recommendation")
	}
	b.Reset()
	if err := rep.WriteJSON(&b); err != nil || !strings.Contains(b.String(), `"recommended": {`) {
		t.Fatalf("json: %v\n%s", err, b.String())
	}
}

func TestSweepBudgetMode(t *testing.T) {
	cmp := Comparison{Query: "x", Op: ">", Threshold: 10}
	vals := make([]float64, 7*24*60)
	for i := range vals {
		if i%600 < 3 { // a 3-minute blip every 10h
			vals[i] = 50
		}
	}
	s := []Series{mkSeries(vals, nil)}
	rep, err := Sweep(s, Options{
		Cmp: cmp, Fors: []time.Duration{0, 5 * time.Minute}, Step: time.Minute,
		Start: time.UnixMilli(0), End: time.UnixMilli(int64(len(vals)) * 60_000), MaxPerWeek: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Results[rep.Current].Alerts != 17 {
		t.Fatalf("current alerts: %d", rep.Results[rep.Current].Alerts)
	}
	if rec := rep.Results[rep.Recommended]; rec.For != 5*time.Minute || rec.Alerts != 0 {
		t.Fatalf("recommended: %+v", rec)
	}
}

func TestReadIncidents(t *testing.T) {
	in := "start,end,name\n# comment\n2026-11-03T14:05:00Z,2026-11-03T14:50:00Z,checkout outage\n2026-11-05T01:00:00Z,2026-11-05T02:00:00Z\n"
	incs, err := ReadIncidents(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(incs) != 2 || incs[0].Name != "checkout outage" || incs[1].End.Sub(incs[1].Start) != time.Hour {
		t.Fatalf("got %+v", incs)
	}
	if _, err := ReadIncidents(strings.NewReader("2026-11-03T14:05:00Z,yesterday\n")); err == nil {
		t.Fatal("expected error")
	}
}

func TestExampleRulesFile(t *testing.T) {
	b, err := os.ReadFile("../../examples/rules.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"HighCPU", "HighErrorRate"} {
		r, err := FindAlert(string(b), name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseComparison(r.Expr); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	f, err := os.Open("../../examples/incidents.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if incs, err := ReadIncidents(f); err != nil || len(incs) != 3 {
		t.Fatalf("incidents: %v %d", err, len(incs))
	}
}
