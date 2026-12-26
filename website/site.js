// What every page of the website can do: menu, search, pictures, copying.
const $ = (s, from = document) => from.querySelector(s), all = (s, from = document) => [...from.querySelectorAll(s)];

const menu = $('#menu'), nav = $('#nav');
menu.onclick = () => menu.setAttribute('aria-expanded', nav.classList.toggle('open'));
if (matchMedia('(max-width: 780px)').matches) $('.contents details')?.removeAttribute('open');

// Commands can be copied.
for (const box of all('.code.shell')) {
  const button = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Copy' });
  button.setAttribute('aria-label', 'Copy this command');
  button.onclick = async () => {
    try {
      await navigator.clipboard.writeText($('code', box).textContent);
      button.textContent = 'Copied';
    } catch {
      getSelection().selectAllChildren($('code', box));
      button.textContent = 'Selected';
    }
    setTimeout(() => (button.textContent = 'Copy'), 1800);
  };
  box.append(button);
}

// Pictures get larger.
const viewer = $('#picture'), zooms = () => all('.zoom').filter((z) => z.getClientRects().length && !z.closest('.off'));
let at = 0;
function show(i) {
  const list = zooms(), z = list[(at = (i + list.length) % list.length)], img = $('img', z);
  const copy = $('picture', z).cloneNode(true);
  $('img', copy).loading = 'eager';
  $('div', viewer).replaceChildren(copy);
  $('div', viewer).className = img.naturalHeight > img.naturalWidth ? 'tall' : '';
  $('div', viewer).scrollTop = 0;
  $('form p', viewer).textContent = z.closest('.tile, .pairs article')?.querySelector('h2, h3')?.textContent || z.parentElement.querySelector('figcaption')?.textContent || '';
  for (const b of all('[data-step]', viewer)) b.hidden = list.length < 2;
}
document.addEventListener('click', (e) => {
  const z = e.target.closest('.zoom');
  if (!z) return;
  show(zooms().indexOf(z));
  viewer.showModal();
});
for (const b of all('[data-step]', viewer)) b.onclick = () => show(at + Number(b.dataset.step));
viewer.addEventListener('keydown', (e) => { if (e.key === 'ArrowLeft') show(at - 1); if (e.key === 'ArrowRight') show(at + 1); });
for (const d of all('dialog')) d.addEventListener('click', (e) => { if (e.target === d) d.close(); });

// Search looks for all words, in titles first.
const search = $('#search'), field = $('input', search), found = $('ol', search), told = $('p', search);
let index;
async function openSearch() {
  search.showModal();
  field.select();
  index ??= await fetch('search.json').then((r) => r.json()).catch(() => null);
  look();
}
function look() {
  const words = field.value.toLowerCase().split(/\s+/).filter(Boolean);
  found.replaceChildren();
  told.textContent = index === null ? 'The search does not work right now.' : '';
  if (!index || !words.length) return;
  const hits = index.map((x) => {
    const title = x.title.toLowerCase(), page = x.page.toLowerCase(), text = x.text.toLowerCase();
    let score = 0;
    for (const w of words) {
      const s = (title.includes(w) ? 12 : 0) + (title.startsWith(w) ? 4 : 0) + (page.includes(w) ? 4 : 0) + Math.min(5, text.split(w).length - 1);
      if (!s) return null;
      score += s;
    }
    return { ...x, score };
  }).filter(Boolean).sort((a, b) => b.score - a.score);
  told.textContent = hits.length ? `${hits.length} ${hits.length === 1 ? 'place' : 'places'}` : 'Nothing found. Try fewer or shorter words.';
  for (const x of hits.slice(0, 12)) {
    const first = Math.max(0, x.text.toLowerCase().indexOf(words.find((w) => x.text.toLowerCase().includes(w)) ?? ' ') - 40), text = (first ? '… ' : '') + x.text.slice(first, first + 130);
    const link = Object.assign(document.createElement('a'), { href: x.url }), small = document.createElement('small');
    const title = Object.assign(document.createElement('b'), { textContent: x.title }), page = Object.assign(document.createElement('span'), { textContent: x.page === x.title ? '' : ` in ${x.page}` });
    const pattern = new RegExp(`(${words.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})`, 'ig');
    small.append(...text.split(pattern).map((t, i) => (i % 2 ? Object.assign(document.createElement('mark'), { textContent: t }) : t)));
    link.append(title, page, small);
    link.onclick = () => search.close();
    const li = document.createElement('li');
    li.append(link);
    found.append(li);
  }
}
$('#find').onclick = openSearch;
field.oninput = look;
search.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') { e.preventDefault(); search.close(); } // Otherwise it only empties the field.
  const links = all('a', found), i = links.indexOf(document.activeElement);
  if (e.key === 'ArrowDown') { e.preventDefault(); links[Math.min(i + 1, links.length - 1)]?.focus(); }
  if (e.key === 'ArrowUp') { e.preventDefault(); i > 0 ? links[i - 1].focus() : field.focus(); }
  if (e.key === 'Enter' && document.activeElement === field) { e.preventDefault(); links[0]?.click(); }
});
addEventListener('keydown', (e) => {
  if ((e.key === '/' || (e.key === 'k' && (e.metaKey || e.ctrlKey))) && !e.target.closest('input, textarea, dialog')) { e.preventDefault(); openSearch(); }
});

// The list beside a guide shows where one is.
const links = new Map(all('.here a').map((a) => [a.hash.slice(1), a]));
if (links.size) {
  const heads = all('article h2[id], article h3[id]').filter((h) => links.has(h.id));
  const mark = () => {
    const now = heads.findLast((h) => h.getBoundingClientRect().top < 160) || heads[0];
    for (const [id, a] of links) a.classList.toggle('now', id === now.id);
  };
  addEventListener('scroll', mark, { passive: true });
  mark();
}

// Tabs on the home page
const tabs = all('[role=tab]');
function choose(tab, focus) {
  for (const t of tabs) {
    const on = t === tab;
    t.setAttribute('aria-selected', on);
    t.tabIndex = on ? 0 : -1;
    document.getElementById(t.getAttribute('aria-controls')).classList.toggle('off', !on);
  }
  if (focus) tab.focus();
}
tabs.forEach((t, i) => {
  t.onclick = () => choose(t);
  t.onkeydown = (e) => {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    if (step) { e.preventDefault(); choose(tabs[(i + step + tabs.length) % tabs.length], true); }
  };
});
if (tabs.length) choose(tabs[0]);

// Filters of the gallery
const filters = all('.filters button');
if (filters.length) filters[0].parentElement.hidden = false;
for (const f of filters) f.onclick = () => {
  for (const x of filters) x.setAttribute('aria-pressed', x === f);
  for (const t of all('.tile')) t.hidden = Boolean(f.dataset.kind) && t.dataset.kind !== f.dataset.kind;
};
