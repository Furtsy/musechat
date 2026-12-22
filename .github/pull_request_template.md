## What changed

## Why

## Verification

- [ ] `gofmt -l .` is empty
- [ ] `go test ./...`
- [ ] `go vet ./...`
- [ ] `go build ./...`
- [ ] `go mod tidy` produces no changes
- [ ] `go mod verify`
- [ ] `golangci-lint run ./...`
- [ ] OS I tested on (Linux, macOS or Windows): `musechat --version` and `musechat doctor` run
- [ ] I did not add session files, cookies, tokens, account exports, real chat data or other secrets.
- [ ] Any new protocol or auth behavior is covered by synthetic tests.
- [ ] I did not copy code, descriptors, schemas, keys or artifacts from Meta/Muse or another client.

## Notes for reviewers
