package tuner

import (
	"math"
	"time"
)

// Inspection explains one setting: every alert it would have fired and what
// happened to every incident. It powers the UI's timeline.
type Inspection struct {
	Result
	Alerts    []InspectedAlert
	Incidents []InspectedIncident
}

// InspectedAlert is one simulated firing.
type InspectedAlert struct {
	Series     string
	Start, End int64 // unix ms
	FalseAlarm bool
}

// InspectedIncident is one known incident and whether this setting caught it.
type InspectedIncident struct {
	Incident
	Caught bool
	Delay  time.Duration // only meaningful when Caught
}

// Inspect simulates any threshold/for pair, not only the ones in the grid.
func Inspect(series []Series, opt Options, thr float64, forDur time.Duration) Inspection {
	eps := Simulate(series, opt.Cmp, thr, forDur, opt.Step)
	weeks := opt.End.Sub(opt.Start).Hours() / (24 * 7)
	res := evaluate(eps, opt, weeks)
	res.Threshold, res.For = thr, forDur
	res.Current = thr == opt.Cmp.Threshold && forDur == opt.CurrentFor

	in := Inspection{Result: res}
	rel := related(eps, opt)
	for i, e := range eps {
		in.Alerts = append(in.Alerts, InspectedAlert{
			Series: e.Series, Start: e.Start, End: e.End,
			FalseAlarm: len(opt.Incidents) > 0 && !rel[i],
		})
	}
	for i, d := range incidentDelays(eps, opt) {
		ii := InspectedIncident{Incident: opt.Incidents[i]}
		if d != nil {
			ii.Caught, ii.Delay = true, *d
		}
		in.Incidents = append(in.Incidents, ii)
	}
	return in
}

// SeriesView is a downsampled series for plotting.
type SeriesView struct {
	Key string
	T   []int64
	V   []float64
}

// Downsample reduces each series to at most maxPoints buckets, keeping the
// value that matters for the alert in each bucket (the max for ">" alerts,
// the min for "<"), so peaks that would fire are never smoothed away.
// With more than maxSeries series it returns a single envelope across all.
func Downsample(series []Series, cmp Comparison, maxPoints, maxSeries int) (views []SeriesView, envelope bool) {
	if len(series) == 0 {
		return nil, false
	}
	pick := func(a, b float64) float64 {
		if math.IsNaN(a) {
			return b
		}
		if math.IsNaN(b) {
			return a
		}
		if cmp.Direction() < 0 {
			return math.Min(a, b)
		}
		return math.Max(a, b)
	}
	var t0, t1 int64 = math.MaxInt64, math.MinInt64
	for _, s := range series {
		if len(s.T) == 0 {
			continue
		}
		if s.T[0] < t0 {
			t0 = s.T[0]
		}
		if s.T[len(s.T)-1] > t1 {
			t1 = s.T[len(s.T)-1]
		}
	}
	if t0 > t1 {
		return nil, false
	}
	width := (t1 - t0) / int64(maxPoints)
	if width < 1 {
		width = 1
	}
	bucketize := func(srcs []Series, key string) SeriesView {
		n := int((t1-t0)/width) + 1
		vals := make([]float64, n)
		seen := make([]bool, n)
		for i := range vals {
			vals[i] = math.NaN()
		}
		for _, s := range srcs {
			for i, t := range s.T {
				b := int((t - t0) / width)
				vals[b] = pick(vals[b], s.V[i])
				seen[b] = true
			}
		}
		v := SeriesView{Key: key}
		for b := 0; b < n; b++ {
			if seen[b] && !math.IsNaN(vals[b]) && !math.IsInf(vals[b], 0) {
				v.T = append(v.T, t0+int64(b)*width)
				v.V = append(v.V, vals[b])
			}
		}
		return v
	}
	if len(series) > maxSeries {
		return []SeriesView{bucketize(series, "envelope of all series")}, true
	}
	for _, s := range series {
		views = append(views, bucketize([]Series{s}, s.Key()))
	}
	return views, false
}

// Window returns the part of each series between from and to (unix ms), so a
// zoomed-in view can be drawn at full resolution.
func Window(series []Series, from, to int64) []Series {
	out := make([]Series, 0, len(series))
	for _, s := range series {
		w := Series{Labels: s.Labels}
		for i, t := range s.T {
			if t >= from && t <= to {
				w.T = append(w.T, t)
				w.V = append(w.V, s.V[i])
			}
		}
		out = append(out, w)
	}
	return out
}
