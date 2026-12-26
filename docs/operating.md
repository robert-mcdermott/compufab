# Running a pool

This is for whoever takes care of a pool: the server, the machines and the people. [Installing](install.md) explains how to set
up the programs, and [Using CompuFab](using.md) is what to give to the people who will use them.

- [From nothing to the first notebook](#from-nothing-to-the-first-notebook)
- [People](#people)
- [Projects and limits](#projects-and-limits)
- [Machines](#machines)
- [Machines with GPUs](#machines-with-gpus)
- [Apps](#apps)
- [Shared storage](#shared-storage)
- [Keeping an eye on it](#keeping-an-eye-on-it)
- [Metrics](#metrics)
- [When something goes wrong](#when-something-goes-wrong)

Most of this can be done in the portal or on the command line, whichever you like better. Commands that begin with `sudo cfab`
run on the machine they are about. All others run anywhere, once you have logged in with `cfab login`.

## From nothing to the first notebook

1. **Choose the server.** Any Linux machine that is always on will do. It needs little, but its disk holds what jobs leave
   behind.
2. **Give it a name** that everyone can look up, such as `fab.example.org`. People and machines keep using the address they
   started with, so changing it later is work.
3. **Get a certificate for that name** that browsers trust. Without one CompuFab works too, but everyone's browser warns them.
4. **Let these through** any firewall. The machines of the pool open no ports at all.

   | From | To the server's ports |
   |---|---|
   | People's browsers | 8443, or the one you choose, and 8500 to 8599 for apps |
   | Machines of the pool | 8443, or the one you choose |

5. **[Install the server](install.md#the-server),** and log in as its first administrator.
6. **Open the portal** with the link that this prints, and choose a password for yourself:

   ```bash
   cfab portal
   ```

7. **[Add a machine](install.md#each-machine-of-the-pool).** It shows up on the dashboard as soon as its agent runs.
8. **Try it as your users will.** Under **Apps**, launch JupyterLab and open it. The first time, the machine downloads about
   400 MB.
9. **Add the first person,** as below.

## People

```bash
cfab users add ann
```

That prints a link for Ann, which works once, within three days. In the portal it is **Add a person** under **People**. Send
them the link and [the guide](using.md).

| To | Run |
|---|---|
| Make a new link, if they forgot their password | `cfab users link ann` |
| Add another administrator | `cfab users add bob --admin` |
| Lock someone out at once, on every device | `cfab users disable ann` |
| Let them back in | `cfab users enable ann` |

Someone who is locked out keeps their files, and their runs go on. Stop those yourself if they should not.

Administrators see everything and can stop everything. They cannot open other people's apps.

**Nobody can sign in any more?** On the server, this makes a new token for the first administrator:

```bash
sudo cfab server token
```

**Your organization has its own sign-in service?** People can use it instead of a password here. It is optional, and takes a
little setting up: see [Signing in with Entra ID or another provider](sign-in.md).

**People who want the command line** can install it [themselves](using.md#the-command-line), without administrator rights.

## Projects and limits

Every run belongs to a project. There is one to begin with, `default`, and everyone you add is in it. More of them are useful if
groups should share the pool fairly, or if one of them must not take all of it:

```bash
cfab projects add imaging --cpus 32 --memory 128GiB --gpus 1
```

```bash
cfab projects join imaging ann
```

When the pool is full, the project that uses the least goes first, and within it the person who uses the least. So you need no
limits for fairness. They are for keeping something free at all times. `cfab projects limit imaging --gpus 2` changes one, and
0 takes it away.

## Machines

**The owner of a machine decides what the pool may use,** on the machine itself. Without that, it offers all CPUs, all but a
tenth of the memory, most of the free disk space and all GPUs:

```bash
sudo cfab agent offer --cpus 8 --memory 32GiB --disk 200GiB
```

The rest is for the machine's own use. Runs never get more, and `cfab agent offer` without options shows what is set.

**Workspaces fill the disk space on offer,** because their files stay when nothing runs. If runs wait and their pages say that
workspaces take up the disk space of a machine, either its owner offers more, or people delete workspaces that they no longer
need. The machine's page shows how much they hold.

**To keep new work away from a machine** there are two ways. What is running goes on in both:

| Who | Command | Back to work |
|---|---|---|
| Its owner, on the machine | `sudo cfab agent pause` | `sudo cfab agent resume` |
| An administrator, from anywhere | `cfab nodes drain lab-1` | `cfab nodes resume lab-1` |

If the owner needs the machine right now, `sudo cfab agent pause --evict` stops all runs on it as well.

**Before you restart or repair a machine,** drain it and wait until the dashboard shows nothing on it. A restart ends the runs
that are still there. Those whose owners allowed it start again by themselves, and the others count as failed.

**To take a machine out for good,** drain it and wait, then:

```bash
cfab nodes remove lab-1
```

If people's workspaces are on it, this refuses, because their files are nowhere else. The machine's page says how many there
are, but not whose. Everyone sees on their own Apps page where theirs are, so ask them to download what they need. With
`--force` it is removed anyway. The files then stay on its disk, in Docker's or Podman's volumes, but CompuFab no longer knows
them.

**Only certain images:** `sudo cfab agent offer --allow-image 'registry.example.org/*'` limits what a machine runs.

## Machines with GPUs

A machine needs three things, and then offers its GPUs by itself:

1. NVIDIA's driver. `nvidia-smi` must work. For the PyTorch notebook, it has to be version 580 or newer.
2. Docker 28.2 or newer, or Podman 5.4 or newer.
3. The [NVIDIA Container
   Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html).

`cfab nodes` then lists each GPU. If one cannot be offered, it says why.

To try one, launch **JupyterLab with a GPU**. The first time, the machine downloads about 5 GB. You can do that before anybody
waits for it, here with Docker:

```bash
sudo docker pull quay.io/jupyter/pytorch-notebook:cuda13-lab-4.7.0
```

**To keep some GPUs for yourself,** name the ones that the pool may use. The first characters of their IDs are enough:

```bash
sudo cfab agent offer --gpu GPU-1a2b3c4d
```

**If runs with a GPU take seconds longer to start,** the GPUs may have fallen asleep. This keeps them awake until the machine
restarts:

```bash
sudo nvidia-smi -pm 1
```

People often find that their files are on a machine without a GPU. [Their guide](using.md#a-notebook-with-a-gpu) tells them what
to do. Shared storage avoids it.

## Apps

People launch only what is in the catalog. CompuFab brings two apps, JupyterLab with and without a GPU. Under **Apps**, an
administrator can add others, and change or remove any.

An app is a container image that serves web pages on one port. It needs no login of its own, because only the person who started
it gets in. This one shows the files in a workspace. Save it as `files.json`:

```json
{
  "title": "File list",
  "description": "Shows the files in a workspace, to look at or download.",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"],
  "port": 8000,
  "workspace": "/workspace",
  "cpus": 0.5,
  "memory": "256MiB",
  "disk": "5GiB",
  "idle_after": "1h"
}
```

```bash
cfab templates set files files.json
```

- **`command`** should make the app listen on 127.0.0.1, where nothing else on the machine can reach it.
- **`workspace`** is the directory in which the app keeps files. Whatever it saves elsewhere is lost. Shared storage works only
  with one at the top, such as `/workspace`.
- **`idle_after`** is how long it may go unused before it is stopped.
- **`image`** should name an exact version. A machine downloads an image once and never looks for a newer one of the same name.

To change an app, get its template with `cfab templates show files`, edit it and set it again. Apps that are running keep the
version they started with.

**Images that need a login** cannot be downloaded by CompuFab. Pull them on each machine yourself, and it uses what is there.

## Shared storage

If several machines have the same network filesystem mounted, people can use it from all of them, and their files are no longer
tied to one machine. Docker or Podman must run as root there. On each such machine, name the directories:

```bash
sudo cfab agent offer --share 'home=/mnt/home/{user}' --share lab=/mnt/lab
```

`{user}` stands for the person's name in CompuFab. The same name on two machines has to mean the same storage.

**The directory that holds everybody's directories,** here `/mnt/home`, must belong to root, and nobody else may write there.
Otherwise people could put a link in place of their own directory, and so reach the rest of the machine. Runs are refused
then, and say why. For the same reason, `{user}` has to come last: `/mnt/home/{user}/data` does not work.

Runs then use the storage as that person, with their numbers on it. Set these once for each person. On a machine that knows
them, `id ann` shows them:

```bash
cfab users identity ann --uid 5001 --gid 5001 --groups 6000
```

From then on, `shared/home` and `shared/lab` are among Ann's workspaces.

## Keeping an eye on it

- **The dashboard** shows every machine, and what is free. **Load** shows how much of what is reserved is really used. If a GPU
  is reserved all day and never busy, ask its user.
- **Disk space:** see [Keep the disk from filling up](install.md#keep-the-disk-from-filling-up).
- **Monitoring:** Prometheus and similar systems can collect [metrics](#metrics), and warn you.
- **Who did what:** **Audit log** in the portal, or `cfab audit`.
- **Backups:** [one command](install.md#back-up), which you can run every night. People's workspaces are not in it.
- **New versions:** see [Update](install.md#update). Jobs and apps go on during one.

## Metrics

The server has numbers for a monitoring system such as [Prometheus](https://prometheus.io): how long runs wait and how long
they take to start, how much of the pool is offered, reserved and used, and why runs fail. To look at them, run `cfab metrics`.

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

## When something goes wrong

| What you see | What to do |
|---|---|
| `cfab login` or `cfab agent join` says that the server "does not answer" | Check the address, and that a firewall lets its port through. `localhost` works only on the server itself |
| Browsers warn about the certificate | [Give the server one that they trust](install.md#the-server) |
| Apps start, but do not open | People's browsers cannot reach ports 8500 to 8599 on the server |
| A machine is offline | On it, `sudo systemctl status cfab-agent` tells whether the agent runs, and `sudo journalctl -u cfab-agent` why not |
| A machine has a problem: "its offer file cannot be read" | `sudo cfab agent offer` says what is wrong with the file |
| A machine "cannot offer its GPUs" | The text after it says what is missing. See [Machines with GPUs](#machines-with-gpus) |
| An app is "Getting ready" for a long time | The machine is still downloading its image, or the app does not answer. Its page shows what it prints |
| "could not download the image" | On the machine, try `sudo docker pull` with the same name. It says more |
| Runs wait although much is free | The run's page says why, machine by machine. Often its workspace is on a machine that is full |
| "Unknown run" on a machine | The server does not know it, for example after [restoring a backup](install.md#what-a-restored-server-does-not-know) |

The server's own messages are in `sudo journalctl -u cfab-server`.
