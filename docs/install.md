# Installing, updating and backing up

One machine of a pool runs the server; the others run agents. One machine can do both. They need Linux with systemd, which
nearly all have, and an Intel/AMD or ARM processor of 64 bits. What comes after installing is in [Running a pool](operating.md).

## Install

Run this on each machine, the server too:

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sudo sh
```

It gets the latest release, checks that it arrived undamaged, and adds the program `cfab` and two services, `cfab-server` and
`cfab-agent`. Neither runs until you set it up as below. If you want to read [the script](../packaging/install.sh) first, it is
short.

| Instead | |
|---|---|
| Only the command line, for yourself, also on a Mac | The same line with `sh` in place of `sudo sh` |
| Everything, but without `sudo` | See [Without sudo](#without-sudo) |
| A certain release | End the line with `sudo sh -s -- --version 0.1.0` |
| Behind a proxy that programs have to be told about | End the line with `sudo https_proxy=http://proxy.example.org:3128 sh` |
| A machine without internet access | See [Without internet](#without-internet) |

### The server

```bash
sudo cfab server init
```

It prints the command that starts the server, now and whenever the machine starts, and a `cfab login` command for the first
administrator. Run the login as yourself, without `sudo`, here or on your own computer:

```bash
sudo systemctl enable --now cfab-server
```

People's browsers must reach the server at port 8443 and at 8500 to 8599 for apps. Machines in the pool need only port 8443.

Options go in `/etc/cfab/server.conf`; `cfab server --help` lists them. For a certificate that browsers trust, copy it and
its key to where the server's own user can read them:

```bash
sudo install -m 640 -g cfab cert.pem key.pem /etc/cfab/
```

Then set the options, here with the ordinary port for web pages too, and restart the server:

```text
OPTIONS=--listen :443 --cert /etc/cfab/cert.pem --key /etc/cfab/key.pem
```

```bash
sudo systemctl restart cfab-server
```

When the certificate is renewed, copy it again. The server notices within a minute. Choose the port before machines join,
because they keep using the address they joined with.

### Each machine of the pool

Install CompuFab as above, Docker or Podman, and for GPUs what the [README](../README.md) names. With Podman, its socket has
to be on:

```bash
sudo systemctl enable --now podman.socket
```

In the portal, **Add a machine** shows the command to run on it, as does `cfab nodes token`. It joins the pool and prints the
command that starts the agent:

```bash
sudo systemctl enable --now cfab-agent
```

The machine's owner decides how much of it the pool may use, for example with `sudo cfab agent offer --cpus 4`.

### If something does not start

```bash
sudo journalctl -u cfab-server -u cfab-agent -n 50
```

## Without sudo

`cfab` also runs from your home folder, as you. What is different then:

- With Docker, your account has to be in the group `docker`. Someone with administrator rights has to install Docker and
  arrange that once. It gives your account the same power as root on that machine. Log out and in again afterwards.
- Podman can work without root, but CompuFab has **not been tested** that way.
- The server cannot use ports below 1024 on most systems, such as 443. The usual 8443 is fine.

Install it only for you, by leaving out `sudo`:

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sh
```

The program goes to `~/.local/bin`. If your shell does not find it there, the script says what to do. Then prepare the machine
as above, but leave out `sudo` everywhere. On the server:

```bash
cfab server init
```

On each machine of the pool, with a token from **Add a machine** in the portal:

```bash
cfab agent join SERVER --token TOKEN
```

### Start it, also after a reboot

Installing it has also made `cfab@server` and `cfab@agent`, two services of your own. They do not run yet.

Your services normally start when you log in and stop when you log out. This makes them start with the machine and stay:

```bash
loginctl enable-linger
```

Now start the server:

```bash
systemctl --user enable --now cfab@server
```

Or on a machine of the pool, the agent:

```bash
systemctl --user enable --now cfab@agent
```

If something does not start, this shows why:

```bash
journalctl --user -u 'cfab@*' -n 50
```

### What else is different

| | With sudo | Without sudo |
|---|---|---|
| Services | `cfab-server`, `cfab-agent` | `cfab@server`, `cfab@agent`, with `systemctl --user` |
| Options | `/etc/cfab/server.conf` | `~/.config/cfab/server.conf` |
| Data | `/var/lib/cfab/server` | `~/.config/cfab/server` |

The same goes for `agent` in place of `server`. Everything below works with these names and without `sudo`.

## Without internet

On a computer that has internet access, get the archive for the machine from the
[releases](https://github.com/robert-mcdermott/compufab/releases), such as `cfab_0.1.0_linux_amd64.tar.gz`, and compare its
checksum with the one in `SHA256SUMS`. Copy it to the machine, and there:

```bash
tar -xzf cfab_0.1.0_linux_amd64.tar.gz cfab
```

```bash
sudo ./cfab install
```

This does all that the script does. For a newer release, do the same again: it updates what is there. The images of jobs and
apps come from the internet too, so those have to be on the machine already, or in a registry that it can reach.

If you have many such machines, put copies of the releases on a web server, with the same directories as on GitHub:
`download/v0.1.0/` with all files of that release, and `latest/download/` with those of the latest one. Then add its address:

```bash
curl -fsSL https://mirror.example.org/compufab/latest/download/install.sh | sudo CFAB_RELEASES=https://mirror.example.org/compufab sh
```

```bash
sudo CFAB_RELEASES=https://mirror.example.org/compufab cfab update
```

## Update

Make a [backup](#back-up), and then run this: first on the server, then on the other machines, in any order.

```bash
sudo cfab update
```

What is running restarts by itself. **Jobs and apps go on.** The portal is away for a moment, and open apps have to connect
again. Your options stay as they are. If you installed CompuFab only for yourself, leave out `sudo`. What you started in a
terminal, as on a Mac, you have to restart yourself.

`cfab update --check` only says whether there is a newer release. [The list of changes](../CHANGELOG.md) says what is in it.
Nothing updates by itself.

If the new version stores things differently, the server first copies its database to `before-upgrade.db`, beside it in
`/var/lib/cfab/server`. It then changes the database completely or not at all.

### Going back

Name the release you want:

```bash
sudo cfab update --version 0.1.0
```

If the database had changed, the older server does not start, and its log says so. Put the copy back:

```bash
sudo systemctl stop cfab-server
```

```bash
sudo cfab server restore /var/lib/cfab/server/before-upgrade.db
```

```bash
sudo systemctl start cfab-server
```

What happened after the update is then forgotten, as described [below](#what-a-restored-server-does-not-know). The newer
database is kept as `replaced.db`.

## Keep the disk from filling up

The server keeps the log of every run and the files it leaves, for good unless you decide otherwise. An administrator sees what
that takes up, and what is free, under **Storage** in the portal or with:

```bash
cfab storage
```

There you can also set after how many days they are deleted. This keeps logs for 90 days and outputs for 30:

```bash
cfab storage keep --logs 90 --outputs 30
```

If that deletes something right away, it says what and does nothing, unless you add `--force`. From then on, every run shows
until when its files are kept, so tell people to download what they need for longer. Workspaces are not affected, and backups
still have what was deleted after they were made.

## Back up

```bash
sudo cfab server backup /srv/backup/cfab-monday.tar.gz
```

The server can stay on. The file holds its database, its identity, and the logs and outputs of all runs. `--no-outputs` leaves
out the outputs, which may be most of it. An existing file is never overwritten, so put the date in the name if you do this
every night. With `-` as the name it goes to another program, such as `ssh` to another machine.

**Keep the file safe.** Whoever has it can pose as the server.

Not in it:

- **People's workspaces.** They are on the machines of the pool. Back those up separately, or use shared storage that is.
- `/etc/cfab`, with your options and certificate.
- Anything about the other machines. If one is lost, install it again and let it join as a new one.

To try out a backup, restore it to some empty directory:

```bash
sudo cfab server restore --data /tmp/try cfab-monday.tar.gz
```

## Restore

On a new machine, [install CompuFab](#install), and instead of `cfab server init` run:

```bash
sudo cfab server restore cfab-monday.tar.gz
```

```bash
sudo systemctl enable --now cfab-server
```

On the old one, stop the server and move `/var/lib/cfab/server` out of the way first. **Never run the old and the new server
at the same time.**

The other machines look for the server at the address they joined with, and come back by themselves if that is still right. If
not, correct `server` in `/var/lib/cfab/agent/agent.json` on each and restart `cfab-agent`. Logins and passwords still work.

### What a restored server does not know

It knows the world as it was when the backup was made. So right after restoring an old one:

- **Look at who has access.** Someone you have disabled or removed from a project since then has their access again, as do
  revoked API tokens. Links to sign in or to join, and all sessions in browsers, end.
- **Runs that were waiting then are marked as failed,** because they may have run since. Their owners can submit them again.
  Those started with `--rerun` go on waiting, and `--keep-queue` keeps the others too.
- **Runs that were going then** simply go on if they still are. If they have ended since, they are marked as failed, although
  they may have succeeded.
- **Runs started since then go on,** but the server does not know them. It never stops them by itself. Administrators see
  each on its machine as "Unknown run", and can end it with `cfab stop`. Its container, `cfab-` and the run's ID, stays
  there with its output until someone deletes it.
- **Old logs and outputs are deleted here too,** by the rules in the backup, an hour after the server starts. If you want them
  back, first run `cfab storage keep --logs 0 --outputs 0`.
- **Workspaces made since then** are still on their machines, but no longer listed.
- **Machines that joined since then** have to join again. On each, delete `/var/lib/cfab/agent` first.

## Remove

```bash
sudo cfab uninstall
```

This stops the services and deletes the program. `/var/lib/cfab` and `/etc/cfab` stay until you delete them. If you installed it
only for yourself, leave out `sudo`; your data is in `~/.config/cfab`.

On a machine of the pool, first let the work end with **Drain** in the portal, then remove the machine there. Otherwise its
containers go on without anyone looking after them.

## Build it yourself

With Go 1.26 and the source, this makes the same files as a release, in `dist/v0.1.0`:

```bash
go run ./packaging 0.1.0
```

`go run ./packaging deb 0.1.0` makes packages for Debian and Ubuntu instead. They are not part of the releases for now. A
machine that has one is updated with the next package, not with `cfab update`. To change over, run `sudo apt remove compufab`
and then the script. Your data and options stay.
