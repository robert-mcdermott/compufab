# People and projects

## People

```bash
cfab users add ann
```

That prints a link for Ann, which works once, within three days. In the portal it is **Add a person** under **People**. Send
them the link and [the guide](notebooks.md).

![A table of people with their role and projects](images/people.webp "People, and what you can do for them")

| To | Run |
|---|---|
| Make a new link, if they forgot their password | `cfab users link ann` |
| Add another administrator | `cfab users add bob --admin` |
| Lock someone out at once, on every device | `cfab users disable ann` |
| Let them back in | `cfab users enable ann` |

Someone who is locked out keeps their files, and their runs go on. Stop those yourself if they should not.

Administrators see everything and can stop everything. They cannot open other people's apps, or
[team apps](team-apps.md) of projects that they are not in.

**Nobody can sign in any more?** On the server, this makes a new token for the first administrator:

```bash
sudo cfab server token
```

**Your organization has its own sign-in service?** People can use it instead of a password here. It is optional, and takes a
little setting up: see [Signing in with Entra ID or another provider](sign-in.md).

**People who want the command line** can install it [themselves](command-line.md), without administrator rights.

## Projects and limits

Every run belongs to a project. There is one to begin with, `default`, and everyone you add is in it. More of them are useful if
groups should share the pool fairly, or if one of them must not take all of it:

```bash
cfab projects add imaging --cpus 32 --memory 128GiB --gpus 1
```

```bash
cfab projects join imaging ann
```

When the pool is full, the project that uses the least goes first, and within it the person who uses the least. So you need no
limits for fairness. They are for keeping something free at all times. `cfab projects limit imaging --gpus 2` changes one, and
0 takes it away.

![Projects with their members, their limits and what they use now](images/projects.webp "Projects, their limits and what they use now")
