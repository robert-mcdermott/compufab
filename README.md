# CompuFab

**Many machines. One computer.** See the [website](https://robert-mcdermott.github.io/compufab/) for screenshots and guides.

CompuFab pools the CPU, memory, disk and GPUs of ordinary computers. Install an agent on each machine and choose
how much of it to share. People then submit jobs and open web applications from one portal, without needing to know
which machine does the work or how to reach it.

> **Status: early development.** Several people can share a pool of machines for jobs and for web applications such as
> JupyterLab, with or without a GPU, from a web portal or the command line. See the [roadmap](docs/roadmap.md). Do not
> rely on this for real work.

## What works today

- Open JupyterLab from the portal, on whichever machine has room. Your files are there again the next time
- Add other web applications to the catalog: anything in a container that serves a web page
- Only the person who started an app can open it, though it runs on a machine that opens no port
- Apps that nobody uses are stopped, after a warning
- Give a whole project an app, such as a wiki, that keeps its address and starts again by itself
- Ask for whole NVIDIA GPUs, by number, model or memory, and see how much of them a run used
- Run a container somewhere in the pool, with files from your computer. Follow its output and download the files it leaves
- Fair turns between projects and people, with limits per project. A job that waits says exactly what it is waiting for
- The owner of each machine decides how much the pool may use and at which hours, and can take it back at any time
- Workers connect out to the server and need no open ports
- Jobs carry on when the server, the agent or the network between them fails. None is started twice unless you allow it
- A dashboard of all machines: what is free, which run has which CPUs and GPUs, and how much of it is really used
- A web portal that also works on phones, one-time links to invite people, and a log of who did what
- An API for your own programs, described in the OpenAPI format
- One command installs it on a Linux machine, and one updates it while jobs and apps go on. Backups are one command too

## Install

On a Linux machine, for the server or for a machine of the pool:

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sudo sh
```

For the command line alone, also on a Mac, leave out `sudo`. [Installing](docs/install.md) explains the next
steps, and how to do without administrator rights or internet access. Later, `cfab update` gets the latest release:
[the changelog](CHANGELOG.md) says what is in each, and [Updates and backups](docs/backup.md) how to be safe.

## Guides

- **To begin:** [what CompuFab is](docs/overview.md), and a [quick start](docs/quick-start.md) on one machine
- **For people who use a pool:** [notebooks and other apps](docs/notebooks.md), [jobs](docs/jobs.md), [files](docs/files.md),
  [the command line](docs/command-line.md), [the API](docs/api.md) and [AI assistants](docs/assistants.md)
- **For whoever takes care of one:** [setting it up](docs/setup.md), [machines and GPUs](docs/machines.md),
  [people and projects](docs/people.md), [apps in the catalog](docs/catalog.md), [apps for a team](docs/team-apps.md),
  [private images](docs/private-images.md), [storage](docs/storage.md),
  [monitoring](docs/monitoring.md), and [signing in with Microsoft Entra ID or another provider](docs/sign-in.md), if you have
  one
- **To look things up:** [when something goes wrong](docs/troubleshooting.md), [all commands](docs/commands.md),
  [all requests of the API](docs/api-reference.md), [security](docs/security.md) and [the architecture](docs/architecture.md)

## Try it

To build it from the source instead, you need Go 1.26 and a Linux machine or a Mac with Docker or Podman. One machine can play
every part. On a Mac, run `go generate ./internal/agent` first, which makes the Linux program that apps need there.

```bash
CGO_ENABLED=0 go build -o cfab ./cmd/cfab
./cfab server init
./cfab server
```

`server init` prints a `cfab login` command. Run it in a second terminal, then ask for a join token:

```bash
./cfab nodes token
```

That prints a `cfab agent join` command to run on the worker, here without its `sudo`. Then start the agent there:

```bash
./cfab agent
```

Back in the second terminal, run a job:

```bash
./cfab run docker.io/library/alpine echo hello
```

Start JupyterLab. The first time, the worker downloads its image, about 400 MB:

```bash
./cfab launch jupyterlab
```

That prints a link that opens it. Or open the web portal, and choose **Apps**:

```bash
./cfab portal
```

On a machine with an NVIDIA GPU, install its driver and the
[NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html), with
Docker 28.2 or Podman 5.4 or newer. `./cfab nodes` then lists the GPU, or says what is missing. Notebooks with PyTorch need
driver 580 or newer and download about 5 GB the first time:

```bash
./cfab launch jupyterlab-gpu
```

A job asks for GPUs too:

```bash
./cfab run --gpus 1 --gpu-memory 16GiB docker.io/library/ubuntu nvidia-smi
```

Your browser will warn you, because the server made its own certificate. For more than a trial, start the server with
`--cert` and `--key` and a certificate that browsers trust.

People's browsers need to reach the server at its own port, 8443, and at the ports for apps, 8500 to 8599. Workers need
only the first one. `./cfab server --help` shows how to change them.

Add someone else, who then gets a link of their own:

```bash
./cfab users add ann
```

On a worker, its owner can share less of it, or take it back:

```bash
./cfab agent offer --cpus 4 --memory 8GiB --disk 100GiB
```

```bash
./cfab agent pause --evict
```

`./cfab help` lists everything else.

## How it fits together

```text
   Browser / cfab CLI / API clients
                |
        CompuFab server              portal, API, scheduler, app gateway
           ^         ^
           |         |               each agent connects out to the server
        agent       agent
     GPU server    workstation       jobs and apps run in containers
```

CompuFab does not merge machines into one shared-memory computer. Each workload runs on a single machine and must fit
there. It does not need Kubernetes. The [architecture](docs/architecture.md) explains the design.

## Development

```bash
go test -race ./...
```

`scripts/e2e.sh` runs real containers, JupyterLab among them, and kills the server and agent partway through. It uses
Docker by default; the top of the file explains how to use Podman, or a Mac. `scripts/fake-gpus.sh` gives a machine without
GPUs two pretend ones to test with. `scripts/install-test.sh` installs, updates and removes a release on a machine that is
thrown away afterwards.

After a change to the API, `go run ./internal/apidoc` writes its description and its [reference](docs/api-reference.md) again.
The tests compare every request they make with it, and every answer they get.

The [website](website/README.md) is built from the guides in `docs/`, and `website/capture.mjs` takes their pictures.

To make a release, give it a section in [CHANGELOG.md](CHANGELOG.md), merge that, and push a tag such as `v0.1.0` on `main`.
GitHub does [the rest](.github/workflows/release.yml).

## License

[Apache License 2.0](LICENSE)
