# What CompuFab is

Most labs and small teams have more computers than they think: a GPU server, a few workstations, machines that a finished
project left behind. Each has its own accounts, and nobody knows which one is free. CompuFab makes one pool of them. People open
notebooks and run jobs from one web portal, and CompuFab finds a machine with room.

![The dashboard with what is free, and a card for each machine that shows which runs hold it](images/dashboard.webp "Everything the pool has, and who uses it")

## The parts

- **The server** is one program on one machine. It has the portal, the queue, people's accounts and the results of jobs.
- **An agent** runs on each machine of the pool. It starts containers there, with Docker or Podman. It connects out to the
  server, so the machine needs no open port and no fixed address.
- **The portal** is all that most people see. The command line does the same things.

It is a single program of about 15 MB, `cfab`, without a database or a cluster to look after.

## The words it uses

| Word | Meaning |
|---|---|
| Machine, or node | A computer that runs the agent |
| Offer | What the owner of a machine lets the pool use. The rest is kept for the machine itself |
| Run | One container that someone started, with the CPUs, memory and GPUs it asked for |
| Job | A run that ends by itself, such as training a model |
| App | A run that serves a web page until someone stops it, such as JupyterLab |
| Team app | An app that a whole project uses, such as a wiki. It [stays at one address](team-apps.md) and keeps running |
| Workspace | A place for files that stay when a run ends |
| Project | A group of people, perhaps with a limit on what they may use at once |

## What happens to a run

1. **You ask** for an image, a command, and how many CPUs, how much memory and how many GPUs it needs.
2. **It gets a machine** on which all of that is free. If there is none, it waits in line, and its page says what for.
3. **It has what it asked for,** alone, until it ends. It can never take more than that.
4. **You get the results** from the portal, whichever machine did the work.

A run goes on when the server restarts, when the agent restarts, or when the network between them fails.

## When it fits, and when not

| It is made for | It is not made for |
|---|---|
| One lab, group or company, with up to about 100 machines | Renting out machines to strangers. Containers are not a strong enough wall for that |
| Work that fits on one machine | One program that spans several machines, or a pool that acts like one large memory |
| Machines that belong to people who want them back at times | Hundreds of machines, or services that must never stop. Kubernetes does that |
| Linux machines, with or without NVIDIA GPUs | GPUs from AMD, Intel or Apple, so far |

[A Mac](machines.md#macs) can run jobs and apps in Linux containers, without its GPU. Windows machines cannot join. Any computer
with a browser can use the portal.

**CompuFab is young.** Try it, but do not rely on it for important work yet. The [roadmap](roadmap.md) says what is
there and what is missing.

## Next

- [Try it on one machine](quick-start.md), which takes about ten minutes
- [Set up a pool](setup.md) for your group
- [Use a pool](notebooks.md) that someone else takes care of
