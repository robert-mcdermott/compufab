#!/usr/bin/env bash
# Installs CompuFab with the script from a release, updates it, goes back and
# removes it, while a job goes on. Then the same for an ordinary user.
#
#   scripts/install-test.sh build         make two releases in dist/test
#   sudo scripts/install-test.sh          test them
#   sudo scripts/install-test.sh user     only the part for an ordinary user
#
# Only for a machine that is thrown away afterwards, with systemd and Docker or
# Podman. The newer release differs in one thing: its database has one more
# upgrade, which the older one cannot read.
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=$PWD/dist/test/releases
IMAGE=${IMAGE:-docker.io/library/busybox:1.37}

if [ "${1:-}" = build ]; then
	copy=$(mktemp -d)
	trap 'rm -rf "$copy"' EXIT
	for v in 1 2; do
		mkdir "$copy/$v"
		cp -R LICENSE go.mod go.sum cmd internal packaging "$copy/$v/"
	done
	# The list of upgrades ends with "`}" at the start of a line.
	awk '!done && /^`}$/ { print "`, `CREATE TABLE install_test(x);`}"; done = 1; next } { print }' internal/server/store.go >"$copy/2/internal/server/store.go"
	! cmp -s internal/server/store.go "$copy/2/internal/server/store.go"
	(cd "$copy/1" && go run ./packaging 0.0.1) &
	(cd "$copy/2" && go run ./packaging 0.0.2)
	wait $!
	rm -rf "$OUT"
	mkdir -p "$OUT/download" "$OUT/latest"
	mv "$copy/1/dist/v0.0.1" "$copy/2/dist/v0.0.2" "$OUT/download/"
	ln -s ../download/v0.0.2 "$OUT/latest/download"
	exit
fi

[ "$(id -u)" = 0 ] || { echo "run this with sudo" >&2; exit 1; }
for there in /var/lib/cfab /etc/cfab /usr/bin/cfab /usr/local/bin/cfab; do
	[ ! -e $there ] || { echo "$there is there already; this test is only for a machine without CompuFab" >&2; exit 1; }
done
data=/var/lib/cfab/server
tmp=$(mktemp -d)
export CFAB_CONFIG=$tmp/login.json
export PATH=/usr/bin:/bin:/usr/sbin:/sbin # What sudo leaves on Red Hat and its relatives.

finish() {
	status=$?
	if [ $status -ne 0 ]; then
		echo "FAILED" >&2
		tail -n 20 "$tmp"/said "$tmp"/nodes >&2 || true
		journalctl --no-pager -n 60 -u cfab-server -u cfab-agent >&2 || true
		journalctl --no-pager -n 20 _SYSTEMD_USER_UNIT=cfab@server.service >&2 || true
		ss -Hltnp >&2 || true # In case something else has a port that the test needs.
	fi
	rm -rf "$tmp"
	exit $status
}
trap finish EXIT
say() { printf '%s\n' "- $*"; }
die() { echo "  $*" >&2; exit 1; }
same() { [ "$1" = "$2" ] || die "expected: $2 / got: $1"; }
said() { grep -qF -- "$1" "$tmp/said" || die "it does not say: $1"; }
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
pids() { systemctl show -p MainPID --value cfab-server cfab-agent; }
# install runs the script as "curl | sh" does.
# Some machines make all new files private unless told otherwise.
install() { (umask 077 && sh -s -- "$@" <"$from/latest/download/install.sh" >"$tmp/said" 2>&1); }
refused() { if "$@" >"$tmp/said" 2>&1; then die "it should not have worked: $*"; fi; }

from=$OUT
export CFAB_RELEASES=file://$OUT

whole_machine() {
	say "nothing happens if something is wrong"
	refused install --version 0.0.9
	said "could not get file://$OUT/download/v0.0.9/SHA256SUMS"
	refused install --wrong
	said "there is no option --wrong"
	cp -R "$OUT" "$tmp/damaged"
	for f in "$tmp"/damaged/download/*/*.tar.gz; do echo >>"$f"; done
	CFAB_RELEASES=file://$tmp/damaged refused install
	said "its checksum is wrong"
	head -c 2000 "$OUT/latest/download/install.sh" >"$tmp/half" # The connection broke.
	sh <"$tmp/half" >"$tmp/said" 2>&1 || true
	touch /usr/bin/cfab
	refused install
	said "installed here as a package"
	rm /usr/bin/cfab
	[ ! -e /usr/local/bin/cfab ] && [ ! -e /etc/cfab ] && [ ! -e /var/lib/cfab ]

	say "install: nothing runs yet"
	install --version v0.0.1
	said "CompuFab 0.0.1 is installed: /usr/local/bin/cfab"
	said "sudo cfab server init"
	hash -r
	same "$(cfab version)" "cfab 0.0.1"
	same "$(readlink /usr/bin/cfab)" /usr/local/bin/cfab
	systemctl start cfab-server cfab-agent # Without data this does nothing, and is no error.
	same "$(state cfab-server) $(state cfab-agent)" "inactive inactive"

	say "a server that has its own user and starts with the machine"
	cfab server init >"$tmp/said"
	said 'sudo systemctl enable --now cfab-server'
	systemctl enable --now cfab-server 2>/dev/null
	same "$(ps -o user= -p "$(systemctl show -p MainPID --value cfab-server)")" cfab
	same "$(stat -c '%U %a' $data $data/ca.pem | tr '\n' ' ')" "cfab 700 cfab 600 "
	$(grep -o 'cfab login .*' "$tmp/said" | sed 's|https://[^ ]*|https://localhost:8443|') >/dev/null

	say "an agent"
	cfab nodes token >"$tmp/said"
	said "/releases/download/v0.0.1/install.sh | sudo sh"
	$(grep -o 'cfab agent join .*' "$tmp/said") >"$tmp/join"
	grep -q 'sudo systemctl enable --now cfab-agent' "$tmp/join"
	systemctl enable --now cfab-agent 2>/dev/null
	until_ok ready
	same "$(cfab run "$IMAGE" echo hello 2>/dev/null)" hello
	echo 'OPTIONS=--lost-after 1m' >/etc/cfab/server.conf
	systemctl restart cfab-server
	until_ok ready

	say "a backup while a job runs"
	job=$(cfab run -d "$IMAGE" sh -c 'for i in $(seq 25); do echo $i; sleep 1; done')
	until_ok runs "$job"
	cfab server backup "$tmp/backup" >/dev/null

	say "an update restarts both, and the job goes on"
	before=$(pids)
	cfab update --check >"$tmp/said"
	said "cfab 0.0.2 is there; this is 0.0.1."
	same "$(pids)" "$before"
	cfab update >"$tmp/said" 2>&1
	said "CompuFab 0.0.2 is installed: /usr/local/bin/cfab"
	same "$(cfab version) $(state cfab-server) $(state cfab-agent)" "cfab 0.0.2 active active"
	[ "$before" != "$(pids)" ]
	until_ok ready
	runs "$job"
	same "$(cat /etc/cfab/server.conf)" "OPTIONS=--lost-after 1m"
	same "$(stat -c '%U %a' $data/before-upgrade.db)" "cfab 600"
	before=$(pids)
	cfab update >"$tmp/said"
	said "cfab 0.0.2 is installed already, and is the latest release."
	same "$(pids)" "$before"

	say "going back to the old release"
	cfab update --version 0.0.1 >"$tmp/said" 2>&1
	said 'cfab-server did not start again. This shows why: sudo journalctl -u cfab-server'
	same "$(cfab version)" "cfab 0.0.1"
	journalctl -u cfab-server >"$tmp/journal"
	grep -q "cfab server restore --data $data $data/before-upgrade.db" "$tmp/journal"
	systemctl stop cfab-server
	cfab server restore $data/before-upgrade.db >"$tmp/said"
	said "The database that was there is now $data/replaced.db"
	systemctl start cfab-server
	until_ok ready
	runs "$job"

	say "the job never noticed"
	cfab logs -f "$job" >"$tmp/log"
	same "$(tr '\n' ' ' <"$tmp/log")" "$(seq 25 | tr '\n' ' ')"

	say "removing it keeps the data"
	cfab uninstall >"$tmp/said"
	said "Data and options are still in /var/lib/cfab and /etc/cfab."
	same "$(state cfab-server) $(state cfab-agent)" "inactive inactive"
	same "$(find /usr/bin/cfab /usr/local/bin /etc/systemd/system -name '*cfab*' 2>/dev/null)" ""
	[ -e $data/cfab.db ]

	say "the script again, for the latest release: everything is back"
	install
	said "CompuFab 0.0.2 is installed"
	hash -r
	systemctl enable --now cfab-server cfab-agent 2>/dev/null
	until_ok ready
	same "$(cfab run "$IMAGE" echo again 2>/dev/null)" again

	say "a new home for the server, from the backup"
	systemctl stop cfab-server
	mv $data "$tmp/lost"
	cfab server restore "$tmp/backup" >/dev/null
	systemctl start cfab-server
	until_ok ready
	cfab show "$job" >"$tmp/show" # It ended after the backup was made.
	grep -q 'the node lost track of this run' "$tmp/show"
	cfab uninstall >/dev/null
	rm -rf /var/lib/cfab /etc/cfab
}

ordinary_user() {
	say "an ordinary user, without sudo"
	useradd --create-home cfab-test
	uid=$(id -u cfab-test)
	loginctl enable-linger cfab-test 2>/dev/null || systemctl start "user@$uid"
	until_ok test -S "/run/user/$uid/systemd/private"
	chmod 755 "$tmp"
	cp -R "$OUT" "$tmp/releases" # Where that user can read it.
	chmod -R a+rX "$tmp/releases"
	# The user's shell and services may disagree about XDG_CONFIG_HOME.
	as() { runuser -u cfab-test -- env -i HOME=/home/cfab-test XDG_CONFIG_HOME=/nowhere CFAB_RELEASES="file://$tmp/releases" PATH=/usr/bin:/bin "$@"; }
	mine=/home/cfab-test/.local/bin/cfab
	as sh -s -- --version 0.0.1 <"$OUT/latest/download/install.sh" >"$tmp/said" 2>&1
	said "CompuFab 0.0.1 is installed: $mine"
	said 'export PATH="/home/cfab-test/.local/bin:$PATH"'
	as $mine server init >"$tmp/said"
	said "systemctl --user enable --now cfab@server"
	as env XDG_RUNTIME_DIR="/run/user/$uid" systemctl --user enable --now cfab@server 2>/dev/null
	until_ok curl -ksf https://localhost:8443/healthz
	mypid() { as env XDG_RUNTIME_DIR="/run/user/$uid" systemctl --user show -p MainPID --value cfab@server; }
	before=$(mypid)
	as $mine update >"$tmp/said" 2>&1
	said "CompuFab 0.0.2 is installed: $mine"
	same "$(as $mine version)" "cfab 0.0.2"
	[ "$(mypid)" != "$before" ]
	until_ok curl -ksf https://localhost:8443/healthz
	refused $mine update --version 0.0.1 # Root must not write into someone's home.
	said "belongs to someone else; run this without sudo"
	as $mine uninstall >"$tmp/said"
	said "Data and options are still in /home/cfab-test/.config/cfab."
	if curl -ksf -o /dev/null https://localhost:8443/healthz; then die "the server still runs"; fi
	same "$(find /home/cfab-test/.local/bin /home/cfab-test/.config/systemd -type f)" ""
}

[ "${1:-}" = user ] || whole_machine
ordinary_user
echo PASSED
