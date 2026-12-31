package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
)

// Action is what a model may ask for. There is nothing here that starts a command of its choice, approves or pushes.
type Action struct {
	Do     string `json:"do"`
	Path   string `json:"path"`
	From   int    `json:"from"`
	Text   string `json:"text"`
	Old    string `json:"old"`
	New    string `json:"new"`
	Name   string `json:"name"`
	Cause  string `json:"cause"`
	Change string `json:"change"`
	Look   string `json:"look"`
	Why    string `json:"why"`
}

// readAction finds the first complete JSON object with a known action. Models like to put words around it.
func readAction(s string) (Action, error) {
	for i := 0; i < len(s) && i < 50000; i++ {
		if s[i] != '{' {
			continue
		}
		var a Action
		if json.NewDecoder(strings.NewReader(s[i:])).Decode(&a) == nil && a.Do != "" {
			return a, nil
		}
	}
	return Action{}, errors.New("the answer was not one JSON object with “do”")
}

const mostFile = 400 << 10

// place checks a path of the model. The folder itself is opened in a way that links cannot lead out of it.
func place(p string) (string, error) {
	p = path.Clean(strings.TrimPrefix(strings.TrimSpace(p), "./"))
	if p == "." || patch.Outside(p) {
		return "", errors.New("this path is not inside of the project")
	}
	if patch.Private(p) {
		return "", errors.New("files that usually hold secrets are not shown and not changed")
	}
	return p, nil
}

func rootError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("there is no such file")
	case errors.Is(err, fs.ErrPermission):
		return errors.New("the file cannot be opened")
	}
	var e *fs.PathError
	if errors.As(err, &e) {
		return errors.New(e.Err.Error())
	}
	return err
}

func (t *tree) read(p string) ([]byte, error) {
	i, err := t.root.Lstat(p)
	if err != nil {
		return nil, rootError(err)
	}
	if !i.Mode().IsRegular() {
		return nil, errors.New("this is a link or a folder, not a file")
	}
	if i.Size() > mostFile {
		return nil, fmt.Errorf("the file is too large (%d KB)", i.Size()>>10)
	}
	f, err := t.root.Open(p)
	if err != nil {
		return nil, rootError(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, mostFile+1))
	if err == nil && bytes.IndexByte(b, 0) >= 0 {
		err = errors.New("this is not a text file")
	}
	return b, err
}

func (t *tree) write(p, text string) error {
	if len(text) > mostFile {
		return errors.New("the text is too large")
	}
	mode := fs.FileMode(0o644)
	if i, err := t.root.Lstat(p); err == nil {
		if !i.Mode().IsRegular() {
			return errors.New("this is a link or a folder and is not changed")
		}
		mode = i.Mode().Perm()
	}
	if d := path.Dir(p); d != "." {
		if err := t.root.MkdirAll(d, 0o755); err != nil {
			return rootError(err)
		}
	}
	return rootErr2(t.root.WriteFile(p, []byte(text), mode))
}

func rootErr2(err error) error {
	if err == nil {
		return nil
	}
	return rootError(err)
}

// walk visits the files of the project, without Git's own folder and without following links.
func (t *tree) walk(at string, fn func(p string, d fs.DirEntry) bool) error {
	if at == "" {
		at = "."
	}
	n := 0
	return rootErr2(fs.WalkDir(t.root.FS(), at, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == at {
				return err
			}
			return nil
		}
		b := path.Base(p)
		if b == ".git" || d.IsDir() && (b == "node_modules" || b == "vendor" || b == "__pycache__") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if n++; n > 50000 || !fn(p, d) {
			return fs.SkipAll
		}
		return nil
	}))
}

func (t *tree) list(at string) (string, error) {
	var b strings.Builder
	n := 0
	err := t.walk(at, func(p string, d fs.DirEntry) bool {
		if d.IsDir() || patch.Private(p) {
			return true
		}
		if n++; n > 400 {
			b.WriteString("[… more files. Name a folder.]\n")
			return false
		}
		s := ""
		if d.Type()&fs.ModeSymlink != 0 {
			s = " (a link)"
		}
		fmt.Fprintf(&b, "%s%s\n", strings.ToValidUTF8(strings.ReplaceAll(p, "\n", "?"), "?"), s)
		return true
	})
	if n == 0 && err == nil {
		return "(no files)", nil
	}
	return b.String(), err
}

func (t *tree) find(text, at string) (string, error) {
	if len(strings.TrimSpace(text)) < 2 {
		return "", errors.New("look for at least two letters")
	}
	var b strings.Builder
	n, read := 0, int64(0)
	err := t.walk(at, func(p string, d fs.DirEntry) bool {
		if !d.Type().IsRegular() || patch.Private(p) {
			return true
		}
		i, err := d.Info()
		if err != nil || i.Size() > mostFile {
			return true
		}
		if read += i.Size(); read > 100<<20 {
			b.WriteString("[… stopped after 100 MB. Name a folder.]\n")
			return false
		}
		c, err := t.read(p)
		if err != nil {
			return true
		}
		for k, l := range strings.Split(string(c), "\n") {
			if strings.Contains(l, text) {
				if n++; n > 80 {
					b.WriteString("[… more places. Look for something rarer.]\n")
					return false
				}
				fmt.Fprintf(&b, "%s:%d: %s\n", p, k+1, patch.CleanText(l, 200))
			}
		}
		return true
	})
	if n == 0 && err == nil {
		return "(not found)", nil
	}
	return b.String(), err
}

// act carries out one action on files. It returns what the model gets to read.
func (t *tree) act(a Action, protected []string) (string, error) {
	if a.Do == "list" || a.Do == "find" {
		at := ""
		if s := strings.Trim(strings.TrimSpace(a.Path), "/"); s != "" && s != "." {
			p, err := place(s)
			if err != nil {
				return "", err
			}
			at = p
		}
		if a.Do == "list" {
			return t.list(at)
		}
		return t.find(a.Text, at)
	}
	p, err := place(a.Path)
	if err != nil {
		return "", err
	}
	if a.Do != "read" {
		if m := patch.MatchAny(protected, p); m != "" {
			return "", errors.New("this file is protected and may not be changed")
		}
	}
	switch a.Do {
	case "read":
		b, err := t.read(p)
		if err != nil {
			return "", err
		}
		ls := strings.Split(patch.Mask(string(b)), "\n")
		from := max(1, a.From)
		if from > len(ls) {
			return "", fmt.Errorf("the file has %d lines", len(ls))
		}
		var o strings.Builder
		for k := from - 1; k < len(ls); k++ {
			if o.Len() > 14000 {
				fmt.Fprintf(&o, "[… goes on with line %d of %d]\n", k+1, len(ls))
				break
			}
			fmt.Fprintf(&o, "%d\t%s\n", k+1, ls[k])
		}
		return o.String(), nil
	case "write":
		if strings.Contains(a.Text, "[hidden: ") {
			return "", errors.New("a secret in this file was hidden from you; use “replace” for the other parts")
		}
		if err := t.write(p, a.Text); err != nil {
			return "", err
		}
		return "Written.", nil
	case "replace":
		b, err := t.read(p)
		if err != nil {
			return "", err
		}
		if n := strings.Count(string(b), a.Old); a.Old == "" || n != 1 {
			return "", fmt.Errorf("“old” occurs %d times, it has to occur once", n)
		}
		if err := t.write(p, strings.Replace(string(b), a.Old, a.New, 1)); err != nil {
			return "", err
		}
		return "Replaced.", nil
	case "remove":
		i, err := t.root.Lstat(p)
		if err != nil {
			return "", rootError(err)
		}
		if i.IsDir() {
			return "", errors.New("folders are not removed")
		}
		if err := t.root.Remove(p); err != nil {
			return "", rootError(err)
		}
		return "Removed.", nil
	}
	return "", errors.New("unknown action")
}
