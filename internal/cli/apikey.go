package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	// APIKeyEnv supplies the local server key without putting it in argv.
	APIKeyEnv = "MUSE_API_KEY"
	// maxAPIKeyFileBytes keeps a mistyped binary file from becoming a key.
	maxAPIKeyFileBytes = 4 << 10
	// minRecommendedAPIKeyBytes is a warning threshold, not a hard rule: a
	// short key still works, but is guessable on a shared machine.
	minRecommendedAPIKeyBytes = 16
)

// resolveAPIKey returns the local server key. Precedence: --api-key,
// MUSE_API_KEY, --api-key-file, then serve_api_key_file in config.toml. With
// none set it generates a key; generated says the caller should show it once.
func resolveAPIKey(f flags) (key string, generated bool, err error) {
	if value := strings.TrimSpace(f.value("api-key")); value != "" {
		_, _ = fmt.Fprintln(os.Stderr, "hint: --api-key is visible to other local users via ps; prefer --api-key-file or MUSE_API_KEY.")
		return value, false, nil
	}
	if value := strings.TrimSpace(os.Getenv(APIKeyEnv)); value != "" {
		return value, false, nil
	}
	path := f.value("api-key-file")
	if path == "" {
		path = f.cfg.ServeAPIKeyFile
	}
	if strings.TrimSpace(path) != "" {
		value, err := readAPIKeyFile(path)
		return value, false, err
	}
	key, err = openaiserver.NewKey()
	return key, true, err
}

// warnWeakAPIKey tells the operator that a short key is easy to guess. It
// never prints the key itself.
func warnWeakAPIKey(key string) {
	if len(key) >= minRecommendedAPIKeyBytes {
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "WARNING: the API key is shorter than %d characters; use a longer random key.\n", minRecommendedAPIKeyBytes)
}

func readAPIKeyFile(path string) (string, error) {
	resolved := state.ExpandHomeFromEnv(path)
	if resolved == "" {
		return "", usagef("cannot resolve --api-key-file %q; use an absolute path", path)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("cannot read API key file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxAPIKeyFileBytes {
		return "", fmt.Errorf("API key file %s must be a regular file of at most %d bytes", resolved, maxAPIKeyFileBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", fmt.Errorf("cannot read API key file: %w", err)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("API key file %s is empty", resolved)
	}
	if strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("API key file %s must contain one line", resolved)
	}
	return value, nil
}
