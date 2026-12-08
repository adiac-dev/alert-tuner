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
