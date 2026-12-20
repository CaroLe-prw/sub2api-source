#!/usr/bin/env bash
set -euo pipefail
: "${RELEASE_VERSION:?}" "${RELEASE_SHA:?}" "${GITHUB_REPOSITORY:?}" "${RUNNER_TEMP:?}"
[[ "$GITHUB_REPOSITORY" == CaroLe-prw/sub2api-source ]]
[[ "$RELEASE_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(\.[0-9]+)?(-[0-9A-Za-z.-]+)?$ ]]
[[ "$RELEASE_SHA" =~ ^[a-f0-9]{40}$ ]]
image=ghcr.io/carole-prw/sub2api-private
check_visibility() {
  local visibility
  visibility=$(gh api users/CaroLe-prw/packages/container/sub2api-private --jq .visibility)
  [[ "$visibility" == private ]] || { echo 'Refusing to publish outside private GHCR' >&2; exit 1; }
}
if [[ ${DRY_RUN:-true} == false ]]; then
  check_visibility
fi
for arch in amd64 arm64; do
  args=(--platform "linux/$arch" --file ".release-context/$arch/Dockerfile"
    --label "org.opencontainers.image.version=$RELEASE_VERSION"
    --label "org.opencontainers.image.revision=$RELEASE_SHA"
    --label "org.opencontainers.image.source=https://github.com/$GITHUB_REPOSITORY"
    --tag "$image:$RELEASE_VERSION-$arch")
  if [[ ${DRY_RUN:-true} == false ]]; then
    args+=(--push)
  else
    args+=(--output "type=oci,dest=$RUNNER_TEMP/sub2api-$arch.oci.tar")
  fi
  docker buildx build "${args[@]}" ".release-context/$arch"
done
if [[ ${DRY_RUN:-true} == false ]]; then
  tags=(--tag "$image:$RELEASE_VERSION")
  if [[ "$RELEASE_VERSION" != *-* ]]; then
    major=${RELEASE_VERSION%%.*}
    minor=${RELEASE_VERSION#*.}
    tags+=(--tag "$image:$major.${minor%%.*}" --tag "$image:$major" --tag "$image:latest")
  fi
  check_visibility
  docker buildx imagetools create "${tags[@]}" "$image:$RELEASE_VERSION-amd64" "$image:$RELEASE_VERSION-arm64"
  docker buildx imagetools inspect "$image:$RELEASE_VERSION"
fi
