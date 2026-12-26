# Files

A run can use any machine of the pool, so it matters where it puts its files.

## What is kept, and where

| Where | What happens to it | Use it for |
|---|---|---|
| `/workspace` | Stays until you delete the workspace | Notebooks, programs, data |
| `/outputs` | Copied to the server when a run ends, to download from its page | Results of jobs |
| What a run prints | Kept with the run | Finding out what happened |
| Anywhere else | Gone when the run ends | Temporary files |

- **A workspace is on one machine only, and is not backed up.** If that machine is off, your runs that need it wait. If it
  breaks, the files are lost. Download what you cannot do without.
- **Results may be deleted after some time.** If your administrator has set that, each run's page says until when they are kept.
- **Shared storage,** if your pool has any, appears among the workspaces as `shared/` and a name. Your files there are the same
  on every machine that has it, with the permissions you have there.
- A run may write up to its **disk space**, 5 GiB unless you ask for more, counting what is in the workspace. One that goes over
  it is stopped.
- **Delete workspaces that you no longer need.** What they hold is not free for anybody else, also while you use none of them.
  The Apps page shows how much that is.

## Get the results of a job

What a job writes to `/outputs` is copied to the server when it ends. You download it from the job's page, one file or all of
them, whichever machine it ran on.

![The page of a finished job with three files to download and the output it wrote](images/results.webp "The files that a job left")

On the command line, this downloads them into the folder `results`:

```bash
cfab outputs --to results ID
```
