// The frame around the pages: signing in, navigation and errors.
import { h, api, ApiError, button, field, form, sentence } from './lib.js';
import { poolPage } from './pool.js';
import { runsPage, runPage, newRunPage } from './runs.js';
import { projectsPage, peoplePage, auditPage, accountPage, passwordForm } from './admin.js';

const top = document.getElementById('top'), main = document.getElementById('main');
let user = null, leave = new AbortController();

const pages = {
  '': ['Pool', poolPage], runs: ['Runs', runsPage], projects: ['Projects', projectsPage],
  people: ['People', peoplePage, 'admin'], audit: ['Audit log', auditPage, 'admin'],
  account: ['Account', accountPage, 'hidden'], new: ['New run', newRunPage, 'hidden'],
};

function frame(current) {
  const brand = h('a', { class: 'brand', href: '#/' }, 'CompuFab');
  if (!user) return top.replaceChildren(brand);
  const link = (id, text, props) => h('a', { href: '#/' + id, 'aria-current': id === current && 'page', ...props }, text);
  top.replaceChildren(brand,
    h('nav', { 'aria-label': 'Pages' }, Object.entries(pages).filter(([, p]) => !p[2] || p[2] === user.role).map(([id, [text]]) => link(id, text))),
    link('account', user.name, { class: 'me' }));
}

function display(title, content) {
  document.title = title ? `${title} – CompuFab` : 'CompuFab';
  main.replaceChildren(...[content].flat(9).filter(Boolean));
}

// route shows the page that the address names.
async function route() {
  if (location.hash.startsWith('#code=')) return signInByLink(location.hash.slice(6));
  leave.abort();
  leave = new AbortController();
  document.querySelectorAll('dialog').forEach((d) => d.close());
  if (!user) return signIn();
  const { signal } = leave;
  const [where, search] = location.hash.replace(/^#\/?/, '').split('?');
  const [id, ...args] = where.split('/').map(decodeURIComponent);
  const [title, page, needs] = pages[id] || ['Not found'];
  frame(id === 'new' ? 'runs' : id);
  if (!page || (needs === 'admin' && user.role !== 'admin')) return display(title, [h('h1', {}, 'This page does not exist'), h('p', {}, h('a', { href: '#/' }, 'Go to the pool'))]);
  try {
    const again = async () => { await whoami(); await route(); };
    const content = await (id === 'runs' && args[0] ? runPage : page)({ signal, user, args, query: new URLSearchParams(search), signOut, again });
    if (signal.aborted) return;
    display(title, content);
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

function signIn() {
  frame();
  display('Sign in', h('div', { class: 'sign-in' }, h('h1', {}, 'Sign in'), form({
    fields: [
      field('Name', h('input', { name: 'user', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: true })),
      field('Password', h('input', { name: 'password', type: 'password', autocomplete: 'current-password', required: true })),
    ],
    action: 'Sign in',
    submit: async (v) => { user = await api('POST', '/sign-in', v); route(); },
  }), h('p', { class: 'hint' }, 'No password yet, or forgot it? An administrator can send you a link. If you use the command line, this makes one: cfab portal')));
  main.querySelector('input').focus();
}

// A link signs in only after a click, because mail scanners open links too,
// and nobody should be signed in as someone else without noticing.
function signInByLink(code) {
  history.replaceState(null, '', location.pathname); // Out of the address bar and the history.
  leave.abort();
  frame();
  display('Sign in', h('div', { class: 'sign-in' }, h('h1', {}, 'You have a sign-in link'),
    h('p', {}, user ? `You are signed in as ${user.name}. The link may be for someone else.` : 'It works once.'),
    form({
      fields: [], action: 'Sign in with this link', cancel: user && route,
      submit: async () => {
        user = await api('POST', '/sign-in', { code });
        if (!user.choose_password) { location.hash = '#/'; return route(); }
        frame();
        display('Choose a password', h('div', { class: 'sign-in' }, h('h1', {}, `Welcome, ${user.name}`), h('p', {}, 'Choose a password, so that you can sign in without a link next time.'),
          passwordForm(user, async () => { await whoami(); route(); }), button('Not now', route, { class: 'plain' })));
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
    await whoami();
    document.getElementById('offline').hidden = true;
    break;
  } catch {
    document.getElementById('offline').hidden = false;
    await new Promise((r) => setTimeout(r, 2000));
  }
}
route();
