// Apps: the ones that run, the catalog, launching, and the places for files.
import { h, api, path, needs, size, count, sentence, state, ago, until, title, button, ask, table, live, field, form, dialog, gpuFields, whole, variables } from './lib.js';
import { teamCards } from './team.js';

const input = (name, props) => h('input', { name, spellcheck: 'false', autocomplete: 'off', autocapitalize: 'none', ...props });

// appState says "ready" only once the app answers.
export function appState(r) {
  if (r.state !== 'running') return state(r.state);
  return r.app?.ready ? state('ready') : state('preparing');
}

export const openButton = (r) => h('a', { class: 'button main', href: `/open/${encodeURIComponent(r.id)}`, target: '_blank', rel: 'noopener', 'data-key': r.id + 'o', 'aria-label': `Open ${title(r)}` }, 'Open');

// stopsSoon warns before an app that nobody uses is stopped, and before the
// owner of a machine takes it back.
export function stopsSoon(r, refresh) {
  if (r.stops_at) {
    return h('div', { class: 'notice', role: 'status' },
      h('p', {}, h('a', { href: `#/runs/${r.id}` }, title(r)), ' stops in ', until(r.stops_at), `, because the owner of ${r.node} takes that machine back. `,
        r.spec.app && 'Save your work. ', r.spec.on_node_loss === 'rerun' && 'It will start again by itself, there or on another machine.'));
  }
  if (!r.app?.stops_at) return null;
  return h('div', { class: 'notice', role: 'status' },
    h('p', {}, h('a', { href: `#/runs/${r.id}` }, title(r)), ' stops in ', until(r.app.stops_at), ', because nobody is using it.'),
    button('Keep it running', () => api('POST', path('runs', r.id, 'extend')).then(refresh), { 'data-key': r.id + 'k' }));
}

function running(apps, refresh) {
  return table(['App', 'State', 'Files', 'Reserved', 'Started', ''], apps.map((r) => [
    h('div', {}, h('a', { href: `#/runs/${r.id}`, 'data-key': r.id }, title(r)), h('small', { class: 'mono' }, r.id)),
    h('div', { class: 'why' }, appState(r), h('small', {}, r.reason ? sentence(r.reason) : r.node ? `On ${r.node}` : '')),
    r.spec.workspace || 'None', h('span', { class: 'line' }, needs(r.spec)), ago(r.created_at),
    h('div', { class: 'buttons' }, r.app?.ready && openButton(r),
      r.locked_by ? h('span', { class: 'sub' }, 'Locked') : r.state !== 'stopping' && stopButton(r, refresh)),
  ]), { label: 'Your apps', wide: true });
}

export const stopButton = (r, refresh, text = 'Stop') => button(text, () => ask(`Stop ${title(r)}?`,
  r.state === 'queued' ? 'It leaves the line and will not start.' : r.spec.workspace ? `Files in the workspace ${r.spec.workspace} are kept. Anything else in it is lost, and so is what it is computing.` : 'It keeps no files, so everything in it is lost.',
  'Stop app', () => api('POST', path('runs', r.id, 'stop')).then(refresh)), { 'data-key': r.id + 's', 'aria-label': `Stop ${title(r)}` });

function catalog(templates, admin) {
  if (!templates.length) return h('p', { class: 'empty' }, admin ? 'The catalog is empty. Add an app that people can launch.' : 'There are no apps to launch yet. An administrator can add some.');
  return h('div', { class: 'cards' }, templates.map((t) => h('article', { class: 'card' },
    h('h3', {}, t.title), h('p', {}, t.description), h('p', { class: 'num' }, needs(t)),
    h('div', { class: 'buttons' }, h('a', { class: 'button', href: `#/launch/${t.name}`, 'data-key': t.name + 'l', 'aria-label': `Launch ${t.title}` }, 'Launch'),
      admin && h('a', { class: 'button plain', href: `#/team-add/${t.name}`, 'data-key': t.name + 't', 'aria-label': `Add ${t.title} for a team` }, 'For a team'),
      admin && h('a', { class: 'button plain', href: `#/template/${t.name}`, 'data-key': t.name + 'e', 'aria-label': `Edit ${t.title}` }, 'Edit')))));
}

function workspaces(ws, refresh) {
  return table(['Workspace', 'Where', 'Last used', ''], ws.map((w) => [
    w.name,
    h('div', {}, w.nodes.length ? w.nodes.join(', ') : 'Not used yet', h('small', {}, w.note ? sentence(w.note) : w.shared ? 'Shared storage, with your own permissions there' : w.nodes.length ? `${w.size ? `${size(w.size)}, only` : 'Its files are only'} on this machine` : 'The first run that uses it decides where it is kept')),
    w.last_used_at ? ago(w.last_used_at) : '–',
    h('div', { class: 'buttons' }, !w.shared && (w.runs?.length ? h('span', { class: 'sub' }, `Used by ${count(w.runs.length, 'run')}`)
      : button('Delete', () => ask(`Delete ${w.name}?`, 'All files in it are deleted, too. This cannot be undone.', 'Delete workspace', () => api('DELETE', path('workspaces', w.name)).then(refresh)), { 'data-key': w.name + 'w', 'aria-label': `Delete ${w.name}` }))),
  ]), { label: 'Workspaces', empty: 'You have none yet. The first app you launch makes one, called main.', wide: true });
}

export function appsPage({ signal, user }) {
  const admin = user.role === 'admin';
  const region = live(signal, async (o) => {
    const [apps, templates, places, team] = await Promise.all([api('GET', '/runs?apps=1&mine=1&state=unfinished', null, o), api('GET', '/templates', null, o), api('GET', '/workspaces', null, o), api('GET', '/team-apps', null, o)]);
    return { apps, templates, places, team };
  }, ({ apps, templates, places, team }) => {
    const refresh = () => region.refresh();
    return [
      apps.length > 0 && h('h2', {}, 'Yours'), apps.length > 0 && running(apps, refresh),
      team.length > 0 && [h('h2', {}, 'Team apps'), teamCards(team)],
      h('div', { class: 'title' }, h('h2', {}, 'Launch'), admin && h('a', { class: 'button', href: '#/template', 'data-key': 'add' }, 'Add an app')),
      catalog(templates, admin),
      h('div', { class: 'title' }, h('h2', {}, 'Your workspaces'), button('Add a workspace', () => {
        const d = dialog('Add a workspace', h('p', {}, 'A place for files that stay when an app or run ends.'), form({
          fields: [field('Name', input('name', { required: true }), 'Lowercase letters, digits and dashes.')], action: 'Add workspace', cancel: () => d.close(),
          submit: async (v) => { await api('POST', '/workspaces', { name: v.name.trim() }); d.close(); refresh(); },
        }));
      }, { 'data-key': 'ws' })),
      workspaces(places, refresh),
    ];
  }, { every: 2000 });
  return [h('h1', {}, 'Apps'), region];
}

// workspaceField lets people choose where a run finds their files.
export function workspaceField(ws, { first, hint, without }) {
  const names = ws.map((w) => w.name);
  if (first === 'main' && !names.includes('main')) names.unshift('main');
  const blocked = Object.fromEntries(ws.filter((w) => w.note).map((w) => [w.name, true]));
  const none = h('option', { value: first ? 'none' : '' }, 'None');
  const others = names.map((n) => h('option', { value: n, selected: n === first, disabled: blocked[n] }, blocked[n] ? `${n} (needs your user ID)` : n));
  const choice = h('select', { name: 'workspace' }, first ? [others, none] : [none, others]), box = field('Workspace', choice, hint);
  if (without) choice.addEventListener('change', () => (box.querySelector('.hint').textContent = choice.value === 'none' ? without : hint));
  return box;
}

export async function launchPage({ signal, args: [name] }) {
  const [templates, projects, ws, nodes] = await Promise.all(['/templates', '/projects', '/workspaces', '/nodes'].map((p) => api('GET', p, null, { signal })));
  const t = templates.find((x) => x.name === name);
  if (!t) return [h('h1', {}, 'This app is not in the catalog'), h('p', {}, h('a', { href: '#/apps' }, 'See the apps there are'))];
  if (!projects.length) return [h('h1', {}, `Launch ${t.title}`), h('p', { class: 'empty' }, 'You are not in any project yet. An administrator can add you to one.')];
  let key = crypto.randomUUID(); // The same request sent twice starts one app.
  const gpu = gpuFields(nodes, t);
  return h('div', { class: 'narrow', oninput: () => (key = crypto.randomUUID()) },
    h('div', {}, h('h1', {}, `Launch ${t.title}`), h('p', { class: 'lead' }, t.description)),
    form({
      fields: [
        t.workspace && workspaceField(ws, { first: 'main', hint: `Files in ${t.workspace} are kept there when the app ends.`, without: 'Nothing is kept. All files are lost when the app ends.' }),
        h('div', { class: 'pair' }, field('CPUs', input('cpus', { value: t.cpus, inputmode: 'decimal' })), field('Memory', input('memory', { value: t.memory })), gpu.number),
        projects.length > 1 && field('Project', h('select', { name: 'project' }, projects.map((p) => h('option', { selected: p.name === 'default' }, p.name)))),
        h('details', {}, h('summary', {}, 'More options'),
          field('Name', input('name', { placeholder: t.title }), 'Only to recognize it later.'),
          gpu.details,
          field('Disk space', input('disk', { value: t.disk }), 'What it may write, counting the workspace.'),
          field('Stop when unused for', input('idle_after', { value: t.idle_after || '0' }), 'This portal warns you first. 0 means never.'),
          field('Time limit', input('time_limit', { placeholder: 'None' }), 'It is stopped after this long, even if you are using it.')),
      ].filter(Boolean),
      action: 'Launch',
      submit: async (v) => {
        const n = whole('gpus', v.gpus || '');
        const run = await api('POST', path('projects', v.project || projects[0].name, 'apps'), {
          ...(gpu.number && { gpus: n, ...((n || v.gpu_model) && { gpu_model: v.gpu_model }), ...((n || v.gpu_memory.trim()) && { gpu_memory: v.gpu_memory.trim() || 0 }) }),
          template: t.name, workspace: v.workspace, cpus: number('cpus', v.cpus), memory: v.memory.trim(), name: v.name.trim() || undefined,
          disk: v.disk.trim() || undefined, idle_after: v.idle_after.trim() || undefined, time_limit: v.time_limit.trim() || undefined,
        }, { headers: { 'Idempotency-Key': key } });
        location.hash = `#/runs/${run.id}`;
      },
    }));
}

function number(name, text) {
  const n = Number(text);
  if (!(n > 0)) throw Object.assign(new Error('must be a number above 0'), { field: name });
  return n;
}

const lines = (text) => text.split('\n').map((x) => x.trim()).filter(Boolean);

export async function templatePage({ signal, args: [name] }) {
  const t = name ? (await api('GET', path('templates', name), null, { signal }))[0] : { cpus: 1, memory: '1GiB', disk: '5GiB', idle_after: '2h', workspace: '/workspace' };
  const area = (n, rows, value) => h('textarea', { name: n, rows, spellcheck: 'false', value });
  return h('div', { class: 'narrow' },
    h('div', { class: 'title' }, h('div', {}, h('h1', {}, name ? t.title : 'Add an app'), name && h('p', { class: 'sub' }, `Version ${t.version}, ${t.created_by ? `saved by ${t.created_by}` : 'which came with CompuFab'}`)),
      name && button('Remove', () => ask(`Remove ${t.title}?`, 'Nobody can launch it any more. Apps that are running continue.', 'Remove app', () => api('DELETE', path('templates', name)).then(() => (location.hash = '#/apps'))))),
    h('p', { class: 'lead' }, name ? 'Saving makes a new version. Apps that are running keep theirs.' : 'An app is a container image with a web server in it. Only the person who launched one can open it, or the members of a project if it is for a team. So it needs no login of its own.'),
    form({
      fields: [
        !name && field('Name', input('name', { required: true, placeholder: 'rstudio' }), 'Lowercase letters, digits and dashes. It cannot be changed later.'),
        field('Title', input('title', { value: t.title })),
        field('Description', input('description', { value: t.description })),
        field('Container image', input('image', { required: true, value: t.image }), 'Name an exact version, so that everyone gets the same.'),
        field('Command', area('command', 5, (t.command || []).join('\n')), 'One argument per line. Leave it empty to run what the image does by itself. The app should listen on 127.0.0.1.'),
        field('Variables', area('env', 2, Object.entries(t.env || {}).map(([k, v]) => `${k}=${v}`).join('\n')), 'One NAME=value per line.'),
        h('div', { class: 'pair' }, field('Port', input('port', { required: true, value: t.port, inputmode: 'numeric' })), field('First page', input('open', { value: t.open, placeholder: '/' })), field('Ready check', input('ready', { value: t.ready, placeholder: '/' }))),
        h('p', { class: 'hint' }, 'It counts as ready once the address of the ready check answers without an error.'),
        field('Directory for files', input('workspace', { value: t.workspace }), 'People’s workspaces appear here. Leave it empty if the app keeps no files.'),
        h('div', { class: 'pair' }, field('CPUs', input('cpus', { value: t.cpus, inputmode: 'decimal' })), field('Memory', input('memory', { value: t.memory })), field('Disk space', input('disk', { value: t.disk }))),
        h('div', { class: 'pair' }, field('GPUs', input('gpus', { value: t.gpus, inputmode: 'numeric', placeholder: 'None' })), field('GPU model', input('gpu_model', { value: t.gpu_model, placeholder: 'Any' })), field('Memory of each', input('gpu_memory', { value: t.gpu_memory, placeholder: 'Any' }))),
        field('Stop when unused for', input('idle_after', { value: t.idle_after || '0' }), '0 means never. This and the sizes can be changed at launch.'),
        field('Paths that do not count as use', area('background', 2, (t.background || []).join('\n')), 'One per line. Some pages save something every few seconds, even with nobody there. Without their paths here, such an app never counts as unused while it is open.'),
      ].filter(Boolean),
      action: name ? 'Save new version' : 'Add app', cancel: () => (location.hash = '#/apps'),
      submit: async (v) => {
        await api('PUT', path('templates', name || v.name.trim()), {
          title: v.title.trim(), description: v.description.trim(), image: v.image.trim(), command: lines(v.command), env: variables(v.env),
          port: number('port', v.port), open: v.open.trim(), ready: v.ready.trim(), workspace: v.workspace.trim(),
          cpus: number('cpus', v.cpus), memory: v.memory.trim(), disk: v.disk.trim(), idle_after: v.idle_after.trim() || '0',
          gpus: whole('gpus', v.gpus), gpu_model: v.gpu_model.trim() || undefined, gpu_memory: v.gpu_memory.trim() || undefined, background: lines(v.background),
        });
        location.hash = '#/apps';
      },
    }));
}
