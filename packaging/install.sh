#!/bin/sh
# Installs CompuFab.
#
# For the whole machine, with the services of a server or an agent:
#
#   curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sudo sh
#
# Only for yourself, without administrator rights:
#
#   curl -fsSL https://github.com/robert-mcdermott/compufab/releases/latest/download/install.sh | sh
#
# To get a certain release, end the line with: sh -s -- --version 0.1.0
#
# This downloads the archive for this kind of machine, compares its checksum,
# and runs "cfab install" from it, which does the rest.
set -eu

release= # Set when a release is built.

fail() {
	echo "CompuFab was not installed: $*" >&2
	exit 1
}

get() { curl -fsSL --proto-redir =https --retry 3 -o "$2" "$1"; }

sum() {
	if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d ' ' -f 1
}

main() {
	while [ $# -gt 0 ]; do
		case $1 in
		--version) [ $# -gt 1 ] || fail "--version needs a number, such as 0.1.0"; release=$2; shift ;;
		--version=*) release=${1#--version=} ;;
		*) fail "there is no option $1, only --version" ;;
		esac
		shift
	done
	case $(uname -s) in
	Linux) system=linux ;;
	Darwin) system=darwin ;;
	*) fail "there is no program for $(uname -s)" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "there is no program for processors of the kind $(uname -m)" ;;
	esac
	for tool in curl tar gzip; do
		command -v $tool >/dev/null || fail "this needs the program $tool"
	done
	base=${CFAB_RELEASES:-https://github.com/robert-mcdermott/compufab/releases}
	release=${release#v}
	from=$base/latest/download
	[ -z "$release" ] || from=$base/download/v$release

	dir=$(mktemp -d)
	trap 'rm -rf "$dir"' EXIT
	trap 'exit 1' HUP INT TERM
	get "$from/SHA256SUMS" "$dir/sums" || fail "could not get $from/SHA256SUMS"
	line=$(grep "  cfab_[0-9A-Za-z.-]*_${system}_$arch\.tar\.gz\$" "$dir/sums") || fail "this release has nothing for $system on $arch"
	file=${line##* }
	release=${file#cfab_}
	release=${release%%_*}
	echo "Downloading CompuFab $release for $system on $arch"
	get "$base/download/v$release/$file" "$dir/$file" || fail "could not get $base/download/v$release/$file"
	[ "$(sum "$dir/$file")" = "${line%% *}" ] || fail "the download arrived damaged; its checksum is wrong"
	tar -xzf "$dir/$file" -C "$dir" cfab
	"$dir/cfab" version >/dev/null || fail "programs cannot run in $dir. Choose another directory with TMPDIR=/some/directory before \"sh\""
	"$dir/cfab" install
}

main "$@" # Last, so that half a script does nothing.
