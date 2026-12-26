#!/usr/bin/env bash
# Installs, upgrades and removes the package on this machine, and moves a
# server to a new home with a backup, while a job goes on.
#
#   scripts/package-test.sh build         make two versions in dist/test
#   sudo scripts/package-test.sh          test them
#
# Only for a machine that is thrown away afterwards, with systemd and Docker or
# Podman. The newer version differs in one thing: its database has one more
# upgrade, which the older one cannot read.
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=$PWD/dist/test
IMAGE=${IMAGE:-docker.io/library/busybox:1.37}

if [ "${1:-}" = build ]; then
	copy=$(mktemp -d)
	trap 'rm -rf "$copy"' EXIT
	mkdir -p "$OUT"
	cp -R LICENSE go.mod go.sum cmd internal packaging "$copy/"
	(cd "$copy" && go run ./packaging deb 0.0.1)
	# The list of upgrades ends with "`}" at the start of a line.
	awk '!done && /^`}$/ { print "`, `CREATE TABLE package_test(x);`}"; done = 1; next } { print }' internal/server/store.go >"$copy/internal/server/store.go"
	! cmp -s internal/server/store.go "$copy/internal/server/store.go"
	(cd "$copy" && go run ./packaging deb 0.0.2)
	cp "$copy"/dist/*.deb "$OUT/"
	exit
fi

[ "$(id -u)" = 0 ] || { echo "run this with sudo" >&2; exit 1; }
[ ! -e /var/lib/cfab ] || { echo "/var/lib/cfab is there already; this test is only for a machine without CompuFab" >&2; exit 1; }
arch=$(dpkg --print-architecture)
old=$OUT/compufab_0.0.1_$arch.deb new=$OUT/compufab_0.0.2_$arch.deb
data=/var/lib/cfab/server
tmp=$(mktemp -d)
export CFAB_CONFIG=$tmp/login.json

finish() {
	status=$?
	if [ $status -ne 0 ]; then
		echo "FAILED" >&2
		cat "$tmp/nodes" >&2 || true
		journalctl --no-pager -n 60 -u cfab-server -u cfab-agent >&2 || true
		ss -Hltnp >&2 || true # In case something else has a port that the test needs.
	fi
	rm -rf "$tmp"
	exit $status
}
trap finish EXIT
say() { printf '%s\n' "- $*"; }
die() { echo "  $*" >&2; exit 1; }
same() { [ "$1" = "$2" ] || die "expected: $2 / got: $1"; }
until_ok() { # Tries for 30 seconds.
	for _ in $(seq 60); do
		if "$@" >/dev/null 2>&1; then return; fi
		sleep 0.5
	done
	die "still not true: $*"
}
state() { systemctl is-active "$1" || true; }
ready() { cfab nodes >"$tmp/nodes" && grep -q ' ready ' "$tmp/nodes"; }
runs() { cfab show "$1" >"$tmp/show" && grep -q '^State *running' "$tmp/show"; }

port=443 # One that needs rights. Something else on this machine may have it.
while taken=$(ss -Hltnp "sport = :$port") && [ -n "$taken" ]; do
	echo "  port $port is taken: $taken"
	port=$((port + 1))
done

say "install: nothing runs yet"
dpkg -i "$old" >"$tmp/dpkg"
grep -q 'sudo cfab server init' "$tmp/dpkg"
same "$(cfab version)" "cfab 0.0.1"
systemctl start cfab-server cfab-agent # Without data this does nothing, and is no error.
same "$(state cfab-server) $(state cfab-agent)" "inactive inactive"

say "a server that has its own user and starts with the machine"
cfab server init >"$tmp/init"
grep -q 'sudo systemctl enable --now cfab-server' "$tmp/init"
systemctl enable --now cfab-server 2>/dev/null
same "$(ps -o user= -p "$(systemctl show -p MainPID --value cfab-server)")" cfab
same "$(stat -c '%U %a' $data $data/ca.pem | tr '\n' ' ')" "cfab 700 cfab 600 "
$(grep -o 'cfab login .*' "$tmp/init" | sed 's|https://[^ ]*|https://localhost:8443|') >/dev/null

say "an agent"
$(cfab nodes token | grep -o 'cfab agent join .*') >"$tmp/join"
grep -q 'sudo systemctl enable --now cfab-agent' "$tmp/join"
systemctl enable --now cfab-agent 2>/dev/null
until_ok ready
same "$(cfab run "$IMAGE" echo hello 2>/dev/null)" hello

say "options, and a port that needs rights"
echo "OPTIONS=--listen :$port --lost-after 1m" >/etc/cfab/server.conf
systemctl restart cfab-server
curl -ksf -o /dev/null "https://localhost:$port/"
echo 'OPTIONS=--lost-after 1m' >/etc/cfab/server.conf
systemctl restart cfab-server
until_ok ready

say "a backup while a job runs"
job=$(cfab run -d "$IMAGE" sh -c 'for i in $(seq 25); do echo $i; sleep 1; done')
until_ok runs "$job"
cfab server backup "$tmp/backup" >/dev/null
same "$(stat -c '%U %a' "$tmp/backup")" "root 600"

say "an upgrade restarts both, and the job goes on"
before=$(systemctl show -p MainPID --value cfab-server cfab-agent)
dpkg -i "$new" >/dev/null
same "$(cfab version) $(state cfab-server) $(state cfab-agent)" "cfab 0.0.2 active active"
after=$(systemctl show -p MainPID --value cfab-server cfab-agent)
[ "$before" != "$after" ]
until_ok ready
cfab nodes >/dev/null
runs "$job"
same "$(cat /etc/cfab/server.conf)" "OPTIONS=--lost-after 1m"
same "$(stat -c '%U %a' $data/before-upgrade.db)" "cfab 600"

say "going back to the old version"
dpkg -i --force-downgrade "$old" >"$tmp/dpkg" 2>&1
grep -q 'cfab-server did not start again. This shows why' "$tmp/dpkg"
journalctl -u cfab-server >"$tmp/journal"
grep -q "cfab server restore --data $data $data/before-upgrade.db" "$tmp/journal"
systemctl stop cfab-server
cfab server restore $data/before-upgrade.db >"$tmp/restore"
grep -q "The database that was there is now $data/replaced.db" "$tmp/restore"
systemctl start cfab-server
until_ok ready
runs "$job"

say "the job never noticed"
cfab logs -f "$job" >"$tmp/log"
same "$(tr '\n' ' ' <"$tmp/log")" "$(seq 25 | tr '\n' ' ')"
forgotten() { [ -z "$(ls /var/lib/cfab/agent/runs)" ]; } # Its machine has nothing left of it.
until_ok forgotten

say "removing the package keeps the data"
dpkg -P compufab >"$tmp/dpkg" 2>&1
grep -q "The pool's data is still in /var/lib/cfab" "$tmp/dpkg"
same "$(state cfab-server) $(state cfab-agent)" "inactive inactive"
[ ! -e /usr/bin/cfab ] && [ ! -e /etc/cfab ] && [ -e $data/cfab.db ]

say "a new home for the server, from the backup"
mv $data "$tmp/lost"
dpkg -i "$new" >/dev/null
cfab server restore "$tmp/backup" >/dev/null
systemctl enable --now cfab-server cfab-agent 2>/dev/null
until_ok ready
cfab show "$job" >"$tmp/show" # It ended after the backup was made.
grep -q 'the node lost track of this run' "$tmp/show"
same "$(cfab run "$IMAGE" echo again 2>/dev/null)" again
dpkg -P compufab >/dev/null 2>&1

echo PASSED
