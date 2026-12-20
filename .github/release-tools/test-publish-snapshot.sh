#!/usr/bin/env bash
set -euo pipefail
script="$(cd "$(dirname "$0")" && pwd)/publish-snapshot.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git init --quiet --bare "$tmp/public.git"
git init --quiet "$tmp/source"
cd "$tmp/source"
git config user.name Test
git config user.email test@example.org
mkdir -p backend/cmd/server
echo unpublished > private-file
git add .
git commit -qm "development"
private=$(git rev-parse HEAD)
git rm -q private-file
echo '1.2.3.4' > backend/cmd/server/VERSION
git add .
git commit -qm "version"
git update-ref refs/remotes/origin/main HEAD
git tag -a v1.2.3.4 -m 'private annotation'
git tag v1.2.3.5
export TARGET_DIR="$tmp/destination" RELEASE_TAG=v1.2.3.4
git clone -q "$tmp/public.git" "$TARGET_DIR"
DRY_RUN=true bash "$script"
test -z "$(git -C "$tmp/public.git" show-ref || true)"
if DRY_RUN=false RELEASE_TAG=v1.2.3.5 bash "$script"; then exit 1; fi
DRY_RUN=false bash "$script"
DRY_RUN=false bash "$script"
test "$(git -C "$tmp/public.git" rev-list --all --count)" = 1
test "$(git -C "$tmp/public.git" rev-parse "$RELEASE_TAG^{tree}")" = "$(git rev-parse 'HEAD^{tree}')"
if git -C "$tmp/public.git" cat-file -e "$private"; then exit 1; fi
test "$(git -C "$tmp/public.git" tag -l --format='%(contents:subject)')" = "Sub2API $RELEASE_TAG"
