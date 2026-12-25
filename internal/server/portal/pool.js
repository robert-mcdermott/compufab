// The pool: which machines there are and what is free.
import { h, api, path, bytes, size, round, cpus, gpus, kind, count, sentence, state, ago, button, copyable, show, ask, table, live } from './lib.js';
import { runsTable } from './runs.js';

const full = (n) => ({ cpus: Math.max(n.info.cpus, n.reserved.cpus), memory: Math.max(bytes(n.info.memory), bytes(n.reserved.memory)) });

// bar draws one machine: reserved, free, and what its owner keeps. All bars
// in a column have the same scale, so a larger machine has a longer bar.
export function bar({ used, offered, total, largest, open = true, label }) {
  const free = Math.max(0, offered - used), kept = Math.max(0, total - Math.max(offered, used));
  const part = (name, n) => n > 0 && h('span', { class: name, style: { 'flex-grow': n / total } });
  return h('span', { class: 'bar', role: 'img', 'aria-label': label, title: label, style: { width: `${Math.max(5, (100 * total) / largest)}%` } },
    part('used', used), part(open ? 'free' : 'closed', free), part('kept', kept));
}

// gpuCell draws one block for each GPU of a machine, by kind.
function gpuCell(n) {
  const kinds = new Map(), open = n.state === 'ready';
  for (const g of n.info.gpus || []) kinds.set(kind(g), [...(kinds.get(kind(g)) || []), g]);
  const broken = (n.info.gpus || []).filter((g) => g.problem);
  const looks = (g) => (g.in_use ? 'used' : g.kept ? 'kept' : g.problem || !open ? 'closed' : 'free');
  return h('div', { class: 'meter few' }, [...kinds].map(([name, all]) => {
    const looked = all.map(looks), free = looked.filter((x) => x === 'free').length, kept = looked.filter((x) => x === 'kept').length;
    const text = kept === all.length ? 'kept by its owner' : open ? `${free} free of ${all.length - kept}` : `${looked.filter((x) => x === 'used').length} in use`;
    return [h('span', { class: 'bar blocks', role: 'img', 'aria-label': `${name}: ${text}`, title: `${name}: ${text}` }, looked.map((x) => h('span', { class: x }))),
      h('span', { class: 'num' }, `${name}: ${text}`)];
  }), !kinds.size && '–', n.info.no_gpus && h('small', {}, `Cannot offer its GPUs: ${n.info.no_gpus}`),
  broken.map((g) => h('small', {}, `One ${g.model} cannot be used: ${g.problem}`)));
}

function machines(nodes, admin, refresh) {
  const some = nodes.some((n) => n.info.gpus || n.info.no_gpus);
  const most = { cpus: Math.max(...nodes.map((n) => full(n).cpus), 1), memory: Math.max(...nodes.map((n) => full(n).memory), 1) };
  const cell = (n, kind, show) => {
    if (!n.last_seen_at) return '–';
    const num = kind === 'cpus' ? (x) => x.cpus : (x) => bytes(x.memory);
    const used = num(n.reserved), offered = num(n.info.offer), total = full(n)[kind], open = n.state === 'ready';
    const free = Math.max(0, offered - used);
    const label = `${show(used)} reserved, ${open ? show(free) + ' free' : 'nothing free now'}, ${show(Math.max(0, total - Math.max(offered, used)))} kept by its owner`;
    return h('div', { class: 'meter' }, bar({ used, offered, total, largest: most[kind], open, label }),
      h('span', { class: 'num' }, open ? `${show(free)} free of ${show(offered)}` : `${show(used)} in use`));
  };
  const actions = (n) => h('div', { class: 'buttons' },
    n.draining
      ? button('Resume', () => api('POST', path('nodes', n.name, 'resume')).then(refresh), { 'data-key': n.id + 'd', 'aria-label': `Resume ${n.name}`, title: 'Let new runs in again' })
      : button('Drain', () => api('POST', path('nodes', n.name, 'drain')).then(refresh), { 'data-key': n.id + 'd', 'aria-label': `Drain ${n.name}`, title: 'Take no new runs, and let the current ones finish' }),
    button('Remove', () => remove(n, refresh), { 'data-key': n.id + 'r', 'aria-label': `Remove ${n.name}` }));
  const heads = ['Machine', 'State', 'CPUs', 'Memory', ...(some ? ['GPUs'] : []), 'Runs'];
  return table(admin ? [...heads, ''] : heads, nodes.map((n) => [
    h('div', {}, n.name, h('small', {}, n.info.os ? `${n.info.os}/${n.info.arch}` : ''), h('small', {}, disk(n))),
    h('div', {}, state(n.state), h('small', {}, about(n))),
    cell(n, 'cpus', (x) => round(x)), cell(n, 'memory', size), ...(some ? [gpuCell(n)] : []), String(n.active_runs),
    ...(admin ? [actions(n)] : []),
  ]), { label: 'Machines', wide: true });
}

function disk(n) {
  const offered = bytes(n.info.offer?.disk);
  return offered ? `${size(Math.max(0, offered - bytes(n.reserved.disk)))} of disk free` : '';
}

function about(n) {
  if (n.state === 'problem') return sentence(n.reason);
  if (n.state === 'offline') return n.last_seen_at ? ['Last seen ', ago(n.last_seen_at)] : 'Never connected';
  if (n.state === 'paused') return 'By its owner';
  const { allow_images: only, shares } = n.info.offer || {};
  return [only?.length && `Only allows ${only.join(', ')}`, shares?.length && `Has shared storage: ${shares.join(', ')}`, n.info.no_apps && `Cannot run apps: ${n.info.no_apps}`].filter(Boolean).join('. ');
}

function remove(n, refresh) {
  const busy = n.active_runs > 0 || n.workspaces > 0;
  ask(`Remove ${n.name}?`, [
    n.active_runs > 0 && `It has ${count(n.active_runs, 'unfinished run')}. Those that may run again elsewhere will move; the others are marked as failed. Containers still going on the machine are not stopped.`,
    n.workspaces > 0 && `It has the files of ${count(n.workspaces, 'workspace')}. They stay on the machine, but nobody can use them from here any more.`,
    'To bring it back, it has to join again.'].filter(Boolean).join(' '), 'Remove machine',
  () => api('DELETE', path('nodes', n.name) + (busy ? '?force=1' : '')).then(refresh));
}

async function add() {
  const t = await api('POST', '/join-tokens');
  const host = location.port ? location.host : location.host + ':443';
  show('Add a machine',
    h('p', {}, 'On the machine to add, with cfab and Docker or Podman installed, run:'),
    copyable(`cfab agent join ${host} --token ${t.token}`),
    h('p', {}, 'Then start the agent:'), copyable('cfab agent'),
    h('p', { class: 'hint' }, `The token works once, until ${new Date(t.expires_at).toLocaleTimeString([], { timeStyle: 'short' })}. The machine only connects out to this server and opens no port.`));
}

// free is the most important thing on the page, in words.
function free({ free, offered }) {
  if (!offered.gpus) return `${cpus(free.cpus)} and ${size(free.memory)} free`;
  return `${cpus(free.cpus)}, ${size(free.memory)} and ${free.gpus ? gpus(free.gpus) : 'no GPU'} free`;
}

export function poolPage({ signal, user }) {
  const admin = user.role === 'admin';
  const region = live(signal, async (o) => {
    const [pool, nodes, queued] = await Promise.all([api('GET', '/pool', null, o), api('GET', '/nodes', null, o), api('GET', '/runs?state=queued', null, o)]);
    for (const n of nodes) if (n.state !== 'offline') n.last_seen_at &&= 'recently'; // It changes all the time and is not shown.
    return { pool, nodes, queued };
  }, ({ pool, nodes, queued }) => {
    if (!nodes.length) {
      return h('section', { class: 'first' }, h('h1', {}, 'No machines yet'),
        h('p', {}, admin ? 'Add the first one, and runs can start.' : 'An administrator has to add one before runs can start.'),
        admin && button('Add a machine', add, { class: 'main', 'data-key': 'add' }));
    }
    const others = pool.queued - queued.length;
    return [
      h('div', { class: 'title' },
        h('h1', {}, pool.ready ? free(pool) : 'No machine is taking work'),
        admin && button('Add a machine', add, { 'data-key': 'add' })),
      h('p', { class: 'lead' }, pool.ready ? pool.largest_node && pool.largest.cpus > 0
        ? `A run has to fit on one machine. The most it can get right now is ${cpus(pool.largest.cpus)} and ${size(pool.largest.memory)}, on ${pool.largest_node}.`
        : 'Everything is reserved. New runs wait in line.'
        : 'Runs wait until one is ready again.'),
      h('div', { class: 'legend', 'aria-hidden': 'true' },
        h('span', { class: 'used' }, 'Reserved'), h('span', { class: 'free' }, 'Free'), h('span', { class: 'kept' }, 'Kept by its owner')),
      machines(nodes, admin, () => region.refresh()),
      h('h2', {}, 'Waiting'),
      runsTable(queued, { admin, empty: others ? 'None of your runs are waiting.' : 'Nothing is waiting.', short: true }),
      others > 0 && h('p', { class: 'hint' }, `${count(others, 'run')} of other people ${others === 1 ? 'is' : 'are'} waiting too.`),
    ];
  });
  return region;
}
