package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/api"
	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

func demoData(t *testing.T) *Data {
	t.Helper()
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	series, incidents := tuner.DemoData(end, time.Minute)
	cmp, err := tuner.ParseComparison(tuner.DemoQuery)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := tuner.Sweep(series, tuner.Options{
		AlertName: "HighCPU", Cmp: cmp, Thresholds: tuner.AutoThresholds(series, cmp),
		Fors:  []time.Duration{0, time.Minute, 5 * time.Minute, 10 * time.Minute},
		Step:  time.Minute,
		Start: time.UnixMilli(series[0].T[0]), End: time.UnixMilli(series[0].T[len(series[0].T)-1]),
		Incidents: incidents, Lead: 15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Data{Report: rep, Series: series}
}

func get(t *testing.T, h http.Handler, url string, v any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	if v != nil {
		if rec.Code != 200 {
			t.Fatalf("%s: HTTP %d %s", url, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
			t.Fatalf("%s: %v", url, err)
		}
	}
	return rec
}

// The page must work offline: no scripts, styles, fonts or images from the network.
func TestPageIsSelfContained(t *testing.T) {
	// Links the visitor can click are fine; resources the page loads are not.
	for _, re := range []string{
		`(?i)<(script|img|iframe|link|source|video|audio|embed|object)\b[^>]*\b(src|href|data)\s*=\s*["']?(https?:)?//`,
		`(?i)url\(\s*["']?(https?:)?//`,
		`(?i)fetch\(\s*["'](https?:)?//`,
	} {
		if m := regexp.MustCompile(re).FindString(string(Page)); m != "" {
			t.Fatalf("page loads from the network: %s", m)
		}
	}
	if strings.Contains(string(Page), "@import") {
		t.Fatal("page imports external CSS")
	}
	rec := get(t, Handler(demoData(t)), "/", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("page: %d, CSP %q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
}

// Inspecting any setting from the grid must agree with the grid itself.
func TestInspectMatchesReport(t *testing.T) {
	d := demoData(t)
	h := Handler(d)
	var rep api.ReportJSON
	get(t, h, "/api/report", &rep)
	if rep.Today < 0 || rep.Suggested < 0 || len(rep.Incidents) != 5 || len(rep.Results) == 0 {
		t.Fatalf("report: today=%d suggested=%d incidents=%d results=%d", rep.Today, rep.Suggested, len(rep.Incidents), len(rep.Results))
	}
	for _, r := range rep.Results {
		var in api.InspectJSON
		get(t, h, "/api/inspect?threshold="+strconv.FormatFloat(r.Threshold, 'f', -1, 64)+"&for="+r.For, &in)
		if in.Result.Alerts != r.Alerts || in.Result.Caught != r.Caught || in.Result.FalseAlarms != r.FalseAlarms {
			t.Fatalf("%v for %s: grid %+v vs inspect %+v", r.Threshold, r.For, r, in.Result)
		}
		if len(in.Alerts) != r.Alerts {
			t.Fatalf("%v for %s: %d alerts listed, %d counted", r.Threshold, r.For, len(in.Alerts), r.Alerts)
		}
		caught, fa := 0, 0
		for _, ii := range in.Incidents {
			if ii.Caught != nil && *ii.Caught {
				caught++
			}
		}
		for _, a := range in.Alerts {
			if a.FalseAlarm {
				fa++
			}
		}
		if caught != r.Caught || fa != r.FalseAlarms {
			t.Fatalf("%v for %s: per-item caught=%d fa=%d vs %d/%d", r.Threshold, r.For, caught, fa, r.Caught, r.FalseAlarms)
		}
	}
}

func TestInspectAnySetting(t *testing.T) {
	h := Handler(demoData(t))
	var in api.InspectJSON
	get(t, h, "/api/inspect?threshold=86.5&for=7m", &in)
	if in.Result.Threshold != 86.5 || in.Result.ForMs != (7*time.Minute).Milliseconds() {
		t.Fatalf("got %+v", in.Result)
	}
	if rec := get(t, h, "/api/inspect?threshold=abc&for=5m", nil); rec.Code != 400 {
		t.Fatalf("bad threshold: HTTP %d", rec.Code)
	}
	if rec := get(t, h, "/api/inspect?threshold=80&for=soon", nil); rec.Code != 400 {
		t.Fatalf("bad for: HTTP %d", rec.Code)
	}
}

func TestSeriesOverviewAndZoom(t *testing.T) {
	d := demoData(t)
	h := Handler(d)
	var all api.SeriesJSON
	get(t, h, "/api/series", &all)
	if len(all.Series) != 3 || all.Envelope {
		t.Fatalf("overview: %d series, envelope=%v", len(all.Series), all.Envelope)
	}
	if n := len(all.Series[0].T); n > 1600 {
		t.Fatalf("overview not downsampled: %d points", n)
	}
	// zooming into one hour returns full one-minute resolution
	from := d.Series[0].T[1000]
	to := from + time.Hour.Milliseconds()
	var zoom api.SeriesJSON
	get(t, h, "/api/series?from="+itoa(from)+"&to="+itoa(to), &zoom)
	if n := len(zoom.Series[0].T); n < 55 || n > 61 {
		t.Fatalf("zoom: want ~61 points at 1m, got %d", n)
	}
	// downsampling keeps peaks: the overview max equals the raw max
	rawMax, viewMax := 0.0, 0.0
	for _, v := range d.Series[0].V {
		rawMax = max(rawMax, v)
	}
	for _, v := range all.Series[0].V {
		viewMax = max(viewMax, v)
	}
	if rawMax != viewMax {
		t.Fatalf("downsampling lost the peak: raw %v, view %v", rawMax, viewMax)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
