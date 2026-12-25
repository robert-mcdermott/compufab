# CompuFab

**Many machines. One computer.**

CompuFab pools the CPU, memory, disk and GPUs of ordinary computers. Install an agent on each machine and choose
how much of it to share. People then submit jobs and open web applications from one portal, without needing to know
which machine does the work or how to reach it.

> **Status: early development.** Jobs work from the command line. The portal, web applications and GPUs do not exist
> yet. See the [roadmap](docs/roadmap.md). Do not rely on this for real work.

## What works today

- Run a container on a worker, follow its output, stop it and get its exit code
- Workers connect out to the server and need no open ports
- Jobs carry on when the server, the agent or the network between them fails, and are never started twice
- CPU and memory limits, and a queue that says what it is waiting for

## Try it

You need Go 1.26 and a Linux machine with Docker or Podman. One machine can play every part.

```bash
go build -o cfab ./cmd/cfab
./cfab server init
./cfab server
```

`server init` prints a `cfab login` command. Run it in a second terminal, then ask for a join token:

```bash
./cfab nodes token
```

That prints a `cfab agent join` command to run on the worker. Then start the agent there:

```bash
./cfab agent
```

Back in the second terminal, run a job:

```bash
./cfab run alpine echo hello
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

`scripts/e2e.sh` runs real containers and kills the server and agent partway through. It uses Docker by default; the
top of the file explains how to use Podman, or a Mac.

## License

[Apache License 2.0](LICENSE)
