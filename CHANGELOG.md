# Changes

What each release brings. To get the latest one, run `sudo cfab update`, after a [backup](docs/backup.md#back-up).

## 0.10.0

- **Apps for a team.** An administrator can give a project an app that all its members open, such as a wiki or a dashboard,
  with **For a team** on the Apps page or with `cfab team-apps add`. It keeps its address and its files, runs all the time,
  and starts again by itself when it ends. [The guide](docs/team-apps.md) shows how.
- **Update, and go back.** A team app stays with its version from the catalog until an administrator updates it, and can return
  to the one before.
- **Apps are told who is there.** The server adds the header `CompuFab-User` to every request, so that an app can do without a
  login of its own.
- **`cfab open`** also opens the app of a team, by its name.

Update the server first, then the machines. The files of a team app are on one machine and are not backed up, so do not keep
anything there that you cannot do without.

## 0.9.0

- **Use private images.** An administrator adds a login for a registry, or for a path there, with `cfab registries add` or in
  the portal under **Private images**, and chooses the projects that may use it. Machines then download those images by
  themselves. Before, someone had to pull them on every machine. [The guide](docs/private-images.md) shows how.
- **Images stay with the projects that may use them.** Others are refused, also on a machine that has the image already.
- **Machines do not keep the login.** Each gets it from the server for one download, and the audit log says which one and when.

Update the server first, then the machines. Runs with private images go only to machines whose agent has this version. If you
have pulled images by hand, those go on working as before, until you add a login for where they come from.

## 0.8.0

- **Send files with a job.** `cfab run --send train.py` puts a script or a whole folder into the job's container, where its
  command starts. In the portal, drop them on the **New job** form. Before, they had to be in a workspace.
  [The guide](docs/files.md#send-files-with-a-job) shows how. The files are kept as long as the job's results.
- **AI assistants can write files for a job,** such as a script. With `cfab mcp --send-from`, they can also send files from one
  folder on your computer.
- **Results no longer get lost with Podman.** If a machine was busy, Podman sometimes sent nothing when asked for the files of a
  job that had just ended. CompuFab took that for a job without files, and deleted them. Now it asks again. The same could
  happen to the last lines that a job printed.

Update the server first, then the machines. Jobs with files go only to machines whose agent has this version.

## 0.7.0

- **AI assistants can use the pool.** `cfab mcp` gives Claude Code, and others that support MCP, tools to see what is free,
  start jobs, follow them and read their results. You can keep one to looking, to a project, or to a number of GPUs.
  [The guide](docs/assistants.md) shows how.
- **Runs that an assistant started are marked** in the portal, in `cfab show` and in the audit log.
- **A job that started again says why correctly.** Its output said that the node was lost, also when the owner of the machine
  had only taken that back.

## 0.6.0

- **Lend a workstation only at some hours,** for example every night and all weekend. Its owner sets them on the machine with
  `cfab agent offer --hours`, and chooses whether running work may finish at their end or is stopped after a warning.
  [The guide](docs/machines.md#lend-it-only-at-some-hours) explains it. An agent that still runs an older version takes no work
  once hours are set, so restart it after the update.
- **Waiting runs say when to expect a machine back** that has hours, and the dashboard shows it too.
- **A job that may start again elsewhere** does so however often the owner of its machine takes that back. Before, the third
  time was the last.

## 0.5.1

- **JupyterLab without a workspace.** It failed to start if one chose **None** as the workspace. Now it starts with an empty
  folder, and the form says that its files are lost when the app ends.
- **A job no longer gets stuck** if its machine is removed at the very moment the job is given to it. It goes to another one.

## 0.5.0

- **Notebooks and other apps on Macs.** A Mac in the pool can now run apps too, and not only jobs. They still run in Linux
  containers, so they cannot use the Mac's GPU. [Macs in the pool](docs/machines.md#macs) says how to give them more room.
- **An address that works.** If you open the portal as `localhost`, **Add a machine** now shows the address at which other
  machines probably reach the server.
- **Clearer words.** The button that starts a job is called **New job**. When no machine can run an app, the portal says why.

## 0.4.0

- **An API for your own programs.** Whatever the portal does, a program can do too. [The API](docs/api.md) shows how, from the
  first request to a script that runs a job and gets its files, and the [reference](docs/api-reference.md) lists every request.
  Each server also describes its API in the OpenAPI format, from which other tools make clients.

## 0.3.0

- **A color for each resource.** In the portal, CPUs are blue, memory is teal and GPUs are orange, in every bar, gauge and
  chart. Strong colors are your own runs, or what is really used. Light ones are other people's runs, or what is only
  reserved.

## 0.2.0

- **Metrics for monitoring.** Prometheus and similar systems can collect how long runs wait and take to start, how much of the
  pool is used, and why runs fail. `cfab metrics token` prints what they need. See
  [Metrics](docs/monitoring.md#metrics). Update the machines too, so that they tell why runs fail.
- The programs now say correctly that they were built from the unchanged source.

## 0.1.0

The first release. CompuFab is young: try it, but do not rely on it for important work yet.

- **A pool from ordinary computers.** Each machine runs an agent, and its owner decides how much of it to share. It opens no
  port.
- **Jobs** in containers, with limits on CPUs, memory, disk space and time. They go on when the server or the agent restarts.
- **Apps** such as JupyterLab from a web portal, on whichever machine has room, with files that are there again next time.
- **NVIDIA GPUs,** by number, model or memory.
- **Fair turns** between projects and people, with limits for each project.
- **A dashboard** that shows what is free, who waits for what, and how much is really used.
- **Local accounts,** and optional signing in through Microsoft Entra ID or another OpenID Connect provider. This has been
  tested with Keycloak, but not yet with real Entra ID.
- **Installing with one command,** `cfab update` for later releases, and backup and restore with one command each.

Known limits: web apps need machines with Linux; a Mac can only run jobs. Podman without root has not been tested.
