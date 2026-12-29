# API reference

Everything that a program can ask a CompuFab server for. [The API](api.md) shows how to begin, with examples to try. The same
in a form for programs is the [OpenAPI document](https://robert-mcdermott.github.io/compufab/openapi.json), which every server
also has at `/api/v1/openapi.json`. This page is written by a program, from the same source.

Almost all requests need a token, in the header `Authorization: Bearer TOKEN`. What goes wrong is always told
[in the same way](#error).

**Runs:** [Submit a job](#submit-a-job), [Launch an app](#launch-an-app), [List runs](#list-runs), [Show a run](#show-a-run),
[Read the output of a run](#read-the-output-of-a-run), [Stop a run](#stop-a-run), [Lock a run](#lock-a-run),
[Unlock a run](#unlock-a-run), [Keep an app going](#keep-an-app-going)

**Files for a job:** [Send files](#send-files), [Delete files that no job has](#delete-files-that-no-job-has),
[List the files that were sent with a run](#list-the-files-that-were-sent-with-a-run),
[Download all files that were sent with a run](#download-all-files-that-were-sent-with-a-run),
[Download one file that was sent with a run](#download-one-file-that-was-sent-with-a-run)

**Output files:** [List the files of a run](#list-the-files-of-a-run),
[Download all files of a run](#download-all-files-of-a-run), [Download one file](#download-one-file)

**Catalog:** [List the catalog](#list-the-catalog), [Show all versions of an app](#show-all-versions-of-an-app),
[Add or change an app](#add-or-change-an-app), [Remove an app](#remove-an-app)

**Team apps:** [List team apps](#list-team-apps), [Add a team app](#add-a-team-app), [Show a team app](#show-a-team-app),
[Change a team app](#change-a-team-app), [Stop a team app](#stop-a-team-app), [Start a team app](#start-a-team-app),
[Remove a team app](#remove-a-team-app)

**Workspaces:** [List workspaces](#list-workspaces), [Make a workspace](#make-a-workspace),
[Delete a workspace](#delete-a-workspace)

**The pool:** [Show what is free](#show-what-is-free), [List machines](#list-machines), [Show the load](#show-the-load),
[List what happened](#list-what-happened), [Let a machine join](#let-a-machine-join), [Empty a machine](#empty-a-machine),
[Use a machine again](#use-a-machine-again), [Remove a machine](#remove-a-machine)

**Your account:** [See who you are](#see-who-you-are), [Sign in](#sign-in),
[Show how people can sign in](#show-how-people-can-sign-in), [List your tokens](#list-your-tokens),
[Make a token](#make-a-token), [Revoke a token](#revoke-a-token), [Change your password](#change-your-password),
[Make a link for your own browser](#make-a-link-for-your-own-browser)

**People and projects:** [List people](#list-people), [Add a person](#add-a-person), [Change a person](#change-a-person),
[Make a new link for a person](#make-a-new-link-for-a-person), [List projects](#list-projects), [Add a project](#add-a-project),
[Limit a project](#limit-a-project), [Put a person in a project](#put-a-person-in-a-project),
[Take a person out of a project](#take-a-person-out-of-a-project)

**Private images:** [List the logins](#list-the-logins), [Add or change a login](#add-or-change-a-login),
[Remove a login](#remove-a-login)

**The server:** [Show the server](#show-the-server), [Get the OpenAPI document](#get-the-openapi-document),
[Show what is kept](#show-what-is-kept), [Change how long things are kept](#change-how-long-things-are-kept),
[Make a token for monitoring](#make-a-token-for-monitoring), [Read the audit log](#read-the-audit-log)

## Runs

A run is a job or an app: a container that runs on one machine of the pool. You see your own. Administrators see all.

### Submit a job

```http
POST /api/v1/projects/{project}/runs
```

Puts a job into the queue. It starts by itself as soon as a machine has room, often at once. A job that no machine could ever
hold is refused.

| Parameter | |
|---|---|
| `{project}` | The name of the project. |
| `Idempotency-Key` | A header, if you like. Any text that you never use for another request, such as a random one. If you send the same request again with the same key, it does not start a second run. |
| `CompuFab-Assistant` | A header, if you like. The name of the AI assistant, if the request comes from one. The run then shows it. |

Send a [NewRun](#newrun), such as:

```json
{
  "name": "train",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "/workspace/train.py"],
  "env": {"EPOCHS": "20"},
  "cpus": 4,
  "memory": "16GiB",
  "gpus": 1,
  "time_limit": "8h",
  "workspace": "main"
}
```

The answer is `201`, with a [Run](#run).

Or it is `200`: a run with this idempotency key was there already.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `404` | You have no project by this name |
| `429` | The project has 1000 runs waiting already |

### Launch an app

```http
POST /api/v1/projects/{project}/apps
```

Starts an app from the catalog. Once `app.ready` is true, its owner can open it in a browser at `/open/{id}` on the same server,
while signed in to the portal. Programs cannot use the app through the API.

| Parameter | |
|---|---|
| `{project}` | The name of the project. |
| `Idempotency-Key` | A header, if you like. Any text that you never use for another request, such as a random one. If you send the same request again with the same key, it does not start a second run. |
| `CompuFab-Assistant` | A header, if you like. The name of the AI assistant, if the request comes from one. The run then shows it. |

Send a [Launch](#launch), such as:

```json
{"template": "jupyterlab", "cpus": 2, "memory": "4GiB", "workspace": "main"}
```

The answer is `201`, with a [Run](#run).

Or it is `200`: a run with this idempotency key was there already.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `404` | You have no project by this name |
| `429` | The project has 1000 runs waiting already |
| `503` | This server has no address to open apps at |

### List runs

```http
GET /api/v1/runs
```

The newest first, at most 100 at a time.

| Parameter | |
|---|---|
| `?project=` | Only those in this project. |
| `?state=` | Only those that wait (`queued`), have a machine (`active`), either of those (`unfinished`), or have ended (`finished`). |
| `?mine=1` | Only your own. This matters for administrators, who see all. |
| `?apps=1` | Only apps. |
| `?before=` | Only those submitted before the run with this ID. With the ID of the last one in a list, it gets the next 100. |

The answer is `200`, with a list of [Run](#run).

| Failure | |
|---|---|
| `400` | The state is not one of those |

### Show a run

```http
GET /api/v1/runs/{id}
```

If it is queued, this also says for each machine why it is not there.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with a [Run](#run).

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |

### Read the output of a run

```http
GET /api/v1/runs/{id}/logs
```

What its program has printed, both normal output and errors. If a run had to start again, the output of earlier attempts comes
first.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |
| `?follow=1` | Go on until the run has ended. The answer then ends only when the output is complete. If it breaks off, ask again: it begins at the start, and what you already have has not changed. |

The answer is `200`, with plain text.

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |
| `410` | The output was deleted because of its age |

### Stop a run

```http
POST /api/v1/runs/{id}/stop
```

Its program is asked to end, and is killed if it does not. The answer does not wait for that. Stopping a run that has ended
changes nothing.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `202`, with a [Run](#run).

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |
| `409` | It is locked, or belongs to a team app, which has to be stopped instead |

### Lock a run

```http
POST /api/v1/runs/{id}/lock
```

Nobody can stop it by mistake until it is unlocked, and an app is not stopped because nobody uses it.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with a [Run](#run).

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |
| `409` | It has ended, is stopping, or belongs to a team app |

### Unlock a run

```http
POST /api/v1/runs/{id}/unlock
```

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with a [Run](#run).

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |
| `409` | It has ended, is stopping, or belongs to a team app |

### Keep an app going

```http
POST /api/v1/runs/{id}/extend
```

Counts as using the app, so that it gets its full idle time again.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with a [Run](#run).

| Failure | |
|---|---|
| `404` | There is no such run, or it is not yours |
| `409` | It is not an app of your own that is running |

## Files for a job

Files that you send with a job, such as a script and its data. Send them first, and then submit the job with the ID that you get
as its `upload`. It finds them in `/job`, where its command also starts. Each upload is for one job. The files stay as long as
its outputs.

### Send files

```http
POST /api/v1/uploads
```

Only plain files and directories are taken. Others, such as links, are left out, and `note` says so. Files that no job was
submitted with are deleted after a day. `max_upload` of the server says how large they may be together.

Send a tar archive with the files, as `application/x-tar`.

The answer is `201`, with a [Upload](#upload).

| Failure | |
|---|---|
| `400` | This is not a complete tar archive, or there are no files in it |
| `413` | The files are too large |
| `429` | You have 20 uploads already that no job was submitted with |
| `507` | The server's disk is nearly full |

### Delete files that no job has

```http
DELETE /api/v1/uploads/{id}
```

| Parameter | |
|---|---|
| `{id}` | The ID of the upload. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | You have no such upload, or a job has it |

### List the files that were sent with a run

```http
GET /api/v1/runs/{id}/sent
```

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with an [OutputList](#outputlist).

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or no files were sent with it |
| `410` | The files were deleted because of their age |

### Download all files that were sent with a run

```http
GET /api/v1/runs/{id}/sent.tar
```

As one tar archive. A `Range` header works here too.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with the content.

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or no files were sent with it |
| `410` | The files were deleted because of their age |

### Download one file that was sent with a run

```http
GET /api/v1/runs/{id}/sent/{path}
```

A `Range` header works here too.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |
| `{path}` | The path of the file, as in the list. A slash in it may be written as it is or as %2F. |

The answer is `200`, with the content.

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or no such file was sent with it |
| `410` | The files were deleted because of their age |

## Output files

What a run left in its directory for outputs. They are there once `outputs.state` of the run is `ready`.

### List the files of a run

```http
GET /api/v1/runs/{id}/outputs
```

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with an [OutputList](#outputlist).

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or it left no files |
| `409` | The files are not ready yet |
| `410` | The files were deleted because of their age |

### Download all files of a run

```http
GET /api/v1/runs/{id}/outputs.tar
```

As one tar archive. Parts of it can be asked for with a `Range` header, for example to go on with a download that broke off.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |

The answer is `200`, with the content.

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or it left no files |
| `409` | The files are not ready yet |
| `410` | The files were deleted because of their age |

### Download one file

```http
GET /api/v1/runs/{id}/outputs/{path}
```

A `Range` header works here too.

| Parameter | |
|---|---|
| `{id}` | The ID of the run. |
| `{path}` | The path of the file, as in the list. A slash in it may be written as it is or as %2F. |

The answer is `200`, with the content.

| Failure | |
|---|---|
| `404` | There is no such run, it is not yours, or it has no such file |
| `409` | The files are not ready yet |
| `410` | The files were deleted because of their age |

## Catalog

The apps that people can launch. Each change makes a new version, and apps that are running keep theirs.

### List the catalog

```http
GET /api/v1/templates
```

The latest version of each app.

The answer is `200`, with a list of [Template](#template).

### Show all versions of an app

```http
GET /api/v1/templates/{name}
```

The latest first. Apps that were removed from the catalog are still here.

| Parameter | |
|---|---|
| `{name}` | The name of the app in the catalog. |

The answer is `200`, with a list of [Template](#template).

| Failure | |
|---|---|
| `404` | There never was such an app |

### Add or change an app

```http
PUT /api/v1/templates/{name}
```

**Only for administrators.** Makes a new version, unless nothing has changed. A name consists of 1 to 63 lowercase letters,
digits, or . _ @ -, and begins with a letter or digit.

| Parameter | |
|---|---|
| `{name}` | The name of the app in the catalog. |

Send a [NewTemplate](#newtemplate), such as:

```json
{
  "name": "files",
  "title": "File list",
  "description": "Shows the files in a workspace, to look at or download.",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"],
  "cpus": 0.5,
  "memory": "256MiB",
  "port": 8000,
  "workspace": "/workspace",
  "idle_after": "1h"
}
```

The answer is `200`, with a [Template](#template).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |

### Remove an app

```http
DELETE /api/v1/templates/{name}
```

**Only for administrators.** Nobody can launch it any more. Those that are running go on.

| Parameter | |
|---|---|
| `{name}` | The name of the app in the catalog. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such app |

## Team apps

Apps that belong to a project instead of a person, such as a wiki. All members of the project can open one in a browser at
`/open/{name}` on the same server, while signed in to the portal. It keeps its address, and starts again by itself when it ends.
Programs cannot use it through the API.

### List team apps

```http
GET /api/v1/team-apps
```

Those of your projects. Administrators see all, and more about each.

The answer is `200`, with a list of [TeamApp](#teamapp).

### Add a team app

```http
POST /api/v1/team-apps
```

**Only for administrators.** It starts at once, and keeps what it needs reserved for as long as it exists. It uses the newest
version of the app in the catalog until you change that.

Send a [NewTeamApp](#newteamapp), such as:

```json
{
  "name": "wiki",
  "project": "default",
  "template": "wiki",
  "title": "Team wiki",
  "memory": "1GiB",
  "env": {"THEME": "dark"},
  "secrets": {"ADMIN_PASSWORD": "EXAMPLE"}
}
```

The answer is `201`, with a [TeamApp](#teamapp).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | The name is taken |
| `503` | This server has no address to open apps at |

### Show a team app

```http
GET /api/v1/team-apps/{name}
```

Administrators get its output with the ID in `manage.run`.

| Parameter | |
|---|---|
| `{name}` | The name of the team app. |

The answer is `200`, with a [TeamApp](#teamapp).

| Failure | |
|---|---|
| `404` | There is no such team app, or you are not in its project |

### Change a team app

```http
PATCH /api/v1/team-apps/{name}
```

**Only for administrators.** If that matters to the app, it stops and starts again with the change. Its files stay as they are.

| Parameter | |
|---|---|
| `{name}` | The name of the team app. |

Send a [TeamAppChange](#teamappchange), such as:

```json
{"version": 0}
```

The answer is `200`, with a [TeamApp](#teamapp).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `404` | There is no such team app |
| `409` | Someone else has just changed it, or the app is not in the catalog any more and so has no newest version |

### Stop a team app

```http
POST /api/v1/team-apps/{name}/stop
```

**Only for administrators.** It stays stopped until someone starts it. It keeps its address and files.

| Parameter | |
|---|---|
| `{name}` | The name of the team app. |

The answer is `200`, with a [TeamApp](#teamapp).

| Failure | |
|---|---|
| `404` | There is no such team app |

### Start a team app

```http
POST /api/v1/team-apps/{name}/start
```

**Only for administrators.**

| Parameter | |
|---|---|
| `{name}` | The name of the team app. |

The answer is `200`, with a [TeamApp](#teamapp).

| Failure | |
|---|---|
| `404` | There is no such team app |

### Remove a team app

```http
DELETE /api/v1/team-apps/{name}
```

**Only for administrators.**

| Parameter | |
|---|---|
| `{name}` | The name of the team app. |
| `?files=delete` | Delete its files too, for good. Without this, an app that has files is not removed. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such team app |
| `409` | It has files, which would be deleted |

## Workspaces

Places for files that outlive runs.

### List workspaces

```http
GET /api/v1/workspaces
```

Your own, then the shared storage that machines have.

The answer is `200`, with a list of [Workspace](#workspace).

### Make a workspace

```http
POST /api/v1/workspaces
```

The first run that uses it decides on which machine it lives. The workspace "main" is made by itself.

Send a [NewWorkspace](#newworkspace), such as:

```json
{"name": "thesis"}
```

The answer is `201`, with a [Workspace](#workspace).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | You have one by this name |

### Delete a workspace

```http
DELETE /api/v1/workspaces/{name}
```

Its files are deleted for good.

| Parameter | |
|---|---|
| `{name}` | The name of the workspace. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | You have none by this name |
| `409` | A run still uses it |

## The pool

The machines, and how they are used. Everyone may see this, but not whose runs they are.

### Show what is free

```http
GET /api/v1/pool
```

The answer is `200`, with a [Pool](#pool).

### List machines

```http
GET /api/v1/nodes
```

With what each run there holds and uses.

The answer is `200`, with a list of [Node](#node).

### Show the load

```http
GET /api/v1/load
```

What was reserved and what was really used, now and over the last 24 hours.

The answer is `200`, with a [LoadHistory](#loadhistory).

### List what happened

```http
GET /api/v1/events
```

The last 20 things that happened to machines and to your runs in the last 24 hours, the newest first.

The answer is `200`, with a list of [Event](#event).

### Let a machine join

```http
POST /api/v1/join-tokens
```

**Only for administrators.** Makes a token that lets one machine join within an hour.

The answer is `201`, with a [JoinToken](#jointoken).

### Empty a machine

```http
POST /api/v1/nodes/{node}/drain
```

**Only for administrators.** It takes no new work. What runs there goes on.

| Parameter | |
|---|---|
| `{node}` | The name of the machine, or its ID. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such machine |

### Use a machine again

```http
POST /api/v1/nodes/{node}/resume
```

**Only for administrators.**

| Parameter | |
|---|---|
| `{node}` | The name of the machine, or its ID. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such machine |

### Remove a machine

```http
DELETE /api/v1/nodes/{node}
```

**Only for administrators.**

| Parameter | |
|---|---|
| `{node}` | The name of the machine, or its ID. |
| `?force=1` | Remove it even if it has unfinished runs or workspaces. Those are given up. Runs that allow it start again elsewhere. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such machine |
| `409` | It still has unfinished runs or workspaces |

## Your account

### See who you are

```http
GET /api/v1/whoami
```

The answer is `200`, with a [Me](#me).

### Sign in

```http
POST /api/v1/sign-in
```

With `token_name`, this makes a token for the API. That is how a program gets its first one from a name and a password. Without
it, the answer sets a cookie for a browser. This needs no token.

Send a [SignIn](#signin), such as:

```json
{"user": "ann", "password": "correct horse battery", "token_name": "nightly report"}
```

The answer is `201`, with a [Token](#token).

Or it is `200`, with a [Me](#me): there was no `token_name`. The cookie works for 7 days.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `401` | The name, the password or the code is wrong |
| `429` | Too many attempts have failed. Try again in 15 minutes |

### Show how people can sign in

```http
GET /api/v1/sign-in
```

The name of the sign-in provider, if the server has one. This needs no token.

The answer is `200`, with a [SignInOptions](#signinoptions).

### List your tokens

```http
GET /api/v1/me/tokens
```

Without the tokens themselves, which cannot be shown again.

The answer is `200`, with a list of [Token](#token).

### Make a token

```http
POST /api/v1/me/tokens
```

It works for 90 days, also after you change your password.

Send a [NewToken](#newtoken), such as:

```json
{"name": "nightly report"}
```

The answer is `201`, with a [Token](#token).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |

### Revoke a token

```http
DELETE /api/v1/me/tokens/{id}
```

It stops working at once.

| Parameter | |
|---|---|
| `{id}` | The ID of the token, not the token itself. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | You have no such token |

### Change your password

```http
POST /api/v1/me/password
```

This ends your sessions in other browsers, but not your tokens.

Send a [PasswordChange](#passwordchange), such as:

```json
{"current": "correct horse battery", "new": "staple gun and tape"}
```

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `429` | Too many attempts have failed. Try again in 15 minutes |

### Make a link for your own browser

```http
POST /api/v1/me/code
```

The code works once, within 5 minutes. The link is `https://SERVER/#code=CODE`.

The answer is `201`, with a [SignInCode](#signincode).

## People and projects

Every run belongs to a project, and people can start runs only in theirs.

### List people

```http
GET /api/v1/users
```

**Only for administrators.**

The answer is `200`, with a list of [User](#user).

### Add a person

```http
POST /api/v1/users
```

**Only for administrators.** The answer has a code for a link that works once, within three days, and lets them choose a
password: `https://SERVER/#code=CODE`.

Send a [NewUser](#newuser), such as:

```json
{"name": "ann", "role": "member", "projects": ["default"]}
```

The answer is `201`, with a [SignInCode](#signincode).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | The name is taken |

### Change a person

```http
PATCH /api/v1/users/{name}
```

**Only for administrators.** Locking someone out also revokes their tokens. They keep their files, and their runs go on. You
cannot change your own role or lock yourself out.

| Parameter | |
|---|---|
| `{name}` | The name of the person. |

Send a [UserChange](#userchange), such as:

```json
{"disabled": true}
```

The answer is `200`, with a [User](#user).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `404` | There is nobody by this name |

### Make a new link for a person

```http
POST /api/v1/users/{name}/code
```

**Only for administrators.** For someone who has forgotten their password, or missed the first link.

| Parameter | |
|---|---|
| `{name}` | The name of the person. |

The answer is `201`, with a [SignInCode](#signincode).

| Failure | |
|---|---|
| `404` | There is nobody by this name, or they are locked out |

### List projects

```http
GET /api/v1/projects
```

Those you are in. Administrators see all.

The answer is `200`, with a list of [Project](#project).

### Add a project

```http
POST /api/v1/projects
```

**Only for administrators.**

Send a [NewProject](#newproject), such as:

```json
{
  "name": "imaging",
  "quota": {"cpus": 32, "memory": "128GiB", "gpus": 1, "runs": 0}
}
```

The answer is `201`, with a [Project](#project).

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | The name is taken |

### Limit a project

```http
PUT /api/v1/projects/{project}/quota
```

**Only for administrators.** This replaces all four limits. What already runs goes on.

| Parameter | |
|---|---|
| `{project}` | The name of the project. |

Send a [Quota](#quota), such as:

```json
{"cpus": 32, "memory": "128GiB", "gpus": 1, "runs": 0}
```

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `404` | There is no such project |

### Put a person in a project

```http
PUT /api/v1/projects/{project}/members/{user}
```

**Only for administrators.**

| Parameter | |
|---|---|
| `{project}` | The name of the project. |
| `{user}` | The name of the person. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such project or person |

### Take a person out of a project

```http
DELETE /api/v1/projects/{project}/members/{user}
```

**Only for administrators.** Their runs there go on.

| Parameter | |
|---|---|
| `{project}` | The name of the project. |
| `{user}` | The name of the person. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such project or person |

## Private images

Logins for images that not everyone can download. A machine gets one only to download an image, for a project that may use it.
Other projects are refused these images, also where a machine has them already.

### List the logins

```http
GET /api/v1/registries
```

**Only for administrators.** Without the passwords, which cannot be shown again.

The answer is `200`, with a list of [ImageLogin](#imagelogin).

### Add or change a login

```http
PUT /api/v1/registries/{registry}
```

**Only for administrators.** It is for all images there and below. Where several match, the one with the longest path counts.
Everything about the login is replaced, but without a `password`, the one that is there stays.

| Parameter | |
|---|---|
| `{registry}` | Where the images are: a registry, or a path there. A slash in it may be written as it is or as %2F. |

Send an [ImageLoginChange](#imageloginchange), such as:

```json
{"user": "acme-bot", "password": "EXAMPLE", "projects": ["imaging"]}
```

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | There are 200 logins already |

### Remove a login

```http
DELETE /api/v1/registries/{registry}
```

**Only for administrators.** Images that machines have downloaded stay there, and anyone can use them from then on.

| Parameter | |
|---|---|
| `{registry}` | Where the images are: a registry, or a path there. A slash in it may be written as it is or as %2F. |

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `404` | There is no such login |

## The server

### Show the server

```http
GET /api/v1/server
```

Its version, and what is needed to set up the command line.

The answer is `200`, with a [ServerInfo](#serverinfo).

### Get the OpenAPI document

```http
GET /api/v1/openapi.json
```

It describes the API of exactly this server. This needs no token.

The answer is `200`, with the document.

### Show what is kept

```http
GET /api/v1/storage
```

**Only for administrators.** How much room logs, outputs and sent files take on the server, and how long they are kept.

The answer is `200`, with a [Storage](#storage).

### Change how long things are kept

```http
PUT /api/v1/storage/keep
```

**Only for administrators.**

| Parameter | |
|---|---|
| `?force=1` | Do it even if something is deleted right away. |

Send a [Keep](#keep), such as:

```json
{"log_days": 365, "output_days": 90}
```

The answer is `204`, and nothing else.

| Failure | |
|---|---|
| `400` | Something in the request is wrong. `field` says what |
| `409` | This would delete something right away. The answer says what |

### Make a token for monitoring

```http
POST /api/v1/metrics/token
```

**Only for administrators.** It can only read the numbers at `/metrics`, which is not below `/api/v1`. It replaces the last one.

The answer is `201`, with a [MetricsToken](#metricstoken).

### Read the audit log

```http
GET /api/v1/audit
```

**Only for administrators.** Who did what, the newest first, at most 100 entries at a time.

| Parameter | |
|---|---|
| `?before=` | Only entries with a lower number. With that of the last one in a list, it gets the next 100. |

The answer is `200`, with a list of [AuditEntry](#auditentry).

| Failure | |
|---|---|
| `400` | This is not a number |

## Types

What is sent, and what comes back. In what is sent, a field that is not listed is refused. Answers leave out optional fields
that have nothing to say, and can get new ones with an update.

| Type | |
|---|---|
| `size` | Text such as `512MiB` or `1.5GiB`, in powers of 1024 |
| `span` | A length of time, as text such as `90m` or `1h30m` |
| `time` | A moment in UTC, as text such as `2026-03-02T09:15:02Z` |

### NewRun

A job to run, and what it needs.

| Field | Type | |
|---|---|---|
| `image` | `string` | The container image to use, such as docker.io/library/python:3.12-slim-bookworm. |
| `name` | `string`, optional | What to call it, in at most 100 characters. Several runs can have the same name. |
| `command` | list of `string`, optional | The command and each of its arguments. Without it, the image runs its own. |
| `env` | object of `string`, optional | Variables for the program, by name. |
| `cpus` | `number`, optional | How many CPU cores to reserve. Parts such as 0.5 are fine. Without it, 1. |
| `memory` | `size`, optional | How much memory to reserve. A run that needs more is stopped. Without it, 1GiB. |
| `disk` | `size`, optional | How much the run may write on its machine, together with what its workspace there holds. Without it, 5GiB. |
| `gpus` | `integer`, optional | How many whole GPUs to reserve, up to 64. |
| `gpu_model` | `string`, optional | The model that each GPU must be, such as "A100". Whole words count, so "L4" does not mean an "L40S". |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `time_limit` | `span`, optional | Stop the run after this long. One with a limit can often start sooner. |
| `on_node_loss` | `string`, optional | What to do if its machine disappears: wait for it to come back, or start again on another one, which may do the work twice. Without it, "wait". One of `wait`, `rerun`. |
| `outputs` | `string`, optional | The directory in the container whose files are kept when the run ends. Without it, /outputs. |
| `upload` | `string`, optional | The ID of files that you have sent. The run finds them in /job, and its command starts there. |
| `workspace` | `string`, optional | The name of a workspace with files that outlive the run, or a shared storage such as "shared/lab". |
| `workspace_path` | `string`, optional | Where the container finds the workspace. Without it, /workspace. |

```json
{
  "name": "train",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "/workspace/train.py"],
  "env": {"EPOCHS": "20"},
  "cpus": 4,
  "memory": "16GiB",
  "gpus": 1,
  "time_limit": "8h",
  "workspace": "main"
}
```

### Launch

An app to start. What is left out comes from its template.

| Field | Type | |
|---|---|---|
| `template` | `string` | The name of the app in the catalog. |
| `name` | `string`, optional | What to call it. |
| `cpus` | `number`, optional | How many CPU cores to reserve. |
| `memory` | `size`, optional | How much memory to reserve. |
| `disk` | `size`, optional | How much it may write on its machine, together with what its workspace there holds. |
| `gpus` | `integer`, optional | How many whole GPUs to reserve. 0 means none, even if the template has some. |
| `gpu_model` | `string`, optional | The model that each GPU must be. Empty means any. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `time_limit` | `span`, optional | Stop the app after this long, even if someone is using it. |
| `idle_after` | `span`, optional | Stop the app after this long without use. "0s" means never. |
| `workspace` | `string`, optional | The name of a workspace, a shared storage such as "shared/lab", or "none". Without it, the workspace "main", which is made if there is none yet. |

```json
{"template": "jupyterlab", "cpus": 2, "memory": "4GiB", "workspace": "main"}
```

### Run

A job or an app, from the moment it was submitted.

| Field | Type | |
|---|---|---|
| `id` | `string` | Its ID. |
| `project` | `string` | The project it belongs to. |
| `user` | `string` | Who started it. |
| `spec` | [RunSpec](#runspec) | What was asked for, with everything that was left out filled in. |
| `state` | [RunState](#runstate) | Where it is in its life. |
| `reason` | `string`, optional | Why it is in this state, in words, if there is more to say. |
| `stops_at` | `time`, optional | When it will be stopped because the owner of its machine takes that back. Set some time before. |
| `waiting` | [Waiting](#waiting), optional | Why it has not started, while it is queued. |
| `node` | `string`, optional | The machine it is on, or was on. |
| `attempt` | `integer`, optional | How often it was given to a machine. It is more than 1 if a machine was lost. |
| `gpus` | list of [GPU](#gpu), optional | The GPUs it holds, or held at its end. |
| `gpu_use` | [GPUUse](#gpuuse), optional | What it does with its GPUs, once that is known. |
| `use` | [Use](#use), optional | What it uses right now, while it runs. |
| `sent` | [SentFiles](#sentfiles), optional | The files that were sent with it. |
| `outputs` | [Outputs](#outputs), optional | The files it left, once it has ended. |
| `app` | [AppStatus](#appstatus), optional | The state of an app, while it runs. |
| `locked_by` | `string`, optional | Who locked it, so that nobody stops it by mistake. |
| `assistant` | `string`, optional | The AI assistant that started it for this person, if one did, as that calls itself. |
| `team_app` | `string`, optional | The team app that it belongs to, if it is not a person's own. |
| `exit_code` | `integer`, optional | How its program ended. 0 means that all went well. |
| `created_at` | `time` | When it was submitted. |
| `assigned_at` | `time`, optional | When it was given to its machine. |
| `started_at` | `time`, optional | When its program started. |
| `finished_at` | `time`, optional | When it ended. |
| `log_until` | `time`, optional | When its log will be deleted, if ever. |
| `log_deleted_at` | `time`, optional | When its log was deleted. |

```json
{
  "id": "k3v7q2m5x4",
  "project": "default",
  "user": "ann",
  "spec": {
    "name": "train",
    "image": "docker.io/library/python:3.12-slim-bookworm",
    "command": ["python", "/workspace/train.py"],
    "env": {"EPOCHS": "20"},
    "cpus": 4,
    "memory": "16GiB",
    "disk": "5GiB",
    "gpus": 1,
    "time_limit": "8h",
    "on_node_loss": "wait",
    "outputs": "/outputs",
    "workspace": "main",
    "workspace_path": "/workspace"
  },
  "state": "running",
  "node": "lab-1",
  "attempt": 1,
  "gpus": [
    {
      "id": "GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10",
      "model": "NVIDIA RTX A6000",
      "memory": "48GiB"
    }
  ],
  "gpu_use": {"percent": 94, "average": 91, "memory": "31GiB", "most_memory": "33GiB"},
  "use": {"cpus": 3.6, "memory": "9GiB"},
  "created_at": "2026-03-02T09:15:02Z",
  "assigned_at": "2026-03-02T09:15:02Z",
  "started_at": "2026-03-02T09:15:09Z"
}
```

### RunSpec

What a run asked for.

| Field | Type | |
|---|---|---|
| `name` | `string`, optional | What it is called. |
| `image` | `string` | The container image. |
| `command` | list of `string`, optional | The command and each of its arguments. Without it, the image runs its own. |
| `env` | object of `string`, optional | Variables for the program, by name. |
| `cpus` | `number`, optional | How many CPU cores are reserved. |
| `memory` | `size`, optional | How much memory is reserved. |
| `disk` | `size`, optional | How much it may write on its machine, together with what its workspace there holds. |
| `gpus` | `integer`, optional | How many whole GPUs are reserved. |
| `gpu_model` | `string`, optional | The model that each GPU must be. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `time_limit` | `span`, optional | It is stopped after this long. |
| `on_node_loss` | `string`, optional | What happens if its machine disappears: wait for it to come back, or start again on another one. One of `wait`, `rerun`. |
| `outputs` | `string`, optional | The directory in the container whose files are kept when it ends. |
| `upload` | `string`, optional | Only if files were sent with it: the ID that they had. |
| `workspace` | `string`, optional | The workspace or shared storage with files that outlive it. |
| `workspace_path` | `string`, optional | Where the container finds the workspace. |
| `app` | [App](#app), optional | Only for apps: what the template says about them. |

```json
{
  "name": "train",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "/workspace/train.py"],
  "env": {"EPOCHS": "20"},
  "cpus": 4,
  "memory": "16GiB",
  "disk": "5GiB",
  "gpus": 1,
  "time_limit": "8h",
  "on_node_loss": "wait",
  "outputs": "/outputs",
  "workspace": "main",
  "workspace_path": "/workspace"
}
```

### App

How an app is served. It comes from the template.

| Field | Type | |
|---|---|---|
| `template` | `string` | The name of the app in the catalog. |
| `version` | `integer` | The version of its template. |
| `port` | `integer` | The port where it listens, inside its container. |
| `ready` | `string` | A path that answers once the app can be used. |
| `open` | `string` | The path to show first. |
| `idle_after` | `span`, optional | It is stopped after this long without use. Without it, never. |
| `background` | list of `string`, optional | Paths that the app's page uses by itself, even with nobody there. They do not count as use. |
| `directory` | `string`, optional | Where it keeps files. Without a workspace, this is an empty directory, and what is in it is lost at the end. |

```json
{
  "template": "jupyterlab",
  "version": 1,
  "port": 8888,
  "ready": "/api",
  "open": "/lab",
  "idle_after": "2h",
  "background": ["/lab/api/workspaces"],
  "directory": "/workspace"
}
```

### AppStatus

The state of an app that is running.

| Field | Type | |
|---|---|---|
| `ready` | `boolean` | Whether it can be used yet. |
| `ready_at` | `time`, optional | Since when it can be used. |
| `stops_at` | `time`, optional | When it will be stopped unless someone uses it. This is there only shortly before. |

```json
{"ready": true, "ready_at": "2026-03-02T09:31:20Z"}
```

### Waiting

Why a run has not started.

| Field | Type | |
|---|---|---|
| `summary` | `string` | The reason, in a sentence. |
| `position` | `integer` | Its place in line. 1 is the first, and 0 means that it has none yet. |
| `node` | `string`, optional | The machine that is being kept free for it. |
| `starts_by` | `time`, optional | When it starts at the latest, if the time limits of other runs promise that. |
| `nodes` | list of [Verdict](#verdict), optional | Why it is not on each machine. This is there only when asking for one run. |

```json
{
  "summary": "first in line for a GPU: lab-1 is being kept for this run, and both of its GPUs are in use",
  "position": 1,
  "node": "lab-1",
  "starts_by": "2026-03-02T17:15:24Z",
  "nodes": [{"node": "lab-2", "why": "has no GPU"}]
}
```

### Verdict

Why a run is not on one machine.

| Field | Type | |
|---|---|---|
| `node` | `string` | The name of the machine. |
| `why` | `string` | The reason, in a sentence. |

```json
{"node": "lab-2", "why": "has no GPU"}
```

### Use

What a run uses right now.

| Field | Type | |
|---|---|---|
| `cpus` | `number` | How many CPU cores it keeps busy. |
| `memory` | `size` | How much memory it holds. |

```json
{"cpus": 3.6, "memory": "9GiB"}
```

### GPUUse

What a run does with all of its GPUs together.

| Field | Type | |
|---|---|---|
| `percent` | `integer` | How busy they were in the last minute, from 0 to 100. |
| `average` | `integer` | How busy they were on average so far. |
| `memory` | `size` | How much of their memory it holds now. |
| `most_memory` | `size` | The most it has held so far. |

```json
{"percent": 94, "average": 91, "memory": "31GiB", "most_memory": "33GiB"}
```

### Outputs

The files that a run left.

| Field | Type | |
|---|---|---|
| `state` | `string` | They are pending until the server has copied them, and deleted when they were too old to keep. One of `pending`, `ready`, `deleted`. |
| `files` | `integer` | How many there are. |
| `size` | `size` | How large they are together. |
| `note` | `string`, optional | What is worth knowing, such as files that were left out. |
| `until` | `time`, optional | When they will be deleted, if ever. |
| `deleted_at` | `time`, optional | When they were deleted. |

```json
{"state": "ready", "files": 2, "size": "96MiB", "until": "2026-05-31T11:42:39Z"}
```

### Upload

Files that wait for a job.

| Field | Type | |
|---|---|---|
| `id` | `string` | Its ID. Submit a job with this as its upload. |
| `files` | `integer` | How many files there are. |
| `size` | `size` | How large they are together. |
| `note` | `string`, optional | What is worth knowing, such as files that were left out. |
| `expires_at` | `time` | When they will be deleted, unless a job has them by then. |

```json
{"id": "m8x2h5r9d3", "files": 2, "size": "70144", "expires_at": "2026-03-03T09:14:40Z"}
```

### SentFiles

The files that were sent with a run. They are deleted together with its outputs.

| Field | Type | |
|---|---|---|
| `files` | `integer` | How many there are. |
| `size` | `size` | How large they are together. |
| `until` | `time`, optional | When they will be deleted, if ever. |
| `deleted_at` | `time`, optional | When they were deleted. |

```json
{"files": 2, "size": "70144", "until": "2026-05-31T11:42:39Z"}
```

### OutputList

All files that a run left or that were sent with it, or the first 5000 of them.

| Field | Type | |
|---|---|---|
| `files` | list of [OutputFile](#outputfile) | The files. |
| `truncated` | `boolean`, optional | Whether there are more. The archive has all of them. |

```json
{
  "files": [
    {"path": "model/weights.bin", "size": 100597760, "modified": "2026-03-02T11:42:31Z"},
    {"path": "scores.csv", "size": 65536, "modified": "2026-03-02T11:42:35Z"}
  ]
}
```

### OutputFile

One file of a run.

| Field | Type | |
|---|---|---|
| `path` | `string` | Its path, below the directory for outputs or below /job. |
| `size` | `integer` | Its size in bytes. |
| `modified` | `time` | When it was last changed. |

```json
{"path": "model/weights.bin", "size": 100597760, "modified": "2026-03-02T11:42:31Z"}
```

### Template

One version of an app in the catalog.

| Field | Type | |
|---|---|---|
| `name` | `string` | Its name, which never changes. |
| `version` | `integer`, optional | The version, counted from 1. |
| `title` | `string` | Its name for people. |
| `description` | `string`, optional | What it is, in a sentence or two. |
| `image` | `string` | The container image. |
| `command` | list of `string`, optional | The command and each of its arguments. Without it, the image runs its own. |
| `env` | object of `string`, optional | Variables for the program, by name. |
| `cpus` | `number`, optional | How many CPU cores it gets, unless the person who starts it says otherwise. The same goes for the next five. |
| `memory` | `size`, optional | How much memory it gets. |
| `disk` | `size`, optional | How much it may write on its machine, together with what its workspace there holds. |
| `gpus` | `integer`, optional | How many whole GPUs it gets. |
| `gpu_model` | `string`, optional | The model that each GPU must be. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `port` | `integer` | The port where it listens, inside its container. |
| `ready` | `string`, optional | A path that answers once the app can be used. |
| `open` | `string`, optional | The path to show first. |
| `workspace` | `string`, optional | The directory where it keeps the files of its user. Without it, the app keeps none. |
| `idle_after` | `span`, optional | It is stopped after this long without use. Without it, never. |
| `background` | list of `string`, optional | Paths that the app's page uses by itself, even with nobody there. They do not count as use. |
| `created_by` | `string`, optional | Who saved this version. Without it, the version came with CompuFab. |
| `created_at` | `time`, optional | When it was saved. |

```json
{
  "name": "files",
  "version": 1,
  "title": "File list",
  "description": "Shows the files in a workspace, to look at or download.",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"],
  "cpus": 0.5,
  "memory": "256MiB",
  "disk": "5GiB",
  "port": 8000,
  "ready": "/",
  "open": "/",
  "workspace": "/workspace",
  "idle_after": "1h",
  "created_by": "root",
  "created_at": "2026-03-02T08:02:44Z"
}
```

### NewTemplate

An app for the catalog, or a new version of one.

| Field | Type | |
|---|---|---|
| `image` | `string` | The container image. Name an exact version of it. |
| `port` | `integer` | The port where the app listens, inside its container. |
| `name` | `string`, optional | If it is there, it must be the name in the address. |
| `title` | `string`, optional | Its name for people. Without it, the name in the address. |
| `description` | `string`, optional | What it is, in at most 500 characters. |
| `command` | list of `string`, optional | The command and each of its arguments. Without it, the image runs its own. |
| `env` | object of `string`, optional | Variables for the program, by name. |
| `cpus` | `number`, optional | How many CPU cores it gets, unless the person who starts it says otherwise. The same goes for the next five. Without it, 1. |
| `memory` | `size`, optional | How much memory it gets. Without it, 1GiB. |
| `disk` | `size`, optional | How much it may write on its machine, together with what its workspace there holds. Without it, 5GiB. |
| `gpus` | `integer`, optional | How many whole GPUs it gets. |
| `gpu_model` | `string`, optional | The model that each GPU must be. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `ready` | `string`, optional | A path that answers once the app can be used. Without it, /. |
| `open` | `string`, optional | The path to show first. Without it, /. |
| `workspace` | `string`, optional | The directory where it keeps the files of its user, such as /workspace. Without it, the app keeps none. |
| `idle_after` | `span`, optional | Stop it after this long without use. Without it, never. |
| `background` | list of `string`, optional | Up to 20 paths that the app's page uses by itself, even with nobody there. They do not count as use. |
| `version` | `integer`, optional | Ignored, as are the next two. So you can get a template, change it and send it back. |
| `created_by` | `string`, optional | Ignored. |
| `created_at` | `time`, optional | Ignored. |

```json
{
  "name": "files",
  "title": "File list",
  "description": "Shows the files in a workspace, to look at or download.",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"],
  "cpus": 0.5,
  "memory": "256MiB",
  "port": 8000,
  "workspace": "/workspace",
  "idle_after": "1h"
}
```

### Workspace

A place for files that outlive a run.

| Field | Type | |
|---|---|---|
| `name` | `string` | Its name. That of a shared storage begins with "shared/". |
| `shared` | `boolean`, optional | Whether it is shared storage, which can be on several machines. |
| `nodes` | list of `string` | The machines that have it. A new workspace has none until its first use. |
| `runs` | list of `string`, optional | The IDs of unfinished runs that use it. |
| `size` | `size`, optional | How much it holds, if known. |
| `note` | `string`, optional | Why it cannot be used, if so. |
| `created_at` | `time`, optional | When it was made. |
| `last_used_at` | `time`, optional | When a run last used it. |

```json
{
  "name": "main",
  "nodes": ["lab-1"],
  "runs": ["k3v7q2m5x4"],
  "size": "12GiB",
  "created_at": "2026-03-02T08:47:30Z",
  "last_used_at": "2026-03-02T09:15:02Z"
}
```

### NewWorkspace

A workspace to make.

| Field | Type | |
|---|---|---|
| `name` | `string` | Its name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit. |

```json
{"name": "thesis"}
```

### Pool

All machines that take new work, as if they were one.

| Field | Type | |
|---|---|---|
| `nodes` | `integer` | How many machines there are. |
| `ready` | `integer` | How many of them take new work. The rest of this counts only those. |
| `offered` | [Amount](#amount) | What their owners let the pool use. |
| `reserved` | [Amount](#amount) | What runs hold of that. |
| `free` | [Amount](#amount) | What is left. |
| `largest` | [Amount](#amount) | The most that one run could get right now, since a run has to fit on one machine. |
| `largest_node` | `string`, optional | The machine that has that much. |
| `queued` | `integer` | How many runs wait. |

```json
{
  "nodes": 3,
  "ready": 2,
  "offered": {"cpus": 48, "memory": "192GiB", "disk": "800GiB", "gpus": 2},
  "reserved": {"cpus": 6, "memory": "20GiB", "disk": "22GiB", "gpus": 1},
  "free": {"cpus": 42, "memory": "172GiB", "disk": "778GiB", "gpus": 1},
  "largest": {"cpus": 28, "memory": "112GiB", "disk": "583GiB", "gpus": 1},
  "largest_node": "lab-1",
  "queued": 0
}
```

### Amount

An amount of what machines have.

| Field | Type | |
|---|---|---|
| `cpus` | `number` | CPU cores. |
| `memory` | `size` | Memory. |
| `disk` | `size`, optional | Disk space. In what a machine offers, it is left out if there is no limit. |
| `gpus` | `integer`, optional | Whole GPUs. |

```json
{"cpus": 48, "memory": "192GiB", "disk": "800GiB", "gpus": 2}
```

### Node

A machine of the pool, and what is reserved on it.

| Field | Type | |
|---|---|---|
| `id` | `string` | Its ID. |
| `name` | `string` | Its name. |
| `state` | [NodeState](#nodestate) | Whether it takes new work. |
| `reason` | `string`, optional | Why it does not, if so. |
| `draining` | `boolean` | Whether an administrator is emptying it, whatever its state. |
| `info` | [NodeInfo](#nodeinfo) | What its agent says about it. |
| `reserved` | [Amount](#amount) | What runs and workspaces hold on it. |
| `holds` | list of [Hold](#hold), optional | The runs that hold something, oldest first. |
| `active_runs` | `integer` | How many runs are on it. |
| `workspaces` | `integer` | How many workspaces live there. |
| `workspace_disk` | `size`, optional | What those hold, if known. It is part of what is reserved. |
| `last_seen_at` | `time`, optional | When it was last connected. |

```json
{
  "id": "n4x7c2v3b5",
  "name": "lab-1",
  "state": "ready",
  "draining": false,
  "info": {
    "cpus": 64,
    "memory": "256GiB",
    "os": "linux",
    "arch": "amd64",
    "runtime": "Ubuntu 24.04.3 LTS / 28.3.2",
    "agent": "0.4.0",
    "offer": {"cpus": 32, "memory": "128GiB", "disk": "600GiB", "gpus": 2, "shares": ["lab"]},
    "gpus": [
      {
        "id": "GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10",
        "model": "NVIDIA RTX A6000",
        "memory": "48GiB",
        "in_use": true
      },
      {
        "id": "GPU-7d21e9b4-35c6-4e1f-8a92-c4b05d6f3e21",
        "model": "NVIDIA RTX A6000",
        "memory": "48GiB"
      }
    ],
    "level": 1
  },
  "reserved": {"cpus": 4, "memory": "16GiB", "disk": "17GiB", "gpus": 1},
  "holds": [
    {
      "run": "k3v7q2m5x4",
      "name": "train",
      "user": "ann",
      "mine": true,
      "state": "running",
      "cpus": 4,
      "memory": "16GiB",
      "disk": "5GiB",
      "gpus": 1,
      "devices": ["GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10"],
      "use": {"cpus": 3.6, "memory": "9GiB"},
      "gpu_percent": 94
    }
  ],
  "active_runs": 1,
  "workspaces": 1,
  "workspace_disk": "12GiB",
  "last_seen_at": "2026-03-02T10:20:00Z"
}
```

### NodeInfo

What an agent says about its machine.

| Field | Type | |
|---|---|---|
| `cpus` | `integer` | How many CPU cores it has. |
| `memory` | `size` | How much memory it has. |
| `os` | `string` | The operating system of its containers. |
| `host_os` | `string`, optional | Its own operating system, if its containers run in a virtual machine with another one, as on a Mac. The CPUs and the memory are then those of the virtual machine. |
| `arch` | `string` | Its kind of processor, such as amd64 or arm64. |
| `runtime` | `string` | What runs its containers. |
| `agent` | `string` | The version of its agent. |
| `offer` | [Offer](#offer) | What its owner lets the pool use. |
| `problem` | `string`, optional | Why it cannot take work, if so. |
| `gpus` | list of [GPU](#gpu), optional | All its GPUs, also those that runs cannot get. |
| `no_gpus` | `string`, optional | Why it cannot offer the GPUs it has, if so. |
| `level` | `integer`, optional | What its agent knows how to do. Newer agents have a higher number. |
| `no_apps` | `string`, optional | Why it can run jobs but not apps, if so. |

```json
{
  "cpus": 64,
  "memory": "256GiB",
  "os": "linux",
  "arch": "amd64",
  "runtime": "Ubuntu 24.04.3 LTS / 28.3.2",
  "agent": "0.4.0",
  "offer": {"cpus": 32, "memory": "128GiB", "disk": "600GiB", "gpus": 2, "shares": ["lab"]},
  "gpus": [
    {
      "id": "GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10",
      "model": "NVIDIA RTX A6000",
      "memory": "48GiB",
      "in_use": true
    },
    {
      "id": "GPU-7d21e9b4-35c6-4e1f-8a92-c4b05d6f3e21",
      "model": "NVIDIA RTX A6000",
      "memory": "48GiB"
    }
  ],
  "level": 1
}
```

### Offer

What the owner of a machine lets the pool use.

| Field | Type | |
|---|---|---|
| `cpus` | `number` | CPU cores. |
| `memory` | `size` | Memory. |
| `disk` | `size`, optional | Disk space. Without it, there is no limit. |
| `gpus` | `integer`, optional | Whole GPUs. |
| `allow_images` | list of `string`, optional | Patterns for the images that may run there. Without them, any may. |
| `shares` | list of `string`, optional | The names of the shared storages it has. |
| `paused` | `boolean`, optional | Whether it takes no new work, because its owner has paused it or does not lend it at this hour. |
| `lending` | [Lending](#lending), optional | When its owner lends it, if there are hours for that. |

```json
{"cpus": 32, "memory": "128GiB", "disk": "600GiB", "gpus": 2, "shares": ["lab"]}
```

### Lending

When the owner of a machine lends it to the pool. The times have the machine's own time zone. If its owner has paused it, all of
them are missing.

| Field | Type | |
|---|---|---|
| `hours` | list of `string` | The hours of the week in which it takes new work, by its own clock. |
| `at_end` | `string` | What running work does when they end. It may finish, or it is stopped. {finish|stop} |
| `until` | `time`, optional | Until when it takes new work, if it does. Missing if that has no end. |
| `from` | `time`, optional | When it takes new work again, if it does not now. |
| `stops_at` | `time`, optional | When the work that still runs is stopped. Set some time before. |

```json
{"hours": ["18:00-08:00", "sat,sun"], "at_end": "finish", "until": "2026-03-02T08:00:00Z"}
```

### GPU

A GPU of a machine.

| Field | Type | |
|---|---|---|
| `id` | `string` | What its driver calls it. |
| `model` | `string` | Its model. |
| `memory` | `size`, optional | Its own memory. Without it, the GPU has none of its own. |
| `shares_memory` | `boolean`, optional | Whether it works in the machine's memory instead. |
| `kept` | `boolean`, optional | Whether the owner of the machine keeps it. |
| `problem` | `string`, optional | Why it cannot be used, if so. |
| `in_use` | `boolean`, optional | Whether a run holds it. |

```json
{
  "id": "GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10",
  "model": "NVIDIA RTX A6000",
  "memory": "48GiB",
  "in_use": true
}
```

### Hold

What one run holds on a machine. Whose it is, and which, is left out unless you may see the run.

| Field | Type | |
|---|---|---|
| `run` | `string`, optional | Its ID. |
| `name` | `string`, optional | What it is called. |
| `user` | `string`, optional | Who started it. |
| `mine` | `boolean`, optional | Whether it is yours. |
| `team_app` | `string`, optional | The team app that it belongs to, if any. Only administrators see this. |
| `state` | [RunState](#runstate) | Where it is in its life. |
| `cpus` | `number` | CPU cores. |
| `memory` | `size` | Memory. |
| `disk` | `size`, optional | Disk space that it may use. |
| `gpus` | `integer`, optional | Whole GPUs. |
| `devices` | list of `string`, optional | The IDs of its GPUs. |
| `use` | [Use](#use), optional | What it uses of that right now. |
| `gpu_percent` | `integer`, optional | How busy its GPUs are, on average over all of them. |

```json
{
  "run": "k3v7q2m5x4",
  "name": "train",
  "user": "ann",
  "mine": true,
  "state": "running",
  "cpus": 4,
  "memory": "16GiB",
  "disk": "5GiB",
  "gpus": 1,
  "devices": ["GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10"],
  "use": {"cpus": 3.6, "memory": "9GiB"},
  "gpu_percent": 94
}
```

### LoadHistory

How the pool was used in the last 24 hours.

| Field | Type | |
|---|---|---|
| `now` | [Load](#load) | This moment. |
| `every` | `span` | How long each stretch is. |
| `points` | list of [Load](#load) | One for each stretch, oldest first. A stretch is missing if the server did not run then. |

```json
{
  "now": {
    "at": "2026-03-02T10:20:00Z",
    "offered": {"cpus": 48, "memory": "192GiB", "gpus": 2},
    "reserved": {"cpus": 6, "memory": "20GiB", "gpus": 1},
    "used": {"cpus": 3.8, "memory": "9728MiB", "gpus": 0.94}
  },
  "every": "10m",
  "points": [
    {
      "at": "2026-03-02T09:50:00Z",
      "offered": {"cpus": 48, "memory": "192GiB", "gpus": 2},
      "reserved": {"cpus": 6, "memory": "20GiB", "gpus": 1},
      "used": {"cpus": 3.7, "memory": "9GiB", "gpus": 0.91}
    },
    {
      "at": "2026-03-02T10:00:00Z",
      "offered": {"cpus": 48, "memory": "192GiB", "gpus": 2},
      "reserved": {"cpus": 6, "memory": "20GiB", "gpus": 1},
      "used": {"cpus": 3.8, "memory": "9GiB", "gpus": 0.93}
    }
  ]
}
```

### Load

What machines offered, what was reserved, and what was used.

| Field | Type | |
|---|---|---|
| `at` | `time` | The moment, or when the stretch began. |
| `offered` | [Share](#share) | What the machines offered. |
| `reserved` | [Share](#share) | What runs held of that. |
| `used` | [Share](#share) | What runs really used. |

```json
{
  "at": "2026-03-02T10:20:00Z",
  "offered": {"cpus": 48, "memory": "192GiB", "gpus": 2},
  "reserved": {"cpus": 6, "memory": "20GiB", "gpus": 1},
  "used": {"cpus": 3.8, "memory": "9728MiB", "gpus": 0.94}
}
```

### Share

An amount, on average over a stretch of time.

| Field | Type | |
|---|---|---|
| `cpus` | `number` | CPU cores. |
| `memory` | `size` | Memory. |
| `gpus` | `number` | GPUs. |

```json
{"cpus": 48, "memory": "192GiB", "gpus": 2}
```

### Event

Something that happened to a run or a machine.

| Field | Type | |
|---|---|---|
| `at` | `time` | When. |
| `what` | `string` | What happened. The first four are about runs, the others about machines. One of `started`, `succeeded`, `failed`, `cancelled`, `joined`, `drained`, `resumed`, `removed`, `lost`. |
| `node` | `string`, optional | The machine. |
| `run` | `string`, optional | The ID of the run. |
| `name` | `string`, optional | What the run is called. |
| `user` | `string`, optional | Who started the run. |
| `team_app` | `string`, optional | The team app that the run belongs to, if any. |
| `started_at` | `time`, optional | When the run started, if this is about its end. |

```json
{
  "at": "2026-03-02T09:15:09Z",
  "what": "started",
  "node": "lab-1",
  "run": "k3v7q2m5x4",
  "name": "train",
  "user": "ann"
}
```

### Me

You.

| Field | Type | |
|---|---|---|
| `name` | `string` | Your name. |
| `role` | `string` | Whether you are an administrator. One of `admin`, `member`. |
| `disabled` | `boolean`, optional | Whether you are locked out. |
| `password` | `boolean` | Whether you have a password. |
| `projects` | list of `string` | The projects you are in. |
| `created_at` | `time`, optional | When you were added. |
| `identity` | [Identity](#identity), optional | Your IDs on shared storage. |
| `connected` | `string`, optional | What the sign-in provider calls you, if you connected your account there. |
| `choose_password` | `boolean` | Whether you may set a password without giving the current one. |

```json
{
  "name": "ann",
  "role": "member",
  "password": true,
  "projects": ["default", "imaging"],
  "created_at": "2026-03-02T08:40:12Z",
  "choose_password": false
}
```

### User

A person with an account.

| Field | Type | |
|---|---|---|
| `name` | `string` | Their name. |
| `role` | `string` | Whether they are an administrator. One of `admin`, `member`. |
| `disabled` | `boolean`, optional | Whether they are locked out. |
| `password` | `boolean` | Whether they have a password. |
| `projects` | list of `string` | The projects they are in. |
| `created_at` | `time`, optional | When they were added. |
| `identity` | [Identity](#identity), optional | Their IDs on shared storage. |
| `connected` | `string`, optional | What the sign-in provider calls them, if they connected their account there. |

```json
{
  "name": "ann",
  "role": "member",
  "password": true,
  "projects": ["default", "imaging"],
  "created_at": "2026-03-02T08:40:12Z"
}
```

### Identity

Someone's IDs on shared storage. Runs that use it run under them, so the permissions there apply.

| Field | Type | |
|---|---|---|
| `uid` | `integer` | The number of the user. |
| `gid` | `integer` | The number of the main group. |
| `groups` | list of `integer`, optional | The numbers of other groups. |

```json
{"uid": 5012, "gid": 5000, "groups": [5100]}
```

### NewUser

A person to add.

| Field | Type | |
|---|---|---|
| `name` | `string` | Their name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit. |
| `role` | `string`, optional | Whether they become an administrator. Without it, "member". One of `admin`, `member`. |
| `projects` | list of `string`, optional | The projects to put them in. Without it, none, and they cannot start anything. |

```json
{"name": "ann", "role": "member", "projects": ["default"]}
```

### UserChange

What to change about a person. The rest stays as it is.

| Field | Type | |
|---|---|---|
| `role` | `string`, optional | Whether they are an administrator. One of `admin`, `member`. |
| `disabled` | `boolean`, optional | Whether they are locked out, on every device at once. |
| `identity` | [Identity](#identity), optional | Their IDs on shared storage. A uid of 0 takes them away. |

```json
{"disabled": true}
```

### SignInCode

A code to sign in with once. The portal at /#code=CODE uses it.

| Field | Type | |
|---|---|---|
| `user` | `string` | Whom it is for. |
| `code` | `string` | The code. |
| `expires_at` | `time` | Until when it works. |

```json
{"user": "ann", "code": "EXAMPLE", "expires_at": "2026-03-05T08:40:12Z"}
```

### SignIn

How to sign in: with a name and a password, or with a code alone.

| Field | Type | |
|---|---|---|
| `user` | `string`, optional | Your name. |
| `password` | `string`, optional | Your password. |
| `code` | `string`, optional | A code from an administrator, instead of both. |
| `token_name` | `string`, optional | What to call the new token. Without it, this signs in a browser instead, and the answer has a cookie. |

```json
{"user": "ann", "password": "correct horse battery", "token_name": "nightly report"}
```

### SignInOptions

Ways to sign in besides an account here.

| Field | Type | |
|---|---|---|
| `provider` | `string`, optional | The name of the sign-in provider, if there is one. |

```json
{"provider": "Example University"}
```

### PasswordChange

A new password.

| Field | Type | |
|---|---|---|
| `current` | `string`, optional | The password until now, if you have one. |
| `new` | `string` | The new one, with at least 10 characters. |

```json
{"current": "correct horse battery", "new": "staple gun and tape"}
```

### Token

A token for a program that uses the API.

| Field | Type | |
|---|---|---|
| `id` | `string` | Its ID. This is not a secret. |
| `name` | `string` | What you called it. |
| `token` | `string`, optional | The token itself. You see it only once, when it is made. |
| `created_at` | `time` | When it was made. |
| `expires_at` | `time` | Until when it works. |
| `last_used_at` | `time`, optional | When it was last used. |

```json
{
  "id": "m2x4k5c7w3",
  "name": "nightly report",
  "created_at": "2026-03-02T08:50:00Z",
  "expires_at": "2026-05-31T08:50:00Z",
  "last_used_at": "2026-03-02T10:00:01Z"
}
```

### NewToken

A token to make.

| Field | Type | |
|---|---|---|
| `name` | `string` | What to call it, in at most 100 characters. |

```json
{"name": "nightly report"}
```

### Project

A project, with its limits and what it uses.

| Field | Type | |
|---|---|---|
| `name` | `string` | Its name. |
| `quota` | [Quota](#quota) | The most that its runs may hold at once. |
| `used` | [Quota](#quota) | What they hold now. |
| `queued` | `integer` | How many of its runs wait. |
| `members` | list of `string` | Who may start runs in it. Only administrators see others. |

```json
{
  "name": "imaging",
  "quota": {"cpus": 32, "memory": "128GiB", "gpus": 1, "runs": 0},
  "used": {"cpus": 8, "memory": "32GiB", "gpus": 0, "runs": 2},
  "queued": 1,
  "members": ["ann", "ben"]
}
```

### Quota

Limits for a project, or what it uses. As a limit, 0 means that there is none.

| Field | Type | |
|---|---|---|
| `cpus` | `number` | CPU cores. |
| `memory` | `size` | Memory. |
| `gpus` | `integer` | Whole GPUs. |
| `runs` | `integer` | Runs at the same time. |

```json
{"cpus": 32, "memory": "128GiB", "gpus": 1, "runs": 0}
```

### NewProject

A project to add.

| Field | Type | |
|---|---|---|
| `name` | `string` | Its name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit. |
| `quota` | [Quota](#quota), optional | The most that its runs may hold at once. Without it, there are no limits. |

```json
{
  "name": "imaging",
  "quota": {"cpus": 32, "memory": "128GiB", "gpus": 1, "runs": 0}
}
```

### JoinToken

What lets one machine join the pool. The command for it is: cfab agent join SERVER --token TOKEN

| Field | Type | |
|---|---|---|
| `token` | `string` | The token. It works once. |
| `expires_at` | `time` | Until when it works. |

```json
{"token": "cfj_EXAMPLE", "expires_at": "2026-03-02T11:20:00Z"}
```

### ServerInfo

The server itself.

| Field | Type | |
|---|---|---|
| `version` | `string` | Its version. |
| `fingerprint` | `string` | What tells its built-in certificate from any other. The command cfab login needs it. |
| `install` | `string`, optional | The command that installs the same version of the command line, if this is a release. |
| `max_upload` | `size`, optional | How large the files may be that are sent with one job. A server without this takes none. |
| `address` | `string`, optional | Its address and port in its network, as far as it can tell. Other machines can probably reach it there. |

```json
{
  "version": "0.4.0",
  "fingerprint": "3f8a51c73f8a51c73f8a51c73f8a51c73f8a51c73f8a51c73f8a51c73f8a51c7",
  "install": "curl -fsSL https://github.com/robert-mcdermott/compufab/releases/download/v0.4.0/install.sh | sudo sh",
  "max_upload": "1GiB"
}
```

### Storage

What runs have left on the server.

| Field | Type | |
|---|---|---|
| `keep` | [Keep](#keep) | How long it is kept. |
| `logs` | `size` | How large all logs are. |
| `outputs` | `size` | How large all outputs are. |
| `sent` | `size` | How large all files are that were sent with jobs. |
| `free` | `size`, optional | How much room is left on the same disk, if known. |

```json
{
  "keep": {"log_days": 365, "output_days": 90},
  "logs": "310MiB",
  "outputs": "48GiB",
  "sent": "2GiB",
  "free": "412GiB"
}
```

### Keep

After how many days logs and outputs are deleted. 0 means never.

| Field | Type | |
|---|---|---|
| `log_days` | `integer` | Days for logs. |
| `output_days` | `integer` | Days for outputs, and for the files that were sent with a job. |

```json
{"log_days": 365, "output_days": 90}
```

### ImageLogin

A login for private images.

| Field | Type | |
|---|---|---|
| `registry` | `string` | Where the images are: a registry, or a path there. |
| `user` | `string` | The name to log in with. |
| `everyone` | `boolean`, optional | Whether all projects may use it. |
| `projects` | list of `string` | The projects that may use it, if not all. |
| `changed_by` | `string` | Who made or changed it last. |
| `changed_at` | `time` | When that was. |
| `last_used_at` | `time`, optional | When a machine last got it to download an image. |

```json
{
  "registry": "ghcr.io/acme",
  "user": "acme-bot",
  "projects": ["imaging"],
  "changed_by": "root",
  "changed_at": "2026-03-02T08:05:10Z",
  "last_used_at": "2026-03-02T09:15:03Z"
}
```

### ImageLoginChange

What a login for private images should be.

| Field | Type | |
|---|---|---|
| `user` | `string` | The name to log in with. |
| `password` | `string`, optional | The password, or better a token that can only read these images. It is needed for a new login and for another user. |
| `everyone` | `boolean`, optional | Whether all projects may use it. A login for all of docker.io has to be for everyone. |
| `projects` | list of `string`, optional | The projects that may use it, if not all. |

```json
{"user": "acme-bot", "password": "EXAMPLE", "projects": ["imaging"]}
```

### MetricsToken

What a monitoring system needs to read the metrics.

| Field | Type | |
|---|---|---|
| `token` | `string` | The token. It can do nothing else. |
| `ca` | `string` | The certificate that the server's built-in one can be checked with. |
| `server_name` | `string` | The name in that certificate, whatever address leads to the server. |

```json
{
  "token": "cfab_metrics_EXAMPLE",
  "ca": "-----BEGIN CERTIFICATE-----\n…\n-----END CERTIFICATE-----\n",
  "server_name": "cfab-server.internal"
}
```

### AuditEntry

Something that someone did.

| Field | Type | |
|---|---|---|
| `seq` | `integer` | Its number. Newer entries have a higher one. |
| `at` | `time` | When. |
| `user` | `string`, optional | Who. Without it, the server did it by itself. |
| `action` | `string` | What, such as run.submit or user.add. |
| `target` | `string`, optional | To whom or what, such as the ID of a run. |
| `detail` | `string`, optional | What else is known. |
| `from` | `string`, optional | The network address of whoever did it. |

```json
{
  "seq": 1204,
  "at": "2026-03-02T09:15:02Z",
  "user": "ann",
  "action": "run.submit",
  "target": "k3v7q2m5x4",
  "detail": "docker.io/library/python:3.12-slim-bookworm in project default",
  "from": "192.0.2.17"
}
```

### NewTeamApp

An app for a project. What is left out comes from its template.

| Field | Type | |
|---|---|---|
| `name` | `string` | What to call it. It becomes part of its address, so it has 1 to 40 lowercase letters, digits or dashes. It cannot be changed later. |
| `project` | `string` | The project whose members can open it. |
| `template` | `string` | The name of the app in the catalog. |
| `title` | `string`, optional | What people call it. Without it, the title of the template. |
| `cpus` | `number`, optional | How many CPU cores to reserve. |
| `memory` | `size`, optional | How much memory to reserve. |
| `disk` | `size`, optional | How much it may write on its machine, together with its files. |
| `gpus` | `integer`, optional | How many whole GPUs to reserve. 0 means none, even if the template has some. |
| `gpu_model` | `string`, optional | The model that each GPU must be. Empty means any. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `env` | object of `string`, optional | Variables for the app, by name, on top of those of the template. |
| `no_files` | `boolean`, optional | Whether it keeps no files. Then it can run on any machine. |
| `secrets` | object of `string`, optional | Variables that nobody can read again, such as passwords, by name. Only the machine that runs the app gets them. |

```json
{
  "name": "wiki",
  "project": "default",
  "template": "wiki",
  "title": "Team wiki",
  "memory": "1GiB",
  "env": {"THEME": "dark"},
  "secrets": {"ADMIN_PASSWORD": "EXAMPLE"}
}
```

### NewTeamAppSettings

What is different from the template.

| Field | Type | |
|---|---|---|
| `title` | `string`, optional | What people call it. Without it, the title of the template. |
| `cpus` | `number`, optional | How many CPU cores to reserve. |
| `memory` | `size`, optional | How much memory to reserve. |
| `disk` | `size`, optional | How much it may write on its machine, together with its files. |
| `gpus` | `integer`, optional | How many whole GPUs to reserve. 0 means none, even if the template has some. |
| `gpu_model` | `string`, optional | The model that each GPU must be. Empty means any. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `env` | object of `string`, optional | Variables for the app, by name, on top of those of the template. |
| `no_files` | `boolean`, optional | Whether it keeps no files. Then it can run on any machine. |

```json
{
  "title": "Team wiki",
  "memory": "1GiB",
  "env": {"THEME": "dark"}
}
```

### TeamAppSettings

What is different from the template.

| Field | Type | |
|---|---|---|
| `title` | `string`, optional | What people call it. Without it, the title of the template. |
| `cpus` | `number`, optional | How many CPU cores to reserve. |
| `memory` | `size`, optional | How much memory to reserve. |
| `disk` | `size`, optional | How much it may write on its machine, together with its files. |
| `gpus` | `integer`, optional | How many whole GPUs to reserve. 0 means none, even if the template has some. |
| `gpu_model` | `string`, optional | The model that each GPU must be. Empty means any. |
| `gpu_memory` | `size`, optional | How much memory each GPU must have at least. |
| `env` | object of `string`, optional | Variables for the app, by name, on top of those of the template. |
| `no_files` | `boolean`, optional | Whether it keeps no files. Then it can run on any machine. |

```json
{
  "title": "Team wiki",
  "memory": "1GiB",
  "env": {"THEME": "dark"}
}
```

### TeamAppChange

What to change about a team app.

| Field | Type | |
|---|---|---|
| `version` | `integer`, optional | The version of the template to use. 0 means the newest. |
| `settings` | [NewTeamAppSettings](#newteamappsettings), optional | All settings that are different from the template. They replace those that there were. |
| `secrets` | object of `string`, optional | Secret variables to add or replace. Others stay. |
| `remove_secrets` | list of `string`, optional | The names of secret variables to remove. |

```json
{"version": 0}
```

### TeamApp

An app that belongs to a project.

| Field | Type | |
|---|---|---|
| `name` | `string` | What it is called in its address. |
| `title` | `string` | What people call it. |
| `description` | `string`, optional | What it is for. |
| `project` | `string` | The project whose members can open it. |
| `state` | [TeamState](#teamstate) | How it is doing. |
| `reason` | `string`, optional | Why it is in this state, in words, if there is more to say. |
| `can_open` | `boolean` | Whether you are in its project, and so can open it. |
| `ready_at` | `time`, optional | Since when it can be used. |
| `manage` | [TeamAppDetails](#teamappdetails), optional | What only administrators see. |

```json
{
  "name": "wiki",
  "title": "Team wiki",
  "description": "Pages that everyone in the project can edit.",
  "project": "default",
  "state": "running",
  "can_open": true,
  "ready_at": "2026-03-02T08:20:09Z",
  "manage": {
    "template": "wiki",
    "version": 2,
    "latest": 2,
    "previous": 1,
    "settings": {
      "title": "Team wiki",
      "memory": "1GiB",
      "env": {"THEME": "dark"}
    },
    "secrets": ["ADMIN_PASSWORD"],
    "spec": {
      "name": "Team wiki",
      "image": "ghcr.io/acme/wiki:2.1",
      "env": {"THEME": "dark"},
      "cpus": 1,
      "memory": "1GiB",
      "disk": "10GiB",
      "on_node_loss": "rerun",
      "outputs": "/outputs",
      "workspace": "wiki",
      "workspace_path": "/data",
      "app": {
        "template": "wiki",
        "version": 2,
        "port": 8080,
        "ready": "/healthz",
        "open": "/",
        "directory": "/data"
      }
    },
    "run": "w5e3k7i2q6",
    "node": "lab-2",
    "files_on": "lab-2",
    "files_size": "340MiB",
    "created_by": "root",
    "created_at": "2026-03-02T08:04:31Z"
  }
}
```

### TeamAppDetails

What administrators see of a team app.

| Field | Type | |
|---|---|---|
| `template` | `string` | The name of the app in the catalog. |
| `version` | `integer` | The version of the template that it uses. |
| `latest` | `integer`, optional | The newest version. Missing if the app is not in the catalog any more. |
| `previous` | `integer`, optional | The version that it used before the last update. |
| `settings` | [TeamAppSettings](#teamappsettings) | What is different from the template. |
| `secrets` | list of `string` | The names of its secret variables. |
| `spec` | [RunSpec](#runspec) | What comes of the template and the settings, without the secret variables. |
| `run` | `string`, optional | The ID of its run, or of the last one. It leads to its output. |
| `node` | `string`, optional | The machine it is on. |
| `files_on` | `string`, optional | The machine that has its files. |
| `files_size` | `size`, optional | What they take up, if that is known. |
| `restarts` | `integer`, optional | How often it ended and was started again, since it was last changed or stopped. |
| `last_end` | `string`, optional | Why it ended the last time. |
| `last_end_at` | `time`, optional | When that was. |
| `created_by` | `string` | Who added it. |
| `created_at` | `time` | When. |

```json
{
  "template": "wiki",
  "version": 2,
  "latest": 2,
  "previous": 1,
  "settings": {
    "title": "Team wiki",
    "memory": "1GiB",
    "env": {"THEME": "dark"}
  },
  "secrets": ["ADMIN_PASSWORD"],
  "spec": {
    "name": "Team wiki",
    "image": "ghcr.io/acme/wiki:2.1",
    "env": {"THEME": "dark"},
    "cpus": 1,
    "memory": "1GiB",
    "disk": "10GiB",
    "on_node_loss": "rerun",
    "outputs": "/outputs",
    "workspace": "wiki",
    "workspace_path": "/data",
    "app": {
      "template": "wiki",
      "version": 2,
      "port": 8080,
      "ready": "/healthz",
      "open": "/",
      "directory": "/data"
    }
  },
  "run": "w5e3k7i2q6",
  "node": "lab-2",
  "files_on": "lab-2",
  "files_size": "340MiB",
  "created_by": "root",
  "created_at": "2026-03-02T08:04:31Z"
}
```

### Error

What went wrong.

| Field | Type | |
|---|---|---|
| `error` | `string` | The problem, in words for people. |
| `field` | `string`, optional | The part of the request that it is about, if any. |

```json
{"error": "must be a size such as \"512MiB\"", "field": "memory"}
```

### RunState

Where a run is in its life.

| Value | |
|---|---|
| `queued` | It waits for room |
| `assigned` | It has a machine, which does not know yet |
| `preparing` | Its image is being downloaded, or its container made |
| `running` | Its program runs |
| `stopping` | It was told to stop, and is about to end |
| `unreachable` | Its machine is not connected. It may still be going there |
| `succeeded` | It ended without an error |
| `failed` | It ended with an error, or something else went wrong |
| `cancelled` | It was stopped |

### TeamState

How a team app is doing.

| Value | |
|---|---|
| `running` | It can be opened |
| `starting` | It is about to run |
| `waiting` | It waits for room, or for the machine that has its files |
| `stopping` | It is about to end, and starts again if only its settings have changed |
| `stopped` | An administrator has stopped it, or its files are gone. The reason says so |
| `unreachable` | Its machine is not connected. It may still be running there |

### NodeState

Whether a machine takes new work, and if not, why.

| Value | |
|---|---|
| `ready` | It takes new work |
| `draining` | An administrator is emptying it |
| `paused` | Its owner wants it back, or does not lend it at this hour |
| `problem` | Something there has to be repaired |
| `offline` | It is not connected |
