// Package patch reads the output of "git diff" and checks it against the rules of a repository.
package patch

import (
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Line is one line of a hunk. Kind is ' ', '+' or '-'.
type Line struct {
	Kind     byte
	Old, New int
	Text     string
}

// Hunk is a continuous piece of a change.
type Hunk struct {
	Head  string
	Lines []Line
}

// File is one changed file.
type File struct {
	Name       string
	What       string // added, removed, changed
	Mode       string // the new mode when it was set or changed
	Binary     bool
	Adds, Dels int
	Hunks      []Hunk
}

// Link reports whether the file is a symbolic link, Module whether it points to another repository.
func (f File) Link() bool   { return f.Mode == "120000" }
func (f File) Module() bool { return f.Mode == "160000" }

var (
	errForm  = errors.New("this is not a complete git patch")
	hunkForm = regexp.MustCompile(`^@@ -(\d{1,9})(?:,(\d{1,9}))? \+(\d{1,9})(?:,(\d{1,9}))? @@`)
)

// Parse reads a patch made by "git diff --no-renames". The names come from the header line, where both halves are equal.
func Parse(s string) ([]File, error) {
	out := []File{}
	if s == "" {
		return out, nil
	}
	ls := strings.Split(s, "\n")
	if ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	seen := map[string]bool{}
	for i := 0; i < len(ls); {
		rest, ok := strings.CutPrefix(ls[i], "diff --git ")
		if !ok {
			return nil, errForm
		}
		name, err := header(rest)
		if err != nil || seen[name] {
			return nil, errForm
		}
		seen[name] = true
		f := File{Name: name, What: "changed"}
		for i++; i < len(ls) && !strings.HasPrefix(ls[i], "diff --git "); {
			l := ls[i]
			switch {
			case strings.HasPrefix(l, "new file mode "):
				f.What, f.Mode = "added", l[14:]
			case strings.HasPrefix(l, "deleted file mode "):
				f.What = "removed"
			case strings.HasPrefix(l, "new mode "):
				f.Mode = l[9:]
			case strings.HasPrefix(l, "index "):
				if p := strings.Fields(l); len(p) == 3 && f.Mode == "" && (p[2] == "120000" || p[2] == "160000") {
					f.Mode = p[2]
				}
			case strings.HasPrefix(l, "Binary files "), l == "GIT binary patch":
				f.Binary = true
			case strings.HasPrefix(l, "@@ "):
				h, n, err := hunk(ls[i:])
				if err != nil {
					return nil, err
				}
				for _, x := range h.Lines {
					if x.Kind == '+' {
						f.Adds++
					} else if x.Kind == '-' {
						f.Dels++
					}
				}
				f.Hunks = append(f.Hunks, h)
				i += n
				continue
			case strings.HasPrefix(l, "old mode "), strings.HasPrefix(l, "--- "), strings.HasPrefix(l, "+++ "), f.Binary:
			default:
				return nil, errForm
			}
			i++
		}
		out = append(out, f)
	}
	return out, nil
}

// header takes the name out of "a/x b/x", also when git has put it into quotation marks.
func header(s string) (string, error) {
	if len(s) < 7 || len(s)%2 == 0 {
		return "", errForm
	}
	k := len(s) / 2
	a, b := s[:k], s[k+1:]
	if s[k] != ' ' {
		return "", errForm
	}
	var err error
	if strings.HasPrefix(a, `"`) {
		if a, err = unquote(a); err != nil {
			return "", err
		}
		if b, err = unquote(b); err != nil {
			return "", err
		}
	}
	if !strings.HasPrefix(a, "a/") || !strings.HasPrefix(b, "b/") || a[2:] != b[2:] || len(a) < 3 {
		return "", errForm
	}
	return a[2:], nil
}

func unquote(s string) (string, error) {
	if len(s) < 2 || s[len(s)-1] != '"' {
		return "", errForm
	}
	s = s[1 : len(s)-1]
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i++; i >= len(s) {
			return "", errForm
		}
		if k := strings.IndexByte(`abtnvfr"\`, s[i]); k >= 0 {
			b.WriteByte("\a\b\t\n\v\f\r\"\\"[k])
			continue
		}
		if i+3 > len(s) {
			return "", errForm
		}
		n, err := strconv.ParseUint(s[i:i+3], 8, 8)
		if err != nil {
			return "", errForm
		}
		b.WriteByte(byte(n))
		i += 2
	}
	return b.String(), nil
}

func hunk(ls []string) (Hunk, int, error) {
	m := hunkForm.FindStringSubmatch(ls[0])
	if m == nil {
		return Hunk{}, 0, errForm
	}
	num := func(s string, d int) int {
		if s == "" {
			return d
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	h, old, nu, a, b, i := Hunk{Head: ls[0]}, num(m[1], 0), num(m[3], 0), num(m[2], 1), num(m[4], 1), 1
	for a > 0 || b > 0 {
		if i >= len(ls) || ls[i] == "" {
			return Hunk{}, 0, errForm
		}
		l := Line{Kind: ls[i][0], Text: ls[i][1:]}
		switch l.Kind {
		case ' ':
			l.Old, l.New = old, nu
			old, nu, a, b = old+1, nu+1, a-1, b-1
		case '-':
			l.Old = old
			old, a = old+1, a-1
		case '+':
			l.New = nu
			nu, b = nu+1, b-1
		case '\\':
			i++
			continue
		default:
			return Hunk{}, 0, errForm
		}
		if a < 0 || b < 0 {
			return Hunk{}, 0, errForm
		}
		h.Lines = append(h.Lines, l)
		i++
	}
	for i < len(ls) && strings.HasPrefix(ls[i], `\`) {
		i++
	}
	return h, i, nil
}

// Match compares a file name with a pattern: "docs/" or "docs/**" for a folder, "*.sql" for a name in any folder,
// "a/*/b.go" for a path, "/x.go" for a file in the top folder. Capitals make no difference, because on many computers they do not either.
func Match(pattern, name string) bool {
	p, top := strings.CutPrefix(strings.ToLower(strings.TrimSpace(pattern)), "/")
	n := strings.ToLower(name)
	if p == "" {
		return false
	}
	if strings.HasSuffix(p, "/") {
		p += "**"
	}
	if !strings.Contains(p, "/") && !top {
		ok, err := path.Match(p, path.Base(n))
		return err == nil && ok
	}
	return walk(strings.Split(p, "/"), strings.Split(n, "/"))
}

func walk(p, n []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			for i := 0; i <= len(n); i++ {
				if walk(p[1:], n[i:]) && (len(p) > 1 || len(n) > 0) {
					return true
				}
			}
			return false
		}
		if len(n) == 0 {
			return false
		}
		if ok, err := path.Match(p[0], n[0]); err != nil || !ok {
			return false
		}
		p, n = p[1:], n[1:]
	}
	return len(n) == 0
}

// MatchAny returns the first pattern that fits.
func MatchAny(ps []string, name string) string {
	for _, p := range ps {
		if Match(p, name) {
			return p
		}
	}
	return ""
}

// TestFiles are the patterns for tests that are used when a repository names none.
var TestFiles = []string{"*_test.go", "test_*.py", "*_test.py", "*.test.*", "*.spec.*", "*test.java", "*test.kt", "*_spec.rb", "**/test/**", "**/tests/**", "**/__tests__/**", "**/spec/**", "test.sh", "*_test.sh"}

// Clean makes text from outside harmless for one line: no control characters, no characters that turn the reading direction.
func Clean(s string, n int) string {
	return strings.TrimSpace(cut(strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return plain(r)
	}, strings.ToValidUTF8(s, "�"))), " "), n))
}

// CleanText does the same for several lines.
func CleanText(s string, n int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\r\n", "\n"), "\r", "\n")
	return strings.TrimSpace(cut(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		return plain(r)
	}, s), n))
}

func plain(r rune) rune {
	if unicode.IsControl(r) || Turns(r) {
		return -1
	}
	return r
}

// Turns reports invisible characters that change how the text around them is shown.
func Turns(r rune) bool {
	return r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 || r == 0x200E || r == 0x200F || r == 0x061C || r == 0x200B || r == 0x2060 || r == 0xFEFF || r >= 0xE0000 && r <= 0xE007F
}

func cut(s string, n int) string {
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}

var escapes = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|[@-Z\\\\^_])")

// Output makes what a program has printed readable: without colours, cursor movements and other control characters.
func Output(s string) string {
	return CleanText(escapes.ReplaceAllString(s, ""), 1<<20)
}
