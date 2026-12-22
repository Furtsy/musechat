# Packaging (maintainer notes)

Every package manager below needs a **public** destination repository and public
download URLs. The templates are ready, but nothing here is published yet.
Release verification and the repository setup and pre-release checklist are in
[`docs/releasing.md`](../docs/releasing.md).

## Already active on every `v*` tag

- GitHub release archives for linux/darwin/windows on amd64/arm64, plus
  `checksums.txt`.
- An SBOM per archive (`*.sbom.json`) and a keyless cosign bundle for
  `checksums.txt` (`checksums.txt.sigstore.json`).
- A container image at `ghcr.io/furtsy/musechat`, signed with keyless cosign.
  If a pull asks for credentials, set the package visibility to public once in
  the GitHub package settings.

Verify a download:

```bash
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/Furtsy/musechat/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum --check checksums.txt
```

GitHub artifact attestations (`gh attestation`) are not generated for releases
yet; the checksum bundle and image signature are the verifiable artifacts.

## Homebrew

1. Create a public repo `Furtsy/homebrew-tap`.
2. Copy `homebrew/musechat.rb.template` to `Formula/musechat.rb` there and fill
   the `@PLACEHOLDERS@` from a release's `checksums.txt`.
3. Users then run `brew install Furtsy/tap/musechat`.

The commented `brews:` block in `.goreleaser.yaml` can automate the copy once
the tap exists. It needs a fine-grained token with `contents: write` on the tap
only, stored as `TAP_GITHUB_TOKEN` and passed to the GoReleaser step.

## Scoop

1. Create a public repo `Furtsy/scoop-bucket`.
2. Copy `scoop/musechat.json.template` to `bucket/musechat.json` and fill the
   placeholders, or enable the commented `scoops:` block.
3. Users then run `scoop bucket add furtsy https://github.com/Furtsy/scoop-bucket`
   and `scoop install musechat`.

## Winget

`winget/` holds the three manifests. Publishing needs a pull request to the
public `microsoft/winget-pkgs` repository, and its installer URLs must be
reachable without a GitHub login.

## Install scripts

`scripts/install.sh` and `scripts/install.ps1` download from GitHub Releases and
verify SHA-256 against `checksums.txt`. They and `go install` rely on the
repository and a published release being public.
