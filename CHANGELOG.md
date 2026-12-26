# Changes

What each release brings. To get the latest one, run `sudo cfab update`, after a [backup](docs/install.md#back-up).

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
