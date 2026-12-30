# Release matrix

The release workflow builds the frontend once, then runs each configured Go target on its own Linux runner. `CGO_ENABLED=0` permits cross-compilation. The target matrix is read from `.goreleaser.yaml`, including its exclusions.

Each build uses GoReleaser OSS in snapshot mode with the selected release version and one target. Archive naming, bundled files, Go flags and release templates remain in the existing GoReleaser configurations. Every archive is accompanied by its source commit, target, version and SHA256. The publishing job verifies the complete matrix before publishing. It uses GoReleaser's `extra_files` support to publish existing archives and checksums, with builds disabled. No Pro license is needed.

The workflow publishes five platform archives and checksums to GitHub Releases. Anyone can download them while the repository is public. Linux installation is tested against the actual release. The images job extracts the verified Linux binaries for private GHCR publication.

A tag push is rejected in `prepare`, before anything is built or published, unless `backend/cmd/server/VERSION` at the tagged commit already equals the tag version: commit the VERSION bump first, then tag that commit. Source builds of the tag (`go build`, GitHub source archives, Docker builds without `.git`) embed that file. To re-release an older tag created before this rule, run the workflow manually with `allow_version_mismatch=true`; it then emits a warning and builds with the tag version.

All build jobs use the commit resolved by `prepare`, including a manual release's selected tag. Helper scripts come from the workflow revision and are passed as a run-local artifact, so older application tags do not need to contain the new scripts. The workflow serializes release runs to prevent simultaneous updates to moving image tags.

Release tags support both upstream's `vX.Y.Z` format and this fork's `vX.Y.Z.N` format (for example, `v0.3.10.6`), optionally followed by a prerelease suffix such as `-rc.1`. The full version is preserved in VERSION, archives, manifests and image tags. Publication still requires a real tag pointing to the selected source commit; branch refs are accepted only for dry runs.

After fixing release tooling on `main`, use **Run workflow** on `main` with the existing tag as the `tag` input to retry an older release. **Re-run jobs** on the failed run uses its original workflow/tooling revision and will repeat the old failure.

## GitHub releases and private images

Push a VERSION change to main in `CaroLe-prw/sub2api-source` to trigger Auto Tag and Release. The images job runs after the GitHub release succeeds. It checks GHCR visibility before pushing to `ghcr.io/carole-prw/sub2api-private`. If the package is missing or public the job stops. A stable version updates the major, minor and latest tags. Prereleases publish only versioned tags. Bootstrap v0.3.21.16 is installers-only.

Use manual Release with `dry_run=true` to build archives and both OCI images without publishing. Use `packages_only=true` to skip images. A direct version tag push triggers the normal release path. See [deployment instructions](../../deploy/PRIVATE_UPDATES.md).
