// Package api answers the UI's questions about a finished backtest. It has no
// HTTP dependency, so the same code serves the local --ui server and the
// WebAssembly build behind the public live demo.
package api

import (
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

// Data is everything the UI needs: the finished report and the raw history,
// so any other setting can be inspected on demand.
type Data struct {
	Report tuner.Report
	Series []tuner.Series
}

type resultJSON struct {
	Threshold   float64 `json:"threshold"`
	ForMs       int64   `json:"forMs"`
	For         string  `json:"for"`
	Alerts      int     `json:"alerts"`
	PerWeek     float64 `json:"perWeek"`
	FiringHours float64 `json:"firingHours"`
	Caught      int     `json:"caught"`
	FalseAlarms int     `json:"falseAlarms"`
	DelayMs     *int64  `json:"delayMs"`
}

func toResult(r tuner.Result) resultJSON {
	out := resultJSON{
		Threshold: r.Threshold, ForMs: r.For.Milliseconds(), For: tuner.FormatDuration(r.For),
		Alerts: r.Alerts, PerWeek: r.PerWeek, FiringHours: r.FiringHours,
		Caught: r.Caught, FalseAlarms: r.Unrelated,
	}
	if r.MedianDelay != nil {
		ms := r.MedianDelay.Milliseconds()
		out.DelayMs = &ms
	}
	return out
}

type incidentJSON struct {
	Name    string `json:"name"`
	Start   int64  `json:"start"`
	End     int64  `json:"end"`
	Caught  *bool  `json:"caught,omitempty"`
	DelayMs *int64 `json:"delayMs,omitempty"`
}

type forJSON struct {
	Ms    int64  `json:"ms"`
	Label string `json:"label"`
}

type ReportJSON struct {
	Alert      string         `json:"alert"`
	Query      string         `json:"query"`
	Op         string         `json:"op"`
	Direction  int            `json:"direction"`
	Start      int64          `json:"start"`
	End        int64          `json:"end"`
	StepMs     int64          `json:"stepMs"`
	LeadMs     int64          `json:"leadMs"`
	Series     int            `json:"series"`
	Thresholds []float64      `json:"thresholds"`
	Fors       []forJSON      `json:"fors"`
	Incidents  []incidentJSON `json:"incidents"`
	Results    []resultJSON   `json:"results"`
	Today      int            `json:"today"`
	Suggested  int            `json:"suggested"`
	Suggestion string         `json:"suggestion"`
}

func (d *Data) report() ReportJSON {
	rep, o := d.Report, d.Report.Options
	out := ReportJSON{
		Alert: o.AlertName, Query: o.Cmp.Query, Op: o.Cmp.Op, Direction: o.Cmp.Direction(),
		Start: o.Start.UnixMilli(), End: o.End.UnixMilli(), StepMs: o.Step.Milliseconds(),
		LeadMs: o.Lead.Milliseconds(), Series: rep.SeriesCount, Thresholds: o.Thresholds,
		Today: rep.Current, Suggested: rep.Recommended, Suggestion: rep.Suggestion(),
		Incidents: []incidentJSON{}, Results: []resultJSON{},
	}
	for _, f := range o.Fors {
		out.Fors = append(out.Fors, forJSON{f.Milliseconds(), tuner.FormatDuration(f)})
	}
	for _, inc := range o.Incidents {
		out.Incidents = append(out.Incidents, incidentJSON{Name: inc.Name, Start: inc.Start.UnixMilli(), End: inc.End.UnixMilli()})
	}
	for _, r := range rep.Results {
		out.Results = append(out.Results, toResult(r))
	}
	return out
}

type alertJSON struct {
	Series     string `json:"series"`
	Start      int64  `json:"start"`
	End        int64  `json:"end"`
	FalseAlarm bool   `json:"falseAlarm"`
}

type InspectJSON struct {
	Result    resultJSON     `json:"result"`
	Alerts    []alertJSON    `json:"alerts"`
	Incidents []incidentJSON `json:"incidents"`
}

func (d *Data) inspect(thr float64, f time.Duration) InspectJSON {
	in := tuner.Inspect(d.Series, d.Report.Options, thr, f)
	out := InspectJSON{Result: toResult(in.Result), Alerts: []alertJSON{}, Incidents: []incidentJSON{}}
	for _, a := range in.Alerts {
		out.Alerts = append(out.Alerts, alertJSON{a.Series, a.Start, a.End, a.FalseAlarm})
	}
	for _, ii := range in.Incidents {
		caught := ii.Caught
		j := incidentJSON{Name: ii.Name, Start: ii.Start.UnixMilli(), End: ii.End.UnixMilli(), Caught: &caught}
		if caught {
			ms := ii.Delay.Milliseconds()
			j.DelayMs = &ms
		}
		out.Incidents = append(out.Incidents, j)
	}
	return out
}

type SeriesJSON struct {
	Envelope bool `json:"envelope"`
	Series   []struct {
		Key string    `json:"key"`
		T   []int64   `json:"t"`
		V   []float64 `json:"v"`
	} `json:"series"`
}

func seriesFor(series []tuner.Series, cmp tuner.Comparison) SeriesJSON {
	views, envelope := tuner.Downsample(series, cmp, 1500, 8)
	out := SeriesJSON{Envelope: envelope}
	for _, v := range views {
		out.Series = append(out.Series, struct {
			Key string    `json:"key"`
			T   []int64   `json:"t"`
			V   []float64 `json:"v"`
		}{v.Key, v.T, v.V})
	}
	return out
}

// Error is a request the API refuses, with the HTTP status that fits it.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// API serves one finished backtest.
type API struct {
	data   *Data
	report ReportJSON
	series SeriesJSON
}

// New precomputes the parts of the answer that never change.
func New(d *Data) *API {
	return &API{data: d, report: d.report(), series: seriesFor(d.Series, d.Report.Options.Cmp)}
}

// Answer handles a path ("/api/report", "/api/series", "/api/inspect") with its
// query and returns a value to encode as JSON.
func (a *API) Answer(path string, q url.Values) (any, error) {
	switch path {
	case "/api/report":
		return a.report, nil
	case "/api/series":
		if q.Get("from") == "" {
			return a.series, nil
		}
		from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
		to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
		if err1 != nil || err2 != nil || to <= from {
			return nil, &Error{400, "from/to must be unix milliseconds with from < to"}
		}
		return seriesFor(tuner.Window(a.data.Series, from, to), a.data.Report.Options.Cmp), nil
	case "/api/inspect":
		thr, err := strconv.ParseFloat(q.Get("threshold"), 64)
		if err != nil {
			return nil, &Error{400, "threshold must be a number"}
		}
		f, err := tuner.ParseDuration(q.Get("for"))
		if err != nil {
			return nil, &Error{400, "for must be a duration like 5m"}
		}
		return a.data.inspect(thr, f), nil
	}
	return nil, &Error{404, fmt.Sprintf("unknown API path %q", path)}
}
