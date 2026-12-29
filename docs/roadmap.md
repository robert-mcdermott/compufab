# Roadmap

Each milestone ends with something that works from start to finish. The order puts the riskiest parts first and has
no dates. Milestones 1 to 4 and the dashboard are built; milestone 5 is next. See [architecture](architecture.md) for the
design behind it.

## M1: One job on one machine (built)

The whole path at its narrowest: server, agent, tunnel and container.

- `cfab server` with SQLite storage and a first administrator account
- Join tokens, node certificates and the outbound tunnel, including reconnecting
- Agent runs a container through Docker or Podman with CPU and memory limits
- Submit, follow logs, cancel and get the exit code from the CLI
- Automated tests and builds for Linux on x86-64 and ARM

**Done when** a job submitted from a laptop runs on a Linux worker that has no open inbound ports, and restarting
either the server or the agent partway through loses neither the job nor its result.

This is checked automatically with Docker on x86-64 and ARM, and by hand with Podman on ARM, and with a
worker on a separate machine.

## M2: A shared pool (built)

- Several nodes, each with an owner's offer, and reservations that add up correctly
- Queue, project quotas, fair ordering and reasons for waiting
- Node health, drain, pause and handling of lost nodes
- Job outputs that can be downloaded
- First portal: nodes, runs, logs and capacity
- Audit log

**Done when** two people compete for a full pool, the second sees exactly what they are waiting for, and their job
starts when the first one ends. Unplugging a worker never causes a job to run twice unless it opted in.

This is checked automatically with two workers whose agents are killed partway through. Still to be confirmed: several
separate machines, and real use by several people.

## M3: Open an app (built)

- Versioned templates and a catalog in the portal
- App gateway with a port per session (or a hostname, where wildcard DNS exists), one-time tickets and WebSocket support
- Readiness checks and an **Open** button
- Shared and local workspaces, using the user's own file permissions
- Limits on the disk space a run may use
- Idle shutdown with a warning and an extend option, and a lock for runs that must not be stopped
- JupyterLab as the first template

**Done when** a user opens a notebook from the portal, saves a file, stops it, launches again and finds the file. A
second user who has the link cannot open it.

This is checked automatically with JupyterLab and Docker on x86-64 and ARM, and by hand in a browser with Podman on ARM.
Shared storage was tried on one machine with Podman. Still to be confirmed: apps over slow networks, host names with a
real wildcard certificate, shared storage on several machines, and a wider range of apps.

## M4: GPUs (built)

- GPU model, memory and health in the node inventory
- Whole-GPU requests, by count, model or memory
- GPU usage per run
- A GPU notebook template

**Done when** a user opens a GPU notebook, a second request queues and names the GPU as the reason, and it starts when
the first session ends.

This is checked automatically with pretend GPUs and Docker on x86-64 and ARM. It was tried by hand with Docker, PyTorch and
the server on another computer: on an ARM machine whose GPU shares the machine's memory, and on an x86-64 machine with
two GPUs of 48 GiB, also with one job on both. Still to be confirmed: Podman with real GPUs.

## Dashboard (built)

- Every machine at a glance: its health, and which run has which CPUs, memory and GPUs
- How much of what is reserved is really used, now and over the last 24 hours
- One look for the whole portal, in light and dark, on large screens and phones

**Done when** someone who opens the portal sees within seconds what is free, what they are waiting for, and whether
anything that is reserved lies idle.

Still to be confirmed: a pool with more than a few machines, and what people who use it every day miss.

## M5: Ready for a pilot (0.1)

- [Optional sign-in](sign-in.md) through Microsoft Entra ID or another OpenID Connect provider. Local accounts stay the
  standard, so that a lab without an IT department needs nothing else (built and tested with Keycloak; still to be tried with
  real Entra ID)
- Rules for how long logs and outputs are kept (built)
- [An API](api.md) for people's own programs, described in the OpenAPI format (built)
- Releases that one command installs on any Linux with systemd, `cfab update`, and tested backup and restore (built, see
  [installing](install.md))
- Installation without internet access (built for CompuFab itself; the images of apps still need a registry within reach)
- Packages for Debian, and for Red Hat and its relatives, if a pilot user needs them. The one for Debian can be built, but is
  not part of the releases
- [Metrics](monitoring.md#metrics) on queue time, startup time, use, and failures by cause (built; still to be tried with a
  real Prometheus)
- Guides for [the people who use a pool](notebooks.md) and [whoever takes care of it](setup.md) (built)
- Security review of the gateway, enrollment and agent (done; a review by someone outside the project is still worth having)

**Done when** someone outside the project installs CompuFab from the guide and completes both the job and GPU notebook
workflows without help.

## After the pilot

Not in order. Pilot users should decide what comes first.

- **Shared workstations:** lend capacity [only at some hours](machines.md#lend-it-only-at-some-hours) (built)
- **GPU sharing:** hardware partitions first
- **Templates from Git,** so teams can review and share them
- **Shared sessions** with named users
- **Hibernate:** stop an app but keep its place and settings
- **AI assistants:** a small set of [tools for them](assistants.md) (built)
- **Sending files with a job,** so that a script [need not be in a workspace](files.md#send-files-with-a-job) first (built)
- **[Private images](private-images.md)** that need a login, for the projects that may use them (built)
- **[Apps for a team](team-apps.md)** that belong to a project, stay at one address and start again by themselves (built). Next
  come backups of their files
- **More platforms:** Apple GPUs, which containers cannot use; Windows workers; AMD and Intel GPUs
- **High availability** for the server
- **Desktops** in the browser

## Not planned for now

Workloads that span machines, live migration, joining several sites into one pool, and renting cloud machines on
demand. Each would change the design substantially.
