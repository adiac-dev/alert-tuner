package api

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

// The live demo builds its data with DemoReport; check both scenarios answer.
func TestDemoScenariosAnswer(t *testing.T) {
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, sc := range []string{"cpu", "slo"} {
		rep, series, err := tuner.DemoReport(sc, end)
		if err != nil {
			t.Fatal(sc, err)
		}
		a := New(&Data{Report: rep, Series: series})
		v, err := a.Answer("/api/report", url.Values{})
		if err != nil {
			t.Fatal(sc, err)
		}
		r := v.(ReportJSON)
		if r.Suggested < 0 || len(r.Incidents) == 0 || r.Results[r.Suggested].Caught != len(r.Incidents) {
			t.Fatalf("%s: suggested=%d incidents=%d", sc, r.Suggested, len(r.Incidents))
		}
	}
	if _, _, err := tuner.DemoReport("nope", end); err == nil {
		t.Fatal("unknown scenario should fail")
	}
}

func TestUnknownPathIs404(t *testing.T) {
	rep, series, _ := tuner.DemoReport("cpu", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	_, err := New(&Data{Report: rep, Series: series}).Answer("/api/nope", url.Values{})
	var e *Error
	if !errors.As(err, &e) || e.Status != 404 {
		t.Fatalf("got %v", err)
	}
}
