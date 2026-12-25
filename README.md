# CompuFab

**Many machines. One computer.**

CompuFab pools the CPU, memory, disk and GPUs of ordinary computers. Install an agent on each machine and choose
how much of it to share. People then submit jobs and open web applications from one portal, without needing to know
which machine does the work or how to reach it.

> **Status: early development.** Several people can share a pool of machines for jobs, from the command line or a web
> portal. Web applications and GPUs do not exist yet. See the [roadmap](docs/roadmap.md). Do not rely on this for real work.

## What works today

- Run a container somewhere in the pool, follow its output, stop it and download the files it leaves
- Fair turns between projects and people, with limits per project. A job that waits says exactly what it is waiting for
- The owner of each machine decides how much the pool may use, and can take it back at any time
- Workers connect out to the server and need no open ports
- Jobs carry on when the server, the agent or the network between them fails. None is started twice unless you allow it
- A web portal, one-time links to invite people, and a log of who did what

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
./cfab run docker.io/library/alpine echo hello
```

Open the web portal with the link that this prints:

```bash
./cfab portal
```

Your browser will warn you, because the server made its own certificate. For more than a trial, start the server with
`--cert` and `--key` and a certificate that browsers trust.

Add someone else, who then gets a link of their own:

```bash
./cfab users add ann
```

On a worker, its owner can share less of it, or take it back:

```bash
./cfab agent offer --cpus 4 --memory 8GiB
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

`scripts/e2e.sh` runs real containers and kills the server and agent partway through. It uses Docker by default; the
top of the file explains how to use Podman, or a Mac.

## License

[Apache License 2.0](LICENSE)
