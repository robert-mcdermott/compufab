// Takes the pictures for the website: every scene, light and dark.
//
//   node website/capture.mjs              all of them
//   node website/capture.mjs load run     only these
//
// JupyterLab is real and needs a container engine, such as ENGINE=podman. Without
// one, its picture stays as it is. See jupyter.mjs. It takes about half a minute,
// and needs Go and Chrome.
import { spawn, execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { launch, sleep } from './chrome.mjs';
import { jupyter } from './jupyter.mjs';
import { scenes } from './scenes.mjs';

const here = import.meta.dirname, root = join(here, '..'), out = join(root, 'docs/images');
const wanted = process.argv.slice(2);
for (const name of wanted) if (!scenes[name]) throw new Error(`There is no scene ${name}. There are: ${Object.keys(scenes).join(', ')}`);

const version = readFileSync(join(root, 'CHANGELOG.md'), 'utf8').match(/^## (\d\S*)/m)[1];
const dir = mkdtempSync(join(tmpdir(), 'cfab-demo-'));
execFileSync('go', ['test', '-c', '-o', join(dir, 'demo.test'), './internal/server'], { cwd: root, stdio: 'inherit' });
const demo = spawn(join(dir, 'demo.test'), ['-test.run', '^TestDemo$'], { cwd: join(root, 'internal/server'), env: { ...process.env, CFAB_DEMO: dir, CFAB_DEMO_VERSION: version, TMPDIR: dir } });
let log = '';
demo.stdout.on('data', (d) => (log += d));
demo.on('exit', (code) => { if (code) { console.error(log.split('\n').filter((l) => !/level=/.test(l)).join('\n')); process.exit(1); } });
while (!existsSync(join(dir, 'demo.json'))) await sleep(200);
const { server, codes, runs } = JSON.parse(readFileSync(join(dir, 'demo.json')));

// The pictures show an early afternoon, whenever they are taken.
const ahead = 14 - new Date().getUTCHours();
const zone = ahead === 0 ? 'Etc/GMT' : `Etc/GMT${ahead > 0 ? '-' : '+'}${Math.abs(ahead)}`; // These names count the other way.

// The server made its own certificate, and is called what it could be called.
const site = 'https://fab.example.org:8443';
const chrome = await launch('--ignore-certificate-errors', `--host-resolver-rules=MAP fab.example.org:8443 ${new URL(server).host}, MAP fab.example.org 127.0.0.1`);
mkdirSync(out, { recursive: true });
const everyone = ['', 'maya', 'admin'], pages = {};
const engine = process.env.ENGINE, asked = (name) => !wanted.length || wanted.includes(name);
let total = 0, taken = 0, failed = 0;
async function shoot(page, name, scheme = 'light') {
  const file = join(out, `${name}${scheme === 'dark' ? '-dark' : ''}.webp`);
  writeFileSync(file, await page.shot());
  total += statSync(file).size;
  taken++;
}
await Promise.all(everyone.map(async (who) => { // Side by side, in browsers of their own.
  const mine = Object.entries(scenes).filter(([name, s]) => s.who === who && asked(name));
  if (!mine.length && !(engine && who)) return;
  const page = pages[who] = await (await chrome.context()).page();
  await page.call('Emulation.setTimezoneOverride', { timezoneId: zone });
  await page.call('Emulation.setLocaleOverride', { locale: 'en-US' });
  await page.open(site + '/');
  if (who) await page.run(`fetch('/api/v1/sign-in', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ code: '${codes[who]}' }) }).then((r) => { if (!r.ok) throw new Error(r.status); })`);
  for (const [name, s] of mine) {
    try {
      for (const scheme of ['light', 'dark']) {
        await page.look(scheme);
        await page.view(...s.size, { mobile: s.mobile, scale: s.mobile ? 2 : 1.75 });
        await page.open('about:blank'); // So that the next address loads the page anew.
        await page.open(`${site}/#/${s.at.replace(/\{(.+?)\}/, (_, run) => runs[run])}`);
        await page.until(`document.querySelector(${JSON.stringify(s.ready)})`, `${name}: ${s.ready}`);
        await sleep(500);
        if (s.does) await page.run(`{ ${s.does} }`);
        if (s.then) await page.until(`document.querySelector(${JSON.stringify(s.then)})`, `${name}: ${s.then}`);
        if (s.does) await sleep(300);
        await page.run('document.activeElement?.blur()');
        await shoot(page, name, scheme);
      }
    } catch (e) {
      failed++;
      console.error(`${name}: ${e.message}`);
    }
  }
  for (const p of new Set(page.problems)) if (!/401.*whoami/.test(p)) console.error(`${who || 'nobody'}: ${p}`);
}));
if (engine && asked('jupyterlab')) {
  await pages.maya.look('light');
  await jupyter({ engine, root, dir, site, shoot, port: new URL(server).port, admin: pages.admin, member: pages.maya }).catch((e) => { failed++; console.error(`jupyterlab: ${e.stack}`); });
}
await chrome.close();
const ended = new Promise((r) => demo.on('exit', r));
writeFileSync(join(dir, 'stop'), '');
await ended;
rmSync(dir, { recursive: true });
console.log(`${taken} pictures, ${(total / 1e6).toFixed(1)} MB`);
process.exitCode = failed ? 1 : 0;
