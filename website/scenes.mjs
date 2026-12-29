// What the pictures on the website show. Each is taken from the real portal,
// with the invented pool of internal/server/demo_test.go.
//
//   who    the person who is signed in
//   at     the portal's page, where {name} stands for the ID of a run
//   ready  what has to be there first
//   does   what to do then, in the page
//   size   of the window
//   title, says   the caption in the gallery
//   alt    what someone sees there
const wide = [1120, 760], form = [1000, 820], phone = [390, 844];

export const scenes = {
  jupyterlab: { real: true, kind: 'Work', guide: 'notebooks', // See jupyter.mjs.
    title: 'JupyterLab', says: 'It runs on a machine of the pool and opens in your browser. Only you can open it.',
    alt: 'A notebook in JupyterLab with text, code and a bar chart, and a list of files beside it.' },
  dashboard: { who: 'maya', at: '', ready: '.machine', size: [1320, 960], kind: 'Pool', guide: 'monitoring',
    title: 'The dashboard', says: 'What is free, in one sentence. CPUs are blue, memory is teal and GPUs are orange, and your own runs are the strong ones.',
    alt: 'The dashboard says how many CPUs, how much memory and how many GPUs are free. A card for each machine shows which runs hold its CPUs, memory and GPUs.' },
  load: { who: 'admin', at: '?view=load', ready: '.plot', size: [1320, 960], kind: 'Pool', guide: 'monitoring',
    title: 'Reserved and used', says: 'Reserved is what people asked for. Used is what their programs really take.',
    alt: 'The Load view says that all GPUs but one are reserved and one is hardly used. Three charts show GPUs, CPUs and memory over the last 24 hours.' },
  machine: { who: 'admin', at: 'machines/gpu-1', ready: 'dl.facts', size: wide, kind: 'Pool', guide: 'machines',
    title: 'One machine', says: 'Who runs what there, how much of it they use, and what its owner offers.',
    alt: 'The page of the machine gpu-1, with bars for its CPUs and memory and a table of the runs on it.' },
  'add-machine': { who: 'admin', at: '', ready: '.machine', does: `document.querySelector('[data-key=add]').click()`, then: 'dialog[open] pre, dialog[open] code', size: [1180, 700], kind: 'Pool', guide: 'machines',
    title: 'Add a machine', says: 'Two commands to paste on it. It connects out to the server and opens no port.',
    alt: 'A dialog with the command that installs CompuFab and the one that lets the machine join.' },
  apps: { who: 'maya', at: 'apps', ready: '.cards', size: wide, kind: 'Work', guide: 'notebooks',
    title: 'Apps', says: 'Notebooks and other web apps, and the workspaces that keep your files.',
    alt: 'The Apps page lists a running JupyterLab with an Open button, two apps of the team, the catalog with four apps, and the workspace called main.' },
  launch: { who: 'maya', at: 'launch/jupyterlab-gpu', ready: 'form', size: form, kind: 'Work', guide: 'notebooks',
    title: 'Launch a notebook', says: 'The defaults are fine to begin with. Ask for more when you need it.',
    alt: 'A form to launch JupyterLab with a GPU, with fields for the workspace, CPUs, memory, GPUs and project.' },
  'new-run': { who: 'maya', at: 'new', ready: 'form', size: [1000, 1040], kind: 'Work', guide: 'jobs',
    does: `const set = (n, v) => { const e = document.querySelector('[name=' + n + ']'); e.value = v; e.dispatchEvent(new Event('input', { bubbles: true })); };
      set('image', 'docker.io/library/python:3.12-slim-bookworm'); set('command', 'python train.py --out /outputs'); set('cpus', '2'); set('memory', '4GiB');
      const d = new DataTransfer(), i = document.querySelector('.drop input'); d.items.add(new File(['x'.repeat(4608)], 'train.py')); d.items.add(new File(['x'.repeat(65536)], 'labels.csv')); i.files = d.files; i.dispatchEvent(new Event('change'));`,
    title: 'Start a job', says: 'An image, a command, files from your computer and how much it needs. The form says what could start right away.',
    alt: 'The New job form with a container image, a shell command, two files to send, 2 CPUs and 4 GiB of memory filled in.' },
  run: { who: 'maya', at: 'runs/{train-unet-fold3}', ready: 'pre:not([hidden])', size: [1120, 860], kind: 'Work', guide: 'jobs',
    title: 'Follow a job', says: 'Its output as it is written, and how busy its GPUs are.',
    alt: 'The page of the running job train-unet-fold3 with its machine, its two GPUs, how much of them it uses, and the output of the training so far.' },
  results: { who: 'maya', at: 'runs/{evaluate-fold1}', ready: 'pre:not([hidden])', size: [1120, 860], kind: 'Work', guide: 'files',
    title: 'Files of a job', says: 'Whatever a job leaves in /outputs is there to download, from any machine.',
    alt: 'The page of a finished job with three files to download and the output it wrote.' },
  waiting: { who: 'maya', at: 'runs/{train-unet-fold4}', ready: '.now', size: [1120, 680], kind: 'Work', guide: 'jobs',
    title: 'Why a job waits', says: 'It names what is missing, on which machine, and when that will be free at the latest.',
    alt: 'The page of a waiting job. It needs two RTX A6000 GPUs, and a table says for each machine why it is not there.' },
  runs: { who: 'maya', at: 'runs', ready: 'table', size: [1320, 760], kind: 'Work', guide: 'jobs',
    title: 'All your runs', says: 'What waits, what runs, and what has finished or failed, and why.',
    alt: 'A table of jobs and apps with their state, project, what they reserved and how long they took.' },
  projects: { who: 'admin', at: 'projects', ready: 'main section, main table, main article', size: [1320, 690], kind: 'Administration', guide: 'people',
    title: 'Projects and limits', says: 'How much each project may use at once, and how much it uses now.',
    alt: 'The projects genomics, imaging and teaching with their members and their limits for CPUs, memory and GPUs.' },
  people: { who: 'admin', at: 'people', ready: 'table', size: [1320, 690], kind: 'Administration', guide: 'people',
    title: 'People', says: 'Invite someone with a link that works once. No email server is needed.',
    alt: 'A table of people with their role and projects.' },
  template: { who: 'admin', at: 'template/files', ready: 'form', size: form, kind: 'Administration', guide: 'catalog',
    title: 'Add an app', says: 'Any container that serves a web page can be in the catalog.',
    alt: 'The form for an app in the catalog, with its title, image, command, port and the directory for files.' },
  'team-app': { who: 'admin', at: 'team/wiki', ready: 'dl.facts', size: [1120, 760], kind: 'Administration', guide: 'team-apps',
    title: 'An app for a team', says: 'It has one address for everyone in the project, runs all the time and starts again by itself.',
    alt: 'The page of a team app called Team wiki, with its address, a newer version in the catalog, and the machine that has its files.' },
  'private-images': { who: 'admin', at: 'registries', ready: 'table', size: [1120, 560], kind: 'Administration', guide: 'private-images',
    title: 'Private images', says: 'Logins for images that are not public, and which projects may use them.',
    alt: 'A table of three logins for private images, with the projects that may use each and when it was last used.' },
  storage: { who: 'admin', at: 'storage', ready: 'main h1', size: [1120, 680], kind: 'Administration', guide: 'monitoring',
    title: 'Storage', says: 'For how many days to keep logs and files, and how much space they take.',
    alt: 'The Storage page with how long logs and outputs are kept and how much space they use.' },
  audit: { who: 'admin', at: 'audit', ready: 'table', size: [1320, 760], kind: 'Administration', guide: 'monitoring',
    title: 'Audit log', says: 'Who did what, when, and from which address.',
    alt: 'A table of actions with the time, the person, the address and what was changed.' },
  'sign-in': { who: '', at: '', ready: 'form', size: [1000, 640], kind: 'Administration', guide: 'people',
    title: 'Sign in', says: 'Local accounts are enough. Signing in with your organization is optional.',
    alt: 'The sign-in page with fields for a name and a password.' },
  phone: { who: 'maya', at: '', ready: '.machine', size: phone, mobile: true, kind: 'Pool', guide: 'monitoring',
    title: 'On a phone', says: 'Look after your work from anywhere you can reach the server.',
    alt: 'The dashboard on a phone.' },
  'phone-run': { who: 'maya', at: 'runs/{train-unet-fold3}', ready: 'pre:not([hidden])', size: phone, mobile: true, kind: 'Pool', guide: 'jobs',
    title: 'A job on a phone', says: 'Its state, its output and a button to stop it.',
    alt: 'The page of a running job on a phone.' },
};
