// Package skill embeds the agent skill shipped with musechat.
package skill

import _ "embed"

// Content is the bundled SKILL.md installed by `musechat skill install`.
//
//go:embed SKILL.md
var Content []byte
