package tuner

import (
	"fmt"
	"math"
	"math/rand"
	"time"
)

// DemoQuery is the expression the demo pretends to tune.
const DemoQuery = `100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m]))) > 85`

// DemoData generates 30 days of synthetic, deterministic CPU data for three
// nodes ending at `end`, plus the incidents that really happened in it:
//   - a daily load cycle with noise
//   - frequent 1-3 minute spikes above 85% that nobody needs to be paged for
//   - four sharp incidents (91-98% for 25-60 minutes)
//   - one slow burn (86-89% for 90 minutes) that a "just raise the threshold" fix would miss
func DemoData(end time.Time, step time.Duration) ([]Series, []Incident) {
	rng := rand.New(rand.NewSource(42))
	end = end.Truncate(step)
	start := end.Add(-30 * 24 * time.Hour)
	n := int(end.Sub(start)/step) + 1
	instances := []string{"node-a:9100", "node-b:9100", "node-c:9100"}

	type spec struct {
		inst    int
		dayOff  float64
		minutes int
		lo, hi  float64
		name    string
	}
	specs := []spec{
		{0, 3.4, 35, 91, 98, "runaway batch job"},
		{2, 11.7, 60, 91, 98, "memory leak -> GC storm"},
		{1, 15.3, 90, 86, 89, "slow burn: noisy neighbour"},
		{1, 19.2, 25, 91, 98, "bad deploy"},
		{0, 26.5, 45, 91, 98, "hot partition"},
	}

	series := make([]Series, len(instances))
	for i, inst := range instances {
		s := Series{Labels: map[string]string{"instance": inst}, T: make([]int64, n), V: make([]float64, n)}
		spikeLeft, spikeVal := 0, 0.0
		for k := 0; k < n; k++ {
			t := start.Add(time.Duration(k) * step)
			minuteOfDay := float64(t.Hour()*60 + t.Minute())
			v := 45 + 15*math.Sin(2*math.Pi*minuteOfDay/1440-math.Pi/2) + rng.NormFloat64()*4
			if spikeLeft == 0 && rng.Float64() < 8.0/1440 {
				spikeLeft = 1 + rng.Intn(3)
				spikeVal = 86 + rng.Float64()*8
			}
			if spikeLeft > 0 {
				v = spikeVal + rng.Float64() - 0.5
				spikeLeft--
			}
			s.T[k] = t.UnixMilli()
			s.V[k] = math.Max(0, math.Min(100, v))
		}
		series[i] = s
	}

	incidents := make([]Incident, 0, len(specs))
	for _, sp := range specs {
		is := start.Add(time.Duration(sp.dayOff * float64(24*time.Hour))).Truncate(step)
		ie := is.Add(time.Duration(sp.minutes) * time.Minute)
		s := series[sp.inst]
		for k := range s.T {
			t := time.UnixMilli(s.T[k])
			if !t.Before(is) && t.Before(ie) {
				s.V[k] = sp.lo + rng.Float64()*(sp.hi-sp.lo)
			}
		}
		incidents = append(incidents, Incident{
			Name:  fmt.Sprintf("%s on %s", sp.name, instances[sp.inst]),
			Start: is, End: ie,
		})
	}
	return series, incidents
}

// DemoSLOQuery is a single-window burn-rate alert for a 99.9% availability SLO:
// the 1h error ratio divided by the error budget (0.1%), paging at 14.4x.
const DemoSLOQuery = `sum(rate(http_requests_total{code=~"5.."}[1h])) / sum(rate(http_requests_total[1h])) / 0.001 > 14.4`

// DemoSLOThresholds are the burn-rate factors the SLO demo sweeps by default,
// including the multiwindow values from the Google SRE workbook (14.4, 6, 1).
var DemoSLOThresholds = []float64{1, 2, 3, 4, 6, 10, 14.4, 20}

// DemoSLOData generates 30 days of synthetic burn-rate data for one service
// ending at `end`, as the 1h-window query above would return it:
//   - a baseline error ratio around 0.03%
//   - short deploy blips (2-4 minutes at 3-8% errors), about two a day
//   - four incidents, from a hard outage to a slow burn that only a low
//     burn-rate threshold can see
func DemoSLOData(end time.Time, step time.Duration) ([]Series, []Incident) {
	const budget = 0.001
	rng := rand.New(rand.NewSource(7))
	end = end.Truncate(step)
	start := end.Add(-30 * 24 * time.Hour)
	n := int(end.Sub(start)/step) + 1
	window := int(time.Hour / step)

	// raw[k] is the per-step error ratio at start + (k-window)*step.
	raw := make([]float64, n+window)
	blipLeft, blipVal := 0, 0.0
	for k := range raw {
		v := 0.0003 + math.Abs(rng.NormFloat64())*0.0001
		if blipLeft == 0 && rng.Float64() < 2.0/1440 {
			blipLeft = 2 + rng.Intn(3)
			blipVal = 0.03 + rng.Float64()*0.05
		}
		if blipLeft > 0 {
			v = blipVal
			blipLeft--
		}
		raw[k] = v
	}

	specs := []struct {
		dayOff  float64
		minutes int
		ratio   float64
		name    string
	}{
		{4.3, 25, 0.10, "outage: payment provider down"},
		{11.6, 40, 0.03, "bad deploy"},
		{18.2, 180, 0.012, "degraded replica"},
		{25.4, 480, 0.004, "slow burn: retry storm"},
	}
	incidents := make([]Incident, 0, len(specs))
	for _, sp := range specs {
		is := start.Add(time.Duration(sp.dayOff * float64(24*time.Hour))).Truncate(step)
		ie := is.Add(time.Duration(sp.minutes) * time.Minute)
		from := int(is.Sub(start)/step) + window
		to := int(ie.Sub(start)/step) + window
		for k := from; k < to && k < len(raw); k++ {
			raw[k] = sp.ratio * (0.9 + 0.2*rng.Float64())
		}
		incidents = append(incidents, Incident{Name: sp.name + " on checkout", Start: is, End: ie})
	}

	s := Series{Labels: map[string]string{"service": "checkout"}, T: make([]int64, n), V: make([]float64, n)}
	sum := 0.0
	for k := 0; k < window; k++ {
		sum += raw[k]
	}
	for i := 0; i < n; i++ {
		k := i + window
		sum += raw[k] - raw[k-window]
		s.T[i] = start.Add(time.Duration(i) * step).UnixMilli()
		s.V[i] = sum / float64(window) / budget
	}
	return []Series{s}, incidents
}

// DefaultFors are the for: durations tried unless the user picks others.
var DefaultFors = []time.Duration{0, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute}

// DemoScenario is one built-in demo: synthetic history plus the alert to tune.
type DemoScenario struct {
	Name, Query, Description string
	Series                   []Series
	Incidents                []Incident
	Thresholds               []float64 // nil means auto
}

// Demo returns a built-in scenario ("cpu" or "slo") ending at end.
func Demo(scenario string, end time.Time) (DemoScenario, error) {
	switch scenario {
	case "cpu":
		s, inc := DemoData(end, time.Minute)
		return DemoScenario{Name: "HighCPU (demo)", Query: DemoQuery, Series: s, Incidents: inc,
			Description: "30 days of synthetic CPU data for 3 nodes, with 5 known incidents and lots of short spikes."}, nil
	case "slo":
		s, inc := DemoSLOData(end, time.Minute)
		return DemoScenario{Name: "CheckoutErrorBudgetBurn (demo)", Query: DemoSLOQuery, Series: s, Incidents: inc,
			Thresholds:  append([]float64(nil), DemoSLOThresholds...),
			Description: "30 days of synthetic burn-rate data for a 99.9% SLO, with deploy blips and 4 incidents (outage to slow burn)."}, nil
	}
	return DemoScenario{}, fmt.Errorf("scenario must be cpu or slo")
}

// DemoReport runs a scenario with the default settings, as `alert-tuner demo` does.
func DemoReport(scenario string, end time.Time) (Report, []Series, error) {
	d, err := Demo(scenario, end)
	if err != nil {
		return Report{}, nil, err
	}
	cmp, err := ParseComparison(d.Query)
	if err != nil {
		return Report{}, nil, err
	}
	thr := d.Thresholds
	if thr == nil {
		thr = AutoThresholds(d.Series, cmp)
	}
	rep, err := Sweep(d.Series, Options{
		AlertName: d.Name, Cmp: cmp, Thresholds: thr, Fors: append([]time.Duration(nil), DefaultFors...),
		Step: time.Minute, Start: time.UnixMilli(d.Series[0].T[0]).UTC(),
		End:       time.UnixMilli(d.Series[0].T[len(d.Series[0].T)-1]).UTC(),
		Incidents: d.Incidents, Lead: 15 * time.Minute,
	})
	return rep, d.Series, err
}
