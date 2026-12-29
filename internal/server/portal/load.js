// How busy the pool is: what is reserved, and how much of that is really used.
import { h, svg, api, bytes, size, sizeOf, round, count, allGpus, clock, state, table, live } from './lib.js';
import { sum, open, amounts, platform, machineLink, holdName, who, about, models, gpusOf, spare } from './machines.js';

const percent = (a, b) => (b > 0 ? Math.min(100, Math.round((100 * a) / b)) : 0);

// finding is the one thing to know about the load. Reserved GPUs that nobody
// uses come first, since others may be waiting for them.
export function finding({ offered, reserved }, nodes) {
  const holds = nodes.flatMap((n) => n.holds || []);
  if (!holds.length) return 'Nothing is running right now';
  const all = offered.gpus, held = reserved.gpus, measured = holds.filter((x) => x.gpus && x.gpu_percent !== undefined);
  if (held && measured.length) {
    const lazy = measured.filter((x) => x.gpu_percent < 20), n = sum(lazy, (x) => x.gpus);
    const what = held === all ? `${allGpus(all)} reserved` : `${held} of ${all} GPUs ${held === 1 ? 'is' : 'are'} reserved`;
    if (n === 1) return `${what}, but ${held === 1 ? '' : 'one is '}${lazy[0].gpu_percent ? `only ${lazy[0].gpu_percent}% used` : 'idle'}`;
    if (n) return `${what}, but ${n === held ? 'they are' : `${n} are`} hardly used`;
    return `${what}, and ${held === 1 ? 'it is' : 'they are'} ${Math.round(sum(measured, (x) => x.gpu_percent * x.gpus) / sum(measured, (x) => x.gpus))}% busy`;
  }
  const known = holds.filter((x) => x.use);
  if (!known.length) return `${round(reserved.cpus)} of ${round(offered.cpus)} CPUs are reserved`;
  return `Runs use ${round(sum(known, (x) => Math.min(x.use.cpus, x.cpus)))} of the ${round(reserved.cpus)} CPUs they have reserved`;
}

const day = 24 * 3600e3, hour = 3600e3;

// stretches turns the history into percentages. The one that is not over yet
// shows what is so right now.
function stretches({ now, every, points }) {
  const step = millis(every), end = Date.parse(now.at);
  const share = (l, from, to) => Object.fromEntries([['from', from], ['to', to], ...['gpus', 'cpus', 'memory'].map((k) => {
    const n = (x) => (k === 'memory' ? bytes(x[k]) : x[k]);
    return [k, { held: percent(n(l.reserved), n(l.offered)), used: percent(n(l.used), n(l.offered)) }];
  })]);
  const begin = Math.floor(end / step) * step;
  const list = points.map((l) => share(l, Date.parse(l.at), Date.parse(l.at) + step)).filter((s) => s.to <= begin && s.from >= end - day);
  return { step, list: [...list, share(now, begin, end)], start: Math.min(list[0]?.from ?? end, end - hour), end };
}

const millis = (text) => sum([...text.matchAll(/([\d.]+)(h|ms|m|s)/g)], ([, n, u]) => n * { h: hour, m: 60e3, s: 1e3, ms: 1 }[u]);

const high = 120; // The height of the drawing. Its width, 400, is stretched.

function chart(name, key, { list, start, end, step }, words) {
  const x = (t) => (400 * (t - start)) / (end - start), y = (v) => high - (high * v) / 100, last = list.at(-1);
  let area = '', line = '', under = '', before;
  for (const s of list) {
    const joined = before && s.from - before.to < step / 2; // Not after a time without measurements.
    area += `M${x(s.from)} ${high}V${y(s[key].held)}H${x(s.to)}V${high}Z`;
    const now = x(s === last ? end : (s.from + s.to) / 2);
    if (!joined && before) under += `V${high}Z`;
    line += `${joined ? 'L' : 'M'}${now} ${y(s[key].used)}`;
    under += `${joined ? 'L' : `M${now} ${high}L`}${now} ${y(s[key].used)}`;
    before = s;
  }
  under += `V${high}Z`;
  const cross = h('span', { class: 'cross', hidden: true }), tip = h('div', { class: 'tip', hidden: true });
  const plot = h('div', { class: 'plot' },
    svg('svg', { viewBox: `0 0 400 ${high}`, preserveAspectRatio: 'none', role: 'img', 'aria-label': `${name} until now. Now ${last[key].held}% reserved and ${last[key].used}% used.` },
      svg('path', { class: 'grid', d: `M0 0H400M0 ${high / 2}H400M0 ${high}H400` }), svg('path', { class: 'held', d: area }), svg('path', { class: 'under', d: under }), svg('path', { class: 'busy', d: line })),
    h('span', { class: 'dot', style: { left: '100%', top: `${y(last[key].used)}px` } }), cross, tip);
  // mark shows the numbers at one moment, or nothing.
  plot.mark = (t) => {
    cross.hidden = tip.hidden = t === null;
    if (t === null) return;
    const s = list.find((s) => t >= s.from && t <= s.to), at = s === last ? 100 : x(s ? (s.from + s.to) / 2 : t) / 4;
    cross.style.left = `${at}%`;
    tip.style.left = `clamp(84px, ${at}%, calc(100% - 84px))`;
    tip.replaceChildren(h('b', {}, s === last ? 'Now' : clock(s ? s.from : t)), s ? `${s[key].used}% used, ${s[key].held}% reserved` : 'Not measured');
  };
  plot.time = (e) => { const box = plot.getBoundingClientRect(); return start + ((end - start) * Math.min(1, Math.max(0, (e.clientX - box.left) / box.width))); };
  return { plot, box: h('section', { class: `chart ${key}` },
    h('div', { class: 'top' }, h('div', {}, h('h3', {}, name), h('div', { class: 'big' }, `${last[key].used}%`, h('span', {}, ' used'))), h('div', {}, words)), plot,
    h('div', { class: 'axis', 'aria-hidden': 'true' }, h('span', {}, clock(start)), h('span', {}, clock((start + end) / 2)), h('span', {}, 'Now'))) };
}

// numbers is the same as the charts, hour by hour.
function numbers({ list }, keys) {
  const hours = Map.groupBy(list, (s) => Math.floor(s.from / hour) * hour);
  const mean = (ss, k, what) => `${Math.round(sum(ss, (s) => s[k][what]) / ss.length)}%`;
  return table(['Hour from', ...keys.map(([name]) => name)], [...hours].reverse().map(([at, ss]) => [clock(at), ...keys.map(([, k]) => `${mean(ss, k, 'used')} used, ${mean(ss, k, 'held')} reserved`)]), { label: 'Load hour by hour', wide: true });
}

// charts shows the last day. The same moment is marked in all of them.
export function charts(signal) {
  let at = null, shown = false, plots = [];
  const mark = (t) => { at = t; plots.forEach((p) => p.mark(t)); };
  return live(signal, (o) => api('GET', '/load', null, o), (data) => {
    const all = stretches(data), { offered, reserved } = data.now;
    const keys = [['CPUs', 'cpus', reserved.cpus ? `${round(reserved.cpus)} of ${round(offered.cpus)} reserved` : 'Nothing reserved'], ['Memory', 'memory', bytes(reserved.memory) ? `${sizeOf(reserved.memory, offered.memory)} reserved` : 'Nothing reserved']];
    if (offered.gpus || data.points.some((l) => l.offered.gpus)) keys.unshift(['GPUs', 'gpus', !offered.gpus ? 'None offered now' : reserved.gpus === offered.gpus ? (offered.gpus === 1 ? 'Reserved' : offered.gpus === 2 ? 'Both reserved' : `All ${offered.gpus} reserved`) : reserved.gpus ? `${reserved.gpus} of ${offered.gpus} reserved` : 'None reserved']);
    const made = keys.map(([name, key, words]) => chart(name, key, all, words));
    plots = made.map((m) => m.plot);
    for (const p of plots) {
      p.addEventListener('pointermove', (e) => mark(p.time(e)));
      p.addEventListener('pointerdown', (e) => mark(p.time(e)));
      p.addEventListener('pointerleave', () => mark(null));
    }
    if (at !== null) mark(at);
    return [
      h('div', { class: 'title' }, h('h2', {}, all.end - all.start > day * 0.95 ? 'The last 24 hours' : 'So far'),
        h('div', { class: 'legend', 'aria-hidden': 'true' }, h('span', { class: 'strong' }, 'Used'), h('span', { class: 'light' }, 'Reserved'))),
      h('div', { class: 'charts' }, made.map((m) => m.box)),
      h('details', { class: 'numbers', open: shown, ontoggle: (e) => (shown = e.target.open) }, h('summary', { 'data-key': 'numbers' }, 'Hour by hour, as a table'), numbers(all, keys)),
    ];
  }, { every: 15000 });
}

// bullet is one bar: what is used, inside what is reserved, inside what is offered.
function bullet(about, { used, held, offered, kept = 0, off, label }) {
  const all = Math.max(offered, held) + kept || 1;
  return h('span', { class: `bullet ${about}`, role: 'img', 'aria-label': label, title: label },
    h('span', { class: `offer${off ? ' off' : ''}`, style: { 'flex-grow': (100 * (all - kept)) / all } },
      held > 0 && h('span', { class: 'held', style: { width: `${percent(held, all - kept)}%` } }), used > 0 && h('span', { class: 'busy', style: { width: `${percent(used, all - kept)}%` } })),
    kept > all / 1000 && h('span', { class: 'kept', style: { 'flex-grow': (100 * kept) / all } }));
}

function cell(n, what, text, both = (a, b) => `${text(a)} of ${text(b)}`) {
  if (!n.last_seen_at) return '–';
  const { held, offered, all, kept } = amounts(n, what), num = (x) => (what === 'cpus' ? x.cpus : bytes(x.memory));
  if (n.state === 'offline') return h('div', {}, bullet(what, { used: 0, held: 0, offered: all, off: true, label: 'Offline' }), h('small', {}, `${text(all)}, offline`));
  const known = (n.holds || []).filter((x) => x.use), used = sum(known, (x) => Math.min(num(x.use), num(x)));
  const words = !held ? (open(n) ? (offered === 1 ? 'Free' : `All ${text(offered)} free`) : 'Nothing reserved') : [known.length > 0 && h('b', {}, `${text(used)} used`), known.length > 0 && ', ', `${both(held, offered)} reserved`];
  return h('div', {}, bullet(what, { used, held, offered, kept, off: !open(n), label: `${text(used)} used, ${text(held)} reserved, ${text(offered)} offered${kept ? `, ${text(kept)} kept by its owner` : ''}` }), h('small', {}, words));
}

function gpuCell(n) {
  if (!n.info.gpus) return h('span', { class: 'sub' }, 'None');
  if (n.state === 'offline') return h('div', {}, bullet('gpus', { held: 0, offered: 1, off: true, label: 'Offline' }), h('small', {}, `${models(n.info.gpus)}, offline`));
  return h('div', { class: 'stack' },
    (n.holds || []).filter((x) => x.gpus).map((x) => {
      const name = models(gpusOf(n, x)), p = x.gpu_percent, known = p !== undefined;
      return h('div', {}, bullet('gpus', { used: known ? p : 0, held: 100, offered: 100, label: `${name}: ${known ? `${p}% used, ` : ''}reserved by ${holdName(x)}` }), h('small', {}, known ? [h('b', {}, `${p}% used`), `, ${name}`] : `${name}, reserved`));
    }),
    spare(n).map(({ why, gs, looks }) => h('div', {}, looks === 'kept' ? h('span', { class: 'bullet' }, h('span', { class: 'kept' })) : bullet('gpus', { held: 0, offered: 1, off: looks === 'closed', label: `${models(gs)}: ${why}` }),
      h('small', {}, `${models(gs)}, ${why[0].toLowerCase()}${why.slice(1)}`))));
}

export function loadTable(nodes) {
  const some = nodes.some((n) => n.info.gpus), most = 4;
  const runs = (n) => {
    const xs = n.holds || [];
    if (!xs.length) return h('span', { class: 'sub' }, 'None');
    return [xs.slice(0, most).map((x) => h('div', {}, x.run ? h('a', { href: `#/runs/${x.run}`, 'data-key': n.id + x.run }, holdName(x)) : holdName(x), x.run && h('span', { class: 'sub' }, `, ${x.mine ? 'you' : x.team_app ? 'team app' : who(x)}`))),
      xs.length > most && h('span', { class: 'sub' }, `and ${xs.length - most} more`)];
  };
  const missing = sum(nodes.filter(open), (n) => (n.holds || []).filter((x) => x.state === 'running' && !x.use).length);
  return [
    table(['Machine', 'State', 'CPUs', 'Memory', ...(some ? ['GPUs'] : []), 'Runs'], nodes.map((n) => [
      h('div', {}, machineLink(n), h('small', {}, platform(n.info))), h('div', {}, state(n.state), h('small', {}, !open(n) && about(n))),
      cell(n, 'cpus', round), cell(n, 'memory', size, sizeOf), ...(some ? [gpuCell(n)] : []), h('div', {}, runs(n)),
    ]), { label: 'Load of each machine', wide: true, look: 'load' }),
    missing > 0 && h('p', { class: 'hint' }, `${count(missing, 'run')} ${missing === 1 ? 'is' : 'are'} not measured yet, so more may be in use than this shows.`),
  ];
}
