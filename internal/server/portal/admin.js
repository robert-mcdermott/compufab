// Projects, people, the audit log, and one's own account.
import { h, api, path, bar, bytes, size, round, count, sentence, moment, ago, button, copyable, show, ask, dialog, table, live, field, form, whole, onlyHere } from './lib.js';

const input = (name, props) => h('input', { name, spellcheck: 'false', autocomplete: 'off', autocapitalize: 'none', ...props });

function openForm(title, about, options) {
  const d = dialog(title, about && h('p', {}, about), form({ ...options, cancel: () => d.close(), submit: async (v) => { await options.submit(v); d.close(); } }));
}

const limits = (q = {}) => [
  h('div', { class: 'pair' },
    field('CPUs', input('cpus', { value: q.cpus || '', inputmode: 'decimal', placeholder: 'No limit' })),
    field('Memory', input('memory', { value: q.memory && bytes(q.memory) ? q.memory : '', placeholder: 'No limit' })),
    field('GPUs', input('gpus', { value: q.gpus || '', inputmode: 'numeric', placeholder: 'No limit' })),
    field('Runs', input('runs', { value: q.runs || '', inputmode: 'numeric', placeholder: 'No limit' }))),
];
const quota = (v) => ({ cpus: Number(v.cpus) || 0, memory: v.memory.trim() || 0, gpus: whole('gpus', v.gpus), runs: Number(v.runs) || 0 });

export function projectsPage({ signal, user }) {
  const admin = user.role === 'admin';
  const use = (used, limit, text, about) => (limit
    ? h('div', { class: 'meter' }, bar(used, limit, `${text(used)} of ${text(limit)} in use`, about), h('span', { class: 'num' }, `${text(used)} of ${text(limit)}`))
    : h('span', { class: 'num' }, text(used)));
  const region = live(signal, (o) => api('GET', '/projects', null, o), (ps) => table(['Project', 'CPUs', 'Memory', 'GPUs', 'Runs', 'Waiting', 'People', ...(admin ? [''] : [])], ps.map((p) => [
    p.name, use(p.used.cpus, p.quota.cpus, round, 'cpus'), use(bytes(p.used.memory), bytes(p.quota.memory), size, 'memory'), use(p.used.gpus, p.quota.gpus, String, 'gpus'), use(p.used.runs, p.quota.runs, String, 'number'), String(p.queued),
    h('div', { class: 'chips' }, p.members.map((m) => h('span', {}, m, admin && button('×', () => ask(`Take ${m} out of ${p.name}?`, 'They cannot start new runs there. Their current ones continue.', 'Take out', () => api('DELETE', path('projects', p.name, 'members', m)).then(region.refresh)),
      { 'aria-label': `Take ${m} out of ${p.name}`, 'data-key': `${p.name} ${m}` }))), !p.members.length && 'Nobody'),
    ...(admin ? [h('div', { class: 'buttons' },
      button('Add person', () => person(p), { 'data-key': p.name + '+' }),
      button('Limits', () => openForm(`Limits of ${p.name}`, 'What all its runs together may use at once.', { fields: limits(p.quota), action: 'Save limits', submit: (v) => api('PUT', path('projects', p.name, 'quota'), quota(v)).then(region.refresh) }), { 'data-key': p.name + 'q' }))] : []),
  ]), { label: 'Projects', empty: 'You are not in any project yet. An administrator can add you to one.', wide: true }));
  async function person(p) {
    const others = (await api('GET', '/users')).filter((u) => !p.members.includes(u.name) && !u.disabled);
    if (!others.length) return show(`Add someone to ${p.name}`, h('p', {}, 'Everyone is in it already.'));
    openForm(`Add someone to ${p.name}`, null, {
      fields: [field('Person', h('select', { name: 'user' }, others.map((u) => h('option', {}, u.name))))], action: 'Add person',
      submit: (v) => api('PUT', path('projects', p.name, 'members', v.user)).then(region.refresh),
    });
  }
  return [
    h('div', { class: 'title' }, h('h1', {}, 'Projects'), admin && button('Add a project', () => openForm('Add a project', null, {
      fields: [field('Name', input('name', { required: true }), 'Lowercase letters, digits and dashes.'), h('p', {}, 'What all its runs together may use at once:'), limits()], action: 'Add project',
      submit: (v) => api('POST', '/projects', { name: v.name.trim(), quota: quota(v) }).then(region.refresh),
    }))),
    h('p', { class: 'lead' }, 'When the pool is full, the project that uses the least goes first, and within it the person who uses the least.'),
    region,
  ];
}

function invite(code, fresh) {
  show(fresh ? `${code.user} is added` : `A new link for ${code.user}`,
    h('p', {}, `Send them this link. It signs them in and lets them choose a password.`),
    copyable(`${location.origin}/#code=${code.code}`),
    onlyHere(),
    h('p', { class: 'hint' }, 'It works once, until ', moment(code.expires_at), '. Whoever has it can sign in as them.'));
}

// identity edits who someone is on shared storage.
function identity(u, change) {
  const id = u.identity || {};
  openForm(`${u.name} on shared storage`, 'Runs that use shared storage run under these IDs, so that they can read and write what this person may.', {
    fields: [h('div', { class: 'pair' }, field('User ID', input('uid', { value: id.uid, inputmode: 'numeric' })), field('Group ID', input('gid', { value: id.gid, inputmode: 'numeric' }))),
      field('Other group IDs', input('groups', { value: id.groups?.join(', '), inputmode: 'numeric' }), 'Separated by commas. Leave everything empty to take away the use of shared storage.')],
    action: 'Save',
    submit: (v) => {
      const id = (name, text) => {
        if (!/^\d*$/.test(text.trim())) throw Object.assign(new Error('must be a number'), { field: name });
        return Number(text);
      };
      return change(u, { identity: { uid: id('uid', v.uid), gid: id('gid', v.gid), groups: v.groups.split(',').filter((x) => x.trim()).map((x) => id('groups', x)) } });
    },
  });
}

export function peoplePage({ signal, user, provider }) {
  const ways = (u) => [u.password && 'a password', u.connected && provider].filter(Boolean).join(' or ');
  const change = (u, body) => api('PATCH', path('users', u.name), body).then(() => region.refresh());
  const region = live(signal, (o) => api('GET', '/users', null, o), (us) => table(['Person', 'Role', 'Projects', 'Access', ''], us.map((u) => [
    h('div', {}, u.name, h('small', {}, u.identity ? `User ${u.identity.uid} on shared storage` : '')), u.role === 'admin' ? 'Administrator' : 'Member', u.projects.join(', ') || '–',
    u.disabled ? 'Disabled' : h('div', {}, ways(u) ? `With ${ways(u)}` : 'No password yet', u.connected && h('small', {}, u.connected)),
    h('div', { class: 'buttons' },
      !u.disabled && button('New link', () => api('POST', path('users', u.name, 'code')).then((c) => invite(c)), { 'data-key': u.name + 'l', 'aria-label': `Make a sign-in link for ${u.name}` }),
      !u.disabled && button('Storage IDs', () => identity(u, change), { 'data-key': u.name + 'i', 'aria-label': `Set the IDs of ${u.name} on shared storage` }),
      u.name !== user.name && !u.disabled && (u.role === 'admin'
        ? button('Make member', () => ask(`Make ${u.name} a member?`, 'They keep their projects, but no longer manage the pool.', 'Make member', () => change(u, { role: 'member' })), { 'data-key': u.name + 'r' })
        : button('Make administrator', () => ask(`Make ${u.name} an administrator?`, 'They can see all runs and manage machines, projects and people.', 'Make administrator', () => change(u, { role: 'admin' })), { 'data-key': u.name + 'r' })),
      u.name !== user.name && (u.disabled
        ? button('Enable', () => change(u, { disabled: false }), { 'data-key': u.name + 'd' })
        : button('Disable', () => ask(`Disable ${u.name}?`, 'Their sessions and tokens stop working. Their runs continue.', 'Disable', () => change(u, { disabled: true })), { 'data-key': u.name + 'd' }))),
  ]), { label: 'People', wide: true, look: 'people' }));
  async function add() {
    const projects = await api('GET', '/projects');
    openForm('Add a person', null, {
      fields: [field('Name', input('name', { required: true }), 'Lowercase. They sign in with it.'),
        field('Project', h('select', { name: 'project' }, projects.map((p) => h('option', { selected: p.name === 'default' }, p.name)), h('option', { value: '' }, 'None yet'))),
        field('Administrator', input('admin', { type: 'checkbox' }), 'Can see all runs and manage machines, projects and people.')],
      action: 'Add person',
      submit: async (v) => {
        const c = await api('POST', '/users', { name: v.name.trim(), role: v.admin ? 'admin' : 'member', projects: v.project ? [v.project] : [] });
        region.refresh();
        invite(c, true);
      },
    });
  }
  return [h('div', { class: 'title' }, h('h1', {}, 'People'), button('Add a person', add)), region];
}

// imageLoginsPage has the logins that machines need to download private images.
export function imageLoginsPage({ signal }) {
  const at = (registry) => '/registries/' + encodeURIComponent(registry);
  async function edit(l) {
    const projects = (await api('GET', '/projects')).map((p) => p.name);
    const each = projects.map((name) => field(name, input('in ' + name, { type: 'checkbox', checked: l?.projects.includes(name) })));
    const chosen = h('fieldset', {}, h('legend', {}, 'Projects'), each);
    const who = field('Who may use them', h('select', { name: 'projects', onchange: () => { chosen.hidden = who.input.value === 'all'; } },
      h('option', { value: 'some' }, 'Some projects'), h('option', { value: 'all', selected: l?.everyone }, 'Everyone')));
    chosen.hidden = Boolean(l?.everyone);
    openForm(l ? `The login for ${l.registry}` : 'Add a login', !l && 'With it, machines can download images that not everyone may have. Each gets it only while it downloads one.', {
      fields: [
        !l && field('Where the images are', input('registry', { required: true, placeholder: 'ghcr.io/acme' }), 'A registry, or better the path there that has your private images.'),
        field('User', input('user', { required: true, value: l?.user })),
        field('Token or password', input('password', { type: 'password', autocomplete: 'new-password', required: !l }), `Best is a token that can only read these images. ${l ? 'Leave this empty to keep the one that is there.' : 'It cannot be shown again.'}`),
        who, chosen].filter(Boolean),
      action: l ? 'Save' : 'Add login',
      submit: (v) => api('PUT', at(l?.registry || v.registry.trim().replace(/^https?:\/\//i, '')), {
        user: v.user, password: v.password, everyone: v.projects === 'all', projects: v.projects === 'all' ? [] : projects.filter((name) => v['in ' + name]),
      }).then(region.refresh),
    });
  }
  const region = live(signal, (o) => api('GET', '/registries', null, o), (ls) => table(['Images at', 'User', 'For', 'Last used', ''], ls.map((l) => [
    l.registry, l.user, l.everyone ? 'Everyone' : l.projects.join(', '), l.last_used_at ? ago(l.last_used_at) : 'Never',
    h('div', { class: 'buttons' },
      button('Change', () => edit(l), { 'data-key': l.registry + 'c', 'aria-label': `Change the login for ${l.registry}` }),
      button('Remove', () => ask(`Remove the login for ${l.registry}?`, 'New downloads from there fail. Images that machines have already stay there, and every project can use them from then on. If nothing else needs the token, revoke it at the registry too.', 'Remove', () => api('DELETE', at(l.registry)).then(region.refresh), { careful: true }), { 'data-key': l.registry + 'r', 'aria-label': `Remove the login for ${l.registry}` })),
  ]), { label: 'Logins for private images', empty: 'There are none. Everyone can use public images without a login.', wide: true }));
  return [
    h('div', { class: 'title' }, h('h1', {}, 'Private images'), button('Add a login', () => edit())),
    h('p', { class: 'lead' }, 'Logins for images that are not public. Only the projects you choose can use those images, in jobs and in apps.'),
    region,
  ];
}

const keptFor = (days) => (days ? `For ${count(days, 'day')}` : 'For good');

// storagePage shows what runs have left on the server, and for how long.
export function storagePage({ signal }) {
  const save = async (v) => {
    const keep = { log_days: whole('log_days', v.log_days), output_days: whole('output_days', v.output_days) };
    const put = (query) => api('PUT', '/storage/keep' + query, keep).then(region.refresh);
    try {
      await put('');
    } catch (e) {
      if (e.status !== 409) throw e;
      setTimeout(() => ask('Delete old files now?', `${sentence(e.message)}. This cannot be undone.`, 'Delete them', () => put('?force=1'), { careful: true })); // Once the form has closed.
    }
  };
  const change = (k) => openForm('How long to keep files', 'The days count from when a run has ended and its files have arrived here. Leave a field empty to keep them for good. Files that were sent with a job go when its outputs do.', {
    fields: [h('div', { class: 'pair' },
      field('Days to keep logs', input('log_days', { value: k.log_days || '', inputmode: 'numeric', placeholder: 'For good' })),
      field('Days to keep outputs', input('output_days', { value: k.output_days || '', inputmode: 'numeric', placeholder: 'For good' })))],
    action: 'Save', submit: save,
  });
  const what = (name, about) => h('div', {}, name, h('small', {}, about));
  const region = live(signal, (o) => api('GET', '/storage', null, o), (s) => [
    table(['What', 'Size', 'Kept'], [
      [what('Logs', 'What runs wrote to their output'), h('span', { class: 'line' }, size(s.logs)), keptFor(s.keep.log_days)],
      [what('Outputs', 'The files they saved'), h('span', { class: 'line' }, size(s.outputs)), keptFor(s.keep.output_days)],
      [what('Files sent with jobs', 'Such as the scripts that made the outputs'), h('span', { class: 'line' }, size(s.sent)), 'As long as outputs']], { label: 'Files on the server' }),
    s.free && h('p', { class: 'hint' }, `${size(s.free)} of the server’s disk is free.`),
  ], { every: 15000 });
  return [
    h('div', { class: 'title' }, h('h1', {}, 'Storage'), button('Change rules', async () => change((await api('GET', '/storage')).keep))),
    h('p', { class: 'lead' }, 'What runs have left on the server. Workspaces are on the machines of the pool, and nothing here deletes them.'),
    region,
  ];
}

export function auditPage({ signal, query }) {
  const before = query.get('before');
  return [
    h('h1', {}, 'Audit log'),
    live(signal, (o) => api('GET', '/audit' + (before ? `?before=${encodeURIComponent(before)}` : ''), null, o), (log) => [
      table(['When', 'Who', 'What', 'To', 'Detail', 'From'], log.map((e) => [moment(e.at), e.user || 'The server', h('code', {}, e.action), e.target || '', e.detail || '', e.from || '']), { label: 'Audit log', wide: true }),
      h('p', { class: 'pages' }, before && h('a', { href: '#/audit' }, 'Newest'), log.length >= 100 && h('a', { href: `#/audit?before=${log.at(-1).seq}` }, 'Older')),
    ], { every: 10000 }),
  ];
}

export function passwordForm(user, after) {
  return form({
    fields: [
      h('input', { name: 'username', autocomplete: 'username', value: user.name, class: 'hidden', tabindex: '-1', 'aria-hidden': 'true', readonly: true }), // For password managers.
      !user.choose_password && field('Current password', input('current', { type: 'password', autocomplete: 'current-password', required: true })),
      field('New password', input('new', { type: 'password', autocomplete: 'new-password', required: true, minlength: 10 }), 'At least 10 characters.'),
    ].filter(Boolean),
    action: user.password ? 'Change password' : 'Set password',
    submit: async (v) => { await api('POST', '/me/password', { current: v.current || '', new: v.new }); after(); },
  });
}

// elsewhere is about signing in through the provider instead of with a password.
function elsewhere({ user, provider, goAway, again }) {
  if (!provider) return null;
  return h('section', { class: 'narrow' }, h('h2', {}, provider), user.connected
    ? [h('p', {}, `You can sign in with ${provider} as `, h('strong', {}, user.connected), '.'),
      h('div', { class: 'buttons' }, button('Disconnect', () => ask(`Disconnect ${provider}?`,
        user.password ? 'From then on, you sign in with your password.' : 'You have no password. To get in again after signing out, you will need a link from an administrator.',
        'Disconnect', () => api('DELETE', '/me/connection').then(again))))]
    : [h('p', {}, `Connect your account at ${provider} with this one. Then you can sign in without a password here.`),
      h('div', { class: 'buttons' }, button(`Connect ${provider}`, () => goAway('/me/connection')))]);
}

export async function accountPage({ signal, user, query, signOut, again, provider, goAway, problems }) {
  const problem = problems[query.get('problem')]?.();
  if (query.has('connect') || problem) history.replaceState(null, '', '#/account'); // Once is enough.
  if (query.has('connect')) {
    try {
      user = await api('PUT', '/me/connection');
      await again(); // It shows this page anew, so what follows here is not seen.
      show('Connected', h('p', {}, `From now on, you can sign in with ${provider} as `, h('strong', {}, user.connected), '.'));
    } catch (e) {
      if (!e.status) throw e;
      show('Not connected', h('p', {}, sentence(e.message) + '.'));
    }
  } else if (problem) show('Not connected', h('p', {}, problem));
  const region = live(signal, (o) => api('GET', '/me/tokens', null, o), (ts) => table(['Token', 'Made', 'Last used', 'Works until', ''], ts.map((t) => [
    t.name, moment(t.created_at), t.last_used_at ? ago(t.last_used_at) : 'Never', moment(t.expires_at),
    button('Revoke', () => ask(`Revoke ${t.name}?`, 'Whatever uses it is signed out.', 'Revoke', () => api('DELETE', path('me', 'tokens', t.id)).then(region.refresh)), { 'data-key': t.id, 'aria-label': `Revoke ${t.name}` }),
  ]), { label: 'Tokens', empty: 'No tokens yet.', wide: true }), { every: 15000 });
  return [
    h('div', { class: 'title' }, h('div', {}, h('h1', {}, user.name), h('p', { class: 'sub' }, user.role === 'admin' ? 'Administrator' : 'Member', user.projects.length ? `, in ${user.projects.join(', ')}` : '')), button('Sign out', signOut)),
    h('section', { class: 'narrow' }, h('h2', {}, 'Password'),
      !user.password && h('p', {}, user.connected ? `You have none. You need one only to sign in without ${provider}.` : 'You have none yet. With one, you can sign in without a link.'),
      passwordForm(user, async () => { await again(); show('Password saved', h('p', {}, 'Any other browsers you were signed in on are signed out.')); })),
    elsewhere({ user, provider, goAway, again }),
    h('div', { class: 'title' }, h('h2', {}, 'Command line'), button('Make a token', () => openForm('Make a token', 'A token lets the cfab command, or a script, act as you.', {
      fields: [field('Name', input('name', { required: true, placeholder: 'laptop' }), 'What it is for.')], action: 'Make token',
      submit: async (v) => {
        const [t, server] = await Promise.all([api('POST', '/me/tokens', { name: v.name }), api('GET', '/server')]);
        region.refresh();
        show('Sign in from the command line', h('p', {}, 'Run this where you use cfab. The token is shown only now.'),
          copyable(`cfab login ${location.origin} --fingerprint ${server.fingerprint} --token ${t.token}`), onlyHere());
      },
    }))),
    region,
  ];
}
