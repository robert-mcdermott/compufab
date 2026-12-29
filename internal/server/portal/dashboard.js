// The dashboard: what is free and what runs where, or how busy it all is.
import { h, api, bytes, size, cpus, allGpus, count, needs, sentence, title, duration, state, clock, button, live } from './lib.js';
import { card, addMachine, open } from './machines.js';
import { finding, charts, loadTable } from './load.js';

const whole = (b) => (b >= 10 * 2 ** 30 ? `${Math.round(b / 2 ** 30).toLocaleString()} GiB` : size(b)).replace(' ', '\u00a0');

// free is the most important thing on the page, in words.
function free({ free: { cpus: c, memory, gpus: g = 0 }, offered }) {
  const all = offered.gpus, m = bytes(memory);
  const rest = c >= 0.1 && m >= 2 ** 20 ? `${cpus(c).replace(' ', '\u00a0')} and ${whole(m)} are free.` : 'All CPUs or all memory are reserved.';
  if (!all) return rest;
  return `${rest} ${g === 0 ? `${allGpus(all)} in use.` : g === all ? `${allGpus(all)} free.` : `${g} of ${all} GPUs ${g === 1 ? 'is' : 'are'} free.`}`;
}

function largest({ largest: l, largest_node: node }) {
  return node && l.cpus > 0 ? `The largest run that fits right now gets ${cpus(l.cpus)} and ${size(l.memory)}, on ${node}.` : 'New runs wait in line until something is free.';
}

function hero(view, headline, lead) {
  const tab = (id, text) => h('a', { href: id ? `#/?view=${id}` : '#/', 'aria-current': id === view && 'page', 'data-key': `view-${id}` }, text);
  return h('section', { class: 'hero' }, h('h1', {}, headline), h('p', {}, lead),
    h('nav', { class: 'views', 'aria-label': 'Views' }, tab('', 'Machines'), tab('load', 'Load')),
    h('a', { class: 'button on-band phone', href: '#/new', 'data-key': 'new' }, 'New job'));
}

const legend = (items) => h('div', { class: 'legend', 'aria-hidden': 'true' }, items.map(([look, text]) => h('span', { class: look }, text)));

function waiting(queued, others, user) {
  return h('section', {}, h('h2', {}, queued.length ? `${count(queued.length, 'run')} ${queued.length === 1 ? 'is' : 'are'} waiting` : others ? 'None of your runs are waiting' : 'Nothing is waiting'),
    queued.length > 0 && h('ul', { class: 'list' }, queued.slice(0, 6).map((r) => h('li', {}, state('queued', ''), h('div', {},
      h('a', { href: `#/runs/${r.id}`, 'data-key': r.id }, title(r)), h('span', { class: 'sub' }, ` ${user.role === 'admin' ? (r.team_app ? 'Team app, ' : r.user === user.name ? 'You, ' : `${r.user}, `) : ''}${needs(r.spec)}`),
      h('div', {}, sentence(r.reason) + '.', r.waiting?.starts_by && [' Starts by ', clock(r.waiting.starts_by), ' at the latest.']))))),
    queued.length > 6 && h('p', {}, h('a', { href: '#/runs?state=queued' }, `See all ${queued.length}`)),
    others > 0 && h('p', { class: 'sub' }, `${count(others, 'run')} of other people ${others === 1 ? 'is' : 'are'} waiting${queued.length ? ' too' : ''}.`),
    !queued.length && !others && h('p', { class: 'sub' }, 'A run that has to wait shows up here, with the reason.'));
}

// say puts an event in words.
function say(e, user) {
  if (!e.run) return [h('b', {}, e.node), { joined: ' joined', drained: ' takes no new runs', resumed: ' takes new runs again', removed: ' was removed', lost: ' went offline' }[e.what]];
  const took = e.started_at && ` after ${duration(new Date(e.at) - new Date(e.started_at))}`;
  return [e.team_app ? 'The team app ' : e.user === user.name ? 'Your ' : `${e.user}’s `, h('a', { href: `#/runs/${e.run}`, 'data-key': e.at + e.run }, e.name),
    ` ${{ started: 'started', succeeded: 'finished', failed: 'failed', cancelled: 'was stopped' }[e.what]}`,
    h('span', { class: 'sub' }, e.what === 'started' ? e.node && ` on ${e.node}` : took)];
}

const events = (signal, user) => live(signal, (o) => api('GET', '/events', null, o), (es) => [
  h('h2', {}, 'What happened lately'),
  es.length ? h('ul', { class: 'list dated' }, es.slice(0, 7).map((e) => h('li', {}, h('span', { class: 'clock' }, clock(e.at)), h('div', {}, say(e, user)))))
    : h('p', { class: 'sub' }, 'Nothing in the last 24 hours.'),
], { every: 10000 });

export function dashboardPage({ signal, user, query }) {
  const admin = user.role === 'admin', view = query.get('view') === 'load' ? 'load' : '';
  const lately = events(signal, user), history = view && charts(signal);
  const region = live(signal, async (o) => {
    const [pool, nodes, queued] = await Promise.all([api('GET', '/pool', null, o), api('GET', '/nodes', null, o), api('GET', '/runs?state=queued', null, o)]);
    for (const n of nodes) {
      if (n.state !== 'offline') n.last_seen_at &&= 'recently'; // It changes all the time and is not shown.
      if (!view) for (const x of n.holds || []) delete x.use; // Neither is this.
    }
    return { pool, nodes, queued };
  }, ({ pool, nodes, queued }) => {
    if (!nodes.length) {
      return h('section', { class: 'hero first' }, h('h1', {}, 'No machines yet'),
        h('p', {}, admin ? 'Add the first one, and runs can start.' : 'An administrator has to add one before runs can start.'),
        admin && button('Add a machine', addMachine, { class: 'on-band', 'data-key': 'add' }));
    }
    const head = (items) => h('div', { class: 'title' }, h('h2', {}, count(nodes.length, 'machine')),
      h('div', { class: 'side' }, legend(items), admin && button('Add a machine', addMachine, { 'data-key': 'add' })));
    const headline = !pool.ready ? 'No machine is taking work' : view ? finding(pool, nodes.filter(open)) : free(pool);
    const lead = !pool.ready ? 'Runs wait until one is ready again.' : view ? 'Reserved is what runs asked for. Used is what they really take.' : largest(pool);
    return [
      hero(view, headline, lead), history,
      view ? [head([['strong', 'Used'], ['light', 'Reserved'], ['free', 'Free'], ['kept', 'Kept by its owner']]), loadTable(nodes)]
        : [head([['strong', 'Yours'], ['light', 'Other people’s'], ['free', 'Free'], ['kept', 'Kept by its owner']]), h('div', { class: 'machines' }, nodes.map(card))],
      h('div', { class: 'two' }, waiting(queued, pool.queued - queued.length, user), lately),
    ];
  });
  region.ready = Promise.all([region.ready, lately.ready, history?.ready]);
  return region;
}
