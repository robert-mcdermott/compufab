#!/usr/bin/env bash
# Runs real containers through a real server and two agents, and kills them
# midway.
#
#   scripts/e2e.sh                 the agents run directly on this machine
#   AGENT=container scripts/e2e.sh the agents run in Linux containers, for
#                                  testing the Linux worker from a Mac
#
# IMAGE must contain sh, seq, stat, head, tr and dd. SOCKET is the Docker or Podman
# socket as the agents see it. ENGINE is the matching command, used only to
# download images and to clean up. JupyterLab is downloaded if it is not there
# yet, about 400 MB; LAB=no leaves out what needs it. GPU=yes also tests GPUs,
# real ones or those of scripts/fake-gpus.sh. With AGENT=container, AGENT_ARGS
# has to give the agents nvidia-smi and the files that describe the GPUs. PYTHON
# is what runs the script from the API guide.
set -euo pipefail
cd "$(dirname "$0")/.."

IMAGE=${IMAGE:-docker.io/library/busybox:1.37}
AGENT=${AGENT:-native}
ENGINE=${ENGINE:-docker}
SOCKET=${SOCKET:-/var/run/docker.sock}
PORT=${PORT:-18443}
APP_PORTS=${APP_PORTS:-18500-18509}
LAB=${LAB:-yes}
GPU=${GPU:-no}
LAB_IMAGE=$(sed -n 's/.*Image: *"\(.*base-notebook.*\)",/\1/p' internal/server/templates.go)
TMP=$(cd "$(mktemp -d "${TMPDIR:-/tmp}/cfab-e2e.XXXXXX")" && pwd -P)
BOX=cfab-e2e-agent-$$
export CFAB_CONFIG=$TMP/login.json
server_pid= pid_one= pid_two=

node_id() { sed -n 's/.*"node_id": "\(.*\)".*/\1/p' "$TMP/$1/agent.json" 2>/dev/null; }
containers() { # All containers of both nodes.
	local n id
	for n in one two; do
		id=$(node_id $n)
		[ -z "$id" ] || "$ENGINE" ps -aq --filter "label=cfab.node=$id"
	done
}
cleanup() {
	status=$?
	trap - EXIT
	for n in one two; do
		[ "$AGENT" = native ] || "$ENGINE" logs "$BOX-$n" >>"$TMP/$n.log" 2>&1 || true
		[ "$AGENT" = native ] || "$ENGINE" rm -f "$BOX-$n" >/dev/null 2>&1 || true
	done
	kill -9 $server_pid $pid_one $pid_two $(jobs -p) 2>/dev/null || true
	containers | xargs -r "$ENGINE" rm -f >/dev/null 2>&1 || true
	for n in one two; do
		[ -z "$(node_id $n)" ] || "$ENGINE" volume ls -q --filter "label=cfab.node=$(node_id $n)" | xargs -r "$ENGINE" volume rm >/dev/null 2>&1 || true
	done
	if [ $status -ne 0 ]; then
		echo "FAILED. Logs are in $TMP" >&2
		tail -n 25 "$TMP"/*.log >&2 || true
	else
		rm -rf "$TMP"
	fi
	exit $status
}
trap cleanup EXIT

say() { printf '%s\n' "- $*"; }
die() { echo "  $*" >&2; exit 1; }
same() { [ "$1" = "$2" ] || die "expected: $2 / got: $1"; }
cfab() { "$TMP/cfab" "$@"; }
flat() { tr '\n' ' '; }

# Apps need a program without shared libraries, which their containers may lack.
export CGO_ENABLED=0
[ "$(uname)" = Linux ] || go generate ./internal/agent # What a Mac needs to run apps.
go build -o "$TMP/cfab" ./cmd/cfab
[ "$AGENT" = native ] || GOOS=linux go build -o "$TMP/cfab-linux" ./cmd/cfab

start_server() {
	"$TMP/cfab" server --data "$TMP/server" --listen ":$PORT" --app-ports "$APP_PORTS" --lost-after 3s 2>>"$TMP/server.log" &
	server_pid=$!
}
kill_server() {
	kill -9 "$server_pid"
	wait "$server_pid" 2>/dev/null || true
	! "$TMP/cfab" runs >/dev/null 2>&1 || die "the server is still answering"
}
join_agent() {
	local token
	token=$(cfab nodes token | sed -n 's/.*--token //p')
	if [ "$AGENT" = native ]; then
		cfab agent join "localhost:$PORT" --state "$TMP/$1" --token "$token" --name "$1" >/dev/null
	else
		"$ENGINE" run --rm --security-opt label=disable -v "$TMP:/t" --entrypoint /t/cfab-linux "$IMAGE" \
			agent join "host.containers.internal:$PORT" --state "/t/$1" --token "$token" --name "$1" >/dev/null
		"$ENGINE" create --name "$BOX-$1" --security-opt label=disable -v "$TMP:/t" -v "$SOCKET:/run.sock" ${AGENT_ARGS:-} \
			--entrypoint /t/cfab-linux "$IMAGE" agent --state "/t/$1" --runtime /run.sock >/dev/null
	fi
	cfab agent offer --state "$TMP/$1" --cpus 1 --memory 1GiB --disk 20GiB >/dev/null
}
start_agent() {
	if [ "$AGENT" = native ]; then
		"$TMP/cfab" agent --state "$TMP/$1" --runtime "$SOCKET" 2>>"$TMP/$1.log" &
		eval "pid_$1=$!"
	else
		"$ENGINE" start "$BOX-$1" >/dev/null
	fi
}
kill_agent() {
	local pid="pid_$1"
	if [ "$AGENT" = native ]; then
		kill -9 "${!pid}"
		wait "${!pid}" 2>/dev/null || true
	else
		"$ENGINE" kill -s KILL "$BOX-$1" >/dev/null
	fi
}
wait_for() { # COMMAND PATTERN [TRIES]
	# Not grep -q, which leaves early and so makes cfab fail on a closed pipe.
	for _ in $(seq ${3:-100}); do "$TMP/cfab" $1 2>/dev/null | grep "$2" >/dev/null && return; sleep 0.2; done
	"$TMP/cfab" $1 >&2 || true
	die "timed out waiting for '$2' in: cfab $1"
}
job() { cfab run -d --cpus 0.1 --memory 64MiB --disk 100MiB "$@"; }

cfab server init --data "$TMP/server" >"$TMP/init"
start_server
login=$(sed -n 's/.*\(--fingerprint .*\)/\1/p' "$TMP/init")
for _ in $(seq 50); do cfab login "https://localhost:$PORT" $login >/dev/null 2>&1 && break; sleep 0.1; done
join_agent one
join_agent two
start_agent one
start_agent two
wait_for nodes 'one  *ready'
wait_for nodes 'two  *ready'
say "two nodes joined, each offering 1 CPU"
curl -sk "https://localhost:$PORT/" | grep '<title>CompuFab' >/dev/null || die "the portal does not answer"

if [ "$AGENT" = container ]; then
	# State 0A is LISTEN. Loopback and network, IPv4 and IPv6.
	open=$("$ENGINE" exec "$BOX-one" sh -c "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null" | awk '$4 == "0A"' | wc -l)
	same "$((open))" 0
	say "a worker listens on no port"
fi

# These run side by side, and the kills below happen while they do.
cfab nodes drain two
long=$(job "$IMAGE" sh -c 'for i in $(seq 20); do echo tick $i; sleep 0.5; done; exit 5')
away=$(job "$IMAGE" sh -c 'echo start; sleep 3; echo end')
forever=$(job "$IMAGE" sh -c 'trap "echo bye; exit 0" TERM; echo ready; while :; do sleep 0.1; done')
wait_for "logs $long" 'tick 2' 500 # The agent may have to download the image first.
# Not earlier: Docker has one queue for the downloads of all images, and the
# small one would wait behind this one.
[ "$LAB" = no ] || "$ENGINE" image inspect "$LAB_IMAGE" >/dev/null 2>&1 || "$ENGINE" pull -q "$LAB_IMAGE" >"$TMP/pull.log" 2>&1 &
download=$!
wait_for "logs $forever" ready
wait_for "show $away" 'Node  *one'
"$TMP/cfab" logs -f "$long" >"$TMP/followed" 2>/dev/null &
follower=$!

kill_agent one
sleep 4 # "away" ends while nobody is watching.
start_agent one
kill_server
sleep 1
start_server
wait_for "show $away" succeeded
same "$(cfab logs "$away" | flat)" 'start end '
say "a job that ended while the agent was down kept its result"

wait $follower
same "$(cat "$TMP/followed")" "$(for i in $(seq 20); do echo "tick $i"; done)"
wait_for "show $long" 'exited with code 5'
say "a job survived killing the agent and the server, with a complete log and exit code"

cfab stop "$forever" >/dev/null
wait_for "show $forever" cancelled
same "$(cfab logs -f "$forever" | flat)" 'ready bye '
say "a stopped job was asked to exit first"

# Losing a machine, on node two.
cfab nodes resume two
cfab nodes drain one
once=$(job "$IMAGE" sh -c 'echo once; sleep 8; echo finished')
echo 'echo begun; test ! -e mine; echo >mine; sleep 5; echo finished' >"$TMP/again.sh"
again=$(job --rerun --send "$TMP/again.sh" "$IMAGE" sh -e again.sh 2>/dev/null)
wait_for "logs $once" once
wait_for "logs $again" begun
kill_agent two
cfab nodes resume one
wait_for "show $again" 'Attempt  *2'
wait_for "show $once" unreachable
start_agent two
same "$(cfab logs -f "$again" | grep -v '^$' | flat)" 'begun [CompuFab: its machine was lost or taken back. The run started again from here] begun finished '
same "$(cfab logs -f "$once" | flat)" 'once finished '
wait_for "show $once" succeeded
say "after losing a node, only the job that allowed it ran again, with the file that was sent with it"

(
	set +e
	cfab run --memory 64MiB --cpus 0.1 --env WHO=world "$IMAGE" sh -c 'echo "hello $WHO"; echo problem >&2; exit 42' >"$TMP/out" 2>/dev/null
	same "$? $(sort "$TMP/out" | flat)" '42 hello world problem '
) && say "output, errors, environment and exit code come back" &
a=$!
(
	limits=$(cfab run --cpus 0.5 --memory 96MiB "$IMAGE" cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max 2>/dev/null | flat)
	same "$limits" '50000 100000 100663296 '
	! cfab run --memory 32MiB --cpus 0.1 "$IMAGE" sh -c 'x=$(tr "\0" x </dev/zero)' >/dev/null 2>"$TMP/oom" || die 'should have failed'
	grep -q 'out of memory (limit 32 MiB)' "$TMP/oom" || die "$(cat "$TMP/oom")"
	! cfab run --memory 32MiB --cpus 0.1 --time-limit 2s "$IMAGE" sleep 60 >/dev/null 2>"$TMP/time" || die 'should have failed'
	grep -q 'reached its time limit (2s)' "$TMP/time" || die "$(cat "$TMP/time")"
	! cfab run --memory 64MiB --cpus 0.1 --disk 50MiB "$IMAGE" sh -c 'head -c 90000000 /dev/zero >/big; sleep 60' >/dev/null 2>"$TMP/disk" || die 'should have failed'
	grep -q 'of disk space (limit 50 MiB)' "$TMP/disk" || die "$(cat "$TMP/disk")"
) && say "CPU, memory, disk and time limits are enforced" &
b=$!
(
	busy=$(cfab run -d --cpus 0.2 --memory 64MiB "$IMAGE" sh -c 'trap "exit 0" TERM; while :; do :; done')
	wait_for "show $busy" 'In use  *0\.[12][0-9]* CPUs, [1-9]' # Its limit is 0.2.
	cfab stop "$busy" >/dev/null
) && say "what a job really uses is measured" &
m=$!
(
	cfab run --memory 64MiB --cpus 0.1 "$IMAGE" seq 1 200000 2>/dev/null | cmp - <(seq 1 200000)
	# One line of 300,000 characters, and no line break at the end.
	long="head -c 300000 /dev/zero | tr '\\0' x; printf end"
	cfab run --memory 64MiB --cpus 0.1 "$IMAGE" sh -c "$long" 2>/dev/null | cmp - <(sh -c "$long")
) && say "large logs arrive intact" &
c=$!
(
	! cfab run --memory 64MiB --cpus 0.1 localhost:1/no/such:image >/dev/null 2>"$TMP/pull" || die 'should have failed'
	grep -q 'could not download the image' "$TMP/pull" || die "$(cat "$TMP/pull")"
	! cfab run --memory 64MiB --cpus 0.1 "$IMAGE" /no/such/program >/dev/null 2>"$TMP/exec" || die 'should have failed'
	grep -q 'could not start' "$TMP/exec" || die "$(cat "$TMP/exec")"
) && say "a missing image or program is explained" &
d=$!
(
	id=$(job "$IMAGE" sh -c 'stat -c %a /outputs; cd $CFAB_OUTPUTS; echo result >a.txt; mkdir sub; seq 1 50000 >sub/numbers; ln -s a.txt link')
	same "$(cfab logs -f "$id")" 1777
	cfab outputs --to "$TMP/got" "$id" >/dev/null 2>"$TMP/note"
	same "$(cat "$TMP/got/a.txt")" result
	cmp "$TMP/got/sub/numbers" <(seq 1 50000)
	grep -q '1 links or special files were left out' "$TMP/note" || die "$(cat "$TMP/note")"
	id=$(job --outputs /new/place "$IMAGE" sh -c 'echo x >/new/place/y')
	cfab logs -f "$id"
	same "$(cfab outputs "$id" | awk 'NR == 2 {print $NF}')" y
) && say "files a job leaves can be downloaded" &
e=$!
(
	mkdir -p "$TMP/work/data/.git" "$TMP/work/empty" "$TMP/work/two words"
	cd "$TMP/work"
	printf '#!/bin/sh\npwd; stat -c %%a . run.sh data; ls -A; ls -A data; cat "two words/ünï"; echo new >data/new; cksum <large\n' >run.sh
	chmod +x run.sh
	echo hello >'two words/ünï'
	echo secret >.env
	echo x >data/.git/config
	ln -s run.sh link
	seq 1 900000 >large
	! cfab run --send . "$IMAGE" ./run.sh >/dev/null 2>"$TMP/sent" || die 'should have failed'
	grep -q '.env often holds passwords or keys' "$TMP/sent" || die "$(cat "$TMP/sent")"
	echo .env >.cfabignore
	id=$(job --send . "$IMAGE" ./run.sh 2>"$TMP/sent")
	grep -q '^sending 3 files, 5.9 MiB; left out: .git, links, what .cfabignore says$' "$TMP/sent" || die "$(cat "$TMP/sent")"
	same "$(cfab logs -f "$id" | flat)" "/job 777 777 777 data empty large run.sh two words hello $(cksum <large) "
	cfab outputs --sent --to "$TMP/back" "$id" >/dev/null 2>&1
	cmp large "$TMP/back/large"
	[ -x "$TMP/back/run.sh" ] || die 'run.sh is no longer a program'
	cfab show "$id" | grep '^Sent with it  *3 files, 5.9 MiB' >/dev/null || die "$(cfab show "$id")"
) && say "files sent with a job are in its container, and can be downloaded again" &
f=$!
for p in $a $b $m $c $d $e $f; do wait $p; done

# The script from docs/api.md, as someone would copy it from there.
sed -n '/^```python$/,/^```$/p' docs/api.md | sed '1d;$d' >"$TMP/run.py"
openssl s_client -showcerts -connect "localhost:$PORT" </dev/null 2>/dev/null |
	awk '/BEGIN CERT/ {c = ""} {c = c $0 "\n"} /END CERT/ {last = c} END {printf "%s", last}' >"$TMP/server.pem"
(
	cd "$TMP"
	export FAB="https://localhost:$PORT" SSL_CERT_FILE="$TMP/server.pem" TOKEN=$(sed -n 's/.*--token //p' init)
	${PYTHON:-python3} run.py "$IMAGE" sh -c 'echo hello; echo 42 >/outputs/answer' >api.out 2>api.err || die "$(cat api.err)"
	same "$(cat api.out)" hello
	same "$(tar xOf "$(sed -n 's/^Saved its files in //p' api.err)" answer)" 42
	! ${PYTHON:-python3} run.py "$IMAGE" sh -c 'exit 3' >/dev/null 2>api.err || die 'should have failed'
	grep -q 'It failed: exited with code 3' api.err || die "$(cat api.err)"
)
say "the script from the API guide runs a job and gets its files"

# An AI assistant, as far as this program can tell.
cat >"$TMP/assistant.py" <<'EOP'
import json, subprocess, sys
cfab, image, *options = sys.argv[1:]
mcp = subprocess.Popen([cfab, "mcp", *options], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
def ask(method, **params):
    mcp.stdin.write(json.dumps({"jsonrpc": "2.0", "id": 1, "method": method, "params": params}) + "\n")
    mcp.stdin.flush()
    return json.loads(mcp.stdout.readline())["result"]
def use(tool, **given):
    answer = ask("tools/call", name=tool, arguments=given)
    return " ".join(part["text"] for part in answer["content"])
ask("initialize", protocolVersion="2025-11-25", capabilities={}, clientInfo={"name": "e2e", "version": "1"})
print(len(ask("tools/list")["tools"]), "tools")
if "--read-only" not in options:
    run = json.loads(use("start_job", image=image, memory="64MiB", command=["sh", "-c", "sh hello.sh; cp note.txt /outputs/answer"],
        files=[{"path": "hello.sh", "text": "echo hello\n"}], send=["note.txt"]))["run"]
    print(json.loads(use("show_run", run=run, wait_seconds=50))["state"], run)
    print(use("read_run_output", run=run).split()[-1], use("read_run_file", run=run, path="answer").split()[-1])
    print(use("save_run_files", run=run).split()[0], use("start_job", image=image, gpus=1))
mcp.stdin.close()
sys.exit(mcp.wait(5))
EOP
mkdir "$TMP/notes"
echo 42 >"$TMP/notes/note.txt"
${PYTHON:-python3} "$TMP/assistant.py" "$TMP/cfab" "$IMAGE" --max-gpus 0 --save-to "$TMP/kept" --send-from "$TMP/notes" >"$TMP/assistant" || die "$(cat "$TMP/assistant")"
id=$(sed -n 's/^succeeded //p' "$TMP/assistant")
same "$(sed "s/ $id//" "$TMP/assistant" | flat)" '9 tools succeeded hello 42 Saved gpus: the user allows you 0 GPUs at a time '
same "$(cat "$TMP/kept/$id/answer")" 42
cfab show "$id" | grep '^Assistant  *e2e' >/dev/null || die "$(cfab show "$id")"
same "$(${PYTHON:-python3} "$TMP/assistant.py" "$TMP/cfab" "$IMAGE" --read-only)" '6 tools'
say "an AI assistant sends files with a job and reads its results, within its limits"

# A notebook, as two people's browsers would use it.
web() { # PERSON, then arguments for curl. Prints the status, and leaves the answer in $TMP/answer.
	local who=$1
	shift
	curl -sk -m 20 -b "$TMP/$who.jar" -c "$TMP/$who.jar" -o "$TMP/answer" -w '%{http_code}' "$@"
}
person() { # Adds someone and signs them in.
	local code
	code=$(cfab users add "$1" | sed -n 's/.*#code=//p')
	same "$(web "$1" --json "{\"code\":\"$code\"}" "https://localhost:$PORT/api/v1/sign-in")" 200
}
launch() { # Launches JupyterLab for ann, and sets run once it is ready.
	same "$(web ann --json '{"template":"jupyterlab","cpus":0.8,"memory":"600MiB","disk":"1GiB"}' "https://localhost:$PORT/api/v1/projects/default/apps")" 201
	run=$(sed -n 's/^{"id":"\([a-z0-9]*\)".*/\1/p' "$TMP/answer")
	wait_for "show $run" '^Ready  '
}
enter() { # Opens it as ann, and sets ticket and app, which is its address.
	ticket=$(curl -sk -b "$TMP/ann.jar" -o /dev/null -w '%{redirect_url}' "https://localhost:$PORT/open/$run")
	app=${ticket%%/.cfab*}
	same "$(web ann "$ticket")" 303
	same "$(web ann "$app/lab")" 200
}
xsrf() { awk '$6 == "_xsrf" {print $7}' "$TMP/ann.jar"; }
if [ "$LAB" != no ]; then
	wait $download || die "could not download $LAB_IMAGE: $(cat "$TMP/pull.log")"
	person ann
	person bob
	launch
	enter
	same "$(web ann -X PUT -H "X-XSRFToken: $(xsrf)" --json '{"type":"file","format":"text","content":"still here"}' "$app/api/contents/kept.txt")" 201
	# A WebSocket stays open, so curl is made to give up on it.
	same "$(web ann -m 2 --http1.1 -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H "Origin: $app" -H 'Sec-WebSocket-Version: 13' \
		-H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "$app/api/events/subscribe" || true)" 101
	say "a notebook opens from the portal, saves a file and has its WebSocket"

	link=$(curl -sk -b "$TMP/ann.jar" -o /dev/null -w '%{redirect_url}' "https://localhost:$PORT/open/$run")
	same "$(web bob "$link")" 403
	same "$(web bob "$app/api/contents/kept.txt")" 403
	! grep -q 'still here' "$TMP/answer" || die "bob can read ann's file"
	same "$(curl -sk -b "$TMP/bob.jar" -o /dev/null -w '%{redirect_url}' "https://localhost:$PORT/open/$run")" "https://localhost:$PORT/#/runs/$run"
	same "$(web bob "https://localhost:$PORT/api/v1/runs/$run")" 404
	say "someone else who has the link cannot open it"

	cfab stop "$run" >/dev/null
	wait_for "show $run" cancelled
	launch
	enter
	same "$(web ann "$app/api/contents/kept.txt")" 200
	grep -q 'still here' "$TMP/answer" || die "$(cat "$TMP/answer")"
	cfab stop "$run" >/dev/null
	wait_for "show $run" cancelled
	say "after stopping it and launching again, the file is still there"

	run=$(cfab launch -d --cpus 0.8 --memory 600MiB --disk 1GiB --workspace none jupyterlab)
	wait_for "show $run" '^Ready  '
	cfab stop "$run" >/dev/null
	wait_for "show $run" cancelled
	say "a notebook also starts without a workspace"
fi

# An app that says who asks, what it was given and how often it has started.
catalog() { # VERSION
	cat >"$TMP/page.json" <<-END
		{"title": "Page", "image": "$IMAGE", "port": 8000, "workspace": "/data", "cpus": 0.1, "memory": "64MiB", "disk": "100MiB",
		 "env": {"VERSION": "$1"}, "command": ["sh", "-c", "mkdir -p /tmp/www/cgi-bin; cd /tmp/www; touch index.html; echo started >>/data/starts; echo started; trap 'exit 0' TERM; trap 'exit 3' USR1; printf '#!/bin/sh\\necho; echo \"user=\$HTTP_COMPUFAB_USER secret=\$SECRET version=\$VERSION starts=\$(wc -l </data/starts)\"\\n' >cgi-bin/page; printf '#!/bin/sh\\necho; kill -USR1 1\\n' >cgi-bin/crash; chmod +x cgi-bin/*; httpd -f -p 127.0.0.1:8000 -h /tmp/www & wait"]}
	END
	cfab templates set page "$TMP/page.json" >/dev/null
}
page() { # Opens the team's app as dora, sets app to its address, and compares what it says.
	local link
	link=$(curl -sk -b "$TMP/dora.jar" -o /dev/null -w '%{redirect_url}' "https://localhost:$PORT/open/team-page")
	app=${link%%/.cfab*}
	same "$(web dora "$link")" 303
	same "$(web dora -H 'CompuFab-User: eve' -H 'CompuFab_User: eve' "$app/cgi-bin/page")" 200
	same "$(cat "$TMP/answer")" "user=dora secret=s3cret $1"
}
person dora
person emil
cfab projects add web >/dev/null
cfab projects join web dora >/dev/null
catalog 1
echo "s3cret" | cfab team-apps add team-page --app page --project web --secret SECRET >/dev/null
wait_for "team-apps show team-page" '^State .*running'
page "version=1 starts=1"
same "$(curl -sk -b "$TMP/emil.jar" -o /dev/null -w '%{redirect_url}' "https://localhost:$PORT/open/team-page")" "https://localhost:$PORT/#/open/team-page?wait=1"
same "$(web emil "$app/cgi-bin/page")" 403
! cfab team-apps show team-page | grep s3cret || die "the secret can be read"
say "a team's app opens for its members, learns who they are, and is closed to others"

web dora -m 5 "$app/cgi-bin/crash" >/dev/null || true
wait_for "team-apps show team-page" 'exited with code 3'
wait_for "team-apps show team-page" '^State .*running'
page "version=1 starts=2"
kill_server
for n in one two; do kill_agent $n; done
start_server
for n in one two; do start_agent $n; done
wait_for nodes 'one  *ready'
wait_for nodes 'two  *ready'
wait_for "team-apps show team-page" '^State .*running'
page "version=1 starts=2"
say "it starts again after a crash, and runs on while the server and the agents restart"

catalog 2
sleep 2
page "version=1 starts=2"
cfab team-apps update team-page >/dev/null
wait_for "team-apps show team-page" '^State .*running'
page "version=2 starts=3"
cfab team-apps update team-page --back >/dev/null
wait_for "team-apps show team-page" '^State .*running'
page "version=1 starts=4"
wait_for "team-apps logs team-page" '^started$' # It takes a moment to get here.
same "$(cfab team-apps logs team-page)" started
cfab projects leave web dora >/dev/null
same "$(web dora "$app/cgi-bin/page")" 403
! cfab team-apps remove team-page >/dev/null 2>&1 || die "it was removed with its files"
cfab team-apps remove --delete-files team-page >/dev/null
say "it is updated only when asked, goes back, keeps its files, and closes for those who leave"

if [ "$GPU" != no ]; then
	cfab nodes drain two # Both nodes are this machine, with the same GPUs.
	gpus=$(cfab nodes | grep -c "^GPU [0-9]* of one: .* free") || die "$(cfab nodes)"
	count='ls /dev | grep -c "^nvidia[0-9]"'
	same "$(cfab run --gpus 1 --memory 64MiB --cpus 0.1 "$IMAGE" sh -c "$count" 2>/dev/null)" 1
	same "$(cfab run --env NVIDIA_DRIVER_CAPABILITIES=all --memory 64MiB --cpus 0.1 "$IMAGE" sh -c "$count" 2>/dev/null)" 0
	say "a job gets the GPU it asks for, and none if it does not ask"
	busy=$(job --gpus "$gpus" "$IMAGE" sh -c 'trap "exit 0" TERM; while :; do sleep 0.1; done')
	wait_for "show $busy" running
	next=$(job --gpus 1 "$IMAGE" sh -c "$count")
	wait_for "show $next" "first in line for a GPU: one is being kept for this run, and .* in use"
	wait_for "show $busy" "GPU use"
	cfab stop "$busy" >/dev/null
	same "$(cfab logs -f "$next")" 1
	say "a job waits for a GPU, is told so, and gets it when it is free"
	cfab nodes resume two
fi

cfab nodes drain two
cfab workspaces add big
# What has not reached the disk yet counts as memory, so all of it has to fit.
cfab run --workspace big --disk 300MiB --memory 512MiB --cpus 0.1 "$IMAGE" dd if=/dev/zero of=/workspace/x bs=1M count=200 >/dev/null 2>"$TMP/big" || die "$(cat "$TMP/big")"
cfab agent offer --state "$TMP/one" --disk 400MiB >/dev/null
wait_for nodes 'one .* of 400 MiB'
large=$(job --disk 300MiB "$IMAGE" true)
wait_for "show $large" "one, where workspaces take up .* of the 400 MiB of disk that it offers, and this needs 300 MiB more"
same "$(cfab run --workspace big --disk 300MiB --memory 64MiB --cpus 0.1 "$IMAGE" ls /workspace 2>/dev/null)" x
wait_for "show $large" "where workspaces take up 20[0-9] MiB"
cfab workspaces remove big
wait_for "show $large" succeeded
cfab agent offer --state "$TMP/one" --disk 20GiB >/dev/null
say "files that stay in a workspace count towards the disk space on offer"

mine=$(job "$IMAGE" sleep 60)
wait_for "show $mine" running
cfab agent pause --evict --state "$TMP/one" >/dev/null
wait_for "show $mine" "the machine's owner took it back"
wait_for nodes 'one  *paused'
say "an owner can take their machine back"

# Every day for an hour, but not in this one or the next.
hour=$(date $([ "$AGENT" = native ] || echo -u) +%-H) # Containers have no time zone.
cfab agent resume --state "$TMP/one" >/dev/null
cfab agent offer --state "$TMP/one" --hours "$(((hour + 2) % 24)):00-$(((hour + 3) % 24)):00" --at-end stop --warn 12s >/dev/null
wait_for nodes 'one  *paused: its owner lends it again on'
late=$(job "$IMAGE" sleep 60)
wait_for "show $late" 'one could run it, and its owner lends it again on'
cfab agent resume --state "$TMP/one" --for 16s >/dev/null
wait_for "show $late" running
wait_for "show $late" '^Stops at'
wait_for "show $late" "the hours in which the machine's owner lends it are over"
wait_for nodes 'one  *paused: its owner lends it again on'
say "a machine works only in the hours that its owner set, and warns before it stops work"

for _ in $(seq 50); do
	left=$(containers | wc -l)
	[ $((left)) -eq 0 ] && break
	sleep 0.2
done
same "$((left))" 0
say "no containers were left behind"
echo PASSED
