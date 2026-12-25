#!/usr/bin/env bash
# Runs real containers through a real server and two agents, and kills them
# midway.
#
#   scripts/e2e.sh                 the agents run directly on this machine
#   AGENT=container scripts/e2e.sh the agents run in Linux containers, for
#                                  testing the Linux worker from a Mac
#
# IMAGE must contain sh, seq, stat and tail. SOCKET is the Docker or Podman
# socket as the agents see it. ENGINE is the matching command, used only for
# clean-up.
set -euo pipefail
cd "$(dirname "$0")/.."

IMAGE=${IMAGE:-docker.io/library/busybox:1.37}
AGENT=${AGENT:-native}
ENGINE=${ENGINE:-docker}
SOCKET=${SOCKET:-/var/run/docker.sock}
PORT=${PORT:-18443}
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

go build -o "$TMP/cfab" ./cmd/cfab
[ "$AGENT" = native ] || CGO_ENABLED=0 GOOS=linux go build -o "$TMP/cfab-linux" ./cmd/cfab

start_server() {
	"$TMP/cfab" server --data "$TMP/server" --listen ":$PORT" --lost-after 3s 2>>"$TMP/server.log" &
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
		"$ENGINE" create --name "$BOX-$1" --security-opt label=disable -v "$TMP:/t" -v "$SOCKET:/run.sock" \
			--entrypoint /t/cfab-linux "$IMAGE" agent --state "/t/$1" --runtime /run.sock >/dev/null
	fi
	cfab agent offer --state "$TMP/$1" --cpus 1 --memory 1GiB >/dev/null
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
wait_for() { # COMMAND PATTERN
	# Not grep -q, which leaves early and so makes cfab fail on a closed pipe.
	for _ in $(seq 100); do "$TMP/cfab" $1 2>/dev/null | grep "$2" >/dev/null && return; sleep 0.2; done
	"$TMP/cfab" $1 >&2 || true
	die "timed out waiting for '$2' in: cfab $1"
}
job() { cfab run -d --cpus 0.1 --memory 64MiB "$@"; }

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
wait_for "logs $long" 'tick 2'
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
again=$(job --rerun "$IMAGE" sh -c 'echo begun; sleep 5; echo finished')
wait_for "logs $once" once
wait_for "logs $again" begun
kill_agent two
cfab nodes resume one
wait_for "show $again" 'Attempt  *2'
wait_for "show $once" unreachable
start_agent two
same "$(cfab logs -f "$again" | grep -v '^$' | flat)" 'begun [CompuFab: the node was lost. The run started again from here] begun finished '
same "$(cfab logs -f "$once" | flat)" 'once finished '
wait_for "show $once" succeeded
say "after losing a node, only the job that allowed it ran again"

(
	set +e
	cfab run --memory 64MiB --cpus 0.1 --env WHO=world "$IMAGE" sh -c 'echo "hello $WHO"; echo problem >&2; exit 42' >"$TMP/out" 2>/dev/null
	same "$? $(sort "$TMP/out" | flat)" '42 hello world problem '
) && say "output, errors, environment and exit code come back" &
a=$!
(
	limits=$(cfab run --cpus 0.5 --memory 96MiB "$IMAGE" cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max 2>/dev/null | flat)
	same "$limits" '50000 100000 100663296 '
	! cfab run --memory 32MiB --cpus 0.1 "$IMAGE" tail /dev/zero >/dev/null 2>"$TMP/oom" || die 'should have failed'
	grep -q 'out of memory (limit 32 MiB)' "$TMP/oom" || die "$(cat "$TMP/oom")"
	! cfab run --memory 32MiB --cpus 0.1 --time-limit 2s "$IMAGE" sleep 60 >/dev/null 2>"$TMP/time" || die 'should have failed'
	grep -q 'reached its time limit (2s)' "$TMP/time" || die "$(cat "$TMP/time")"
) && say "CPU, memory and time limits are enforced" &
b=$!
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
for p in $a $b $c $d $e; do wait $p; done

cfab nodes drain two
mine=$(job "$IMAGE" sleep 60)
wait_for "show $mine" running
cfab agent pause --evict --state "$TMP/one" >/dev/null
wait_for "show $mine" "the machine's owner took it back"
wait_for nodes 'one  *paused'
say "an owner can take their machine back"

for _ in $(seq 50); do
	left=$(containers | wc -l)
	[ $((left)) -eq 0 ] && break
	sleep 0.2
done
same "$((left))" 0
say "no containers were left behind"
echo PASSED
