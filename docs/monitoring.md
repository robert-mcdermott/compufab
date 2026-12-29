# Monitoring

## What to look at

- **The dashboard** shows every machine, and what is free. **Load** shows how much of what is reserved is really used. If a GPU
  is reserved all day and never busy, ask its user. In both, CPUs are blue, memory is teal and GPUs are orange. Strong colors
  are your own runs, or what is really used. Light ones are other people's runs, or what is only reserved.
- **Disk space:** see [Keep the disk from filling up](storage.md#keep-the-disk-from-filling-up).
- **Monitoring:** Prometheus and similar systems can collect [metrics](#metrics), and warn you.
- **Who did what:** **Audit log** in the portal, or `cfab audit`.
- **Backups:** [one command](backup.md#back-up), which you can run every night. People's workspaces are not in it.
- **[Team apps](team-apps.md#if-something-goes-wrong):** the Apps page shows whether each is running.
- **New versions:** see [Update](backup.md#update). Jobs and apps go on during one.

![The dashboard with what is free, and a card for each machine that shows which runs hold it](images/dashboard.webp "The dashboard")

![The Load view with charts of GPUs, CPUs and memory over 24 hours](images/load.webp "What is reserved, and what is really used")

![A table of actions with the time, the person, the address and what was changed](images/audit.webp "The audit log")

## Metrics

Since release 0.2.0, the server has numbers for a monitoring system such as [Prometheus](https://prometheus.io): how
long runs wait and how long they take to start, how much of the pool is offered, reserved and used, and why runs fail.
To look at them, run `cfab metrics`.

An administrator makes what Prometheus needs to collect them:

```bash
cfab metrics token
```

This prints a few lines to paste below `scrape_configs` in `prometheus.yml`. They contain a token that can read the metrics and
nothing else. It does not expire. Running the command again replaces it.

The metrics name machines, but no people, projects or runs, so everybody with an account may read them too.

| Metric | What it tells |
|---|---|
| `cfab_run_queue_seconds` | How long jobs and apps waited before they got a machine |
| `cfab_run_startup_seconds` | How long it took from there until a job started, or an app answered |
| `cfab_queue_oldest_seconds` | How long the oldest run has been waiting now |
| `cfab_runs` | Jobs and apps that wait, get ready or run |
| `cfab_runs_ended_total` | How many succeeded, failed or were cancelled |
| `cfab_run_failures_total` | How many failed, by [cause](#causes-of-failures) |
| `cfab_runs_requeued_total` | How many started again elsewhere because their machine was lost |
| `cfab_machines`, `cfab_machine_ready` | How many machines are in which state, and whether each takes work |
| `cfab_machine_offered_cpus`, `_reserved_`, `_used_` | CPUs of each ready machine. The same exists for `memory_bytes` and `gpus` |
| `cfab_build_info`, `cfab_start_time_seconds` | The release of the server, and when it started |

Whatever ends in `_total` and the two times count from the last start of the server, as Prometheus expects.

These answer common questions:

| Question | Query |
|---|---|
| How long do 9 of 10 runs wait at most? | `histogram_quantile(0.9, sum by (le) (rate(cfab_run_queue_seconds_bucket[1d])))` |
| How many GPUs are reserved, but idle? | `sum(cfab_machine_reserved_gpus) - sum(cfab_machine_used_gpus)` |
| Why did runs fail today? | `sum by (cause) (increase(cfab_run_failures_total[1d]))` |

And these are worth a warning: `up{job="compufab"} == 0` if the server does not answer, `cfab_machine_ready == 0` for a machine
that takes no work, and `cfab_queue_oldest_seconds > 3600` if someone has been waiting for an hour.

### Causes of failures

| Cause | What happened |
|---|---|
| `exit_code` | The program itself ended with an error |
| `memory`, `disk`, `time_limit` | It needed more than it had asked for |
| `killed` | Something killed it, possibly because it ran out of memory |
| `image` | Its image could not be downloaded |
| `start` | Its container could not be made or started |
| `machine` | The machine was lost, or its owner took it back |
| `other` | The agent on that machine is older than release 0.2.0 and does not say |
