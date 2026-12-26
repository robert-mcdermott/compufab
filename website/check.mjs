// Opens every page of the built website as a visitor would: on a wide screen, a
// tablet and a phone, light and dark. It also uses what can be used, by keyboard.
//
//   node website/check.mjs       builds the website first
import { readFileSync, readdirSync } from 'node:fs';
import { hostname, userInfo } from 'node:os';
import { join } from 'node:path';
import { launch } from './chrome.mjs';
import { serve } from './build.mjs';

const site = join(import.meta.dirname, '../dist/site'), pages = readdirSync(site).filter((f) => f.endsWith('.html') && f !== '404.html');
const wrong = [], must = (ok, what) => { if (!ok) wrong.push(what); };

// Nothing about the computer that built it belongs on the website.
const names = [hostname().split('.')[0], userInfo().username], folders = ['/Users/', '/private/']; // The API has a /users/.
for (const f of readdirSync(site).filter((f) => /\.(html|js|json|css|xml|svg)$/.test(f))) {
  const text = readFileSync(join(site, f), 'utf8');
  for (const n of names) must(!text.toLowerCase().includes(n.toLowerCase()), `${f} contains ${n}`);
  for (const n of folders) must(!text.includes(n), `${f} contains ${n}`);
  must(!/\{\{|undefined|\[object|\u0000/.test(f.endsWith('.js') ? '' : text), `${f} has something that was not filled in`);
}

// This runs in the page. It returns what is wrong with it.
function look() {
  const bad = [], seen = (e) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true }) && e.getClientRects().length;
  const say = (e) => `<${e.tagName.toLowerCase()}${e.className && typeof e.className === 'string' ? ' ' + e.className : ''}> ${(e.textContent || '').trim().slice(0, 40)}`;
  if (document.documentElement.scrollWidth > innerWidth) {
    const wide = [...document.querySelectorAll('main *, header *, footer *')].filter((e) => e.getBoundingClientRect().right > innerWidth + 1 && !e.closest('pre, .table'));
    bad.push(`it is ${document.documentElement.scrollWidth - innerWidth} pixels too wide: ${wide.slice(0, 2).map(say)}`);
  }
  if (document.querySelectorAll('h1').length !== 1) bad.push('it does not have one h1');
  const ids = [...document.querySelectorAll('[id]')].map((e) => e.id), twice = ids.filter((x, i) => ids.indexOf(x) !== i);
  if (twice.length) bad.push(`the id ${twice[0]} is there twice`);
  let level = 1;
  for (const h of document.querySelectorAll('main :is(h1, h2, h3, h4)')) { const n = Number(h.tagName[1]); if (n > level + 1) bad.push(`${say(h)} skips a level`); level = n; }
  for (const i of document.images) { if (!i.alt) bad.push(`${i.src} has no description`); if (seen(i) && !i.naturalWidth) bad.push(`${i.src} did not load`); }
  for (const b of document.querySelectorAll('a, button, input')) if (seen(b) && !(b.getAttribute('aria-label') || b.textContent.trim())) bad.push(`${b.outerHTML.slice(0, 80)} has no name`);
  for (const b of document.querySelectorAll('button, .button, nav a')) if (seen(b) && b.getBoundingClientRect().height < 24) bad.push(`${say(b)} is only ${b.getBoundingClientRect().height} pixels high`);

  // Is the text easy to tell from what is behind it?
  const parse = (c) => { const m = c.match(/[\d.]+/g).map(Number); return [m[0], m[1], m[2], m[3] ?? 1]; };
  const over = (a, b) => [0, 1, 2].map((i) => a[i] * a[3] + b[i] * (1 - a[3])).concat(1);
  const light = (c) => { const [r, g, b] = c.map((v) => (v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
  for (const e of document.querySelectorAll('main *, header *, footer *')) {
    if (e.closest('svg') || !seen(e) || ![...e.childNodes].some((n) => n.nodeType === 3 && n.data.trim())) continue;
    if (e.matches('.anchor')) continue; // It is only there for the pointer.
    const style = getComputedStyle(e), layers = [];
    for (let x = e; x; x = x.parentElement) { const c = parse(getComputedStyle(x).backgroundColor); if (c[3]) layers.push(c); if (c[3] === 1) break; }
    const behind = layers.reverse().reduce((under, c) => over(c, under), [255, 255, 255, 1]), front = over(parse(style.color), behind);
    const [a, b] = [light(front), light(behind)].sort((x, y) => y - x), ratio = (a + 0.05) / (b + 0.05), size = parseFloat(style.fontSize);
    if (ratio < (size >= 24 || (size >= 18.7 && style.fontWeight >= 700) ? 3 : 4.5)) bad.push(`${say(e)} has a contrast of only ${ratio.toFixed(1)}`);
  }
  return [...new Set(bad)];
}

const server = await serve(0), base = `http://localhost:${server.address().port}/compufab/`, chrome = await launch();
const views = [[1360, 900, 'light'], [1360, 900, 'dark'], [820, 1100, 'light'], [390, 844, 'light'], [390, 844, 'dark'], [320, 640, 'light']];
await Promise.all(views.map(async ([width, height, scheme]) => {
  const page = await (await chrome.context()).page();
  await page.look(scheme);
  await page.view(width, height, { scale: 1, mobile: width < 500 });
  for (const name of pages) {
    await page.open(base + name);
    await page.run(`document.querySelectorAll('img').forEach((i) => (i.loading = 'eager'))`);
    await page.until(`[...document.images].every((i) => i.complete)`, `the pictures of ${name}`);
    for (const x of await page.run(`(${look})()`)) must(false, `${name}, ${width} ${scheme}: ${x}`);
  }
  for (const x of page.problems) must(false, `${width} ${scheme}: ${x}`);
  await page.close();
}));

// Using it. Time runs ten times faster for the model of the scheduler.
const page = await (await chrome.context()).page(), focus = 'document.activeElement';
await page.call('Page.bringToFront');
await page.call('Page.addScriptToEvaluateOnNewDocument', { source: 'const every = setInterval; window.setInterval = (f, ms) => every(f, ms / 10);' });
const opened = async (name, motion) => { await page.look('light', motion); await page.view(1360, 900, { scale: 1 }); await page.open(base + name); };
const step = async (what, ok) => { const t = Date.now(); try { if ((await ok()) === false) must(false, what); } catch (e) { must(false, `${what}: ${e.message}`); } if (process.env.TIMES) console.log(((Date.now() - t) / 1000).toFixed(1), what); };

await step('the search finds a guide by keyboard', async () => {
  await opened('index.html');
  await page.key('/');
  await page.until(`${focus}.type === 'search'`);
  await page.call('Input.insertText', { text: 'evict' });
  await page.until(`document.querySelectorAll('#search li').length > 0`);
  await page.key('ArrowDown');
  await page.until(`${focus}.closest('#search li')`);
  const to = await page.run(`${focus}.getAttribute('href')`);
  await page.key('Enter');
  await page.until(`location.href.endsWith(${JSON.stringify(to)}) && document.querySelector('article')`);
});
await step('the search says when there is nothing', async () => {
  await page.click('#find');
  await page.call('Input.insertText', { text: 'zzzz' });
  await page.until(`document.querySelector('#search p').textContent.startsWith('Nothing found')`);
  await page.key('Escape');
  await page.until(`!document.querySelector('#search').open`);
});
await step('a picture gets larger, and Escape closes it', async () => {
  await opened('gallery.html');
  await page.click('.zoom');
  await page.until(`document.querySelector('#picture').open && document.querySelector('#picture img').naturalWidth`);
  const first = await page.run(`document.querySelector('#picture img').currentSrc`);
  await page.key('ArrowRight');
  await page.until(`document.querySelector('#picture img').currentSrc !== ${JSON.stringify(first)}`);
  await page.key('Escape');
  await page.until(`!document.querySelector('#picture').open && ${focus}.matches('.zoom')`);
});
await step('the gallery can be filtered', async () => {
  const all = await page.run(`document.querySelectorAll('.tile').length`);
  await page.click('.filters button', 'Administration');
  const some = await page.run(`[...document.querySelectorAll('.tile')].filter((t) => !t.hidden).length`);
  return some > 0 && some < all;
});
await step('the tour changes with the arrow keys', async () => {
  await opened('index.html');
  await page.click('#tab-1');
  await page.key('ArrowDown');
  await page.until(`${focus}.id === 'tab-2' && document.querySelector('#stage-1').matches('.off') && !document.querySelector('#stage-2').matches('.off')`);
});
await step('the menu of a phone opens', async () => {
  await page.view(390, 844, { scale: 1, mobile: true });
  await page.open(base + 'index.html');
  await page.click('#menu');
  return page.run(`document.querySelector('#menu').getAttribute('aria-expanded') === 'true' && document.querySelector('#nav a').getClientRects().length > 0`);
});
await step('the model starts what one asks for, and stands still if one prefers that', async () => {
  await opened('index.html', 'reduce');
  const yours = `document.querySelectorAll('.ticks .yours').length`, before = await page.run(yours);
  await page.click('[data-ask]', 'Open a notebook');
  if ((await page.run(yours)) !== before + 2) return false;
  return page.run(`new Promise((ok) => { const was = document.querySelector('.rows').innerHTML; setTimeout(() => ok(was === document.querySelector('.rows').innerHTML), 800); })`);
});
await step('the model makes a run wait, and then starts it', async () => {
  await opened('index.html', 'no-preference');
  await page.click('[data-ask]', 'Train on 2 GPUs');
  if (!(await page.run(`document.querySelector('#told').textContent`)).includes('waits')) return false;
  await page.until(`document.querySelector('#told').textContent.startsWith('There is room now')`);
});
await step('the model shows by itself what happens, until someone uses it', async () => {
  await opened('index.html', 'no-preference');
  await page.until(`document.querySelector('#told').textContent.startsWith('Your ')`);
});
await step('the owner of a machine gets the right command, by keyboard', async () => {
  await opened('index.html', 'reduce');
  const command = `document.querySelector('#offer code').textContent`, kept = `document.querySelectorAll('#offer .ticks .kept').length`;
  await page.run(`document.querySelector('#offer-cpus').focus()`);
  await page.key('ArrowRight');
  if ((await page.run(command)) !== 'sudo cfab agent offer --cpus 9 --memory 32GiB --gpu none' || (await page.run(kept)) !== 3) return false;
  await page.run(`(() => { const e = document.querySelector('#offer-cpus'); e.value = 0; e.dispatchEvent(new Event('input')); })()`);
  await page.click('#offer-gpu');
  return page.run(`${command} === 'sudo cfab agent offer --cpus 1 --memory 32GiB --gpu all'`);
});
await step('a page that does not exist says so', async () => {
  await opened('nothing/here.html');
  return page.run(`document.querySelector('h1').textContent.includes('does not exist') && getComputedStyle(document.querySelector('.top')).position === 'sticky'`);
});
await chrome.close();
server.close();
for (const w of wrong) console.error(w);
console.log(wrong.length ? `${wrong.length} things are wrong` : `${pages.length} pages are fine in ${views.length} views`);
process.exit(wrong.length ? 1 : 0);
