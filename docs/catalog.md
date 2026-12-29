# Apps in the catalog

People launch only what is in the catalog. CompuFab brings two apps, JupyterLab with and without a GPU. Under **Apps**, an
administrator can add others, and change or remove any.

## Add your own

An app is a container image that serves web pages on one port. It needs no login of its own, because only the person who
started it gets in, or the members of a project if it is [for a team](team-apps.md). This one shows the files in a workspace.
Save it as `files.json`:

```json
{
  "title": "File list",
  "description": "Shows the files in a workspace, to look at or download.",
  "image": "docker.io/library/python:3.12-slim-bookworm",
  "command": ["python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"],
  "port": 8000,
  "workspace": "/workspace",
  "cpus": 0.5,
  "memory": "256MiB",
  "disk": "5GiB",
  "idle_after": "1h"
}
```

```bash
cfab templates set files files.json
```

- **`command`** should make the app listen on 127.0.0.1, where nothing else on the machine can reach it.
- **`workspace`** is the directory in which the app keeps files. Whatever it saves elsewhere is lost. Shared storage works only
  with one at the top, such as `/workspace`.
- **`idle_after`** is how long it may go unused before it is stopped. Team apps are not.
- **`image`** should name an exact version. A machine downloads an image once and never looks for a newer one of the same name.

The same can be done in the portal, with **Add an app** on the Apps page:

![The form for an app in the catalog, with its title, image, command, port and the directory for files](images/template.webp "An app of your own")

## Change one

To change an app, get its template with `cfab templates show files`, edit it and set it again. Apps that are running keep the
version they started with. [Team apps](team-apps.md#change-or-update-one) keep theirs until you update them.

## Images that need a login

Add the [login](private-images.md) first, and choose the projects that may use it. People see the app in the catalog in any
case, but can launch it only in one of those projects.
