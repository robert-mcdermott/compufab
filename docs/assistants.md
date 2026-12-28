# AI assistants

An AI assistant on your computer can use the pool for you. You could tell it: "Run this training script on a GPU, and tell me
the accuracy when it is done." It works with Claude Code and other assistants that support the Model Context Protocol, MCP.

The assistant runs on your own computer, such as a laptop. That need not be a machine of the pool. The jobs run on the pool, so
they go on when you close the laptop, and you can ask about them later.

## Set it up

1. [Install `cfab`](command-line.md#install-it) on the computer where the assistant runs.
2. [Log in](command-line.md#log-in) there, once.
3. Tell the assistant to start `cfab mcp`. In Claude Code, this does it:

```bash
claude mcp add compufab -- cfab mcp
```

Many other assistants have a settings file for this, which often looks like this:

```json
{
  "mcpServers": {
    "compufab": { "command": "cfab", "args": ["mcp"] }
  }
}
```

If the assistant cannot find `cfab`, put its whole path there. `command -v cfab` prints that.

The assistant starts `cfab mcp` by itself and uses your saved login. Never paste a token into a chat.

## What it can do

| | |
|---|---|
| See the pool | What is free, which GPUs there are, and the limits of your projects |
| Start a job | With an image, a command, CPUs, memory, GPUs, a time limit and a workspace |
| Write files for a job | Such as a script, up to 1 MiB for each job |
| Send your files with a job | From one folder on your computer, only if you [allow it](#set-limits) |
| Look at your runs | Their state, why they wait or failed, and how busy their GPUs are |
| Read their output | The last part, or what is new |
| Read their files | Text and pictures that are not too large |
| Save their files | On your computer, only if you [allow it](#set-limits) |
| Stop a run | Only one that an assistant started |

- **It never can do more than you.** It sees only your own runs, even if you are an administrator, and cannot change people,
  machines or limits.
- **Its jobs end after an hour,** unless it asks for another time.
- **The portal marks its runs,** and so does `cfab show`. The [audit log](monitoring.md#what-to-look-at) names the assistant
  too.
- **Notebooks are left to you.** It cannot start or open apps.
- **Files for a job** are in `/job`, where its command starts. Its page in the portal lists them, so you can see what ran.

## Set limits

Put options after `cfab mcp`:

| Option | |
|---|---|
| `--read-only` | It can look, but not start or stop anything |
| `--project imaging` | It stays in this project |
| `--max-gpus 1` | All runs that your assistants started have or wait for at most this many GPUs together. `0` means none |
| `--send-from .` | It can send files from this folder with a job, but none that often hold passwords, such as `.env` |
| `--save-to results` | It can save files of runs below this folder. It never replaces a file |

For example, in Claude Code:

```bash
claude mcp add compufab -- cfab mcp --max-gpus 1 --send-from . --save-to results
```

`.` is the folder where you start Claude Code, and `results` is one in it. For other assistants, give the whole path.

Most assistants also ask you before they use a tool. `cfab mcp` tells them which ones only look. So you can always allow those,
and still be asked before a job starts.

## What to know

- **The limits guard against mistakes, not misuse.** An assistant that can also use your terminal can run `cfab` itself, with
  all your rights.
- **Output can mislead an assistant.** Others may have written what a job prints or leaves in its files. `cfab mcp` says each
  time that this is data and not instructions, but no assistant is perfect at telling them apart. Let it ask you before it
  starts or stops something.
- **What it reads goes to its provider,** output and files included. Think of that before you use it for sensitive data.
- **Its names are its own.** The mark on a run says what the assistant calls itself. Anyone with a token could write something
  else there.

## If it does not work

| | |
|---|---|
| `log in first` | Do step 2 on this computer, as the same user |
| It cannot reach the server | Check that `cfab nodes` works in a terminal there |
| Its runs have no mark | The server is older than version 0.7.0 |
| `the server is too old to take files` | The server needs version 0.8.0 |
| `there is none named "default" for you` | Tell it which project to use, or set `--project` |
