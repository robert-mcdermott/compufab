// whole keeps the words of a command together, so that no line ends within "--cpus".
export const whole = (html) => html.replace(/\S*-\S*/g, '<span>$&</span>');

// Turns the Markdown of the guides into HTML. It knows what they use: headings,
// paragraphs, lists, tables, code, pictures, links, bold and code in a line.
export const escape = (s) => s.replace(/&(?!(?:[a-z]+|#\d+);)/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// slug names a heading as GitHub does, so that links work in both places.
export const slug = (text) => text.toLowerCase().replace(/[`*]/g, '').replace(/[^\p{L}\p{N} _-]/gu, '').trim().replace(/ /g, '-');

// markdown calls link(address) and picture(name, alt, caption) for what depends on the site.
export function markdown(source, { link, picture }) {
  const headings = [], used = {};
  const inline = (text) => {
    const kept = [];
    const keep = (html) => `\u0000${kept.push(html) - 1}\u0000`;
    text = text.replace(/`([^`]+)`/g, (_, code) => keep(`<code>${escape(code)}</code>`)).replace(/\\([*|~_<])/g, (_, c) => keep(escape(c)));
    text = escape(text.replace(/&lt;/g, '<'));
    text = text.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, words, to) => `<a href="${link(to)}">${words}</a>`);
    text = text.replace(/\*\*([\s\S]+?)\*\*/g, '<strong>$1</strong>').replace(/(^|[^\w*])\*([^*\s][^*]*)\*/g, '$1<em>$2</em>');
    for (let last; last !== text;) { last = text; text = text.replace(/\u0000(\d+)\u0000/g, (_, i) => kept[i]); }
    return text;
  };
  const cells = (row) => row.trim().replace(/^\||\|$/g, '').split(/(?<!\\)\|/).map((c) => c.trim());
  const table = (rows) => {
    const [head, , ...body] = rows.map(cells), named = head.some(Boolean);
    return `<div class="table" tabindex="0" role="region" aria-label="Table"><table>${named ? `<thead><tr>${head.map((c) => `<th scope="col">${inline(c)}</th>`).join('')}</tr></thead>` : ''}<tbody>${body.map((r) => `<tr>${r.map((c) => `<td>${inline(c)}</td>`).join('')}</tr>`).join('')}</tbody></table></div>`;
  };
  function blocks(lines) {
    const out = [];
    for (let i = 0; i < lines.length;) {
      const line = lines[i];
      let m;
      if (!line.trim()) { i++; continue; }
      if ((m = line.match(/^```(\w*)/))) {
        const from = ++i;
        while (i < lines.length && !lines[i].startsWith('```')) i++;
        const text = lines.slice(from, i++).join('\n'), [method, path] = text.split(' ');
        out.push(m[1] === 'http' ? `<p class="request ${method.toLowerCase()}"><b>${method}</b> <code>${escape(path).replace(/\//g, '/<wbr>').replace(/\{\w+\}/g, '<i>$&</i>')}</code></p>` : `<div class="code${m[1] === 'bash' ? ' shell' : ''}"><pre tabindex="0"><code>${m[1] === 'bash' ? whole(escape(text)) : escape(text)}</code></pre></div>`);
      } else if ((m = line.match(/^(#{1,4}) (.*)/))) {
        let id = slug(m[2]);
        used[id] = (used[id] ?? -1) + 1;
        if (used[id]) id += `-${used[id]}`;
        headings.push({ level: m[1].length, id, text: m[2].replace(/[`*]/g, '') });
        out.push(m[1].length === 1 ? `<h1>${inline(m[2])}</h1>` : `<h${m[1].length} id="${id}">${inline(m[2])}<a class="anchor" href="#${id}" aria-label="Link to this section">#</a></h${m[1].length}>`);
        i++;
      } else if ((m = line.match(/^!\[([^\]]*)\]\((\S+)(?: "([^"]*)")?\)$/))) {
        out.push(picture(m[2], m[1], m[3]));
        i++;
      } else if (/^\|/.test(line)) {
        const from = i;
        while (i < lines.length && /^\|/.test(lines[i])) i++;
        out.push(table(lines.slice(from, i)));
      } else if ((m = line.match(/^(-|\d+\.) /))) {
        const kind = m[1] === '-' ? 'ul' : 'ol', items = [];
        while (i < lines.length && (m = lines[i].match(/^(-|\d+\.) +/)) && (m[1] === '-') === (kind === 'ul')) {
          const item = [lines[i++].slice(m[0].length)];
          while (i < lines.length && (/^ {2,}/.test(lines[i]) || (!lines[i].trim() && /^ {2,}\S/.test(lines[i + 1] || '')))) item.push(lines[i++].replace(new RegExp(`^ {1,${m[0].length}}`), ''));
          items.push(item);
          while (i < lines.length && !lines[i].trim() && /^(-|\d+\.) /.test(lines[i + 1] || '')) i++;
        }
        out.push(`<${kind}>${items.map((x) => { const html = blocks(x); return `<li>${html.startsWith('<p>') ? html.replace(/^<p>([\s\S]*?)<\/p>/, '$1') : html}</li>`; }).join('')}</${kind}>`);
      } else {
        const from = i;
        while (i < lines.length && lines[i].trim() && !(i > from && /^(```|#{1,4} |\||- |\d+\. |!\[)/.test(lines[i]))) i++;
        out.push(`<p>${inline(lines.slice(from, i).join('\n'))}</p>`);
      }
    }
    return out.join('\n');
  }
  return { html: blocks(source.split('\n')), headings };
}
