// Machines: a card for each on the dashboard, and a page of its own.
import { h, api, path, bytes, size, sizeOf, round, cpus, kind, count, sentence, state, stateWord, ago, on, clock, button, copyable, show, ask, table, live, isHere, onlyHere } from './lib.js';
import { teamState } from './team.js';

const sum = (xs, f) => xs.reduce((a, x) => a + f(x), 0);
const open = (n) => n.state === 'ready';

// platform puts the machine's system in words.
export function platform({ os, host_os: host, arch }) {
  if (!os) return '';
  const name = (x) => ({ linux: 'Linux', darwin: 'macOS', windows: 'Windows' }[x] || x);
  return `${host ? `${name(os)} on ${name(host)}` : name(os)}, ${{ amd64: 'x86-64', arm64: 'ARM' }[arch] || arch}`;
}

export const machineLink = (n) => h('a', { href: `#/machines/${encodeURIComponent(n.name)}`, 'data-key': n.id }, n.name);

// amounts are the same three numbers of a machine for everything it has: what
// runs reserved, what its owner offers, and what there is.
export function amounts(n, what) {
  const num = what === 'cpus' ? (x) => x?.cpus || 0 : (x) => bytes(x?.memory);
  const held = num(n.reserved), offered = num(n.info.offer), all = Math.max(num(n.info), held);
  return { held, offered, all, free: Math.max(0, offered - held), kept: Math.max(0, all - Math.max(offered, held)) };
}

// holdName is what to call a run that may be someone else's.
export const holdName = (x) => x.name || 'Someone else’s run';
export const who = (x) => (x.team_app ? 'Team app' : x.mine ? 'You' : x.user);

// parts divides what a machine has among its runs, what is free, and what its
// owner keeps.
function parts(n, what) {
  const { all, free, kept } = amounts(n, what), text = what === 'cpus' ? cpus : size;
  const list = (n.holds || []).map((x) => ({ n: what === 'cpus' ? x.cpus : bytes(x.memory), look: x.mine ? 'yours' : 'others', label: `${[holdName(x), who(x)].filter(Boolean).join(', ')}: ${text(what === 'cpus' ? x.cpus : bytes(x.memory))}` }));
  list.push({ n: free, look: open(n) ? 'free' : 'closed', label: open(n) ? `${text(free)} free` : 'Takes no new runs' }, { n: kept, look: 'kept', label: `${text(kept)} kept by its owner` });
  return { all, label: list.filter((p) => p.n > 0).map((p) => p.label).join('; '), list: list.filter((p) => p.n > all / 1000) };
}

// line says in words how much is free.
function line(n, what) {
  const { held, offered, all, free } = amounts(n, what), text = what === 'cpus' ? round : size;
  if (n.state === 'offline' || !open(n) && !held) return text(all);
  return open(n) ? `${text(free)} free of ${text(offered)}` : `${text(held)} in use of ${text(offered)}`;
}

// meters draws one tick for each CPU, and one bar for the memory.
function meters(n) {
  const c = parts(n, 'cpus'), m = parts(n, 'memory');
  const step = Math.ceil(c.all / 64); // More ticks would be too thin to see, so each stands for several CPUs.
  const tick = (p, i) => h('span', { class: p.look, style: { 'flex-grow': 100 * Math.min(1, p.n / step - i) } });
  return [
    h('div', { class: 'amount' }, h('div', {}, 'CPUs', h('b', {}, line(n, 'cpus'))),
      h('div', { class: 'ticks cpus', role: 'img', 'aria-label': c.label }, c.list.map((p) => h('span', { title: p.label, style: { 'flex-grow': 100 * p.n } },
        p.look === 'kept' ? h('span', { class: p.look }) : Array.from({ length: Math.ceil(p.n / step - 0.001) }, (_, i) => tick(p, i)))))),
    h('div', { class: 'amount' }, h('div', {}, 'Memory', h('b', {}, line(n, 'memory'))),
      h('div', { class: 'stripe memory', role: 'img', 'aria-label': m.label }, m.list.map((p) => h('span', { class: p.look, title: p.label, style: { 'flex-grow': (1000 * p.n) / m.all } })))),
  ];
}

// models names some GPUs: "RTX A6000", or "2 × RTX A6000".
export function models(gs, name = (g) => g.model) {
  const names = gs.map(name);
  return [...new Set(names)].map((m) => { const k = names.filter((x) => x === m).length; return k > 1 ? `${k} × ${m}` : m; }).join(', ');
}

export const gpusOf = (n, x) => (n.info.gpus || []).filter((g) => x.devices?.includes(g.id));

// spare groups the GPUs that no run holds by what is the matter with them.
export function spare(n) {
  const groups = new Map();
  for (const g of n.info.gpus || []) {
    if (g.in_use) continue;
    const why = g.kept ? 'Kept by its owner' : g.problem ? `Cannot be used: ${g.problem}` : open(n) ? 'Free' : 'Takes no new runs';
    groups.set(why, [...(groups.get(why) || []), g]);
  }
  return [...groups].map(([why, gs]) => ({ why, gs, looks: gs[0].kept ? 'kept' : gs[0].problem || !open(n) ? 'closed' : 'free' }));
}

function block(n, x) {
  const gs = gpusOf(n, x), percent = x.gpu_percent, busy = percent !== undefined && x.state === 'running';
  return h(x.run ? 'a' : 'div', { class: `hold${x.mine ? ' mine' : ''}${gs.length ? ' gpus wide' : ' cpus'}`, href: x.run && `#/runs/${x.run}`, 'data-key': x.run && n.id + x.run },
    h('b', {}, holdName(x)),
    h('small', {}, [who(x), gs.length ? models(gs) : cpus(x.cpus), x.state !== 'running' && stateWord(x.state)].filter(Boolean).join(', ')),
    busy && h('span', { class: 'gauge', title: `${percent}% busy in the last minute` }, h('span', {}, h('span', { style: { width: `${percent}%` } })), `${percent}%`));
}

const most = 8; // Blocks on one card.

export function card(n) {
  const holds = n.holds || [], notes = about(n);
  return h('article', { class: 'machine' },
    h('div', { class: 'top' }, h('div', {}, h('h3', {}, machineLink(n)), h('small', {}, platform(n.info))), state(n.state)),
    n.last_seen_at && meters(n),
    (holds.length > 0 || n.info.gpus) && h('div', { class: 'holds' }, holds.slice(0, most).map((x) => block(n, x)),
      holds.length > most && h('a', { class: 'hold idle', href: `#/machines/${encodeURIComponent(n.name)}` }, h('b', {}, `${holds.length - most} more`), h('small', {}, 'See all')),
      spare(n).map(({ why, gs }) => h('div', { class: 'hold idle wide' }, h('b', {}, models(gs)), h('small', {}, why)))),
    (notes || !holds.length) && h('p', { class: 'note' }, !holds.length && open(n) && 'Nothing is running. ', notes));
}

// about is what one has to know about a machine's state, and its limits.
export function about(n) {
  if (n.state === 'problem') return sentence(n.reason) + '.';
  if (n.state === 'offline') return n.last_seen_at ? ['Last seen ', ago(n.last_seen_at), '.'] : 'Never connected.';
  const lent = n.info.offer?.lending;
  if (n.state === 'paused' && lent?.from) return ['Its owner lends it again ', on(lent.from), '.', n.active_runs > 0 && (lent.stops_at ? [' What is running stops ', on(lent.stops_at), '.'] : lent.at_end === 'finish' && ' What is running may finish.')];
  if (n.state === 'paused') return 'Its owner has paused it.';
  if (n.state === 'draining') return 'It takes no new runs, and lets the current ones finish.';
  const { allow_images: only, shares } = n.info.offer || {};
  const limits = [only?.length && `Only allows ${only.join(', ')}.`, shares?.length && `Has shared storage: ${shares.join(', ')}.`,
    n.info.host_os && 'Its CPUs and memory are those of the virtual machine that its containers run in. Its owner can make that larger.',
    n.info.no_apps && `Cannot run apps: ${n.info.no_apps}.`, n.info.no_gpus && `Cannot offer its GPUs: ${n.info.no_gpus}.`].filter(Boolean).join(' ');
  return lent?.until ? ['Its owner lends it until ', clock(lent.until), lent.at_end === 'stop' ? ', and then stops what is running. ' : '. ', limits] : limits;
}

function actions(n, kept, refresh) {
  return h('div', { class: 'buttons' },
    n.draining
      ? button('Resume', () => api('POST', path('nodes', n.name, 'resume')).then(refresh), { 'data-key': 'drain', title: 'Let new runs in again' })
      : button('Drain', () => api('POST', path('nodes', n.name, 'drain')).then(refresh), { 'data-key': 'drain', title: 'Take no new runs, and let the current ones finish' }),
    button('Remove', () => remove(n, kept), { 'data-key': 'remove' }));
}

function remove(n, kept) {
  const busy = n.active_runs > 0 || n.workspaces > 0;
  ask(`Remove ${n.name}?`, [
    n.active_runs > 0 && `It has ${count(n.active_runs, 'unfinished run')}. Those that may run again elsewhere will move; the others are marked as failed. Containers still going on the machine are not stopped.`,
    n.workspaces > 0 && `It has the files of ${count(n.workspaces, 'workspace')}. They stay on the machine, but nobody can use them from here any more.`,
    kept.length > 0 && `The team ${kept.length > 1 ? 'apps' : 'app'} ${kept.map((t) => t.title).join(', ')} ${kept.length > 1 ? 'have' : 'has'} files here, and will stop.`,
    'To bring it back, it has to join again.'].filter(Boolean).join(' '), 'Remove machine',
  () => api('DELETE', path('nodes', n.name) + (busy ? '?force=1' : '')).then(() => (location.hash = '#/')));
}

export async function addMachine() {
  const [t, server] = await Promise.all([api('POST', '/join-tokens'), api('GET', '/server')]);
  const here = location.port ? location.host : location.host + ':443';
  const host = (isHere() && server.address) || here;
  show('Add a machine',
    server.install
      ? [h('p', {}, 'The machine needs Docker or Podman. If CompuFab is not on it yet, install it there:'), copyable(server.install), h('p', {}, 'Then let it join:')]
      : h('p', {}, 'On the machine to add, with CompuFab and Docker or Podman installed, run:'),
    copyable(`sudo cfab agent join ${host} --token ${t.token}`),
    host === here ? onlyHere() : h('p', { class: 'hint' }, `${host} is where other machines probably reach this server. On the server’s own machine, ${here} works too, and still does if that address changes.`),
    h('p', {}, 'It then says how to start the agent. On a Mac, or if CompuFab is installed there only for you, leave out sudo.'),
    h('p', { class: 'hint' }, `The token works once, until ${new Date(t.expires_at).toLocaleTimeString([], { timeStyle: 'short' })}. The machine only connects out to this server and opens no port.`));
}

function holdsTable(n) {
  const some = Boolean(n.info.gpus);
  const share = (used, held, text) => h('span', { class: 'line' }, used === undefined ? text(held) : `${text(used)} used of ${text(held)}`);
  return table(['Run', 'State', 'CPUs', 'Memory', ...(some ? ['GPUs'] : [])], (n.holds || []).map((x) => [
    h('div', {}, x.run ? h('a', { href: `#/runs/${x.run}`, 'data-key': x.run }, holdName(x)) : holdName(x), h('small', {}, who(x))),
    state(x.state), share(x.use?.cpus, x.cpus, round), share(x.use && bytes(x.use.memory), bytes(x.memory), size),
    ...(some ? [h('div', {}, models(gpusOf(n, x), kind) || '–', x.gpu_percent !== undefined && h('small', {}, `${x.gpu_percent}% used`))] : []),
  ]), { label: 'What runs here', empty: 'Nothing is running here.', wide: true });
}

// keptTable lists the apps of teams that cannot leave this machine.
const keptTable = (n, kept) => [
  h('h2', {}, 'Team apps with files here'),
  n.draining && h('p', { class: 'hint' }, 'They go on here also while the machine takes no new runs, because their files are nowhere else. To empty the machine, stop them first.'),
  table(['Team app', 'State', 'Files'], kept.map((t) => [h('a', { href: `#/team/${t.name}`, 'data-key': t.name + 't' }, t.title), teamState(t), bytes(t.manage.files_size) ? h('span', { class: 'line' }, size(t.manage.files_size)) : '–']), { label: 'Team apps with files here' }),
];

function facts(n) {
  const { offer = {}, runtime, agent } = n.info, disk = bytes(offer.disk);
  const rows = {
    System: platform(n.info),
    'Containers run with': runtime,
    'CPUs offered': `${round(offer.cpus || 0)} of ${n.info.cpus}`,
    'Memory offered': sizeOf(offer.memory, n.info.memory),
    'Disk space': disk > 0 && `${size(Math.max(0, disk - bytes(n.reserved.disk)))} free of ${size(disk)}`,
    Workspaces: n.workspaces > 0 && `${n.workspaces} kept here${n.workspace_disk ? `, ${size(n.workspace_disk)}` : ''}`,
    'Shared storage': offer.shares?.join(', '),
    'Allowed images': offer.allow_images?.join(', '),
    'Lent out': offer.lending && `${offer.lending.hours.join('; ')}, by its own clock`,
    'Agent version': agent,
  };
  return h('dl', { class: 'facts' }, Object.entries(rows).map(([k, v]) => v && h('div', {}, h('dt', {}, k), h('dd', {}, v))));
}

export function machinePage({ signal, user, args: [name] }) {
  const region = live(signal, async (o) => {
    const n = (await api('GET', '/nodes', null, o)).find((x) => x.name === name) || null;
    if (n && n.state !== 'offline') n.last_seen_at &&= 'recently'; // It changes all the time and is not shown.
    const apps = user.role === 'admin' ? await api('GET', '/team-apps', null, o) : [];
    return { n, kept: apps.filter((t) => t.manage.files_on === name) };
  }, ({ n, kept }) => {
    document.title = `${name} – CompuFab`;
    if (!n) return [h('h1', {}, 'There is no machine by this name'), h('p', {}, h('a', { href: '#/' }, 'See the ones there are'))];
    const left = spare(n);
    return [
      h('p', { class: 'back' }, h('a', { href: '#/', 'data-key': 'back' }, 'All machines')),
      h('div', { class: 'title' }, h('h1', {}, n.name), user.role === 'admin' && actions(n, kept, () => region.refresh())),
      h('p', { class: 'now' }, state(n.state), h('span', {}, about(n))),
      n.last_seen_at && [
        h('div', { class: 'machine' }, meters(n)),
        h('h2', {}, 'What runs here'), holdsTable(n),
        kept.length > 0 && keptTable(n, kept),
        left.length > 0 && [h('h2', {}, 'GPUs that no run has'), table(['GPU', 'State'], left.map(({ why, gs }) => [models(gs, kind), why]), { label: 'GPUs that no run has' })],
        h('h2', {}, 'About it'), facts(n),
      ],
    ];
  });
  return region;
}
export { sum, open };
