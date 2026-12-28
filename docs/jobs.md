# Jobs

A job runs a command to its end, with nobody watching.

## Your first job

Choose **New job** and fill in:

- **Container image:** the software to use, for example `docker.io/library/python:3.12-slim-bookworm`. A colleague or the
  documentation of your software can often name one.
- **Shell command:** what to do. For example:

```bash
echo Counting
python -c "open('/outputs/squares.txt', 'w').write(' '.join(str(n * n) for n in range(10)))"
echo Done
```

![The New job form with a container image, a shell command, two files to send, CPUs and memory filled in](images/new-run.webp "A new job. The form says what could start right away")

Choose **Start job**. The page then shows what the command prints. When it has ended, the files it wrote to `/outputs` are there
to download. Everything else it wrote is gone.

![The page of a running training job, with its machine, its two GPUs, how much it uses, and its output so far](images/run.webp "A job while it runs")

You can close the page, or your computer. The job goes on, and you find it again under **Runs**.

![A table of jobs and apps with their state, project, what they reserved and how long they took](images/runs.webp "All your runs")

## Use your own script

Drop your script, or a folder, where the form says **Files for the job**. The job finds them in `/job`, and its command starts
there, so the command is just:

```bash
python train.py
```

[Send files with a job](files.md#send-files-with-a-job) has the details, and shows the same on the command line.

## From a notebook to a job

Try things out in a notebook, then let a job do the long work with the same files:

1. In JupyterLab, save your program in the file list, for example as `train.py`.
2. Choose **New job**, and name the image that your notebook uses. It is on the notebook's own page, under **Image**.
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

## When it has to wait

If there is no room, a run waits in line and starts by itself. Its page says what it is waiting for, and for each machine why it
cannot go there.

![The page of a waiting job. It needs two GPUs, and a table says for each machine why it is not there](images/waiting.webp "A job that waits, and why")

Large requests wait longer. When the pool is full, the project that uses the least goes first, and within it
the person who uses the least.

A run that no machine could ever hold is refused at once, with the most that you can ask for.
