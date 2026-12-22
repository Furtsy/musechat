# Installing musechat

You need a [Muse](https://muse.ai) account. Prebuilt binaries need no Go
toolchain.

## Requirements

- **POSIX install script:** `sh`, `curl` (or `wget`), `tar`, `awk`, `mktemp`
  and either `sha256sum` or `shasum`. No `sudo` is used.
- **PowerShell install script:** Windows PowerShell 5+ (or PowerShell 7+) with
  `Invoke-WebRequest` (`irm`), `Expand-Archive` and `Get-FileHash`.
- **From source:** Go 1.26+ (`go install` fetches the 1.27.5 release toolchain
  automatically with the default `GOTOOLCHAIN=auto`).
- **Container:** Docker.
- **Runtime:** any terminal; no browser, Python or Node is required.

## Install script

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.sh | sh
```

Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.ps1 | iex
```

Both scripts download the latest release archive for your OS and architecture
and check it against `checksums.txt`. They do not edit your `PATH`; if the
install directory is not already on it, the script prints the line to add. Read
[`scripts/install.sh`](../scripts/install.sh) or
[`scripts/install.ps1`](../scripts/install.ps1) before piping them into a shell;
each is short, uses only the tools listed above and lives in this repository.

Pin a release instead of `latest` with `VERSION` (POSIX) or `-Version` /
`$env:VERSION` (PowerShell), for example `VERSION=v0.2.1`:

```bash
curl -fsSL https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.sh | VERSION=v0.2.1 sh
```

```powershell
$env:VERSION='v0.2.1'; irm https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.ps1 | iex
```

## Manual download

Open **Releases** and download the archive for your OS and architecture:
`musechat_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows). Each archive
contains the binary plus `LICENSE`, `THIRD_PARTY_NOTICES.md`, `README.md`,
`CHANGELOG.md` and `LICENSES/nikships-muse-cli.txt`. `checksums.txt` lists every
archive's SHA-256 sum.

```bash
sha256sum --check checksums.txt
```

If the release includes `checksums.txt.sigstore.json`, verify the checksum file
itself with keyless cosign (no shared public key):

```bash
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/Furtsy/musechat/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

The release also carries one `*.sbom.json` per archive. GitHub's automatic
`Source code (zip)` and `Source code (tar.gz)` entries are repository snapshots,
not the compiled Windows binary.

## go install

With Go 1.26 or newer (with the default `GOTOOLCHAIN=auto`, Go fetches the 1.27.5 toolchain used for releases):

```bash
go install github.com/Furtsy/musechat/cmd/musechat@latest
```

The binary lands in `$(go env GOPATH)/bin`; make sure that directory is on your
`PATH`.

## Container

```bash
docker pull ghcr.io/furtsy/musechat:latest
docker run --rm -i -v musechat-state:/state ghcr.io/furtsy/musechat:latest doctor
```

The default command is `mcp`, so `doctor` above replaces it; mount `/state` so
the sign-in survives restarts. Pass other commands after the image name, for
example `mcp` or `doctor --online`. Images are built from version tags only.

## First run

```bash
musechat config init     # writes ~/.muse-cli/config.toml (optional)
musechat login --browser # or: musechat login
musechat doctor
musechat chat
```

For the local API, keep it on loopback and set a key without putting it in the
process list:

```bash
export MUSE_API_KEY="$(openssl rand -hex 24)"
musechat serve --addr 127.0.0.1:11435
```

## Package managers

Homebrew, Scoop and winget need separate public tap, bucket or manifest
repositories. Templates are prepared under `packaging/` but are not published
yet. See [`packaging/README.md`](../packaging/README.md).
