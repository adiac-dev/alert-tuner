// alert-tuner backtests Prometheus alerting rules: tell it when things
// actually broke, and it tells you the quietest alert that would have caught them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
	"github.com/adiac-dev/alert-tuner/internal/ui"
)

var version = "dev"

const usage = `alert-tuner: backtest your Prometheus alerts.
Tell it when things actually broke; it tells you the quietest alert that would have caught them.

Usage:
  alert-tuner backtest [flags]   Replay an alert over your history and suggest a better rule
  alert-tuner demo [flags]       Try it on built-in synthetic data (no Prometheus needed)
  alert-tuner version

Examples:
  alert-tuner demo
  alert-tuner demo --scenario slo --ui
  alert-tuner backtest --prometheus-url http://localhost:9090 \
      --rules rules.yml --alert HighCPU --incidents incidents.csv

Run "alert-tuner backtest -h" for flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "backtest", "sweep": // sweep: name used before v0.3
		err = runBacktest(os.Args[2:], os.Stdout, os.Stderr)
	case "demo":
		err = runDemo(os.Args[2:], os.Stdout, os.Stderr)
	case "version", "--version", "-v":
		fmt.Println("alert-tuner", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// common holds the flags shared by backtest and demo.
type common struct {
	thresholds string
	forValues  string
	incidents  string
	lead       string
	format     string
	details    bool
	ui         bool
	uiAddr     string
	noBrowser  bool
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.incidents, "incidents", "", "CSV of times things actually broke: start,end[,name] (RFC3339)")
	fs.BoolVar(&c.details, "details", false, "also show every option tried")
	fs.BoolVar(&c.ui, "ui", false, "open an interactive view in your browser (local only)")
	fs.StringVar(&c.uiAddr, "ui-addr", "127.0.0.1:8080", "address for --ui")
	fs.BoolVar(&c.noBrowser, "no-browser", false, "with --ui, print the URL instead of opening a browser")
	fs.StringVar(&c.format, "format", "text", "output: text, markdown (PR comments) or json (CI)")
	fs.StringVar(&c.thresholds, "thresholds", "auto", `thresholds to try: "auto", a list "80,85,90" or a range "80:95:2.5"`)
	fs.StringVar(&c.forValues, "for-values", "0s,1m,2m,5m,10m,15m,30m", "for: durations to try")
	fs.StringVar(&c.lead, "lead", "15m", "an alert this long before an incident still counts as catching it")
}

// advanced flags are only listed by --help-advanced, to keep -h short.
var advanced = map[string]bool{
	"thresholds": true, "for-values": true, "lead": true, "step": true,
	"end": true, "header": true, "timeout": true, "ui-addr": true, "no-browser": true,
}

func setUsage(fs *flag.FlagSet, name string, args []string) bool {
	showAll := false
	for _, a := range args {
		if a == "--help-advanced" || a == "-help-advanced" {
			showAll = true
		}
	}
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintf(out, "Usage: alert-tuner %s [flags]\n\n", name)
		fs.VisitAll(func(f *flag.Flag) {
			if advanced[f.Name] && !showAll {
				return
			}
			fmt.Fprintf(out, "  --%-16s %s", f.Name, f.Usage)
			if f.DefValue != "" && f.DefValue != "false" {
				fmt.Fprintf(out, " (default %s)", f.DefValue)
			}
			fmt.Fprintln(out)
		})
		if !showAll {
			fmt.Fprintln(out, "\nRun with --help-advanced for tuning flags (thresholds, for: values, step, auth headers...).")
		}
	}
	if showAll {
		fs.Usage()
	}
	return showAll
}

type headerFlag []string

func (h *headerFlag) String() string     { return strings.Join(*h, ", ") }
func (h *headerFlag) Set(v string) error { *h = append(*h, v); return nil }

func runBacktest(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("backtest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c common
	c.register(fs)
	promURL := fs.String("prometheus-url", os.Getenv("PROMETHEUS_URL"), "Prometheus, Thanos, Mimir or VictoriaMetrics URL (or env PROMETHEUS_URL)")
	rulesFile := fs.String("rules", "", "rules file to read the alert from (with --alert)")
	alertName := fs.String("alert", "", "alert name")
	exprFlag := fs.String("expr", "", "alert expression instead of --rules, e.g. 'node_load1 > 4'")
	forFlag := fs.String("for", "", "the alert's current for: (overrides the rules file)")
	rangeFlag := fs.String("range", "30d", "how much history to backtest on")
	endFlag := fs.String("end", "now", "end of the replay window (now, RFC3339 or unix seconds)")
	stepFlag := fs.String("step", "1m", "evaluation interval to simulate (use your rule group's interval)")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall timeout for querying Prometheus")
	var headers headerFlag
	fs.Var(&headers, "header", `extra HTTP header for Prometheus, e.g. "Authorization: Bearer $TOKEN" (repeatable)`)
	if setUsage(fs, "backtest", args) {
		return flag.ErrHelp
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *promURL == "" {
		return fmt.Errorf("--prometheus-url is required (or set PROMETHEUS_URL)")
	}
	var rule tuner.AlertRule
	switch {
	case *rulesFile != "":
		if *alertName == "" && *exprFlag == "" {
			return fmt.Errorf("--alert is required with --rules")
		}
		if *alertName != "" {
			b, err := os.ReadFile(*rulesFile)
			if err != nil {
				return err
			}
			if rule, err = tuner.FindAlert(string(b), *alertName); err != nil {
				return err
			}
		}
	case *exprFlag == "":
		return fmt.Errorf("pass either --rules with --alert, or --expr")
	}
	if *exprFlag != "" {
		rule.Expr = *exprFlag
	}
	if rule.Name == "" {
		rule.Name = *alertName
	}
	if *forFlag != "" {
		d, err := tuner.ParseDuration(*forFlag)
		if err != nil {
			return fmt.Errorf("--for: %w", err)
		}
		rule.For = d
	}
	cmp, err := tuner.ParseComparison(rule.Expr)
	if err != nil {
		return err
	}

	step, err := tuner.ParseDuration(*stepFlag)
	if err != nil || step <= 0 {
		return fmt.Errorf("--step: invalid value %q", *stepFlag)
	}
	rng, err := tuner.ParseDuration(*rangeFlag)
	if err != nil || rng <= 0 {
		return fmt.Errorf("--range: invalid value %q", *rangeFlag)
	}
	end, err := tuner.ParseTime(*endFlag, time.Now())
	if err != nil {
		return err
	}
	end = end.Truncate(step)
	start := end.Add(-rng)

	hdr := http.Header{}
	for _, h := range headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok {
			return fmt.Errorf("--header must look like \"Name: value\"")
		}
		hdr.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	src := &tuner.HTTPSource{BaseURL: *promURL, Headers: hdr, Client: &http.Client{Timeout: 2 * time.Minute}}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	fmt.Fprintf(stderr, "fetching %s of history for %q (step %s)...\n", tuner.FormatDuration(rng), oneLine(cmp.Query), tuner.FormatDuration(step))
	series, err := src.QueryRange(ctx, cmp.Query, start, end, step)
	if err != nil {
		return err
	}
	if len(series) == 0 {
		return fmt.Errorf("%s", noDataMessage(cmp.Query))
	}
	return sweepAndWrite(series, rule.Name, cmp, rule.For, step, start, end, c, stdout)
}

// noDataMessage explains an empty result, including the most common cause for
// ratio queries: with zero errors the numerator is empty rather than 0.
func noDataMessage(query string) string {
	msg := "the query returned no data in this range; check the expression and --range"
	if strings.Contains(query, "/") && !strings.Contains(query, "vector(0)") {
		msg += "\nhint: a ratio like errors/total has no data whenever there were zero errors. " +
			"Wrap the numerator: (sum(rate(errors[5m])) or vector(0)) / sum(rate(total[5m]))"
	}
	return msg
}

func runDemo(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c common
	c.register(fs)
	scenario := fs.String("scenario", "cpu", `demo scenario: "cpu" (noisy CPU alert) or "slo" (SLO burn-rate alert)`)
	if setUsage(fs, "demo", args) {
		return flag.ErrHelp
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if c.incidents != "" {
		return fmt.Errorf("demo uses its own incidents; use backtest for your data")
	}
	thresholdsSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "thresholds" {
			thresholdsSet = true
		}
	})

	step := time.Minute
	var (
		series    []tuner.Series
		incidents []tuner.Incident
		query     string
		name      string
	)
	switch *scenario {
	case "cpu":
		series, incidents = tuner.DemoData(time.Now().UTC(), step)
		query, name = tuner.DemoQuery, "HighCPU (demo)"
		fmt.Fprintln(stderr, "demo: 30 days of synthetic CPU data for 3 nodes, with 5 known incidents and lots of short spikes.")
	case "slo":
		series, incidents = tuner.DemoSLOData(time.Now().UTC(), step)
		query, name = tuner.DemoSLOQuery, "CheckoutErrorBudgetBurn (demo)"
		if !thresholdsSet {
			parts := make([]string, len(tuner.DemoSLOThresholds))
			for i, t := range tuner.DemoSLOThresholds {
				parts[i] = strconv.FormatFloat(t, 'f', -1, 64)
			}
			c.thresholds = strings.Join(parts, ",")
		}
		fmt.Fprintln(stderr, "demo: 30 days of synthetic burn-rate data for a 99.9% SLO, with deploy blips and 4 incidents (outage to slow burn).")
	default:
		return fmt.Errorf("--scenario must be cpu or slo")
	}
	cmp, err := tuner.ParseComparison(query)
	if err != nil {
		return err
	}
	start := time.UnixMilli(series[0].T[0]).UTC()
	end := time.UnixMilli(series[0].T[len(series[0].T)-1]).UTC()
	return sweepAndWriteWith(series, name, cmp, 0, step, start, end, c, incidents, stdout)
}

func sweepAndWrite(series []tuner.Series, name string, cmp tuner.Comparison, curFor, step time.Duration,
	start, end time.Time, c common, w io.Writer) error {
	var incidents []tuner.Incident
	if c.incidents != "" {
		f, err := os.Open(c.incidents)
		if err != nil {
			return err
		}
		defer f.Close()
		if incidents, err = tuner.ReadIncidents(f); err != nil {
			return err
		}
	}
	return sweepAndWriteWith(series, name, cmp, curFor, step, start, end, c, incidents, w)
}

func sweepAndWriteWith(series []tuner.Series, name string, cmp tuner.Comparison, curFor, step time.Duration,
	start, end time.Time, c common, incidents []tuner.Incident, w io.Writer) error {
	thresholds, err := parseThresholds(c.thresholds, series, cmp)
	if err != nil {
		return err
	}
	var fors []time.Duration
	for _, p := range strings.Split(c.forValues, ",") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		d, err := tuner.ParseDuration(p)
		if err != nil {
			return fmt.Errorf("--for-values: %w", err)
		}
		fors = append(fors, d)
	}
	lead, err := tuner.ParseDuration(c.lead)
	if err != nil {
		return fmt.Errorf("--lead: %w", err)
	}
	rep, err := tuner.Sweep(series, tuner.Options{
		AlertName: name, Cmp: cmp, CurrentFor: curFor,
		Thresholds: thresholds, Fors: fors, Step: step,
		Start: start, End: end, Incidents: incidents, Lead: lead,
	})
	if err != nil {
		return err
	}
	if c.ui {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return ui.Serve(ctx, &ui.Data{Report: rep, Series: series}, c.uiAddr, !c.noBrowser, os.Stderr)
	}
	switch c.format {
	case "text":
		rep.WriteText(w, c.details)
	case "markdown", "md":
		rep.WriteMarkdown(w)
	case "json":
		return rep.WriteJSON(w)
	default:
		return fmt.Errorf("--format must be text, markdown or json")
	}
	return nil
}

func parseThresholds(spec string, series []tuner.Series, cmp tuner.Comparison) ([]float64, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "auto" {
		return tuner.AutoThresholds(series, cmp), nil
	}
	if parts := strings.Split(spec, ":"); len(parts) == 3 {
		lo, e1 := strconv.ParseFloat(parts[0], 64)
		hi, e2 := strconv.ParseFloat(parts[1], 64)
		st, e3 := strconv.ParseFloat(parts[2], 64)
		if e1 != nil || e2 != nil || e3 != nil || st <= 0 || hi < lo {
			return nil, fmt.Errorf("--thresholds range must be lo:hi:step, e.g. 80:95:2.5")
		}
		if (hi-lo)/st > 200 {
			return nil, fmt.Errorf("--thresholds range has too many values; use a bigger step")
		}
		var out []float64
		for v := lo; v <= hi+st/1e6; v += st {
			out = append(out, v)
		}
		return out, nil
	}
	var out []float64
	for _, p := range strings.Split(spec, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, fmt.Errorf("--thresholds: %q is not a number", p)
		}
		out = append(out, v)
	}
	return out, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
