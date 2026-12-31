<p align="center"><img src="web/static/icon.svg" width="72" alt="Gantry logo"></p>
<h1 align="center">Gantry: Dorothy AI alternative in Go</h1>
<p align="center">A self-hosted control room for many terminal coding agents at once.<br>Full source code: public site, user panel, team roles, billing, support desk, admin, and the runner for your machines.</p>

![The wall: a sign with lamps says that one agent waits, and one tile for each agent shows its state and its last lines](docs/screenshots/wall.jpg)

## What it does

Dorothy is a desktop program that runs several AI coding agents side by side, each in a terminal of its own. Gantry takes that idea to the browser and to a team: agents run on your machines, and one page shows which of them works, which one waits for you and which one is stuck.

- **The wall**: one tile for each agent, with its state and its last lines. What needs you comes first
- **States by rules you can read**: works, waits for you, stuck, quiet, no contact, ready, failed, stopped, lost. The page says which rule fitted. Patterns for questions and errors can be changed and tried with an example line
- **Any terminal program**: you write its command into a file on your own machine. Gantry knows only the name
- **Live terminal and replay**: colours, progress bars and full-screen programs, as they are now or as they were, with long pauses shortened
- **Answers from the browser or the phone**: a line of text or single keys, only for agents whose machine allows it
- **A board that feeds free places**: urgency, tasks that wait for other tasks, a limit of places for each machine and a limit of cost for each task
- **A Git worktree for every agent**: compare file by file, merge the state you have seen, hand it on, or put it away. The content is kept as a commit before a folder goes
- **Warning of two agents on one file**, while they work and not when you merge
- **Handing on**: the next agent starts with the files of the last one and a summary made by rules. A connected model can shorten it when you ask
- **Alarms** by a notice, by mail or by a signed webhook, once when a state begins
- **Schedule** in your time zone, and saved instructions that are added to tasks
- **Numbers**: cost, tokens, success, how long agents waited for a person, and what each merged change has cost
- **History and search** in everything that was on the screens. Known kinds of secrets are hidden on the machine, before anything is sent
- **Stop** for one agent, for a machine or for all, also on the machine itself without the control room

## Screenshots

| An agent asks | What it changed |
| --- | --- |
| ![A terminal with a question, a line for the answer and keys](docs/screenshots/waits.jpg) | ![The finished terminal and the change file by file](docs/screenshots/change.jpg) |

| The board | Handing work on |
| --- | --- |
| ![Tasks from held to done, with the reason why one waits](docs/screenshots/board.jpg) | ![A new task with a summary of the work before](docs/screenshots/handon.jpg) |

| Machines | Numbers |
| --- | --- |
| ![Machines with places, agents and projects](docs/screenshots/machines.jpg) | ![Starts, waiting time and cost by agent](docs/screenshots/numbers.jpg) |

| Search in old terminals | How the states are found |
| --- | --- |
| ![Found words in the output of finished agents](docs/screenshots/history.jpg) | ![The list of states with their rules](docs/screenshots/rules.jpg) |

| Public site | Administration |
| --- | --- |
| ![Home page with a motorway sign](docs/screenshots/home.jpg) | ![Administration](docs/screenshots/admin.jpg) |

<p align="center"><img src="docs/screenshots/mobile.jpg" width="250" alt="The wall on a phone"> <img src="docs/screenshots/answer.jpg" width="250" alt="Answering an agent on a phone"></p>

The bus company, its repositories, the people and the past four weeks in the demo are invented. The agents you see at work are not: they are five small programs of this repository, started as separate processes in real terminals and real Git worktrees. They use no language model, and say so about the cost they print.

## The demo

`go run . -demo` starts the control room and two practice machines. It needs Git 2.40 or newer and runs on Linux and macOS. Open the wall, press **y ↵** for the agent that asks, look at the change, and merge it. Everything lies in the folder `data/demo`. When you end the server, the practice agents end too.

## Connect your own machine

In the control room open **Machines**, then **Add a machine**. You get a key. On the machine:

```bash
go build -o ~/.local/bin/gantry ./cmd/gantry
mkdir -p ~/gantry && cd ~/gantry
gantry init https://gantry.example.com
```

Put the key into the file `gantry.key`, readable only by you, and write your repositories and agents into `gantry.json`:

```json
{
  "server": "https://gantry.example.com",
  "key_file": "gantry.key",
  "folder": "gantry-work",
  "places": 3,
  "answers": false,
  "hours": 12,
  "author": {"name": "Gantry", "email": "gantry@localhost"},
  "projects": {
    "shop": {"path": "~/code/shop", "base": "main"}
  },
  "agents": {
    "reviewer": {
      "say": "Reads changes and writes notes",
      "run": ["my-agent", "--prompt={task}"],
      "env": ["MY_AGENT_KEY"],
      "answers": true,
      "projects": ["shop"]
    }
  }
}
```

```bash
gantry check
gantry run
```

| Setting | Meaning |
| --- | --- |
| `server` | Address of the control room. `http` only for this computer, or with `"insecure": true` in a network you trust |
| `places` | How many agents may run at once. The control room can lower it, never raise it |
| `answers` | Whether people may type into agents. An agent can have its own setting |
| `hours` | After this time an agent is stopped. 24 when it is not given |
| `projects` | Name, `path` of a repository on this machine and the branch to start from and merge into |
| `agents` → `run` | The command as a list. `{task}` and `{title}` are put in as one argument, `{file}` is the path of a file with the task. The same path is in `$GANTRY_TASK` |
| `agents` → `env`, `set` | Names of variables that are passed on, and variables with fixed values |
| `agents` → `projects` | Only for these projects. Without it, for all |

`gantry status` and `gantry stop <n>` or `gantry stop all` work on the machine without asking the control room. Agents go on when the runner ends, and the runner finds them again. If you run it as a systemd service, set `KillMode=process`, or systemd ends the agents together with the runner. After a restart of the whole machine agents are shown as lost and are not started again by themselves.

## What the control room can do on a machine, and what it cannot

**An agent is not locked in.** It is an ordinary program of the user who started the runner. It can read what this user can read, and use the network. Folders of their own keep agents out of each other's way; they are not a wall. For agents you do not trust, use a container, a virtual machine, or a user of its own without secrets.

- The runner calls out and opens no port. It starts only commands named in its own file, never through a shell that reads the words of a task. A `run` that would hand `{task}` to a shell is refused
- The control room learns the names of projects and agents, never paths or commands. It gets the output, the changed files as a patch of up to 400 KB, and the names of files
- **Editors can make agents work.** The words of a task reach the agent, and an agent does what words tell it. With `answers` on, editors can also type into it. Give this role only to people whom you would let work on the machine
- Merging takes exactly the state that a person has looked at. If the folder has changed since, or if there is a conflict, nothing is changed. Your own unsaved work in the repository is not overwritten
- Git runs with settings of its own: hooks, filters and programs named in a repository are not run by Gantry. The agents themselves run Git as they like
- Terminal output is treated as data. Titles, clipboard, links and questions to the terminal do not reach the browser
- Secrets are found by known shapes and by the values of the variables you pass on. **This misses some**: an ordinary word, a kind of key we do not know, or a program that draws letters one by one over the screen. A manager can delete the output of an agent

## API example

Create a key under **API keys**. In the demo:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/tasks" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"title": "Check line 14 again", "project": "timetable", "agent": "times", "text": "Times in a row must not run backwards."}'
```

```bash
curl "http://127.0.0.1:8080/api/v1/agents?state=waits" \
  -H "Authorization: Bearer $API_KEY"
```

Tasks, agents, machines, stopping and the signature of webhooks are described under **Docs** in the running app. Typing and merging are not possible through the API.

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
| Manager | Machines, patterns, alarms, limits, deleting output, team, API keys, model connection, activity log |
| Editor | Tasks, answers, stop, compare, merge, hand on, put away; instructions and schedule |
| Viewer | See the wall, terminals, changes and numbers; export |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, and Git 2.40 or newer for the demo and for each machine with a runner. Docker is enough for the control room alone.

```bash
git clone https://github.com/imranbru99/dorothy-ai-alternative-source-code.git
cd dorothy-ai-alternative-source-code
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

Gantry needs no language model. States, usage, warnings and summaries are made by rules. With any OpenAI-compatible endpoint there is one more button: a model shortens the summary when you hand work on. It is one request for each press and is not repeated by itself. The end of the terminal, the text of the task and the names of the changed files are sent, after known kinds of secrets were hidden.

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
internal/app         wall, lanes, board, rules, alarms, numbers, demo
internal/machine     the runner: its file, orders, sending output
internal/hold        the keeper: one process that holds the terminal of one agent
internal/tree        Git worktrees, comparing and merging
internal/term        terminal emulator
internal/veil        hiding secrets in output
internal/wire        messages between runner and control room
cmd/gantry           the program for your machines
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- The runner works on Linux and macOS. It was tested on Linux; for macOS it was only compiled. There is no runner for Windows.
- It was tested with the practice agents and small scripts, not with a commercial coding agent. Expect to add a pattern or two for the questions of yours.
- The state "waits" is a rule and not knowledge. A question in words that no pattern knows is shown as "quiet" after some minutes.
- Repositories in the sha1 format only. Git LFS and other filters do not run when a folder is compared or merged, so files that need them should not be merged here.
- Files that Git ignores are not merged and go with the folder. The page lists them before.
- The newest 4 MB of output of each agent are kept. When a machine is far behind, output in the middle is left out, and the terminal says so.
- A program that leaves its process group on purpose and hides from its parent can outlive a stop.
- Two people who type at the same time are not kept apart.
- A real power cut, a disk that is really full and long times with dozens of agents were not tried. A full disk was tested by setting the smallest free space higher than what the disk had.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- No real language model was tried. The button for shorter summaries was tested with a stand-in that speaks the same protocol.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## Notice

Gantry is independent software. It is not connected to, or endorsed by, the author of Dorothy, and contains no code, texts or pictures from it. The name is used only to describe what kind of program this is an alternative to.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
