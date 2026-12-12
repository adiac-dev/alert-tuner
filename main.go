// alert-tuner finds the alert threshold and `for` duration that would have
// caught your real incidents with the least noise, by replaying Prometheus
// alerting rules over historical data.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

var version = "dev"

const usage = `alert-tuner: find the alert threshold that catches real incidents without the noise.

Usage:
  alert-tuner sweep [flags]   Replay an alerting rule over history and recommend a setting
  alert-tuner demo  [flags]   Run on built-in synthetic data (no Prometheus needed)
  alert-tuner version

Examples:
  alert-tuner demo
  alert-tuner sweep --prometheus-url http://localhost:9090 \
      --rules rules.yml --alert HighCPU --incidents incidents.csv
  alert-tuner sweep --prometheus-url http://localhost:9090 \
      --expr 'node_load1 > 4' --for 5m --range 14d --format markdown

Run "alert-tuner sweep -h" for all flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "sweep":
		err = runSweep(os.Args[2:], os.Stdout, os.Stderr)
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

// common holds the flags shared by sweep and demo.
type common struct {
	thresholds string
	forValues  string
	incidents  string
	lead       string
	maxPerWeek float64
	format     string
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.thresholds, "thresholds", "auto", `thresholds to try: "auto" (from the data's distribution), a list "80,85,90", or a range "80:95:2.5"`)
	fs.StringVar(&c.forValues, "for-values", "0s,1m,2m,5m,10m,15m,30m", "comma-separated `for` durations to try")
	fs.StringVar(&c.incidents, "incidents", "", "CSV of known incidents (start,end[,name], RFC3339) the alert should catch")
	fs.StringVar(&c.lead, "lead", "15m", "an alert firing up to this long before an incident still counts as catching it")
	fs.Float64Var(&c.maxPerWeek, "max-per-week", 2, "noise budget (alerts per week) used when no incidents are given")
	fs.StringVar(&c.format, "format", "text", "output format: text, markdown or json")
}

type headerFlag []string

func (h *headerFlag) String() string     { return strings.Join(*h, ", ") }
func (h *headerFlag) Set(v string) error { *h = append(*h, v); return nil }

func runSweep(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c common
	c.register(fs)
	promURL := fs.String("prometheus-url", os.Getenv("PROMETHEUS_URL"), "Prometheus-compatible API base URL (Prometheus, Thanos, Mimir, VictoriaMetrics); env PROMETHEUS_URL")
	rulesFile := fs.String("rules", "", "Prometheus rules file to read the alert from")
	alertName := fs.String("alert", "", "name of the alert in --rules")
	exprFlag := fs.String("expr", "", "alert expression, e.g. 'node_load1 > 4' (overrides --rules)")
	forFlag := fs.String("for", "", "current `for` of the alert (overrides the rules file)")
	rangeFlag := fs.String("range", "30d", "how much history to replay")
	endFlag := fs.String("end", "now", "end of the replay window (now, RFC3339 or unix seconds)")
	stepFlag := fs.String("step", "1m", "evaluation interval to simulate (use your rule group's interval)")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall timeout for querying Prometheus")
	var headers headerFlag
	fs.Var(&headers, "header", `extra HTTP header for Prometheus, e.g. "Authorization: Bearer $TOKEN" (repeatable)`)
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
	fmt.Fprintf(stderr, "replaying %s of %q at step %s...\n", tuner.FormatDuration(rng), oneLine(cmp.Query), tuner.FormatDuration(step))
	series, err := src.QueryRange(ctx, cmp.Query, start, end, step)
	if err != nil {
		return err
	}
	if len(series) == 0 {
		return fmt.Errorf("the query returned no data in this range; check the expression and --range")
	}
	return sweepAndWrite(series, rule.Name, cmp, rule.For, step, start, end, c, stdout)
}

func runDemo(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c common
	c.register(fs)
	scenario := fs.String("scenario", "cpu", `demo scenario: "cpu" (noisy CPU alert) or "slo" (SLO burn-rate alert)`)
	noIncidents := fs.Bool("no-incidents", false, "ignore the demo's known incidents (shows budget-only mode)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if c.incidents != "" {
		return fmt.Errorf("demo uses its own incidents; use sweep for your data")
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
	if *noIncidents {
		incidents = nil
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
		Start: start, End: end, Incidents: incidents, Lead: lead, MaxPerWeek: c.maxPerWeek,
	})
	if err != nil {
		return err
	}
	switch c.format {
	case "text":
		rep.WriteText(w)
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
