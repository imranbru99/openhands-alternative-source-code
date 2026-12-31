<p align="center"><img src="web/static/icon.svg" width="72" alt="Slipway logo"></p>
<h1 align="center">Slipway: OpenHands alternative in Go</h1>
<p align="center">A self-hosted issue desk with workers: from a reported problem to a reviewed pull request.<br>Full source code: public site, user panel, team roles, billing, support desk and admin.</p>

![An attempt with cause and change, the checks with the old and the new code, the gates and the approval](docs/screenshots/attempt.jpg)

## What it does

OpenHands became known for coding agents that take an issue from a repository and come back with a finished change. Slipway is built around the other half of that work: the queue of many small issues in several repositories, and the person who has to say yes to each change.

- **Reports from every side**: a public form, the API, or signed webhooks from GitHub, GitLab and Gitea. A delivery that arrives twice counts once
- **Triage without a model**: plain rules find likely duplicates, missing steps, the area and the size, and say whether an issue suits a worker, with reasons
- **Workers on your machines**: a small Go program takes one issue at a time, in a folder and on a branch of its own. It runs only commands from a file on that machine
- **Three kinds of solvers**: a connected model, a script (your formatter, or a coding tool you already have) or a person. All go through the same checks and the same review
- **Proof**: the new tests run against the old code first, then with the change. You see what failed before and passes now
- **Gates**: tests, protected files, secrets, size, files that have nothing to do with the issue, links that lead out of the project. A gate that stops has no button to overrule it
- **Push after approval**: a person approves one exact change. The worker compares it again, then pushes one commit to one new branch. It never merges
- **Live and later**: watch what a worker reads, changes and runs, and replay the run afterwards
- **Two attempts side by side**: files, checks, gates and cost
- **Rules out of what was sent back**: when work comes back for the same reason, Slipway proposes a rule. A manager decides
- **Numbers**: solved, sent back, reopened, failed and cost, by solver, repository and area

## Screenshots

| The desk | An issue after the triage |
| --- | --- |
| ![Issues in lanes from “to look at” to “handed over”](docs/screenshots/desk.jpg) | ![An issue with reasons, a similar issue and the choice of a solver](docs/screenshots/issue.jpg) |

| Two attempts on one issue | Stopped by a gate |
| --- | --- |
| ![Two patches compared file by file](docs/screenshots/compare.jpg) | ![An attempt that touched a protected file](docs/screenshots/stopped.jpg) |

| Today | Numbers |
| --- | --- |
| ![Work that waits for a person](docs/screenshots/today.jpg) | ![What was solved, sent back and paid](docs/screenshots/numbers.jpg) |

| A repository with its rules | Workers |
| --- | --- |
| ![Rules and proposals of a repository](docs/screenshots/repository.jpg) | ![Connected machines and what they offer](docs/screenshots/workers.jpg) |

| Public site | Administration |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | ![Administration](docs/screenshots/admin.jpg) |

<p align="center"><img src="docs/screenshots/mobile.jpg" width="260" alt="The overview on a phone"></p>

The library, its repositories and all people in the demo are invented. The patches come from a small real project that was built for the demo, and the test results shown with them were measured there.

## Try it with a real repository

The demo has an issue in `example/fares` that waits for your worker. You need Git and a POSIX shell. Start the demo as described under [Quick start](#quick-start), then open a second terminal in the same folder:

```bash
sh examples/setup.sh ../slipway-example
go build -o slipway-worker ./cmd/slipway-worker
```

This makes a small repository with a mistake in it, a script that repairs it, and the file `worker.json`. In the browser, open **Workers**, then **Connect a worker**, and make a token. Put it into the file `../slipway-example/token`, then:

```bash
./slipway-worker -config ../slipway-example/worker.json -check
./slipway-worker -config ../slipway-example/worker.json
```

Open the issue “A child pays as much as an adult” and press **Send to script repair**. A moment later you see the change, the test that failed before, and the gates. After **Approve and push**, the branch is there:

```bash
git -C ../slipway-example/team.git log --oneline --all
```

## What separates a worker from its machine, and what does not

**A worker is not a sandbox.** Checks and scripts are ordinary programs of the user who started the worker. A test suite is code of the repository, and a solver can change it. Such a program can use the network and read everything this user may read, including the token of the worker. Give each worker a machine, a container or at least a user of its own, without secrets that do not belong there.

What the worker does:

- It starts only commands from its own `worker.json`, as they stand there, never through a shell. The desk gets their names, not the commands, and cannot add one
- Commands get a small environment without the token, a limit of time for each, and limits for output and space. When a limit is reached, the whole process group is ended. A program that leaves its group on purpose can escape that
- It uses its own Git settings. Hooks, filters, submodules and settings that a repository brings along are not used
- Reading and writing for the model stays inside the folder of the attempt. Links that lead out are refused, and files that usually hold secrets are not shown
- It pushes only branches named `slipway/issue-…`, only with `"push": true`, and only when the change is the one that was approved

These rules prevent accidents. They do not stop a program that wants to do harm.

What looks like a secret is hidden in outputs and stops a change at the gate. This works by patterns, so it can miss one.

### The file of a worker

| Setting | Meaning |
| --- | --- |
| `server`, `token_file` | Address of the desk, and a file with the token that only you can read. `SLIPWAY_TOKEN` works too |
| `work` | Folder for the copies of the repositories |
| `name`, `email` | Author of the commits |
| `git_env` | Variables that Git may see, for example `SSH_AUTH_SOCK` or `GIT_ASKPASS`. Your global Git settings and credential helpers are not used |
| `repos` → `url`, `push`, `model` | Where the code is, whether to push, whether a model may work here |
| `checks`, `scripts` | Name, `run` as a list, `seconds` |
| `prepare`, `after_push` | A command before the checks, and one after the push, for example your tool that opens the pull request |
| `env`, `max_mb` | Variables that commands may see, and the most space |

A script finds the issue as JSON in the file `$SLIPWAY_ISSUE` and can write `cause`, `change` and `look` as JSON to `$SLIPWAY_RESULT`. To solve an issue yourself, give it to yourself on the desk and start the worker with `-take` and the number of the attempt.

## API example

Create a key under **API keys**. In the demo:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/issues" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"repository": "library/loans", "title": "Reminder shows the wrong year", "text": "When I borrow a book in December, the reminder says January of the old year. It should be the new one."}'
```

```bash
curl "http://127.0.0.1:8080/api/v1/attempts/1/patch" \
  -H "Authorization: Bearer $API_KEY"
```

Issues, answers, attempts, patches and webhooks are described under **Docs** in the running app. Approving is not possible through the API.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, repositories, gates, workers, proposals, cost limit, API keys, model connection, activity log |
| Editor | Report and sort issues, start attempts, review, approve and send back |
| Viewer | Read and export |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/openhands-alternative-source-code.git
cd openhands-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Slipway works without one. Triage, workers, scripts, gates, reviews and numbers are plain rules. Without a model, scripts and people solve the issues.

With any OpenAI-compatible endpoint, a worker can let the model work on an issue, if its `worker.json` says `"model": true` for the repository.

- The model asks for one action at a time from a fixed list: list, find, read, write, replace, remove, run a check by its name, finish or give up. There is no action for a command of its own, for approving or for pushing
- Requests go through the desk. The key of the model is never on a worker
- The issue, your notes about the repository, and the files and outputs the model asks for are sent to the provider you connect. Names and addresses of reporters and colleagues are not added, but texts are sent as they were written
- Texts in issues and files are given to the model as material. They can still mislead it. They cannot approve, add a command, choose another repository or push, because none of that is decided by a text
- Each request is written down before it is sent and is never sent a second time. After a restart, an attempt with an open request ends as unclear, and a person decides whether to start again
- Limits for each attempt and for each month. The cost needs the price of your provider and is a cautious guess before sending. Your provider's invoice is what counts
- What a model writes can be wrong, also when all tests pass. Read it before you approve

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         desk, attempts, reviews, webhooks, numbers
internal/triage      rules for new issues
internal/patch       patches, gates, secrets
internal/wire        messages between desk and worker
internal/worker      the program that solves issues
cmd/slipway-worker   its command line
examples             a small repository to try it with
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- The worker was tested on Linux. It builds for macOS but was not run there, and it does not support Windows. It needs Git and was tested with version 2.53.
- Pushing was tested with Git repositories on the same computer, not over SSH or HTTPS. Webhooks were tested with messages in the formats of GitHub, GitLab and Gitea, not with real accounts.
- The model connection was tested with a stand-in server, not with a commercial provider.
- Webhooks were tested with messages in the formats of GitHub, GitLab and Gitea, not with real accounts there. Pull requests are opened through a prepared link or your own tool.
- The names of failed tests are read from the output of common test tools. For others, only passed or failed is known.
- The Docker image contains the desk, not the worker.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Slipway is independent software. It is not affiliated with, endorsed by or connected to OpenHands or All Hands AI. OpenHands, GitHub, GitLab and Gitea are names of their owners and are used only to describe what this project is comparable to or works with.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
