// Draws preview.png, which other sites show when someone links to this one.
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { launch } from './chrome.mjs';

const here = import.meta.dirname, picture = readFileSync(join(here, '../docs/images/dashboard.webp')).toString('base64');
const chrome = await launch(), page = await (await chrome.context()).page();
await page.view(1200, 630, { scale: 1 });
const { frameTree } = await page.call('Page.getFrameTree');
await page.call('Page.setDocumentContent', { frameId: frameTree.frame.id, html: `<!doctype html><style>
  body { margin: 0; width: 1200px; height: 630px; overflow: hidden; background: #1d4ed8; color: #fff; font-family: system-ui, sans-serif; position: relative; }
  .brand { position: absolute; left: 64px; top: 52px; display: flex; gap: 14px; align-items: center; font-size: 32px; font-weight: 750; letter-spacing: -0.02em; }
  h1 { position: absolute; left: 64px; top: 112px; margin: 0; font-size: 78px; line-height: 1.02; letter-spacing: -0.04em; font-weight: 780; }
  img { position: absolute; left: 64px; top: 316px; width: 1072px; border-radius: 14px 14px 0 0; }
  div.crop { position: absolute; left: 64px; top: 312px; width: 1072px; height: 318px; border-radius: 14px 14px 0 0; overflow: hidden; background: #f3f4f6; }
  div.crop img { left: 0; top: -222px; width: 1072px; border-radius: 0; }
</style><div class="brand"><svg width="40" height="40" viewBox="0 0 16 16" fill="#fff"><rect x="1" y="2" width="9" height="5" rx="1.5"/><rect x="11.5" y="2" width="3.5" height="5" rx="1.5" fill="#8fb0ff"/><rect x="1" y="9" width="3.5" height="5" rx="1.5"/><rect x="6" y="9" width="9" height="5" rx="1.5" fill="#8fb0ff"/></svg>CompuFab</div>
<h1>Many machines.<br>One computer.</h1><div class="crop"><img src="data:image/webp;base64,${picture}"></div>` });
await page.run('Promise.all([...document.images].map((i) => i.decode()))');
writeFileSync(join(here, 'preview.png'), await page.shot('png'));
await chrome.close();
