// Package ui serves alert-tuner's local web UI: one embedded page plus a small
// JSON API over a finished backtest. Nothing is fetched from the internet, so
// it works the same in air-gapped environments.
package ui

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

//go:embed index.html
var page []byte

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

type reportJSON struct {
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

func (d *Data) report() reportJSON {
	rep, o := d.Report, d.Report.Options
	out := reportJSON{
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

type inspectJSON struct {
	Result    resultJSON     `json:"result"`
	Alerts    []alertJSON    `json:"alerts"`
	Incidents []incidentJSON `json:"incidents"`
}

func (d *Data) inspect(thr float64, f time.Duration) inspectJSON {
	in := tuner.Inspect(d.Series, d.Report.Options, thr, f)
	out := inspectJSON{Result: toResult(in.Result), Alerts: []alertJSON{}, Incidents: []incidentJSON{}}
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

type seriesJSON struct {
	Envelope bool `json:"envelope"`
	Series   []struct {
		Key string    `json:"key"`
		T   []int64   `json:"t"`
		V   []float64 `json:"v"`
	} `json:"series"`
}

func seriesFor(series []tuner.Series, cmp tuner.Comparison) seriesJSON {
	views, envelope := tuner.Downsample(series, cmp, 1500, 8)
	out := seriesJSON{Envelope: envelope}
	for _, v := range views {
		out.Series = append(out.Series, struct {
			Key string    `json:"key"`
			T   []int64   `json:"t"`
			V   []float64 `json:"v"`
		}{v.Key, v.T, v.V})
	}
	return out
}

// Handler serves the page and the API.
func Handler(d *Data) http.Handler {
	rep := d.report()
	ser := seriesFor(d.Series, d.Report.Options.Cmp)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// Self-contained by policy: the page may not load anything from the network.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("/api/report", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, rep) })
	mux.HandleFunc("/api/series", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("from") == "" {
			writeJSON(w, ser)
			return
		}
		from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
		to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
		if err1 != nil || err2 != nil || to <= from {
			http.Error(w, "from/to must be unix milliseconds with from < to", http.StatusBadRequest)
			return
		}
		writeJSON(w, seriesFor(tuner.Window(d.Series, from, to), d.Report.Options.Cmp))
	})
	mux.HandleFunc("/api/inspect", func(w http.ResponseWriter, r *http.Request) {
		thr, err := strconv.ParseFloat(r.URL.Query().Get("threshold"), 64)
		if err != nil {
			http.Error(w, "threshold must be a number", http.StatusBadRequest)
			return
		}
		f, err := tuner.ParseDuration(r.URL.Query().Get("for"))
		if err != nil {
			http.Error(w, "for must be a duration like 5m", http.StatusBadRequest)
			return
		}
		writeJSON(w, d.inspect(thr, f))
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// Serve listens on addr (falling back to a free port if it is taken), prints
// the URL, optionally opens the browser, and serves until ctx is cancelled.
func Serve(ctx context.Context, d *Data, addr string, openBrowser bool, log io.Writer) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			return err
		}
		if ln, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
			return err
		}
	}
	url := "http://" + ln.Addr().String()
	fmt.Fprintf(log, "alert-tuner UI: %s  (Ctrl+C to stop)\n", url)
	if openBrowser {
		go open(url)
	}
	srv := &http.Server{Handler: Handler(d), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func open(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
