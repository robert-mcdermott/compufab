// The small model on the home page. It follows the two main rules of the real
// scheduler: a run goes to the fullest machine that has room, and the first
// one that has to wait gets a machine kept for it.
(() => {
  const machines = [
    { name: 'gpu-1', cpus: 16, gpus: 2 },
    { name: 'arm-1', cpus: 10, gpus: 1 },
    { name: 'desk-12', cpus: 12, offered: 8, gpus: 1, kept: true },
    { name: 'bench-3', cpus: 14, gpus: 0 },
  ].map((m) => ({ offered: m.cpus, ...m, cells: Array(m.cpus).fill(null), chips: Array(m.gpus).fill(null) }));
  const kinds = {
    notebook: { what: 'Your notebook', cpus: 2, gpus: 0, lasts: 16 },
    job: { what: 'Your job', cpus: 6, gpus: 0, lasts: 12 },
    training: { what: 'Your training', cpus: 8, gpus: 2, lasts: 14 },
  };
  const root = document.getElementById('model'), told = document.getElementById('told'), hold = document.getElementById('hold');
  const free = (m) => ({ cpus: m.offered - m.cells.filter(Boolean).length, gpus: m.kept ? 0 : m.chips.filter((c) => !c).length });
  const fits = (m, r, f = free(m)) => f.cpus >= r.cpus && f.gpus >= r.gpus;
  const could = (m, r) => m.offered >= r.cpus && (m.kept ? 0 : m.gpus) >= r.gpus;
  const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
  let queue = [], running = [], now = 0, paused = still;

  const rows = machines.map((m) => {
    const row = document.createElement('div');
    row.className = 'row';
    row.innerHTML = `<div class="about"><b>${m.name}</b><span></span></div><div class="holds"><div class="ticks">${'<i></i>'.repeat(m.cpus)}</div><div class="gpus">${'<i></i>'.repeat(m.gpus)}</div></div>`;
    return row;
  });
  root.querySelector('.rows').replaceChildren(...rows);

  const say = (n, what) => `${n || 'no'} ${what}${n === 1 ? '' : 's'}`;

  function draw() {
    const first = queue[0], aim = first && keptFor(first);
    machines.forEach((m, k) => {
      const f = free(m), look = (r) => (r ? (r.mine ? 'yours' : 'others') : '');
      rows[k].querySelector('.about span').textContent = `${say(f.cpus, 'CPU')}${m.gpus && !m.kept ? ` and ${say(f.gpus, 'GPU')}` : ''} free`;
      rows[k].querySelectorAll('.ticks i').forEach((e, i) => { e.className = i < m.offered ? look(m.cells[i]) : 'kept'; e.style.setProperty('--n', i); });
      rows[k].querySelectorAll('.gpus i').forEach((e, i) => { e.className = m.kept ? 'kept' : look(m.chips[i]); if (m === aim && first.gpus && !m.kept) e.classList.add('aim'); });
    });
  }

  // keptFor is the machine on which the first in line will find room soonest.
  function keptFor(r) {
    const when = (m) => {
      const f = free(m), left = running.filter((x) => x.on === m).sort((a, b) => a.until - b.until);
      if (fits(m, r, f)) return now;
      for (const x of left) { f.cpus += x.cpus; f.gpus += x.gpus; if (fits(m, r, f)) return x.until; }
      return Infinity;
    };
    return machines.filter((m) => could(m, r)).sort((a, b) => when(a) - when(b))[0];
  }

  function start(r, m) {
    r.on = m;
    r.until = now + r.lasts;
    for (const [list, n] of [[m.cells, r.cpus], [m.chips, r.gpus]]) for (let i = 0, left = n; left; i++) if (!list[i]) { list[i] = r; left--; }
    running.push(r);
  }

  function place() {
    let kept = null;
    for (const r of [...queue]) {
      const m = machines.filter((m) => m !== kept && fits(m, r)).sort((a, b) => free(a).cpus - r.cpus - (free(b).cpus - r.cpus) || free(a).gpus - free(b).gpus)[0];
      if (m) {
        const waited = r.waited;
        queue = queue.filter((x) => x !== r);
        start(r, m);
        if (r.mine) told.textContent = waited ? `There is room now: ${r.what.toLowerCase()} runs on ${m.name}.` : `${r.what} runs on ${m.name}, ${r.gpus ? 'the only machine with two GPUs.' : 'the fullest machine with enough room. That leaves the larger gaps for larger work.'}`;
      } else {
        kept ??= keptFor(r);
        if (r.mine && !r.waited) told.textContent = queue[0] === r ? `${r.what} waits: it needs ${r.gpus ? `${r.gpus} GPUs and ` : ''}${r.cpus} CPUs on one machine. ${kept.name} is kept for it, and nothing smaller can jump in there.` : `${r.what} waits behind an earlier one. It starts by itself as soon as there is room.`;
        r.waited = true;
      }
    }
  }

  function finish() {
    for (const r of running.filter((r) => r.until <= now)) {
      for (const list of [r.on.cells, r.on.chips]) list.forEach((x, i) => { if (x === r) list[i] = null; });
      if (r.mine && !queue.some((x) => x.mine)) told.textContent = `${r.what} is done, and ${r.on.name} has room again.`;
    }
    running = running.filter((r) => r.until > now);
  }

  const others = [[3, 0], [2, 0], [5, 0], [4, 1], [1, 0], [2, 1], [6, 0]];
  let next = 0;
  const other = (lasts) => { const [cpus, gpus] = others[next++ % others.length]; return { cpus, gpus, lasts }; };

  function tick() {
    now++;
    finish();
    if (now % 4 === 0 && queue.length < 2) queue.push(other(6 + ((now * 5) % 9)));
    place();
    draw();
  }

  // As it looks at first
  for (const [k, r] of [[0, { cpus: 6, gpus: 1, lasts: 9 }], [1, { cpus: 3, gpus: 1, lasts: 13 }], [2, { cpus: 2, gpus: 0, lasts: 26, mine: true, what: 'Your notebook' }], [2, { cpus: 3, gpus: 0, lasts: 9 }], [3, { cpus: 5, gpus: 0, lasts: 17 }], [3, { cpus: 2, gpus: 0, lasts: 6 }]]) start(r, machines[k]);
  draw();
  root.querySelector('.ask').hidden = false;
  for (const b of root.querySelectorAll('[data-ask]')) b.onclick = () => {
    told.setAttribute('role', 'status');
    if (queue.filter((r) => r.mine).length > 3) { told.textContent = 'You have four things waiting. Give the pool a moment.'; return; }
    queue.push({ ...kinds[b.dataset.ask], mine: true });
    if (paused) { now += 4; finish(); } // Otherwise nothing would ever end.
    place();
    draw();
  };
  hold.textContent = paused ? 'Let it run' : 'Pause';
  hold.onclick = () => { paused = !paused; hold.textContent = paused ? 'Let it run' : 'Pause'; };
  setInterval(() => { if (!paused && !document.hidden) tick(); }, 1000);
})();
