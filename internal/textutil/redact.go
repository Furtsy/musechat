package textutil

import "regexp"

// Redacted replaces a secret value.
const Redacted = "[REDACTED]"

const (
	// secretLabel names a value worth hiding: password, token, api key, ...
	secretLabel = `[a-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|apikey|(?:access|private|encryption|account)[_-]?key|secret[_-]?key(?:[_-]?base)?|passphrase|(?:db|sql|redis|smtp|mail|ftp|user|admin|root)[_-]?pass|hatch_sess|authorization)`
	// quoteOpt is an optional quote, possibly backslash-escaped (JSON in JSON).
	quoteOpt = `(?:\\?["'])?`
	// separator between a label and its value: `=`, `:`, `:=`, `==`.
	separator = `\s*(?::=|==|[=:])\s*`
	// secretValue is an escaped-quoted, quoted (with escapes, closing quote
	// optional), or bare value.
	secretValue = `\\["'][^\r\n]*?\\["']|"(?:[^"\\\r\n]|\\.)*"?|'(?:[^'\\\r\n]|\\.)*'?|[^\s"';&|]+`
)

var (
	// keyed secrets: `password=hunter2`, `--token abc`, `Authorization: Bearer x`.
	keyedSecret = regexp.MustCompile(`(?i)((?:--?)?(?:` + secretLabel + `)` + quoteOpt + separator + `|--?(?:password|passwd|passphrase|secret|token|(?:api|secret|encryption|account)-?key)\s+)(?:bearer\s+|basic\s+)?(` + secretValue + `)`)
	// `pwd` and `credentials` often label ordinary values; see softPlain.
	softSecret = regexp.MustCompile(`(?i)([a-z0-9_.-]*(?:pwd|credentials)` + quoteOpt + `[ \t]*(?::=|==|[=:])[ \t]*)(` + secretValue + `)`)
	// values of a softSecret label that are not secrets: paths, variables,
	// calls, literals and fetch() credentials modes.
	softPlain = regexp.MustCompile(`(?i)^(?:""|''|\\?["']?(?:$|[/~$.{(<\[]|[a-z]:[\\/]|[\w.]+\(|(?:include|omit|same-origin|true|false|null|none|nil|undefined|string|str)\b))`)
	// `credentials: Credentials` and `credentials=creds,` name code, not a secret.
	credentialsLabel = regexp.MustCompile(`(?i)credentials\b`)
	identifier       = regexp.MustCompile(`^[A-Za-z_][A-Za-z_.]*[,;)]*$`)
	// `Authorization: <scheme> <value>` for any scheme; the multi-part schemes
	// run to the end of the line.
	authHeader = regexp.MustCompile(`(?i)([a-z0-9_.-]*authorization` + quoteOpt + `[ \t]*:[ \t]*` + quoteOpt + `)(?:(?:digest|hawk|oauth|aws4-hmac-sha256)[ \t]+[^\r\n']+|[a-z][a-z0-9-]*[ \t]+[a-z0-9_-]+=\\?"[^\r\n']*|[a-z][a-z0-9-]*[ \t]+[^\s"';&|]+)`)
	// `Cookie: a=b; c=d` and `Set-Cookie: ...`.
	cookieHeader = regexp.MustCompile(`(?i)(\b(?:set-)?cookie` + quoteOpt + `[ \t]*:[ \t]*` + quoteOpt + `)[^\s"'=;,{}()]+=[^\r\n"']*`)
	slackWebhook = regexp.MustCompile(`(?i)(\bhttps://hooks\.slack\.com/(?:services|workflows|triggers)/)[^\s"'<>]+`)
	// https://token@host. Short names such as git@ are user names, not tokens.
	urlToken = regexp.MustCompile(`(?i)(\bhttps?://)[^\s/:@"'<>?#${}]{8,}(?::x-oauth-basic|:)?@`)
	// `sshpass -p secret ssh host`; a later `ssh -p 22` is a port.
	sshpassPassword = regexp.MustCompile(`(\bsshpass(?:[ \t]+-v)*[ \t]+-p[ \t]*)(?:` + secretValue + `)`)
	// `password: a b c`: an unquoted passphrase runs to the end of the line.
	passwordLine = regexp.MustCompile(`(?im)((?:--?)?[a-z0-9_.-]*(?:password|passwd|passphrase)` + quoteOpt + `\s*:\s*)([^\s"'][^\r\n"']*)`)
	// scheme://user:password@host: only the password is masked.
	urlUserinfo = regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://[^\s/:@"'<>]*:)[^\s/"'<>]+@`)
	// `mysql -u root -pSecret`.
	mysqlPassword = regexp.MustCompile(`(\b(?i:mysql|mysqldump|mysqladmin|mariadb)\b[^\n|;&]*?\s-p)\S+`)
	// `curl -u user:pass`, `curl --user=user:pass`.
	curlUser = regexp.MustCompile(`(\b(?i:curl)\b[^\n|;&]*?\s(?:-u|--user)(?:\s+|=)["']?[^\s:"']+:)[^\s"']+`)
	// well-known credential shapes, redacted even without a label.
	tokenShapes = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})\b`)
	// prefixed tokens: Stripe, GitLab, npm, Hugging Face.
	prefixedTokens = regexp.MustCompile(`\b(?:[sr]k_(?:live|test)_[A-Za-z0-9]{10,}|glpat-[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{30,}|hf_[A-Za-z0-9]{30,})`)
	bearerValue    = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{12,}`)
	// a whole key block; without an END line it runs to the end of the text.
	privateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----|$)`)
	// an END line left over after privateKey: its BEGIN line was cut off, so
	// everything before it is key material.
	orphanKeyEnd = regexp.MustCompile(`(?s)\A.*-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----`)
)

// Redact masks obvious secrets (labelled passwords, tokens and keys, URL
// passwords and tokens, cookie and authorization headers, bearer credentials, private keys and well-known token formats)
// before text leaves the machine. A private key block whose BEGIN line is
// missing is masked from the start of the text to its END line. It is a
// best-effort filter, not a guarantee.
func Redact(text string) string {
	text = privateKey.ReplaceAllString(text, Redacted)
	text = orphanKeyEnd.ReplaceAllString(text, Redacted)
	text = passwordLine.ReplaceAllString(text, "${1}"+Redacted)
	text = authHeader.ReplaceAllString(text, "${1}"+Redacted)
	text = cookieHeader.ReplaceAllString(text, "${1}"+Redacted)
	text = keyedSecret.ReplaceAllString(text, "${1}"+Redacted)
	text = softSecret.ReplaceAllStringFunc(text, func(match string) string {
		groups := softSecret.FindStringSubmatch(match)
		if softPlain.MatchString(groups[2]) || (credentialsLabel.MatchString(groups[1]) && identifier.MatchString(groups[2])) {
			return match
		}
		return groups[1] + Redacted
	})
	text = slackWebhook.ReplaceAllString(text, "${1}"+Redacted)
	text = urlToken.ReplaceAllString(text, "${1}"+Redacted+"@")
	text = urlUserinfo.ReplaceAllString(text, "${1}"+Redacted+"@")
	text = mysqlPassword.ReplaceAllString(text, "${1}"+Redacted)
	text = sshpassPassword.ReplaceAllString(text, "${1}"+Redacted)
	text = curlUser.ReplaceAllString(text, "${1}"+Redacted)
	text = bearerValue.ReplaceAllString(text, "${1} "+Redacted)
	text = prefixedTokens.ReplaceAllString(text, Redacted)
	return tokenShapes.ReplaceAllString(text, Redacted)
}
