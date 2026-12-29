package main

import "compufab/internal/api"

// group is some routes that belong together.
type group struct {
	name, about string
	routes      []route
}

// route is one thing that the API can do.
type route struct {
	at    string // Its method and path, below /api/v1.
	id    string // What generated clients call it.
	title string
	about string
	who   who
	query []param
	once  bool // It takes an Idempotency-Key.

	in  any    // What is sent, as an example.
	tar string // Or what the tar archive has that is sent.
	out any    // The answer, as an example. Nil if it is empty.
	raw string
	ok  int // The status of the answer, if not 200, or 204 for an empty one.
	and *answer

	fails []failure // Besides those that can always happen.
}

// answer is a second one that is not a failure.
type answer struct {
	status int
	when   string
	out    any
}

type who int

const (
	signedIn who = iota // Anyone with an account.
	admin
	anyone
)

type param struct {
	name, about string
	example     any
	values      []string
}

type failure struct {
	status int
	when   string
}

// segments says what the parts of paths in braces are.
var segments = map[string]struct{ about, example string }{
	"runs/{id}":         {"The ID of the run.", runID},
	"uploads/{id}":      {"The ID of the upload.", uploadID},
	"tokens/{id}":       {"The ID of the token, not the token itself.", token.ID},
	"{project}":         {"The name of the project.", "default"},
	"templates/{name}":  {"The name of the app in the catalog.", "files"},
	"team-apps/{name}":  {"The name of the team app.", "wiki"},
	"workspaces/{name}": {"The name of the workspace.", "main"},
	"users/{name}":      {"The name of the person.", "ann"},
	"{user}":            {"The name of the person.", "ann"},
	"{node}":            {"The name of the machine, or its ID.", "lab-1"},
	"{registry}":        {"Where the images are: a registry, or a path there. A slash in it may be written as it is or as %2F.", imageLogin.Registry},
	"{path}":            {"The path of the file, as in the list. A slash in it may be written as it is or as %2F.", "model/weights.bin"},
}

var (
	noRun     = failure{404, "There is no such run, or it is not yours"}
	noProject = failure{404, "You have no project by this name"}
	noNode    = failure{404, "There is no such machine"}
	noTeamApp = failure{404, "There is no such team app"}
	queueFull = failure{429, "The project has 1000 runs waiting already"}
	force     = func(about string) param { return param{"force", about, 1, []string{"1"}} }
)

var groups = []group{
	{"Runs", "A run is a job or an app: a container that runs on one machine of the pool. You see your own. Administrators see all.", []route{
		{at: "POST /projects/{project}/runs", id: "submitRun", title: "Submit a job", once: true,
			about: "Puts a job into the queue. It starts by itself as soon as a machine has room, often at once. A job that no machine could ever hold is refused.",
			in:    newRun, out: queued, ok: 201, and: &answer{200, "A run with this idempotency key was there already", queued}, fails: []failure{noProject, queueFull}},
		{at: "POST /projects/{project}/apps", id: "launchApp", title: "Launch an app", once: true,
			about: "Starts an app from the catalog. Once `app.ready` is true, its owner can open it in a browser at `/open/{id}` on the same server, while signed in to the portal. Programs cannot use the app through the API.",
			in:    launch, out: appRun, ok: 201, and: &answer{200, "A run with this idempotency key was there already", appRun}, fails: []failure{noProject, queueFull, {503, "This server has no address to open apps at"}}},
		{at: "GET /runs", id: "listRuns", title: "List runs", about: "The newest first, at most 100 at a time.", query: []param{
			{"project", "Only those in this project.", "default", nil},
			{"state", "Only those that wait (`queued`), have a machine (`active`), either of those (`unfinished`), or have ended (`finished`).", "unfinished", []string{"queued", "active", "unfinished", "finished"}},
			{"mine", "Only your own. This matters for administrators, who see all.", 1, []string{"1"}},
			{"apps", "Only apps.", 1, []string{"1"}},
			{"before", "Only those submitted before the run with this ID. With the ID of the last one in a list, it gets the next 100.", runID, nil},
		}, out: []api.Run{running}, fails: []failure{{400, "The state is not one of those"}}},
		{at: "GET /runs/{id}", id: "getRun", title: "Show a run", about: "If it is queued, this also says for each machine why it is not there.", out: running, fails: []failure{noRun}},
		{at: "GET /runs/{id}/logs", id: "readLog", title: "Read the output of a run", about: "What its program has printed, both normal output and errors. If a run had to start again, the output of earlier attempts comes first.",
			query: []param{{"follow", "Go on until the run has ended. The answer then ends only when the output is complete. If it breaks off, ask again: it begins at the start, and what you already have has not changed.", 1, []string{"1"}}},
			raw:   "text/plain", out: "epoch 1 loss 0.412\nepoch 2 loss 0.287\n", fails: []failure{noRun, {410, "The output was deleted because of its age"}}},
		{at: "POST /runs/{id}/stop", id: "stopRun", title: "Stop a run", about: "Its program is asked to end, and is killed if it does not. The answer does not wait for that. Stopping a run that has ended changes nothing.",
			ok: 202, out: stopping, fails: []failure{noRun, {409, "It is locked, or belongs to a team app, which has to be stopped instead"}}},
		{at: "POST /runs/{id}/lock", id: "lockRun", title: "Lock a run", about: "Nobody can stop it by mistake until it is unlocked, and an app is not stopped because nobody uses it.", out: locked, fails: []failure{noRun, {409, "It has ended, is stopping, or belongs to a team app"}}},
		{at: "POST /runs/{id}/unlock", id: "unlockRun", title: "Unlock a run", out: running, fails: []failure{noRun, {409, "It has ended, is stopping, or belongs to a team app"}}},
		{at: "POST /runs/{id}/extend", id: "extendRun", title: "Keep an app going", about: "Counts as using the app, so that it gets its full idle time again.", out: appRun, fails: []failure{noRun, {409, "It is not an app of your own that is running"}}},
	}},
	{"Files for a job", "Files that you send with a job, such as a script and its data. Send them first, and then submit the job with the ID that you get as its `upload`. It finds them in `/job`, where its command also starts. Each upload is for one job. The files stay as long as its outputs.", []route{
		{at: "POST /uploads", id: "sendFiles", title: "Send files", tar: "the files",
			about: "Only plain files and directories are taken. Others, such as links, are left out, and `note` says so. Files that no job was submitted with are deleted after a day. `max_upload` of the server says how large they may be together.",
			out:   upload, ok: 201, fails: []failure{{400, "This is not a complete tar archive, or there are no files in it"}, {413, "The files are too large"}, {429, "You have 20 uploads already that no job was submitted with"}, {507, "The server's disk is nearly full"}}},
		{at: "DELETE /uploads/{id}", id: "deleteUpload", title: "Delete files that no job has", fails: []failure{{404, "You have no such upload, or a job has it"}}},
		{at: "GET /runs/{id}/sent", id: "listSent", title: "List the files that were sent with a run", out: sentList, fails: sentFails},
		{at: "GET /runs/{id}/sent.tar", id: "downloadAllSent", title: "Download all files that were sent with a run", about: "As one tar archive. A `Range` header works here too.",
			raw: "application/octet-stream", fails: sentFails},
		{at: "GET /runs/{id}/sent/{path}", id: "downloadSent", title: "Download one file that was sent with a run", about: "A `Range` header works here too.", raw: "application/octet-stream",
			fails: append([]failure{{404, "There is no such run, it is not yours, or no such file was sent with it"}}, sentFails[1:]...)},
	}},
	{"Output files", "What a run left in its directory for outputs. They are there once `outputs.state` of the run is `ready`.", []route{
		{at: "GET /runs/{id}/outputs", id: "listOutputs", title: "List the files of a run", out: outputList, fails: outputFails},
		{at: "GET /runs/{id}/outputs.tar", id: "downloadOutputs", title: "Download all files of a run", about: "As one tar archive. Parts of it can be asked for with a `Range` header, for example to go on with a download that broke off.",
			raw: "application/octet-stream", fails: outputFails},
		{at: "GET /runs/{id}/outputs/{path}", id: "downloadOutput", title: "Download one file", about: "A `Range` header works here too.", raw: "application/octet-stream", fails: append([]failure{{404, "There is no such run, it is not yours, or it has no such file"}}, outputFails[1:]...)},
	}},
	{"Catalog", "The apps that people can launch. Each change makes a new version, and apps that are running keep theirs.", []route{
		{at: "GET /templates", id: "listTemplates", title: "List the catalog", about: "The latest version of each app.", out: []api.Template{template}},
		{at: "GET /templates/{name}", id: "listTemplateVersions", title: "Show all versions of an app", about: "The latest first. Apps that were removed from the catalog are still here.", out: []api.Template{template}, fails: []failure{{404, "There never was such an app"}}},
		{at: "PUT /templates/{name}", id: "saveTemplate", title: "Add or change an app", who: admin, about: "Makes a new version, unless nothing has changed. A name consists of 1 to 63 lowercase letters, digits, or . _ @ -, and begins with a letter or digit.", in: newTemplate, out: template},
		{at: "DELETE /templates/{name}", id: "retireTemplate", title: "Remove an app", who: admin, about: "Nobody can launch it any more. Those that are running go on.", fails: []failure{{404, "There is no such app"}}},
	}},
	{"Team apps", "Apps that belong to a project instead of a person, such as a wiki. All members of the project can open one in a browser at `/open/{name}` on the same server, while signed in to the portal. It keeps its address, and starts again by itself when it ends. Programs cannot use it through the API.", []route{
		{at: "GET /team-apps", id: "listTeamApps", title: "List team apps", about: "Those of your projects. Administrators see all, and more about each.", out: []api.TeamApp{teamApp}},
		{at: "POST /team-apps", id: "addTeamApp", title: "Add a team app", who: admin, about: "It starts at once, and keeps what it needs reserved for as long as it exists. It uses the newest version of the app in the catalog until you change that.",
			in: newTeamApp, out: teamApp, ok: 201, fails: []failure{{409, "The name is taken"}, {503, "This server has no address to open apps at"}}},
		{at: "GET /team-apps/{name}", id: "getTeamApp", title: "Show a team app", about: "Administrators get its output with the ID in `manage.run`.", out: teamApp, fails: []failure{{404, "There is no such team app, or you are not in its project"}}},
		{at: "PATCH /team-apps/{name}", id: "changeTeamApp", title: "Change a team app", who: admin, about: "If that matters to the app, it stops and starts again with the change. Its files stay as they are.",
			in: teamAppChange, out: teamApp, fails: []failure{noTeamApp, {409, "Someone else has just changed it, or the app is not in the catalog any more and so has no newest version"}}},
		{at: "POST /team-apps/{name}/stop", id: "stopTeamApp", title: "Stop a team app", who: admin, about: "It stays stopped until someone starts it. It keeps its address and files.", out: stoppedTeamApp, fails: []failure{noTeamApp}},
		{at: "POST /team-apps/{name}/start", id: "startTeamApp", title: "Start a team app", who: admin, out: teamApp, fails: []failure{noTeamApp}},
		{at: "DELETE /team-apps/{name}", id: "removeTeamApp", title: "Remove a team app", who: admin, query: []param{{"files", "Delete its files too, for good. Without this, an app that has files is not removed.", "delete", []string{"delete"}}},
			fails: []failure{noTeamApp, {409, "It has files, which would be deleted"}}},
	}},
	{"Workspaces", "Places for files that outlive runs.", []route{
		{at: "GET /workspaces", id: "listWorkspaces", title: "List workspaces", about: "Your own, then the shared storage that machines have.", out: []api.Workspace{workspace, shared}},
		{at: "POST /workspaces", id: "addWorkspace", title: "Make a workspace", about: "The first run that uses it decides on which machine it lives. The workspace \"main\" is made by itself.", in: api.NewWorkspace{Name: "thesis"}, out: api.Workspace{Name: "thesis", Nodes: []string{}}, ok: 201,
			fails: []failure{{409, "You have one by this name"}}},
		{at: "DELETE /workspaces/{name}", id: "deleteWorkspace", title: "Delete a workspace", about: "Its files are deleted for good.", fails: []failure{{404, "You have none by this name"}, {409, "A run still uses it"}}},
	}},
	{"The pool", "The machines, and how they are used. Everyone may see this, but not whose runs they are.", []route{
		{at: "GET /pool", id: "getPool", title: "Show what is free", out: pool},
		{at: "GET /nodes", id: "listNodes", title: "List machines", about: "With what each run there holds and uses.", out: []api.Node{node}},
		{at: "GET /load", id: "getLoad", title: "Show the load", about: "What was reserved and what was really used, now and over the last 24 hours.", out: loadHistory},
		{at: "GET /events", id: "listEvents", title: "List what happened", about: "The last 20 things that happened to machines and to your runs in the last 24 hours, the newest first.", out: []api.Event{event}},
		{at: "POST /join-tokens", id: "addJoinToken", title: "Let a machine join", who: admin, about: "Makes a token that lets one machine join within an hour.", out: joinToken, ok: 201},
		{at: "POST /nodes/{node}/drain", id: "drainNode", title: "Empty a machine", who: admin, about: "It takes no new work. What runs there goes on.", fails: []failure{noNode}},
		{at: "POST /nodes/{node}/resume", id: "resumeNode", title: "Use a machine again", who: admin, fails: []failure{noNode}},
		{at: "DELETE /nodes/{node}", id: "removeNode", title: "Remove a machine", who: admin, query: []param{force("Remove it even if it has unfinished runs or workspaces. Those are given up. Runs that allow it start again elsewhere.")},
			fails: []failure{noNode, {409, "It still has unfinished runs or workspaces"}}},
	}},
	{"Your account", "", []route{
		{at: "GET /whoami", id: "whoAmI", title: "See who you are", out: me},
		{at: "POST /sign-in", id: "signIn", title: "Sign in", who: anyone, about: "With `token_name`, this makes a token for the API. That is how a program gets its first one from a name and a password. Without it, the answer sets a cookie for a browser.",
			in: api.SignIn{User: "ann", Password: "correct horse battery", TokenName: "nightly report"}, out: newToken, ok: 201, and: &answer{200, "There was no `token_name`. The cookie works for 7 days", me},
			fails: []failure{{401, "The name, the password or the code is wrong"}, {429, "Too many attempts have failed. Try again in 15 minutes"}}},
		{at: "GET /sign-in", id: "getSignInOptions", title: "Show how people can sign in", who: anyone, about: "The name of the sign-in provider, if the server has one.", out: api.SignInOptions{Provider: "Example University"}},
		{at: "GET /me/tokens", id: "listTokens", title: "List your tokens", about: "Without the tokens themselves, which cannot be shown again.", out: []api.Token{token}},
		{at: "POST /me/tokens", id: "addToken", title: "Make a token", about: "It works for 90 days, also after you change your password.", in: api.NewToken{Name: "nightly report"}, out: newToken, ok: 201},
		{at: "DELETE /me/tokens/{id}", id: "revokeToken", title: "Revoke a token", about: "It stops working at once.", fails: []failure{{404, "You have no such token"}}},
		{at: "POST /me/password", id: "changePassword", title: "Change your password", about: "This ends your sessions in other browsers, but not your tokens.", in: api.PasswordChange{Current: "correct horse battery", New: "staple gun and tape"},
			fails: []failure{{429, "Too many attempts have failed. Try again in 15 minutes"}}},
		{at: "POST /me/code", id: "addSignInCode", title: "Make a link for your own browser", about: "The code works once, within 5 minutes. The link is `https://SERVER/#code=CODE`.", out: signInCode, ok: 201},
	}},
	{"People and projects", "Every run belongs to a project, and people can start runs only in theirs.", []route{
		{at: "GET /users", id: "listUsers", title: "List people", who: admin, out: []api.User{user}},
		{at: "POST /users", id: "addUser", title: "Add a person", who: admin, about: "The answer has a code for a link that works once, within three days, and lets them choose a password: `https://SERVER/#code=CODE`.",
			in: api.NewUser{Name: "ann", Role: "member", Projects: []string{"default"}}, out: signInCode, ok: 201, fails: []failure{{409, "The name is taken"}}},
		{at: "PATCH /users/{name}", id: "changeUser", title: "Change a person", who: admin, about: "Locking someone out also revokes their tokens. They keep their files, and their runs go on. You cannot change your own role or lock yourself out.", in: userChange, out: func() api.User { u := user; u.Disabled = true; return u }(),
			fails: []failure{{404, "There is nobody by this name"}}},
		{at: "POST /users/{name}/code", id: "addUserCode", title: "Make a new link for a person", who: admin, about: "For someone who has forgotten their password, or missed the first link.", out: signInCode, ok: 201, fails: []failure{{404, "There is nobody by this name, or they are locked out"}}},
		{at: "GET /projects", id: "listProjects", title: "List projects", about: "Those you are in. Administrators see all.", out: []api.Project{project}},
		{at: "POST /projects", id: "addProject", title: "Add a project", who: admin, in: api.NewProject{Name: "imaging", Quota: project.Quota}, out: newProject, ok: 201, fails: []failure{{409, "The name is taken"}}},
		{at: "PUT /projects/{project}/quota", id: "setQuota", title: "Limit a project", who: admin, about: "This replaces all four limits. What already runs goes on.", in: project.Quota, fails: []failure{{404, "There is no such project"}}},
		{at: "PUT /projects/{project}/members/{user}", id: "addMember", title: "Put a person in a project", who: admin, fails: []failure{{404, "There is no such project or person"}}},
		{at: "DELETE /projects/{project}/members/{user}", id: "removeMember", title: "Take a person out of a project", who: admin, about: "Their runs there go on.", fails: []failure{{404, "There is no such project or person"}}},
	}},
	{"Private images", "Logins for images that not everyone can download. A machine gets one only to download an image, for a project that may use it. Other projects are refused these images, also where a machine has them already.", []route{
		{at: "GET /registries", id: "listImageLogins", title: "List the logins", who: admin, about: "Without the passwords, which cannot be shown again.", out: []api.ImageLogin{imageLogin}},
		{at: "PUT /registries/{registry}", id: "saveImageLogin", title: "Add or change a login", who: admin, about: "It is for all images there and below. Where several match, the one with the longest path counts. Everything about the login is replaced, but without a `password`, the one that is there stays.",
			in: imageLoginChange, fails: []failure{{409, "There are 200 logins already"}}},
		{at: "DELETE /registries/{registry}", id: "removeImageLogin", title: "Remove a login", who: admin, about: "Images that machines have downloaded stay there, and anyone can use them from then on.", fails: []failure{{404, "There is no such login"}}},
	}},
	{"The server", "", []route{
		{at: "GET /server", id: "getServer", title: "Show the server", about: "Its version, and what is needed to set up the command line.", out: serverInfo},
		{at: "GET /openapi.json", id: "getDocument", title: "Get the OpenAPI document", who: anyone, about: "It describes the API of exactly this server.", raw: "application/json"},
		{at: "GET /storage", id: "getStorage", title: "Show what is kept", who: admin, about: "How much room logs, outputs and sent files take on the server, and how long they are kept.", out: storage},
		{at: "PUT /storage/keep", id: "setKeep", title: "Change how long things are kept", who: admin, query: []param{force("Do it even if something is deleted right away.")}, in: storage.Keep, fails: []failure{{409, "This would delete something right away. The answer says what"}}},
		{at: "POST /metrics/token", id: "addMetricsToken", title: "Make a token for monitoring", who: admin, about: "It can only read the numbers at `/metrics`, which is not below `/api/v1`. It replaces the last one.", out: metricsToken, ok: 201},
		{at: "GET /audit", id: "listAudit", title: "Read the audit log", who: admin, about: "Who did what, the newest first, at most 100 entries at a time.", query: []param{{"before", "Only entries with a lower number. With that of the last one in a list, it gets the next 100.", auditEntry.Seq, nil}}, out: []api.AuditEntry{auditEntry},
			fails: []failure{{400, "This is not a number"}}},
	}},
}

var sentFails = []failure{
	{404, "There is no such run, it is not yours, or no files were sent with it"},
	{410, "The files were deleted because of their age"},
}

var outputFails = []failure{
	{404, "There is no such run, it is not yours, or it left no files"},
	{409, "The files are not ready yet"},
	{410, "The files were deleted because of their age"},
}
