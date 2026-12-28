# Files

A run can use any machine of the pool, so it matters where it puts its files.

## What is kept, and where

| Where | What happens to it | Use it for |
|---|---|---|
| `/job` | Holds [what you send with a job](#send-files-with-a-job). A copy stays with the job | Scripts and small data |
| `/workspace` | Stays until you delete the workspace | Notebooks, programs, data |
| `/outputs` | Copied to the server when a run ends, to download from its page | Results of jobs |
| What a run prints | Kept with the run | Finding out what happened |
| Anywhere else | Gone when the run ends | Temporary files |

- **A workspace is on one machine only, and is not backed up.** If that machine is off, your runs that need it wait. If it
  breaks, the files are lost. Download what you cannot do without.
- **Results may be deleted after some time.** If your administrator has set that, each run's page says until when they are kept.
- **Shared storage,** if your pool has any, appears among the workspaces as `shared/` and a name. Your files there are the same
  on every machine that has it, with the permissions you have there.
- A run may write up to its **disk space**, 5 GiB unless you ask for more, counting what is in the workspace and in `/job`. One
  that goes over it is stopped.
- **Delete workspaces that you no longer need.** What they hold is not free for anybody else, also while you use none of them.
  The Apps page shows how much that is.

## Send files with a job

If your script is on your own computer, send it along. It need not be in a workspace.

In the portal, drop files or a folder on the **New job** form, or choose them there. On the command line, name each with
`--send`:

```bash
cfab run --send train.py --send data docker.io/library/python:3.12-slim-bookworm python train.py
```

- **They are in `/job`,** and the command starts there. A file or folder keeps its name, so `data` becomes `/job/data`.
  `--send .` sends what is in the current folder.
- **The job gets a copy.** What it changes in `/job` is gone when it ends. Results belong in `/outputs`.
- **The job's page lists them,** to look at or download again. They are kept as long as its results. Only you and administrators
  can see them.
- **Up to 1 GiB for each job,** unless your administrator has set another limit. Put larger data, or data that many jobs use,
  into a workspace.
- **Some things are left out of a folder:** `.git`, `.venv`, `node_modules`, `__pycache__` and links. `cfab` says so.
- **Passwords stay with you.** If a folder has a file that often holds some, such as `.env`, `cfab` sends nothing and says why.
  The portal leaves it out. To send it on purpose, name the file itself.

To leave out more, put a file `.cfabignore` into the folder. `cfab` reads it, and the portal does not:

```text
# Names, at any depth
*.ckpt
.env

# A path from this folder, and a name that only means folders
/data/raw
results/
```

This downloads what was sent with a job:

```bash
cfab outputs --sent --to sent ID
```

## Get the results of a job

What a job writes to `/outputs` is copied to the server when it ends. You download it from the job's page, one file or all of
them, whichever machine it ran on.

![The page of a finished job with three files to download and the output it wrote](images/results.webp "The files that a job left")

On the command line, this downloads them into the folder `results`:

```bash
cfab outputs --to results ID
```
