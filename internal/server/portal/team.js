// Team apps: those that belong to a project, and that all its members can open.
import { h, api, path, bytes, needs, size, count, sentence, state, ago, moment, button, ask, live, field, form, dialog, copyable, gpuFields, whole, variables } from './lib.js';

const looks = { running: 'ready', starting: 'preparing', waiting: 'queued', stopping: 'stopping', stopped: 'paused', unreachable: 'unreachable' };
export const teamState = (t) => state(looks[t.state], sentence(t.state));

const address = (name, to) => `/open/${encodeURIComponent(name)}${to ? `?to=${encodeURIComponent(to)}` : ''}`;
const openTeam = (t) => h('a', { class: 'button main', href: address(t.name), target: '_blank', rel: 'noopener', 'data-key': t.name + 'to', 'aria-label': `Open ${t.title}` }, 'Open');

export function teamCards(apps) {
  return h('div', { class: 'cards' }, apps.map((t) => h('article', { class: 'card' },
    h('h3', {}, t.title), h('p', {}, t.description),
    h('p', { class: 'num' }, teamState(t), h('span', {}, t.can_open ? `For ${t.project}` : `Only for members of ${t.project}`)),
    h('div', { class: 'buttons' }, t.can_open && (t.state === 'running' ? openTeam(t) : t.state !== 'stopped' && h('a', { class: 'button', href: `#/open/${t.name}`, 'data-key': t.name + 'to', 'aria-label': `Wait for ${t.title}` }, 'Wait for it')),
      t.manage && h('a', { class: t.can_open ? 'button plain' : 'button', href: `#/team/${t.name}`, 'data-key': t.name + 'tm', 'aria-label': `Manage ${t.title}` }, 'Manage')))));
}

// openPage is where links to an app of a team lead if it cannot be opened just
// then. It goes on to the app by itself, except when it has only just come
// back from there.
export function openPage({ signal, args: [name], query }) {
  const to = query.get('to') || '';
  let go = query.get('wait') !== '1';
  return h('div', { class: 'sign-in' }, live(signal, (o) => api('GET', path('team-apps', name), null, o), (t) => {
    document.title = `${t.title} – CompuFab`;
    const ready = t.can_open && t.state === 'running';
    if (ready && go) location.replace(address(name, to));
    go = !ready;
    return [
      h('h1', {}, t.title), h('p', {}, t.description),
      !t.can_open ? h('p', {}, `Only members of the project ${t.project} can open it.`)
        : ready ? h('div', { class: 'buttons' }, h('a', { class: 'button main', href: address(name, to), 'data-key': 'open' }, 'Open'))
          : [h('p', { class: 'now' }, teamState(t), t.reason && h('span', {}, sentence(t.reason))), h('p', { class: 'hint' }, t.state === 'stopped' ? 'Ask an administrator when it will be back.' : 'It opens here by itself once it can be used.')],
      h('p', {}, h('a', { href: '#/apps', 'data-key': 'apps' }, 'See all apps')),
    ];
  }, { every: 1500 }));
}

const input = (name, props) => h('input', { name, spellcheck: 'false', autocomplete: 'off', autocapitalize: 'none', ...props });

// secretsField asks for variables that nobody can read again. Those that there
// are show only their names.
function secretsField(there) {
  const rows = h('div', { class: 'secrets' }), error = h('p', { class: 'error', hidden: true }), removed = new Set();
  const add = (known) => {
    const name = h('input', { 'aria-label': 'Name of the variable', placeholder: 'ADMIN_PASSWORD', value: known, readonly: Boolean(known), spellcheck: 'false', autocomplete: 'off' });
    const value = h('input', { type: 'password', 'aria-label': known ? `New value of ${known}` : 'Value', placeholder: known ? 'Unchanged' : 'Value', autocomplete: 'new-password' });
    const row = h('div', {}, name, value, button('Remove', () => { if (known) removed.add(known); row.remove(); }, { 'aria-label': `Remove ${known || 'this variable'}` }));
    row.read = () => [name.value.trim(), value.value, known];
    rows.append(row);
    return name;
  };
  there.forEach(add);
  const box = h('fieldset', { class: 'field' }, h('legend', {}, 'Secret variables'), h('p', { class: 'hint' }, 'Such as passwords. Nobody can read them here again, only replace them. The machine that runs the app gets them.'),
    rows, h('div', {}, button('Add a secret', () => add().focus())), error);
  box.input = {
    name: 'secrets', type: 'secrets', focus: () => [...rows.children].flatMap((r) => { const [name, value, known] = r.read(); return known || name && value ? [] : r.children[name ? 1 : 0]; })[0]?.focus(),
    get value() {
      const secrets = {};
      for (const row of rows.children) {
        const [name, value, known] = row.read();
        if (value) secrets[name] = value;
        else if (name && !known) throw Object.assign(new Error(`${name} has no value`), { field: 'secrets' });
      }
      return { secrets, remove_secrets: [...removed].filter((x) => !(x in secrets)) };
    },
  };
  box.fail = (message) => { error.textContent = sentence(message); error.hidden = !message; };
  return box;
}

// settingsFields show what an app has now. Only what differs from its template
// t is sent, so that the rest follows the catalog.
function settingsFields(t, nodes, s = {}, secrets = []) {
  const now = { cpus: s.cpus || t.cpus, memory: s.memory || t.memory, disk: s.disk || t.disk, gpus: s.gpus ?? t.gpus ?? 0, gpu_model: s.gpu_model ?? t.gpu_model ?? '', gpu_memory: s.gpu_memory ?? t.gpu_memory ?? '' };
  const gpu = gpuFields(nodes, now), own = Object.keys(t.env || {});
  const fields = [
    field('Title', input('title', { value: s.title, placeholder: t.title }), 'What people call it.'),
    h('div', { class: 'pair' }, field('CPUs', input('cpus', { value: now.cpus, inputmode: 'decimal' })), field('Memory', input('memory', { value: now.memory })), field('Disk space', input('disk', { value: now.disk })), gpu.number),
    gpu.number && h('details', { open: Boolean(now.gpu_model || bytes(now.gpu_memory)) }, h('summary', {}, 'Which GPUs'), gpu.details),
    field('Variables', h('textarea', { name: 'env', rows: 3, spellcheck: 'false', value: Object.entries(s.env || {}).map(([k, v]) => `${k}=${v}`).join('\n') }),
      `One NAME=value per line.${own.length ? ` They are added to those of the catalog: ${own.join(', ')}.` : ''}`),
    secretsField(secrets),
    t.workspace && field('It keeps files', input('files', { type: 'checkbox', checked: !s.no_files }), `What it saves in ${t.workspace} is still there when it starts again. Its files are on one machine, so it can run only there.`),
  ].flat().filter(Boolean);
  const read = (v) => {
    const n = Number(v.cpus);
    if (!(n > 0)) throw Object.assign(new Error('must be a number above 0'), { field: 'cpus' });
    const out = { title: v.title.trim() || undefined, no_files: v.files === false || undefined, env: variables(v.env) };
    if (n !== t.cpus) out.cpus = n;
    for (const k of ['memory', 'disk']) if (v[k].trim() && !same(v[k], t[k])) out[k] = v[k].trim();
    if (gpu.number) {
      const g = whole('gpus', v.gpus);
      if (g !== (t.gpus || 0)) out.gpus = g;
      if (v.gpu_model !== (t.gpu_model || '')) out.gpu_model = v.gpu_model;
      if (!same(v.gpu_memory.trim() || '0', t.gpu_memory || '0')) out.gpu_memory = v.gpu_memory.trim() || '0';
    }
    return out;
  };
  return { fields, read };
}
const same = (a, b) => a.trim() === b || bytes(a.trim()) > 0 && bytes(a.trim()) === bytes(b) || a === '0' && !bytes(b);

const onlyAdmins = () => [h('h1', {}, 'Only for administrators'), h('p', {}, h('a', { href: '#/apps' }, 'See the apps there are'))];

export async function addTeamPage({ signal, user, args: [name] }) {
  if (user.role !== 'admin') return onlyAdmins();
  const [templates, projects, nodes, apps] = await Promise.all(['/templates', '/projects', '/nodes', '/team-apps'].map((p) => api('GET', p, null, { signal })));
  const t = templates.find((x) => x.name === name);
  if (!t) return [h('h1', {}, 'This app is not in the catalog'), h('p', {}, h('a', { href: '#/apps' }, 'See the apps there are'))];
  const { fields, read } = settingsFields(t, nodes);
  const called = field('Name', input('name', { required: true, value: apps.some((x) => x.name === name) ? '' : name.slice(0, 40), pattern: '[a-z0-9\\-]{1,40}' }), 'It cannot be changed later.');
  const hint = called.querySelector('.hint'), tell = () => (hint.textContent = `Lowercase letters, digits and dashes. It cannot be changed later, because it is part of the address: ${location.origin}/open/${called.input.value.trim() || 'NAME'}`);
  called.input.addEventListener('input', tell);
  tell();
  return h('div', { class: 'narrow' },
    h('div', {}, h('h1', {}, `${t.title} for a team`), h('p', { class: 'lead' }, 'All members of a project can open it. It runs all the time, starts again by itself, and keeps its address. What it needs stays reserved.')),
    form({
      fields: [called, field('Project', h('select', { name: 'project' }, projects.map((p) => h('option', { selected: p.name === 'default' }, p.name))), 'Its members can open the app. The project’s limits count.'), ...fields],
      action: 'Add team app', cancel: () => (location.hash = '#/apps'),
      submit: async (v) => {
        const made = await api('POST', '/team-apps', { name: v.name.trim(), project: v.project, template: t.name, ...read(v), secrets: v.secrets.secrets });
        location.hash = `#/team/${made.name}`;
      },
    }));
}

function facts(t) {
  const m = t.manage, s = m.spec, env = Object.keys(s.env || {});
  const rows = {
    App: `${m.template}, version ${m.version}`,
    Project: t.project,
    Reserved: `${needs(s)}, ${size(s.disk)} of disk`,
    Machine: m.node && h('a', { href: `#/machines/${encodeURIComponent(m.node)}`, 'data-key': 'node' }, m.node),
    Files: !s.workspace ? 'It keeps none' : m.files_on ? [bytes(m.files_size) ? `${size(m.files_size)}, only on ` : 'Only on ', h('a', { href: `#/machines/${encodeURIComponent(m.files_on)}`, 'data-key': 'files' }, m.files_on)] : 'None yet',
    Variables: env.length > 0 && h('code', {}, env.join(', ')),
    'Secret variables': m.secrets?.length > 0 && h('code', {}, m.secrets.join(', ')),
    'Ready since': t.ready_at && t.state === 'running' && moment(t.ready_at),
    'Last ended': m.last_end_at && [ago(m.last_end_at), `: ${m.last_end}`],
    Added: [moment(m.created_at), ` by ${m.created_by}`],
    Image: h('code', {}, s.image),
  };
  return h('dl', { class: 'facts' }, Object.entries(rows).map(([k, v]) => v && h('div', { class: k === 'Image' && s.image.length > 28 && 'whole' }, h('dt', {}, k), h('dd', {}, v))));
}

// versions offers the newest version of the app, and the one before.
function versions(t, refresh) {
  const m = t.manage, change = (version) => () => api('PATCH', path('team-apps', t.name), { version }).then(refresh);
  const pause = t.state === 'stopped' ? '' : ' It stops, and starts again with the other version, which takes a moment.';
  const newer = m.latest > m.version, back = m.previous && m.previous !== m.version && !(newer && m.previous === m.latest);
  if (!newer && !back) return !m.latest && h('p', { class: 'hint' }, 'This app is not in the catalog any more. It goes on as it is.');
  return h('section', { class: `panel${newer ? '' : ' calm'}`, 'aria-label': 'Version' },
    h('h2', {}, newer ? `Version ${m.latest} is in the catalog` : `Version ${m.version}`),
    h('p', {}, newer ? `This one uses version ${m.version}, and goes on with it until you update.` : `Before that, it was version ${m.previous}. If something does not work now, you can go back.`),
    h('div', { class: 'buttons' },
      newer && button('Update', () => ask(`Update ${t.title}?`, `From version ${m.version} to ${m.latest}.${pause} Its files stay as they are.`, 'Update', change(m.latest)), { class: 'main', 'data-key': 'update' }),
      back && button(`Go back to version ${m.previous}`, () => ask(`Go back to version ${m.previous}?`, `${pause} Its files stay as they are now, also if version ${m.version} has changed them.`.trim(), 'Go back', change(m.previous)), { 'data-key': 'back' })));
}

function remove(t) {
  const m = t.manage, gone = () => (location.hash = '#/apps');
  if (!m.files_on) return ask(`Remove ${t.title}?`, 'It stops, and its address does not work any more.', 'Remove team app', () => api('DELETE', path('team-apps', t.name)).then(gone), { careful: true });
  const d = dialog(`Remove ${t.title}?`,
    h('p', {}, `It stops, and its files on ${m.files_on}${bytes(m.files_size) ? ` (${size(m.files_size)})` : ''} are deleted for good. CompuFab has no copy of them.`),
    form({
      fields: [field(`To confirm, type ${t.name}`, input('confirm', {}))], action: 'Remove it and its files', cancel: () => d.close(),
      submit: async (v) => {
        if (v.confirm.trim() !== t.name) throw Object.assign(new Error('this is not its name'), { field: 'confirm' });
        await api('DELETE', path('team-apps', t.name) + '?files=delete');
        d.close();
        gone();
      },
    }));
}

function actions(t, refresh) {
  const post = (what) => () => api('POST', path('team-apps', t.name, what)).then(refresh);
  return h('div', { class: 'buttons' },
    button('Remove', () => remove(t), { 'data-key': 'remove' }),
    t.state === 'stopped' ? button('Start', post('start'), { class: 'main', 'data-key': 'stop' })
      : button('Stop', () => ask(`Stop ${t.title}?`, 'Nobody can use it until you start it again. It keeps its files and its address.', 'Stop team app', post('stop')), { 'data-key': 'stop' }),
    h('a', { class: 'button', href: `#/team/${t.name}/settings`, 'data-key': 'settings' }, 'Settings'),
    t.can_open && t.state === 'running' && openTeam(t));
}

async function settingsPage(name, signal) {
  const [app, nodes] = await Promise.all([api('GET', path('team-apps', name), null, { signal }), api('GET', '/nodes', null, { signal })]);
  const m = app.manage, t = (await api('GET', path('templates', m.template), null, { signal })).find((x) => x.version === m.version);
  const { fields, read } = settingsFields(t, nodes, m.settings, m.secrets);
  const back = () => (location.hash = `#/team/${name}`);
  return h('div', { class: 'narrow' },
    h('div', {}, h('h1', {}, `Settings of ${app.title}`), h('p', { class: 'lead' }, app.state === 'stopped' ? 'They count once it is started again.' : 'If something changes for the app, it stops and starts again at once, which takes a moment. Its files stay as they are.')),
    form({ fields, action: 'Save', cancel: back, submit: async (v) => { await api('PATCH', path('team-apps', name), { settings: read(v), ...v.secrets }); back(); } }));
}

export function teamPage({ signal, user, args: [name, part] }) {
  if (user.role !== 'admin') return onlyAdmins();
  if (part === 'settings') return settingsPage(name, signal);
  const region = live(signal, (o) => api('GET', path('team-apps', name), null, o), (t) => {
    const m = t.manage, refresh = () => region.refresh();
    document.title = `${t.title} – CompuFab`;
    return [
      h('p', { class: 'back' }, h('a', { href: '#/apps', 'data-key': 'all' }, 'All apps')),
      h('div', { class: 'title' }, h('div', {}, h('h1', {}, t.title), h('p', { class: 'sub' }, `A team app for ${t.project}`)), actions(t, refresh)),
      h('p', { class: 'now' }, teamState(t), t.reason ? h('span', {}, sentence(t.reason)) : m.restarts > 0 && h('span', {}, `Has started again ${count(m.restarts, 'time')} by itself`)),
      t.can_open ? copyable(location.origin + address(t.name)) : h('p', { class: 'hint' }, `Only members of ${t.project} can open it, and you are not one.`),
      versions(t, refresh),
      facts(t),
      m.run && h('p', {}, h('a', { href: `#/runs/${m.run}`, 'data-key': 'log' }, 'See its output')),
    ];
  }, { every: 1500 });
  return region;
}
