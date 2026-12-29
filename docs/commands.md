# All commands

`cfab help` prints this list, and `--help` after a command prints its options. Options go before anything else that a command
needs. This page is written by the program itself.

## Jobs

### `cfab run [options] IMAGE [COMMAND...]`

Run a job and follow its output.

| Option | |
|---|---|
| `--cpus NUMBER` | CPUs to reserve (default 1) |
| `-d` | Print the run's ID and return at once |
| `--disk SIZE` | Size of the disk space it may use, with its workspace (default 5GiB) |
| `--env NAME=VALUE` | NAME=VALUE to set in the container; may be repeated |
| `--gpu-memory MEMORY` | Memory that each must have at least, such as 24GiB; without --gpus, this asks for one |
| `--gpu-model MODEL` | A model they must be of, such as A100; without --gpus, this asks for one |
| `--gpus NUMBER` | GPUs to reserve |
| `--memory MEMORY` | Memory to reserve, such as 512MiB (default 1GiB) |
| `--name LABEL` | A label for you to recognize the run by |
| `--outputs DIRECTORY` | Directory in the container whose files are kept (default "/outputs") |
| `--project PROJECT` | Project to run in (default: the only one you have, or "default") |
| `--rerun` | If its machine is lost, start it again on another; only for work that is safe to repeat |
| `--send FILE` | A file or folder for the job, which finds it in /job and starts there; . means what is in this folder; may be repeated |
| `--time-limit DURATION` | Stop it after this long, such as 2h; short runs can often start sooner |
| `--workspace NAME` | One of your workspaces by name, or shared/NAME; it appears at /workspace |

### `cfab runs`

List recent runs.

### `cfab show RUN`

Show one run, and why it is waiting.

### `cfab logs [-f] RUN`

Print a run's output.

| Option | |
|---|---|
| `-f` | Keep going until the run ends |

### `cfab outputs [--to DIR] RUN`

List or download the files a run left.

| Option | |
|---|---|
| `--sent` | Instead of what the run left, the files that were sent with it |
| `--to DIRECTORY` | Download into this directory, which is created if needed |

### `cfab stop RUN`

Stop a run.

### `cfab lock | unlock RUN`

Keep a run from being stopped by mistake.

### `cfab nodes`

Show the machines and what is free.

## Apps, such as JupyterLab

### `cfab templates`

List the apps there are.

### `cfab launch [options] APP`

Start one, and make a link that opens it.

| Option | |
|---|---|
| `--cpus NUMBER` | CPUs to reserve (default: what the app suggests, as for the next ones) |
| `-d` | Print the run's ID and return at once |
| `--disk SIZE` | Size of the disk space it may use, with its workspace |
| `--gpu-memory MEMORY` | Memory that each must have at least, such as 24GiB |
| `--gpu-model MODEL` | A model they must be of, such as A100 |
| `--gpus NUMBER` | GPUs to reserve; 0 means none |
| `--idle-after DURATION` | Stop it after this long without use; 0 means never |
| `--memory MEMORY` | Memory to reserve, such as 4GiB |
| `--name LABEL` | A label for you to recognize it by |
| `--project PROJECT` | Project to run in (default: the only one you have, or "default") |
| `--time-limit DURATION` | Stop it after this long, even if it is in use |
| `--workspace NAME` | Where your files are: the name of a workspace, shared/NAME, or none (default "main") |

### `cfab open RUN | TEAM-APP`

Make another link, or one to an app of your team.

### `cfab extend RUN`

Keep one going that nobody has used lately.

### `cfab team-apps`

List the apps of your teams, with their addresses.

### `cfab workspaces`

List the places where your files are kept.

### `cfab workspaces add | remove NAME`

Create one, or delete it with its files.

## Access

### `cfab login SERVER --token TOKEN [--fingerprint HEX]`

Log in, with a token from the portal or from an administrator.

| Option | |
|---|---|
| `--fingerprint FINGERPRINT` | The server's fingerprint; needed unless its certificate is publicly trusted |
| `--token TOKEN` | API token (or set CFAB_TOKEN) |

### `cfab portal`

Make a link that opens the web portal.

### `cfab mcp [options]`

Let an AI assistant use the pool, as you.

| Option | |
|---|---|
| `--max-gpus NUMBER` | Number of GPUs that runs of assistants may have or wait for at once (default: only the project's limit) |
| `--project PROJECT` | Keep the assistant to this project |
| `--read-only` | Let the assistant look at runs, but not start or stop any |
| `--save-to DIRECTORY` | Let the assistant save files of runs, in a directory of their own below this one |
| `--send-from DIRECTORY` | Let the assistant send files from this directory with a job |

## This machine, for its owner

### `cfab agent join SERVER --token TOKEN`

Add it to a pool.

| Option | |
|---|---|
| `--name NAME` | Name for this node (default: the machine's own name) |
| `--state DIRECTORY` | Directory for the agent's identity and runs (default "~/.config/cfab/agent", or as root "/var/lib/cfab/agent") |
| `--token TOKEN` | Token from: cfab nodes token (or set CFAB_JOIN_TOKEN) |

### `cfab agent`

Run the agent.

| Option | |
|---|---|
| `--runtime SOCKET` | Docker or Podman socket (default: look in the usual places) |
| `--state DIRECTORY` | Directory of the agent's identity and runs (default "~/.config/cfab/agent", or as root "/var/lib/cfab/agent") |

### `cfab agent offer [options]`

Show or change what the pool may use.

| Option | |
|---|---|
| `--allow-image PATTERN` | Pattern of images that may run, such as 'registry.example.org/\*'; may be repeated. 'any' lifts the restriction |
| `--at-end WHAT` | What running work does at the end of those hours: finish (the default) or stop |
| `--cpus NUMBER` | CPUs the pool may use; 0 means all |
| `--disk SPACE` | Disk space the pool may use, such as 200GiB; 0 means most of what is free |
| `--gpu ID` | ID of a GPU the pool may use, or how it begins; may be repeated. 'all' and 'none' work too |
| `--hours WHEN` | When this machine takes work, such as 'mon-fri 18:00-08:00', '18:00-08:00' for every day or 'sat,sun' for whole days; may be repeated. 'always' lifts the restriction |
| `--memory MEMORY` | Memory the pool may use, such as 32GiB; 0 means all but a tenth |
| `--share NAME=DIRECTORY` | NAME=DIRECTORY of storage that this machine shares with others; may be repeated. {user} in it stands for the user's name. 'none' takes all away |
| `--state DIRECTORY` | Directory of the agent's identity and runs (default "~/.config/cfab/agent", or as root "/var/lib/cfab/agent") |
| `--warn DURATION` | With --at-end stop: how long before that its users are told, and no more work is taken (default 15m) |

### `cfab agent pause [--evict]`

Take no new work, or stop it all.

| Option | |
|---|---|
| `--evict` | Also stop what is running |
| `--state DIRECTORY` | Directory of the agent's identity and runs (default "~/.config/cfab/agent", or as root "/var/lib/cfab/agent") |

### `cfab agent resume`

Take work again.

| Option | |
|---|---|
| `--for LONG` | Take work for this long outside the machine's hours too, such as 3h or 7d |
| `--state DIRECTORY` | Directory of the agent's identity and runs (default "~/.config/cfab/agent", or as root "/var/lib/cfab/agent") |

## The pool, for administrators

### `cfab server init`

Create a server.

| Option | |
|---|---|
| `--data DIRECTORY` | Directory for the server's data (default "~/.config/cfab/server", or as root "/var/lib/cfab/server") |

### `cfab server`

Run the server.

| Option | |
|---|---|
| `--app-domain DOMAIN` | Open apps at names below this domain instead, such as RUN.apps.example.org; needs a wildcard DNS record, and a wildcard certificate if --cert is used |
| `--app-ports PORTS` | Ports at which apps are opened, one for each; or "none" (default "8500-8599") |
| `--cert FILE` | Certificate file for browsers, in PEM format (default: the built-in one, which they will not trust) |
| `--data DIRECTORY` | Directory of the server's data (default "~/.config/cfab/server", or as root "/var/lib/cfab/server") |
| `--hosts NAMES` | Extra names for the built-in certificate, separated by commas |
| `--key FILE` | Private key file for --cert |
| `--listen ADDRESS` | Address to listen on (default ":8443") |
| `--lost-after DURATION` | How long a node may be away before runs that allow it start again elsewhere (default 5m0s) |
| `--max-outputs SIZE` | Largest size of the files kept for one run (default 10GiB) |
| `--max-upload SIZE` | Largest size of the files that are sent with one job (default 1GiB) |
| `--oidc-client ID` | The client ID that the provider gave to CompuFab |
| `--oidc-issuer ADDRESS` | Let people also sign in through the OpenID Connect provider at this address, such as https://login.microsoftonline.com/TENANT-ID/v2.0 |
| `--oidc-name NAME` | What people call the provider, for the button: "Sign in with NAME" |
| `--oidc-new-accounts` | Give whoever the provider lets in an account, as a member without a project (default: only connect accounts that exist) |
| `--oidc-secret FILE` | File with the client secret that goes with it |

### `cfab server token`

Make another administrator token.

| Option | |
|---|---|
| `--data DIRECTORY` | Directory of the server's data (default "~/.config/cfab/server", or as root "/var/lib/cfab/server") |

### `cfab server backup FILE`

Save everything the server knows; it may be running.

| Option | |
|---|---|
| `--data DIRECTORY` | Directory of the server's data (default "~/.config/cfab/server", or as root "/var/lib/cfab/server") |
| `--no-outputs` | Leave out the files that runs left, which may be most of it |

### `cfab server restore FILE`

Make a server from that again.

| Option | |
|---|---|
| `--data DIRECTORY` | Directory for the server's data; empty, unless FILE is the copy made before an upgrade (default "~/.config/cfab/server", or as root "/var/lib/cfab/server") |
| `--keep-queue` | Start the runs that were waiting, even if they may have run since |

### `cfab nodes token`

Make a token that lets one machine join.

### `cfab nodes drain | resume NODE`

Keep new work off a node, or let it back.

### `cfab nodes remove [--force] NODE`

Remove a node.

| Option | |
|---|---|
| `--force` | Even if it has unfinished runs or workspaces. Runs started with --rerun move, the rest are marked failed, and workspaces are given up. Containers and files there stay as they are |

### `cfab users`

List people.

### `cfab users add NAME [options]`

Add someone and make their sign-in link.

| Option | |
|---|---|
| `--admin` | Make them an administrator |
| `--project PROJECT` | Project to put them in; may be repeated (default "default") |

### `cfab users link NAME`

Make a new link, if they are locked out.

### `cfab users disable | enable NAME`

Stop someone's access, or restore it.

### `cfab users identity NAME [options]`

Set their user ID on shared storage.

| Option | |
|---|---|
| `--gid ID` | Their primary group's ID |
| `--groups IDS` | IDs of their other groups, separated by commas |
| `--uid ID` | Their user ID on shared storage; without it, they can no longer use any |

### `cfab projects`

List projects, their limits and use.

### `cfab projects add NAME [options]`

Create a project.

| Option | |
|---|---|
| `--cpus NUMBER` | CPUs it may use at once; 0 means no limit |
| `--gpus NUMBER` | GPUs it may use at once; 0 means no limit |
| `--memory MEMORY` | Memory it may use at once; 0 means no limit |
| `--runs NUMBER` | Runs it may have going at once; 0 means no limit |

### `cfab projects limit NAME [options]`

Change what it may use at once.

| Option | |
|---|---|
| `--cpus NUMBER` | CPUs it may use at once; 0 means no limit |
| `--gpus NUMBER` | GPUs it may use at once; 0 means no limit |
| `--memory MEMORY` | Memory it may use at once; 0 means no limit |
| `--runs NUMBER` | Runs it may have going at once; 0 means no limit |

### `cfab projects join | leave NAME USER`

Change who is in it.

### `cfab templates show NAME`

Print an app's template.

### `cfab templates set NAME FILE`

Add an app, or a new version of one.

### `cfab templates remove NAME`

Take an app out of the catalog.

### `cfab team-apps add NAME [options]`

Give a project an app that all its members use.

| Option | |
|---|---|
| `--app APP` | The app of the catalog that it is |
| `--cpus NUMBER` | CPUs to reserve |
| `--disk SIZE` | Size of the disk space it may use, with its files |
| `--env NAME=VALUE` | NAME=VALUE to set for the app; may be repeated |
| `--gpu-memory MEMORY` | Memory that each must have at least, such as 24GiB |
| `--gpu-model MODEL` | A model they must be of, such as A100 |
| `--gpus NUMBER` | GPUs to reserve; 0 means none |
| `--memory MEMORY` | Memory to reserve, such as 4GiB |
| `--no-files` | It keeps no files, so any machine will do |
| `--project PROJECT` | The project whose members can open it |
| `--secret NAME` | NAME of a variable to ask for, which nobody can read again; may be repeated |
| `--title CALL` | What people call it (default: what the catalog says, as for the next ones) |

### `cfab team-apps show NAME`

Show how one is doing.

### `cfab team-apps logs [-f] NAME`

Print its output.

| Option | |
|---|---|
| `-f` | Keep going until it is stopped or changed |

### `cfab team-apps change NAME [options]`

Change its settings.

| Option | |
|---|---|
| `--cpus NUMBER` | CPUs to reserve |
| `--disk SIZE` | Size of the disk space it may use, with its files |
| `--env NAME=VALUE` | NAME=VALUE to set for the app; may be repeated |
| `--gpu-memory MEMORY` | Memory that each must have at least, such as 24GiB |
| `--gpu-model MODEL` | A model they must be of, such as A100 |
| `--gpus NUMBER` | GPUs to reserve; 0 means none |
| `--memory MEMORY` | Memory to reserve, such as 4GiB |
| `--no-env NAME` | NAME of a variable to take away again; may be repeated |
| `--no-files` | Whether it keeps no files; those that it has stay where they are |
| `--no-secret NAME` | NAME of a secret variable to remove; may be repeated |
| `--secret NAME` | NAME of a variable to ask for, which nobody can read again; may be repeated |
| `--title CALL` | What people call it (default: what the catalog says, as for the next ones) |

### `cfab team-apps update NAME [options]`

Use the newest version of the app, or go back.

| Option | |
|---|---|
| `--back` | Go back to the version before the last update |
| `--version NUMBER` | The version of the catalog to use (default: the newest) |

### `cfab team-apps stop | start NAME`

Stop it until it is started again.

### `cfab team-apps remove NAME`

Remove it.

| Option | |
|---|---|
| `--delete-files` | Delete its files too, for good |

### `cfab registries`

List the logins for private images.

### `cfab registries add NAME [options]`

Add one, for a registry or for a path there.

| Option | |
|---|---|
| `--everyone` | Let all projects use them |
| `--project PROJECT` | Project that may use these images; may be repeated |
| `--user NAME` | Name to log in with |

### `cfab registries change NAME [options]`

Change who may use one, or its token.

| Option | |
|---|---|
| `--everyone` | Let all projects use them |
| `--project PROJECT` | Project that may use these images; may be repeated |
| `--token` | Ask for a new token |
| `--user NAME` | Name to log in with |

### `cfab registries remove NAME`

Remove one.

### `cfab storage`

Show what logs and outputs take up on the server.

### `cfab storage keep [options]`

Set after how many days they are deleted.

| Option | |
|---|---|
| `--force` | Also if that deletes something right away |
| `--logs DAYS` | Delete logs after this many days; 0 keeps them for good |
| `--outputs DAYS` | Delete outputs after this many days; 0 keeps them for good |

### `cfab metrics`

Print the numbers for monitoring.

### `cfab metrics token`

Make the token that Prometheus needs for them.

### `cfab audit`

Show who did what.

## This program

### `cfab version`

Say which release it is.

### `cfab update [--version NUMBER]`

Change to the latest release, or to another.

| Option | |
|---|---|
| `--check` | Only say whether there is another one |
| `--version RELEASE` | Get this release, such as 0.1.0, even if it is older (default: the latest) |

### `cfab install`

Put this file in its place, with its services.

| Option | |
|---|---|
| `--dir DIRECTORY` | Directory for the program (default "~/.local/bin") |

### `cfab uninstall`

Remove it, but keep all data.

| Option | |
|---|---|
| `--dir DIRECTORY` | Directory with the program (default "~/.local/bin") |
