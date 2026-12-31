package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

// Tool is a command this machine allows. It is started as it stands here, without a shell.
type Tool struct {
	Run     []string `json:"run"`
	Seconds int      `json:"seconds"`
}

// Repo is a repository this machine works on.
type Repo struct {
	URL     string          `json:"url"`
	Push    bool            `json:"push"`
	Model   bool            `json:"model"`
	Prepare *Tool           `json:"prepare"` // for example fetching packages, before the checks
	Checks  map[string]Tool `json:"checks"`
	Scripts map[string]Tool `json:"scripts"`
	After   *Tool           `json:"after_push"` // for example your own tool that opens the pull request
	Env     []string        `json:"env"`        // names of variables that commands may see
	MaxMB   int64           `json:"max_mb"`
}

// Config is the file on the machine of the worker. The desk can neither read nor change it.
type Config struct {
	Server    string          `json:"server"`
	TokenFile string          `json:"token_file"`
	Work      string          `json:"work"`
	Name      string          `json:"name"`  // in the commits
	Email     string          `json:"email"` // in the commits
	GitEnv    []string        `json:"git_env"`
	Repos     map[string]Repo `json:"repos"`

	token string
}

// Load reads and checks the settings.
func Load(file string) (*Config, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	c := &Config{}
	if err := d.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	base, err := filepath.Abs(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	at := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	u, err := url.Parse(c.Server)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("server: write the address of the desk, for example https://slipway.example.com")
	}
	if u.Scheme == "http" && !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) {
		fmt.Fprintln(os.Stderr, "Warning: the desk is not reached over https. The token and your code travel unprotected.")
	}
	c.Server = strings.TrimRight(c.Server, "/")
	if c.Work == "" {
		return nil, errors.New("work: name a folder for the copies of the repositories")
	}
	c.Work = at(c.Work)
	if t := os.Getenv("SLIPWAY_TOKEN"); t != "" {
		c.token = t
	} else {
		if c.TokenFile == "" {
			return nil, errors.New("token_file: name the file with the token of this worker, or set SLIPWAY_TOKEN")
		}
		p := at(c.TokenFile)
		i, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if i.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s can be read by other users; run: chmod 600 %s", p, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		c.token = strings.TrimSpace(string(b))
	}
	_ = os.Unsetenv("SLIPWAY_TOKEN")
	if !strings.HasPrefix(c.token, "sw_") {
		return nil, errors.New("the token of a worker begins with sw_")
	}
	if c.Name == "" {
		c.Name = "Slipway worker"
	}
	if c.Email == "" {
		c.Email = "worker@slipway.invalid"
	}
	if strings.ContainsAny(c.Name+c.Email, "\n\r\x00<>") {
		return nil, errors.New("name, email: these signs cannot be used")
	}
	if len(c.Repos) == 0 {
		return nil, errors.New("repos: name at least one repository")
	}
	for n, r := range c.Repos {
		if r.URL == "" || strings.HasPrefix(r.URL, "-") || strings.Contains(r.URL, "::") {
			return nil, fmt.Errorf("%s: url is the address or the folder of the repository", n)
		}
		if !strings.Contains(r.URL, "://") && !filepath.IsAbs(r.URL) && !strings.Contains(r.URL, ":") {
			r.URL = at(r.URL)
		}
		if r.MaxMB <= 0 {
			r.MaxMB = 2000
		}
		for kind, l := range map[string]map[string]Tool{"checks": r.Checks, "scripts": r.Scripts} {
			for k, t := range l {
				if !wire.GoodTool(k) {
					return nil, fmt.Errorf("%s: %s: the name “%s” may have small letters, digits and “-”", n, kind, k)
				}
				if len(t.Run) == 0 || t.Run[0] == "" {
					return nil, fmt.Errorf("%s: %s: “%s” has no command", n, kind, k)
				}
			}
		}
		for _, t := range []*Tool{r.Prepare, r.After} {
			if t != nil && (len(t.Run) == 0 || t.Run[0] == "") {
				return nil, fmt.Errorf("%s: prepare and after_push need a command in “run”", n)
			}
		}
		c.Repos[n] = r
	}
	return c, nil
}

func names(m map[string]Tool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Offers are what the desk gets to know: names, no commands.
func (c *Config) Offers() []wire.Offer {
	out := []wire.Offer{}
	for n, r := range c.Repos {
		out = append(out, wire.Offer{Repo: n, Checks: names(r.Checks), Scripts: names(r.Scripts), Model: r.Model, Push: r.Push})
	}
	slices.SortFunc(out, func(a, b wire.Offer) int { return strings.Compare(a.Repo, b.Repo) })
	return out
}
