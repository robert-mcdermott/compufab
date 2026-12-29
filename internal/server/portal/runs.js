// Runs: the list, one run, and starting a new one.
import { h, api, path, bytes, size, cpus, gpus, kind, needs, count, sentence, duration, state, ago, since, moment, day, final, title, button, ask, table, live, field, form, gpuFields, whole, variables } from './lib.js';
import { filesField } from './send.js';
import { appState, openButton, stopButton, stopsSoon, workspaceField } from './apps.js';

export function runsTable(runs, { admin, empty }) {
  const heads = ['Run', 'State', admin && 'Person', 'Project', 'Reserved', 'Took', 'Submitted'].filter(Boolean);
  return table(heads, runs.map((r) => [
    h('div', {}, h('a', { href: `#/runs/${r.id}`, 'data-key': r.id }, title(r)), h('small', {}, h('span', { class: 'mono' }, r.id), r.assistant && ' · AI assistant')),
    h('div', { class: 'why' }, state(r.state), h('small', {}, r.reason ? sentence(r.reason) : r.node && !final(r.state) ? `On ${r.node}` : '')),
    admin && (r.team_app ? h('a', { href: `#/team/${r.team_app}` }, 'Team app') : r.user), r.project, h('span', { class: 'line' }, needs(r.spec)),
    took(r) || '–', ago(r.created_at),
  ].filter((x) => x !== null && x !== false)), { label: 'Runs', empty, wide: true });
}

function took(r) {
  if (!r.started_at) return null;
  return r.finished_at ? duration(new Date(r.finished_at) - new Date(r.started_at)) : since(r.started_at);
}

export function runsPage({ signal, user, query }) {
  const admin = user.role === 'admin';
  const link = (change) => {
    const q = new URLSearchParams(query);
    q.delete('before');
    for (const [k, v] of Object.entries(change)) v ? q.set(k, v) : q.delete(k);
    return '#/runs' + (q.size ? '?' + q : '');
  };
  const now = query.get('state') || '';
  const kinds = { '': 'All', queued: 'Waiting', active: 'Running', finished: 'Finished' };
  const projects = h('select', { 'aria-label': 'Project', onchange: (e) => (location.hash = link({ project: e.target.value })) }, h('option', { value: '' }, 'All projects'));
  api('GET', '/projects', null, { signal }).then((ps) => {
    projects.append(...ps.map((p) => h('option', {}, p.name)));
    projects.value = query.get('project') || '';
    projects.hidden = ps.length < 2;
  }).catch(() => {});
  projects.hidden = true;
  const mine = h('input', { type: 'checkbox', id: 'mine', checked: query.get('mine') === '1', onchange: (e) => (location.hash = link({ mine: e.target.checked && '1' })) });
  return [
    h('div', { class: 'title' }, h('h1', {}, 'Runs'), h('a', { class: 'button main phone', href: '#/new' }, 'New job')),
    h('div', { class: 'filters' },
      h('nav', { class: 'tabs', 'aria-label': 'Which runs' }, Object.entries(kinds).map(([k, text]) => h('a', { href: link({ state: k }), 'aria-current': k === now && 'true' }, text))),
      projects, admin && h('span', { class: 'check' }, mine, h('label', { for: 'mine' }, 'Only mine'))),
    live(signal, (o) => api('GET', '/runs?' + query, null, o), (runs) => [
      runsTable(runs, { admin, empty: now || query.size ? 'No runs match.' : 'No runs yet. Start one with “New job”, or with: cfab run' }),
      h('p', { class: 'pages' }, query.get('before') && h('a', { href: link({}) }, 'Newest'),
        runs.length === 100 && h('a', { href: link({ before: runs.at(-1).id }) }, 'Older')),
    ]),
  ];
}

const nth = (n) => `${n}${n % 100 > 10 && n % 100 < 14 ? 'th' : { 1: 'st', 2: 'nd', 3: 'rd' }[n % 10] || 'th'}`;

// waiting says exactly what a run is waiting for.
function waiting(w) {
  return h('section', { class: 'panel', 'aria-label': 'Why it is waiting' },
    h('h2', {}, w.position > 1 ? `${nth(w.position)} in line` : w.position ? 'First in line' : 'Waiting'),
    h('p', {}, sentence(w.summary).replace(/^First in line for (capacity|a GPU): /, '') + '.'), // What is left starts with a machine's name.
    w.starts_by && h('p', {}, 'If nothing changes, it starts by ', moment(w.starts_by), ' at the latest.'),
    w.nodes?.length > 0 && table(['Machine', 'Why not there'], w.nodes.map((v) => [v.node, sentence(v.why)]), { label: 'Machine by machine' }));
}

// gpuText is which GPUs a run has, or what it asks for while it waits.
function gpuText(r) {
  const s = r.spec;
  if (!s.gpus) return null;
  if (!r.gpus?.length) return `${gpus(s.gpus)}${s.gpu_model ? `, model ${s.gpu_model}` : ''}${s.gpu_memory ? `, with ${size(s.gpu_memory)}${s.gpus > 1 ? ' each' : ''}` : ''}`;
  const kinds = r.gpus.map(kind);
  return [...new Set(kinds)].map((k) => { const n = kinds.filter((x) => x === k).length; return n > 1 ? `${n} × ${k}` : k; }).join('; ');
}

const word = (s) => (/^[\w@%+=:,./-]+$/.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`);

function facts(r) {
  const s = r.spec, use = r.gpu_use, env = Object.keys(s.env || {});
  const rows = {
    Image: h('code', {}, s.image),
    Command: s.command?.length ? h('code', { class: 'command' }, s.command.length === 3 && s.command[0] === 'sh' && s.command[1] === '-c' ? s.command[2] : s.command.map(word).join(' ')) : 'The image’s own',
    Variables: env.length > 0 && h('code', {}, env.join(', ')),
    'Team app': r.team_app && h('a', { href: `#/team/${r.team_app}` }, r.team_app),
    Person: !r.team_app && (r.assistant ? `${r.user}, through an AI assistant (${r.assistant})` : r.user),
    Project: r.project,
    App: s.app && `${s.app.template}, version ${s.app.version}`,
    Workspace: s.workspace && `${s.workspace}, at ${s.workspace_path}`,
    'Sent with it': r.sent && `${count(r.sent.files, 'file')}, ${size(r.sent.size)}`,
    Reserved: needs(s),
    GPU: gpuText(r),
    'In use': r.use && `${cpus(r.use.cpus)}, ${size(r.use.memory)}`,
    'GPU use': use && (final(r.state) ? `${use.average}% on average` : `${use.percent}% in the last minute, ${use.average}% on average`),
    'GPU memory': use && (final(r.state) ? `${size(use.most_memory)} at most` : `${size(use.memory)} now, ${size(use.most_memory)} at most`),
    'Disk space': s.disk && size(s.disk),
    Machine: r.node && (r.attempt > 1 ? `${r.node} (attempt ${r.attempt})` : r.node),
    Submitted: moment(r.created_at),
    [final(r.state) ? 'Took' : 'Running for']: took(r),
    'Time limit': s.time_limit,
    'Stops when unused for': s.app && !r.team_app && (s.app.idle_after || 'Never'),
    'Output kept until': r.log_until && day(r.log_until),
    'If its machine is lost': !r.team_app && (s.on_node_loss === 'rerun' ? 'Start again on another' : 'Wait for it to come back'),
  };
  const whole = { Image: s.image.length > 28, Command: (s.command || []).join(' ').length > 40 };
  return h('dl', { class: 'facts' }, Object.entries(rows).map(([k, v]) => v && h('div', { class: whole[k] && 'whole' }, h('dt', {}, k), h('dd', {}, v))));
}

function actions(r, user, refresh) {
  if (r.team_app) return h('div', { class: 'buttons' }, h('a', { class: 'button', href: `#/team/${r.team_app}`, 'data-key': 'team' }, 'Manage'));
  if (final(r.state) || r.state === 'stopping') return null;
  const lock = (what) => () => api('POST', path('runs', r.id, what)).then(refresh);
  return h('div', { class: 'buttons' },
    r.locked_by ? button('Unlock', lock('unlock'), { 'data-key': 'lock' })
      : [button('Lock', lock('lock'), { 'data-key': 'lock', title: 'Keep it from being stopped by mistake' }),
        r.spec.app ? stopButton(r, refresh) : button('Stop run', () => ask('Stop this run?', r.state === 'queued' ? 'It leaves the line and will not start.' : 'It is asked to exit, and is ended after 10 seconds.', 'Stop run',
          () => api('POST', path('runs', r.id, 'stop')).then(refresh)), { 'data-key': 'stop' })],
    r.app?.ready && r.user === user.name && openButton(r));
}

function appHint(r, user) {
  if (!r.spec.app || r.team_app || r.state !== 'running') return null;
  if (r.user !== user.name) return h('p', { class: 'hint' }, `Only ${r.user} can open it.`);
  return !r.app.ready && !r.reason && h('p', { class: 'hint' }, 'It is starting. An Open button appears here once it can be used.');
}

export function runPage({ signal, user, args: [id] }) {
  const files = h('section'), sent = h('section'), rest = h('section');
  let listed = false, sentListed = false;
  const top = live(signal, (o) => api('GET', path('runs', id), null, o), (r) => {
    document.title = `${title(r)} – CompuFab`;
    if (!rest.hasChildNodes()) rest.append(r.log_deleted_at ? gone('Output', 'Deleted on ', r.log_deleted_at, ' because of its age.') : log(id, signal));
    if (r.outputs?.state === 'deleted') files.replaceChildren(...gone('Files', `${count(r.outputs.files, 'file')}, ${size(r.outputs.size)}. Deleted on `, r.outputs.deleted_at, ' because of their age.').childNodes);
    if (r.sent?.deleted_at) sent.replaceChildren(...gone('Files that were sent with it', `${count(r.sent.files, 'file')}, ${size(r.sent.size)}. Deleted on `, r.sent.deleted_at, ' because of their age.').childNodes);
    else if (r.sent && !sentListed) {
      sentListed = true;
      sentFiles(r, signal).then((x) => sent.replaceChildren(...x), () => (sentListed = false));
    }
    if (r.outputs?.state === 'ready' && !listed) {
      listed = true;
      outputs(r, signal).then((x) => files.replaceChildren(...x), () => (listed = false));
    }
    return [
      h('div', { class: 'title' }, h('div', {}, h('h1', {}, title(r)), h('p', { class: 'mono sub' }, r.id)), actions(r, user, () => top.refresh())),
      r.user !== user.name && stopsSoon(r, () => top.refresh()), // One's own are at the top of every page.
      h('p', { class: 'now' }, r.spec.app ? appState(r) : state(r.state), r.reason && r.state !== 'queued' && h('span', {}, sentence(r.reason)),
        r.locked_by && !final(r.state) && h('span', {}, `Locked by ${r.locked_by}, so that nobody stops it by mistake`)),
      appHint(r, user),
      r.waiting && waiting(r.waiting),
      facts(r),
      r.outputs?.state === 'pending' && h('p', { class: 'hint' }, r.outputs.note ? `Its files are not here yet: ${r.outputs.note}.` : 'Its files are being copied…'),
    ];
  }, { every: 1500, until: (r) => final(r.state) && r.outputs?.state !== 'pending' });
  return [top, files, rest, sent];
}

// gone stands where something was before the rules for old files deleted it.
const gone = (what, before, at, after) => h('section', {}, h('div', { class: 'title' }, h('h2', {}, what)), h('p', { class: 'hint' }, before, day(at), after));

async function outputs(r, signal) {
  if (!r.outputs.files && !r.outputs.note) return [];
  const base = '/api/v1' + path('runs', r.id);
  const list = r.outputs.files ? await api('GET', path('runs', r.id, 'outputs'), null, { signal }) : { files: [] };
  return [
    h('div', { class: 'title' }, h('h2', {}, 'Files'), list.files.length > 0 && h('a', { class: 'button', href: base + '/outputs.tar', download: `${r.id}.tar` }, `Download all (${size(r.outputs.size)})`)),
    r.outputs.note && h('p', { class: 'hint' }, sentence(r.outputs.note) + '.'),
    r.outputs.until && h('p', { class: 'hint' }, 'Kept until ', day(r.outputs.until), '.'),
    list.files.length > 0 && fileTable(list, base + '/outputs', 'Files'),
    list.truncated && h('p', { class: 'hint' }, `Only the first ${list.files.length} of ${count(r.outputs.files, 'file')} are listed. The download has all of them.`),
  ].filter(Boolean);
}

const fileTable = (list, base, label) => table(['File', 'Size', 'Changed'], list.files.map((f) => [
  h('a', { href: `${base}/${f.path.split('/').map(encodeURIComponent).join('/')}`, download: f.path.split('/').pop() }, f.path), h('span', { class: 'line' }, size(f.size)), moment(f.modified)]), { label });

async function sentFiles(r, signal) {
  const base = '/api/v1' + path('runs', r.id, 'sent');
  const list = await api('GET', path('runs', r.id, 'sent'), null, { signal });
  return [
    h('div', { class: 'title' }, h('h2', {}, 'Files that were sent with it'), h('a', { class: 'button', href: base + '.tar', download: `${r.id}-sent.tar` }, `Download all (${size(r.sent.size)})`)),
    r.sent.until && h('p', { class: 'hint' }, 'Kept until ', day(r.sent.until), '.'),
    fileTable(list, base, 'Files that were sent'),
    list.truncated && h('p', { class: 'hint' }, `Only the first ${list.files.length} of ${count(r.sent.files, 'file')} are listed. The download has all of them.`),
  ].filter(Boolean);
}

const keep = 500_000; // Characters of the log to show. More would make the page slow.

function log(id, signal) {
  const out = h('pre', { tabindex: '0', 'aria-label': 'Output', hidden: true });
  const note = h('p', { class: 'hint' }, 'No output yet.');
  let text = '', cut = false, any = false, timer = null;
  const paint = () => {
    timer = null;
    out.hidden = false;
    const end = out.scrollHeight - out.scrollTop - out.clientHeight < 40;
    if (text.length > keep * 1.2) {
      text = text.slice(-keep);
      text = text.slice(text.indexOf('\n') + 1);
      cut = true;
    }
    out.textContent = text;
    if (end) out.scrollTop = out.scrollHeight;
    if (any) note.textContent = cut ? 'Only the end is shown. The download has everything.' : '';
  };
  (async () => {
    let seen = 0; // Bytes. After a broken connection, it continues from there.
    for (let wait = 1000; !signal.aborted; wait = Math.min(wait * 2, 15000)) {
      try {
        const resp = await fetch('/api/v1' + path('runs', id, 'logs') + '?follow=1', { signal, cache: 'no-store' });
        if (!resp.ok) return;
        const decoder = new TextDecoder(), reader = resp.body.getReader();
        for (let skip = seen; ;) {
          const { done, value } = await reader.read();
          if (done) {
            if (!any) note.textContent = 'It wrote no output.';
            return;
          }
          const fresh = value.subarray(Math.min(skip, value.length));
          skip -= value.length - fresh.length;
          if (!fresh.length) continue;
          seen += fresh.length;
          any = true;
          wait = 1000;
          text += decoder.decode(fresh, { stream: true }).replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, ''); // Terminal colors.
          timer ??= setTimeout(paint, 60);
        }
      } catch {
        if (!signal.aborted) await new Promise((r) => setTimeout(r, wait));
      }
    }
  })();
  return h('section', {},
    h('div', { class: 'title' }, h('h2', {}, 'Output'), h('a', { class: 'button', href: '/api/v1' + path('runs', id, 'logs'), download: `${id}.log` }, 'Download')),
    note, out);
}

export async function newRunPage({ signal }) {
  const [projects, places, nodes, server] = await Promise.all(['/projects', '/workspaces', '/nodes', '/server'].map((p) => api('GET', p, null, { signal })));
  const gpu = gpuFields(nodes), files = filesField(bytes(server.max_upload));
  if (!projects.length) return [h('h1', {}, 'New job'), h('p', { class: 'empty' }, 'You are not in any project yet. An administrator can add you to one.')];
  const input = (name, props) => h('input', { name, spellcheck: 'false', autocomplete: 'off', ...props });
  const sending = h('p', { class: 'hint', role: 'status' });
  let key = crypto.randomUUID(); // The same request sent twice starts one run.
  const page = h('div', { class: 'narrow', oninput: () => (key = crypto.randomUUID()) }, h('h1', {}, 'New job'), form({
    fields: [
      field('Container image', input('image', { required: true, placeholder: 'docker.io/library/python:3.12-slim' })),
      field('Shell command', h('textarea', { name: 'command', rows: 4, spellcheck: 'false' }), 'Runs with sh. Leave it empty to run what the image does by itself. Files written to /outputs are kept.'),
      files,
      h('div', { class: 'pair' },
        field('CPUs', input('cpus', { value: '1', inputmode: 'decimal' })),
        field('Memory', input('memory', { value: '1GiB' })), gpu.number),
      live(signal, (o) => api('GET', '/pool', null, o), (pool) => h('p', { class: 'hint' },
        [pool.largest.cpus > 0 ? `Up to ${cpus(pool.largest.cpus)} and ${size(pool.largest.memory)} can start right away.` : 'Nothing is free right now, so it will wait in line.',
          gpu.number && (pool.free.gpus ? `${gpus(pool.free.gpus)} ${pool.free.gpus === 1 ? 'is' : 'are'} free.` : 'No GPU is free.')].filter(Boolean).join(' '))),
      projects.length > 1 && field('Project', h('select', { name: 'project' }, projects.map((p) => h('option', { selected: p.name === 'default' }, p.name)))),
      h('details', {}, h('summary', {}, 'More options'),
        field('Name', input('name'), 'Only to recognize it later.'),
        gpu.details,
        field('Time limit', input('time_limit', { placeholder: '2h' }), 'It is stopped after this long. Short runs with a limit can often start sooner.'),
        field('Variables', h('textarea', { name: 'env', rows: 3, spellcheck: 'false', placeholder: 'NAME=value' }), 'One per line.'),
        field('Directory to keep', input('outputs', { value: '/outputs' })),
        field('Disk space', input('disk', { value: '5GiB' }), 'What it may write, counting the workspace.'),
        places.length > 0 && workspaceField(places, { hint: 'The run finds it at /workspace.' }),
        field('If its machine is lost, start it again on another', input('rerun', { type: 'checkbox' }), 'Only for work that is safe to do twice.')),
      sending,
    ].filter(Boolean),
    action: 'Start job',
    submit: async (v) => {
      const bad = (name, message) => Object.assign(new Error(message), { field: name });
      const env = variables(v.env);
      if (!(Number(v.cpus) > 0)) throw bad('cpus', 'must be a number above 0');
      if (!bytes(v.memory.replace(/^([\d.]+)\s*([KMGT])(i?B)?$/i, (_, n, u) => n + u.toUpperCase() + 'iB'))) throw bad('memory', 'must be a size such as 512MiB or 2GiB');
      const large = files.total();
      sending.textContent = large > 5e6 ? `Sending ${size(large)}. Keep this page open.` : '';
      const upload = await files.send().finally(() => (sending.textContent = ''));
      const run = await api('POST', path('projects', v.project || projects[0].name, 'runs'), {
        upload, image: v.image.trim(), command: v.command.trim() ? ['sh', '-c', v.command] : undefined, cpus: Number(v.cpus), memory: v.memory.trim(),
        name: v.name.trim() || undefined, disk: v.disk.trim() || undefined, workspace: v.workspace || undefined, time_limit: v.time_limit.trim() || undefined, env, outputs: v.outputs.trim() || undefined, on_node_loss: v.rerun ? 'rerun' : undefined,
        gpus: whole('gpus', v.gpus || '') || undefined, gpu_model: v.gpu_model || undefined, gpu_memory: v.gpu_memory?.trim() || undefined,
      }, { headers: { 'Idempotency-Key': key } });
      location.hash = `#/runs/${run.id}`;
    },
  }));
  return page;
}
