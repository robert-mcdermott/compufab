# The command line

Everything the portal does, the program `cfab` does too.

## Install it

On a Mac or on Linux, this installs it for you alone, and needs no
administrator rights:

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sh
```

For Windows, there is a `zip` file with `cfab.exe` among the
[releases](https://github.com/robert-mcdermott/compufab/releases). It has **not been tested** much. Later, `cfab update` gets
the latest release, except on Windows.

## Log in

In the portal, choose your name at the top right and **Make a token**. That shows a command to run once:

```bash
cfab login https://fab.example.org:8443 --fingerprint … --token …
```

A token works for 90 days. Treat it like a password. You need this only once.

## Run a job

```bash
cfab run docker.io/library/python:3.12-slim-bookworm python -c 'print(6 * 7)'
```

That prints what the job prints, and ends when it ends. Ctrl-C stops watching, but not the job. With more options:

```bash
cfab run -d --name squares --cpus 2 --memory 2GiB --time-limit 2h --workspace main \
  quay.io/jupyter/base-notebook:lab-4.7.0 python /workspace/squares.py
```

`-d` returns at once and prints the run's ID, which the other commands need:

| | |
|---|---|
| `cfab runs` | Your latest runs |
| `cfab show ID` | Everything about one, and why it is waiting |
| `cfab logs -f ID` | What it prints, until it ends |
| `cfab run --send train.py IMAGE python train.py` | Start a job with [files from this computer](files.md#send-files-with-a-job) |
| `cfab outputs --to results ID` | Download its files into the folder `results` |
| `cfab stop ID` | Stop it |
| `cfab lock ID` | Keep yourself and others from stopping it by mistake |
| `cfab launch jupyterlab` | Start an app and print a link that opens it |
| `cfab team-apps` | The [apps of your teams](team-apps.md), and their addresses |
| `cfab workspaces` | Where your files are |
| `cfab nodes` | What is free |

[All commands](commands.md) lists every one with its options, as does `cfab help`. Options go before the image. What
comes after it belongs to your command.

In scripts, `cfab run` ends with the job's own exit code. A program can also ask the server itself, through [the API](api.md).

[An AI assistant](assistants.md) can use the pool for you as well.
