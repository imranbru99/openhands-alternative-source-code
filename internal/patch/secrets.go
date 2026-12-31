package patch

import (
	"path"
	"regexp"
	"strings"
)

type kind struct {
	name string
	re   *regexp.Regexp
}

var secretForms = []kind{
	{"a private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----(?:[\s\S]*?-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----)?`)},
	{"an access key of a cloud service", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"a token of a Git host", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|glpat-[A-Za-z0-9_-]{18,})`)},
	{"a key of a service", regexp.MustCompile(`\b(?:sk|rk|pk|sw)[_-](?:live[_-]|test[_-]|proj[_-])?[A-Za-z0-9]{20,}\b`)},
	{"a chat token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{"a signed token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"a password in an address", regexp.MustCompile(`\b[a-z][a-z0-9+.-]{1,20}://[^\s/:@"'<>]{1,80}:[^\s/@"'<>]{3,}@`)},
	{"a password", regexp.MustCompile(`(?i)\b[a-z0-9_.-]{0,40}(?:password|passwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)["']?\s*(?::=|=>|[:=])\s*["'][^"'\s$<>{}()]{8,}["']`)},
}

var sample = regexp.MustCompile(`(?i)example|sample|changeme|change-me|placeholder|your[-_]|xxxx|\*\*\*|dummy|test-only`)

// Secret names what looks like a secret in a line, or returns nothing.
func Secret(line string) string {
	for _, k := range secretForms {
		if m := k.re.FindString(line); m != "" && (k.name != "a password" || !sample.MatchString(m)) {
			return k.name
		}
	}
	return ""
}

// Mask replaces everything that looks like a secret.
func Mask(s string) string {
	for _, k := range secretForms {
		s = k.re.ReplaceAllString(s, "[hidden: "+k.name+"]")
	}
	return s
}

// Private reports files that usually hold secrets. They are never read for a model and never accepted in a change.
func Private(name string) bool {
	b := strings.ToLower(path.Base(name))
	switch b {
	case ".env", ".netrc", ".npmrc", ".pypirc", ".git-credentials", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials.json", "secret.key", ".htpasswd":
		return true
	}
	if strings.HasPrefix(b, ".env.") {
		return !strings.HasSuffix(b, ".example") && !strings.HasSuffix(b, ".sample") && !strings.HasSuffix(b, ".template")
	}
	for _, e := range []string{".pem", ".p12", ".pfx", ".key", ".keystore", ".jks", ".kdbx"} {
		if strings.HasSuffix(b, e) {
			return true
		}
	}
	return false
}
