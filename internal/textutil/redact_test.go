package textutil

import (
	"strings"
	"testing"
)

func TestRedactMasksSecrets(t *testing.T) {
	secrets := []string{
		"hunter2secret", "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789", "sk-" + "abcdefghijklmnopqrstuv",
		"AKIA" + "IOSFODNN7EXAMPLE", "abc123tokenvalue", "eyJhbGciOiJIUzI1." + "eyJzdWIiOiIxMjM0." + "SflKxwRJSMeKKF2QT4",
	}
	inputs := []string{
		"export PASSWORD=hunter2secret",
		"curl -H 'Authorization: Bearer ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789' x",
		"OPENAI_API_KEY=sk-" + "abcdefghijklmnopqrstuv",
		"aws --access-key AKIA" + "IOSFODNN7EXAMPLE",
		"tool --token abc123tokenvalue --verbose",
		"jwt eyJhbGciOiJIUzI1." + "eyJzdWIiOiIxMjM0." + "SflKxwRJSMeKKF2QT4 end",
		`{"password": "hunter2secret"}`,
		"-----BEGIN RSA " + "PRIVATE KEY-----\nMIIabc\n-----END RSA " + "PRIVATE KEY-----",
	}
	for _, in := range inputs {
		out := Redact(in)
		if !strings.Contains(out, Redacted) {
			t.Errorf("nothing redacted in %q -> %q", in, out)
		}
		for _, s := range append(secrets, "MIIabc") {
			if strings.Contains(out, s) {
				t.Errorf("%q leaked %q: %q", in, s, out)
			}
		}
	}
}

func TestRedactKeepsOrdinaryText(t *testing.T) {
	for _, in := range []string{"git push origin main", "ls -la /tmp", "error: token expired for user bob", "npm ERR! code E404"} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

func TestRedactTable(t *testing.T) {
	const pgp = "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----\nlQdGBF\n-----END PGP " + "PRIVATE KEY BLOCK-----"
	// Build the Hugging Face fixture at run time: a literal token here trips
	// GitHub push protection, and the redactor only needs the shape.
	hfSecret := strings.Repeat("a", 34)
	hfToken := "hf_" + hfSecret
	cases := []struct {
		name, in string
		leaks    []string
		want     string // exact output when set
	}{
		{name: "colon-equals", in: "password:=hunter2x", leaks: []string{"hunter2x"}},
		{name: "double equals", in: `if password == "hunter2x" {`, leaks: []string{"hunter2x"}},
		{name: "colon json", in: `{"token":"abc123tokenvalue"}`, leaks: []string{"abc123tokenvalue"}},
		{name: "colon-equals quoted", in: `secret:="top secret value"`, leaks: []string{"top secret", "value"}},
		{name: "url userinfo", in: "git clone https://alice:s3cretpw@example.com/repo.git", leaks: []string{"s3cretpw"}, want: "git clone https://alice:" + Redacted + "@example.com/repo.git"},
		{name: "database url", in: "DATABASE_URL=postgres://app:p4ssw0rd@db.internal:5432/app", leaks: []string{"p4ssw0rd"}},
		{name: "empty user url", in: "redis://:r3disPw@cache:6379", leaks: []string{"r3disPw"}},
		{name: "pgp block", in: "x\n" + pgp + "\ny", leaks: []string{"lQdGBF"}, want: "x\n" + Redacted + "\ny"},
		{name: "pgp unterminated", in: "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----\nlQdGBF", leaks: []string{"lQdGBF"}},
		{name: "lost begin", in: "MIIEvQIBADANBg\nkqhkiG9w0BAQEF\n-----END PRIVATE KEY-----\nafter", leaks: []string{"MIIEvQ", "kqhkiG"}, want: Redacted + "\nafter"},
		{name: "lost begin pgp", in: "lQdGBF\n-----END PGP PRIVATE KEY BLOCK-----", leaks: []string{"lQdGBF"}},
		{name: "multi word password", in: "password: correct horse battery\nuser: bob", leaks: []string{"correct", "horse", "battery"}, want: "password: " + Redacted + "\nuser: bob"},
		{name: "mysql -p", in: "mysql -u root -pSuperSecret1 mydb", leaks: []string{"SuperSecret1"}, want: "mysql -u root -p" + Redacted + " mydb"},
		{name: "curl -u", in: "curl -u admin:hunter2x https://example.com", leaks: []string{"hunter2x"}, want: "curl -u admin:" + Redacted + " https://example.com"},
		{name: "curl --user=", in: "curl --user=admin:hunter2x https://example.com", leaks: []string{"hunter2x"}},
		{name: "stripe live", in: "key sk_live_" + "abcdefghijklmnop1234", leaks: []string{"abcdefghijklmnop1234"}},
		{name: "stripe test", in: "STRIPE=sk_test_" + "abcdefghijklmnop1234", leaks: []string{"abcdefghijklmnop1234"}},
		{name: "stripe restricted", in: "rk_live_" + "abcdefghijklmnop1234", leaks: []string{"abcdefghijklmnop1234"}},
		{name: "gitlab", in: "glpat-" + "abcdefghij0123456789", leaks: []string{"abcdefghij0123456789"}},
		{name: "npm", in: "npm_" + "abcdefghijklmnopqrstuvwxyz0123456789", leaks: []string{"abcdefghijklmnopqrstuvwxyz0123456789"}},
		{name: "hugging face", in: hfToken, leaks: []string{hfSecret}},
		{name: "escaped quote double", in: `{"password": "ab\"cd-leaktail"}`, leaks: []string{"leaktail", "cd-"}},
		{name: "escaped quote single", in: `password='it\'s-leaktail'`, leaks: []string{"leaktail"}},
		{name: "json inside json", in: `{"cmd":"export PASSWORD=\"hunter2x\""}`, leaks: []string{"hunter2x"}},
		{name: "unterminated quote", in: `password="hunter2x`, leaks: []string{"hunter2x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			if !strings.Contains(got, Redacted) {
				t.Fatalf("nothing redacted: %q", got)
			}
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("leaked %q: %q", leak, got)
				}
			}
			if tc.want != "" && got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRedactKeepsMoreOrdinaryText(t *testing.T) {
	for _, in := range []string{
		"mysql -u root -P 3306 mydb", "curl -s https://example.com/a:b@c", "http://localhost:8080/path",
		"-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----", "password prompt: enter value", "user: bob",
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

func TestRedactMoreCredentialForms(t *testing.T) {
	const s = "Zq7hunterX2"
	for _, in := range []string{
		"Authorization: Token " + s, "curl -H 'Authorization: ApiKey " + s + "' x", `{"Authorization": "Token ` + s + `"}`,
		"Authorization: Token token=\"" + s + "\"", "curl -H 'Authorization: Token token=\"" + s + "\", nonce=\"1\"' x", `{"Authorization": "Token token=\"` + s + `\""}`,
		"Authorization: Splunk " + s, "Authorization: Digest username=\"bob\", response=\"" + s + "\"", "Proxy-Authorization: Basic " + s,
		"SECRET_KEY=" + s, "SECRET_KEY = '" + s + "'", "JWT_SECRET_KEY: " + s, "SECRET_KEY_BASE=" + s, "ENCRYPTION_KEY=" + s,
		"DB_PASS=" + s, "SMTP_PASS=" + s, "Server=x;Uid=sa;Pwd=" + s + ";", `"pwd": "` + s + `"`, "DB_PWD=" + s,
		"passphrase=" + s, "gpg --passphrase " + s, "AccountName=a;AccountKey=" + s + "==;EndpointSuffix=x",
		"credentials: bob:" + s, "AWS_CREDENTIALS=" + s,
		"Cookie: a=1; sid=" + s, "Set-Cookie: sid=" + s + "; Path=/; HttpOnly", "curl -H 'Cookie: theme=dark; sid=" + s + "' x", `{"Cookie":"a=1; sid=` + s + `"}`,
		"https://hooks.slack.com/" + "services/T000/B000/" + s,
		"git clone https://" + s + "@example.com/r.git", "https://" + s + ":x-oauth-basic@example.com/r.git",
		"sshpass -p " + s + " ssh -p 22 host", "sshpass -p" + s + " ssh host", "sshpass -p 'a " + s + "' ssh host",
	} {
		if got := Redact(in); strings.Contains(got, s) || !strings.Contains(got, Redacted) {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

func TestRedactKeepsOrdinaryCode(t *testing.T) {
	for _, in := range []string{
		"PWD=/home/bob/src", "OLDPWD=/tmp", `PWD=C:\Users\bob`, "pwd := os.Getwd()", "pwd = os.getcwd()", "cd $PWD && pwd", `PWD="$HOME/x"`, "PWD=~/src",
		"fetch(url, { credentials: 'include' })", `credentials: "same-origin",`, "credentials: omit", "credentials = load_credentials(path)", "credentials: {", "Client(credentials=creds, x=1)", "credentials: Credentials", "pwd: string", "credentials = [",
		"GOOGLE_APPLICATION_CREDENTIALS=/etc/key.json",
		"cookie: string", "cookie: { secure: true }", "const cookie = parse(header)", "for _, cookie := range cookies {",
		"bypass=true", "first_pass: 3", "compass: north", "secretKeyRef:", "primary_key: id", "public_key = x",
		"git clone ssh://git@github.com/a/b.git", "git clone https://git@github.com/a/b.git", "https://medium.com/@someusername", "https://example.com?q=someone@example.org", "https://${GH_TOKEN}@github.com/a",
		"https://hooks.slack.com/", "sshpass -e ssh -p 22 host", "ssh -p 22 host",
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}
