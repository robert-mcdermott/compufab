// Writes docs/commands.md from what the program says about itself. With --check
// it only says whether that is up to date.
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { hostname, tmpdir } from 'node:os';
import { join } from 'node:path';

const root = join(import.meta.dirname, '..'), file = join(root, 'docs/commands.md');
const dir = mkdtempSync(join(tmpdir(), 'cfab-commands-')), program = join(dir, 'cfab');
execFileSync('go', ['build', '-o', program, './cmd/cfab'], { cwd: root, env: { ...process.env, CGO_ENABLED: '0' }, stdio: 'inherit' });
const env = { PATH: process.env.PATH, HOME: '/home/you' };
const say = (...args) => { const r = spawnSync(program, args, { env, encoding: 'utf8' }); return r.stdout + r.stderr; };
// Some defaults are paths on this computer, or its name. On Linux the paths are these.
const plain = (text) => text.replaceAll(`(default "${hostname()}")`, "(default: the machine's own name)").replace(/\/home\/you\/\.local/g, '~/.local').replace(/\/home\/you\/(Library\/Application Support|\.config)\//g, '~/.config/').replace(/~\/\.config\/cfab\/(server|agent)"/g, '~/.config/cfab/$1", or as root "/var/lib/cfab/$1"');
const cell = (text) => text.replace(/\|/g, '\\|').replace(/</g, '&lt;').replace(/\*/g, '\\*');

let out = `# All commands

\`cfab help\` prints this list, and \`--help\` after a command prints its options. Options go before anything else that a command
needs. This page is written by the program itself.
`;
const seen = new Set();
for (const line of say('help').split('\n').slice(1)) {
  if (/^Add --help/.test(line)) break;
  if (/^\S/.test(line)) { out += `\n## ${line}\n`; continue; }
  const m = line.match(/^  (cfab .*?)(?:  +(.*))?$/);
  if (!m) continue;
  const [, usage, what] = m, words = usage.split(' ').slice(1);
  const rest = words.findIndex((w) => !/^[a-z][a-z-]*$/.test(w)); // "nodes drain | resume NODE" is two commands with the same options.
  const name = words.slice(0, rest < 0 ? undefined : rest).join(' ');
  const help = plain(say(...name.split(' '), '--help'));
  out += `\n### \`${usage}\`\n\n${what ? what[0].toUpperCase() + what.slice(1) + '.' : 'Log in, with a token from the portal or from an administrator.'}\n`;
  if (seen.has(name)) continue;
  seen.add(name);
  const options = [...help.matchAll(/^  -(\S+)(?: ([^\t\n]+))?(?:\n    )?\t(.*)$/gm)];
  if (options.length) out += `\n| Option | |\n|---|---|\n${options.map(([, name, value, text]) => `| \`${name.length > 1 ? '--' : '-'}${name}${value ? ' ' + (/^(int|float)$/.test(value) ? 'NUMBER' : value.toUpperCase().replace(/ /g, '-')) : ''}\` | ${cell(text[0].toUpperCase() + text.slice(1))} |`).join('\n')}\n`;
}
rmSync(dir, { recursive: true });
if (process.argv.includes('--check')) {
  if (readFileSync(file, 'utf8') !== out) { console.error('docs/commands.md is out of date. Run: node website/commands.mjs'); process.exit(1); }
} else writeFileSync(file, out);
