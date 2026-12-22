package agent

import (
	"strings"
	"testing"
)

func TestIsSecretPath(t *testing.T) {
	secret := []string{".env", ".env.local", "app/.env.production", "ENV/.ENV", "server.pem", "a/tls.key", "id_rsa", "id_rsa.pub", "keys/id_ed25519",
		"cert.p12", "cert.pfx", "aws-credentials.json", "credentials", ".npmrc", "web/.netrc", ".pypirc", ".git-credentials",
		"home/.ssh/config", ".aws/config", "x/.kube/config", ".git/config", "sub/.git/config", "terraform.tfstate", "prod.tfvars", `dir\.env`}
	for _, p := range secret {
		if !IsSecretPath(p) {
			t.Errorf("IsSecretPath(%q) = false", p)
		}
	}
	plain := []string{"main.go", "README.md", "environment.go", "keyboard.go", "internal/agent/secrets.go", "monkey.txt", ".gitignore", "docs/ssh.md"}
	for _, p := range plain {
		if IsSecretPath(p) {
			t.Errorf("IsSecretPath(%q) = true", p)
		}
	}
}

func TestRedact(t *testing.T) {
	hex := strings.Repeat("ab12", 10)
	b64 := "dGhpcyBpcyBhIHNlY3JldCB2YWx1ZSB0aGF0IGlzIGxvbmc9AbCdEf1234"
	secrets := []string{
		"sk-" + "abcdefghijklmnopqrstuvwxyz123456",
		"sk-ant-" + "api03-abcdefghijklmnopqrstuvwxyz",
		"ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789",
		"github_pat_" + "11ABCDEFG0abcdefghijkl_mnopqrstuvwxyz",
		"AKIA" + "IOSFODNN7EXAMPLE",
		"ASIA" + "IOSFODNN7EXAMPLE",
		"xoxb-" + "1234567890-abcdefghij",
		"AIzaSy" + "A-1234567890abcdefghijklmnopqrstuv",
		"eyJhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0." + "abcdefghijk",
		hex, b64,
		"-----BEGIN RSA " + "PRIVATE KEY-----\nMIIEow\n-----END RSA " + "PRIVATE KEY-----",
	}
	for _, s := range secrets {
		for _, wrap := range []string{"%s", "key = %s", `api_key: "%s"`, "export DB_PASSWORD=%s", "Authorization: Bearer %s"} {
			in := strings.Replace(wrap, "%s", s, 1)
			if wrap == "%s" && (s == hex || s == b64) {
				continue // bare long strings are only masked inside assignments
			}
			out := Redact(in)
			if strings.Contains(out, s) || strings.Contains(out, s[:min(len(s), 24)]) {
				t.Errorf("Redact(%q) leaked: %q", in, out)
			}
			if !strings.Contains(out, redactionMarker) {
				t.Errorf("Redact(%q) = %q has no marker", in, out)
			}
		}
	}
}

func TestRedactLeavesCodeAlone(t *testing.T) {
	plain := []string{
		"func main() { fmt.Println(\"hello\") }",
		`path = "internal/agent/very/deep/directory/structure/file.go"`,
		"name := someVeryLongIdentifierNameThatKeepsGoingAndGoing",
		"const maxTokens = 4096",
		"password: ",
		"see https://example.com/docs/getting-started/installation-guide",
	}
	for _, s := range plain {
		if got := Redact(s); got != s {
			t.Errorf("Redact(%q) = %q, want it unchanged", s, got)
		}
	}
}
