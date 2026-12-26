#!/usr/bin/env bash
# Prints what a release says about itself: how to install it, and its section
# of CHANGELOG.md. It fails if there is none. GitHub shows every line break in a
# release, so this joins the lines of each paragraph.
#
#   scripts/release-notes.sh 0.1.0
set -euo pipefail
cd "$(dirname "$0")/.."
version=$1
page=https://github.com/robert-mcdermott/compufab
changes=$(awk -v want="## $version" '/^## / { on = $0 == want; next } on' CHANGELOG.md |
	awk '/^$/ || /^- / { if (all != "") print all; all = $0; if (all == "") print; next } { sub(/^ +/, ""); all = all (all == "" ? "" : " ") $0 } END { print all }' | sed "s|](docs/|]($page/blob/v$version/docs/|g")
[ -n "${changes//[[:space:]]/}" ] || { echo "CHANGELOG.md has no section \"## $version\"" >&2; exit 1; }
cat <<END
$changes

## Install

On a Linux machine with systemd, for a server or a machine of a pool:

\`\`\`bash
curl -fsSL $page/releases/download/v$version/install.sh | sudo sh
\`\`\`

Without \`sudo\`, it installs only for you. That is enough for the command line, also on a Mac. If you have an older release, \`sudo cfab update\` gets this one. [The guide]($page/blob/v$version/docs/install.md) explains the rest.
END
