# Using CompuFab

This is for people who use a pool that someone else takes care of. If that is you as well, see
[Running a pool](operating.md) too.

The pool is a set of computers that CompuFab shares among people. You say what you want to run and how much it needs. CompuFab
finds a machine with room. You need only a web browser, and it does not matter which machine does the work.

- [Sign in](#sign-in)
- [Your first notebook](#your-first-notebook)
- [A notebook with a GPU](#a-notebook-with-a-gpu)
- [Your first job](#your-first-job)
- [From a notebook to a job](#from-a-notebook-to-a-job)
- [How much to ask for](#how-much-to-ask-for)
- [What is kept, and where](#what-is-kept-and-where)
- [The command line](#the-command-line)
- [When something goes wrong](#when-something-goes-wrong)

## Sign in

An administrator of the pool sends you a link. It works once, within three days. Open it, choose **Sign in with this link**, and
set a password. From then on, sign in at the same address with your name and password.

If the link no longer works, or you forget your password, ask for a new link.

Some pools also let you sign in with your organization's account. Then the page has a button for it, such as **Sign in with
Microsoft**, after you opened the link. To use it later, click your name at the top and choose **Connect**.

## Your first notebook

1. Choose **Apps**, and **Launch** under JupyterLab.
2. Leave everything as it is, and choose **Launch** again.
3. Wait for the **Open** button, and choose it. This usually takes a few seconds. If nobody has used JupyterLab on that machine
   before, it is downloaded first, which can take minutes.

JupyterLab opens in a new tab. Only you can open it.

**What you see in its file list is kept.** That is your workspace, called `main`. The next time you launch JupyterLab, your
files are there again. Everything elsewhere in the app is gone when it ends.

**Add packages with `--user`,** and they are kept in the workspace as well. In a notebook:

```text
%pip install --user seaborn
```

If Python does not find the new package, restart the kernel once. Without `--user`, a package is gone when the app ends.

**Stop it when you are done,** with **Stop** on the Apps page. Closing the tab does not stop it, and while it runs nobody else
can use what it has reserved. Save your notebooks first: files are kept, but variables and running calculations are not.

If you forget, it stops by itself after two hours without use. A notebook that is calculating counts as used, even with no
tab open. Ten minutes before, the portal shows a warning with **Keep it running**.

## A notebook with a GPU

Launch **JupyterLab with a GPU** in the same way. It comes with PyTorch. To see that it works:

```python
import torch
torch.cuda.get_device_name()
```

The GPU is yours alone until you stop the app, so others may be waiting for it. This app stops after one hour without use.

**You may need another workspace.** A workspace lives on the machine where it was first used. If you see

```text
The machine lab-1 has the workspace main, but has no GPU. With another workspace it can run elsewhere.
```

then choose **Add a workspace** on the Apps page, name it `gpu` for example, and choose it under **Workspace** when you launch.
To take files along, download them in JupyterLab from the one and upload them in the other.

## Your first job

A job runs a command to its end, with nobody watching. Choose **New run** and fill in:

- **Container image:** the software to use, for example `docker.io/library/python:3.12-slim-bookworm`. A colleague or the
  documentation of your software can often name one.
- **Shell command:** what to do. For example:

```bash
echo Counting
python -c "open('/outputs/squares.txt', 'w').write(' '.join(str(n * n) for n in range(10)))"
echo Done
```

Choose **Start run**. The page then shows what the command prints. When it has ended, the files it wrote to `/outputs` are there
to download. Everything else it wrote is gone.

You can close the page, or your computer. The job goes on, and you find it again under **Runs**.

## From a notebook to a job

Try things out in a notebook, then let a job do the long work with the same files:

1. In JupyterLab, save your program in the file list, for example as `train.py`.
2. Choose **New run**, and name the image that your notebook uses. It is on the notebook's own page, under **Image**.
3. As the shell command, write `python /workspace/train.py`.
4. Under **More options**, choose the workspace with your files. The job finds them at `/workspace`.
5. If your program needs packages that you added with `--user`, write this under **Variables**:

```text
PYTHONUSERBASE=/workspace/.python
```

The notebook images print a few lines of their own before your program starts. That is normal.

Files that the job writes to `/workspace` appear in the notebook's file list too. With another image this works as well, but
those files may belong to another user, so that your notebook can read them and not change them.

The job runs on the machine that has the workspace. If your notebook has reserved most of that machine, stop the notebook first
or ask for less.

## How much to ask for

A run gets what it asks for, and no more. What it does not use is lost to others.

- **Memory:** if it needs more, it is stopped and says "ran out of memory". Ask for more and start it again. The run's page
  shows what it really uses under **In use**.
- **CPUs:** with too few it is slower, but does not fail. Most programs use only one unless told otherwise.
- **Time limit:** under **More options**. If you know that a job is short, say so. It can then often start sooner, in a gap
  before a large run.
- **GPUs:** ask for more than one only if your program can use them. Under **More options** you can name a model, or how much
  memory a GPU must have.

Look at the **Dashboard** to see what is free. **Load** shows how much of what people have reserved is really used.

### When it has to wait

If there is no room, a run waits in line and starts by itself. Its page says what it is waiting for, and for each machine why it
cannot go there. Large requests wait longer. When the pool is full, the project that uses the least goes first, and within it
the person who uses the least.

A run that no machine could ever hold is refused at once, with the most that you can ask for.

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

## The command line

Everything the portal does, the program `cfab` does too. On a Mac or on Linux, this installs it for you alone, and needs no
administrator rights:

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sh
```

For Windows, there is a `zip` file with `cfab.exe` among the
[releases](https://github.com/robert-mcdermott/compufab/releases). It has **not been tested** much. Later, `cfab update` gets
the latest release, except on Windows.

Then, in the portal, choose your name at the top right and **Make a token**. That shows a command to run once:

```bash
cfab login https://fab.example.org:8443 --fingerprint … --token …
```

A token works for 90 days. Treat it like a password. From then on:

```bash
cfab run docker.io/library/python:3.12-slim-bookworm python -c 'print(6 * 7)'
```

That prints what the job prints, and ends when it ends. Ctrl-C stops watching, but not the job. With more options:

```bash
cfab run -d --name squares --cpus 2 --memory 2GiB --time-limit 2h --workspace main \
  quay.io/jupyter/base-notebook:lab-4.7.0 python /workspace/squares.py
```

`-d` returns at once and prints the run's ID, which the other commands need:

| | |
|---|---|
| `cfab runs` | Your latest runs |
| `cfab show ID` | Everything about one, and why it is waiting |
| `cfab logs -f ID` | What it prints, until it ends |
| `cfab outputs --to results ID` | Download its files into the folder `results` |
| `cfab stop ID` | Stop it |
| `cfab lock ID` | Keep yourself and others from stopping it by mistake |
| `cfab launch jupyterlab` | Start an app and print a link that opens it |
| `cfab workspaces` | Where your files are |
| `cfab nodes` | What is free |

`cfab help` lists all of them, and `cfab run --help` the options of one. Options go before the image. What comes after it
belongs to your command.

In scripts, `cfab run` ends with the job's own exit code.

## When something goes wrong

| What you see | What it means, and what to do |
|---|---|
| Your browser warns about the certificate | The server made its own. Ask your administrator whether that is so before you go on |
| "ran out of memory" | It needed more than it asked for. Ask for more |
| "reached its time limit" | It took longer than you said. Raise the limit, or leave it empty |
| "could not download the image" | The name is wrong, or the image needs a login. Ask your administrator about private ones |
| "no machine in the pool offers that much" | Ask for less, or ask your administrator what there is |
| "has the workspace main, but has no GPU" | See [A notebook with a GPU](#a-notebook-with-a-gpu) |
| "the machine restarted while it was running" | Start it again. For a job that is safe to do twice, choose **If its machine is lost, start it again on another** under **More options**, or `--rerun`. Then this happens by itself |
| "its node is not connected" | The machine or its network is off. Nothing is lost yet. The run goes on, or is found again when it is back |
| "nobody used it for 2h" | The app was stopped to make room. Launch it again; your files are there |
| It fails and you do not know why | Read what it printed, at the bottom of its page. The last lines usually tell |
| A module or program is not found in a job | A job has only what its image has. Choose the image that your notebook uses, or another |

If that does not help, send your administrator the run's ID. It is below the run's name.
