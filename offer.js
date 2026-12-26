// What the owner of a machine lets the pool use, to try out on the home page.
// It writes the command that sets the same on a real machine.
(() => {
  const root = document.getElementById('offer'), all = { cpus: 12, memory: 64 };
  const find = (name) => root.querySelector(`[name=${name}]`), [cpus, memory, gpu] = ['cpus', 'memory', 'gpu'].map(find);
  const say = (n) => `${n} CPU${n === 1 ? '' : 's'}`;
  const list = (words) => (words.length > 1 ? `${words.slice(0, -1).join(', ')} and ${words.at(-1)}` : words[0]);
  function draw() {
    if (cpus.value === '0') cpus.value = 1; // For the real command, 0 means all.
    if (memory.value === '0') memory.value = 4;
    const c = Number(cpus.value), m = Number(memory.value), lent = gpu.checked;
    root.querySelectorAll('.ticks i').forEach((e, i) => (e.className = i < c ? 'yours' : 'kept'));
    root.querySelector('.stripe .yours').style.flexGrow = m;
    root.querySelector('.stripe .kept').style.flexGrow = all.memory - m;
    root.querySelector('.gpus i').className = lent ? 'yours' : 'kept';
    root.querySelector('output[for=offer-cpus]').textContent = `${c} of ${all.cpus}`;
    root.querySelector('output[for=offer-memory]').textContent = `${m} of ${all.memory} GiB`;
    const kept = [c < all.cpus && say(all.cpus - c), m < all.memory && `${all.memory - m} GiB`, !lent && 'the GPU'].filter(Boolean);
    root.querySelector('.told').textContent = `The pool may use ${list([say(c), `${m} GiB`, lent && 'the GPU'].filter(Boolean))}. ${kept.length ? `You keep ${list(kept)} for yourself.` : 'You can still take all of it back at any time.'}`;
    root.querySelector('code').innerHTML = `sudo cfab agent offer <span>--cpus ${c}</span> <span>--memory ${m}GiB</span> <span>--gpu ${lent ? 'all' : 'none'}</span>`;
  }
  for (const e of [cpus, memory, gpu]) { e.disabled = false; e.addEventListener('input', draw); }
  draw();
})();
