#!/usr/bin/env bash
# Runs real containers through a real server and agent, and kills both midway.
#
#   scripts/e2e.sh                 the agent runs directly on this machine
#   AGENT=container scripts/e2e.sh the agent runs in a Linux container, for
#                                  testing the Linux worker from a Mac
#
# IMAGE must contain sh, seq and tail. SOCKET is the Docker or Podman socket as
# the agent sees it. ENGINE is the matching command, used only for clean-up.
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
server_pid= agent_pid= node=

cleanup() {
	status=$?
	trap - EXIT
	kill $(jobs -p) 2>/dev/null || true
	[ -n "$server_pid" ] && kill -9 "$server_pid" 2>/dev/null || true
	[ -n "$agent_pid" ] && kill -9 "$agent_pid" 2>/dev/null || true
	[ "$AGENT" = container ] && "$ENGINE" rm -f "$BOX" >/dev/null 2>&1 || true
	if [ -n "$node" ]; then
		"$ENGINE" ps -aq --filter "label=cfab.node=$node" | xargs -r "$ENGINE" rm -f >/dev/null 2>&1 || true
	fi
	if [ $status -ne 0 ]; then
		echo "FAILED. Logs are in $TMP" >&2
		tail -n 15 "$TMP/server.log" "$TMP/agent.log" >&2 || true
	else
		rm -rf "$TMP"
	fi
}
trap cleanup EXIT

say() { printf '%s\n' "- $*"; }
die() { echo "  $*" >&2; exit 1; }
same() { [ "$1" = "$2" ] || die "expected: $2 / got: $1"; }
cfab() { "$TMP/cfab" "$@"; }

go build -o "$TMP/cfab" ./cmd/cfab
[ "$AGENT" = native ] || CGO_ENABLED=0 GOOS=linux go build -o "$TMP/cfab-linux" ./cmd/cfab

start_server() {
	"$TMP/cfab" server --data "$TMP/server" --listen ":$PORT" 2>>"$TMP/server.log" &
	server_pid=$!
}
kill_server() {
	kill -9 "$server_pid"
	wait "$server_pid" 2>/dev/null || true
	! "$TMP/cfab" runs >/dev/null 2>&1 || die "the server is still answering"
}

join_agent() {
	if [ "$AGENT" = native ]; then
		cfab agent join "localhost:$PORT" --state "$TMP/agent" --token "$1" --name e2e >/dev/null
	else
		"$ENGINE" run --rm --security-opt label=disable -v "$TMP:/t" --entrypoint /t/cfab-linux "$IMAGE" \
			agent join "host.containers.internal:$PORT" --state /t/agent --token "$1" --name e2e >/dev/null
		"$ENGINE" create --name "$BOX" --security-opt label=disable -v "$TMP:/t" -v "$SOCKET:/run.sock" \
			--entrypoint /t/cfab-linux "$IMAGE" agent --state /t/agent --runtime /run.sock >/dev/null
	fi
}
start_agent() {
	if [ "$AGENT" = native ]; then
		"$TMP/cfab" agent --state "$TMP/agent" --runtime "$SOCKET" 2>>"$TMP/agent.log" &
		agent_pid=$!
	else
		"$ENGINE" start "$BOX" >/dev/null
	fi
}
kill_agent() {
	if [ "$AGENT" = native ]; then kill -9 "$agent_pid"; wait "$agent_pid" 2>/dev/null || true
	else "$ENGINE" kill -s KILL "$BOX" >/dev/null; "$ENGINE" logs "$BOX" >"$TMP/agent.log" 2>&1; fi
}
wait_for() { # COMMAND PATTERN
	for _ in $(seq 100); do "$TMP/cfab" $1 2>/dev/null | grep -q "$2" && return; sleep 0.2; done
	die "timed out waiting for '$2' in: cfab $1"
}

cfab server init --data "$TMP/server" >"$TMP/init"
start_server
login=$(sed -n 's/.*\(--fingerprint .*\)/\1/p' "$TMP/init")
for _ in $(seq 50); do cfab login "https://localhost:$PORT" $login >/dev/null 2>&1 && break; sleep 0.1; done
join_agent "$(cfab nodes token | sed -n 's/.*--token //p')"
start_agent
wait_for nodes online
node=$(cfab nodes | awk '$2 == "e2e" {print $1}')
say "the node joined: $(cfab nodes | awk '$2 == "e2e"')"

if [ "$AGENT" = container ]; then
	# State 0A is LISTEN. Loopback and network, IPv4 and IPv6.
	open=$("$ENGINE" exec "$BOX" sh -c "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null" | awk '$4 == "0A"' | wc -l)
	same "$((open))" 0
	say "the worker listens on no port"
fi

# These run side by side, and the kills below happen while they do.
long=$(cfab run -d --cpus 0.1 --memory 64MiB --name long "$IMAGE" sh -c 'for i in $(seq 24); do echo tick $i; sleep 0.5; done; exit 5')
away=$(cfab run -d --cpus 0.1 --memory 64MiB --name away "$IMAGE" sh -c 'echo start; sleep 4; echo end')
forever=$(cfab run -d --cpus 0.1 --memory 64MiB --name forever "$IMAGE" sh -c 'trap "echo bye; exit 0" TERM; echo ready; while :; do sleep 0.1; done')
wait_for "logs $long" 'tick 2'
wait_for "logs $forever" ready
"$TMP/cfab" logs -f "$long" >"$TMP/followed" 2>/dev/null &
follower=$!

kill_agent
sleep 5 # "away" ends while nobody is watching.
start_agent
kill_server
sleep 1
start_server
wait_for "show $away" succeeded
same "$(cfab logs "$away" | tr '\n' ' ')" 'start end '
say "a job that ended while the agent was down kept its result"

wait $follower
same "$(cat "$TMP/followed")" "$(for i in $(seq 24); do echo "tick $i"; done)"
wait_for "show $long" 'exited with code 5'
say "a job survived killing the agent and the server, with a complete log and exit code"

cfab stop "$forever" >/dev/null
wait_for "show $forever" cancelled
same "$(cfab logs -f "$forever" | tr '\n' ' ')" 'ready bye '
say "a stopped job was asked to exit first"

(
	set +e
	cfab run --env WHO=world "$IMAGE" sh -c 'echo "hello $WHO"; echo problem >&2; exit 42' >"$TMP/out" 2>/dev/null
	same "$? $(sort "$TMP/out" | tr '\n' ' ')" '42 hello world problem '
) && say "output, errors, environment and exit code come back" &
a=$!
(
	limits=$(cfab run --cpus 0.5 --memory 96MiB "$IMAGE" cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max 2>/dev/null | tr '\n' ' ')
	same "$limits" '50000 100000 100663296 '
	! cfab run --memory 32MiB "$IMAGE" tail /dev/zero >/dev/null 2>"$TMP/oom" || die 'should have failed'
	grep -q 'ran out of memory (limit 32 MiB)' "$TMP/oom" || die "$(cat "$TMP/oom")"
) && say "CPU and memory limits are enforced" &
b=$!
(
	cfab run "$IMAGE" seq 1 200000 2>/dev/null | cmp - <(seq 1 200000)
	# One line of 300,000 characters, and no line break at the end.
	long="head -c 300000 /dev/zero | tr '\\0' x; printf end"
	cfab run "$IMAGE" sh -c "$long" 2>/dev/null | cmp - <(sh -c "$long")
) && say "large logs arrive intact" &
c=$!
(
	! cfab run localhost:1/no/such:image >/dev/null 2>"$TMP/pull" || die 'should have failed'
	grep -q 'could not download the image' "$TMP/pull" || die "$(cat "$TMP/pull")"
	! cfab run "$IMAGE" /no/such/program >/dev/null 2>"$TMP/exec" || die 'should have failed'
	grep -q 'could not start' "$TMP/exec" || die "$(cat "$TMP/exec")"
) && say "a missing image or program is explained" &
d=$!
for p in $a $b $c $d; do wait $p; done

for _ in $(seq 50); do
	left=$("$ENGINE" ps -aq --filter "label=cfab.node=$node" | wc -l)
	[ $((left)) -eq 0 ] && break
	sleep 0.2
done
same "$((left))" 0
say "no containers were left behind"
echo PASSED
