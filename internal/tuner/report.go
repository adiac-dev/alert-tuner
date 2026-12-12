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

// rule renders a setting the way it would be written: "> 85 for 10m", or "> 85".
func (rep Report) rule(r Result) string {
	s := rep.Options.Cmp.Op + " " + fmtNum(r.Threshold)
	if r.For > 0 {
		s += " for " + FormatDuration(r.For)
	}
	return s
}

func (rep Report) caughtText(r Result) string {
	return fmt.Sprintf("caught %d of %d", r.Caught, len(rep.Options.Incidents))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Suggestion is the recommendation phrased as a change to the rule, with what
// it buys and what it costs, e.g.
//
//	Add "for: 10m": 99% fewer pages, no incident missed, detection ~10m slower.
func (rep Report) Suggestion() string {
	o := rep.Options
	if len(o.Incidents) == 0 {
		return "No incidents given, so there is nothing to check a setting against. " +
			"Add --incidents incidents.csv (when things actually broke) to get a recommendation."
	}
	if rep.Current < 0 || rep.Recommended < 0 {
		return ""
	}
	if rep.Current == rep.Recommended {
		return "Your current rule is already the best option tried."
	}
	cur, rec := rep.Results[rep.Current], rep.Results[rep.Recommended]
	n := len(o.Incidents)

	var change []string
	if rec.Threshold != cur.Threshold {
		verb := "Change"
		if o.Cmp.Direction() != 0 {
			verb = "Lower"
			if rec.Threshold > cur.Threshold {
				verb = "Raise"
			}
		}
		change = append(change, fmt.Sprintf("%s the threshold to %s", verb, fmtNum(rec.Threshold)))
	}
	switch {
	case cur.For == rec.For:
	case cur.For == 0:
		change = append(change, fmt.Sprintf(`add "for: %s"`, FormatDuration(rec.For)))
	case rec.For == 0:
		change = append(change, `remove "for:"`)
	default:
		change = append(change, fmt.Sprintf(`change "for:" to %s`, FormatDuration(rec.For)))
	}

	var effect []string
	switch {
	case rec.Alerts < cur.Alerts && cur.Alerts > 0:
		effect = append(effect, fmt.Sprintf("%.0f%% fewer pages", 100*float64(cur.Alerts-rec.Alerts)/float64(cur.Alerts)))
	case rec.Alerts > cur.Alerts:
		effect = append(effect, fmt.Sprintf("pages go from %s to %s a week", fmtRate(cur.PerWeek), fmtRate(rec.PerWeek)))
	}
	switch {
	case rec.Caught == n && cur.Caught == n:
		effect = append(effect, "no incident missed")
	case rec.Caught == n:
		effect = append(effect, fmt.Sprintf("catches all %d incidents (today: %d)", n, cur.Caught))
	default:
		effect = append(effect, fmt.Sprintf("catches %d of %d incidents (today: %d)", rec.Caught, n, cur.Caught))
	}
	if cur.MedianDelay != nil && rec.MedianDelay != nil {
		d := *rec.MedianDelay - *cur.MedianDelay
		switch {
		case d >= time.Minute:
			effect = append(effect, fmt.Sprintf("detection ~%s slower", FormatDuration(d.Round(time.Minute))))
		case d <= -time.Minute:
			effect = append(effect, fmt.Sprintf("detection ~%s faster", FormatDuration((-d).Round(time.Minute))))
		}
	}
	return capitalize(strings.Join(change, " and ")) + ": " + strings.Join(effect, ", ") + "."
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

// WriteText renders the report for the terminal: a short summary, plus every
// option tried when details is set.
func (rep Report) WriteText(w io.Writer, details bool) {
	o := rep.Options
	span := FormatDuration(o.End.Sub(o.Start).Round(time.Minute))
	fmt.Fprintf(w, "%s: backtested on %s of history", nonEmpty(o.AlertName, "alert"), span)
	if n := len(o.Incidents); n > 0 {
		fmt.Fprintf(w, " (%s)", plural(n, "real incident", "real incidents"))
	}
	fmt.Fprint(w, "\n\n")

	var rows [][]string
	line := func(label string, r Result) {
		row := []string{label, rep.rule(r), fmtRate(r.PerWeek) + " alerts/week"}
		if len(o.Incidents) > 0 {
			row = append(row, rep.caughtText(r), plural(r.Unrelated, "false alarm", "false alarms"))
		} else {
			row = append(row, fmt.Sprintf("firing %.1fh in total", r.FiringHours))
		}
		rows = append(rows, row)
	}
	if rep.Current >= 0 {
		line("Today", rep.Results[rep.Current])
	}
	if rep.Recommended >= 0 && rep.Recommended != rep.Current {
		line("Suggested", rep.Results[rep.Recommended])
	}
	writeColumns(w, rows)
	if sug := rep.Suggestion(); sug != "" {
		fmt.Fprintf(w, "\n  -> %s\n", sug)
	}

	if !details {
		fmt.Fprintln(w, "\nRun with --details to see every option tried.")
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  query      %s\n", oneLine(o.Cmp.Query))
	fmt.Fprintf(w, "  range      %s -> %s, step %s, %d series\n",
		o.Start.UTC().Format("2006-01-02 15:04"), o.End.UTC().Format("2006-01-02 15:04"),
		FormatDuration(o.Step), rep.SeriesCount)
	if len(o.Incidents) > 0 {
		fmt.Fprintf(w, "  incidents  %d (an alert up to %s before one still counts)\n", len(o.Incidents), FormatDuration(o.Lead))
		if rep.Recommended >= 0 {
			if d := rep.Results[rep.Recommended].MedianDelay; d != nil {
				fmt.Fprintf(w, "  detected   suggested rule fires a median of %s after an incident starts\n", FormatDuration(d.Round(time.Second)))
			}
		}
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
	fmt.Fprintln(w, "\n  * today   [x] suggested")
}

// WriteMarkdown renders the report for a PR comment or a README.
func (rep Report) WriteMarkdown(w io.Writer) {
	o := rep.Options
	fmt.Fprintf(w, "### alert-tuner: `%s`\n\n", nonEmpty(o.AlertName, "alert"))
	fmt.Fprintf(w, "Backtested on %s of history", FormatDuration(o.End.Sub(o.Start).Round(time.Minute)))
	if n := len(o.Incidents); n > 0 {
		fmt.Fprintf(w, " against %s", plural(n, "real incident", "real incidents"))
	}
	fmt.Fprint(w, ".\n\n")
	if len(o.Incidents) > 0 {
		fmt.Fprint(w, "| | Rule | Pages/week | Incidents caught | False alarms |\n|---|---|---|---|---|\n")
	} else {
		fmt.Fprint(w, "| | Rule | Pages/week |\n|---|---|---|\n")
	}
	row := func(label string, r Result) {
		fmt.Fprintf(w, "| %s | `%s` | %s |", label, rep.rule(r), fmtRate(r.PerWeek))
		if len(o.Incidents) > 0 {
			fmt.Fprintf(w, " %d of %d | %d |", r.Caught, len(o.Incidents), r.Unrelated)
		}
		fmt.Fprintln(w)
	}
	if rep.Current >= 0 {
		row("Today", rep.Results[rep.Current])
	}
	if rep.Recommended >= 0 && rep.Recommended != rep.Current {
		row("**Suggested**", rep.Results[rep.Recommended])
	}
	if sug := rep.Suggestion(); sug != "" {
		fmt.Fprintf(w, "\n**%s**\n\n", sug)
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
					v = "_" + v + "_ (today)"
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
	FalseAlarms *int    `json:"false_alarms,omitempty"`
	Detected    string  `json:"detected_after,omitempty"`
	Today       bool    `json:"today,omitempty"`
	Suggested   bool    `json:"suggested,omitempty"`
}

// WriteJSON renders machine-readable output for CI.
func (rep Report) WriteJSON(w io.Writer) error {
	o := rep.Options
	out := struct {
		Alert      string       `json:"alert,omitempty"`
		Query      string       `json:"query"`
		Op         string       `json:"op"`
		Start      time.Time    `json:"start"`
		End        time.Time    `json:"end"`
		Step       string       `json:"step"`
		Series     int          `json:"series"`
		Incidents  int          `json:"incidents"`
		Suggestion string       `json:"suggestion"`
		Today      *jsonResult  `json:"today,omitempty"`
		Suggested  *jsonResult  `json:"suggested,omitempty"`
		Results    []jsonResult `json:"results"`
	}{Alert: o.AlertName, Query: o.Cmp.Query, Op: o.Cmp.Op, Start: o.Start.UTC(), End: o.End.UTC(),
		Step: FormatDuration(o.Step), Series: rep.SeriesCount, Incidents: len(o.Incidents), Suggestion: rep.Suggestion()}
	for i, r := range rep.Results {
		jr := jsonResult{Threshold: r.Threshold, For: FormatDuration(r.For), Alerts: r.Alerts,
			PerWeek: math.Round(r.PerWeek*100) / 100, FiringHours: math.Round(r.FiringHours*100) / 100,
			Today: i == rep.Current, Suggested: i == rep.Recommended}
		if len(o.Incidents) > 0 {
			c, u := r.Caught, r.Unrelated
			jr.Caught, jr.FalseAlarms = &c, &u
			if r.MedianDelay != nil {
				jr.Detected = FormatDuration(r.MedianDelay.Round(time.Second))
			}
		}
		out.Results = append(out.Results, jr)
		if jr.Today {
			cp := jr
			out.Today = &cp
		}
		if jr.Suggested {
			cp := jr
			out.Suggested = &cp
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// writeColumns left-aligns every column (for the summary lines).
func writeColumns(w io.Writer, rows [][]string) {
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
			b.WriteString(c + strings.Repeat(" ", widths[i]-len(c)) + "   ")
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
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
