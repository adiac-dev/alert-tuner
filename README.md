# alert-tuner

[![ci](https://github.com/adiac-dev/alert-tuner/actions/workflows/ci.yml/badge.svg)](https://github.com/adiac-dev/alert-tuner/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/adiac-dev/alert-tuner)](https://github.com/adiac-dev/alert-tuner/releases)
[![license](https://img.shields.io/github/license/adiac-dev/alert-tuner)](LICENSE)

**Backtest your Prometheus alerts.** Tell it when things actually broke. It tells you the quietest alert that would have caught them.

**[▶ Try the live demo](https://adiac-dev.github.io/alert-tuner/)**: it runs in your browser, nothing to install.

📖 The story behind it: [Backtest your alerts: why raising the threshold is usually the wrong fix](https://dev.to/adiac-dev/backtest-your-alerts-why-raising-the-threshold-is-usually-the-wrong-fix-59lb)

<p align="center">
  <img src="docs/hero.png" alt="alert-tuner: from 161 to 1.2 alerts per week, still catching 5 of 5 real incidents" width="900">
</p>

Traders don't run a strategy with real money before testing it on past prices. alert-tuner does the same for alerts: before a rule wakes someone at 3am, it replays the rule over your last 30 days and checks it against the incidents you actually had.

<p align="center">
  <img src="docs/demo.svg" alt="alert-tuner demo running in a terminal" width="900">
</p>

```
HighCPU: backtested on 30d of history (5 real incidents)

  Today       > 85           161 alerts/week   caught 5 of 5   684 false alarms
  Suggested   > 85 for 10m   1.2 alerts/week   caught 5 of 5   0 false alarms

  -> Add "for: 10m": 99% fewer pages, no incident missed, detection ~10m slower.
```

## Try it in 10 seconds

**In your browser:** open the [live demo](https://adiac-dev.github.io/alert-tuner/). It's the real backtest engine compiled to WebAssembly, running on synthetic data.

**On your machine** (no Prometheus needed):

```bash
# macOS / Linux
curl -sL "https://github.com/adiac-dev/alert-tuner/releases/latest/download/alert-tuner_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz" | tar xz alert-tuner
./alert-tuner demo

# or build from source (Go 1.24+)
go install github.com/adiac-dev/alert-tuner@latest
```

Windows: grab the `.zip` from the [Releases page](https://github.com/adiac-dev/alert-tuner/releases). Every release is built by GitHub Actions and ships with checksums and a signed build-provenance attestation: `gh attestation verify <file> -R adiac-dev/alert-tuner`.

## Use it on your alert

You need two things: your Prometheus, and a list of **when things actually broke**.

```bash
alert-tuner backtest \
  --prometheus-url http://prometheus:9090 \
  --rules rules.yml --alert HighCPU \
  --incidents incidents.csv
```

`incidents.csv` is a simple list. Pull it from postmortems, your incident tracker, or PagerDuty/Opsgenie history:

```csv
start,end,name
2026-11-03T14:05:00Z,2026-11-03T14:50:00Z,checkout outage
2026-11-17T02:10:00Z,2026-11-17T03:40:00Z,slow burn on db-2
```

Without incidents, alert-tuner still shows how noisy the alert is, but it won't suggest a change: there's nothing to check a change against.

Add `--details` to see every combination it tried, `--ui` to explore them interactively, `--format markdown` for a PR comment, or `--format json` for CI.

## Explore it visually

Add `--ui` to any command to open an interactive view in your browser. It runs locally and nothing leaves your machine:

```bash
alert-tuner demo --ui
alert-tuner backtest --prometheus-url http://prometheus:9090 --rules rules.yml --alert HighCPU --incidents incidents.csv --ui
```

Want to see it first? The [live demo](https://adiac-dev.github.io/alert-tuner/) is this same view, running in your browser.

Filter by what you can live with (pages per week, incidents caught, detection delay, false alarms), click any option to see on a timeline which incidents it would have caught and every page it would have sent, try any threshold and `for:` you like, and copy the result as a ready-to-paste rule.

<p align="center">
  <img src="docs/ui.png" alt="alert-tuner interactive view: today vs suggested, a heatmap of every option tried, filters, and a timeline" width="900">
</p>

## SLO burn-rate alerts

Burn-rate alerts are thresholds too: 14.4x or 6x? Try it:

```bash
alert-tuner demo --scenario slo
```

Or open it in the [live demo](https://adiac-dev.github.io/alert-tuner/?scenario=slo).

<p align="center">
  <img src="docs/slo-burn-rate.png" alt="Burn rate over 30 days: a 14.4x page catches the outage and the bad deploy but misses the degraded replica and the slow burn" width="900">
</p>

```
  Today       > 14.4        0.5 alerts/week   caught 2 of 4   0 false alarms
  Suggested   > 4 for 15m   3.5 alerts/week   caught 4 of 4   10 false alarms
```

A single 14.4x page catches only the fast incidents. Catching all four with one alert costs about 3 more pages a week. That's why the [SRE workbook](https://sre.google/workbook/alerting-on-slos/) pairs a fast-burn page with a slow-burn ticket, and alert-tuner shows you that trade-off on your own data.

On your own data, tune an expression directly:

```bash
alert-tuner backtest \
  --prometheus-url http://prometheus:9090 \
  --alert CheckoutErrorBudgetBurn \
  --expr '(sum(rate(http_requests_total{code=~"5.."}[1h])) or vector(0)) / sum(rate(http_requests_total[1h])) / 0.001 > 14.4' \
  --incidents incidents.csv
```

The `or vector(0)` matters: without it, an error ratio has *no data* (not 0) whenever there were no errors.

Don't trust synthetic data? **[Reproduce it on a real Prometheus](examples/lab/)** with incidents you create yourself.

## Why alert-tuner

- **Works on any threshold alert:** CPU, latency, queue depth, error ratios, SLO burn rates.
- **Light on Prometheus:** one range query, then everything runs in memory.
- **Single static binary, zero dependencies.** Runs fine in air-gapped and regulated environments.
- **Works with** Prometheus, Thanos, Mimir, Cortex and VictoriaMetrics.

## Flags

| Flag | |
|---|---|
| `--prometheus-url` | Your Prometheus (or env `PROMETHEUS_URL`) |
| `--rules` + `--alert` | Read the alert from a rules file |
| `--expr` | …or pass the expression directly |
| `--for` | The alert's current `for:` (if not in a rules file) |
| `--incidents` | CSV of times things actually broke |
| `--range` | How much history to backtest on (default `30d`) |
| `--details` | Show every option tried |
| `--ui` | Open the interactive view in your browser |
| `--format` | `text`, `markdown` or `json` |

Fine-tuning (`--thresholds`, `--for-values`, `--step`, `--lead`, auth `--header`…): run `alert-tuner backtest --help-advanced`.

## How it works

1. Splits the alert into the query and its threshold (`<query> > 85`).
2. Fetches the query's history with **one** range query.
3. Replays Prometheus' rule evaluation (pending → firing after `for:`) for many thresholds and `for:` values.
4. Checks each one against your incidents. An incident counts as caught if an alert starts firing during it (or up to 15 minutes before it), or is already firing when it starts. Alerts that touch no incident are false alarms.
5. Suggests the rule that catches the most incidents with the fewest pages, and tells you what it costs, for example slower detection.

## Limits (for now)

- **One comparison per alert:** `<query> > 85` works. Multi-window burn-rate alerts that combine conditions with `and` aren't supported yet, so backtest each window's condition with `--expr`.
- **No `keep_firing_for`:** it isn't simulated yet.

## Roadmap

- [ ] Multi-window, multi-burn-rate alerts (`and` between conditions)
- [ ] GitHub Action: comment on every PR that changes a rule
- [ ] Import incidents straight from Alertmanager / PagerDuty / Opsgenie
- [ ] Backtest every alert in a rules file and rank them by noise
- [x] Interactive view (`--ui`)
- [x] Live demo in the browser (WebAssembly)

## Contributing

The most useful thing you can do is run it on your own data and [open an issue](https://github.com/adiac-dev/alert-tuner/issues) if the suggestion surprises you, especially if it's wrong.

## License

Apache-2.0
