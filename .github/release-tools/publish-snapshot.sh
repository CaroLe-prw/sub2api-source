#!/usr/bin/env bash
# Run in the private checkout with a separate, authenticated public checkout.
set -euo pipefail
: "${TARGET_DIR:?}" "${RELEASE_TAG:?}" "${DRY_RUN:?}"

if [[ ! "$RELEASE_TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(\.[0-9]+)?(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Expected a release version tag" >&2
  exit 1
fi
case "$DRY_RUN" in true|false) ;; *) exit 1 ;; esac

sha=$(git rev-parse --verify "refs/tags/$RELEASE_TAG^{commit}")
git merge-base --is-ancestor "$sha" refs/remotes/origin/main || {
  echo "Only commits on main can be published" >&2
  exit 1
}
version=$(git show "$sha:backend/cmd/server/VERSION")
[[ "v$version" == "$RELEASE_TAG" ]] || { echo "Tag does not match VERSION" >&2; exit 1; }
tree=$(git rev-parse "$sha^{tree}")
# Only the tagged tree is imported. No branch, tag object, notes or parent
# from the private repository is ever pushed to the public remote.
git -C "$TARGET_DIR" fetch --quiet --no-tags --no-write-fetch-head "$PWD" "$tree"
cd "$TARGET_DIR"
git config user.name 'github-actions[bot]'
git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
snapshot=$(git commit-tree "$tree" -m "Sub2API $RELEASE_TAG")
[[ "$(git rev-list --parents -1 "$snapshot")" == "$snapshot" ]]
[[ "$(git rev-parse "$snapshot^{tree}")" == "$tree" ]]
if [[ "$DRY_RUN" == true ]]; then
  git push --dry-run --no-follow-tags origin "$snapshot:refs/tags/snapshot-check-$RELEASE_TAG"
  exit 0
fi
# A retry can verify an existing snapshot, never replace a published tag.
if git ls-remote --exit-code --refs origin "refs/tags/$RELEASE_TAG" >/dev/null; then
  git fetch --quiet --no-tags origin "refs/tags/$RELEASE_TAG"
  [[ "$(git rev-parse 'FETCH_HEAD^{tree}')" == "$tree" ]] || exit 1
  echo "Snapshot already exists. Retry the public Release workflow if needed."
  exit 0
fi
git tag -a "$RELEASE_TAG" "$snapshot" -m "Sub2API $RELEASE_TAG"
git push --no-follow-tags origin "refs/tags/$RELEASE_TAG:refs/tags/$RELEASE_TAG"
