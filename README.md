# alert-tuner

[![ci](https://github.com/adiac-dev/alert-tuner/actions/workflows/ci.yml/badge.svg)](https://github.com/adiac-dev/alert-tuner/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/adiac-dev/alert-tuner)](https://github.com/adiac-dev/alert-tuner/releases)
[![license](https://img.shields.io/github/license/adiac-dev/alert-tuner)](LICENSE)

<p align="center">
  <img src="docs/hero.png" alt="alert-tuner: from 161 to 1.2 alerts per week, still catching 5 of 5 real incidents" width="900">
</p>

**Stop guessing alert thresholds.** alert-tuner replays a Prometheus alerting rule over your real history, tries every combination of threshold and `for:` duration, and shows you which one would have caught your actual incidents with the least noise.

<p align="center">
  <img src="docs/demo.svg" alt="alert-tuner demo running in a terminal" width="900">
</p>

Most thresholds are set by gut feeling (`> 80`? `> 90`? `for: 5m`?), and the team finds out in production whether they were right. Tools like pint tell you *how often* a rule would fire. alert-tuner tells you *which rule to write*, and what each choice costs.

- **Works on any threshold alert:** CPU, latency, queue depth, error ratios, SLO burn rates.
- **One range query**, then pure in-memory simulation, so no extra load on Prometheus.
- **Single static binary, zero dependencies.** Runs fine in air-gapped and regulated environments.
- **Works with** Prometheus, Thanos, Mimir, Cortex and VictoriaMetrics.

## Install

```bash
# macOS / Linux: prebuilt binary
curl -sL "https://github.com/adiac-dev/alert-tuner/releases/latest/download/alert-tuner_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz" | tar xz alert-tuner

# or build from source (Go 1.24+)
go install github.com/adiac-dev/alert-tuner@latest
```

Windows: grab the `.zip` from the [Releases page](https://github.com/adiac-dev/alert-tuner/releases).

**Verify the binary.** Every release is built by GitHub Actions, ships with `checksums.txt`, and has a signed build-provenance attestation:

```bash
gh attestation verify alert-tuner_darwin_arm64.tar.gz -R adiac-dev/alert-tuner
```

## Try it in 10 seconds (no Prometheus needed)

### 1. A noisy CPU alert

```bash
alert-tuner demo
```

30 days of synthetic CPU data for 3 nodes: a daily load cycle, frequent 1–3 minute spikes nobody needs to be woken up for, four sharp incidents and one slow burn. Excerpt of the output:

```
Alerts per week  (rows: threshold, columns: for)
            0s   1m   2m   5m    10m  15m  30m
  > 85    161*  105   52  1.4  [1.2]  1.2  0.9
  > 89.2   101   64   35  0.9    0.9  0.9  0.7
  > 92.8    35   21   13  2.3    0.2    0    0
  > 95.4   9.8  4.4  1.4  0.2      0    0    0

Incidents caught (of 5)  (rows: threshold, columns: for)
          0s  1m  2m  5m  10m  15m  30m
  > 85    5*   5   5   5  [5]    5    4
  > 89.2   5   5   4   4    4    4    3
  > 92.8   4   4   4   4    1    0    0
  > 95.4   4   4   3   1    0    0    0

  * current setting   [x] recommended
```

The instinctive fix, *"just raise the threshold"*, cuts the noise but **starts missing real incidents**, the slow burn first. The real fix here is a `for:` duration. You only see that by replaying history against real incidents.

### 2. An SLO burn-rate alert

Burn-rate alerts are thresholds too: 14.4x or 6x? 5m or 1h window?

```bash
alert-tuner demo --scenario slo
```

30 days of a 99.9% SLO with deploy blips and four incidents, from a hard outage to a slow burn:

<p align="center">
  <img src="docs/slo-burn-rate.png" alt="Burn rate over 30 days: a 14.4x page catches the outage and the bad deploy but misses the degraded replica and the slow burn" width="900">
</p>

```
  Current      > 14.4 for 0s     2 alerts (0.5/week), caught 2/4 incidents
  Recommended  > 4 for 15m      15 alerts (3.5/week), caught 4/4 incidents
```

A single 14.4x page catches only the fast incidents. Catching all four with one alert costs about 3.5 alerts a week. That's why the [SRE workbook](https://sre.google/workbook/alerting-on-slos/) pairs a fast-burn page with a slow-burn ticket, and alert-tuner shows you that trade-off on your own data.

Don't trust synthetic data? **[Reproduce it on a real Prometheus](examples/lab/)** with incidents you create yourself.

## Use it on your data

```bash
alert-tuner sweep \
  --prometheus-url http://prometheus:9090 \
  --rules rules.yml --alert HighCPU \
  --incidents incidents.csv
```

Or tune an expression directly, for example a burn-rate alert:

```bash
alert-tuner sweep \
  --prometheus-url http://prometheus:9090 \
  --alert CheckoutErrorBudgetBurn \
  --expr 'sum(rate(http_requests_total{code=~"5.."}[1h])) / sum(rate(http_requests_total[1h])) / 0.001 > 14.4' \
  --thresholds 1,2,3,6,10,14.4 \
  --incidents incidents.csv
```

`incidents.csv` lists the times something was actually wrong. Pull them from postmortems, your incident tracker, or PagerDuty/Opsgenie history:

```csv
start,end,name
2026-11-03T14:05:00Z,2026-11-03T14:50:00Z,checkout outage
2026-11-17T02:10:00Z,2026-11-17T03:40:00Z,slow burn on db-2
```

No incident list yet? Leave it out, and alert-tuner picks the most sensitive setting that fits a noise budget (`--max-per-week`, default 2). With incidents, the recommendation is much better.

### Flags

| Flag | Default | |
|---|---|---|
| `--rules` + `--alert` | | Read the alert from a Prometheus rules file |
| `--expr 'node_load1 > 4'` | | Tune an expression directly instead |
| `--for 5m` | from rules file | Current `for:` of the alert |
| `--range 30d` | `30d` | How much history to replay |
| `--step 1m` | `1m` | Evaluation interval to simulate (match your rule group) |
| `--thresholds` | `auto` | `auto`, a list `80,85,90`, or a range `80:95:2.5` |
| `--for-values` | `0s,1m,2m,5m,10m,15m,30m` | `for:` durations to try |
| `--incidents` | | CSV of known incidents (`start,end[,name]`, RFC3339) |
| `--lead 15m` | `15m` | An alert this long *before* an incident still counts as catching it |
| `--max-per-week` | `2` | Noise budget when no incidents are given |
| `--format` | `text` | `text`, `markdown` (for PR comments) or `json` (for CI) |
| `--header 'Authorization: Bearer …'` | | Extra HTTP headers, repeatable. Basic auth works via the URL |

## How it works

1. Splits the alert expression into the query and its threshold (`<query> > 85`).
2. Runs **one** range query for the query part, chunked to respect Prometheus' 11k points-per-series limit.
3. For each threshold × `for:` pair, simulates Prometheus' rule evaluation: pending → firing after `for:`, resolved when the series disappears.
4. Scores each pair against your incidents. An incident counts as caught if an alert starts firing during it (or within `--lead` before it), or is already firing when it begins. Alerts that touch no incident are counted as unrelated noise.
5. Recommends the pair that catches the most incidents with the fewest alerts, with ties going to faster detection.

## Limits (for now)

- **One comparison per expression.** The expression must have exactly one top-level comparison against a number (`<query> > 85`, `0.9 < <query>`). Multi-window burn-rate alerts that combine conditions with `and` aren't supported yet, so tune each window's condition with `--expr`.
- **No `keep_firing_for`.** It isn't simulated yet.
- **Standard rules files only.** The rules-file reader covers the standard Prometheus layout (inline, quoted and block-scalar `expr`). For anything unusual, use `--expr` and `--for`.

## Roadmap

- [ ] Multi-window, multi-burn-rate alerts (`and` between conditions)
- [ ] GitHub Action: comment on every PR that changes a rule (*"this change would have fired 47×/week, was 3×"*)
- [ ] Import incidents straight from Alertmanager / PagerDuty / Opsgenie history
- [ ] `keep_firing_for`
- [ ] Grafana-managed alert rules
- [ ] Sweep every alert in a rules file and rank them by noise

## Contributing

Ideas, bug reports and PRs are very welcome. The most useful thing you can do is run it on your own data and [open an issue](https://github.com/adiac-dev/alert-tuner/issues) if the recommendation surprises you, especially if it's wrong.

## License

Apache-2.0
