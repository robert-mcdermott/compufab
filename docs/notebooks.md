# Notebooks and other apps

You launch an app such as JupyterLab from the portal, and it runs on whichever machine has room. You need only a web browser.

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

![A notebook in JupyterLab with text, code and a bar chart, and a list of files beside it](images/jupyterlab.webp "JupyterLab, opened from the portal")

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

Launch **JupyterLab with a GPU** in the same way. It comes with PyTorch.

![A form to launch JupyterLab with a GPU, with fields for the workspace, CPUs, memory, GPUs and project](images/launch.webp "What you can choose at launch")

To see that it works:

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

**To try something without keeping it,** choose **None** under **Workspace**. The file list is then empty at first, and
everything in it is lost when the app ends.

## Your apps and workspaces

The **Apps** page has everything in one place: what runs, what you can launch, and where your files are. [Files](files.md)
explains what is kept. If your project has apps that [all its members use](team-apps.md#open-one), they are there too.

![The Apps page with a running JupyterLab, two apps of the team, the catalog, and the workspace called main](images/apps.webp "The Apps page")

Is something missing in the catalog? An administrator can [add any app](catalog.md) that runs in a container and serves a web
page.
