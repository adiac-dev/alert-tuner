# Reproduce it yourself: the alert-tuner lab

Don't trust the README, check it. This lab runs a real Prometheus on your machine, lets **you** create incidents and noise at times you choose, and then shows whether alert-tuner recommends the setting you'd expect.

Setup takes ~10 minutes. Then it needs a few hours of data with a handful of incidents in it.

## 1. Run Prometheus + node_exporter

**macOS**
```bash
brew install prometheus node_exporter
cp prometheus.yml "$(brew --prefix)/etc/prometheus.yml"
brew services start node_exporter
brew services start prometheus
```

**Linux:** install `prometheus` and `prometheus-node-exporter` from your distro (or the official binaries) and start Prometheus with `--config.file=prometheus.yml`.

Check http://localhost:9090/targets: both targets should be **UP**.

## 2. Create incidents and noise

From this folder, spread these over a few hours, and use the machine normally in between:

```bash
./incident.sh 20 "batch job"            # a real incident: all cores busy for 20 min, logged to incidents.csv
./incident.sh 30 "noisy neighbour" 50   # a partial incident: half the cores
./spike.sh 60                           # noise: a 60s spike, NOT logged
./spike.sh 90
```

You now know the ground truth: `incidents.csv` lists every real incident, and the spikes are noise nobody should be paged for. Ctrl-C aborts a run cleanly: the load stops and nothing is logged.

## 3. Ask alert-tuner

```bash
alert-tuner backtest \
  --prometheus-url http://localhost:9090 \
  --alert HighCPU \
  --expr '100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[1m]))) > 80' \
  --range 24h --incidents incidents.csv
```

**What you should see:** a recommendation that catches every incident in `incidents.csv` and uses a `for:` long enough to ignore your spikes.

## Example result

From the author's run: 4 incidents (2 of them five minutes apart) plus noise spikes, on a MacBook:

```
  Today       > 80          42 alerts/week   caught 4 of 4   2 false alarms
  Suggested   > 88 for 1m   28 alerts/week   caught 4 of 4   0 false alarms

  -> Raise the threshold to 88 and add "for: 1m": 33% fewer pages, no incident missed, detection ~1m slower.
```

Every incident caught, both spikes filtered out, at the cost of one extra minute of detection delay, and the output states that trade-off rather than hiding it.

An earlier run of this lab found a real bug: an alert from one incident was credited to the next one when they were close together. It was fixed in v0.1.1 with a regression test. That's what this lab is for. If your run produces something that looks wrong, please [open an issue](https://github.com/adiac-dev/alert-tuner/issues) with the output and your `incidents.csv`.

## Notes

- With all-or-nothing load (idle vs 100%), every threshold between idle and 100 behaves the same. Use the `percent-of-cores` argument to create partial incidents and see thresholds actually matter.
- Gaps while the laptop sleeps are fine: a missing sample resolves the alert, exactly like in Prometheus.
- Stop the lab with `brew services stop prometheus node_exporter`.
