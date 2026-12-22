# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.2.1] - 2026-12-22

Initial release.

- Full-screen TUI and line-mode chat with history, search and chat management.
- `ask`, `commit` and `fix` for scripts and pipes.
- Loopback gateway compatible with the OpenAI and Anthropic APIs.
- MCP server (stdio and HTTP), bundled agent skill and Go SDK.
- Experimental coding agent with diff previews, approval prompts, secret-file
  gating and an optional audit log. It runs git without asking only in a checkout
  whose own config names no program to run, and keeps files it treats as secrets
  out of `git diff`.
- `commit` and `fix` redact common credential forms.
- State files use `0600` files and `0700` directories on POSIX, with
  cross-process locks for session, recent-chat and input-history writes.
- Terminal output is sanitized, and polling stops on HTTP 429.
