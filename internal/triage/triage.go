// Package triage sorts issues by plain rules, without a language model. The rules know English words;
// file names, error messages and the words a team adds itself work in every language.
package triage

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
)

// Area is a part of a repository with its folders and the words people use for it.
type Area struct {
	Name         string
	Paths, Words []string
}

// ParseAreas reads lines such as "Checkout: src/checkout/, src/cart/ | basket, payment page".
func ParseAreas(s string) ([]Area, error) {
	out := []Area{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		name, rest, ok := strings.Cut(l, ":")
		if name = strings.TrimSpace(name); !ok || name == "" {
			return nil, fmt.Errorf("write an area as “Name: folder/ | words”, not “%s”", patch.Clean(l, 60))
		}
		paths, words, _ := strings.Cut(rest, "|")
		out = append(out, Area{Name: patch.Clean(name, 60), Paths: list(paths), Words: list(words)})
	}
	if len(out) > 40 {
		return nil, fmt.Errorf("use at most 40 areas")
	}
	return out, nil
}

func list(s string) []string {
	out := []string{}
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Word is a word of the team with an effect: "person" keeps the issue away from workers, "urgent" moves it up.
type Word struct{ Text, Effect, Note string }

// Reason is one line of the verdict.
type Reason struct {
	Good bool   `json:"good"`
	Text string `json:"text"`
}

// Verdict is what the rules say about an issue.
type Verdict struct {
	Kind    string   // bug, wish, question
	Area    string   // name of an area, or empty
	Files   []string // file names mentioned
	Size    string   // small, medium, large
	Missing []string // steps, expected, version
	Fit     bool
	Urgent  bool
	Reasons []Reason
}

var (
	fileForm = regexp.MustCompile(`(?:[A-Za-z0-9_@.+-]+/)*[A-Za-z0-9_@+-][A-Za-z0-9_@.+-]*\.(?:go|py|js|mjs|cjs|jsx|ts|tsx|vue|svelte|java|kt|rb|php|rs|c|h|cc|cpp|hpp|cs|swift|scala|ex|exs|sh|sql|html|css|scss|json|ya?ml|toml|xml|ini|md|txt|tmpl|proto)\b`)
	stepForm = regexp.MustCompile(`(?im)\b(steps?( to reproduce)?|reproduce[ds]?|to see it|when i|if i|if you|i (click|open|enter|choose|run|call|send|type|sort|select|press)(ed)?|after (i|clicking|opening|saving|sending))\b|^\s*(1[.)]|- )\s*\S+`)
	wantForm = regexp.MustCompile(`(?i)\b(expect(ed|s)?|should( not|n't)?|instead( of)?|supposed to|but (it|the|we|i|there)|must( not)?|correct(ly)? (would|is))\b`)
	versForm = regexp.MustCompile(`(?i)\b(version|release|commit|build)\b|\bv?\d+\.\d+(\.\d+)?\b|\b(chrome|firefox|safari|android|ios|windows|linux|macos|ubuntu|debian|python|node|go) ?\d`)
	errForm  = regexp.MustCompile(`(?m)^.*(?:panic:|Traceback|[A-Za-z.]*(?:Error|Exception)\b[:( ]|fatal:|FATAL|undefined reference|segmentation fault|cannot read propert).*$`)
	bugForm  = regexp.MustCompile(`(?i)\b(bug|error|crash(es|ed)?|broken|wrong|fails?|failed|failing|does ?n[o']t work|not working|incorrect|exception|panic|missing|twice|duplicate[ds]?|lost|stuck|freez(e|es)|500|404|regression|off by one|typo|misspell(ed|ing)|empty page|too (early|late|many|few))\b`)
	wishForm = regexp.MustCompile(`(?i)\b(feature|would be (nice|great|good|helpful)|please add|add (a|an|support)|support for|could (we|you) (add|have)|i('d| would) (like|love)|we need (a|an)|allow (us|me|people|users)|new (page|report|export|button))\b`)
	askForm  = regexp.MustCompile(`(?i)^\s*(how (do|can|to|does)|what (is|does)|why (is|does|do)|where|can i|is it possible|is there|do you)\b`)
	talkForm = regexp.MustCompile(`(?i)\b(discuss|opinions?|which (one|way|option)|not sure (if|whether|what)|should we|design (proposal|question)|rfc|brainstorm|what do you think)\b`)
	riskForm = regexp.MustCompile(`(?i)\b(security|vulnerab\w+|password|login|sign.?in|authenticat\w+|authoriz\w+|permission|encrypt\w+|private key|payment|refund|invoice|personal data|gdpr|delete[sd]? all|production data|migrat(e|ion)\w*)\b`)
	bigForm  = regexp.MustCompile(`(?i)\b(rewrite|redesign|re-?architect\w*|refactor (everything|all|the whole)|migrat(e|ion)\w*|replace the (whole|entire)|everywhere|all (pages|screens|modules|services)|from scratch|overhaul|multi.?language|dark mode)\b`)
)

// Judge applies the rules to an issue.
func Judge(title, body string, areas []Area, protected []string, words []Word) Verdict {
	title, body = patch.Clean(title, 300), patch.CleanText(body, 60000)
	all := title + "\n" + body
	v := Verdict{Size: "medium", Fit: true}
	yes := func(s string) { v.Reasons = append(v.Reasons, Reason{true, s}) }
	no := func(s string) { v.Reasons, v.Fit = append(v.Reasons, Reason{false, s}), false }

	trace := errForm.MatchString(all)
	switch {
	case trace || bugForm.MatchString(title):
		v.Kind = "bug"
	case askForm.MatchString(title):
		v.Kind = "question"
	case wishForm.MatchString(all):
		v.Kind = "wish"
	case stepForm.MatchString(body) && wantForm.MatchString(body):
		v.Kind = "bug"
	case bugForm.MatchString(all):
		v.Kind = "bug"
	case strings.HasSuffix(title, "?"):
		v.Kind = "question"
	default:
		v.Kind = "wish"
	}
	for _, f := range fileForm.FindAllString(all, 200) {
		f = strings.TrimPrefix(strings.TrimPrefix(f, "./"), "a/")
		if !patch.Outside(f) && !slices.Contains(v.Files, f) && len(v.Files) < 12 {
			v.Files = append(v.Files, f)
		}
	}
	v.Area = area(all, v.Files, areas)

	big := bigForm.FindString(all)
	switch {
	case big != "" || len(v.Files) > 5 || len(body) > 8000:
		v.Size = "large"
	case v.Kind == "bug" && len(v.Files) <= 2 && len(body) < 2500:
		v.Size = "small"
	}

	switch v.Kind {
	case "bug":
		if stepForm.MatchString(body) || trace {
			yes("It says how to make the problem appear")
		} else {
			v.Missing = append(v.Missing, "steps")
		}
		if wantForm.MatchString(all) || trace {
			yes("It says what should happen instead")
		} else {
			v.Missing = append(v.Missing, "expected")
		}
		if len(v.Missing) > 0 && len(v.Files) == 0 && !versForm.MatchString(all) {
			v.Missing = append(v.Missing, "version")
		}
		if len(v.Missing) >= 2 || slices.Contains(v.Missing, "steps") {
			no("Something is missing that only the reporter knows")
		}
	case "wish":
		if len([]rune(body)) < 80 {
			v.Missing = append(v.Missing, "purpose")
			no("The wish is too short to know when it is done")
		} else if wantForm.MatchString(all) {
			yes("It says what should be possible afterwards")
		}
	case "question":
		no("It is a question, and an answer is not a change of the code")
	}
	switch {
	case v.Area != "":
		yes("It belongs to the area “" + v.Area + "”")
	case len(v.Files) > 0:
		yes("It names " + v.Files[0])
	default:
		no("No file and no area could be recognised, so a worker would have to search everywhere")
	}
	if v.Size == "large" {
		if big != "" {
			no("“" + strings.ToLower(big) + "” sounds like more than one small change")
		} else {
			no("It is long or names many files, which is more than one small change")
		}
	} else if v.Size == "small" {
		yes("It looks like a small change")
	}
	if m := talkForm.FindString(all); m != "" {
		no("People have not decided yet: “" + strings.ToLower(m) + "”")
	}
	if m := riskForm.FindString(all); m != "" {
		no("“" + strings.ToLower(m) + "” asks for a person who knows the consequences")
	}
	for _, f := range v.Files {
		if p := patch.MatchAny(protected, f); p != "" {
			no("It names " + f + ", which is protected")
			break
		}
	}
	low := " " + fold(all) + " "
	for _, w := range words {
		t := strings.TrimSpace(fold(w.Text))
		if t == "" || !strings.Contains(low, " "+t+" ") {
			continue
		}
		note := "Your word “" + patch.Clean(w.Text, 60) + "”"
		if w.Note != "" {
			note += ": " + patch.Clean(w.Note, 160)
		}
		switch w.Effect {
		case "person":
			no(note)
		case "urgent":
			v.Urgent = true
		}
	}
	return v
}

func area(all string, files []string, areas []Area) string {
	best, name, low := 0, "", " "+fold(all)+" "
	for _, a := range areas {
		n := 0
		for _, f := range files {
			if patch.MatchAny(a.Paths, f) != "" {
				n += 5
			}
			if !strings.Contains(f, "/") && slices.ContainsFunc(a.Paths, func(p string) bool { return path.Base(p) == f }) {
				n += 5
			}
		}
		for _, w := range append([]string{a.Name}, a.Words...) {
			if t := strings.TrimSpace(fold(w)); t != "" {
				n += min(3, strings.Count(low, " "+t+" ")+strings.Count(low, " "+t+"s "))
			}
		}
		if n > best {
			best, name = n, a.Name
		}
	}
	return name
}

// fold makes words comparable: small letters, single spaces, no punctuation.
func fold(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	}), " ")
}

var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields("the and for with that this from are was were has have had not but you your our its when then than them they there here what which who will would can could should does did into onto out about after before again just also only very more most some any all one two get got please thanks hello issue problem bug error wrong work works working page button click open") {
		stop[w] = true
	}
}

func tokens(s string) []string {
	out := []string{}
	for _, w := range strings.Fields(fold(s)) {
		if len([]rune(w)) < 3 || stop[w] {
			continue
		}
		for _, e := range []string{"ing", "ed", "es", "s"} {
			if t, ok := strings.CutSuffix(w, e); ok && len([]rune(t)) >= 4 {
				w = t
				break
			}
		}
		out = append(out, w)
	}
	return out
}

// Paper is an issue to compare with.
type Paper struct {
	ID          int64
	Title, Body string
}

// Twin is an older issue that looks the same.
type Twin struct {
	ID      int64
	Percent int
	Shared  []string
}

// Similar finds older issues that look like this one, the most similar first. Rare words count more than common ones.
func Similar(p Paper, others []Paper, least int) []Twin {
	count := func(x Paper) map[string]float64 {
		m := map[string]float64{}
		for _, t := range tokens(patch.CleanText(x.Title, 300)) {
			m[t] += 2.5
		}
		for _, t := range tokens(patch.CleanText(x.Body, 4000)) {
			m[t]++
		}
		for t, n := range m {
			m[t] = 1 + math.Log(n)
		}
		return m
	}
	docs, in := make([]map[string]float64, len(others)), map[string]float64{}
	mine := count(p)
	for t := range mine {
		in[t]++
	}
	for i, o := range others {
		docs[i] = count(o)
		for t := range docs[i] {
			in[t]++
		}
	}
	total := float64(len(others) + 1)
	weigh := func(m map[string]float64) float64 {
		sum := 0.0
		for t := range m {
			m[t] *= 1 + math.Log(1+total/in[t])
			sum += m[t] * m[t]
		}
		return math.Sqrt(sum)
	}
	len0, sig := weigh(mine), signature(p)
	out := []Twin{}
	for i, d := range docs {
		n, dot := weigh(d), 0.0
		type hit struct {
			t string
			w float64
		}
		hits := []hit{}
		for t, w := range d {
			if x := mine[t]; x > 0 {
				dot += w * x
				hits = append(hits, hit{t, w * x})
			}
		}
		if n == 0 || len0 == 0 {
			continue
		}
		pc := int(math.Round(100 * dot / n / len0))
		tw := Twin{ID: others[i].ID}
		if s := signature(others[i]); s != "" && s == sig {
			pc = max(pc, 80)
			tw.Shared = append(tw.Shared, "the same error message")
		}
		if pc < least {
			continue
		}
		slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(cmp.Compare(b.w, a.w), cmp.Compare(a.t, b.t)) })
		for _, h := range hits[:min(4, len(hits))] {
			tw.Shared = append(tw.Shared, h.t)
		}
		tw.Percent = min(pc, 100)
		out = append(out, tw)
	}
	slices.SortFunc(out, func(a, b Twin) int { return cmp.Or(cmp.Compare(b.Percent, a.Percent), cmp.Compare(a.ID, b.ID)) })
	return out
}

var numbers = regexp.MustCompile(`0x[0-9a-fA-F]+|\d+`)

// signature is the first error message without its numbers.
func signature(p Paper) string {
	s := strings.TrimSpace(errForm.FindString(patch.CleanText(p.Title+"\n"+p.Body, 20000)))
	if len(s) < 12 {
		return ""
	}
	return fold(numbers.ReplaceAllString(s, "0"))
}

// Tidy shortens a list of patterns written one per line.
func Tidy(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = patch.Clean(l, 200); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}
