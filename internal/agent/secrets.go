package agent

import (
	"path"
	"regexp"
	"strings"

	"github.com/Furtsy/musechat/internal/textutil"
)

// redactionMarker replaces anything that looks like a credential. Writes that
// contain it are refused so a redacted view is never written back to disk.
const redactionMarker = "[REDACTED]"

// secretNames are lower-case globs for the base name of a credential file, and
// secretDirs the directories that hold them. IsSecretPath and the pathspecs of
// an allowlisted git diff both use them.
var (
	secretNames = []string{
		".env*", "*.env", "*credential*", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
		"*.pem", "*.key", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.ppk", "*.kdbx",
		"*.tfstate", "*.tfstate.backup", "*.tfvars", "*.tfvars.json",
		".npmrc", ".netrc", ".pypirc", ".htpasswd", ".git-credentials", "secrets.json", "secrets.yml", "secrets.yaml", "secrets.toml",
		".pgpass", ".my.cnf", ".s3cfg", ".boto", ".yarnrc.yml", "wp-config.php", "appsettings*.json",
	}
	secretDirs = []string{".ssh/", ".aws/", ".gnupg/", ".kube/", ".docker/"}
)

// IsSecretPath reports whether a slash-separated relative path names a file
// that usually holds credentials. Its contents are never sent without an
// explicit per-file approval.
func IsSecretPath(rel string) bool {
	lower := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
	base := path.Base(lower)
	for _, glob := range secretNames {
		if ok, _ := path.Match(glob, base); ok {
			return true
		}
	}
	if strings.HasPrefix(base, "config") && (inGitSubdir(lower, ".git/modules/") || inGitSubdir(lower, ".git/worktrees/")) {
		return true
	}
	for _, dir := range secretDirs {
		if strings.HasPrefix(lower, dir) || strings.Contains(lower, "/"+dir) {
			return true
		}
	}
	return lower == ".git/config" || strings.HasSuffix(lower, "/.git/config")
}

var redactions = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), redactionMarker},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), redactionMarker},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), redactionMarker},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), redactionMarker},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), redactionMarker},
	{regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`), redactionMarker},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), redactionMarker},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), redactionMarker},
	{regexp.MustCompile(`(?i)(\b[\w.-]*(?:token|secret|passw(?:or)?d|pwd|api[_-]?key|auth|credential|private[_-]?key)[\w.-]*["']?\s*[:=]\s*["']?)[^\s"'<>,;]{8,}`), "${1}" + redactionMarker},
}

var hexRe = regexp.MustCompile(`^[A-Fa-f0-9]{32,}$`)

var longValueRe = regexp.MustCompile(`(\b\w+["']?\s*[:=]\s*["']?)([A-Za-z0-9+/]{32,}={0,2})`)

// Redact masks obvious credentials in text that is about to leave the machine.
func Redact(s string) string {
	s = textutil.Redact(s)
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return longValueRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := longValueRe.FindStringSubmatch(m)
		if looksLikeSecret(sub[2]) {
			return sub[1] + redactionMarker
		}
		return m
	})
}

// looksLikeSecret accepts long hex strings and mixed-case base64 with digits;
// plain words and paths of the same length stay readable.
func looksLikeSecret(v string) bool {
	if hexRe.MatchString(v) {
		return true
	}
	return len(v) >= 40 && strings.Count(v, "/") <= 2 &&
		strings.ContainsAny(v, "0123456789") && strings.ContainsAny(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") && strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyz")
}

// inGitSubdir reports whether lower lies below the given .git subdirectory of
// the root or of any nested directory.
func inGitSubdir(lower, dir string) bool {
	return strings.HasPrefix(lower, dir) || strings.Contains(lower, "/"+dir)
}
