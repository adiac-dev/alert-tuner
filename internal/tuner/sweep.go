package tuner

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

// Incident is a known real problem the alert is supposed to catch.
type Incident struct {
	Name       string
	Start, End time.Time
}

// Options configures a sweep.
type Options struct {
	AlertName  string
	Cmp        Comparison
	CurrentFor time.Duration
	Thresholds []float64
	Fors       []time.Duration
	Step       time.Duration
	Start, End time.Time
	Incidents  []Incident
	Lead       time.Duration // an alert this long before an incident still counts as catching it
	MaxPerWeek float64       // noise budget used when no incidents are given
}

// Result is the simulated outcome of one (threshold, for) combination.
type Result struct {
	Threshold   float64
	For         time.Duration
	Alerts      int
	PerWeek     float64
	FiringHours float64
	Unrelated   int // alerts that overlap no incident window (only with incidents)
	Caught      int
	MedianDelay *time.Duration
	Current     bool
}

// Report is the full outcome of a sweep.
type Report struct {
	Options     Options
	SeriesCount int
	Results     []Result
	Current     int
	Recommended int
	Reason      string
}

// Episode is one simulated firing of the alert for one series.
type Episode struct {
	Series     string
	Start, End int64 // unix ms: when it started firing, when it resolved
}

type run struct{ a, b int64 }

// conditionRuns returns contiguous stretches (on the evaluation grid) where the
// comparison holds. A missing sample means the series was absent at that
// evaluation, which resolves the alert just like Prometheus does.
func conditionRuns(s Series, cmp Comparison, thr float64, stepMs int64) []run {
	var out []run
	in := false
	var cur run
	for i, t := range s.T {
		ok := cmp.Holds(s.V[i], thr)
		if ok && in && t-cur.b <= stepMs*3/2 {
			cur.b = t
			continue
		}
		if in {
			out = append(out, cur)
			in = false
		}
		if ok {
			cur = run{t, t}
			in = true
		}
	}
	if in {
		out = append(out, cur)
	}
	return out
}

// episodesFromRuns applies Prometheus' pending -> firing semantics: an alert
// becomes active at the first evaluation where the condition holds and fires at
// the first evaluation at least `for` later while still active.
func episodesFromRuns(key string, runs []run, forDur time.Duration, stepMs int64) []Episode {
	forMs := forDur.Milliseconds()
	k := int64(0)
	if forMs > 0 {
		k = (forMs + stepMs - 1) / stepMs
	}
	var out []Episode
	for _, r := range runs {
		fire := r.a + k*stepMs
		if fire <= r.b {
			out = append(out, Episode{Series: key, Start: fire, End: r.b + stepMs})
		}
	}
	return out
}

// Simulate returns the episodes one configuration would have produced.
func Simulate(series []Series, cmp Comparison, thr float64, forDur, step time.Duration) []Episode {
	stepMs := step.Milliseconds()
	var out []Episode
	for _, s := range series {
		out = append(out, episodesFromRuns(s.Key(), conditionRuns(s, cmp, thr, stepMs), forDur, stepMs)...)
	}
	return out
}

// AutoThresholds proposes candidate thresholds from the distribution of the
// query's values, focused on the tail that matters for the comparison.
func AutoThresholds(series []Series, cmp Comparison) []float64 {
	var vals []float64
	for _, s := range series {
		for _, v := range s.V {
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				vals = append(vals, v)
			}
		}
	}
	out := []float64{cmp.Threshold}
	if len(vals) == 0 || cmp.Direction() == 0 {
		return out
	}
	sort.Float64s(vals)
	// Alerts live in the tail of the distribution, so sample it there...
	qs := []float64{0.95, 0.99, 0.995, 0.999, 0.9995, 0.9999}
	if cmp.Direction() < 0 {
		for i := range qs {
			qs[i] = 1 - qs[i]
		}
	}
	for _, q := range qs {
		idx := int(math.Round(q * float64(len(vals)-1)))
		out = append(out, roundSig(vals[idx], 3))
	}
	// ...and around the threshold the team already chose.
	if cmp.Threshold != 0 {
		for _, f := range []float64{0.9, 0.95, 1.05, 1.1} {
			out = append(out, roundSig(cmp.Threshold*f, 3))
		}
	}
	// When the tail is saturated (e.g. CPU pinned at 100% during incidents) the
	// quantiles collapse onto one value, so also step evenly from the current
	// threshold towards the extreme the data actually reaches.
	minV, maxV := vals[0], vals[len(vals)-1]
	if cmp.Direction() > 0 && cmp.Threshold < maxV {
		for _, f := range []float64{0.2, 0.4, 0.6, 0.8} {
			out = append(out, roundSig(cmp.Threshold+f*(maxV-cmp.Threshold), 3))
		}
	}
	if cmp.Direction() < 0 && cmp.Threshold > minV {
		for _, f := range []float64{0.2, 0.4, 0.6, 0.8} {
			out = append(out, roundSig(cmp.Threshold-f*(cmp.Threshold-minV), 3))
		}
	}
	// Drop thresholds no sample can ever cross: they are rows of zeros.
	var usable []float64
	for _, t := range uniqSorted(out) {
		if t == cmp.Threshold || cmp.Holds(maxV, t) || cmp.Holds(minV, t) {
			usable = append(usable, t)
		}
	}
	return thin(usable, cmp.Threshold)
}

// thin removes candidates that sit almost on top of each other (e.g. 87.6 and
// 87.8), which only add near-identical rows. The current threshold always stays.
func thin(sorted []float64, current float64) []float64 {
	if len(sorted) < 3 {
		return sorted
	}
	minGap := (sorted[len(sorted)-1] - sorted[0]) * 0.02
	var out []float64
	for _, t := range sorted {
		if len(out) == 0 || t-out[len(out)-1] >= minGap {
			out = append(out, t)
			continue
		}
		if t == current {
			out[len(out)-1] = t // keep the current threshold over its neighbour
		}
	}
	// the current threshold may now crowd the next value; drop that one
	for i := 0; i+1 < len(out); i++ {
		if out[i] == current && out[i+1]-out[i] < minGap {
			out = append(out[:i+1], out[i+2:]...)
		}
	}
	return out
}

func roundSig(v float64, sig int) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', sig, 64), 64)
	return f
}

func uniqSorted(v []float64) []float64 {
	sort.Float64s(v)
	out := v[:0]
	for i, x := range v {
		if i == 0 || x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

func uniqDurations(v []time.Duration) []time.Duration {
	sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
	out := v[:0]
	for i, x := range v {
		if i == 0 || x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

// Sweep simulates every (threshold, for) combination and picks a recommendation.
func Sweep(series []Series, opt Options) (Report, error) {
	if opt.Step <= 0 {
		return Report{}, fmt.Errorf("step must be positive")
	}
	if !opt.End.After(opt.Start) {
		return Report{}, fmt.Errorf("end must be after start")
	}
	thresholds := append([]float64{opt.Cmp.Threshold}, opt.Thresholds...)
	if opt.Cmp.Direction() == 0 {
		thresholds = []float64{opt.Cmp.Threshold}
	}
	thresholds = uniqSorted(thresholds)
	fors := uniqDurations(append([]time.Duration{opt.CurrentFor}, opt.Fors...))
	opt.Thresholds, opt.Fors = thresholds, fors

	stepMs := opt.Step.Milliseconds()
	weeks := opt.End.Sub(opt.Start).Hours() / (24 * 7)

	rep := Report{Options: opt, SeriesCount: len(series), Current: -1}
	for _, thr := range thresholds {
		perSeries := make([][]run, len(series))
		keys := make([]string, len(series))
		for i, s := range series {
			perSeries[i] = conditionRuns(s, opt.Cmp, thr, stepMs)
			keys[i] = s.Key()
		}
		for _, f := range fors {
			var eps []Episode
			for i := range series {
				eps = append(eps, episodesFromRuns(keys[i], perSeries[i], f, stepMs)...)
			}
			r := evaluate(eps, opt, weeks)
			r.Threshold, r.For = thr, f
			r.Current = thr == opt.Cmp.Threshold && f == opt.CurrentFor
			if r.Current {
				rep.Current = len(rep.Results)
			}
			rep.Results = append(rep.Results, r)
		}
	}
	rep.Recommended, rep.Reason = recommend(rep.Results, opt)
	return rep, nil
}

func evaluate(eps []Episode, opt Options, weeks float64) Result {
	r := Result{Alerts: len(eps)}
	if weeks > 0 {
		r.PerWeek = float64(len(eps)) / weeks
	}
	var firingMs int64
	for _, e := range eps {
		firingMs += e.End - e.Start
	}
	r.FiringHours = float64(firingMs) / 3.6e6
	if len(opt.Incidents) == 0 {
		return r
	}

	type window struct{ a, b int64 }
	wins := make([]window, len(opt.Incidents))
	for i, inc := range opt.Incidents {
		wins[i] = window{inc.Start.Add(-opt.Lead).UnixMilli(), inc.End.UnixMilli()}
	}
	overlaps := func(e Episode, w window) bool { return e.Start <= w.b && e.End > w.a }

	for _, e := range eps {
		related := false
		for _, w := range wins {
			if overlaps(e, w) {
				related = true
				break
			}
		}
		if !related {
			r.Unrelated++
		}
	}
	// An incident is caught when an alert starts firing inside its window
	// (lead time before it, or while it lasts), or is already firing when it
	// begins. Merely overlapping the lead window is not enough: an alert left
	// over from an earlier incident that resolved before this one started did
	// not warn anyone about it.
	leadMs := opt.Lead.Milliseconds()
	var delays []time.Duration
	for i, inc := range opt.Incidents {
		start := inc.Start.UnixMilli()
		best := int64(math.MaxInt64)
		for _, e := range eps {
			var d int64
			switch {
			case e.Start >= wins[i].a && e.Start <= wins[i].b:
				d = e.Start - start
			case e.Start < wins[i].a && e.End > start:
				d = -leadMs // already firing when the incident began
			default:
				continue
			}
			if d < best {
				best = d
			}
		}
		if best != math.MaxInt64 {
			r.Caught++
			delays = append(delays, time.Duration(best)*time.Millisecond)
		}
	}
	if len(delays) > 0 {
		sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
		m := delays[len(delays)/2]
		if len(delays)%2 == 0 {
			m = (delays[len(delays)/2-1] + delays[len(delays)/2]) / 2
		}
		r.MedianDelay = &m
	}
	return r
}

func delayOrInf(d *time.Duration) time.Duration {
	if d == nil {
		return time.Duration(math.MaxInt64)
	}
	return *d
}

func recommend(rs []Result, opt Options) (int, string) {
	if len(rs) == 0 {
		return -1, "no results"
	}
	best := -1
	if len(opt.Incidents) > 0 {
		maxCaught := 0
		for _, r := range rs {
			if r.Caught > maxCaught {
				maxCaught = r.Caught
			}
		}
		for i, r := range rs {
			if r.Caught != maxCaught {
				continue
			}
			if best < 0 || better(r, rs[best], opt) {
				best = i
			}
		}
		return best, fmt.Sprintf("catches the most incidents (%d/%d) with the fewest alerts", maxCaught, len(opt.Incidents))
	}

	// No incidents: most sensitive setting that fits the noise budget.
	for i, r := range rs {
		if r.PerWeek > opt.MaxPerWeek {
			continue
		}
		if best < 0 || r.Alerts > rs[best].Alerts ||
			(r.Alerts == rs[best].Alerts && (r.For < rs[best].For ||
				(r.For == rs[best].For && sensitivityKey(r, opt) < sensitivityKey(rs[best], opt)))) {
			best = i
		}
	}
	if best >= 0 {
		return best, fmt.Sprintf("most sensitive setting within the noise budget of %s alerts/week (add --incidents for a much better recommendation)", fmtNum(opt.MaxPerWeek))
	}
	for i, r := range rs {
		if best < 0 || r.Alerts < rs[best].Alerts || (r.Alerts == rs[best].Alerts && r.For < rs[best].For) {
			best = i
		}
	}
	return best, fmt.Sprintf("nothing fits the noise budget of %s alerts/week; this is the quietest option in the grid", fmtNum(opt.MaxPerWeek))
}

func better(a, b Result, opt Options) bool {
	if a.Alerts != b.Alerts {
		return a.Alerts < b.Alerts
	}
	if da, db := delayOrInf(a.MedianDelay), delayOrInf(b.MedianDelay); da != db {
		return da < db
	}
	if a.For != b.For {
		return a.For < b.For
	}
	return math.Abs(a.Threshold-opt.Cmp.Threshold) < math.Abs(b.Threshold-opt.Cmp.Threshold)
}

func sensitivityKey(r Result, opt Options) float64 {
	return float64(opt.Cmp.Direction()) * r.Threshold
}
