// Pictures of a real JupyterLab. A real agent in a container joins the invented
// pool, and the notebook runs there. ENGINE is "podman" or "docker", which has to
// have both images already.
import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { sleep } from './chrome.mjs';

const code = (source) => ({ cell_type: 'code', execution_count: null, metadata: {}, outputs: [], source });
const text = (source) => ({ cell_type: 'markdown', metadata: {}, source });
const notebook = {
  nbformat: 4, nbformat_minor: 4, metadata: { kernelspec: { name: 'python3', display_name: 'Python 3 (ipykernel)', language: 'python' } },
  cells: [
    text('# How large are the lesions?\nMade-up measurements of 412 scans, to try the notebook.'),
    code('import random, statistics\n\nrandom.seed(7)\nsizes = [random.lognormvariate(2.2, 0.45) for _ in range(412)]\nprint(f"{len(sizes)} scans, median {statistics.median(sizes):.1f} mm")'),
    code(`from IPython.display import SVG

counts = [sum(low <= s < low + 2 for s in sizes) for low in range(0, 32, 2)]
bars = "".join(
    f'<rect x="{40 + 40 * i}" y="{200 - 2 * n}" width="37" height="{2 * n}" rx="3" fill="#1d4ed8"/>'
    f'<text x="{58 + 40 * i}" y="218" text-anchor="middle" font-size="12" fill="#5a606b">{2 * i}</text>'
    for i, n in enumerate(counts)
)
SVG(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 700 240" font-family="sans-serif">{bars}'
    '<text x="360" y="236" text-anchor="middle" font-size="12" fill="#5a606b">Diameter in mm</text></svg>')`),
  ],
};

// jupyter gets two signed-in pages, and takes the pictures with shoot(page, name).
export async function jupyter({ engine, root, dir, port, site, admin, member, shoot }) {
  const run = (...args) => execFileSync(engine, args, { encoding: 'utf8' }).trim();
  const helper = 'docker.io/library/busybox:1.37', box = `cfab-camera-${process.pid}`, mine = join(dir, 'box');
  const api = (page, method, path, body) => page.run(`fetch('/api/v1${path}', { method: '${method}', headers: { 'Content-Type': 'application/json' }, body: ${JSON.stringify(body ? JSON.stringify(body) : undefined)} })
    .then(async (r) => { const t = await r.text(); if (!r.ok) throw new Error('${path}: ' + t); return t && JSON.parse(t); })`);
  mkdirSync(mine);
  execFileSync('go', ['build', '-o', join(mine, 'cfab'), './cmd/cfab'], { cwd: root, env: { ...process.env, GOOS: 'linux', CGO_ENABLED: '0' }, stdio: 'inherit' });
  await Promise.all([admin.open(site + '/'), member.open(site + '/')]);
  for (const n of await api(admin, 'GET', '/nodes')) await api(admin, 'POST', `/nodes/${n.name}/drain`); // Leaves only the real one.
  const { token } = await api(admin, 'POST', '/join-tokens');
  const socket = process.env.SOCKET || (engine === 'podman' ? '/run/podman/podman.sock' : '/var/run/docker.sock');
  const common = ['--security-opt', 'label=disable', '-v', `${mine}:/t`, '--entrypoint', '/t/cfab'];
  run('run', '--rm', ...common, helper, 'agent', 'join', `host.containers.internal:${port}`, '--state', '/t/state', '--token', token, '--name', 'lab-1');
  const node = JSON.parse(readFileSync(join(mine, 'state/agent.json'))).node_id;
  let app;
  try {
    run('run', '-d', '--name', box, ...common, '-v', `${socket}:/run.sock`, helper, 'agent', '--state', '/t/state', '--runtime', '/run.sock');
    await api(member, 'POST', '/workspaces', { name: 'notes' });
    app = await api(member, 'POST', '/projects/imaging/apps', { template: 'jupyterlab', workspace: 'notes', cpus: 2, memory: '2GiB' });
    for (let i = 0; !app.app?.ready; i++) {
      if (i > 240 || app.finished_at) throw new Error(`JupyterLab does not start: ${app.reason}`);
      await sleep(250);
      app = await api(member, 'GET', `/runs/${app.id}`);
    }
    await member.view(1240, 800, { scale: 1.75 });
    await member.open(`${site}/open/${app.id}`);
    await member.until(`document.querySelector('.jp-Launcher, .jp-NotebookPanel')`, 'JupyterLab');
    await member.run(`(async () => {
      const token = document.cookie.match(/_xsrf=([^;]+)/)?.[1];
      const put = (name, body) => fetch('/api/contents/' + name, { method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-XSRFToken': token }, body: JSON.stringify(body) }).then((r) => { if (!r.ok) throw new Error(name + ' ' + r.status); });
      await put('lesions.ipynb', { type: 'notebook', content: ${JSON.stringify(notebook)} });
      for (const d of ['data', 'figures']) await put(d, { type: 'directory' });
      await put('notes.md', { type: 'file', format: 'text', content: '# Notes' });
    })()`);
    await member.open(new URL('/lab/tree/lesions.ipynb', await member.run('location.href')).href);
    await member.until(`document.querySelector('.jp-NotebookPanel .jp-Cell')`, 'the notebook');
    await sleep(1500); // Its kernel starts.
    await member.click('.jp-Dialog button, .jp-toastContainer button', 'No'); // Whether it may fetch news.
    await sleep(300);
    await member.click('.lm-MenuBar-item', 'Run');
    await sleep(300);
    if (!await member.click('.lm-Menu-itemLabel', 'Run All Cells')) throw new Error('JupyterLab has no such menu');
    await member.until(`document.querySelector('.jp-RenderedSVG')`, 'the figure');
    await sleep(800);
    await member.run(`document.querySelector('.jp-WindowedPanel-outer, .jp-Notebook').scrollTop = 0`);
    await shoot(member, 'jupyterlab');
  } catch (e) {
    const file = join(tmpdir(), 'cfab-jupyterlab.webp');
    writeFileSync(file, await member.shot());
    throw new Error(`${e.message}. ${file} shows how far it got.`);
  } finally {
    if (app) await api(admin, 'POST', `/runs/${app.id}/stop`).catch(() => {});
    for (let i = 0; app && i < 60 && !(await api(admin, 'GET', `/runs/${app.id}`)).finished_at; i++) await sleep(250);
    run('rm', '-f', box);
    const rest = run('ps', '-aq', '--filter', `label=cfab.node=${node}`).split('\n').filter(Boolean);
    if (rest.length) run('rm', '-f', ...rest);
    const volumes = run('volume', 'ls', '-q', '--filter', `label=cfab.node=${node}`).split('\n').filter(Boolean);
    if (volumes.length) run('volume', 'rm', ...volumes);
  }
}
