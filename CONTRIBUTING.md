# Contributing

Small, tested changes are welcome. This is a solo-maintained, pre-1.0 project;
please open an issue before starting work on `agent`, `serve`, `browser` or the
wire protocol so the design can be agreed first. Community expectations are in
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md); the package map and trust boundaries are
in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Before you open a pull request

```sh
gofmt -l .          # must print nothing
go test -count=1 ./...
go vet ./...
go mod tidy
go mod verify
```

Run the linter with the version CI pins:

```sh
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run ./...
```

CI also runs `go test -race` on Linux and macOS and `go test -shuffle=on` on all
three operating systems. Windows has no CGO in CI, so the race detector runs on
the Unix jobs only.

Try the UI without an account:

```sh
go run ./cmd/musechat demo
go run ./cmd/musechat demo --snapshot --width 100 --height 24
```

## Commits and pull requests

- Use Conventional Commits (`feat:`, `fix:`, `docs:`, `test:`, `ci:`,
  `chore:`). The release changelog groups commits by type.
- Keep a pull request focused. Include the commands you ran and the result.
- Add a test for behavior changes. Protocol tests must stay synthetic; do not
  commit a live session, cookie or chat transcript.
- Update `CHANGELOG.md` under `[Unreleased]` when the change is user-visible.

## What belongs here

- Fixes and tests for the CLI, TUI, protocol, state, servers and agent.
- Documentation corrections, especially where the README and the code disagree.
- Small, well-scoped features that fit the existing command surface.

Out of scope: feed/goals/voice, media generation, account pools and a hosted
service. Open an issue before adding a dependency or a new top-level command.

## Clean room and secrets

- Do not copy code, schemas or keys from Meta, Muse or another client. The only
  exception is the vendored route table `internal/routes/routes.json` from
  `nikships/muse-cli` (MIT, attributed in `THIRD_PARTY_NOTICES.md`), which is
  the only third-party client code included.
- Never commit or paste `session.json`, `accounts/*.json`, cookies, tokens,
  e-mail addresses, phone numbers or chat text. Tests use synthetic data only.
- Prefer the standard library and keep dependencies minimal.
- Comment why, not what.

Report security issues as described in [SECURITY.md](SECURITY.md). Usage
questions and support expectations are in [SUPPORT.md](SUPPORT.md).
