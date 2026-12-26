// Draws the blocks at the edge of a colored band. They are those of the logo,
// packed like runs on machines: each rests on others, and gaps are left on top.
const wide = 40, high = 44, gap = 8;

export function blocks(seed, { columns = 72, chances = [1, 0.8, 0.55, 0.34], shares = { d: 0.4, a: 0.2, b: 0.15, c: 0.14, w: 0.05, e: 0.06 } } = {}) {
  const random = () => { seed = (seed + 0x6d2b79f5) | 0; let t = Math.imul(seed ^ (seed >>> 15), 1 | seed); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 2 ** 32; };
  const heights = Array(columns).fill(0), rows = chances.length, list = [], drawn = Object.fromEntries(Object.keys(shares).map((k) => [k, 0]));
  let last = '', total = 0;
  chances.forEach((chance, row) => {
    for (let x = 0; x < columns;) {
      const n = Math.min(columns - x, [1, 2, 2, 3, 3, 4, 5][Math.floor(random() * 7)]);
      if (random() > chance || heights.slice(x, x + n).some((h) => h < row)) { x++; continue; }
      // Every color gets its share, and no bright one follows itself.
      const able = Object.keys(shares).filter((k) => drawn[k] <= total * shares[k] && (k !== last || k === 'd')), look = able[Math.floor(random() * able.length)] || 'd';
      drawn[look] += n;
      total += n;
      heights.fill(row + 1, x, x + n);
      list.push(`<rect class="${(last = look)}" x="${x * wide + gap / 2}" y="${(rows - row - 1) * high}" width="${n * wide - gap}" height="${high - gap}" rx="10" style="--t:${row * 170 + Math.floor(random() * 260)}ms"/>`);
      x += n;
    }
  });
  return `<svg class="blocks" width="${columns * wide}" height="${rows * high}" viewBox="0 0 ${columns * wide} ${rows * high}" aria-hidden="true">${list.join('')}</svg>`;
}
