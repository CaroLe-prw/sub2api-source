# Release matrix

The release workflow builds the frontend once, then runs each configured Go target on its own Linux runner. `CGO_ENABLED=0` permits cross-compilation. The target matrix is read from `.goreleaser.yaml`, including its exclusions.

Each build uses GoReleaser OSS in snapshot mode with the selected release version and one target. Archive naming, bundled files, Go flags and release templates remain in the existing GoReleaser configurations. Every archive is accompanied by its source commit, target, version and SHA256. The publishing job verifies the complete matrix before publishing. It uses GoReleaser's `extra_files` support to publish existing archives and checksums, with builds disabled. No Pro license is needed.

The private workflow publishes the five platform archives and checksums to the private GitHub Release. Linux installation is tested against the actual release. Image publication is handled separately by the public Docker workflow.

A tag push is rejected in `prepare`, before anything is built or published, unless `backend/cmd/server/VERSION` at the tagged commit already equals the tag version: commit the VERSION bump first, then tag that commit. Source builds of the tag (`go build`, GitHub source archives, Docker builds without `.git`) embed that file. To re-release an older tag created before this rule, run the workflow manually with `allow_version_mismatch=true`; it then emits a warning and builds with the tag version.

All build jobs use the commit resolved by `prepare`, including a manual release's selected tag. Helper scripts come from the workflow revision and are passed as a run-local artifact, so older application tags do not need to contain the new scripts. The workflow serializes release runs to prevent simultaneous updates to moving image tags.

Release tags support both upstream's `vX.Y.Z` format and this fork's `vX.Y.Z.N` format (for example, `v0.3.10.6`), optionally followed by a prerelease suffix such as `-rc.1`. The full version is preserved in VERSION, archives, manifests and image tags. Publication still requires a real tag pointing to the selected source commit; branch refs are accepted only for dry runs.

After fixing release tooling on `main`, use **Run workflow** on `main` with the existing tag as the `tag` input to retry an older release. **Re-run jobs** on the failed run uses its original workflow/tooling revision and will repeat the old failure.

## Private packages and public images

Push a VERSION change to main in `CaroLe-prw/sub2api-source` to trigger Auto Tag and Release. The private release is published first. The snapshot job then publishes only the tagged tree to `CaroLe-prw/sub2api` using its dedicated deploy key in the private secret `PUBLIC_RELEASE_DEPLOY_KEY`. No private history or tag annotations are included. Every tracked file in a public version is visible to image users.

The public tag triggers docker-image.yml, publishing amd64 and arm64 to `ghcr.io/carole-prw/sub2api`. It does not upload standalone packages. Private bootstrap v0.3.21.16 is excluded from public snapshots. For a packages-only release, create the tag via a workflow using its GITHUB_TOKEN and dispatch Release with `packages_only=true`. A direct version tag push triggers the normal release path.

Run Release on main with a tag and `dry_run=true` to test the private build. Run the public Docker workflow separately with a public version tag and `dry_run=true` to test images. Installer setup is in [PRIVATE_UPDATES.md](../../deploy/PRIVATE_UPDATES.md).
