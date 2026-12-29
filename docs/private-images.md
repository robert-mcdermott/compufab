# Private images

Images that not everyone may download, such as those your team builds itself, need a login. An administrator adds it once, and
says which projects may use it. Everyone in those projects can then use the images in jobs and in apps, without ever seeing the
login.

## Add a login

1. At your registry, make a token that **can only read** these images. Most registries have those, under names such as access
   token, deploy token or robot account.
2. Add it, for one project or several:

```bash
cfab registries add ghcr.io/acme --user acme-bot --project web
```

It asks for the token, so that this does not end up in your shell's history. A script can send it through a pipe instead. In the
portal, the same is under **Private images**, which only administrators see.

![A table of three logins for private images, with the projects that may use each](images/private-images.webp "The logins, and whom they are for")

Then use such an image like any other, with its full name:

```bash
cfab run --project web ghcr.io/acme/report:1.4
```

- **The name** is a registry, or better a path there. This login is for `ghcr.io/acme/report` and everything else below
  `ghcr.io/acme`. If several fit an image, the one with the longest path counts.
- **`--project`** can be repeated. Use `--everyone` instead to let all projects use the images.
- **Docker Hub** is `docker.io`, as in `docker.io/acme`. A login for all of it has to be for everyone, because it also counts
  for the public images there. It can help if Docker Hub refuses downloads because there were too many.

## Who can use the images

Only the projects you chose. For others, CompuFab refuses a job or an app with such an image, whoever starts it.

That is also so on machines that have the image already. The agent looks where an image there came from, so calling it by its ID
or by a shorter name does not help. Agents before version 0.9 cannot check that, so update all of them.

## Change or remove one

`cfab registries` lists the logins, who may use each, and when a machine last needed it. This gives one a new token, for
example because the old one expires:

```bash
cfab registries change ghcr.io/acme --token
```

With `--project` or `--everyone`, it changes who may use the images. The list that you give replaces the old one.

```bash
cfab registries remove ghcr.io/acme
```

**Removing a login also removes the limit to its projects.** Images that machines have downloaded stay there, and from then on
anyone can use them. To keep that from happening, give the login to another project instead, or delete the images on the
machines.

## Where the token goes

- The server keeps it in its database, because it has to hand it on. So it is also in [backups](backup.md#back-up). Nobody can
  read it in the portal, with a command or through the API.
- A machine gets it only when it is about to download such an image, over the agent's encrypted connection. The agent uses it
  for that one download, and writes it nowhere. The [audit log](monitoring.md#what-to-look-at) records which machine got it,
  and for which run.
- Whoever has administrator rights on a machine could still get at it there. That is why it should only be able to read.

## What to know

- **Agents need version 0.9 or newer.** Older ones do not get such runs, and the run's page says so.
  [Update](backup.md#update) them.
- **Tokens that last only hours do not work well,** such as those of Amazon's registry. You would have to replace them all the
  time.
- **Machines keep what they have downloaded.** They do not look for a newer image of the same name, so give each version its
  own.
- **CompuFab does not build or store images.** It needs a registry for that.
- **A registry of your own** needs a certificate that the machines trust. That is a setting of Docker or Podman there.
