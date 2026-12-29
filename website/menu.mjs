// The guides, in the order in which they appear. Each is docs/NAME.md, with a
// short name for the menu and a sentence about it.
export const menu = [
  ['Start', [
    ['overview', 'What CompuFab is', 'The parts, the words it uses, and when it fits.'],
    ['quick-start', 'Quick start', 'A server, a pool and a notebook on one machine, in about ten minutes.'],
  ]],
  ['Use a pool', [
    ['notebooks', 'Notebooks and apps', 'Open JupyterLab, with or without a GPU, and find your files again.'],
    ['jobs', 'Jobs', 'Start one, follow it, and see why it has to wait.'],
    ['files', 'Files', 'What is kept, where, and how to get results.'],
    ['command-line', 'The command line', 'Everything the portal does, from a terminal or a script.'],
    ['api', 'The API', 'The same from your own programs, with a script to begin with.'],
    ['assistants', 'AI assistants', 'Let Claude Code or another assistant run jobs for you, within limits.'],
  ]],
  ['Run a pool', [
    ['setup', 'Set up a pool', 'The whole way, from choosing a server to the first notebook.'],
    ['install', 'Installing', 'With one command, without administrator rights, or without internet.'],
    ['machines', 'Machines and GPUs', 'What owners offer, how to add a machine, and how to take it out.'],
    ['people', 'People and projects', 'Invitations, lost passwords, and limits.'],
    ['catalog', 'Apps in the catalog', 'Add any web app that runs in a container.'],
    ['team-apps', 'Apps for a team', 'A wiki or a tool that a whole project uses, and that keeps running.'],
    ['private-images', 'Private images', 'Logins for images that not everyone may download, and who can use them.'],
    ['storage', 'Storage', 'Shared storage, and a server disk that does not fill up.'],
    ['sign-in', 'Single sign-on', 'Optional: Microsoft Entra ID or another OpenID Connect provider.'],
    ['monitoring', 'Monitoring', 'The dashboard, metrics for Prometheus, and the audit log.'],
    ['backup', 'Updates and backups', 'One command each, while jobs go on.'],
  ]],
  ['Reference', [
    ['troubleshooting', 'When something goes wrong', 'Messages, what they mean, and what to do.'],
    ['commands', 'All commands', 'Every command with its options.'],
    ['api-reference', 'API reference', 'Every request, what it takes and what comes back.'],
    ['security', 'Security', 'What is protected, how, and what is not.'],
    ['architecture', 'Architecture', 'How it works inside, and why it is built this way.'],
    ['roadmap', 'Roadmap', 'What is built, what comes next, and what is not planned.'],
    ['changes', 'Release notes', 'What each release brings.'],
  ]],
];
