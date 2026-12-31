package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

// store is the worker's own copy of a repository. Its settings are written new before every command, so nothing that
// ran in between can plant one.
type store struct {
	dir  string // the bare copy
	url  string
	most int64
	env  []string
	log  func(title string, o Outcome)
}

const ownSettings = "[core]\n\trepositoryformatversion = 0\n\tbare = true\n"

// firm are settings that win over everything a repository could bring along.
var firm = []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "core.attributesFile=" + os.DevNull, "-c", "core.excludesFile=" + os.DevNull, "-c", "core.pager=cat", "-c", "core.quotePath=true", "-c", "protocol.ext.allow=never", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false", "-c", "push.recurseSubmodules=no", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "commit.gpgSign=false", "-c", "credential.helper=", "-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false", "-c", "core.autocrlf=false", "-c", "advice.detachedHead=false"}

func openStore(c *Config, name string, r Repo) (*store, error) {
	h := sha256.Sum256([]byte(name + "\n" + r.URL))
	slug := regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(name, "-")
	s := &store{dir: filepath.Join(c.Work, "copies", strings.Trim(slug, "-")+"-"+hex.EncodeToString(h[:5])+".git"), url: r.URL, most: r.MaxMB << 20}
	home := filepath.Join(c.Work, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	s.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_LITERAL_PATHSPECS=1", "GIT_DEFAULT_HASH=sha1", "GIT_DEFAULT_REF_FORMAT=files", "GIT_ALLOW_PROTOCOL=file:https:http:ssh:git",
		"GIT_AUTHOR_NAME=" + c.Name, "GIT_AUTHOR_EMAIL=" + c.Email, "GIT_COMMITTER_NAME=" + c.Name, "GIT_COMMITTER_EMAIL=" + c.Email}
	for _, k := range c.GitEnv {
		if v, ok := os.LookupEnv(k); ok {
			s.env = append(s.env, k+"="+v)
		}
	}
	if _, err := os.Stat(filepath.Join(s.dir, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(s.dir), 0o700); err != nil {
			return nil, err
		}
		o := run(context.Background(), command{args: []string{"git", "init", "-q", "--bare", "--template=", s.dir}, dir: c.Work, env: s.env})
		if o.Exit != 0 {
			return nil, errors.New("git init: " + short(o.Out))
		}
	}
	return s, nil
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func short(s string) string { return patch.CleanText(patch.Mask(patch.Output(s)), 1500) }

func (s *store) tidy() error {
	f := filepath.Join(s.dir, "config")
	b, err := os.ReadFile(f)
	if err != nil || string(b) != ownSettings {
		t, err := os.CreateTemp(s.dir, "config-*")
		if err != nil {
			return err
		}
		_, err = t.WriteString(ownSettings)
		if err := errors.Join(err, t.Close()); err != nil {
			return err
		}
		if err := os.Rename(t.Name(), f); err != nil {
			return err
		}
	}
	for _, x := range []string{"hooks", "info/attributes", "info/grafts", "config.worktree"} {
		_ = os.RemoveAll(filepath.Join(s.dir, x))
	}
	return nil
}

type gitCall struct {
	tree  *tree
	in    string
	limit time.Duration
	most  int
	grow  string
	args  []string
}

func (s *store) call(cx context.Context, g gitCall) (Outcome, error) {
	if err := s.tidy(); err != nil {
		return Outcome{}, err
	}
	args, dir := append([]string{"git"}, firm...), s.dir
	if g.tree != nil {
		args, dir = append(args, "--git-dir="+g.tree.meta, "--work-tree="+g.tree.dir), g.tree.dir
	} else {
		args = append(args, "--git-dir="+s.dir)
	}
	if g.limit == 0 {
		g.limit = 5 * time.Minute
	}
	o := run(cx, command{args: append(args, g.args...), dir: dir, env: s.env, in: g.in, limit: g.limit, most: max(g.most, 32<<10), grow: g.grow, space: s.most, apart: true})
	if o.Exit != 0 {
		why := short(o.Err)
		if o.Why != "" {
			why = o.Why
		}
		return o, fmt.Errorf("git %s: %s", g.args[0], strings.ReplaceAll(why, s.url, "the repository"))
	}
	return o, nil
}

func (s *store) git(cx context.Context, args ...string) (string, error) {
	o, err := s.call(cx, gitCall{args: args})
	return strings.TrimSpace(o.Out), err
}

// fetch brings the newest state of a branch, without its history, tags or submodules.
func (s *store) fetch(cx context.Context, base string, attempt int64) (string, error) {
	if !wire.GoodBranch(base) {
		return "", errors.New("the name of the branch cannot be used")
	}
	if !within(s.dir, s.most/2) {
		_, _ = s.call(cx, gitCall{args: []string{"gc", "-q", "--prune=now"}, limit: 20 * time.Minute})
	}
	ref := fmt.Sprintf("refs/slipway/base-%d", attempt)
	if _, err := s.call(cx, gitCall{args: []string{"fetch", "-q", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--depth=1", "--force", "--", s.url, "+refs/heads/" + base + ":" + ref}, limit: 30 * time.Minute, grow: s.dir}); err != nil {
		return "", err
	}
	sha, err := s.git(cx, "rev-parse", "--verify", ref+"^{commit}")
	if err == nil && !wire.GoodSum(sha) {
		err = errors.New("the commit could not be read")
	}
	return sha, err
}

// tree is a folder with the files of one commit.
type tree struct {
	dir, meta string
	root      *os.Root
}

func (s *store) tree(cx context.Context, dir, commit string) (*tree, error) {
	if _, err := s.call(cx, gitCall{args: []string{"worktree", "add", "-q", "--detach", "--force", dir, commit}, limit: 20 * time.Minute, grow: dir}); err != nil {
		return nil, err
	}
	// read before any foreign code has run in the folder
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return nil, err
	}
	meta := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir: "))
	own, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(meta); err != nil || !strings.HasPrefix(real, filepath.Join(own, "worktrees")+string(filepath.Separator)) {
		return nil, errors.New("the folder of the attempt could not be set up")
	}
	r, err := os.OpenRoot(dir)
	return &tree{dir: dir, meta: meta, root: r}, err
}

var errSame = errors.New("nothing was changed")

// commit writes the content of the folder as one commit on top of the base, whatever happened in the folder before.
func (s *store) commit(cx context.Context, t *tree, base, branch, message string) (string, error) {
	if _, err := s.call(cx, gitCall{tree: t, args: []string{"read-tree", base}}); err != nil {
		return "", err
	}
	if _, err := s.call(cx, gitCall{tree: t, args: []string{"add", "-A", "--", "."}, grow: s.dir}); err != nil {
		return "", err
	}
	o, err := s.call(cx, gitCall{tree: t, args: []string{"write-tree"}})
	if err != nil {
		return "", err
	}
	now := strings.TrimSpace(o.Out)
	was, err := s.git(cx, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return "", err
	}
	if now == was {
		return "", errSame
	}
	o, err = s.call(cx, gitCall{args: []string{"commit-tree", now, "-p", base, "-F", "-"}, in: message})
	if err != nil {
		return "", err
	}
	head := strings.TrimSpace(o.Out)
	_, err = s.git(cx, "update-ref", "refs/heads/"+branch, head)
	return head, err
}

// diff is the change between two commits in the form that both sides read.
func (s *store) diff(cx context.Context, base, head string) (string, error) {
	o, err := s.call(cx, gitCall{args: []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--full-index", "--no-color", "--submodule=short", "--unified=3", "--inter-hunk-context=0", "--diff-algorithm=myers", "--src-prefix=a/", "--dst-prefix=b/", base, head, "--"}, most: 2*wire.MostPatch + 100})
	if err != nil {
		return "", err
	}
	if len(o.Out) > wire.MostPatch {
		return "", errors.New("the change is larger than 1 MB")
	}
	return strings.ToValidUTF8(o.Out, "�"), nil
}

// push sends exactly one commit to exactly one new branch.
func (s *store) push(cx context.Context, head, branch string) error {
	if !wire.Own(branch) || !wire.GoodSum(head) {
		return errors.New("the desk named a branch or a commit that this worker does not push")
	}
	_, err := s.call(cx, gitCall{args: []string{"push", "-q", "--no-verify", "--no-follow-tags", "--recurse-submodules=no", "--", s.url, head + ":refs/heads/" + branch}, limit: 10 * time.Minute})
	return err
}

// clean removes trees and marks of an attempt. The branch stays until it has been pushed.
func (s *store) clean(attempt int64) {
	_, _ = s.git(context.Background(), "worktree", "prune", "--expire=now")
	_, _ = s.git(context.Background(), "update-ref", "-d", fmt.Sprintf("refs/slipway/base-%d", attempt))
}

// old forgets branches that nobody has approved for two months.
func (s *store) old() {
	out, err := s.git(context.Background(), "for-each-ref", "--format=%(refname) %(committerdate:unix)", "refs/heads/slipway")
	if err != nil {
		return
	}
	for _, l := range strings.Split(out, "\n") {
		ref, at, _ := strings.Cut(l, " ")
		var n int64
		if _, err := fmt.Sscan(at, &n); err == nil && time.Since(time.Unix(n, 0)) > 60*24*time.Hour && wire.Own(strings.TrimPrefix(ref, "refs/heads/")) {
			_, _ = s.git(context.Background(), "update-ref", "-d", ref)
		}
	}
}

// remove deletes a folder without following links, also when a tool has made parts of it read-only.
func remove(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}
