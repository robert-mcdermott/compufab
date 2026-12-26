// Drives an installed Chrome without a window, through its DevTools protocol:
// just enough to open pages, use them and take pictures. It needs Node 22 and no
// packages. CHROME names the program if it is in an unusual place.
import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const places = [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/google-chrome-stable', '/usr/bin/chromium', '/usr/bin/chromium-browser',
];

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function launch(...flags) {
  const program = process.env.CHROME || places.find(existsSync);
  if (!program) throw new Error('There is no Chrome. Set CHROME to a Chrome or Chromium program.');
  const profile = mkdtempSync(join(tmpdir(), 'cfab-chrome-'));
  const chrome = spawn(program, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--disable-extensions', '--mute-audio', ...flags, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  process.once('exit', () => chrome.kill('SIGKILL')); // In case something went wrong.
  const address = await new Promise((ok, no) => {
    let text = '';
    chrome.stderr.on('data', (d) => { text += d; const m = text.match(/listening on (ws:\S+)/); if (m) ok(m[1]); });
    chrome.on('exit', () => no(new Error('Chrome ended: ' + text.slice(-400))));
  });
  const socket = new WebSocket(address), waiting = new Map(), listeners = new Set();
  await new Promise((ok, no) => { socket.onopen = ok; socket.onerror = no; });
  let last = 0;
  socket.onmessage = ({ data }) => {
    const m = JSON.parse(data), w = waiting.get(m.id);
    if (!w) return listeners.forEach((f) => f(m));
    waiting.delete(m.id);
    m.error ? w.no(new Error(m.error.message)) : w.ok(m.result);
  };
  const send = (method, params = {}, sessionId) => new Promise((ok, no) => {
    const id = ++last, late = setTimeout(() => { waiting.delete(id); no(new Error(`Chrome did not answer ${method}`)); }, 20_000);
    waiting.set(id, { ok: (r) => { clearTimeout(late); ok(r); }, no: (e) => { clearTimeout(late); no(e); } });
    socket.send(JSON.stringify({ id, method, params, sessionId }));
  });

  // context is a browser of its own, with its own cookies.
  async function context() {
    const { browserContextId } = await send('Target.createBrowserContext');
    return { page: () => page(browserContextId) };
  }

  async function page(browserContextId) {
    const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
    const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
    const call = (method, params) => send(method, params, sessionId);
    const problems = [];
    listeners.add((m) => {
      if (m.sessionId !== sessionId) return;
      if (m.method === 'Runtime.exceptionThrown') problems.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text);
      if (m.method === 'Log.entryAdded' && m.params.entry.level === 'error') problems.push(`${m.params.entry.text} ${m.params.entry.url || ''}`);
    });
    await Promise.all(['Page.enable', 'Runtime.enable', 'Log.enable'].map((x) => call(x)));
    const run = async (expression) => {
      const { result, exceptionDetails: bad } = await call('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true });
      if (bad) throw new Error(bad.exception?.description || bad.text);
      return result.value;
    };
    return {
      call, run, problems,
      view: (width, height, { scale = 2, mobile = false } = {}) => call('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile }),
      look: (scheme, motion = 'reduce') => call('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: scheme }, { name: 'prefers-reduced-motion', value: motion }] }),
      async open(url) {
        const loaded = new Promise((ok) => { const f = (m) => { if (m.sessionId === sessionId && m.method === 'Page.loadEventFired') { listeners.delete(f); ok(); } }; listeners.add(f); });
        const { errorText } = await call('Page.navigate', { url });
        if (errorText) throw new Error(`${url}: ${errorText}`);
        await loaded;
      },
      async until(expression, what = expression) {
        for (let i = 0; i < 200; i++) {
          if (await run(`Boolean(${expression})`)) return;
          await sleep(50);
        }
        throw new Error('waited in vain for ' + what);
      },
      async key(key, modifiers = 0) {
        const code = { Tab: 9, Enter: 13, Escape: 27, ArrowRight: 39, ArrowLeft: 37, ArrowDown: 40 }[key];
        const text = key === 'Enter' ? '\r' : key.length === 1 ? key : undefined;
        // Chrome may never answer for a key that leads to another page.
        for (const [type, t] of [['keyDown', text], ['keyUp']]) await Promise.race([call('Input.dispatchKeyEvent', { type, key, windowsVirtualKeyCode: code, text: t, modifiers }).catch(() => {}), sleep(700)]);
      },
      // click finds what matches the selector and begins with the text. It says whether there is one.
      async click(selector, text = '') {
        const at = await run(`(() => {
          const e = [...document.querySelectorAll(${JSON.stringify(selector)})].find((x) => x.textContent.trim().startsWith(${JSON.stringify(text)}) && x.getClientRects().length);
          e?.scrollIntoView({ block: 'nearest' });
          const r = e?.getBoundingClientRect();
          return r && { x: r.x + r.width / 2, y: r.y + r.height / 2 };
        })()`);
        if (!at) return false;
        await call('Input.dispatchMouseEvent', { type: 'mouseMoved', ...at });
        for (const type of ['mousePressed', 'mouseReleased']) await call('Input.dispatchMouseEvent', { type, ...at, button: 'left', clickCount: 1 });
        return true;
      },
      async shot(format = 'webp', quality = 84, clip) {
        const { data } = await call('Page.captureScreenshot', { format, quality: format === 'png' ? undefined : quality, clip: clip && { scale: 1, ...clip } });
        return Buffer.from(data, 'base64');
      },
      close: () => send('Target.closeTarget', { targetId }),
    };
  }

  return {
    context,
    async close() {
      const ended = new Promise((ok) => chrome.once('exit', ok));
      send('Browser.close').catch(() => {});
      await Promise.race([ended, sleep(3000).then(() => chrome.kill('SIGKILL'))]);
      rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
    },
  };
}
