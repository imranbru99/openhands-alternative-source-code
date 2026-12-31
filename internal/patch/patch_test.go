package patch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com"}
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return string(b)
}

// Real patches of real files with difficult names and contents.
func TestParseWhatGitWrites(t *testing.T) {
	d := t.TempDir()
	put := func(n, s string) {
		p := filepath.Join(d, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, d, "init", "-q")
	put("-rf", "one\ntwo\n")
	put("a b/c b/x.txt", "x")
	put("tausend/größe \"q\".txt", "alt\n")
	put("diff", "-- a/x\n++ b/x\ndiff --git a/q b/q\n@@ -1 +1 @@\n")
	put("gone", "bye\n")
	put("empty", "")
	put("bin", "\x00\x01")
	put("crlf", "a\r\nb\r\n")
	git(t, d, "add", "-A")
	git(t, d, "commit", "-qm", "1")
	put("-rf", "one\nTWO\nthree\n")
	put("a b/c b/x.txt", "x\ny")
	put("tausend/größe \"q\".txt", "neu\n")
	put("diff", "@@ -1 +1 @@\n+++ b/x\n--- a/y\n")
	put("bin", "\x00\x02")
	put("crlf", "a\r\nc\r\n")
	put("new/leer", "")
	put("new/tab\there", "z\n")
	if err := os.Remove(filepath.Join(d, "gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../etc/passwd", filepath.Join(d, "new/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(d, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", "-A")
	p := git(t, d, "diff", "--cached", "--no-renames", "--full-index", "--no-color", "--no-ext-diff")
	fs, err := Parse(p)
	if err != nil {
		t.Fatal(err, p)
	}
	by := map[string]File{}
	for _, f := range fs {
		by[f.Name] = f
	}
	if len(by) != 11 {
		t.Fatalf("%d files: %v", len(by), by)
	}
	if f := by["-rf"]; f.Adds != 2 || f.Dels != 1 || f.What != "changed" {
		t.Errorf("%+v", f)
	}
	if f := by["a b/c b/x.txt"]; f.Adds != 2 || f.Dels != 1 {
		t.Errorf("%+v", f)
	}
	if f := by[`tausend/größe "q".txt`]; f.Adds != 1 {
		t.Errorf("%+v", by)
	}
	if f := by["diff"]; f.Adds != 2 || f.Dels != 3 {
		t.Errorf("%+v", f)
	}
	if by["gone"].What != "removed" || by["new/leer"].What != "added" || by["new/tab\there"].Adds != 1 || !by["bin"].Binary || by["empty"].Mode != "100755" || !by["new/link"].Link() {
		t.Errorf("%+v", by)
	}
	g := form(fs)
	if g.Level != "stop" || !strings.Contains(g.Detail, "leads out") || !strings.Contains(g.Detail, "binary") || !strings.Contains(g.Detail, "executed") {
		t.Errorf("%+v", g)
	}
}

func TestBrokenPatches(t *testing.T) {
	good := "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n"
	if fs, err := Parse(good); err != nil || len(fs) != 1 {
		t.Fatal(err)
	}
	for _, s := range []string{"hello", good[:len(good)-4], good + good, "diff --git a/x b/y\n", strings.Replace(good, "-b", "*b", 1), "diff --git a/ b/\n", good + "junk\n", `diff --git "a/\9" "b/\9"` + "\n"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n\\ No newline at end of file\n")
	f.Add("diff --git \"a/\\303\\266\" \"b/\\303\\266\"\nnew file mode 120000\n")
	f.Fuzz(func(_ *testing.T, s string) {
		fs, err := Parse(s)
		if err == nil {
			Check(fs, Rules{Protected: []string{"a/**/b", "*.x"}, MaxFiles: 3, MaxLines: 9}, nil, nil)
		}
		Mask(s)
		Output(s)
	})
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		p, n string
		want bool
	}{{"docs/", "docs/a/b.md", true}, {"docs/", "docs", false}, {"docs/", "olddocs/a", false}, {"*.sql", "db/001.SQL", true}, {"a/*/b.go", "a/x/b.go", true}, {"a/*/b.go", "a/x/y/b.go", false}, {"**/test/**", "x/y/test/z", true}, {"**/test/**", "test/z", true}, {"/go.mod", "sub/go.mod", false}, {"/go.mod", "go.mod", true}, {"go.mod", "sub/go.mod", true}, {`/a\*.x`, "ab.x", false}, {"Makefile", "makefile", true}, {"src/[", "src/a", false}, {"", "x", false}, {"İ/", "İ/x", true}} {
		if Match(c.p, c.n) != c.want {
			t.Errorf("%q %q", c.p, c.n)
		}
	}
}

func TestSecrets(t *testing.T) {
	for _, s := range []string{"key = AKIA" + "ABCDEFGHIJKLMNOP", "ghp_" + strings.Repeat("a1", 18), `password: "hunter2hunter2"`, "-----BEGIN RSA PRIVATE KEY-----", "postgres://app:s3cr3tpw@db/x", `"api_key" => 'abcdef123456'`, "sk_live_" + strings.Repeat("z9", 12)} {
		if Secret(s) == "" || strings.Contains(Mask(s), "hunter2") || Mask(s) == s {
			t.Errorf("missed %q -> %q", s, Mask(s))
		}
	}
	for _, s := range []string{`password: "example-password"`, "password := os.Getenv(\"X\")", "https://example.com/a", "token := next()", `secret = "${SECRET_VALUE}"`} {
		if k := Secret(s); k != "" {
			t.Errorf("%q is taken for %s", s, k)
		}
	}
	if !Private("a/.ENV") || !Private("x/.env.local") || Private(".env.example") || !Private("server.PEM") || Private("keyboard.go") {
		t.Error("private files")
	}
}

func TestOutside(t *testing.T) {
	for _, s := range []string{"../x", "a/../../x", "/etc/x", ".git/config", "a/.GIT/hooks/x", ".git./config", "git~1/config", `a\b`, "C:x", "a//b", ""} {
		if !Outside(s) {
			t.Errorf("%q", s)
		}
	}
	for _, s := range []string{"-rf", "a/..b", ".gitignore", "a/b c", "github/x"} {
		if Outside(s) {
			t.Errorf("%q", s)
		}
	}
}

func TestGateForTests(t *testing.T) {
	r := func(exit int, failed ...string) []Result {
		return []Result{{Name: "tests", Exit: exit, Failed: failed}}
	}
	for _, c := range []struct {
		name          string
		before, after []Result
		need          bool
		want          string
	}{
		{"proof", r(1, "TestA"), r(0), true, "pass"}, {"no names", r(1), r(0), true, "pass"}, {"no proof", r(0), r(0), true, "stop"}, {"no proof allowed", r(0), r(0), false, "ask"},
		{"still failing", r(1, "TestA"), r(1, "TestA"), true, "stop"}, {"old one left", r(1, "TestA", "Old"), r(1, "Old"), true, "ask"}, {"new failure", r(1, "TestA"), r(1, "TestB"), true, "stop"}, {"broken", r(0), r(2), false, "stop"},
		{"stopped by a limit", r(1), r(-1), false, "stop"}, {"nothing ran", nil, nil, true, "stop"}, {"nothing ran, allowed", nil, nil, false, "ask"},
	} {
		if g := tests(Rules{NeedTest: c.need}, c.before, c.after); g.Level != c.want {
			t.Errorf("%s: %+v", c.name, g)
		}
	}
}

func TestClean(t *testing.T) {
	if s := Clean("a\x1b[31m\u202e b\r\n c\x00", 100); s != "a[31m b c" {
		t.Errorf("%q", s)
	}
	if s := Output("\x1b[31mred\x1b[0m\x1b]0;title\x07 ok\r\nnext\x08"); s != "red ok\nnext" {
		t.Errorf("%q", s)
	}
	if s := Clean(strings.Repeat("İ", 50), 10); s != strings.Repeat("İ", 10) {
		t.Errorf("%q", s)
	}
}
