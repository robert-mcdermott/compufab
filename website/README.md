# The website

<https://robert-mcdermott.github.io/compufab/> is a set of plain files. A few scripts make them, with Node 22 and nothing
else. There are no packages to install.

| | |
|---|---|
| `../docs/*.md` | The guides. GitHub shows the same files |
| `../docs/images/` | The pictures, each in a light and a dark version. `capture.mjs` takes them |
| `menu.mjs` | The order of the guides, and a line about each |
| `scenes.mjs` | What each picture shows, and its words in the gallery |
| `home.html`, `guide.html`, `layout.html` | The home page, and what is around every page |
| `style.css`, `site.js` | How it looks, and what every page can do |
| `pool.js`, `offer.js` | On the home page: the model of the scheduler, and trying out what to lend |
| `blocks.mjs` | Draws the colored blocks |

## See it

```bash
node website/build.mjs --serve
```

Then open <http://localhost:4173/compufab/>. The build goes to `dist/site`. It fails if a link leads nowhere, a picture is
missing, or nothing shows a picture.

## Check it

```bash
node website/check.mjs
```

This opens every page in Chrome, on a wide screen, a tablet and a phone, light and dark. It looks for errors, text that is
hard to read and pages that are too wide, and uses the search, the pictures and the rest by keyboard.

## Take the pictures again

```bash
node website/capture.mjs
```

This starts a real server with invented machines, people and jobs, opens the portal in Chrome and takes all pictures in
about half a minute. Names after the command take only those, such as `dashboard run`. It needs Go and Chrome.

With `ENGINE=docker` or `ENGINE=podman` it also takes the picture of JupyterLab, which runs for real. That needs the image
of the JupyterLab app, and removes what it started.

The home page names the latest release: the first one in `CHANGELOG.md` that has a tag.

`node website/preview.mjs` draws `preview.png`, which other sites show beside a link to this one.

## All commands

`docs/commands.md` comes from the program's own help. After a change to that:

```bash
node website/commands.mjs
```

## Publish it

```bash
website/publish.sh
```

This builds and checks the website and says what would change. With `--push` it puts the result on the branch `gh-pages`.
