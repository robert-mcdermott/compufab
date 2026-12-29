# When something goes wrong

Look for the message that you see. The first table is for people who use a pool, the second for whoever takes care of it.

## Using a pool

| What you see | What it means, and what to do |
|---|---|
| Your browser warns about the certificate | The server made its own. Ask your administrator whether that is so before you go on |
| "ran out of memory" | It needed more than it asked for. Ask for more |
| "reached its time limit" | It took longer than you said. Raise the limit, or leave it empty |
| "could not download the image" | The name is wrong, or the image is private. An administrator can add a [login](private-images.md) for it |
| "with the login for …" | The registry refused that login. Perhaps its token has expired. An administrator can [replace it](private-images.md#change-or-remove-one) |
| "may not use the images at …" | They are for other projects. Choose one of those, or ask an administrator |
| "no machine in the pool offers that much" | Ask for less, or ask your administrator what there is |
| "has the workspace main, but has no GPU" | See [A notebook with a GPU](notebooks.md#a-notebook-with-a-gpu) |
| "the machine restarted while it was running" | Start it again. For a job that is safe to do twice, choose **If its machine is lost, start it again on another** under **More options**, or `--rerun`. Then this happens by itself |
| "the hours in which the machine's owner lends it are over" | Start it again. If it is safe to do twice, let it start again by itself, as in the row above. A program that saves its progress in a workspace does not lose the night's work |
| "its node is not connected" | The machine or its network is off. Nothing is lost yet. The run goes on, or is found again when it is back |
| "nobody used it for 2h" | The app was stopped to make room. Launch it again; your files are there |
| It fails and you do not know why | Read what it printed, at the bottom of its page. The last lines usually tell |
| "often holds passwords or keys" | `cfab run --send` found such a file in the folder. See [Send files with a job](files.md#send-files-with-a-job) |
| A module or program is not found in a job | A job has only what its image has. Choose the image that your notebook uses, or another |

If that does not help, send your administrator the run's ID. It is below the run's name.

## Running a pool

| What you see | What to do |
|---|---|
| `cfab login` or `cfab agent join` says that the server "does not answer" | Check the address, and that a firewall lets its port through. `localhost` works only on the server itself |
| Browsers warn about the certificate | [Give the server one that they trust](install.md#the-server) |
| Apps start, but do not open | People's browsers cannot reach ports 8500 to 8599 on the server |
| A machine is offline | On it, `sudo systemctl status cfab-agent` tells whether the agent runs, and `sudo journalctl -u cfab-agent` why not |
| A machine has a problem: "its offer file cannot be read" | `sudo cfab agent offer` says what is wrong with the file |
| A machine "cannot run apps" | The text after it says why. If it has an old version of CompuFab, `cfab update` may help. Macs need 0.5.0 or newer |
| A Mac offers much less than it has | Its containers run in a virtual machine. See [Macs](machines.md#macs) |
| A machine "cannot offer its GPUs" | The text after it says what is missing. See [Machines with GPUs](machines.md#gpus) |
| An app is "Getting ready" for a long time | The machine is still downloading its image, or the app does not answer. Its page shows what it prints |
| "could not download the image" | On the machine, try `sudo docker pull` with the same name. It says more |
| Runs wait although much is free | The run's page says why, machine by machine. Often its workspace is on a machine that is full |
| "its agent is too old to take files" | Run `sudo cfab update` on that machine |
| A team app starts again and again | Its page says why it ended the last time, and **See its output** what it printed. Often a variable is missing |
| "This app is stopped", but nobody stopped it | Its files were on a machine that was removed. Its page says which. See [Its files](team-apps.md#its-files) |
| "Unknown run" on a machine | The server does not know it, for example after [restoring a backup](backup.md#what-a-restored-server-does-not-know) |

The server's own messages are in `sudo journalctl -u cfab-server`.
