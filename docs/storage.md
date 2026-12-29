# Storage

People's files are on the machines of the pool, or on shared storage. Logs and results of jobs are on the server.

## Shared storage

If several machines have the same network filesystem mounted, people can use it from all of them, and their files are no longer
tied to one machine. Docker or Podman must run as root there. On each such machine, name the directories:

```bash
sudo cfab agent offer --share 'home=/mnt/home/{user}' --share lab=/mnt/lab
```

`{user}` stands for the person's name in CompuFab. The same name on two machines has to mean the same storage.

**The directory that holds everybody's directories,** here `/mnt/home`, must belong to root, and nobody else may write there.
Otherwise people could put a link in place of their own directory, and so reach the rest of the machine. Runs are refused
then, and say why. For the same reason, `{user}` has to come last: `/mnt/home/{user}/data` does not work.

Runs then use the storage as that person, with their numbers on it. Set these once for each person. On a machine that knows
them, `id ann` shows them:

```bash
cfab users identity ann --uid 5001 --gid 5001 --groups 6000
```

From then on, `shared/home` and `shared/lab` are among Ann's workspaces.

## Keep the disk from filling up

The server keeps the log of every run, the files it leaves and those that were sent with it, for good unless you decide
otherwise. An administrator sees what that takes up, and what is free, under **Storage** in the portal or with:

```bash
cfab storage
```

![The Storage page with how long logs and outputs are kept and how much space they use](images/storage.webp "What runs have left on the server")

There you can also set after how many days they are deleted. This keeps logs for 90 days and outputs for 30:

```bash
cfab storage keep --logs 90 --outputs 30
```

If that deletes something right away, it says what and does nothing, unless you add `--force`. From then on, every run shows
until when its files are kept. Files that were sent with a job go when its outputs do. So tell people to download what they
need for longer. [Team apps](team-apps.md) run on and on, so only the newest part of their logs is kept, 16 to 32 MB.
Workspaces are not affected, and backups still have what was deleted after they were made.

People can [send files with a job](files.md#send-files-with-a-job), up to 1 GiB each time. `--max-upload` for `cfab server`
changes that. The server takes none while less than 1 GiB of its disk is free, and deletes those that no job was started with
after a day.
