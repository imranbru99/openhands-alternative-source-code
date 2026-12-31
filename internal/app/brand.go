package app

import "github.com/imranbru99/openhands-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Slipway", Tagline: "From a reported problem to a reviewed pull request",
	Description: "Slipway is a self-hosted issue desk with workers. Reports come in, plain rules sort them, a worker on your own machine prepares a tested branch, and it is pushed only after a person has approved it.",
	Repo:        "https://github.com/imranbru99/openhands-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "mail", Title: "Reports from every side", Text: "A public form, the API, or signed webhooks from GitHub, GitLab and Gitea. A delivery that arrives twice counts once."},
		{Icon: "list", Title: "Triage with reasons", Text: "Rules find duplicates, missing steps, the area and the size. They say whether an issue suits a worker, and why. No model is needed for that."},
		{Icon: "cpu", Title: "Workers on your machines", Text: "One small program per machine takes one issue at a time, in a folder and on a branch of its own. Your code is never copied to the desk, only the change is."},
		{Icon: "key", Title: "A list of allowed commands", Text: "The commands stand in a file on the worker's machine. The desk sees their names, and nobody can add one from the browser."},
		{Icon: "users", Title: "Model, script or person", Text: "Let a connected model work on it, call your own script or coding tool, or take it yourself. All three go through the same checks and the same review."},
		{Icon: "check", Title: "A test that failed before", Text: "The worker runs the new tests against the old code first, then with the change. You see what failed before and what passes now."},
		{Icon: "shield", Title: "Gates before the review", Text: "Protected files, secrets, size, files that have nothing to do with it, links out of the project. A gate that stops cannot be overruled with a click."},
		{Icon: "play", Title: "Every action, live and later", Text: "Watch what a worker reads, changes and runs while it does so. Replay the run afterwards at the speed you like."},
		{Icon: "layers", Title: "Two attempts, side by side", Text: "Send two solvers at the same issue and compare files, checks, gates and cost before you choose."},
		{Icon: "brain", Title: "Rules out of what was sent back", Text: "When reviewers send work back for the same reason, Slipway proposes a rule: protect this file, ask for a test. A manager decides."},
		{Icon: "chart", Title: "Numbers that are not flattering", Text: "Solved, sent back, reopened, failed, and what it cost for each issue, by solver, repository and area."},
		{Icon: "folder", Title: "Take it with you", Text: "Every change is a plain patch, with a text for the pull request that explains cause, change and checks."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "No. The desk, triage, workers, gates, reviews and numbers are plain rules. Without a model, a script or a person solves the issues. Any service with an OpenAI-compatible address, or a local one, can be connected."},
		{Q: "Is a worker a sandbox?", A: "No. Its checks and scripts run as ordinary programs of the user who started it, with network access and whatever that user may read. A test suite is code of the repository, and a model can change it. Give each worker a machine, a container or at least a user of its own, without secrets that do not belong there."},
		{Q: "What does the worker do for safety, then?", A: "It starts only commands from its own file and never through a shell. It limits time, output and space, keeps its token and most variables away from commands, turns off hooks, filters and submodules of a repository, and refuses links that lead out of the project. That limits accidents. It does not stop a program that wants to do harm."},
		{Q: "Who pushes to my repository?", A: "The worker, with the Git access of its machine, after a person has approved. It pushes one commit to one new branch and first compares it with what was approved. The desk itself has no access to your Git host."},
		{Q: "Does it open the pull request?", A: "It gives you a link that opens the prepared page on GitHub, GitLab or Gitea, and the text for it. If you have a tool that opens pull requests, name it in the worker's file and it runs after the push."},
		{Q: "What does the model get to see?", A: "The issue, your notes about the repository, and the files and outputs it asks for. Files that usually hold secrets are not shown, and what looks like a secret is hidden. The requests go through the desk, so the key of the model is never on a worker."},
		{Q: "Can a text in an issue take control?", A: "It can mislead a model, as with every such tool. It cannot approve, add a command, choose another repository or push, because none of that is decided by a text. That is also why a person reads every change."},
		{Q: "What if a worker dies?", A: "After two minutes without a sign of life the attempt is given up. It starts again by itself once, but only if no request to the model was made. Nothing is paid twice without you knowing."},
		{Q: "Is it connected to OpenHands?", A: "No. Slipway is independent software. It shares one idea with OpenHands, issues that come back as finished changes, and is not made or endorsed by its authors."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Dinghy", Blurb: "For one project and one machine.", Limits: map[string]int64{"repos": 2, "workers": 1, "attempts": 40, "seats": 3}, Perks: []string{"2 repositories", "1 worker", "40 attempts a month", "3 members"}},
		{Key: "team", Name: "Cutter", Blurb: "For a team with several repositories.", Price: 2900, Limits: map[string]int64{"repos": 25, "workers": 6, "attempts": 1000, "seats": 20}, Perks: []string{"25 repositories", "6 workers", "1,000 attempts a month", "20 members"}},
		{Key: "large", Name: "Trawler", Blurb: "For organisations.", Price: 9900, Limits: map[string]int64{"repos": -1, "workers": -1, "attempts": -1, "seats": -1}, Perks: []string{"Unlimited repositories", "Unlimited workers", "Unlimited attempts", "Unlimited members"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/issues", Label: "Desk", Icon: "list", Min: "viewer"}, {Href: "/app/repos", Label: "Repositories", Icon: "code", Min: "viewer"}, {Href: "/app/workers", Label: "Workers", Icon: "cpu", Min: "viewer"}, {Href: "/app/numbers", Label: "Numbers", Icon: "chart", Min: "viewer"}, {Href: "/app/words", Label: "Triage words", Icon: "book", Min: "viewer"}, {Href: "/app/questions", Label: "Questions", Icon: "chat", Min: "viewer"},
	},
	Metrics: map[string]string{"attempts": "attempts"},
	About: []string{
		"Most teams have two kinds of issues: the ones worth a meeting, and the hundred small ones that nobody gets to. A date in the wrong format, a missing row, a letter that goes out on Sunday. Each takes twenty minutes, and together they take a quarter.",
		"Slipway is for the hundred. A slipway is the ramp on which a boat is pulled out of the water, repaired, looked over and let back in. The work on the ramp can be done by a machine. The looking over cannot, so a person does it, every time.",
	},
	DocsIntro: "File issues, follow attempts and fetch patches from your own programs. Approving is done by people in the browser, never through the API.",
	Post: platform.Post{
		Title:   "Twenty minutes or three weeks: how to write a bug report that gets fixed",
		Summary: "What a reader needs to know, in which order, with one report before and after.",
		Body: `The same mistake can take twenty minutes to repair or three weeks, and the difference is often made before anybody opens the code. It is made in the report.

Here is one that takes three weeks: "The reminders are broken again, please fix soon." Nobody can begin. Somebody writes back and asks which reminders. The answer comes two days later: the letters for books. Another question, another two days. When everything is known, the person who wanted to repair it is busy with something else.

Here is the same report in the form that takes twenty minutes. "Anna borrowed a book on a Saturday for 14 days. The reminder was sent on Sunday the 15th. The library is closed on Sundays, so it should have been sent on Monday." There is no technical word in it. But somebody can build this case, see it fail, and later see it pass.

Three things make the difference. The first is what you did, step by step, so that another person can do the same. The second is what happened, in the exact words you saw. The third is what you expected instead. The third is left out most often, because it seems obvious to the one who writes. It is the most valuable one: it turns a complaint into a test.

A fourth thing helps when you have it: one real example with real values. "Dates are sometimes wrong" is a search. "The 29th of February 2028 is shown as the 1st of March" is almost a repair.

What you can leave out is the guess about the cause. If you are sure, write it at the end. If you are not, it sends the reader to the wrong place, and that costs more time than no guess at all.

And if you are the one who receives reports, ask for these three things in the form itself, with one field for each. You will be surprised how good reports become when people know what you need.`,
	},
}
