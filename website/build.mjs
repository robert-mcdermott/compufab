// Builds the website into dist/site: the home page, a gallery, and all guides.
//
//   node website/build.mjs           needs only Node 22
//   node website/build.mjs --serve   also shows it at http://localhost:4173
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createServer } from 'node:http';
import { extname, join, normalize } from 'node:path';
import { escape, markdown, whole } from './markdown.mjs';
import { blocks } from './blocks.mjs';
import { menu } from './menu.mjs';
import { scenes } from './scenes.mjs';

const here = import.meta.dirname, root = join(here, '..'), out = join(root, 'dist/site');
const repo = 'https://github.com/robert-mcdermott/compufab', address = 'https://robert-mcdermott.github.io/compufab/';
const read = (name) => readFileSync(join(here, name), 'utf8');
const problems = [];

rmSync(out, { recursive: true, force: true });
mkdirSync(join(out, 'images'), { recursive: true });

// size reads how large a WebP picture is, so that pages do not jump while they load.
function size(name) {
  const b = readFileSync(join(root, 'docs/images', name + '.webp')), kind = b.toString('latin1', 12, 16);
  if (kind === 'VP8X') return [1 + b.readUIntLE(24, 3), 1 + b.readUIntLE(27, 3)];
  if (kind === 'VP8L') { const n = b.readUInt32LE(21); return [1 + (n & 0x3fff), 1 + ((n >> 14) & 0x3fff)]; }
  return [b.readUInt16LE(26) & 0x3fff, b.readUInt16LE(28) & 0x3fff];
}

const pictures = new Set();
// shot is a picture in both of its looks. The first on a page should not wait.
function shot(name, alt, { eager = false, sizes = '' } = {}) {
  if (!existsSync(join(root, 'docs/images', name + '.webp'))) { problems.push(`there is no picture ${name}`); return ''; }
  pictures.add(name);
  const [w, h] = size(name), dark = existsSync(join(root, 'docs/images', name + '-dark.webp'));
  if (dark) pictures.add(name + '-dark');
  return `<picture>${dark ? `<source media="(prefers-color-scheme: dark)" srcset="images/${name}-dark.webp">` : ''}<img src="images/${name}.webp" alt="${escape(alt)}" width="${w}" height="${h}"${eager ? ' fetchpriority="high"' : ' loading="lazy"'} decoding="async"${sizes}></picture>`;
}
const figure = (name, alt, caption, options) => `<figure class="shot${scenes[name]?.mobile ? ' phone' : ''}"><button type="button" class="zoom" aria-label="Enlarge: ${escape(caption || alt)}">${shot(name, alt, options)}</button>${caption ? `<figcaption>${escape(caption)}</figcaption>` : ''}</figure>`;

const titles = Object.fromEntries(menu.flatMap(([, pages]) => pages.map(([id, name]) => [id, name])));
const order = Object.keys(titles);
const file = (id) => (id === 'changes' ? 'CHANGELOG.md' : `docs/${id}.md`);

const version = createHash('sha256');
for (const f of ['style.css', 'site.js', 'pool.js', 'offer.js']) { cpSync(join(here, f), join(out, f)); version.update(read(f)); }
const stamp = version.digest('hex').slice(0, 8);
const favicon = join(root, 'internal/server/portal/favicon.svg');
cpSync(favicon, join(out, 'favicon.svg'));
cpSync(join(root, 'internal/server/openapi.json'), join(out, 'openapi.json'));

const layout = read('layout.html');
// fill replaces {{name}}, and {{#name}}…{{/name}} if there is something to show.
const fill = (template, values) => template.replace(/\{\{#(\w+)\}\}([\s\S]*?)\{\{\/\1\}\}/g, (_, k, inner) => (values[k] ? inner : ''))
  .replace(/\{\{(\w+)\}\}/g, (all, k) => { if (!(k in values)) problems.push(`the layout wants ${k}`); return values[k] ?? ''; });
const known = new Set();
const maps = menu.map(([group, pages]) => `<nav aria-label="${group}"><h2>${group}</h2><ul>${pages.map(([id, name]) => `<li><a href="${id}.html">${escape(name)}</a></li>`).join('')}</ul></nav>`).join('');
function page(name, values) {
  known.add(name);
  const title = values.title ? `${values.title} – CompuFab` : 'CompuFab: many machines, one computer';
  const at = (here) => (values.at === here ? ' aria-current="page"' : '');
  writeFileSync(join(out, name), fill(layout, { repo, stamp, maps, docs: '', home: '', ...values, title: escape(title), description: escape(values.description), kind: values.docs ? 'article' : 'website',
    canonical: address + (name === 'index.html' ? '' : name), preview: address + 'preview.png', inHome: at('home'), inGallery: at('gallery'), inGuides: at('guides') }));
}

const search = [];
const words = (html) => html.replace(/<a class="anchor"[\s\S]*?<\/a>/g, '').replace(/<figure[\s\S]*?<\/figure>/g, '').replace(/<[^>]+>/g, ' ').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&amp;/g, '&').replace(/\s+/g, ' ').trim();
const anchors = {}, wanted = [];

for (const [group, pages] of menu) {
  for (const [id, name, about] of pages) {
    const base = id === 'changes' ? '' : 'docs/';
    const { html, headings } = markdown(readFileSync(join(root, file(id)), 'utf8'), {
      picture: (path, alt, caption) => figure(path.replace(/^images\/|\.webp$/g, ''), alt, caption),
      link(to) {
        if (/^https?:/.test(to)) return escape(to);
        const [path, hash] = to.split('#'), target = path ? normalize(join(base, path)) : file(id);
        const other = order.find((x) => file(x) === target);
        if (other) { if (hash) wanted.push([id, other, hash]); return `${path ? other + '.html' : ''}${hash ? '#' + hash : ''}`; }
        if (target === 'README.md') return 'index.html';
        if (target === 'docs/README.md') return 'guides.html';
        if (!existsSync(join(root, target))) problems.push(`${id} links to ${to}, which does not exist`);
        return `${repo}/blob/main/${target}`;
      },
    });
    anchors[id] = new Set(headings.map((h) => h.id));
    const n = order.indexOf(id), side = (k, word) => (order[k] ? `<a class="${word.toLowerCase()}" href="${order[k]}.html"><span>${word}</span>${escape(titles[order[k]])}</a>` : '<span></span>');
    const toc = headings.filter((h) => h.level === 2 || (h.level === 3 && id !== 'commands' && headings.length < 16));
    const nav = menu.map(([g, ps]) => `<h2>${g}</h2><ul>${ps.map(([x, t]) => `<li><a href="${x}.html"${x === id ? ' aria-current="page"' : ''}>${escape(t)}</a></li>`).join('')}</ul>`).join('');
    page(id + '.html', {
      title: headings[0].text, description: about, at: 'guides', docs: 'docs',
      main: fill(read('guide.html'), { nav, group, name: escape(name), article: html, source: `${repo}/blob/main/${file(id)}`, before: side(n - 1, 'Previous'), after: side(n + 1, 'Next'),
        toc: toc.length > 1 ? toc.map((h) => `<li class="level${h.level}"><a href="#${h.id}">${escape(h.text)}</a></li>`).join('') : '' }),
    });
    const parts = html.split(/(?=<h[23] id=)/);
    for (const part of parts) {
      const m = part.match(/^<h[23] id="([^"]+)">([\s\S]*?)<a class="anchor"/);
      const text = words(m ? part.replace(/^<h[\s\S]*?<\/h[23]>/, '') : part.replace(/^<h1>[\s\S]*?<\/h1>/, ''));
      if (text || m) search.push({ page: name, title: m ? words(m[2]) : name, url: `${id}.html${m ? '#' + m[1] : ''}`, text: text.slice(0, 1500) });
    }
  }
}
for (const [from, to, hash] of wanted) if (!anchors[to].has(hash)) problems.push(`${from} links to ${to}#${hash}, which does not exist`);
writeFileSync(join(out, 'search.json'), JSON.stringify(search));

// news is what the latest release brings: the first section of the changelog
// that has a tag, or simply the first where the tags are not known.
function news() {
  let tags = [];
  try { tags = execFileSync('git', ['tag', '--list', 'v*'], { cwd: root, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).split('\n').filter(Boolean); } catch { /* Not a checkout. */ }
  const sections = readFileSync(join(root, 'CHANGELOG.md'), 'utf8').split(/^## /m).slice(1).map((s) => ({ version: s.split('\n')[0].trim(), items: [...s.matchAll(/^- \*\*(.+?)[.,]?\*\*/gm)].map((m) => m[1]) }));
  const { version, items } = sections.find((s) => tags.includes(`v${s.version}`)) || sections[0], id = version.replaceAll('.', '');
  if (!anchors.changes.has(id)) problems.push(`the release notes have no section ${version}`);
  return `<aside class="news" aria-label="Latest release"><div class="wrap"><p><strong>Version ${escape(version)} is out.</strong> ${items.slice(0, 3).map(escape).join('. ')}.</p><p><a href="changes.html#${id}">What is new</a><a href="roadmap.html">What comes next</a></p></div></aside>`;
}

// banner is the colored head of a page that is not a guide.
const banner = (title, lead, seed) => `<div class="banner"><div class="wrap"><h1>${title}</h1><p class="lead">${lead}</p></div>${blocks(seed, { chances: [0.92, 0.6, 0.3] })}</div>`;

// The pages that are not guides.
const parts = {
  repo,
  news: news(),
  blocks: (seed) => blocks(Number(seed)),
  shot: (name, eager) => shot(name, scenes[name].alt, { eager }),
  figure: (name, eager) => figure(name, scenes[name].alt, '', { eager }),
};
const own = (name) => read(name).replace(/\{\{(\w+)(?: ([\w-]+))?( eager)?\}\}/g, (all, what, name, eager) => {
  if (!(what in parts)) problems.push(`nothing is called ${all}`);
  return typeof parts[what] === 'function' ? parts[what](name, Boolean(eager)) : parts[what];
});
page('index.html', { title: '', description: 'CompuFab pools the CPUs, memory and GPUs of the computers you already have. People open notebooks and run jobs from one portal. Open source.', at: 'home', home: 'home', main: own('home.html').replace(/(<div class="code shell"><pre[^>]*><code>)([^<]*)/g, (_, before, code) => before + whole(code)) });

const kinds = [...new Set(Object.values(scenes).map((s) => s.kind))];
page('gallery.html', {
  title: 'Screenshots', description: 'Every part of the CompuFab portal in pictures.', at: 'gallery',
  main: `${banner('Screenshots', 'All of them show the real portal. The people, machines and jobs in it are invented. Select one to enlarge it.', 5)}<div class="wrap page">
<div class="filters" role="group" aria-label="Show" hidden><button type="button" aria-pressed="true" data-kind="">All</button>${['Work', 'Pool', 'Administration'].filter((k) => kinds.includes(k)).map((k) => `<button type="button" aria-pressed="false" data-kind="${k}">${{ Work: 'Your work', Pool: 'The pool' }[k] || k}</button>`).join('')}</div>
<div class="tiles">${Object.entries(scenes).sort(([, a], [, b]) => (a.mobile ? 1 : 0) - (b.mobile ? 1 : 0)).map(([name, s]) => `<article class="tile" data-kind="${s.kind}">${figure(name, s.alt, '')}<h2><a href="${s.guide}.html">${escape(s.title)}</a></h2><p>${escape(s.says)}</p></article>`).join('')}</div></div>`,
});
const shelves = { Start: 'What it is, and a first look.', 'Use a pool': 'For everyone who has an account.', 'Run a pool': 'For whoever takes care of one.', Reference: 'To look things up.' };
page('guides.html', {
  title: 'Guides', description: 'Guides for people who use a CompuFab pool and for whoever takes care of one.', at: 'guides',
  main: `${banner('Guides', 'New here? The <a href="quick-start.html">quick start</a> takes about ten minutes, and one Linux machine.', 11)}<div class="wrap page">${menu.map(([g, ps]) => `<section class="shelf"><div><h2>${g}</h2><p>${escape(shelves[g])}</p></div><ul>${ps.map(([id, t, about]) => `<li><a href="${id}.html"><b>${escape(t)}</b><span>${escape(about)}</span></a></li>`).join('')}</ul></section>`).join('')}</div>`,
});
page('404.html', { title: 'Not found', description: 'This page does not exist.', at: '', main: '<div class="wrap page"><h1>This page does not exist</h1><p class="lead"><a href="/compufab/guides.html">See all guides</a></p></div>' });
// It is shown at any address, so it cannot find its files next to itself.
writeFileSync(join(out, '404.html'), readFileSync(join(out, '404.html'), 'utf8').replace('<head>', '<head>\n<base href="/compufab/">'));

for (const name of pictures) cpSync(join(root, 'docs/images', name + '.webp'), join(out, 'images', name + '.webp'));
for (const f of readdirSync(join(root, 'docs/images')).filter((f) => f.endsWith('.webp'))) if (!pictures.has(f.replace('.webp', ''))) problems.push(`nothing shows the picture ${f}`);
if (existsSync(join(here, 'preview.png'))) cpSync(join(here, 'preview.png'), join(out, 'preview.png'));
else problems.push('there is no preview.png. Run: node website/preview.mjs');
writeFileSync(join(out, '.nojekyll'), '');
writeFileSync(join(out, 'sitemap.xml'), `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${[...known].filter((p) => p !== '404.html').map((p) => `<url><loc>${address}${p === 'index.html' ? '' : p}</loc></url>`).join('\n')}\n</urlset>\n`);
for (const p of new Set(problems)) console.error(p);
console.log(`${known.size} pages and ${pictures.size} pictures in dist/site`);
if (problems.length) process.exitCode = 1;

export const types = { '.html': 'text/html; charset=utf-8', '.css': 'text/css', '.js': 'text/javascript', '.json': 'application/json', '.svg': 'image/svg+xml', '.webp': 'image/webp', '.png': 'image/png', '.xml': 'application/xml' };
export const serve = (port) => new Promise((ok) => {
  const server = createServer((req, res) => {
    const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname).replace(/^\/compufab/, '')), name = join(out, path.endsWith('/') ? path + 'index.html' : path);
    if (!name.startsWith(out) || !existsSync(name)) { res.writeHead(404, { 'Content-Type': types['.html'] }); return res.end(readFileSync(join(out, '404.html'))); }
    res.writeHead(200, { 'Content-Type': types[extname(name)] || 'application/octet-stream', 'Cache-Control': 'no-store' });
    res.end(readFileSync(name));
  }).listen(port, '127.0.0.1', () => ok(server));
});
if (process.argv.includes('--serve')) { await serve(4173); console.log('http://localhost:4173/compufab/'); }
