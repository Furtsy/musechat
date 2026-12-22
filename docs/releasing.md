# Releasing

Maintainer checklist for musechat: how releases are cut and verified.

## Current state

- The next version is prepared in `internal/cli/version.go` (`stampVersion`)
  and is only tagged and pushed when the maintainer runs the release flow below.
- Release workflow: `.github/workflows/release.yml` runs on any pushed `v*` tag.
  It first runs `go test -count=1 ./...`, `go vet ./...` and `govulncheck ./...`,
  then GoReleaser (`.goreleaser.yaml`, pinned version) building
  linux/darwin/windows on amd64/arm64, archives, `checksums.txt`, one SBOM per
  archive and a keyless cosign bundle for `checksums.txt`. Release builds stamp
  the tag into the binary.
- Docker workflow: `.github/workflows/docker.yml` runs on `v*` tags (a manual
  run only tests the build). It builds and pushes `ghcr.io/furtsy/musechat` and
  signs the image with keyless cosign.
- Tagged prereleases (for example `vX.Y.Z-rc.1`) publish as GitHub
  pre-releases, never as "latest".
- Package-manager templates under `packaging/` are ready but unpublished; see
  [`packaging/README.md`](../packaging/README.md).

## Release flow

1. Confirm the tree is clean and gates pass locally:
   `go test -shuffle=on ./...`, `go vet ./...`, `gofmt -l .`.
2. Confirm `stampVersion` in `internal/cli/version.go`, `CHANGELOG.md` (move
   `[Unreleased]` entries under the new version with today's date) and example
   pinned versions in `scripts/install.*` and docs.
3. Tag and push:

   ```sh
   git tag -a vX.Y.Z -m "musechat vX.Y.Z"
   git push origin vX.Y.Z
   ```

4. Watch the `release` and `docker` workflows finish: tests, `govulncheck`, then
   GoReleaser with cosign and SBOM generation; Docker build, push and image
   signing.

## Post-release verification

- `gh release view vX.Y.Z` lists linux/darwin/windows archives, `checksums.txt`,
  `*.sbom.json` per archive and `checksums.txt.sigstore.json`; confirm it is
  marked latest (not prerelease) and read the generated notes.
- Download `checksums.txt` and its bundle, then verify:

  ```bash
  cosign verify-blob \
    --bundle checksums.txt.sigstore.json \
    --certificate-identity-regexp 'https://github.com/Furtsy/musechat/.github/workflows/release.yml@refs/tags/v' \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    checksums.txt
  sha256sum --check checksums.txt
  ```

- Check the GHCR image has the `vX.Y.Z` tag and `latest` (`docker pull
  ghcr.io/furtsy/musechat:vX.Y.Z`), and its package visibility/signature in
  GitHub package settings. Release-asset downloads and the image pull must work
  without authentication.

## Repository setup and pre-release checklist

Run through this when setting up the repository, and re-check it for releases
that change packaging:

- [ ] `main` is green in CI on the exact commit being released: tests on Linux,
      macOS and Windows, minimum Go, tidy, lint, secrets, release-check,
      govulncheck and the Docker image.
- [ ] Verify the latest release and every asset download work without
      authentication from a logged-out browser / `curl`.
- [ ] Set the GHCR package visibility to public and confirm anonymous
      `docker pull ghcr.io/furtsy/musechat:latest` works.
- [ ] Create public `Furtsy/homebrew-tap` and `Furtsy/scoop-bucket` repositories,
      fill the templates from `packaging/` (or enable the commented `brews:` /
      `scoops:` blocks in `.goreleaser.yaml` with a `TAP_GITHUB_TOKEN` secret),
      and publish the formulas/manifests.
- [ ] Open a manifest PR to public `microsoft/winget-pkgs` from the
      `packaging/winget/` templates; its installer URLs must be reachable
      without a GitHub login.
- [ ] Enable private vulnerability reporting (Settings → Security); the
      **Report a vulnerability** button that `SECURITY.md` points to does not
      exist without it.
- [ ] Enable secret scanning, push protection and CodeQL/default code scanning
      as appropriate in repository settings.
- [ ] Set the repository description, topics, README social preview and
      homepage; confirm the README badges render publicly.
- [ ] From a clean machine (no existing `musechat`, no GitHub login), run the
      documented `install.sh`, `install.ps1` and `go install` commands and
      `musechat doctor`.
