# Architecture

This is the design CompuFab is being built to. The [roadmap](roadmap.md) says which parts exist.

It is meant for a pool of up to about 100 machines run by one organization, with users who are trusted not to
attack each other. Larger pools, hostile tenants and workloads that span machines are outside the first release.

## Main decisions

| Decision | Choice | Reason |
|---|---|---|
| Language | Go for the server, agent and CLI | One static file to install on a worker. The standard library covers most of what we need |
| Packaging | One `cfab` binary: `cfab server`, `cfab agent`, and the client commands | One thing to build, install and update |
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

1. An administrator creates a join token in the portal or with `cfab nodes token`. It expires quickly and works once.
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

This needs only Go's standard library. App traffic still has to be tested over slow and unreliable networks.

A proxy that terminates TLS cannot sit between agents and the server, because the certificates are checked end to
end. Sites that put one in front of the portal can give agents a separate port.

## What an owner controls

The offer is a small file on the worker, `offer.json`, which `cfab agent offer`, `pause` and `resume` edit:

```json
{
  "cpus": 8,
  "memory": "32GiB",
  "disk": "200GiB",
  "shares": {"home": "/mnt/home/{user}", "lab": "/mnt/lab"},
  "allow_images": ["registry.example.org/*"]
}
```

- The server can use less than the offer, never more. It is told what the file says but cannot change it.
- The agent checks every assignment against the file, even though the server has already done so. It can decline one,
  which then goes back to the queue.
- Every run has hard CPU and memory limits, and the agent never accepts more than fits, so all runs together
  stay within the offer. Lowering the offer leaves runs that have already started alone.
- Runs can reach only the directories that the offer names as shares, and only when they ask for one.
- A pattern in `allow_images` allows images from other registries than the usual one only if it names them. So `ubuntu*`
  does not allow `ubuntu.example.org/x`.
- `cfab agent pause` stops new work at once. `cfab agent pause --evict` also stops what is running, even when the
  server cannot be reached.
- If the file is missing or has a mistake in it, the machine takes no new work. It never falls back to offering everything.

**The limit on disk space is weaker.** Many filesystems cannot enforce a size per container, so the agent measures every
few seconds what each run has written, with its local workspace, and stops one that exceeds its limit. A fast writer can
go well past the limit before that. Shared storage and the space that images take are not counted.

**What is in local workspaces counts,** also while no run uses them. Nobody else can have that space until files are deleted.
A run that uses a workspace reserves its disk space including what is already there, so nothing is counted twice. Docker and
Podman can only measure all volumes at once, which may take long, so the agent does it when something has changed: when it
starts, when a run with a workspace ends and when a workspace is deleted. Until a workspace has been measured after a run, it
counts as large as that run was allowed to make it. If the owner lowers the offer below what workspaces hold, nothing is
deleted. The machine then takes only runs that need no more disk space than is already in their workspace, so that people can
still get at their files.

Without a number in the offer, the pool may use 80% of the disk space that is free, plus what its workspaces hold. An agent that
itself runs in a container may not see the disk that Docker or Podman uses, and then measures its own directory instead; give
it a number.

All GPUs are part of the offer unless `"gpus"` lists the IDs of some, or none: `[]`. `cfab agent offer --gpu` sets it, and
shows the IDs. The owner's own programs can still use a GPU that is offered, and CompuFab does not notice that.

An owner can also set **hours** in the offer file. The agent alone works out what they mean, by the clock of its machine, so
they hold even when the server cannot be reached. Outside them it reports itself as paused, and says when it is back.

## Life of a run

```text
queued -> assigned -> preparing -> running -> succeeded | failed
                                      |
                              stopping -> cancelled

any active state -> unreachable -> back to its real state when the node returns
```

An app also has a **ready** flag, set when its readiness check passes. The gateway only serves ready apps. When a run was
submitted, assigned, started and ready is recorded separately, because each delay has a different fix.

**The server records what should happen; the agent makes it so.** Containers carry their run ID as a label. If the
agent restarts, it finds them again. If the server restarts, work continues, but app sessions drop until it is back.

Agents report their whole state after every change and every five seconds. The server compares it with what it stored and
sends whatever is missing. Every instruction is safe to repeat, so a lost message corrects itself. Logs are copied by
position, so an interrupted copy continues where it stopped.

**Private images need a login,** which the server has and the agents do not. An administrator sets it for a registry or a path
there, and names the projects that may use it. A run of another project is refused when it is submitted. With each run, the
agent gets the list of these places, without the logins, and whether the run's project may use each. If the image has to be
downloaded, the agent asks, the server checks again and sends the login, and the agent uses it for that one download. It is
only ever in memory there. An image that is on the machine already is checked by the names it has there, because Docker and
Podman also find it by its ID, and Podman by the last part of its name. Agents that are too old for this get no such runs.

**When a node disappears**, its runs become unreachable, their routes close and their resources stay reserved. CompuFab
does not start a second copy by default, because the first may still be running. A job can opt in to
`on_node_loss: rerun` if repeating it is safe. It is then put back in the queue once its node has been away for five
minutes (`--lost-after`), or as soon as the node reports that the container is gone.

Each start of a run has a number, and the agent and its containers are known by run and number together. So a node that
returns with an old copy cannot be confused with the new one: the old copy is stopped and deleted. If the node returns
before a second copy has started, the first simply continues. A run that loses three nodes is given up, in case it
is the cause. A node whose owner took it back does not count.

A run can have a **time limit**, which the agent enforces.

**An app that nobody uses** is stopped, for JupyterLab after two hours by default. The portal warns on every page before
that, and a click there keeps the app going. Opening an app, sending it something and WebSocket messages count as use. So
does an app that is computing. Pages that merely refresh themselves do not. Some pages also save something every few
seconds by themselves, so a template can name paths that do not count.

A run can be **locked**, which keeps people and the idle limit from stopping it until it is unlocked. Its own time
limit and the owner of its machine still can.

## Scheduling

The scheduler first removes nodes that cannot run a request, then picks the fullest remaining node that fits, which
keeps large gaps open for large requests.

- **Reservations, not measurements.** A run holds what it asked for until it ends, even when idle.
- **Order.** The project using the least of the pool goes first, and within it the person using the least, then the
  oldest request.
- **Quotas.** A project can be limited in CPUs, memory, GPUs and number of runs at once. When one of its runs has to wait for
  the quota, its later ones wait behind it.
- **No starvation.** The first request that has to wait for room gets one node held for it. Others may use that node
  only if their time limit ensures that they are gone in time, or if there is room for both. A run without a time limit
  counts as never ending. The first request for a GPU gets a node of its own in the same way, so that neither kind waits
  behind the other.
- **Reasons.** Every request says what it is waiting for, and why it is not on each node:

```text
Reason         first in line for capacity: needs 2 CPUs and 1 GiB. lab-1 is being kept for it and has 0.5 CPUs and 1.5 GiB
free so far Place in line  1 desk-3       too small: offers 1 CPU and 1 GiB lab-1        0.5 CPUs and 1.5 GiB free lab-2      
0.5 CPUs and 2 GiB free
```

A request that no node could ever satisfy is refused when it is submitted, with the same explanation. The portal
shows both the pool's total free capacity and the most that one run could get now.

A **drained** node takes no new work and waits for what it has, for as long as that takes.

## Opening an app

Each session needs its own web origin, because the browser then stops app code from acting as the portal's user.
There are two ways to provide one, `--app-ports` and `--app-domain`:

| | Ports (default, 8500-8599) | Hostnames (optional) |
|---|---|---|
| Address | `https://fab.example.org:8512` | `https://r7k2m9x4aq.apps.fab.example.org` |
| DNS | The portal's own name | Plus one wildcard record |
| Certificate | An ordinary one | A wildcard one |
| Firewall | A range of ports open to users, on the server only | Nothing extra |
| Separation | Good, except that sessions can see each other's cookies | Full |

Serving apps on a path beside the portal would avoid both, but a malicious notebook could then act as whoever opened
it, and many apps do not work under a path.

1. The user selects **Open**. The portal checks access and issues a ticket that works once and expires after a minute.
2. The browser takes the ticket to the session's address and exchanges it for a session cookie. In port mode only the
   browser that asked for the ticket can do that.
3. The gateway checks access on each request, removes CompuFab's cookies and forwards the rest through the tunnel.
4. When the run stops or access is withdrawn, open connections are closed, including WebSockets.

Browsers share cookies between ports on the same host, so port mode needs extra rules:

- The portal accepts changes only from its own origin, whatever cookies a request carries.
- Apps cannot read CompuFab's cookies. They cannot set them either, at least in browsers that know the cookie prefix
  `__Host-Http-`. In older ones, an app's script could sign someone who is signed out into another account.
- Apps cannot install service workers, which could outlive the session and take over the next one on that port.
- The port that has been unused for longest is taken next, and what an earlier app stored in the browser is cleared first.
  A tab that still shows the earlier app could reach the same person's next one there, if that comes so soon.

A user only opens their own sessions and those of their teams, built from approved templates, so shared cookies are an
acceptable default. Sites with less trusted templates should use hostnames.

The app's port is not published on the worker, where another local user could otherwise reach it. The agent copies its own
program into the container and runs it there as a small relay, which connects to the app inside the container's own
network. So an app can listen on its loopback address only and needs no login of its own. This works with Docker and Podman,
and needs an agent that runs on Linux and was built without shared libraries, with `CGO_ENABLED=0`. An agent that cannot
do this says so, and gets no apps.

### Apps of teams

A [team app](team-apps.md) belongs to a project. Its members get in instead of one owner, by the same steps, and a request is
checked against the membership each time. Its address goes with the app and not with a run, so tickets and cookies do too.

At any moment it has at most one run, since two would use the same files:

- If its program ends, the same run starts once more on the same machine, after a wait that doubles up to 5 minutes. What it
  reserved stays reserved meanwhile. After 10 minutes without a problem, the wait is short again.
- If its machine is lost, the run goes back into the queue. Its workspace ties it to that machine, unless it keeps no files.
- A change of its settings or version stops the run. The next one is made from what is stored then.
- Once a second the server compares what should run with what does. So nothing is forgotten if it restarts halfway.

The gateway adds a `CompuFab-User` header for all apps, and removes those that a browser sent, also with underscores, which some
apps cannot tell from dashes. Secret variables are added only to what the machine gets, and are in no run, answer or log.

The log of such an app has no end, so the server keeps its newest part, 16 to 32 MB, and those of the last ten attempts.

### Templates

People launch apps only from templates, which administrators keep in the portal or with `cfab templates`. A template
names the image and command, the port, the path to open, the path that answers once the app is ready, where files go,
and defaults for the rest. Each change makes a new version, and a run records the version it used. A newer CompuFab updates
the templates that came with it, unless an administrator has changed or removed them.

## Storage

| Kind | Lives on | Use |
|---|---|---|
| Scratch | The worker, deleted with the run | Temporary files |
| Shared workspace | A shared filesystem already mounted on several nodes | Files that should follow the user to any node |
| Local workspace | One node, in a Docker or Podman volume | Pools with no shared storage. Later runs that use it must go to the same node |
| Outputs | Copied to the server when a job ends | Results to download |
| Sent files | The server, and a copy in the container | Scripts and small data for one job |

Every run gets an empty directory, `/outputs` unless it asks for another, whose files are kept when it ends, also when it
fails. The server copies them before the container is deleted. It keeps only plain files and directories, up to 10 GiB per
run, and always sends them as downloads, so that nothing a job wrote can act as part of the portal.

**Files can be sent with a job.** They go to the server first, on their own, and the job then names them. So a job never starts
with half of its files, and one that waits, or starts again elsewhere, gets them as they were. The agent makes the container and
says that it is there. The server then sends the files over the agent's connection, and the agent puts them straight into
`/job`, before anything starts. It takes only plain files and directories, and lists every directory before what is in it, so
that a link in the image cannot lead them elsewhere. With shared storage, an image that already has something at `/job` is
refused. Agents that are too old for this get no such jobs. The files stay as long as the outputs of the job.

**Logs and outputs stay for good unless an administrator sets after how many days they are deleted,** separately for the two.
Every run then says until when its own are kept. The days count from when the files arrived on the server, not from when the
run ended, so that what a machine brings after a long absence is not deleted before anybody has seen it. A rule that would
delete something right away is refused until the administrator confirms it. The record of the run itself stays, with what it
was, how it ended and when its files were deleted. The audit log has every change of the rules and every deletion.

Apps use the workspace `main` unless the user chooses another; it is made on first use. **A local workspace is not
backed up.** While its machine is away, runs that need it wait, and if the machine is lost, so are the files.

Operators mount shared filesystems themselves, and each machine's owner names them in the offer. Nodes that use the
same name are taken to have the same storage. CompuFab checks which nodes have each one and schedules accordingly. Runs
that use shared storage run with the user's own numeric user and group IDs, so existing file permissions apply. An
administrator enters those IDs, with `cfab users identity` or in the portal, and nobody can use shared storage without
them. User ID 0 is not possible.

Docker works as root when it mounts a directory, or copies files into or out of a container, and follows links on the way.
A run could use that to get at files that its own IDs do not open. So with shared storage, the workspace and the outputs must
each be a directory at the top of the container, such as `/workspace`, where a run cannot swap anything on the way. An image
with a link there is refused. The same goes for the way to the share on the machine: if anybody but root could swap a
directory below the part that is the same for everyone, the run is refused. The agent checks all this itself.

Where SELinux is enforced, containers can read a shared directory only if its label allows it. CompuFab does not relabel
other people's files. For network filesystems there is usually a setting, such as `virt_use_nfs`.

## GPUs

A run asks for whole NVIDIA GPUs by number, and can add a model or the least memory each should have. The scheduler picks
specific devices: several for one run are always of one model, and a run gets the smallest that will do. Runs that need no
GPU go to machines without any while those have room. Until its GPU is free, a run says which one it is waiting for:

```text
Reason  first in line for a GPU: lab-3 is being kept for this run, and its RTX A6000 is in use
```

The operator installs the driver and the NVIDIA Container Toolkit. The agent asks the driver, through `nvidia-smi`, for each
GPU's model, memory and health. It passes GPUs to containers through the Container Device Interface (CDI), which needs Docker
28.2 or Podman 5.4 or newer; Docker before that can have it switched on. If a machine has GPUs that it cannot offer, the
agent says why. A GPU that reports a fault gets no new runs.

- **Only the GPUs a run was given are in its container.** Everything else is told to have none, also where Docker is set up to
  hand out all GPUs by default. A run cannot change that with the variable `NVIDIA_VISIBLE_DEVICES`, which is refused.
- **Use** is measured every few seconds: how busy the GPUs were and how much of their memory was taken. Since many runs
  work in bursts, one look says little: the agent uses the average that the driver keeps, and shows that of the last minute
  and of the whole run. An app whose GPU is busy counts as used.
- **Sleeping GPUs.** On some machines, unused GPUs fall asleep and take seconds to wake up, which delays the start of each run.
  NVIDIA's persistence mode keeps them awake: `sudo nvidia-smi -pm 1`, until the machine restarts.
- **Shared memory.** Some GPUs, such as those in small ARM machines, use the memory of their machine. There, the GPU memory
  that a run asks for is reserved on top of its ordinary memory, and Docker and Podman do not count what it takes on the
  GPU. The agent adds up both and stops a run that exceeds the total. It looks every few seconds, so this limit is weaker,
  like the one on disk space. Project quotas count only the ordinary memory.
- **Shared memory between processes,** `/dev/shm`, is half of the run's memory, because machine learning libraries need far more
  than the usual 64 MiB. It counts towards the run's limit.

Dividing a GPU comes later, starting with hardware partitioning (MIG), which keeps users' memory separate.

## Reserved and used

What a run reserves is what it asked for, and nobody else can have it. What it uses may be much less. The dashboard shows
both, so that people notice a GPU that is reserved but idle, or runs that ask for far more than they need.

Each agent measures the CPU time and memory of its runs' containers every ten seconds, and the GPUs as described above.
The numbers go to the server with the agent's regular report. They never influence where runs are placed, which depends
only on what is reserved. What else goes on at a machine is its owner's business and is neither measured nor shown.

Once a minute the server adds up all machines that are ready. It keeps an average for every ten minutes of the last
24 hours, and nothing older. While the server is down there are no measurements, and the charts have a gap.

## Installing, updating and backups

One command installs a release, and `cfab update` changes to another one. [The guide](install.md) explains their use.

- **A release** is made by GitHub when a tag such as `v0.1.0` is pushed: all tests run, then it builds the programs, and then it
  installs them as people do. Each has an archive for every kind of machine, a list of checksums, and the script.
- **The script** only picks the archive, compares its checksum and runs `cfab install` from it. All the rest is in the
  program, so installing by hand, by script and by `cfab update` do the same. An update runs `cfab install` of the new
  release, which knows best what it needs. The checksum finds damaged files. It does not protect from someone who can change
  the releases; for that they would have to be signed.
- **Versions** have the form 0.1.0. The machines of a pool may be older than its server, so the server is updated first.
- **The server** has a user of its own, `cfab`, that can do nothing else on the machine. Commands that write to its data, such
  as `sudo cfab server restore`, give up root's rights for those of that user first.
- **The agent** runs as root, because access to Docker's or Podman's socket amounts to the same. Containers are not part of its
  service, so they go on while it restarts.
- **Without administrator rights,** both also run from someone's home folder, as services of that person.
- **Updates** restart what runs. The database is copied first, then changed in one step. An older server refuses a database
  that a newer one has changed, and says how to put the copy back. Only one server at a time can use a data directory.
- **A backup** is one compressed file with a consistent copy of the database, the certificate authority, logs and outputs. It
  can be made while the server runs. Agents trust a server restored from it, because its authority is the same.

A restored server is behind the world, and must not repeat what has happened since. So links and tokens that work once are gone,
and what waited in the queue has failed, unless its owner said that running it twice is safe. For the rest it asks the
agents. They report all their runs, with what each holds, so runs that the server has never heard of still take up room. It
does not stop or delete them by itself, since that would destroy work, but an administrator can stop them.

## Access

- **Sign-in:** local accounts, which need nothing else. An administrator adds someone and sends them a link that works once
  and lets them choose a password. `cfab portal` makes such a link for oneself.
- **Signing in elsewhere** is [an option](sign-in.md) for places that have Microsoft Entra ID or another OpenID Connect
  provider, never a requirement. The provider proves only who someone is there. People connect that with their account here
  themselves, while signed in to it. Names and email addresses are never used to match the two.
- **Roles:** administrators manage nodes, templates, projects and people. Members submit runs in their projects.
- **What members see:** their own runs, and all machines. Of other people's runs they see only how much each one holds
  and uses, not whose it is or what it is called. Administrators see everything.
- **Sessions are private.** Only the person who started an app can open it. Administrators can stop it, but not open it.
  A project's own apps are for its members, and for administrators only if they are among them.
  Whoever administers the machine it runs on could still look inside.
- **API tokens** are named, expire and are stored only as hashes. A user can have several. They go on working when the
  password changes, until they are revoked.
- **Guessing passwords:** ten wrong ones lock a name for 15 minutes, for the address they came from. An address with a
  hundred gets one try per second. Behind a proxy or a router that hides addresses, all people share one. Sign-in links
  always work, and whoever is signed in notices nothing.
- **Audit:** sign-ins, failed ones too, submitted and stopped runs, and changes to nodes, quotas or access are recorded,
  in the same transaction as the change itself. The values of a run's variables are not.

The portal is an ordinary client of the API. Its pages may load nothing from elsewhere, show everything that comes from
jobs or people as plain text, and hold their session in a cookie that scripts and other sites cannot use.

The server's built-in certificate is for agents and the CLI, which know its fingerprint. Browsers do not trust it, so
give them another with `--cert` and `--key`. Agents keep using the built-in one.

## Security limits

Containers are not a strong wall between people who do not trust each other. The first release assumes trusted users
and images approved by an operator. CompuFab does not allow privileged containers, host networking or mounts outside the
owner's allowed list. Containers also cannot make device files or send raw network packets.

Containers on one machine can reach each other over its network. An app that listens on more than its loopback address can
be opened from other people's runs there, without signing in.

Access to Docker's control socket is equivalent to administrator rights on that machine, so an agent using it must be
trusted like any other administrator service. Rootless Podman lowers that risk and is the preferred setup where it works.

## API

One JSON API under `/api/v1`. The portal and CLI use nothing else. [The API](api.md) shows how to use it from other programs,
and the [reference](api-reference.md) lists every request and type.

Every server also describes it in the OpenAPI format, at `/api/v1/openapi.json`. A small program, `internal/apidoc`, writes that
document and the reference. The fields come from the types that the server itself uses, and the words and examples from the
program. The document has the form of OpenAPI 3.0, because more tools understand that than any later one.

The server's tests keep it true. They compare every request they make, and every answer they get, with the document. They fail
if there is a request, a status or a field that it does not have, or one that no test has ever seen. A few requests are left
out, because only an agent or the portal has any use for them, such as joining the pool, or signing in through a provider.

Unknown or misplaced fields are errors, never ignored. Submitting twice with the same idempotency key creates one run.
`/metrics`, outside the API, has numbers in the text format of Prometheus. The server counts them in memory, from its
start. Each agent says why a run failed with one word from a fixed list, so that failures can be counted. `/open/{id}`
sends a signed-in browser to its app. `/sign-in/callback` is where a sign-in provider sends it back.

## AI assistants

`cfab mcp` lets an [assistant](assistants.md) use the pool. The assistant starts it on its user's computer and talks with it
over its standard input and output, by the Model Context Protocol. It is one more client of the API, with the user's own token,
so the server needs no new port and gives no new rights.

- **Few tools.** They cover jobs, their output and their files. An assistant gets nothing for people, machines or settings.
- **Its limits are in this client,** not on the server. They keep an assistant from mistakes. Real limits are those of the
  project.
- **Files of the user** go with a job only from the directory in `--send-from`. A link that leads out of it is refused, and so
  is any file that often holds passwords.
- **IDs and paths from an assistant are checked** before they become part of an address, so that they cannot lead to a request
  that no tool offers.
- **A run says which assistant started it,** from the header `CompuFab-Assistant`. The assistant may stop only such runs.
- **Two versions of the protocol.** Since 2026-07-28 each request stands alone. Before, there was a handshake. `internal/mcp`
  speaks both, with the standard library only.

An assistant that runs elsewhere, such as in a web browser, would need the server on the internet and a sign-in of its own. That
is not planned.

## Dependencies

Use the standard library unless a package saves significant, risky work.

| Need | Package | Why not write it |
|---|---|---|
| Database | A pure-Go SQLite driver | Keeps the binary static and easy to cross-compile |

That is the only one. Passwords are hashed with PBKDF2 from Go's standard library. Files that people edit are
JSON, so there is no YAML parser.

Signing in through OpenID Connect uses only the standard library too. CompuFab needs one narrow path through that standard: the
server fetches the ID token itself over TLS, with a secret and PKCE, and also checks its signature, issuer, audience, times and
nonce. Tests refuse every kind of bad token, and `scripts/sign-in.sh` runs it against a real Keycloak.

The agent talks to Docker or Podman over plain HTTP on the local socket, which avoids a large client library. The
portal is plain JavaScript modules with no build step, to be reconsidered if it outgrows that.

## Still to decide

- **Who the first users are**, and which job and app they will bring. This decides the next templates.
- **Whether one hour is right for an idle app that holds a GPU.** That is the limit of the GPU notebook, half that of
  the ordinary one.
- **Whether a drained node should stop its runs after a deadline.** For now it waits for them.
