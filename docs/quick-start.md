# Quick start

One Linux machine can play every part. At the end you have a server, a pool of one machine, and a notebook that runs in it. You
need a machine with systemd and [Docker](https://docs.docker.com/engine/install/), and administrator rights.

## 1. Install it

```bash
curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sudo sh
```

This adds the program `cfab` and two services. Neither runs yet.

## 2. Start the server

```bash
sudo cfab server init
```

```bash
sudo systemctl enable --now cfab-server
```

The first command also printed one that begins with `cfab login`. Run that as yourself, without `sudo`. It makes you the first
administrator.

## 3. Add this machine to the pool

```bash
cfab nodes token
```

This prints a command that begins with `sudo cfab agent join`. Run it, and then start the agent:

```bash
sudo systemctl enable --now cfab-agent
```

See whether it is there:

```bash
cfab nodes
```

## 4. Run a job

```bash
cfab run docker.io/library/alpine echo hello
```

The machine downloads the image, and the job prints `hello`.

## 5. Open the portal

```bash
cfab portal
```

This prints a link that signs you in. Your browser warns you, because the server made its own certificate. That is expected
here. [For more than a trial](install.md#the-server), give it one that browsers trust.

Now choose **Apps**, and **Launch** under JupyterLab. The first time, the machine downloads about 400 MB. Then **Open** appears.

![A notebook in JupyterLab with text, code and a bar chart, and a list of files beside it](images/jupyterlab.webp "JupyterLab, opened from the portal")

## What next

- **More machines:** choose **Add a machine** on the dashboard, and run what it shows on each. They have to reach this one at
  port 8443.
- **More people:** `cfab users add ann` prints a link for Ann.
- **GPUs:** see [what a machine needs](machines.md#gpus).
- **For real:** [From nothing to the first notebook](setup.md) also covers the server's name, its certificate and the firewall.

To remove everything again, see [Remove](install.md#remove).
