// The frame around the pages: signing in, navigation and errors.
import { h, svg, api, ApiError, button, field, form, sentence, live } from './lib.js';
import { dashboardPage } from './dashboard.js';
import { machinePage } from './machines.js';
import { appsPage, launchPage, templatePage, stopsSoon } from './apps.js';
import { teamPage, addTeamPage, openPage } from './team.js';
import { runsPage, runPage, newRunPage } from './runs.js';
import { projectsPage, peoplePage, storagePage, imageLoginsPage, auditPage, accountPage, passwordForm } from './admin.js';

const top = document.getElementById('top'), main = document.getElementById('main'), notices = document.getElementById('notices');
let user = null, leave = new AbortController();
let provider = ''; // What people can sign in with besides an account here, such as "Microsoft".
let watching = null; // Whose apps the notices are about, and how to stop that.

// A third entry limits who finds a page in the navigation, or who may see it.
const pages = {
  '': ['Dashboard', dashboardPage], apps: ['Apps', appsPage], runs: ['Runs', runsPage], projects: ['Projects', projectsPage],
  people: ['People', peoplePage, 'admin'], registries: ['Private images', imageLoginsPage, 'admin'], storage: ['Storage', storagePage, 'admin'], audit: ['Audit log', auditPage, 'admin'],
  account: ['Account', accountPage, 'hidden'], new: ['New job', newRunPage, 'hidden'],
  machines: ['Machine', machinePage, 'hidden'], launch: ['Launch', launchPage, 'hidden'], template: ['App', templatePage, 'hidden'],
  open: ['Open', openPage, 'hidden'], team: ['Team app', teamPage, 'hidden'], 'team-add': ['Add a team app', addTeamPage, 'hidden'],
};
const parents = { new: 'runs', launch: 'apps', template: 'apps', open: 'apps', team: 'apps', 'team-add': 'apps', machines: '' };

// watchApps shows on every page when something of one's own is about to stop.
function watchApps() {
  if (watching?.name === user?.name) return;
  watching?.stop.abort();
  watching = user && { name: user.name, stop: new AbortController() };
  if (!user) return notices.replaceChildren();
  const region = live(watching.stop.signal, async (o) => (await api('GET', '/runs?mine=1&state=active', null, o)).filter((r) => r.stops_at || r.app?.stops_at),
    (rs) => rs.map((r) => stopsSoon(r, () => region.refresh())), { every: 15000 });
  notices.replaceChildren(region);
}

function frame(current) {
  const box = (x, y, width, look) => svg('rect', { x, y, width, height: 5, rx: 1.5, class: look });
  const mark = svg('svg', { viewBox: '0 0 16 16', 'aria-hidden': 'true' }, box(1, 2, 9, ''), box(11.5, 2, 3.5, 'second'), box(1, 9, 3.5, ''), box(6, 9, 9, 'second'));
  const brand = h('a', { class: 'brand', href: '#/' }, mark, 'CompuFab');
  if (!user) return top.replaceChildren(brand);
  const link = (id, text, props) => h('a', { href: '#/' + id, 'aria-current': id === current && 'page', ...props }, text);
  top.replaceChildren(brand,
    h('nav', { 'aria-label': 'Pages' }, Object.entries(pages).filter(([, p]) => !p[2] || p[2] === user.role).map(([id, [text]]) => link(id, text))),
    link('account', user.name, { class: 'me' }), h('a', { class: 'button on-band', href: '#/new' }, 'New job'));
}

// After Back, a tab shows the title that it remembers until the page changes its own.
function name(title) {
  document.title = 'CompuFab';
  document.title = title ? `${title} – CompuFab` : 'CompuFab';
}
const put = (content) => main.replaceChildren(...[content].flat(9).filter(Boolean));
function display(title, content) {
  name(title);
  put(content);
}

// goAway sends the browser to the provider, to sign in there. It comes back by itself.
const goAway = async (path, body) => location.assign((await api('POST', path, body)).address);

// Why someone came back from the provider without being signed in.
const problems = {
  unknown: () => `No account here is connected with the one you used at ${provider}. Sign in here with your password or a link first. Then you can connect the two on your account page.`,
  refused: () => `${provider} did not let you in. If you did not cancel it yourself, ask whoever takes care of this pool.`,
  disabled: () => 'Your account here is disabled. Ask an administrator.',
  expired: () => 'That took too long, or you began again in another tab. Try once more.',
  failed: () => `Signing in with ${provider} does not work at the moment. The server’s log says why. A password still works.`,
};

// route shows the page that the address names.
async function route() {
  if (location.hash.startsWith('#code=')) return signInByLink(new URLSearchParams(location.hash.slice(1)));
  let problem;
  if (location.hash.startsWith('#problem=')) {
    const back = new URLSearchParams(location.hash.slice(1)), to = back.get('to') || '';
    problem = problems[back.get('problem')]?.();
    history.replaceState(null, '', location.pathname + (to.startsWith('#/') ? to : '#/'));
  }
  leave.abort();
  leave = new AbortController();
  document.querySelectorAll('dialog').forEach((d) => d.close());
  watchApps();
  if (!user) return signIn(problem);
  const { signal } = leave;
  const [where, search] = location.hash.replace(/^#\/?/, '').split('?');
  const [id, ...args] = where.split('/').map(decodeURIComponent);
  const [title, page, needs] = pages[id] || ['Not found'];
  frame(parents[id] ?? id);
  if (!page || (needs === 'admin' && user.role !== 'admin')) return display(title, [h('h1', {}, 'This page does not exist'), h('p', {}, h('a', { href: '#/' }, 'Go to the dashboard'))]);
  name(title);
  try {
    const again = async () => { await whoami(); await route(); };
    const content = await (id === 'runs' && args[0] ? runPage : page)({ signal, user, args, query: new URLSearchParams(search), signOut, again, provider, goAway, problems });
    const regions = [content].flat(9).filter((x) => x?.ready).map((x) => x.ready);
    await Promise.race([Promise.all(regions), new Promise((r) => setTimeout(r, 500))]); // So that pages do not flash by empty.
    if (signal.aborted) return;
    put(content); // Some pages have given themselves a better name by now.
    scrollTo(0, 0);
    main.focus({ preventScroll: true });
  } catch (e) {
    if (!signal.aborted) display(title, [h('h1', {}, title), h('p', { class: 'error', role: 'alert' }, e instanceof ApiError ? sentence(e.message) + '.' : 'The server does not answer.'), button('Try again', route)]);
  }
}

async function whoami() {
  user = await api('GET', '/whoami').catch((e) => { if (e.status === 401) return null; throw e; });
}

async function signOut() {
  await api('POST', '/sign-out').catch(() => {});
  user = null;
  location.hash = '#/';
  route();
}

function signIn(problem) {
  frame();
  display('Sign in', h('div', { class: 'sign-in' }, h('h1', {}, 'Sign in'), problem && h('p', { class: 'warning', role: 'alert' }, problem), form({
    fields: [
      field('Name', h('input', { name: 'user', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: true })),
      field('Password', h('input', { name: 'password', type: 'password', autocomplete: 'current-password', required: true })),
    ],
    action: 'Sign in',
    submit: async (v) => { user = await api('POST', '/sign-in', v); route(); },
  }), provider && [h('p', { class: 'or' }, 'or'), form({ fields: [], action: `Sign in with ${provider}`, look: 'other', submit: () => goAway('/sign-in/elsewhere', { to: location.hash }) })], h('p', { class: 'hint' }, 'No password yet, or forgot it? An administrator can send you a link. If you use the command line, this makes one: cfab portal')));
  main.querySelector('input').focus();
}

// A link signs in only after a click, because mail scanners open links too,
// and nobody should be signed in as someone else without noticing.
function signInByLink(link) {
  const code = link.get('code'), run = link.get('run'); // With a run, it goes on to that app.
  history.replaceState(null, '', location.pathname); // Out of the address bar and the history.
  leave.abort();
  frame();
  display('Sign in', h('div', { class: 'sign-in' }, h('h1', {}, 'You have a sign-in link'),
    h('p', {}, user ? `You are signed in as ${user.name}. The link may be for someone else.` : 'It works once.'),
    form({
      fields: [], action: run ? 'Sign in and open the app' : 'Sign in with this link', cancel: user && route,
      submit: async () => {
        user = await api('POST', '/sign-in', { code });
        if (run) {
          history.replaceState(null, '', `#/${/^[a-z2-7]{10}$/.test(run) ? 'runs' : 'open'}/${encodeURIComponent(run)}`); // Or an app of a team.
          return location.assign(`/open/${encodeURIComponent(run)}`);
        }
        if (!user.choose_password) { location.hash = '#/'; return route(); }
        frame();
        display('Choose a password', h('div', { class: 'sign-in' }, h('h1', {}, `Welcome, ${user.name}`), h('p', {}, 'Choose a password, so that you can sign in without a link next time.'),
          passwordForm(user, async () => { await whoami(); route(); }),
          provider && !user.connected && [h('p', { class: 'or' }, 'or'), form({ fields: [], action: `Sign in with ${provider} from now on`, look: 'other', submit: () => goAway('/me/connection') })],
          button('Not now', route, { class: 'plain' })));
      },
    })));
}

// Another tab may have signed in as someone else. Find out before showing
// this one's pages as if nothing had happened.
async function recheck() {
  const before = user;
  if (!before) return;
  await whoami().catch(() => {});
  if (user?.name !== before.name || user?.role !== before.role) route();
}

addEventListener('hashchange', route);
addEventListener('refused', recheck);
document.addEventListener('visibilitychange', () => document.hidden || recheck());
addEventListener('signed-out', () => { if (user) { user = null; route(); } });
addEventListener('unhandledrejection', (e) => { // From buttons without a dialog.
  if (!(e.reason instanceof ApiError) || e.reason.status === 401) return;
  const note = h('p', { class: 'toast', role: 'alert' }, sentence(e.reason.message) + '.');
  document.body.append(note);
  setTimeout(() => note.remove(), 8000);
});
document.getElementById('skip').addEventListener('click', () => main.focus());

for (;;) {
  try {
    provider = (await api('GET', '/sign-in')).provider || '';
    await whoami();
    document.getElementById('offline').hidden = true;
    break;
  } catch {
    document.getElementById('offline').hidden = false;
    await new Promise((r) => setTimeout(r, 2000));
  }
}
route();
