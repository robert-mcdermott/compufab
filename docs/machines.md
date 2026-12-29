# Machines

Every machine of a pool runs an agent. It connects out to the server and opens no port.

## Add one

In the portal, **Add a machine** on the dashboard shows two commands to paste on it.
[Installing](install.md#each-machine-of-the-pool) explains them.

![A dialog with the command that installs CompuFab and the one that lets the machine join](images/add-machine.webp "Adding a machine")

## What the pool may use

**The owner of a machine decides what the pool may use,** on the machine itself. Without that, it offers all CPUs, all but a
tenth of the memory, most of the free disk space and all GPUs:

```bash
sudo cfab agent offer --cpus 8 --memory 32GiB --disk 200GiB
```

The rest is for the machine's own use. Runs never get more, and `cfab agent offer` without options shows what is set.

**Workspaces fill the disk space on offer,** because their files stay when nothing runs. If runs wait and their pages say that
workspaces take up the disk space of a machine, either its owner offers more, or people delete workspaces that they no longer
need. The machine's page shows how much they hold.

![The page of the machine gpu-1, with bars for its CPUs and memory and a table of the runs on it](images/machine.webp "A machine, and what runs on it")

## Lend it only at some hours

**A workstation can take work at night and give itself back in the morning.** Its owner sets the hours on the machine:

```bash
sudo cfab agent offer --hours 18:00-08:00 --hours sat,sun
```

This one takes work every night and all weekend. `--hours 'mon-fri 18:00-08:00'` would mean five nights, the last from Friday
to Saturday, because the days say when the hours begin. They follow the machine's own clock, also when that changes for summer.
After you have changed its time zone, restart the agent. `--hours always` takes the hours away again.

**When the hours end, no new work comes, and what is running may finish.** That can take a while, above all for notebooks and
for jobs without a time limit. If you need the whole machine back on time, have the work stopped:

```bash
sudo cfab agent offer --at-end stop --warn 30m
```

Then the machine takes no new work in the last 30 minutes, and the portal tells the people whose work still runs there.
Without `--warn`, that is 15 minutes. At the end of the hours their work is stopped. Jobs whose owners allowed it start again on
another machine, or here in the evening. The others count as failed. Files in workspaces stay.

| To | Command |
|---|---|
| See the hours, and what they mean right now | `sudo cfab agent offer` |
| Take the machine back at once | `sudo cfab agent pause --evict` |
| Go back to the hours after that | `sudo cfab agent resume` |
| Lend it all day too while you are on vacation | `sudo cfab agent resume --for 7d` |

The dashboard shows until when such a machine is lent, or when it is back. A run that needs that machine, for example because
its workspace is there, says so on its page and waits.

## Macs

A Mac runs jobs and apps in Linux containers. Leave out `sudo` in all commands. The agent runs for as long as its terminal is
open and the Mac is awake.

**A Mac offers less than it has,** because Docker and Podman run containers in a virtual machine, which gets only a part of the
Mac's CPUs and memory. The dashboard shows the size of that one. This is how to make it larger with Podman, when nothing is
running:

```bash
podman machine stop
```

```bash
podman machine set --cpus 8 --memory 12288
```

```bash
podman machine start
```

The memory is in MiB. If `podman machine list` shows another name than `podman-machine-default`, add that name to each command.
With Docker Desktop, the same is in its settings, under **Resources**. The dashboard shows the new size within a minute.

Containers cannot use a Mac's GPU.

## Pause, repair or remove one

**To keep new work away from a machine** there are two ways. What is running goes on in both:

| Who | Command | Back to work |
|---|---|---|
| Its owner, on the machine | `sudo cfab agent pause` | `sudo cfab agent resume` |
| An administrator, from anywhere | `cfab nodes drain lab-1` | `cfab nodes resume lab-1` |

If the owner needs the machine right now, `sudo cfab agent pause --evict` stops all runs on it as well.

**Before you restart or repair a machine,** drain it and wait until the dashboard shows nothing on it. A restart ends the runs
that are still there. Those whose owners allowed it start again by themselves, and the others count as failed.

[Team apps](team-apps.md) that keep files stay on a drained machine, because their files are only there. The machine's page
lists them. Stop them first, and start them again afterwards.

**To take a machine out for good,** drain it and wait, then:

```bash
cfab nodes remove lab-1
```

If people's workspaces are on it, this refuses, because their files are nowhere else. The machine's page says how many there
are, but not whose. Everyone sees on their own Apps page where theirs are, so ask them to download what they need. With
`--force` it is removed anyway. The files then stay on its disk, in Docker's or Podman's volumes, but CompuFab no longer knows
them.

**Only certain images:** `sudo cfab agent offer --allow-image 'registry.example.org/*'` limits what a machine runs.

## GPUs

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

People often find that their files are on a machine without a GPU. [Their guide](notebooks.md#a-notebook-with-a-gpu)
tells them what to do. Shared storage avoids it.
