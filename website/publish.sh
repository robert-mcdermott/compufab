#!/usr/bin/env bash
# Builds and checks the website, and puts it on the branch gh-pages, from which
# GitHub shows it. Nothing else changes: not your branch, and not your files.
#
#   website/publish.sh           shows what would change
#   website/publish.sh --push    publishes it
set -euo pipefail
cd "$(dirname "$0")/.."
remote=${REMOTE:-origin}
if [ -n "$(git status --porcelain -- website docs CHANGELOG.md internal/server/openapi.json internal/server/portal/favicon.svg)" ]; then
	echo "Commit your changes first, so that the website matches a commit." >&2
	exit 1
fi
node website/commands.mjs --check
node website/check.mjs

index=$(mktemp -d)
trap 'rm -rf "$index"' EXIT
export GIT_INDEX_FILE=$index/index
git --work-tree=dist/site add --all --force .
tree=$(git write-tree)
unset GIT_INDEX_FILE

parent=
if git ls-remote --exit-code --heads "$remote" gh-pages >"$index/heads"; then
	git fetch --quiet "$remote" gh-pages
	parent=$(git rev-parse FETCH_HEAD)
	if [ "$(git rev-parse "$parent^{tree}")" = "$tree" ]; then
		echo "The website is up to date."
		exit
	fi
	git diff --stat "$parent" "$tree" | tail -15
elif [ $? -ne 2 ]; then
	exit 1 # It cannot be reached. 2 only means that there is no such branch.
else
	echo "There is no branch gh-pages yet. This would be the first version."
fi
if [ "${1:-}" != --push ]; then
	echo "Nothing is published yet. Do that with: website/publish.sh --push"
	exit
fi
commit=$(git commit-tree "$tree" ${parent:+-p "$parent"} -m "Website from $(git rev-parse --short HEAD)")
git push "$remote" "$commit:refs/heads/gh-pages"
