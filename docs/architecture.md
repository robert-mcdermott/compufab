# Architecture

This is the design CompuFab is being built to. The [roadmap](roadmap.md) says which parts exist.


It is meant for a pool of up to about 100 machines run by one organization, with users who are trusted not to
attack each other. Larger pools, hostile tenants and workloads that span machines are outside the first release.

## Main decisions

| Decision | Choice | Reason |
|---|---|---|
| Language | Go for the server, agent and CLI | One static file to install on a worker. The standard library covers most of what we need |
| Packaging | One `cfab` binary: `cfab server`, `cfab agent`, and the client commands | One thing to build, sign and upgrade |
| Orchestration | Our own small scheduler and agent, not Kubernetes | Installing an agent on a spare workstation should not mean running a cluster |
| Workloads | One container per run, through Docker or Podman | Both offer a Docker-compatible local API, so one client can serve both |
| Networking | Agents connect out; workers open no ports | Works through NAT and most firewalls, and keeps apps off the network |
| State | SQLite on the server | No separate database to run. Expected to be enough for the target size |
| App addresses | A separate port per session, or a hostname per session where wildcard DNS exists | Keeps app code away from the portal's login without special DNS |
| Portal | Static files built into the binary, using the public API | No separate web server, and the API cannot lag behind the portal |

**Why not Python or Rust?** Python with FastAPI would suit the API, but every worker would need a Python environment,
and the agent and gateway hold many long-lived connections. Rust would also produce a single file, but needs many
more third-party packages for HTTP, TLS and async work. Go fits the agent best and avoids a second language.

**When would Kubernetes be the better base?** If workloads must span machines, need several cooperating services,
or the pool grows to many hundreds of nodes. Those are not first-release goals.

## Vocabulary

| Term | Meaning |
|---|---|
| Node | A machine running the agent |
| Offer | The share of a node its owner contributes |
| Project | A group of users with a quota. Every run belongs to one |
| Run | One request to execute a container. A **job** finishes by itself. An **app** serves a web page until stopped |
| Template | A versioned recipe for a run: image, command, resource defaults, storage, port, readiness check |
| Workspace | Files that outlive a run |

Jobs and apps are the same object with the same scheduler and lifecycle. An app adds a port and a readiness check.

## Components

```text
 Browser / CLI / API clients
        | HTTPS
 +------v----------------------------------------------+
 | cfab server                                         |
 |  portal + API     scheduler     app gateway         |
 |  identity         node hub      SQLite + log files  |
 +------^------------------------^---------------------+
        | one outbound TLS       | connection per node
 +------+----------+     +-------+---------+
 | cfab agent      |     | cfab agent      |
 | Docker / Podman |     | Docker / Podman |
 |  runs           |     |  runs           |
 +-----------------+     +-----------------+
```

The server is a single process. The gateway can move to its own process later, but the first release does not need that.

## Connecting a node

1. An operator creates a join token in the portal. It expires quickly and works once.
2. On the worker, `cfab agent join <server> --token <token>` checks the server against a fingerprint carried in the token.
3. The agent creates its own private key and sends a signing request. The server's built-in certificate authority
   returns a certificate valid for 90 days, which is renewed over the connection while a month remains.
4. The agent opens one mutually authenticated TLS connection and keeps it open.

The server never logs in to a worker or stores credentials for one. A removed node is disconnected and refused from
then on, whatever its certificate says. A node that was away until its certificate expired has to join again.

### The tunnel

Everything between server and worker uses that one connection: assignments, status, logs and app traffic. After the
TLS handshake the usual roles swap. The server sends HTTP/2 requests and the agent answers them. Each browser
connection to an app becomes one stream, so WebSockets work and a stalled transfer does not hold up the others.

This needs only Go's standard library. Assignments, status and logs work this way today. App traffic has been shown to
work in a prototype, on one machine; it still has to be tested over slow and unreliable networks.

A proxy that terminates TLS cannot sit between agents and the server, because the certificates are checked end to
end. Sites that put one in front of the portal can give agents a separate port.

## What an owner controls

The offer lives in a file on the worker, for example:

```yaml
offer:
  cpus: 8
  memory: 32GiB
  disk: 200GiB
  gpus: all
allow_images: ["registry.example.org/*"]
allow_mounts: ["/shared/data"]
```

- The server can use less than the offer, never more. It cannot change this file.
- CPU and memory limits apply to all CompuFab containers together, through one Linux control group, as well as to each run.
- The agent checks every assignment against this policy, even though the server has already done so.
- `cfab agent pause` stops new work at once. `cfab agent pause --evict` also stops what is running.

**Disk is weaker.** Many filesystems cannot enforce a size limit per container. Where that is the case, the agent
measures usage and stops runs that exceed their limit, so a short overshoot is possible.

Sharing a workstation only when its owner is idle comes after the first release. The offer file is where that rule will go.

## Life of a run

```text
queued -> assigned -> preparing -> running -> succeeded | failed
                                      |
                              stopping -> cancelled

any active state -> unreachable -> back to its real state when the node returns
```

An app also has a **ready** flag, set when its readiness check passes. The gateway only serves ready apps. Time spent
queued, preparing and becoming ready is recorded separately, because each has a different fix.

**The server records what should happen; the agent makes it so.** Containers carry their run ID as a label. If the
agent restarts, it finds them again. If the server restarts, work continues, but app sessions drop until it is back.

Agents report their whole state after every change and every five seconds. The server compares it with what it stored and
sends whatever is missing. Every instruction is safe to repeat, so a lost message corrects itself. Logs are copied by
position, so an interrupted copy continues where it stopped.

**When a node disappears**, its runs become unreachable, their routes close and their resources stay reserved. CompuFab
does not start a second copy by default, because the first may still be running. A job can opt in to
`on_node_loss: rerun` if repeating it is safe. When the node returns, any superseded copy is stopped.

## Scheduling

The scheduler first removes nodes that cannot run a request, then picks the fullest remaining node that fits, which
keeps large gaps open for large requests.

- **Reservations, not measurements.** A run holds what it asked for until it ends, even when idle.
- **Order.** Projects using the least of the pool go first, then the oldest request.
- **No starvation.** Smaller requests may pass a large one only if they do not delay it. This relies on time limits, so
  a run without one counts as never ending.
- **Reasons.** Every filter returns why a node was rejected, and the request shows the summary:

```text
Waiting for memory: needs 1 GPU and 32 GiB.
  gpu-01   GPU free, 12 GiB of memory available
  gpu-02   GPU in use
  4 nodes  no GPU
```

A request that no node could ever satisfy is refused when it is submitted, with the same explanation. The portal
shows both the pool's total free capacity and the largest single request that would fit now.

## Opening an app

Each session needs its own web origin, because the browser then stops app code from acting as the portal's user.
There are two ways to provide one:

| | Ports (default) | Hostnames (optional) |
|---|---|---|
| Address | `https://fab.example.org:8512` | `https://r7k2m9.apps.fab.example.org` |
| DNS | The portal's own name | Plus one wildcard record |
| Certificate | An ordinary one | A wildcard one |
| Firewall | A range of ports open to users, on the server only | Nothing extra |
| Separation | Good, except that sessions can see each other's cookies | Full |

Serving apps on a path beside the portal would avoid both, but a malicious notebook could then act as whoever opened
it, and many apps do not work under a path.

1. The user selects **Open**. The portal checks access and issues a ticket that works once and expires in seconds.
2. The browser takes the ticket to the session's address and exchanges it for a session cookie.
3. The gateway checks access on each request, removes CompuFab's cookies and forwards the rest through the tunnel.
4. When the run stops or access is withdrawn, open connections are closed, including WebSockets.

Browsers share cookies between ports on the same host, so port mode needs extra rules:

- The portal accepts changes only from its own origin, whatever cookies a request carries.
- Apps cannot set or read CompuFab's cookies.
- Apps cannot install service workers, which could outlive the session and take over the next one on that port.
- A port rests before it is reused, and its stored browser data is cleared first.

A user only opens their own sessions, built from approved templates, so shared cookies are an acceptable default.
Sites with less trusted templates should use hostnames.

The agent connects to the app from inside the container's own network, so the app's port is not published on the worker.
This matters on shared workstations, where another local user could otherwise reach it. It still needs proving with
both Docker and Podman; the fallback is a loopback port plus a secret for each session.

## Storage

| Kind | Lives on | Use |
|---|---|---|
| Scratch | The worker, deleted with the run | Temporary files |
| Shared workspace | A shared filesystem already mounted on several nodes | Files that should follow the user to any node |
| Local workspace | One node | Pools with no shared storage. Later runs that use it must go to the same node |
| Outputs | Copied to the server when a job ends | Results to download |

Operators mount shared filesystems themselves. CompuFab checks which nodes have each one and schedules accordingly.
Runs that use shared storage run with the user's own numeric user and group IDs, so existing file permissions apply.

## GPUs

The first release assigns whole NVIDIA GPUs. The agent reports each GPU's model and memory, and the scheduler assigns
specific devices, using the Container Device Interface supported by both Docker and Podman. The operator installs the
driver and the NVIDIA Container Toolkit; the agent reports clearly if either is missing.

Dividing a GPU comes later, starting with hardware partitioning (MIG), which keeps users' memory separate.

## Access

- **Sign-in:** local accounts to begin with, then any OpenID Connect provider.
- **Roles:** operators manage nodes, templates and projects. Members submit runs in their projects.
- **Sessions are private.** Only the person who started an app can open it. Operators can stop it, but not open it.
- **API tokens** are named, expire and are stored only as hashes. A user can have several.
- **Audit:** sign-ins, launches, stops and changes to nodes, quotas or access are recorded.

## Security limits

Containers are not a strong wall between people who do not trust each other. The first release assumes trusted users
and images approved by an operator. CompuFab does not allow privileged containers, host networking or mounts outside the
owner's allowed list.

Access to Docker's control socket is equivalent to administrator rights on that machine, so an agent using it must be
trusted like any other administrator service. Rootless Podman lowers that risk and is the preferred setup where it works.

## API

One JSON API under `/api/v1`, described by an OpenAPI document. The portal and CLI use nothing else.

```text
POST   /api/v1/projects/{project}/runs     submit a job or launch an app
GET    /api/v1/runs/{id}                   state, placement, waiting reason
POST   /api/v1/runs/{id}/stop
GET    /api/v1/runs/{id}/logs              plain text; follow=1 continues until the run ends
GET    /api/v1/runs/{id}/outputs
GET    /api/v1/templates
GET    /api/v1/nodes
POST   /api/v1/nodes/{id}/drain
```

Unknown or misplaced fields are errors, never ignored. Submitting twice with the same idempotency key creates one run.

## Dependencies

Use the standard library unless a package saves significant, risky work. Expected third-party packages:

| Need | Package | Why not write it |
|---|---|---|
| Database | A pure-Go SQLite driver | Keeps the binary static and easy to cross-compile |
| Template files | A YAML parser | Go does not include one |
| Password hashing | `golang.org/x/crypto` | Never write your own |
| OpenID Connect | One small client library | Token checking is easy to get wrong |

So far only the SQLite driver is in use.

The agent talks to Docker or Podman over plain HTTP on the local socket, which avoids a large client library. The
portal is plain JavaScript modules with no build step, to be reconsidered if it outgrows that.

## Still to decide

- **Who the first users are**, and which job and app they will bring. This decides the first templates.
- **How long an idle app may hold a GPU.** The proposal is a limit per template, with a warning and an option to extend.
- **Whether a drained node should stop its runs after a deadline** or wait for them indefinitely.
