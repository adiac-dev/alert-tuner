# alert-tuner

**Stop guessing alert thresholds.** `alert-tuner` replays a Prometheus alerting rule over your real history, tries every combination of threshold and `for:` duration, and tells you which one would have caught your actual incidents with the least noise.

```
  Current      > 85 for 0s     692 alerts (161/week), caught 5/5 incidents, 684 unrelated
  Recommended  > 85 for 10m      5 alerts (1.2/week), caught 5/5 incidents, 0 unrelated
               -99% alerts, same incident coverage.
```

Every team writes `> 80` or `> 90` and `for: 5m` by gut feeling, then lives with the pager noise. Existing tools tell you *how often a rule would fire*. alert-tuner tells you *which rule to write*.

## Try it in 10 seconds (no Prometheus needed)

```bash
# macOS / Linux: download the binary, no Go needed
curl -sL "https://github.com/adiac-dev/alert-tuner/releases/latest/download/alert-tuner_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz" | tar xz alert-tuner
./alert-tuner demo

# or, with Go installed
go install github.com/adiac-dev/alert-tuner@latest
```
Windows: grab the `.zip` from the [Releases page](https://github.com/adiac-dev/alert-tuner/releases).

### Verify the binary

Every release is built by GitHub Actions and has a signed build-provenance attestation:

```bash
gh attestation verify alert-tuner_darwin_arm64.tar.gz -R adiac-dev/alert-tuner
```

The demo uses 30 days of synthetic CPU data for 3 nodes: a daily load cycle, frequent 1–3 minute spikes nobody needs to be woken up for, four sharp incidents and one slow burn.

Don't trust the demo? **[Reproduce it on a real Prometheus](examples/lab/)** with incidents you create yourself.
```

Alerts per week  (rows: threshold, columns: for)
            0s   1m   2m   5m    10m  15m  30m
  > 76.5   162  105   52  1.4    1.2  1.2  0.9
  > 85    161*  105   52  1.4  [1.2]  1.2  0.9
  > 89.2   101   64   35  0.9    0.9  0.9  0.7
  > 91.1    62   38   19  1.6    1.4  0.7  0.5
  > 94      15  6.8  3.3  0.9    0.2    0    0

Incidents caught (of 5)  (rows: threshold, columns: for)
          0s  1m  2m  5m  10m  15m  30m
  > 76.5   5   5   5   5    5    5    4
  > 85    5*   5   5   5  [5]    5    4
  > 89.2   5   5   4   4    4    4    3
  > 91.1   5   5   4   4    4    3    2
  > 94     4   4   4   2    1    0    0

  * current setting   [x] recommended
```

### SLO burn-rate alerts

Burn-rate alerts are thresholds too: 14.4x or 6x? 5m or 1h window? Try:

```bash
alert-tuner demo --scenario slo

Look at the bottom rows: the instinctive fix, *"just raise the threshold to 94"*, cuts noise but **misses the slow-burn incident**. The real fix is a `for:` duration. That's the kind of thing you only see when you replay history against real incidents.

## Use it on your data

```bash
alert-tuner sweep \
  --prometheus-url http://prometheus:9090 \
  --rules rules.yml --alert HighCPU \
  --incidents incidents.csv
```

`incidents.csv` lists the times something was actually wrong (from postmortems, your incident tracker, PagerDuty/Opsgenie history):

```csv
start,end,name
2026-11-03T14:05:00Z,2026-11-03T14:50:00Z,checkout outage
2026-11-17T02:10:00Z,2026-11-17T03:40:00Z,slow burn on db-2
```

No incident list yet? Leave it out and alert-tuner picks the most sensitive setting that fits a noise budget (`--max-per-week`, default 2). With incidents, the recommendation is much better.

### Useful flags

| Flag | Default | |
|---|---|---|
| `--expr 'node_load1 > 4'` | | Tune an expression directly instead of `--rules/--alert` |
| `--for 5m` | from rules file | Current `for:` of the alert |
| `--range 30d` | `30d` | How much history to replay |
| `--step 1m` | `1m` | Evaluation interval to simulate (match your rule group) |
| `--thresholds` | `auto` | `auto`, a list `80,85,90`, or a range `80:95:2.5` |
| `--for-values` | `0s,1m,2m,5m,10m,15m,30m` | `for:` durations to try |
| `--lead 15m` | `15m` | An alert this long *before* an incident still counts as catching it |
| `--format` | `text` | `text`, `markdown` (for PR comments) or `json` (for CI) |
| `--header 'Authorization: Bearer …'` | | Extra HTTP headers, repeatable. Basic auth works via the URL |

Works with any Prometheus-compatible query API: Prometheus, Thanos, Mimir, Cortex, VictoriaMetrics.

## How it works

1. Splits the alert expression into the query and its threshold (`<query> > 85`).
2. Runs **one** range query for the query part (chunked to respect Prometheus' 11k points limit).
3. For each threshold × `for:` pair, simulates Prometheus' rule evaluation: pending → firing after `for:`, resolved when the series disappears. That's pure in-memory work, so sweeping 100 combinations costs no extra load on Prometheus.
4. Scores each pair: alerts per week, firing hours, incidents caught, alerts unrelated to any incident, median detection delay.
5. Recommends the pair that catches the most incidents with the fewest alerts (ties go to faster detection).

It is a single static binary with **zero dependencies**, so it runs fine in air-gapped and regulated environments.

## Limits (for now)

- The expression must have exactly one top-level comparison against a number (`<query> > 85`, `0.9 < <query>`). Rules combined with `and`/`or`/`unless` can be tuned by passing the comparison you care about with `--expr`.
- `keep_firing_for` is not simulated yet.
- The rules-file reader covers the standard Prometheus layout (inline, quoted and block-scalar `expr`). For anything unusual, use `--expr` and `--for`.

## Roadmap

- [ ] GitHub Action: comment on every PR that changes a rule (*"this change would have fired 47×/week, was 3×"*)
- [ ] Import incidents straight from Alertmanager / PagerDuty / Opsgenie history
- [ ] `keep_firing_for` and multi-condition rules
- [ ] Grafana-managed alert rules
- [ ] Sweep every alert in a rules file and rank them by noise

Ideas and bug reports are very welcome. Open an issue, especially if you run it on real data and the recommendation surprises you.

## License

Apache-2.0
