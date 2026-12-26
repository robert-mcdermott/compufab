#!/usr/bin/env bash
# Signs made-up people in through a real Keycloak, to check the optional sign-in
# against a provider that others have written.
#
#   ENGINE=podman scripts/sign-in.sh
#
# The first time, this downloads Keycloak, about 260 MB. It needs curl, jq and
# the ports below, which are open only to this machine.
set -euo pipefail
cd "$(dirname "$0")/.."

ENGINE=${ENGINE:-docker}
KEYCLOAK=${KEYCLOAK:-quay.io/keycloak/keycloak:26.8.4}
PORT=${PORT:-18443}
KEYCLOAK_PORT=${KEYCLOAK_PORT:-18480}
TMP=$(cd "$(mktemp -d "${TMPDIR:-/tmp}/cfab-sign-in.XXXXXX")" && pwd -P)
BOX=cfab-keycloak-$$
AT=http://localhost:$KEYCLOAK_PORT/realms/lab
HERE=https://localhost:$PORT
export CFAB_CONFIG=$TMP/login.json
server_pid=

stop_server() { [ -z "$server_pid" ] || { kill "$server_pid" && wait "$server_pid" || true; } 2>/dev/null; server_pid=; }
cleanup() {
	status=$?
	trap - EXIT
	stop_server
	[ $status = 0 ] || { "$ENGINE" logs "$BOX" >"$TMP/keycloak.log" 2>&1 || true; echo "FAILED. Logs are in $TMP" >&2; tail -n 20 "$TMP"/*.log >&2 || true; }
	"$ENGINE" rm -f "$BOX" >/dev/null 2>&1 || true
	[ $status != 0 ] || rm -rf "$TMP"
	exit $status
}
trap cleanup EXIT
say() { printf '%s\n' "- $*"; }
die() { echo "  $*" >&2; exit 1; }
same() { [ "$1" = "$2" ] || die "expected: $2 / got: $1"; }
wait_for() { for _ in $(seq 240); do ! curl -sfk -o /dev/null "$1" || return 0; sleep 0.5; done; die "no answer from $1"; }

password=$(head -c 15 /dev/urandom | base64)
head -c 24 /dev/urandom | base64 >"$TMP/secret"
jq -n --arg password "$password" --arg secret "$(cat "$TMP/secret")" --arg back "$HERE/sign-in/callback" '
	def person($name): {username: $name, enabled: true, email: "\($name)@example.org", emailVerified: true, firstName: $name, lastName: "Example",
		credentials: [{type: "password", value: $password}]};
	def client($id; $alg): {clientId: $id, secret: $secret, redirectUris: [$back], standardFlowEnabled: true, directAccessGrantsEnabled: false,
		attributes: {"pkce.code.challenge.method": "S256", "id.token.signed.response.alg": $alg}};
	{realm: "lab", enabled: true, sslRequired: "none", users: [person("ann"), person("bob")], clients: [client("compufab"; "RS256"), client("compufab-ec"; "ES256")]}
' >"$TMP/realm.json"
chmod 755 "$TMP" && chmod 644 "$TMP/realm.json" # Keycloak has a user of its own.
"$ENGINE" run -d --name "$BOX" --memory 1g --security-opt label=disable -p "127.0.0.1:$KEYCLOAK_PORT:8080" -v "$TMP/realm.json:/opt/keycloak/data/import/realm.json:ro" \
	-e "KC_HOSTNAME=http://localhost:$KEYCLOAK_PORT" "$KEYCLOAK" start-dev --import-realm >/dev/null

go build -o "$TMP/cfab" ./cmd/cfab
"$TMP/cfab" server init --data "$TMP/server" >"$TMP/init"
start_server() {
	"$TMP/cfab" server --data "$TMP/server" --listen "127.0.0.1:$PORT" --app-ports none "$@" 2>>"$TMP/server.log" &
	server_pid=$!
	wait_for "$HERE/healthz"
}

# api calls the portal as someone's browser would.
api() { local who=$1 method=$2 path=$3; shift 3; curl -sk -b "$TMP/$who.jar" -c "$TMP/$who.jar" -X "$method" "$HERE/api/v1$path" "$@"; }
# at_keycloak follows an address there, fills in the form if there is one, and
# prints where the browser is sent back to.
at_keycloak() {
	local who=$1 address=$2 as=$3 to form
	to=$(curl -s -b "$TMP/$who.kc" -c "$TMP/$who.kc" -o "$TMP/page" -w '%{redirect_url}' "$address")
	if [ -z "$to" ]; then
		form=$(tr '\n' ' ' <"$TMP/page" | sed -n 's/.*<form[^>]*action="\([^"]*\)".*/\1/p' | sed 's/&amp;/\&/g')
		[ -n "$form" ] || die "Keycloak shows no form: $(sed 's/<[^>]*>//g' "$TMP/page" | tr -s ' \n' ' ' | cut -c1-300)"
		to=$(curl -s -b "$TMP/$who.kc" -c "$TMP/$who.kc" -o "$TMP/page" -w '%{redirect_url}' --data-urlencode "username=$as" --data-urlencode "password=$password" "$form")
	fi
	case $to in "$HERE/sign-in/callback?"*) printf '%s' "$to" ;; *) die "Keycloak leads to '$to'" ;; esac
}
# through signs in there, and prints the page of the portal that follows.
through() {
	local who=$1 path=$2 as=$3 address
	address=$(api "$who" POST "$path" --json '{"to":"#/apps"}' | jq -er .address) || die "no address to go to"
	curl -sk -b "$TMP/$who.jar" -c "$TMP/$who.jar" -o /dev/null -w '%{redirect_url}' "$(at_keycloak "$who" "$address" "$as")"
}

wait_for "$AT/.well-known/openid-configuration"
start_server --oidc-issuer "$AT" --oidc-client compufab --oidc-secret "$TMP/secret" --oidc-name Keycloak
token=$(sed -n 's/.*\(cfab login .*\)/\1/p' "$TMP/init" | head -1)
fingerprint=$(printf '%s' "$token" | sed -n 's/.*--fingerprint \([^ ]*\).*/\1/p')
"$TMP/cfab" login "$HERE" --fingerprint "$fingerprint" --token "$(printf '%s' "$token" | sed -n 's/.*--token \([^ ]*\).*/\1/p')" >/dev/null
same "$(curl -sk "$HERE/api/v1/sign-in" | jq -r .provider)" Keycloak
for _ in $(seq 20); do ! grep -q 'people can also sign in' "$TMP/server.log" || break; sleep 0.2; done
grep -q 'people can also sign in' "$TMP/server.log" || die "the server does not accept what Keycloak says about itself"
say "the server accepts what Keycloak says about itself"

"$TMP/cfab" users add ann >"$TMP/link"
code=$(sed -n 's/.*#code=\([A-Za-z0-9]*\).*/\1/p' "$TMP/link")
to=$(through stranger /sign-in/elsewhere ann)
case $to in *problem=unknown*) ;; *) die "$to" ;; esac
same "$(api stranger GET /whoami -o /dev/null -w '%{http_code}')" 401
say "someone whom Keycloak knows, but nobody here, stays outside"

api ann POST /sign-in --json "{\"code\":\"$code\"}" >/dev/null
same "$(through ann /me/connection ann)" "$HERE/#/account?connect=1"
same "$(api ann PUT /me/connection | jq -r .connected)" ann
say "ann connects her account"

same "$(through laptop /sign-in/elsewhere ann)" "$HERE/#/apps"
same "$(api laptop GET /whoami | jq -r .name)" ann
same "$(through laptop /sign-in/elsewhere ann)" "$HERE/#/apps" # Keycloak remembers her, and shows no form.
say "ann signs in with it in another browser, without a password here"
case $(through other /sign-in/elsewhere bob) in *problem=unknown*) ;; *) die "bob is in" ;; esac
say "bob stays outside"

stop_server
start_server --oidc-issuer "$AT" --oidc-client compufab-ec --oidc-secret "$TMP/secret" --oidc-new-accounts
same "$(through phone /sign-in/elsewhere ann)" "$HERE/#/apps"
same "$(api phone GET /whoami | jq -r .name)" ann
say "it also works with keys for ES256"
same "$(through other /sign-in/elsewhere bob)" "$HERE/#/apps"
same "$(api other GET /whoami | jq -r '"\(.name) \(.role) \(.projects|length) \(.password)"')" "bob member 0 false"
say "with --oidc-new-accounts, bob gets an account without a project"

stop_server
echo wrong >"$TMP/wrong"
start_server --oidc-issuer "$AT" --oidc-client compufab --oidc-secret "$TMP/wrong"
case $(through desk /sign-in/elsewhere ann) in *problem=failed*) ;; *) die "signed in with the wrong secret" ;; esac
grep -q 'the provider answers unauthorized_client\|the provider answers invalid_client' "$TMP/server.log" || die "$(tail -3 "$TMP/server.log")"
say "with the wrong client secret nobody gets in, and the log says why"
echo PASSED
