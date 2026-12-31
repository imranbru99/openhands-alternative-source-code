// Package wire holds what the desk and a worker say to each other. Both sides use the same types.
package wire

import (
	"regexp"
	"strings"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
)

// Limits of one message.
const (
	MostPatch  = 1 << 20
	MostOutput = 16 << 10
	MostSteps  = 400
	Beat       = 15 // seconds between two signs of life
)

// Offer is what a worker is willing to do for one repository. The commands themselves stay on its machine.
type Offer struct {
	Repo    string   `json:"repo"`
	Checks  []string `json:"checks"`
	Scripts []string `json:"scripts"`
	Model   bool     `json:"model"`
	Push    bool     `json:"push"`
}

// Hello is the first message of a worker.
type Hello struct {
	Version string  `json:"version"`
	Offers  []Offer `json:"offers"`
}

// Issue is what a solver gets to read.
type Issue struct {
	ID      int64    `json:"id"`
	Title   string   `json:"title"`
	Body    string   `json:"body"`
	Kind    string   `json:"kind"`
	Area    string   `json:"area"`
	Files   []string `json:"files"`
	Answers []string `json:"answers"` // what the reporter has added
	Guide   string   `json:"guide"`   // what the team has written about this repository
	Earlier []string `json:"earlier"` // why earlier attempts were sent back
}

// Job is a piece of work. Do is "solve" or "push".
type Job struct {
	Do        string   `json:"do"`
	Attempt   int64    `json:"attempt"`
	Lease     string   `json:"lease"`
	Repo      string   `json:"repo"`
	Base      string   `json:"base"`
	Branch    string   `json:"branch"`
	Solver    string   `json:"solver"`
	Requests  int      `json:"requests"`
	Protected []string `json:"protected"`
	Tests     []string `json:"tests"`
	Subject   string   `json:"subject"`
	Text      string   `json:"text"`
	Head      string   `json:"head,omitempty"`
	Sum       string   `json:"sum,omitempty"` // SHA-256 of the approved patch
	Issue     Issue    `json:"issue"`
}

// Step is one action of a worker.
type Step struct {
	Seq    int64  `json:"seq"`
	Kind   string `json:"kind"` // git, read, write, check, ask, note
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Output string `json:"output,omitempty"`
	Exit   int64  `json:"exit"`
	Millis int64  `json:"ms"`
}

// Held names the attempt a message is about.
type Held struct {
	Attempt int64  `json:"attempt"`
	Lease   string `json:"lease"`
}

// Report carries steps. It is also the sign of life when it has none.
type Report struct {
	Held
	Steps []Step `json:"steps"`
}

// Go is the reply: whether the worker should continue.
type Go struct {
	Go  bool   `json:"go"`
	Why string `json:"why,omitempty"`
}

// Turn is one action of the model and what came of it.
type Turn struct {
	Action string `json:"action"`
	Result string `json:"result"`
}

// Ask requests the next action from the model. Seq makes sure that nothing is paid twice.
type Ask struct {
	Held
	Seq    int64    `json:"seq"`
	Checks []string `json:"checks"`
	Turns  []Turn   `json:"turns"`
}

// Answer is the state of a request: "sent", "ok" or "failed".
type Answer struct {
	State string `json:"state"`
	Text  string `json:"text"`
}

// Hand is a finished attempt.
type Hand struct {
	Held
	Base   string         `json:"base"`
	Head   string         `json:"head"`
	Patch  string         `json:"patch"`
	Before []patch.Result `json:"before"`
	After  []patch.Result `json:"after"`
	Cause  string         `json:"cause"`
	Change string         `json:"change"`
	Look   string         `json:"look"`
}

// Fail ends an attempt without a result.
type Fail struct {
	Held
	Why string `json:"why"`
}

// Pushed is the end of a push.
type Pushed struct {
	Held
	Error string `json:"error"`
	URL   string `json:"url"`
}

var (
	branchForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	toolForm   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	ownForm    = regexp.MustCompile(`^slipway/issue-\d{1,15}-\d{1,6}$`)
	shaForm    = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// GoodBranch accepts names of branches. It is stricter than Git.
func GoodBranch(s string) bool {
	return branchForm.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") && !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock") && !strings.Contains(s, ".lock/") && !strings.Contains(s, "/.")
}

// GoodTool accepts names of checks and scripts.
func GoodTool(s string) bool { return toolForm.MatchString(s) }

// GoodSolver accepts "model", "person" and "script:" with a name.
func GoodSolver(s string) bool {
	n, ok := strings.CutPrefix(s, "script:")
	return s == "model" || s == "person" || ok && GoodTool(n)
}

// Own reports whether a branch is one a worker may create and push.
func Own(s string) bool { return ownForm.MatchString(s) }

// GoodSum accepts the name of a commit.
func GoodSum(s string) bool { return shaForm.MatchString(s) }
