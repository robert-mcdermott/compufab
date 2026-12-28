// Sending files with a job: choosing them, and packing them for the server.
import { h, api, button, count, size, field } from './lib.js';

// The same names as in the command line program.
const leftOut = new Set(['.git', '.venv', 'node_modules', '__pycache__', '.DS_Store']);
const secrets = new Set(['.env', '.netrc', '.pgpass', '.ssh', '.aws', '.gnupg', 'id_rsa', 'id_ecdsa', 'id_ed25519']);
const secret = (name) => secrets.has(name) || (name.startsWith('.env.') && !['.env.example', '.env.sample', '.env.template'].includes(name));

// filesField lets people choose files and folders, or drop them. Its method
// send gives them to the server and returns their ID there, or nothing.
export function filesField(most) {
  const chosen = new Map(); // By where they go.
  const left = new Map(); // What was left out, and why.
  let sent;
  const list = h('ul', { class: 'files' });
  const note = h('p', { class: 'hint', role: 'status' });
  const picker = (props) => h('input', { type: 'file', multiple: true, hidden: true, 'aria-hidden': 'true', tabindex: '-1', ...props,
    onchange: (e) => { [...e.target.files].forEach((f) => add(f.webkitRelativePath || f.name, f)); e.target.value = ''; changed(); } });
  const files = picker(), folder = picker({ webkitdirectory: true });
  const total = () => [...chosen.values()].reduce((n, f) => n + f.size, 0);

  function add(name, file) {
    const parts = name.split('/').filter(Boolean);
    const large = parts.find((p) => leftOut.has(p)), hidden = parts.length > 1 && parts.find(secret); // One that was chosen by itself is meant.
    if (large) left.set(large, 'is made again from other files');
    else if (hidden) left.set(hidden, 'often holds passwords or keys; choose it by itself if you want to send it');
    else if (parts.length) chosen.set(parts.join('/'), file);
  }

  function changed() {
    drop(sent);
    sent = undefined;
    // A folder with many files is one line.
    const lines = new Map();
    for (const [name, f] of chosen) {
      const top = name.includes('/') ? name.slice(0, name.indexOf('/') + 1) : name;
      const x = lines.get(top) || { n: 0, size: 0 };
      lines.set(top, { n: x.n + 1, size: x.size + f.size });
    }
    list.replaceChildren(...[...lines].map(([name, x]) => h('li', {}, h('code', {}, name), h('span', {}, name.endsWith('/') ? `${count(x.n, 'file')}, ${size(x.size)}` : size(x.size)),
      button('Remove', () => { for (const k of chosen.keys()) if (k === name || (name.endsWith('/') && k.startsWith(name))) chosen.delete(k); changed(); }, { 'aria-label': `Remove ${name}` }))));
    note.textContent = [...left].map(([name, why]) => `${name} was left out: it ${why}.`).join(' ');
    left.clear();
    area.dispatchEvent(new Event('input', { bubbles: true })); // It is another request now.
    box.fail(total() > most ? `${size(total())} is more than the ${size(most)} that can be sent with one job; large data belongs in a workspace` : '');
  }

  // walk lists what is in a folder that was dropped.
  async function walk(entry, at = '') {
    const name = at + entry.name;
    if (entry.isFile) return add(name, await new Promise((ok, no) => entry.file(ok, no)));
    if (leftOut.has(entry.name) || secret(entry.name)) return add(`${name}/x`);
    const reader = entry.createReader();
    for (;;) { // It gives a hundred at a time.
      const some = await new Promise((ok, no) => reader.readEntries(ok, no));
      if (!some.length) return;
      for (const x of some) await walk(x, name + '/');
    }
  }

  const area = h('div', {
    class: 'drop',
    ondragover: (e) => { if (e.dataTransfer.types.includes('Files')) { e.preventDefault(); area.classList.add('over'); } },
    ondragleave: () => area.classList.remove('over'),
    ondrop: async (e) => {
      e.preventDefault();
      area.classList.remove('over');
      // All of them before anything else, or they are gone.
      const dropped = [...e.dataTransfer.items].filter((x) => x.kind === 'file').map((x) => [x.webkitGetAsEntry?.(), x.getAsFile()]);
      try {
        for (const [entry, file] of dropped) entry ? await walk(entry) : file && add(file.name, file);
      } catch {
        left.set('Something', 'could not be read');
      }
      changed();
    },
  }, h('p', {}, 'Drop files or a folder here, or'), h('div', { class: 'buttons' }, button('Choose files', () => files.click()), button('Choose a folder', () => folder.click())), files, folder, list, note);
  const box = field('Files for the job', area, 'They are in /job, where the command starts.');
  area.setAttribute('role', 'group');
  area.setAttribute('aria-label', 'Files for the job');
  area.tabIndex = -1; // So that a problem with them can be shown here.
  area.name = 'upload';

  box.send = async () => {
    if (!chosen.size) return undefined;
    if (total() > most) throw Object.assign(new Error('these are too large to send'), { field: 'upload' });
    sent ??= (await api('POST', '/uploads', await pack(chosen))).id;
    return sent;
  };
  box.total = () => (chosen.size && !sent ? total() : 0);
  return box;
}

const drop = (id) => id && api('DELETE', `/uploads/${id}`).catch(() => {}); // If a job has them by now, they stay.

// pack makes a tar archive. The browser reads the files only while it sends them.
export async function pack(files) {
  const parts = [], text = new TextEncoder();
  const block = (n) => new Uint8Array(n);
  const put = (to, at, s) => to.set(text.encode(s), at);
  const octal = (n, digits) => n.toString(8).padStart(digits, '0');
  const header = (name, kind, length, changed) => {
    const b = block(512);
    put(b, 0, name);
    put(b, 100, '0000755\0' + '0000000\0' + '0000000\0');
    put(b, 124, octal(length, 11) + '\0' + octal(changed, 11) + '\0' + '        ' + kind);
    put(b, 257, 'ustar\0' + '00');
    put(b, 148, octal(b.reduce((n, x) => n + x, 0), 6) + '\0 ');
    return b;
  };
  const padded = (data, length) => parts.push(data, block((512 - (length % 512)) % 512));
  for (const [name, file] of files) {
    const at = Math.max(0, Math.floor(file.lastModified / 1000));
    // The real name comes first, as a record that starts with its own length.
    const rest = ` path=${name}\n`, long = text.encode(rest).length;
    let n = long + 1;
    while (String(n).length + long > n) n++;
    const record = text.encode(n + rest);
    parts.push(header('name', 'x', record.length, at));
    padded(record, record.length);
    parts.push(header('file', '0', file.size, at));
    padded(file, file.size);
  }
  return new Blob([...parts, block(1024)], { type: 'application/x-tar' });
}
