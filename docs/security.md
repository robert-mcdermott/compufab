# Security

What CompuFab protects, how, and what it does not. The [architecture](architecture.md#access) has the details.

## Whom it trusts

CompuFab is made for one group of people who do not try to attack each other. It keeps them out of each other's way and out of
each other's apps. It does not make it safe to let strangers run programs on your machines.

- **People** can run any program in a container, with the CPUs, memory, disk space and GPUs they asked for, and no more.
- **Administrators** see everything and can stop everything. They cannot open other people's apps through the portal,
  or those of projects that they are not in.
- **Whoever has administrator rights on a machine** of the pool can look into what runs there.
- **The server** can start containers on every machine of the pool, so look after it well.

## What is protected

| | How |
|---|---|
| Machines of the pool | They open no port. The agent connects out to the server, and each side checks the other's certificate |
| Apps | Only the person who started one can open it, or the members of its project if it is [for a team](team-apps.md). It needs no password of its own |
| Containers | Never privileged, never on the machine's own network, and with no directory of the machine except shared storage that its owner named |
| Passwords | Stored as slow hashes. Ten wrong ones lock a name for 15 minutes |
| Tokens and links | Stored as hashes. They expire, and links work once |
| Files sent with a job | Only its owner and administrators can see them. Only plain files are taken, and none can land outside `/job` |
| Logins for [private images](private-images.md) | A machine gets one only for a download, and does not keep it. Nobody can read one, and only the projects chosen for it can use the images |
| Changes | The [audit log](monitoring.md#what-to-look-at) records who signed in, started and stopped runs, or changed something |

## What to know

- **Containers on one machine share a kernel.** A flaw in it could let one of them out. Keep the machines up to date.
- **Containers on one machine can reach each other over its network.** An app should listen on 127.0.0.1 only, as those in the
  catalog do.
- **The agent can use Docker,** which gives it the same power as root on that machine.
- **Runs can reach the network,** and so whatever the machine can reach.
- **An AI assistant with [`cfab mcp`](assistants.md#what-to-know) acts as its user.** What it reads goes to its provider.
- **Logins for private images are not encrypted on the server,** which has to hand them on. They are in backups too. Use
  tokens that can only read images.
- **So it is with the [secret variables](team-apps.md#what-to-know) of team apps.** The machine that runs the app has them too.
- **Workspaces are not encrypted.** They are ordinary Docker or Podman volumes.

## What to do

1. Give the server a [certificate that browsers trust](install.md#the-server).
2. Let only your own network, or a VPN, reach the server. It need not be on the internet.
3. Keep [backups](backup.md#back-up) safe. Whoever has one can pose as the server.
4. [Lock out](people.md#people) people who leave, on the day they do.
5. [Update](backup.md#update) when there is a new release.

## Found a problem?

Please do not describe it in public. [Open an issue](https://github.com/robert-mcdermott/compufab/issues) that says only
that you found one, and you will be told where to send the details.
