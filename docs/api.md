# The API

Whatever the portal does, a program of yours can do too: start jobs, wait for them, get their files, or see what is free. The
[reference](api-reference.md) lists every request. This page shows how to begin.

For a script on your own computer, [the command line](command-line.md) is often easier. Use the API when you want to build
CompuFab into something else, or where you cannot install a program.

## Get a token

In the portal, choose your name at the top right and **Make a token**. That shows a command, and the token is what comes after
`--token` in it. Put it and the address of the server into variables, which all examples here use:

```bash
export FAB=https://fab.example.org:8443
```

```bash
export TOKEN=cfab_…
```

A token works for 90 days, and can do whatever you can. Give each program one of its own, so that you can revoke it alone.

## Try it

```bash
curl -H "Authorization: Bearer $TOKEN" $FAB/api/v1/whoami
```

That says who you are, as JSON. If curl does not trust the server's certificate, see
[below](#if-the-certificate-is-not-trusted).

## Run a job

```bash
curl -H "Authorization: Bearer $TOKEN" $FAB/api/v1/projects/default/runs -d '{
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-c", "print(6 * 7)"]
}'
```

The job goes into the queue of the project `default`, and starts when a machine has room. The answer describes it, and begins
with its `id`, which you need for everything else. [NewRun](api-reference.md#newrun) lists what you can ask for, such as CPUs,
memory, GPUs and a time limit.

If the job needs files of yours, such as a script, send them first as a tar archive. The answer has an `id`. Put it into the job
as its `upload`. The job then finds the files in `/job`, where its command also starts:

```bash
tar cf - train.py | curl -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/x-tar" $FAB/api/v1/uploads --data-binary @-
```

This shows what the job prints, until it ends:

```bash
curl -N -H "Authorization: Bearer $TOKEN" "$FAB/api/v1/runs/ID/logs?follow=1"
```

And this shows how it went:

```bash
curl -H "Authorization: Bearer $TOKEN" $FAB/api/v1/runs/ID
```

Look at `state`. It ends as `succeeded`, `failed` or `cancelled`, and `reason` says why. While the job waits, `waiting` says for
what. Nothing calls you back when it ends: either follow the output, or ask every few seconds.

## A whole script

This one runs a job, shows what it prints, and saves its files. It needs only Python 3. Save it as `run.py`:

```python
import json, os, shutil, sys, time, urllib.error, urllib.request, uuid


def ask(method, path, body=None):
    request = urllib.request.Request(os.environ["FAB"] + "/api/v1" + path, method=method)
    request.add_header("Authorization", "Bearer " + os.environ["TOKEN"])
    if body is not None:
        request.data = json.dumps(body).encode()
        request.add_header("Idempotency-Key", str(uuid.uuid4()))
    try:
        return urllib.request.urlopen(request)
    except urllib.error.HTTPError as e:
        problem = json.load(e)
        sys.exit(f"{problem.get('field', 'CompuFab')}: {problem['error']}")


# Start it.
run = json.load(ask("POST", "/projects/default/runs", {
    "image": sys.argv[1],
    "command": sys.argv[2:],
    "memory": "512MiB",
    "time_limit": "1h",
}))
path = "/runs/" + run["id"]
print("Started", run["id"], file=sys.stderr)

# Show what it prints. This ends when the job does.
for line in ask("GET", path + "/logs?follow=1"):
    print(line.decode(errors="replace"), end="", flush=True)

# Its files may take a moment to arrive from the machine.
run = json.load(ask("GET", path))
while run.get("outputs", {}).get("state") == "pending":
    time.sleep(1)
    run = json.load(ask("GET", path))
if run.get("outputs", {}).get("files"):
    with open(run["id"] + ".tar", "wb") as file:
        shutil.copyfileobj(ask("GET", path + "/outputs.tar"), file)
    print("Saved its files in", file.name, file=sys.stderr)

if run["state"] != "succeeded":
    sys.exit(f"It {run['state']}: {run.get('reason', '')}")
```

```bash
python3 run.py docker.io/library/python:3.12-slim-bookworm python -c 'open("/outputs/answer.txt", "w").write("42")'
```

Whatever the job writes to `/outputs` is in the archive. To start many jobs, send one request for each. They wait in line, up to
1000 in each project.

## When something goes wrong

Every failure has a status of 400 or above, and a body that says why. `field` is there if it is about one part of what you sent:

```json
{"error": "must be a size such as \"512MiB\"", "field": "memory"}
```

| Status | What it means | What to do |
|---|---|---|
| `400` | The request makes no sense, or no machine could ever do it | Change it |
| `401` | The token is missing, wrong, expired or revoked | Make a new one |
| `403` | Only administrators can do this | Ask one |
| `404` | It does not exist, or it is not yours | Check the ID or the name |
| `409` | It cannot be done now, such as stopping a run that is locked | `error` says what is in the way |
| `410` | It was deleted because of its age | |
| `429` | Too many jobs wait in the project, or too many passwords were wrong | Try again later |
| `500` and above | Something is wrong on the server | Try again later, and tell an administrator |

**No answer at all?** Then you cannot know whether the job was started. So send an `Idempotency-Key` with it, as the script
does: any text that you use only once. If you send the same request again with the same key, you get the first run again, and
not a second one.

## Good to know

- **Sizes** are text such as `"512MiB"` or `"1.5GiB"`. **Lengths of time** are text such as `"90m"` or `"1h30m"`. Moments are
  in UTC.
- **A field with a wrong name** is refused, and never ignored. So a typing error cannot leave you with fewer GPUs than you
  meant.
- **Lists of runs** have at most 100, the newest first. For the next ones, add `before=` with the ID of the last.
- **You see your own runs only.** Administrators see all of them, and get only their own with `mine=1`.
- **Apps** can be launched and stopped, but their pages open only in the browser of the person who started them.
- **For numbers over time,** use the [metrics](monitoring.md#metrics) instead of asking for lists again and again.

## Make a client from the description

Each server describes its API in the OpenAPI format, version 3.0, at `/api/v1/openapi.json`. That needs no token. The one for
the latest version is [on the website](https://robert-mcdermott.github.io/compufab/openapi.json) too. Many tools can read it:
some make a client for your programming language from it, and others let you try requests in a window.

```bash
curl -o openapi.json $FAB/api/v1/openapi.json
```

## If the certificate is not trusted

A server without a certificate of its own uses one that only `cfab` trusts by itself. Never tell your program to accept just any
certificate, since then someone else could get your token. Save the server's instead. This works for any address that it has in
its certificate, which are its own name, `localhost` and those given with `--hosts`:

```bash
openssl s_client -showcerts -connect fab.example.org:8443 </dev/null 2>/dev/null |
  awk '/BEGIN CERT/ {c = ""} {c = c $0 "\n"} /END CERT/ {last = c} END {printf "%s", last}' >fab.pem
```

Make sure that it is the right one. This has to print what comes after `--fingerprint` in the command from the portal:

```bash
openssl x509 -in fab.pem -outform der | openssl dgst -sha256
```

Then let curl and Python use it, in this terminal:

```bash
export CURL_CA_BUNDLE=$PWD/fab.pem SSL_CERT_FILE=$PWD/fab.pem
```

## What can change

CompuFab is young. Until version 1.0 an update can change the API, and the [release notes](../CHANGELOG.md) say so. Answers can
get new fields with any update, so let your program ignore those that it does not know.
