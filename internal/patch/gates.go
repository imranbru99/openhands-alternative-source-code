package patch

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Result is one check that a worker has run.
type Result struct {
	Name   string   `json:"name"`
	Exit   int      `json:"exit"` // -1 when it was stopped by a limit
	Failed []string `json:"failed,omitempty"`
	Millis int64    `json:"ms"`
	Tail   string   `json:"tail,omitempty"`
}

// Rules of a repository.
type Rules struct {
	Protected, Tests   []string // patterns
	Near               []string // patterns of the area and names that the issue mentions
	MaxFiles, MaxLines int
	NeedTest           bool
}

// Gate is the outcome of one rule. Level is "pass", "ask" when a person has to confirm it, or "stop".
type Gate struct {
	Key    string   `json:"key"`
	Level  string   `json:"level"`
	Title  string   `json:"title"`
	Detail string   `json:"detail"`
	Files  []string `json:"files,omitempty"`
}

// Stopped reports whether a gate forbids the change.
func Stopped(gs []Gate) bool {
	return slices.ContainsFunc(gs, func(g Gate) bool { return g.Level == "stop" })
}

// IsTest reports whether a file belongs to the tests.
func (r Rules) IsTest(name string) bool {
	ps := r.Tests
	if len(ps) == 0 {
		ps = TestFiles
	}
	return MatchAny(ps, name) != ""
}

// Check runs every gate over a change.
func Check(fs []File, r Rules, before, after []Result) []Gate {
	return []Gate{tests(r, before, after), protected(fs, r), secrets(fs), size(fs, r), near(fs, r), form(fs)}
}

func tests(r Rules, before, after []Result) Gate {
	g := Gate{Key: "tests", Level: "pass", Title: "A test failed before and passes now"}
	if len(after) == 0 {
		g.Level, g.Detail = "ask", "The worker has no checks for this repository, so nothing was tested."
		if r.NeedTest {
			g.Level = "stop"
		}
		return g
	}
	was := map[string]Result{}
	for _, b := range before {
		was[b.Name] = b
	}
	proof, broken, old := []string{}, []string{}, []string{}
	for _, a := range after {
		b, known := was[a.Name]
		if a.Exit == 0 {
			if known && b.Exit != 0 {
				if len(b.Failed) > 0 {
					proof = append(proof, b.Failed...)
				} else {
					proof = append(proof, a.Name)
				}
			}
			continue
		}
		if len(a.Failed) == 0 || !known || b.Exit == 0 || len(b.Failed) == 0 {
			broken = append(broken, a.Name)
			continue
		}
		for _, f := range a.Failed {
			if slices.Contains(b.Failed, f) {
				old = append(old, f)
			} else {
				broken = append(broken, f)
			}
		}
		for _, f := range b.Failed {
			if !slices.Contains(a.Failed, f) {
				proof = append(proof, f)
			}
		}
	}
	switch {
	case len(broken) > 0:
		g.Level, g.Title, g.Detail = "stop", "Checks fail with this change", "Failing now: "+few(broken)+"."
	case len(proof) == 0:
		g.Title, g.Level = "Nothing shows that the problem is gone", "ask"
		g.Detail = "No check failed before the change and passes with it."
		if r.NeedTest {
			g.Level = "stop"
			g.Detail += " This repository asks for such a test."
		}
	case len(old) > 0:
		g.Level, g.Title = "ask", "Some checks fail with and without this change"
		g.Detail = "Fixed: " + few(proof) + ". Failing as before: " + few(old) + "."
	default:
		g.Detail = "Failed before, passes now: " + few(proof) + "."
	}
	return g
}

func few(l []string) string {
	l = slices.Clone(l)
	for i := range l {
		l[i] = Clean(l[i], 120)
	}
	if len(l) > 5 {
		return strings.Join(l[:5], ", ") + fmt.Sprintf(" and %d more", len(l)-5)
	}
	return strings.Join(l, ", ")
}

func protected(fs []File, r Rules) Gate {
	g := Gate{Key: "protected", Level: "pass", Title: "No protected file is touched"}
	for _, f := range fs {
		if MatchAny(r.Protected, f.Name) != "" {
			g.Files = append(g.Files, f.Name)
		}
	}
	if len(g.Files) > 0 {
		g.Level, g.Title, g.Detail = "stop", "Protected files are touched", "A worker may not change them here. Change them by hand, or ask a manager to take the pattern off the list."
	}
	return g
}

func secrets(fs []File) Gate {
	g := Gate{Key: "secrets", Level: "pass", Title: "No secret in the new lines"}
	found := []string{}
	for _, f := range fs {
		hit := ""
		if f.What != "removed" && Private(f.Name) {
			hit = "a file that usually holds secrets"
		}
		block := []string{}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if l.Kind == '+' {
					block = append(block, l.Text)
					if hit == "" {
						hit = Secret(l.Text)
					}
				}
			}
		}
		if hit == "" {
			hit = Secret(strings.Join(block, "\n"))
		}
		if hit != "" {
			g.Files = append(g.Files, f.Name)
			if !slices.Contains(found, hit) {
				found = append(found, hit)
			}
		}
	}
	if len(found) > 0 {
		g.Level, g.Title, g.Detail = "stop", "The change seems to contain a secret", "It looks like "+strings.Join(found, " and ")+". If it is real, replace it at its source as well, because it has left the worker."
	}
	return g
}

func size(fs []File, r Rules) Gate {
	n := 0
	for _, f := range fs {
		n += f.Adds + f.Dels
	}
	g := Gate{Key: "size", Level: "pass", Title: "Small enough to read", Detail: fmt.Sprintf("%d of %d files, %d of %d lines.", len(fs), r.MaxFiles, n, r.MaxLines)}
	if len(fs) > r.MaxFiles || n > r.MaxLines {
		g.Level, g.Title = "stop", "Larger than this repository allows"
	}
	if len(fs) == 0 {
		g.Level, g.Title, g.Detail = "stop", "Nothing was changed", "The attempt ended without a change."
	}
	return g
}

func near(fs []File, r Rules) Gate {
	g := Gate{Key: "near", Level: "pass", Title: "Only files that have to do with the issue"}
	if len(r.Near) == 0 {
		g.Level, g.Detail = "ask", "The issue names no file, and its area has no folder. Look at the list of files yourself."
		for _, f := range fs {
			g.Files = append(g.Files, f.Name)
		}
		return g
	}
	for _, f := range fs {
		if !r.IsTest(f.Name) && MatchAny(r.Near, f.Name) == "" {
			g.Files = append(g.Files, f.Name)
		}
	}
	if len(g.Files) > 0 {
		g.Level, g.Title, g.Detail = "ask", "Files outside of the area of the issue", "They may belong to the repair or not. A person has to say so."
	}
	return g
}

func form(fs []File) Gate {
	g := Gate{Key: "form", Level: "pass", Title: "Nothing unusual about the files"}
	why := []string{}
	say := func(level, w, f string) {
		if g.Level != "stop" {
			g.Level = level
		}
		if !slices.Contains(why, w) {
			why = append(why, w)
		}
		if !slices.Contains(g.Files, f) {
			g.Files = append(g.Files, f)
		}
	}
	for _, f := range fs {
		low := strings.ToLower(f.Name)
		if Outside(f.Name) {
			say("stop", "a name that leads out of the project or into Git's own files", f.Name)
		}
		if f.Module() || path.Base(low) == ".gitmodules" {
			say("stop", "a submodule", f.Name)
		}
		if f.Link() {
			for _, h := range f.Hunks {
				for _, l := range h.Lines {
					if l.Kind == '+' && (path.IsAbs(l.Text) || Outside(path.Join(path.Dir(f.Name), l.Text))) {
						say("stop", "a link that leads out of the project", f.Name)
					}
				}
			}
			say("ask", "a symbolic link", f.Name)
		}
		if f.Binary {
			say("ask", "a binary file that cannot be read here", f.Name)
		}
		if f.Mode == "100755" {
			say("ask", "a file that can be executed", f.Name)
		}
		if strings.HasPrefix(low, ".github/") || strings.HasPrefix(low, ".gitlab") || strings.HasPrefix(low, ".gitea/") || path.Base(low) == "jenkinsfile" || path.Base(low) == ".gitattributes" {
			say("ask", "settings that decide what other computers run", f.Name)
		}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if l.Kind == '+' && strings.ContainsFunc(l.Text, Turns) {
					say("ask", "invisible characters that can make code look different from what it does", f.Name)
				}
			}
		}
	}
	if len(why) > 0 {
		g.Title, g.Detail = "Something unusual about the files", "Found: "+strings.Join(why, "; ")+"."
	}
	return g
}

// Outside reports names that leave the project or reach into Git's own files.
func Outside(name string) bool {
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\\x00") || len(name) > 1 && name[1] == ':' {
		return true
	}
	for _, p := range strings.Split(name, "/") {
		q := strings.ToLower(strings.TrimRight(p, ". "))
		if p == ".." || p == "" || q == ".git" || strings.HasPrefix(q, "git~") {
			return true
		}
	}
	return false
}
