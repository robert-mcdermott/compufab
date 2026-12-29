# Apps for a team

Most apps belong to the person who launched them. A team app belongs to a project instead: a wiki, a dashboard or a small tool
of your own that everyone in the project uses. It has an address that stays the same, runs all the time, and starts again by
itself.

![The page of a team app called Team wiki, with its address, a newer version in the catalog, and what it uses](images/team-app.webp "What an administrator sees of a team app")

## Open one

Your team's apps are on the **Apps** page, under **Team apps**. Click **Open**.

You can bookmark the address that an administrator gives you, or send it to others in the project. It looks like this:

```text
https://fab.example.org:8443/open/wiki
```

Whoever follows it signs in first, if they have not yet. People who are not in the project do not get in, and are not told that
there is such an app. If it is just starting, the page waits and then opens it.

`cfab team-apps` lists the apps with their addresses, and `cfab open wiki` prints a link that also signs you in.

## Add one

Only administrators can do this.

1. The app has to be [in the catalog](catalog.md). Any container that serves a web page can be.
2. On the **Apps** page, choose **For a team** next to it. Give it a name and choose the project.

Or with a command:

```bash
cfab team-apps add wiki --app wiki --project web --title "Team wiki"
```

- **The name** becomes part of the address and cannot be changed later. The title can.
- **CPUs, memory and disk space** come from the catalog, unless you give others, such as `--memory 2GiB`. They stay reserved
  for as long as the app exists. They count towards the project's limits, and not as anyone's own.
- **Variables** such as `--env THEME=dark` are added to those of the catalog.
- **Secret variables,** such as passwords, are for `--secret ADMIN_PASSWORD`. It asks for the value, so that this does not end
  up in your shell's history. A script can send it through a pipe, with one line for each secret.
- **`--no-files`** is for an app that keeps no files. Then it can run on any machine, and move to another one.

To see how it is doing, and what it prints:

```bash
cfab team-apps show wiki
```

```bash
cfab team-apps logs -f wiki
```

Administrators can add an app for a project that they are not in, but cannot open it then.

## Who is there

The app needs no login of its own. The server tells it with every request who sent that, in the header `CompuFab-User`:

```text
CompuFab-User: ann
```

It takes out any such header that a browser sent, so the app can rely on it. An app that can sign people in by a header, which
is often called a trusted header or proxy authentication, needs only this name. Otherwise it asks for its own login as well.

People's own apps get the header too.

## If something goes wrong

| What happens | What the app does |
|---|---|
| It ends or crashes | It starts again after 10 seconds. If that goes on, it waits longer each time, up to 5 minutes |
| The server or the agent restarts | It goes on running |
| Its machine restarts | It starts again there |
| Its machine is gone, or its owner takes it back | With files, it waits for that machine. Without any, it starts on another one, after 5 minutes if the machine is gone |
| Its machine is drained | Without files, it moves if there is room elsewhere. With files, it stays, and the machine's page says so |

Its page says how often it has started again, and why it ended the last time. CompuFab notices when an app ends, but not when it
hangs. Then stop it and start it again:

```bash
cfab team-apps stop wiki
```

```bash
cfab team-apps start wiki
```

Machines that are lent [only at some hours](machines.md#lend-it-only-at-some-hours) get no team apps.

## Its files

An app keeps what it saves in the directory that the catalog names for it. These files are still there after it was stopped,
changed or updated.

**The files are on one machine, and CompuFab does not back them up.** If that machine breaks, they are lost. So do not keep
anything there that you cannot do without, or make copies of it yourself. The app's page says which machine it is.

If you remove that machine from the pool with `--force`, the app stops, and its page says why. When you start it again, it
begins without any files.

## Change or update one

`cfab team-apps change` changes one setting and leaves the others as they are:

```bash
cfab team-apps change wiki --memory 4GiB
```

If the setting matters to the app, it stops and starts again with it, which takes a moment. A new title does not.

When you change the app in the catalog, for example to a newer image, team apps go on with the version that they have. This
uses the newest one:

```bash
cfab team-apps update wiki
```

If it does not work, go back to the version before:

```bash
cfab team-apps update wiki --back
```

That changes the program, but not its files. Some apps convert their files when they are updated, and an older version may not
be able to read those.

## Remove one

```bash
cfab team-apps remove wiki
```

If the app has files, this says so and does nothing. `--delete-files` removes them too, for good.

## What to know

- **Only people with a browser can use it.** Programs, webhooks and visitors without an account cannot reach it.
- **Add only apps that you trust.** Unless apps have [names of their own](architecture.md#opening-an-app), they all share the
  server's name, and a browser sends the cookies of one app to the others. CompuFab's own cookies never reach them.
- **Secret variables are not encrypted on the server.** It has to hand them on to the machine, so they are also in
  [backups](backup.md#back-up). Nobody can read them in the portal, with a command or through the API. Whoever has
  administrator rights on the machine can.
- **There is one copy of each app.** While it is updated or its machine restarts, nobody can use it.
- **Shared storage** cannot be used for team apps so far.
