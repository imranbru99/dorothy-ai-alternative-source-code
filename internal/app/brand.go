package app

import "github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Gantry", Tagline: "One control room for many terminal agents",
	Description: "Gantry is a self-hosted control room for terminal coding agents. See which one works, which one waits for you and which one is stuck, answer from your phone, and merge what is good.",
	Repo:        "https://github.com/imranbru99/dorothy-ai-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "layers", Title: "A wall with one lane for each agent", Text: "Works, waits, quiet, stuck, failed, ready. Every state comes from a rule you can read and change, and the page says which rule fitted."},
		{Icon: "code", Title: "Any program that runs in a terminal", Text: "You write the command into a file on your own machine. Gantry knows its name and nothing more, so the next agent you like works too."},
		{Icon: "play", Title: "The live terminal, and the replay", Text: "Colours, progress bars and full-screen programs, as they are now or as they were at half past nine. Long pauses are shortened."},
		{Icon: "chat", Title: "Answers from anywhere", Text: "An agent asks whether it may write three files. Answer from the browser or the phone, if the machine's file allows typing for this agent."},
		{Icon: "folder", Title: "A folder of its own for everybody", Text: "Each agent gets its own Git worktree and branch. Compare it, merge it, hand it on or put it away. Nothing is deleted before it is kept as a commit."},
		{Icon: "list", Title: "A board that feeds free places", Text: "Tasks wait for a free place, for another task, or for you. Limits for each machine and for the cost of each task are kept."},
		{Icon: "bell", Title: "Alarms when somebody is needed", Text: "By a notice on the page, by mail, or by a signed webhook. Once when it begins, not every minute."},
		{Icon: "share", Title: "A warning before the conflict", Text: "When two agents change the same file you hear it while they work, not when you merge."},
		{Icon: "users", Title: "Hand the work on", Text: "The next agent begins with the files of the last one and a summary of what was asked, what changed and how it ended."},
		{Icon: "chart", Title: "What it costs", Text: "Tokens and cost are read from the output by patterns you can change. By agent, by project, and for each change that was merged."},
		{Icon: "clock", Title: "A schedule", Text: "Every weekday at half past six in your time zone. A run that is still going is not started twice."},
		{Icon: "shield", Title: "Secrets stay at home", Text: "Known kinds of keys and the values you pass on are hidden on the machine, before a line is sent."},
	},
	FAQ: []platform.QA{
		{Q: "Which agents can I use?", A: "Any program that runs in a terminal on Linux or macOS. You write its command into the file of the machine. Gantry comes with five small practice agents, so that you can try everything without one."},
		{Q: "Do I need a language model for Gantry?", A: "No. States, usage, summaries and warnings are made by rules. If you connect a model, it can shorten the summary when you hand work on. That is one request, made when you press the button."},
		{Q: "Can the control room start something on my machine that I did not allow?", A: "No. The runner starts only commands from its own file and takes nothing else than a name from the control room. The text of a task reaches the command as a file or as a single argument, never through a shell. But the text does reach your agent, and an agent does what texts tell it. Only people you trust should be editors."},
		{Q: "Is an agent locked in?", A: "No. It runs as the user who started the runner, with everything this user may read and do. The folder of its own keeps agents out of each other's way. It is not a wall. For agents you do not trust, start the runner in a container or as a user of its own."},
		{Q: "What happens when the runner or the server stops?", A: "Agents go on, because each has a small keeper process that holds its terminal. When the runner is back it sends what was missed. After a restart of the whole machine, agents are shown as lost and are not started again by themselves."},
		{Q: "How does it know that an agent waits for me?", A: "A pattern fits one of the last four lines and nothing has been written for two seconds. Patterns for the usual questions are there from the start. For your agent you may have to add one, and you can test it with an example line."},
		{Q: "Does it find every secret in the output?", A: "No. It hides the values of the variables you pass on, and strings that look like known kinds of keys. A secret that looks like an ordinary word, or that a program draws letter by letter over the screen, can get through. A manager can delete the output of an agent."},
		{Q: "Can I use it on my phone?", A: "Yes, in the browser. The wall, the terminal, the answer keys and the merge button are made for a small screen as well."},
		{Q: "Is it connected to Dorothy?", A: "No. Gantry is independent software. It shares one idea with Dorothy, many terminal agents under one roof, and is not made or endorsed by its author."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Country road", Blurb: "For one person and one machine.", Limits: map[string]int64{"machines": 1, "starts": 100, "drafts": 20, "seats": 2}, Perks: []string{"1 machine", "100 agent starts a month", "20 model summaries a month", "2 members"}},
		{Key: "team", Name: "Dual carriageway", Blurb: "For a team with several machines.", Price: 2400, Limits: map[string]int64{"machines": 10, "starts": 3000, "drafts": 500, "seats": 15}, Perks: []string{"10 machines", "3,000 agent starts a month", "500 model summaries a month", "15 members"}},
		{Key: "large", Name: "Motorway", Blurb: "For organisations.", Price: 8900, Limits: map[string]int64{"machines": -1, "starts": -1, "drafts": -1, "seats": -1}, Perks: []string{"Unlimited machines", "Unlimited agent starts", "Unlimited model summaries", "Unlimited members"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/tasks", Label: "Board", Icon: "list", Min: "viewer"}, {Href: "/app/lanes", Label: "History", Icon: "search", Min: "viewer"}, {Href: "/app/machines", Label: "Machines", Icon: "cpu", Min: "viewer"}, {Href: "/app/numbers", Label: "Numbers", Icon: "chart", Min: "viewer"},
		{Href: "/app/guides", Label: "Instructions", Icon: "book", Min: "viewer"}, {Href: "/app/timers", Label: "Schedule", Icon: "clock", Min: "viewer"}, {Href: "/app/alarms", Label: "Alarms", Icon: "bell", Min: "viewer"}, {Href: "/app/calls", Label: "Sent alarms", Icon: "mail", Min: "manager"}, {Href: "/app/patterns", Label: "Patterns", Icon: "code", Min: "viewer"}, {Href: "/app/rules", Label: "States and limits", Icon: "file", Min: "viewer"},
	},
	Metrics: map[string]string{"starts": "agent starts", "drafts": "model summaries"},
	About: []string{
		"One terminal agent is a helper. Four of them are a traffic problem. The first has been waiting for a yes for twenty minutes, the second and the third are changing the same file, and the fourth stopped an hour ago in a window behind the browser.",
		"A gantry is the steel frame over a motorway that shows every lane its sign: go, slow, closed. That is all we wanted: one look, and you know which lane needs you. The driving is done by the agents you already use, on the machines you already have.",
	},
	DocsIntro: "Put tasks on the board, follow agents and read their output from your own programs. Answering an agent and merging its work are done by people in the browser, never through the API.",
	Post: platform.Post{
		Title:   "Five agents at once: what goes wrong, and in which order",
		Summary: "Waiting, colliding, drifting, forgetting. Four problems that one agent does not have, and small habits against them.",
		Body: `With one agent in a terminal you notice everything, because you sit in front of it. With five you notice almost nothing, because you sit in front of one of them. The problems that follow come in a fixed order.

The first is waiting. An agent asks whether it may write a file, and nobody sees the question. It costs nothing and it looks like work, so it is the last thing people suspect. Measure it once: write down when a question came and when it was answered. The sum for one day is usually longer than the work itself. The habit against it is to look at questions first and at results second.

The second is colliding. Two agents change the same file, each in a sensible way. Separate folders do not prevent that. They only move the moment at which you find out. So give each agent a part of the project, not a kind of work. "You do the timetable files, you do the handbook" goes well. "You do the tests, you do the cleaning" does not, because both need the same files.

The third is drifting. A task that was clear at nine is something else at eleven, because the agent has met a problem and solved that one instead. Small tasks are the only cure we know. If you cannot say in one sentence how you will see that it is finished, it is two tasks.

The fourth is forgetting. On Friday there are eleven folders with half a change in each, and nobody knows which of them matter. Decide the same day: merge it, hand it on, or put it away. Putting away is not deleting. The content stays as a commit, and the folder stops asking for your attention.

And how many agents at once are right? As many as you can answer. If more than one of them is waiting for you most of the time, you have reached the number. One more will not make anything faster.`,
	},
}
