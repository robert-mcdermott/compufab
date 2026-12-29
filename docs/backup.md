# Updates and backups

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

## Back up

```bash
sudo cfab server backup /srv/backup/cfab-monday.tar.gz
```

The server can stay on. The file holds its database, its identity, the logs and outputs of all runs, and the files that were
sent with them. `--no-outputs` leaves out the outputs, which may be most of it, and what was sent with runs that have ended. An
existing file is never overwritten, so put the date in the name if you do this every night. With `-` as the name it goes to
another program, such as `ssh` to another machine.

**Keep the file safe.** Whoever has it can pose as the server.

Not in it:

- **People's workspaces.** They are on the machines of the pool. Back those up separately, or use shared storage that is.
- **The files of [team apps](team-apps.md#its-files).** They are on one machine each. Their settings and secret variables are in
  the backup.
- `/etc/cfab`, with your options and certificate.
- Anything about the other machines. If one is lost, install it again and let it join as a new one.

To try out a backup, restore it to some empty directory:

```bash
sudo cfab server restore --data /tmp/try cfab-monday.tar.gz
```

## Restore

On a new machine, [install CompuFab](install.md#install), and instead of `cfab server init` run:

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
