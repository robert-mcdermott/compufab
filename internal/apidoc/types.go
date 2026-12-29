package main

import "compufab/internal/api"

// kind is one type of the API: a schema in the document, and a section of the
// page.
type kind struct {
	name string // What it is called here, if not as in Go.
	of   any    // A value of it, which is also the example.
	// sent means that people send it. Then only what has a star below must be
	// there, and anything that is not listed is refused.
	sent    bool
	without string // A field that nobody can send.
	about   string
	// words has a line for each field: "name: what it is". After the name, a
	// star marks what must be sent, and {a|b} lists all possible values.
	words string
}

const teamWords = `title: What people call it. Without it, the title of the template.
cpus: How many CPU cores to reserve.
memory: How much memory to reserve.
disk: How much it may write on its machine, together with its files.
gpus: How many whole GPUs to reserve. 0 means none, even if the template has some.
gpu_model: The model that each GPU must be. Empty means any.
gpu_memory: How much memory each GPU must have at least.
env: Variables for the app, by name, on top of those of the template.
no_files: Whether it keeps no files. Then it can run on any machine.`

// kinds are in the order of the page.
var kinds = []kind{
	{name: "NewRun", of: newRun, sent: true, without: "app", about: "A job to run, and what it needs.", words: `
image*: The container image to use, such as docker.io/library/python:3.12-slim-bookworm.
name: What to call it, in at most 100 characters. Several runs can have the same name.
command: The command and each of its arguments. Without it, the image runs its own.
env: Variables for the program, by name.
cpus: How many CPU cores to reserve. Parts such as 0.5 are fine. Without it, 1.
memory: How much memory to reserve. A run that needs more is stopped. Without it, 1GiB.
disk: How much the run may write on its machine, together with what its workspace there holds. Without it, 5GiB.
gpus: How many whole GPUs to reserve, up to 64.
gpu_model: The model that each GPU must be, such as "A100". Whole words count, so "L4" does not mean an "L40S".
gpu_memory: How much memory each GPU must have at least.
time_limit: Stop the run after this long. One with a limit can often start sooner.
on_node_loss {wait|rerun}: What to do if its machine disappears: wait for it to come back, or start again on another one, which may do the work twice. Without it, "wait".
outputs: The directory in the container whose files are kept when the run ends. Without it, /outputs.
upload: The ID of files that you have sent. The run finds them in /job, and its command starts there.
workspace: The name of a workspace with files that outlive the run, or a shared storage such as "shared/lab".
workspace_path: Where the container finds the workspace. Without it, /workspace.
`},
	{of: launch, sent: true, about: "An app to start. What is left out comes from its template.", words: `
template*: The name of the app in the catalog.
name: What to call it.
cpus: How many CPU cores to reserve.
memory: How much memory to reserve.
disk: How much it may write on its machine, together with what its workspace there holds.
gpus: How many whole GPUs to reserve. 0 means none, even if the template has some.
gpu_model: The model that each GPU must be. Empty means any.
gpu_memory: How much memory each GPU must have at least.
time_limit: Stop the app after this long, even if someone is using it.
idle_after: Stop the app after this long without use. "0s" means never.
workspace: The name of a workspace, a shared storage such as "shared/lab", or "none". Without it, the workspace "main", which is made if there is none yet.
`},
	{of: running, about: "A job or an app, from the moment it was submitted.", words: `
id: Its ID.
project: The project it belongs to.
user: Who started it.
spec: What was asked for, with everything that was left out filled in.
state: Where it is in its life.
reason: Why it is in this state, in words, if there is more to say.
stops_at: When it will be stopped because the owner of its machine takes that back. Set some time before.
waiting: Why it has not started, while it is queued.
node: The machine it is on, or was on.
attempt: How often it was given to a machine. It is more than 1 if a machine was lost.
gpus: The GPUs it holds, or held at its end.
gpu_use: What it does with its GPUs, once that is known.
use: What it uses right now, while it runs.
sent: The files that were sent with it.
outputs: The files it left, once it has ended.
app: The state of an app, while it runs.
locked_by: Who locked it, so that nobody stops it by mistake.
assistant: The AI assistant that started it for this person, if one did, as that calls itself.
team_app: The team app that it belongs to, if it is not a person's own.
exit_code: How its program ended. 0 means that all went well.
created_at: When it was submitted.
assigned_at: When it was given to its machine.
started_at: When its program started.
finished_at: When it ended.
log_until: When its log will be deleted, if ever.
log_deleted_at: When its log was deleted.
`},
	{of: running.Spec, about: "What a run asked for.", words: `
name: What it is called.
image: The container image.
command: The command and each of its arguments. Without it, the image runs its own.
env: Variables for the program, by name.
cpus: How many CPU cores are reserved.
memory: How much memory is reserved.
disk: How much it may write on its machine, together with what its workspace there holds.
gpus: How many whole GPUs are reserved.
gpu_model: The model that each GPU must be.
gpu_memory: How much memory each GPU must have at least.
time_limit: It is stopped after this long.
on_node_loss {wait|rerun}: What happens if its machine disappears: wait for it to come back, or start again on another one.
outputs: The directory in the container whose files are kept when it ends.
upload: Only if files were sent with it: the ID that they had.
workspace: The workspace or shared storage with files that outlive it.
workspace_path: Where the container finds the workspace.
app: Only for apps: what the template says about them.
`},
	{of: app, about: "How an app is served. It comes from the template.", words: `
template: The name of the app in the catalog.
version: The version of its template.
port: The port where it listens, inside its container.
ready: A path that answers once the app can be used.
open: The path to show first.
idle_after: It is stopped after this long without use. Without it, never.
background: Paths that the app's page uses by itself, even with nobody there. They do not count as use.
directory: Where it keeps files. Without a workspace, this is an empty directory, and what is in it is lost at the end.
`},
	{of: appStatus, about: "The state of an app that is running.", words: `
ready: Whether it can be used yet.
ready_at: Since when it can be used.
stops_at: When it will be stopped unless someone uses it. This is there only shortly before.
`},
	{of: waiting, about: "Why a run has not started.", words: `
summary: The reason, in a sentence.
position: Its place in line. 1 is the first, and 0 means that it has none yet.
node: The machine that is being kept free for it.
starts_by: When it starts at the latest, if the time limits of other runs promise that.
nodes: Why it is not on each machine. This is there only when asking for one run.
`},
	{of: waiting.Nodes[0], about: "Why a run is not on one machine.", words: `
node: The name of the machine.
why: The reason, in a sentence.
`},
	{of: use, about: "What a run uses right now.", words: `
cpus: How many CPU cores it keeps busy.
memory: How much memory it holds.
`},
	{of: gpuUse, about: "What a run does with all of its GPUs together.", words: `
percent: How busy they were in the last minute, from 0 to 100.
average: How busy they were on average so far.
memory: How much of their memory it holds now.
most_memory: The most it has held so far.
`},
	{of: outputs, about: "The files that a run left.", words: `
state {pending|ready|deleted}: They are pending until the server has copied them, and deleted when they were too old to keep.
files: How many there are.
size: How large they are together.
note: What is worth knowing, such as files that were left out.
until: When they will be deleted, if ever.
deleted_at: When they were deleted.
`},
	{of: upload, about: "Files that wait for a job.", words: `
id: Its ID. Submit a job with this as its upload.
files: How many files there are.
size: How large they are together.
note: What is worth knowing, such as files that were left out.
expires_at: When they will be deleted, unless a job has them by then.
`},
	{name: "SentFiles", of: sent, about: "The files that were sent with a run. They are deleted together with its outputs.", words: `
files: How many there are.
size: How large they are together.
until: When they will be deleted, if ever.
deleted_at: When they were deleted.
`},
	{of: outputList, about: "All files that a run left or that were sent with it, or the first 5000 of them.", words: `
files: The files.
truncated: Whether there are more. The archive has all of them.
`},
	{of: outputList.Files[0], about: "One file of a run.", words: `
path: Its path, below the directory for outputs or below /job.
size: Its size in bytes.
modified: When it was last changed.
`},
	{of: template, about: "One version of an app in the catalog.", words: `
name: Its name, which never changes.
version: The version, counted from 1.
title: Its name for people.
description: What it is, in a sentence or two.
image: The container image.
command: The command and each of its arguments. Without it, the image runs its own.
env: Variables for the program, by name.
cpus: How many CPU cores it gets, unless the person who starts it says otherwise. The same goes for the next five.
memory: How much memory it gets.
disk: How much it may write on its machine, together with what its workspace there holds.
gpus: How many whole GPUs it gets.
gpu_model: The model that each GPU must be.
gpu_memory: How much memory each GPU must have at least.
port: The port where it listens, inside its container.
ready: A path that answers once the app can be used.
open: The path to show first.
workspace: The directory where it keeps the files of its user. Without it, the app keeps none.
idle_after: It is stopped after this long without use. Without it, never.
background: Paths that the app's page uses by itself, even with nobody there. They do not count as use.
created_by: Who saved this version. Without it, the version came with CompuFab.
created_at: When it was saved.
`},
	{name: "NewTemplate", of: newTemplate, sent: true, about: "An app for the catalog, or a new version of one.", words: `
image*: The container image. Name an exact version of it.
port*: The port where the app listens, inside its container.
name: If it is there, it must be the name in the address.
title: Its name for people. Without it, the name in the address.
description: What it is, in at most 500 characters.
command: The command and each of its arguments. Without it, the image runs its own.
env: Variables for the program, by name.
cpus: How many CPU cores it gets, unless the person who starts it says otherwise. The same goes for the next five. Without it, 1.
memory: How much memory it gets. Without it, 1GiB.
disk: How much it may write on its machine, together with what its workspace there holds. Without it, 5GiB.
gpus: How many whole GPUs it gets.
gpu_model: The model that each GPU must be.
gpu_memory: How much memory each GPU must have at least.
ready: A path that answers once the app can be used. Without it, /.
open: The path to show first. Without it, /.
workspace: The directory where it keeps the files of its user, such as /workspace. Without it, the app keeps none.
idle_after: Stop it after this long without use. Without it, never.
background: Up to 20 paths that the app's page uses by itself, even with nobody there. They do not count as use.
version: Ignored, as are the next two. So you can get a template, change it and send it back.
created_by: Ignored.
created_at: Ignored.
`},
	{of: workspace, about: "A place for files that outlive a run.", words: `
name: Its name. That of a shared storage begins with "shared/".
shared: Whether it is shared storage, which can be on several machines.
nodes: The machines that have it. A new workspace has none until its first use.
runs: The IDs of unfinished runs that use it.
size: How much it holds, if known.
note: Why it cannot be used, if so.
created_at: When it was made.
last_used_at: When a run last used it.
`},
	{of: api.NewWorkspace{Name: "thesis"}, sent: true, about: "A workspace to make.", words: `
name*: Its name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit.
`},
	{of: pool, about: "All machines that take new work, as if they were one.", words: `
nodes: How many machines there are.
ready: How many of them take new work. The rest of this counts only those.
offered: What their owners let the pool use.
reserved: What runs hold of that.
free: What is left.
largest: The most that one run could get right now, since a run has to fit on one machine.
largest_node: The machine that has that much.
queued: How many runs wait.
`},
	{of: pool.Offered, about: "An amount of what machines have.", words: `
cpus: CPU cores.
memory: Memory.
disk: Disk space. In what a machine offers, it is left out if there is no limit.
gpus: Whole GPUs.
`},
	{of: node, about: "A machine of the pool, and what is reserved on it.", words: `
id: Its ID.
name: Its name.
state: Whether it takes new work.
reason: Why it does not, if so.
draining: Whether an administrator is emptying it, whatever its state.
info: What its agent says about it.
reserved: What runs and workspaces hold on it.
holds: The runs that hold something, oldest first.
active_runs: How many runs are on it.
workspaces: How many workspaces live there.
workspace_disk: What those hold, if known. It is part of what is reserved.
last_seen_at: When it was last connected.
`},
	{of: node.Info, about: "What an agent says about its machine.", words: `
cpus: How many CPU cores it has.
memory: How much memory it has.
os: The operating system of its containers.
host_os: Its own operating system, if its containers run in a virtual machine with another one, as on a Mac. The CPUs and the memory are then those of the virtual machine.
arch: Its kind of processor, such as amd64 or arm64.
runtime: What runs its containers.
agent: The version of its agent.
offer: What its owner lets the pool use.
problem: Why it cannot take work, if so.
gpus: All its GPUs, also those that runs cannot get.
no_gpus: Why it cannot offer the GPUs it has, if so.
level: What its agent knows how to do. Newer agents have a higher number.
no_apps: Why it can run jobs but not apps, if so.
`},
	{of: node.Info.Offer, about: "What the owner of a machine lets the pool use.", words: `
cpus: CPU cores.
memory: Memory.
disk: Disk space. Without it, there is no limit.
gpus: Whole GPUs.
allow_images: Patterns for the images that may run there. Without them, any may.
shares: The names of the shared storages it has.
paused: Whether it takes no new work, because its owner has paused it or does not lend it at this hour.
lending: When its owner lends it, if there are hours for that.
`},
	{of: lending, about: "When the owner of a machine lends it to the pool. The times have the machine's own time zone. If its owner has paused it, all of them are missing.", words: `
hours: The hours of the week in which it takes new work, by its own clock.
at_end: What running work does when they end. It may finish, or it is stopped. {finish|stop}
until: Until when it takes new work, if it does. Missing if that has no end.
from: When it takes new work again, if it does not now.
stops_at: When the work that still runs is stopped. Set some time before.
`},
	{of: gpu, about: "A GPU of a machine.", words: `
id: What its driver calls it.
model: Its model.
memory: Its own memory. Without it, the GPU has none of its own.
shares_memory: Whether it works in the machine's memory instead.
kept: Whether the owner of the machine keeps it.
problem: Why it cannot be used, if so.
in_use: Whether a run holds it.
`},
	{of: hold, about: "What one run holds on a machine. Whose it is, and which, is left out unless you may see the run.", words: `
run: Its ID.
name: What it is called.
user: Who started it.
mine: Whether it is yours.
team_app: The team app that it belongs to, if any. Only administrators see this.
state: Where it is in its life.
cpus: CPU cores.
memory: Memory.
disk: Disk space that it may use.
gpus: Whole GPUs.
devices: The IDs of its GPUs.
use: What it uses of that right now.
gpu_percent: How busy its GPUs are, on average over all of them.
`},
	{of: loadHistory, about: "How the pool was used in the last 24 hours.", words: `
now: This moment.
every: How long each stretch is.
points: One for each stretch, oldest first. A stretch is missing if the server did not run then.
`},
	{of: loadHistory.Now, about: "What machines offered, what was reserved, and what was used.", words: `
at: The moment, or when the stretch began.
offered: What the machines offered.
reserved: What runs held of that.
used: What runs really used.
`},
	{of: loadHistory.Now.Offered, about: "An amount, on average over a stretch of time.", words: `
cpus: CPU cores.
memory: Memory.
gpus: GPUs.
`},
	{of: event, about: "Something that happened to a run or a machine.", words: `
at: When.
what {started|succeeded|failed|cancelled|joined|drained|resumed|removed|lost}: What happened. The first four are about runs, the others about machines.
node: The machine.
run: The ID of the run.
name: What the run is called.
user: Who started the run.
team_app: The team app that the run belongs to, if any.
started_at: When the run started, if this is about its end.
`},
	{of: me, about: "You.", words: `
name: Your name.
role {admin|member}: Whether you are an administrator.
disabled: Whether you are locked out.
password: Whether you have a password.
projects: The projects you are in.
created_at: When you were added.
identity: Your IDs on shared storage.
connected: What the sign-in provider calls you, if you connected your account there.
choose_password: Whether you may set a password without giving the current one.
`},
	{of: user, about: "A person with an account.", words: `
name: Their name.
role {admin|member}: Whether they are an administrator.
disabled: Whether they are locked out.
password: Whether they have a password.
projects: The projects they are in.
created_at: When they were added.
identity: Their IDs on shared storage.
connected: What the sign-in provider calls them, if they connected their account there.
`},
	{of: identity, about: "Someone's IDs on shared storage. Runs that use it run under them, so the permissions there apply.", words: `
uid*: The number of the user.
gid*: The number of the main group.
groups: The numbers of other groups.
`},
	{of: api.NewUser{Name: "ann", Role: "member", Projects: []string{"default"}}, sent: true, about: "A person to add.", words: `
name*: Their name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit.
role {admin|member}: Whether they become an administrator. Without it, "member".
projects: The projects to put them in. Without it, none, and they cannot start anything.
`},
	{of: userChange, sent: true, about: "What to change about a person. The rest stays as it is.", words: `
role {admin|member}: Whether they are an administrator.
disabled: Whether they are locked out, on every device at once.
identity: Their IDs on shared storage. A uid of 0 takes them away.
`},
	{of: signInCode, about: "A code to sign in with once. The portal at /#code=CODE uses it.", words: `
user: Whom it is for.
code: The code.
expires_at: Until when it works.
`},
	{of: api.SignIn{User: "ann", Password: "correct horse battery", TokenName: "nightly report"}, sent: true, about: "How to sign in: with a name and a password, or with a code alone.", words: `
user: Your name.
password: Your password.
code: A code from an administrator, instead of both.
token_name: What to call the new token. Without it, this signs in a browser instead, and the answer has a cookie.
`},
	{of: api.SignInOptions{Provider: "Example University"}, about: "Ways to sign in besides an account here.", words: `
provider: The name of the sign-in provider, if there is one.
`},
	{of: api.PasswordChange{Current: "correct horse battery", New: "staple gun and tape"}, sent: true, about: "A new password.", words: `
current: The password until now, if you have one.
new*: The new one, with at least 10 characters.
`},
	{of: token, about: "A token for a program that uses the API.", words: `
id: Its ID. This is not a secret.
name: What you called it.
token: The token itself. You see it only once, when it is made.
created_at: When it was made.
expires_at: Until when it works.
last_used_at: When it was last used.
`},
	{of: api.NewToken{Name: "nightly report"}, sent: true, about: "A token to make.", words: `
name*: What to call it, in at most 100 characters.
`},
	{of: project, about: "A project, with its limits and what it uses.", words: `
name: Its name.
quota: The most that its runs may hold at once.
used: What they hold now.
queued: How many of its runs wait.
members: Who may start runs in it. Only administrators see others.
`},
	{of: project.Quota, about: "Limits for a project, or what it uses. As a limit, 0 means that there is none.", words: `
cpus: CPU cores.
memory: Memory.
gpus: Whole GPUs.
runs: Runs at the same time.
`},
	{of: api.NewProject{Name: "imaging", Quota: project.Quota}, sent: true, about: "A project to add.", words: `
name*: Its name: 1 to 63 lowercase letters, digits, or . _ @ -, beginning with a letter or digit.
quota: The most that its runs may hold at once. Without it, there are no limits.
`},
	{of: joinToken, about: "What lets one machine join the pool. The command for it is: cfab agent join SERVER --token TOKEN", words: `
token: The token. It works once.
expires_at: Until when it works.
`},
	{of: serverInfo, about: "The server itself.", words: `
version: Its version.
fingerprint: What tells its built-in certificate from any other. The command cfab login needs it.
install: The command that installs the same version of the command line, if this is a release.
max_upload: How large the files may be that are sent with one job. A server without this takes none.
address: Its address and port in its network, as far as it can tell. Other machines can probably reach it there.
`},
	{of: storage, about: "What runs have left on the server.", words: `
keep: How long it is kept.
logs: How large all logs are.
outputs: How large all outputs are.
sent: How large all files are that were sent with jobs.
free: How much room is left on the same disk, if known.
`},
	{of: storage.Keep, about: "After how many days logs and outputs are deleted. 0 means never.", words: `
log_days: Days for logs.
output_days: Days for outputs, and for the files that were sent with a job.
`},
	{of: imageLogin, about: "A login for private images.", words: `
registry: Where the images are: a registry, or a path there.
user: The name to log in with.
everyone: Whether all projects may use it.
projects: The projects that may use it, if not all.
changed_by: Who made or changed it last.
changed_at: When that was.
last_used_at: When a machine last got it to download an image.
`},
	{of: imageLoginChange, sent: true, about: "What a login for private images should be.", words: `
user*: The name to log in with.
password: The password, or better a token that can only read these images. It is needed for a new login and for another user.
everyone: Whether all projects may use it. A login for all of docker.io has to be for everyone.
projects: The projects that may use it, if not all.
`},
	{of: metricsToken, about: "What a monitoring system needs to read the metrics.", words: `
token: The token. It can do nothing else.
ca: The certificate that the server's built-in one can be checked with.
server_name: The name in that certificate, whatever address leads to the server.
`},
	{of: auditEntry, about: "Something that someone did.", words: `
seq: Its number. Newer entries have a higher one.
at: When.
user: Who. Without it, the server did it by itself.
action: What, such as run.submit or user.add.
target: To whom or what, such as the ID of a run.
detail: What else is known.
from: The network address of whoever did it.
`},
	{of: newTeamApp, sent: true, about: "An app for a project. What is left out comes from its template.", words: `
name*: What to call it. It becomes part of its address, so it has 1 to 40 lowercase letters, digits or dashes. It cannot be changed later.
project*: The project whose members can open it.
template*: The name of the app in the catalog.
` + teamWords + `
secrets: Variables that nobody can read again, such as passwords, by name. Only the machine that runs the app gets them.
`},
	{of: teamSettings, name: "NewTeamAppSettings", sent: true, about: "What is different from the template.", words: teamWords},
	{of: teamSettings, name: "TeamAppSettings", about: "What is different from the template.", words: teamWords},
	{of: teamAppChange, sent: true, about: "What to change about a team app.", words: `
version: The version of the template to use. 0 means the newest.
settings: All settings that are different from the template. They replace those that there were.
secrets: Secret variables to add or replace. Others stay.
remove_secrets: The names of secret variables to remove.
`},
	{of: teamApp, about: "An app that belongs to a project.", words: `
name: What it is called in its address.
title: What people call it.
description: What it is for.
project: The project whose members can open it.
state: How it is doing.
reason: Why it is in this state, in words, if there is more to say.
can_open: Whether you are in its project, and so can open it.
ready_at: Since when it can be used.
manage: What only administrators see.
`},
	{of: teamDetails, about: "What administrators see of a team app.", words: `
template: The name of the app in the catalog.
version: The version of the template that it uses.
latest: The newest version. Missing if the app is not in the catalog any more.
previous: The version that it used before the last update.
settings: What is different from the template.
secrets: The names of its secret variables.
spec: What comes of the template and the settings, without the secret variables.
run: The ID of its run, or of the last one. It leads to its output.
node: The machine it is on.
files_on: The machine that has its files.
files_size: What they take up, if that is known.
restarts: How often it ended and was started again, since it was last changed or stopped.
last_end: Why it ended the last time.
last_end_at: When that was.
created_by: Who added it.
created_at: When.
`},
	{of: api.Error{Message: "must be a size such as \"512MiB\"", Field: "memory"}, about: "What went wrong.", words: `
error: The problem, in words for people.
field: The part of the request that it is about, if any.
`},
}

// lists are the types that have only certain values.
var lists = []struct {
	name, about string
	of          any
	values      [][2]string
}{
	{"RunState", "Where a run is in its life.", api.Running, [][2]string{
		{"queued", "It waits for room"},
		{"assigned", "It has a machine, which does not know yet"},
		{"preparing", "Its image is being downloaded, or its container made"},
		{"running", "Its program runs"},
		{"stopping", "It was told to stop, and is about to end"},
		{"unreachable", "Its machine is not connected. It may still be going there"},
		{"succeeded", "It ended without an error"},
		{"failed", "It ended with an error, or something else went wrong"},
		{"cancelled", "It was stopped"},
	}},
	{"TeamState", "How a team app is doing.", api.TeamRunning, [][2]string{
		{"running", "It can be opened"},
		{"starting", "It is about to run"},
		{"waiting", "It waits for room, or for the machine that has its files"},
		{"stopping", "It is about to end, and starts again if only its settings have changed"},
		{"stopped", "An administrator has stopped it, or its files are gone. The reason says so"},
		{"unreachable", "Its machine is not connected. It may still be running there"},
	}},
	{"NodeState", "Whether a machine takes new work, and if not, why.", api.NodeReady, [][2]string{
		{"ready", "It takes new work"},
		{"draining", "An administrator is emptying it"},
		{"paused", "Its owner wants it back, or does not lend it at this hour"},
		{"problem", "Something there has to be repaired"},
		{"offline", "It is not connected"},
	}},
}
