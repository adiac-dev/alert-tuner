package tuner

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

func fmtNum(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'g', 4, 64)
}

func fmtRate(v float64) string {
	switch {
	case v == 0:
		return "0"
	case v < 10:
		return strconv.FormatFloat(v, 'f', 1, 64)
	default:
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
}

func (rep Report) describe(r Result) string {
	return fmt.Sprintf("%s %s for %s", rep.Options.Cmp.Op, fmtNum(r.Threshold), FormatDuration(r.For))
}

func (rep Report) outcome(r Result) string {
	s := fmt.Sprintf("%d alerts (%s/week)", r.Alerts, fmtRate(r.PerWeek))
	if n := len(rep.Options.Incidents); n > 0 {
		s += fmt.Sprintf(", caught %d/%d incidents", r.Caught, n)
		if r.MedianDelay != nil {
			s += ", median delay " + FormatDuration(r.MedianDelay.Round(time.Second))
		}
		s += fmt.Sprintf(", %d unrelated", r.Unrelated)
	}
	return s
}

func (rep Report) headline() string {
	if rep.Current < 0 || rep.Recommended < 0 {
		return ""
	}
	cur, rec := rep.Results[rep.Current], rep.Results[rep.Recommended]
	if rep.Current == rep.Recommended {
		return "Your current setting is already the best option in this grid."
	}
	var parts []string
	if cur.Alerts > 0 {
		change := 100 * float64(rec.Alerts-cur.Alerts) / float64(cur.Alerts)
		parts = append(parts, fmt.Sprintf("%+.0f%% alerts", change))
	} else if rec.Alerts > 0 {
		parts = append(parts, fmt.Sprintf("+%d alerts", rec.Alerts))
	}
	if len(rep.Options.Incidents) > 0 {
		switch {
		case rec.Caught == cur.Caught:
			parts = append(parts, "same incident coverage")
		case rec.Caught > cur.Caught:
			parts = append(parts, fmt.Sprintf("%d more incidents caught", rec.Caught-cur.Caught))
		default:
			parts = append(parts, fmt.Sprintf("%d fewer incidents caught", cur.Caught-rec.Caught))
		}
	}
	return strings.Join(parts, ", ") + "."
}

type grid struct {
	rows []float64
	cols []time.Duration
	cell map[[2]int]int // (row, col) -> result index
}

func (rep Report) grid() grid {
	g := grid{rows: rep.Options.Thresholds, cols: rep.Options.Fors, cell: map[[2]int]int{}}
	ri := map[float64]int{}
	for i, t := range g.rows {
		ri[t] = i
	}
	ci := map[time.Duration]int{}
	for i, f := range g.cols {
		ci[f] = i
	}
	for i, r := range rep.Results {
		g.cell[[2]int{ri[r.Threshold], ci[r.For]}] = i
	}
	return g
}

func (rep Report) mark(i int, s string) string {
	switch {
	case i == rep.Recommended && i == rep.Current:
		return "[" + s + "]*"
	case i == rep.Recommended:
		return "[" + s + "]"
	case i == rep.Current:
		return s + "*"
	}
	return s
}

func (rep Report) matrices() []struct {
	title string
	value func(Result) string
} {
	ms := []struct {
		title string
		value func(Result) string
	}{{"Alerts per week", func(r Result) string { return fmtRate(r.PerWeek) }}}
	if n := len(rep.Options.Incidents); n > 0 {
		ms = append(ms, struct {
			title string
			value func(Result) string
		}{fmt.Sprintf("Incidents caught (of %d)", n), func(r Result) string { return strconv.Itoa(r.Caught) }})
	}
	return ms
}

// WriteText renders a human-readable report for the terminal.
func (rep Report) WriteText(w io.Writer) {
	o := rep.Options
	fmt.Fprintf(w, "alert-tuner: %s\n\n", nonEmpty(o.AlertName, "(unnamed alert)"))
	fmt.Fprintf(w, "  query      %s\n", oneLine(o.Cmp.Query))
	fmt.Fprintf(w, "  range      %s -> %s (%s), step %s, %d series\n",
		o.Start.UTC().Format("2006-01-02 15:04"), o.End.UTC().Format("2006-01-02 15:04"),
		FormatDuration(o.End.Sub(o.Start).Round(time.Minute)), FormatDuration(o.Step), rep.SeriesCount)
	if len(o.Incidents) > 0 {
		fmt.Fprintf(w, "  incidents  %d (lead window %s)\n", len(o.Incidents), FormatDuration(o.Lead))
	}
	fmt.Fprintln(w)
	if rep.Current >= 0 {
		cur := rep.Results[rep.Current]
		fmt.Fprintf(w, "  Current      %-22s %s\n", rep.describe(cur), rep.outcome(cur))
	}
	if rep.Recommended >= 0 {
		rec := rep.Results[rep.Recommended]
		fmt.Fprintf(w, "  Recommended  %-22s %s\n", rep.describe(rec), rep.outcome(rec))
		if h := rep.headline(); h != "" {
			fmt.Fprintf(w, "               %s\n", h)
		}
		fmt.Fprintf(w, "               Why: %s.\n", rep.Reason)
	}

	g := rep.grid()
	for _, m := range rep.matrices() {
		fmt.Fprintf(w, "\n%s  (rows: threshold, columns: for)\n", m.title)
		header := []string{""}
		for _, c := range g.cols {
			header = append(header, FormatDuration(c))
		}
		table := [][]string{header}
		for ri, t := range g.rows {
			row := []string{o.Cmp.Op + " " + fmtNum(t)}
			for ci := range g.cols {
				idx := g.cell[[2]int{ri, ci}]
				row = append(row, rep.mark(idx, m.value(rep.Results[idx])))
			}
			table = append(table, row)
		}
		writeAligned(w, table)
	}
	fmt.Fprintln(w, "\n  * current setting   [x] recommended")
}

// WriteMarkdown renders the report for a PR comment or a README.
func (rep Report) WriteMarkdown(w io.Writer) {
	o := rep.Options
	fmt.Fprintf(w, "### alert-tuner: `%s`\n\n", nonEmpty(o.AlertName, "alert"))
	if rep.Current >= 0 && rep.Recommended >= 0 {
		cur, rec := rep.Results[rep.Current], rep.Results[rep.Recommended]
		fmt.Fprintf(w, "| | Setting | Outcome over %s |\n|---|---|---|\n", FormatDuration(o.End.Sub(o.Start).Round(time.Minute)))
		fmt.Fprintf(w, "| Current | `%s` | %s |\n", rep.describe(cur), rep.outcome(cur))
		fmt.Fprintf(w, "| **Recommended** | `%s` | %s |\n\n", rep.describe(rec), rep.outcome(rec))
		if h := rep.headline(); h != "" {
			fmt.Fprintf(w, "**%s** %s.\n\n", h, capitalize(rep.Reason))
		}
	}
	g := rep.grid()
	for _, m := range rep.matrices() {
		fmt.Fprintf(w, "<details><summary>%s (rows: threshold, columns: for)</summary>\n\n", m.title)
		fmt.Fprint(w, "| |")
		for _, c := range g.cols {
			fmt.Fprintf(w, " %s |", FormatDuration(c))
		}
		fmt.Fprint(w, "\n|---|")
		for range g.cols {
			fmt.Fprint(w, "---|")
		}
		fmt.Fprintln(w)
		for ri, t := range g.rows {
			fmt.Fprintf(w, "| `%s %s` |", o.Cmp.Op, fmtNum(t))
			for ci := range g.cols {
				idx := g.cell[[2]int{ri, ci}]
				v := m.value(rep.Results[idx])
				switch {
				case idx == rep.Recommended:
					v = "**" + v + "**"
				case idx == rep.Current:
					v = "_" + v + "_ (current)"
				}
				fmt.Fprintf(w, " %s |", v)
			}
			fmt.Fprintln(w)
		}
		fmt.Fprint(w, "\n</details>\n\n")
	}
	fmt.Fprintf(w, "<sub>Simulated over %d series with step %s. Generated by alert-tuner.</sub>\n", rep.SeriesCount, FormatDuration(o.Step))
}

type jsonResult struct {
	Threshold   float64 `json:"threshold"`
	For         string  `json:"for"`
	Alerts      int     `json:"alerts"`
	PerWeek     float64 `json:"alerts_per_week"`
	FiringHours float64 `json:"firing_hours"`
	Caught      *int    `json:"incidents_caught,omitempty"`
	Unrelated   *int    `json:"unrelated_alerts,omitempty"`
	MedianDelay string  `json:"median_detection_delay,omitempty"`
	Current     bool    `json:"current,omitempty"`
	Recommended bool    `json:"recommended,omitempty"`
}

// WriteJSON renders machine-readable output for CI.
func (rep Report) WriteJSON(w io.Writer) error {
	o := rep.Options
	out := struct {
		Alert       string       `json:"alert,omitempty"`
		Query       string       `json:"query"`
		Op          string       `json:"op"`
		Start       time.Time    `json:"start"`
		End         time.Time    `json:"end"`
		Step        string       `json:"step"`
		Series      int          `json:"series"`
		Incidents   int          `json:"incidents"`
		Reason      string       `json:"reason"`
		Current     *jsonResult  `json:"current,omitempty"`
		Recommended *jsonResult  `json:"recommended,omitempty"`
		Results     []jsonResult `json:"results"`
	}{Alert: o.AlertName, Query: o.Cmp.Query, Op: o.Cmp.Op, Start: o.Start.UTC(), End: o.End.UTC(),
		Step: FormatDuration(o.Step), Series: rep.SeriesCount, Incidents: len(o.Incidents), Reason: rep.Reason}
	for i, r := range rep.Results {
		jr := jsonResult{Threshold: r.Threshold, For: FormatDuration(r.For), Alerts: r.Alerts,
			PerWeek: math.Round(r.PerWeek*100) / 100, FiringHours: math.Round(r.FiringHours*100) / 100,
			Current: i == rep.Current, Recommended: i == rep.Recommended}
		if len(o.Incidents) > 0 {
			c, u := r.Caught, r.Unrelated
			jr.Caught, jr.Unrelated = &c, &u
			if r.MedianDelay != nil {
				jr.MedianDelay = FormatDuration(r.MedianDelay.Round(time.Second))
			}
		}
		out.Results = append(out.Results, jr)
		if jr.Current {
			cp := jr
			out.Current = &cp
		}
		if jr.Recommended {
			cp := jr
			out.Recommended = &cp
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func writeAligned(w io.Writer, rows [][]string) {
	widths := map[int]int{}
	for _, r := range rows {
		for i, c := range r {
			if len(c) > widths[i] {
				widths[i] = len(c)
			}
		}
	}
	for _, r := range rows {
		var b strings.Builder
		b.WriteString("  ")
		for i, c := range r {
			if i == 0 {
				b.WriteString(c + strings.Repeat(" ", widths[i]-len(c)))
			} else {
				b.WriteString("  " + strings.Repeat(" ", widths[i]-len(c)) + c)
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
