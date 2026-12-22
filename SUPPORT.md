# Support

musechat is an unofficial, pre-1.0 client maintained on a best-effort basis.
There is no SLA and no guaranteed response time.

- **Usage questions and ideas:** start a [discussion](https://github.com/Furtsy/musechat/discussions).
- **Bug reports:** open an issue with the bug report template.
- **Feature requests:** open an issue with the feature request template. Scope
  stays small; not every request will be accepted.
- **Protocol or login break:** use the protocol template and include the output of
  `musechat doctor --json`. Remove cookies, tokens, local paths and personal data first.
- **Security issues:** follow [SECURITY.md](SECURITY.md). Do not open a public
  issue for a vulnerability.
- **`serve` and `agent`:** experimental. Pin a release if you need stability.

The tool talks to an undocumented Muse endpoint. A change on the server side can
break login or chat without a release on this side; `musechat doctor` is the
first diagnostic step.
