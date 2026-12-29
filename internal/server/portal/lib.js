// Small helpers that all pages share.

// h builds an element. Whatever comes from the server is added as text and is
// never read as markup.
export function h(tag, props = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'style') for (const [p, x] of Object.entries(v)) el.style.setProperty(p, x);
    else if (k === 'value') el.value = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(9).filter((x) => x !== null && x !== undefined && x !== false));
  return el;
}

// svg does the same for drawings.
export function svg(tag, props = {}, ...kids) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(props)) el.setAttribute(k, v);
  el.append(...kids);
  return el;
}

export class ApiError extends Error {
  constructor(status, body) {
    super(body.error || `the server answered with status ${status}`);
    this.status = status;
    this.field = body.field;
  }
}

// api calls the server. It throws ApiError if the server refuses, and another
// error if there was no answer. A Blob is sent as it is.
export async function api(method, path, body, options = {}) {
  const resp = await fetch('/api/v1' + path, {
    method,
    cache: 'no-store',
    ...options,
    headers: { ...(body && !(body instanceof Blob) && { 'Content-Type': 'application/json' }), ...options.headers },
    body: body instanceof Blob ? body : body && JSON.stringify(body),
  });
  if (resp.ok) return resp.status === 204 ? null : resp.json();
  const error = new ApiError(resp.status, await resp.json().catch(() => ({})));
  if (resp.status === 401 && path !== '/sign-in' && path !== '/whoami') dispatchEvent(new Event('signed-out'));
  if (resp.status === 403) dispatchEvent(new Event('refused'));
  throw error;
}

export const path = (...parts) => '/' + parts.map(encodeURIComponent).join('/');

export const final = (s) => ['succeeded', 'failed', 'cancelled'].includes(s);
export const title = (r) => r.spec.name || r.spec.image.split('/').pop();

// Words and numbers.

const units = { KiB: 2 ** 10, MiB: 2 ** 20, GiB: 2 ** 30, TiB: 2 ** 40 };
export function bytes(text) {
  const m = /^([\d.]+)(\D*)$/.exec(text ?? '');
  return m ? Number(m[1]) * (units[m[2]] || 1) : 0;
}
export function size(b) {
  if (typeof b === 'string') b = bytes(b);
  for (const [name, n] of Object.entries(units).reverse()) if (b >= n) return `${round(b / n)} ${name}`;
  return `${b} B`;
}
// sizeOf drops the unit of the first of two sizes if both have the same.
export function sizeOf(a, b) {
  const [x, y] = [size(a), size(b)], unit = y.slice(y.indexOf(' '));
  return `${x.endsWith(unit) ? x.slice(0, -unit.length) : x} of ${y}`;
}
export const round = (n) => String(Math.round(n * 10) / 10);
export const cpus = (n) => (Math.round(n * 100) / 100 === 1 ? '1 CPU' : `${Math.round(n * 100) / 100} CPUs`);
export const gpus = (n) => (n === 1 ? '1 GPU' : `${n} GPUs`);
export const allGpus = (n) => (n === 1 ? 'The GPU is' : n === 2 ? 'Both GPUs are' : `All ${n} GPUs are`);
export const count = (n, one, many = one + 's') => `${n.toLocaleString()} ${n === 1 ? one : many}`;
export const sentence = (s) => (s ? s[0].toUpperCase() + s.slice(1) : '');

// kind says what sort of GPU one is.
export const kind = (g) => g.model + (bytes(g.memory) ? `, ${size(g.memory)}` : '');

// needs is what a run, or an app of the catalog, reserves.
export const needs = (s) => [cpus(s.cpus), size(s.memory), s.gpus && gpus(s.gpus)].filter(Boolean).join(', ');

export function duration(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
}

// ago, since and until show times that keep moving.
function moving(at, kind) {
  const d = new Date(at);
  const el = h('time', { datetime: d.toISOString(), title: d.toLocaleString(), 'data-kind': kind });
  tell(el);
  return el;
}
function tell(el) {
  const ms = Date.now() - new Date(el.dateTime);
  let text = duration(el.dataset.kind === 'until' ? -ms : ms);
  if (el.dataset.kind === 'ago') text = ms < 5000 ? 'just now' : text.split(' ')[0] + ' ago';
  if (el.textContent !== text) el.textContent = text;
}
setInterval(() => document.querySelectorAll('time[data-kind]').forEach(tell), 1000);
export const ago = (at) => moving(at, 'ago');
export const since = (at) => moving(at, 'since');
export const until = (at) => moving(at, 'until');
// clock is a time of the last day or so.
export function clock(at) {
  const d = new Date(at), time = d.toLocaleTimeString([], { timeStyle: 'short' }), days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
  return h('time', { datetime: d.toISOString(), title: d.toLocaleString() }, days === 0 ? time : days === 1 ? `Yesterday ${time}` : days === -1 ? `tomorrow ${time}` : d.toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }));
}
// on is a time of the next days, within a sentence.
export function on(at) {
  const d = new Date(at), time = d.toLocaleTimeString([], { timeStyle: 'short' }), days = Math.round((new Date(d).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5);
  const text = days === 0 ? `today at ${time}` : days === 1 ? `tomorrow at ${time}` : days > 1 && days < 7 ? `on ${d.toLocaleDateString([], { weekday: 'long' })} at ${time}` : `on ${d.toLocaleDateString([], { dateStyle: 'medium' })} at ${time}`;
  return h('time', { datetime: d.toISOString(), title: d.toLocaleString() }, text);
}
export const day = (at) => h('time', { datetime: at, title: new Date(at).toLocaleString() }, new Date(at).toLocaleDateString([], { dateStyle: 'medium' }));
export const moment = (at) => h('time', { datetime: at }, new Date(at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }));

// Parts of pages.

const shapes = { // 14 by 14. The shape differs too, not only the color.
  queued: ['wait', 'M7 1.5a5.5 5.5 0 1 0 0 11a5.5 5.5 0 0 0 0-11M7 4v3.2l2 1.3'],
  assigned: ['live', 'M7 1.5a5.5 5.5 0 1 0 0 11'],
  preparing: ['live', 'M7 1.5a5.5 5.5 0 1 0 0 11'],
  running: ['live solid', 'M3.5 2v10l8-5z'],
  stopping: ['wait', 'M3 3h8v8H3z'],
  succeeded: ['good', 'M2 7.5l3.5 3.5L12 3.5'],
  failed: ['bad', 'M3 3l8 8M11 3l-8 8'],
  cancelled: ['wait', 'M2.5 7h9'],
  unreachable: ['warn', 'M7 2L13 12H1zM7 6v2.7M7 10.3v.2'],
  ready: ['good', 'M2 7.5l3.5 3.5L12 3.5'],
  draining: ['wait', 'M7 2v8M3.5 6.8L7 10.3l3.5-3.5'],
  paused: ['wait', 'M4.5 2.5v9M9.5 2.5v9'],
  problem: ['bad', 'M7 2L13 12H1zM7 6v2.7M7 10.3v.2'],
  offline: ['warn', 'M3 3l8 8M11 3l-8 8'],
};
const words = { assigned: 'starting', preparing: 'getting ready', queued: 'waiting' };
export const stateWord = (name) => words[name] || name;
export function state(name, text = sentence(stateWord(name))) {
  const [look, d] = shapes[name] || shapes.queued;
  return h('span', { class: `state ${look}` }, svg('svg', { viewBox: '0 0 14 14', 'aria-hidden': 'true' }, svg('path', { d })), text);
}

// bar draws what is used of a limit, in the color of what it is about.
export function bar(used, limit, label, about) {
  const part = (name, n) => n > 0 && h('span', { class: name, style: { 'flex-grow': (100 * n) / Math.max(limit, used) } });
  return h('span', { class: `bar ${about}`, role: 'img', 'aria-label': label, title: label }, part('used', used), part('free', limit - used));
}

export function table(heads, rows, { label, empty = 'Nothing here yet.', wide, look } = {}) {
  if (!rows.length) return h('p', { class: 'empty' }, empty);
  return h('div', { class: 'scroll' }, h('table', { 'aria-label': label, class: [wide && 'wide', look].filter(Boolean).join(' ') || null },
    h('thead', {}, h('tr', {}, heads.map((x) => h('th', { scope: 'col' }, x || h('span', { class: 'hidden' }, 'Actions'))))),
    h('tbody', {}, rows.map((r) => h('tr', {}, r.map((c, i) => h(i ? 'td' : 'th', i ? { 'data-head': heads[i] } : { scope: 'row' }, c)))))));
}

export const button = (text, onclick, props = {}) => h('button', { type: 'button', onclick, ...props }, text);

export function copyable(text) {
  const b = button('Copy', async () => {
    try {
      await navigator.clipboard.writeText(text);
      b.textContent = 'Copied';
    } catch {
      getSelection().selectAllChildren(code);
      b.textContent = 'Selected';
    }
    setTimeout(() => (b.textContent = 'Copy'), 2000);
  });
  const code = h('code', {}, text);
  return h('div', { class: 'copyable' }, code, b);
}

// field is one labelled input of a form.
let ids = 0;
export function field(label, input, hint) {
  const id = `f${++ids}`;
  const about = h('p', { class: 'hint', id: id + 'h' }, hint);
  const error = h('p', { class: 'error', id: id + 'e', hidden: true });
  input.id = id;
  input.setAttribute('aria-describedby', hint ? id + 'h ' + id + 'e' : id + 'e');
  const box = input.type === 'checkbox'
    ? h('div', { class: 'field check' }, input, h('label', { for: id }, label), hint && about, error)
    : h('div', { class: 'field' }, h('label', { for: id }, label), input, hint && about, error);
  box.input = input;
  box.fail = (message) => {
    error.textContent = message ? `${label}: ${message}` : '';
    error.hidden = !message;
    input.toggleAttribute('aria-invalid', Boolean(message));
  };
  return box;
}

// whole reads a number of things from a form. Empty means none.
export function whole(name, text) {
  if (!/^\d*$/.test(text.trim())) throw Object.assign(new Error('must be a whole number'), { field: name });
  return Number(text);
}

// variables reads one NAME=value per line.
export function variables(text) {
  return Object.fromEntries(text.split('\n').filter((x) => x.trim()).map((line) => {
    const at = line.indexOf('=');
    if (at < 1) throw Object.assign(new Error(`“${line}” has no “=”`), { field: 'env' });
    return [line.slice(0, at).trim(), line.slice(at + 1)];
  }));
}

// gpuFields ask for GPUs. The number comes separately, because it stands next
// to the CPUs.
export function gpuFields(nodes, { gpus = 0, gpu_model = '', gpu_memory = '' } = {}) {
  const there = nodes.flatMap((n) => n.info.gpus || []).filter((g) => !g.kept);
  if (!there.length && !gpus) return { number: null, details: [] };
  const input = (name, value) => h('input', { name, value, spellcheck: 'false', autocomplete: 'off', placeholder: 'Any' });
  const models = [...new Set([...there.map((g) => g.model), gpu_model].filter(Boolean))].sort();
  return {
    number: field('GPUs', h('input', { name: 'gpus', value: String(gpus), inputmode: 'numeric', autocomplete: 'off' })),
    details: [
      field('GPU model', h('select', { name: 'gpu_model' }, h('option', { value: '' }, 'Any'), models.map((m) => h('option', { selected: m === gpu_model }, m)))),
      field('Memory of each GPU', input('gpu_memory', bytes(gpu_memory) ? gpu_memory : ''), there.some((g) => g.shares_memory)
        ? 'At least this much. Where GPUs use the memory of their machine, this is reserved there, on top of the memory above.' : 'At least this much.'),
    ],
  };
}

// form shows what the server objects to next to the field it is about.
export function form({ fields, submit, action, cancel, careful, look = 'main' }) {
  const error = h('p', { class: 'error', role: 'alert', hidden: true });
  const go = h('button', { type: 'submit', class: look }, action);
  const all = fields.flat(9).flatMap((f) => (f.input ? [f] : [...f.querySelectorAll('.field')].filter((x) => x.input)));
  return h('form', {
    onsubmit: async (e) => {
      e.preventDefault();
      if (go.disabled) return;
      go.disabled = true;
      error.hidden = true;
      all.forEach((f) => f.fail(''));
      try {
        await submit(Object.fromEntries(all.map(({ input }) => [input.name, input.type === 'checkbox' ? input.checked : input.value])));
      } catch (e) {
        const at = e.field && all.find((f) => f.input.name === e.field);
        if (at) {
          at.closest('details')?.setAttribute('open', '');
          at.fail(e.message);
          at.input.focus();
        } else {
          error.textContent = e instanceof ApiError ? sentence(e.message) + '.' : 'The server does not answer. Try again in a moment.';
          error.hidden = false;
        }
      }
      go.disabled = false;
    },
  }, fields, error, h('div', { class: 'buttons' }, go, cancel && button('Cancel', cancel, { autofocus: careful })));
}

export function dialog(title, ...content) {
  const d = h('dialog', { 'aria-label': title, onclose: () => d.remove() }, h('h2', {}, title), ...content);
  document.body.append(d);
  d.showModal();
  return d;
}

// ask makes sure before doing something that cannot simply be undone. If it is
// careful, pressing Enter once more by mistake does nothing.
export function ask(title, text, action, act, { careful } = {}) {
  const d = dialog(title, h('p', {}, text), form({
    fields: [], action, careful, cancel: () => d.close(),
    submit: async () => { await act(); d.close(); },
  }));
}

export function show(title, ...content) {
  const d = dialog(title, ...content, h('div', { class: 'buttons' }, button('Done', () => d.close(), { class: 'main' })));
}

// isHere tells whether the address of this page means something else on every machine.
export const isHere = () => ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname);

// onlyHere warns that such an address is of no use on other machines.
export function onlyHere() {
  return isHere() && h('p', { class: 'hint' }, `${location.hostname} always means the machine one is at. Anywhere else, put the server’s name or address in its place.`);
}

// live shows data and keeps it current for as long as the page is open. The
// page changes only when the data does, so reading and typing are not
// disturbed.
export function live(signal, load, render, { every = 3000, until } = {}) {
  const region = h('div', { class: 'live', 'aria-busy': 'true' });
  let shown, timer, busy, again;
  region.ready = new Promise((done) => (region.shown = done)); // When there is something to see.
  async function tick() {
    if (signal.aborted) return;
    if (busy) { again = true; return; }
    clearTimeout(timer);
    busy = true;
    let data, done;
    try {
      data = await load({ signal });
      if (signal.aborted) return;
      document.getElementById('offline').hidden = true;
      const now = JSON.stringify(data), sel = getSelection();
      if (now !== shown && !(sel.type === 'Range' && region.contains(sel.anchorNode))) {
        shown = now;
        const key = region.contains(document.activeElement) && document.activeElement.dataset.key;
        region.replaceChildren(...[render(data)].flat(9).filter(Boolean));
        if (key) region.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus();
      }
      done = until?.(data) && now === shown;
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.status < 500) {
        region.replaceChildren(h('p', { class: 'empty' }, e.status === 404 ? 'This does not exist, or you may not see it.' : sentence(e.message) + '.'));
        done = true;
      } else {
        document.getElementById('offline').hidden = false;
      }
    } finally {
      busy = false;
      region.shown();
      region.removeAttribute('aria-busy');
    }
    if (again) { again = false; return tick(); }
    if (!done) timer = setTimeout(tick, document.hidden ? 20000 : every);
  }
  document.addEventListener('visibilitychange', () => document.hidden || tick(), { signal });
  tick();
  region.refresh = tick;
  return region;
}
