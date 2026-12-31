package app

import (
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func (s *service) modules() error {
	for _, r := range []*platform.Resource{s.guides(), s.patternModule(), s.timerModule(), s.alarmModule()} {
		if err := s.a.AddResource(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) guides() *platform.Resource {
	return &platform.Resource{Key: "guides", Title: "Instructions", Singular: "instruction", Icon: "book", Order: "name", Write: "editor",
		Desc: "Roles and rules that go along with a task: how a reviewer looks at code, which files are left alone, what a finished piece of work has to contain. The text is added to the task when an agent starts.",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "text", Label: "Text", Type: "textarea", Required: true, List: true, Help: "Plain text or Markdown, at most 5,000 letters."},
		},
		Check: func(_ *ctx, r Row) error {
			if len([]rune(r.S("text"))) > 5000 {
				return userErr("The text is longer than 5,000 letters.")
			}
			r["name"], r["text"] = wire.Clean(r.S("name"), 100, false), wire.Clean(r.S("text"), 5000, true)
			if r.S("name") == "" || r.S("text") == "" {
				return userErr("Write a name and a text.")
			}
			return nil
		}}
}

func (s *service) patternModule() *platform.Resource {
	return &platform.Resource{Key: "patterns", Title: "Patterns", Singular: "pattern", Icon: "search", Order: "kind DESC,id", Write: "manager",
		Desc: "How the wall knows that an agent waits or is stuck, and what it has used. A pattern is a regular expression (RE2) that is tried on single lines of the terminal, without colours. Change them to fit the agents you use.",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "kind", Label: "Finds", Type: "select", Options: []string{"waits", "stuck", "cost", "tokens_in", "tokens_out"}, Default: "waits", List: true, Help: "waits: one of the last 4 lines. stuck: one of the last 8 lines. cost and tokens: every finished line; the number is the first group in brackets."},
			{Name: "pattern", Label: "Pattern", Type: "text", Required: true, List: true},
			{Name: "agent", Label: "Only for the agent", Type: "text", List: true, Help: "The name from the machine's file. Empty means all."},
			{Name: "how", Label: "Number is", Type: "select", Options: []string{"total", "each"}, Default: "total", Help: "total: the agent prints its sum so far. each: every line counts on its own and is added."},
			{Name: "sample", Label: "Example line", Type: "text", Help: "If you give one, it is saved only when the pattern fits it."},
			{Name: "active", Label: "In use", Type: "bool", Default: "1", List: true},
		},
		Check: func(_ *ctx, r Row) error {
			r["name"], r["agent"] = wire.Clean(r.S("name"), 100, false), strings.TrimSpace(r.S("agent"))
			if r.S("name") == "" {
				return userErr("Give the pattern a name.")
			}
			if r.S("agent") != "" && !wire.GoodName(r.S("agent")) {
				return userErr("This cannot be the name of an agent.")
			}
			re, err := regexp.Compile(r.S("pattern"))
			if err != nil || len(r.S("pattern")) > 400 {
				return userErr("The pattern cannot be read: %s", wire.Clean(fmt.Sprint(err), 200, false))
			}
			if re.MatchString("") {
				return userErr("This pattern fits every line, also empty ones.")
			}
			counts := r.S("kind") != "waits" && r.S("kind") != "stuck"
			if counts && re.NumSubexp() < 1 {
				return userErr("Put brackets around the number, like cost: \\$([\\d.]+)")
			}
			if l := r.S("sample"); l != "" {
				m := re.FindStringSubmatch(l)
				if m == nil {
					return userErr("The pattern does not fit the example line.")
				}
				if counts {
					if _, ok := number(m[1]); !ok {
						return userErr("The first group finds %q, which is not a number.", short(m[1], 40))
					}
				}
			}
			return nil
		},
		Saved: func(c *ctx, _ int64, _ bool) { s.rules.Delete(c.WSID()) },
	}
}

var clockTime = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

var days = []string{"day", "weekday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

func (s *service) timerModule() *platform.Resource {
	return &platform.Resource{Key: "timers", Title: "Schedule", Singular: "timer", Icon: "clock", Order: "name", Write: "editor",
		Desc: "Tasks that come back. At the given time a new task is put on the board. While the one before is still open, the time is skipped.",
		Fields: []platform.Field{
			{Name: "name", Label: "Title of the task", Type: "text", Required: true, List: true},
			{Name: "text", Label: "Text", Type: "textarea"},
			{Name: "project", Label: "Project", Type: "text", Required: true, List: true},
			{Name: "agent", Label: "Agent", Type: "text", Required: true, List: true},
			{Name: "guide", Label: "Instructions", Type: "ref", Ref: "guides"},
			{Name: "every", Label: "Every", Type: "select", Options: days, Default: "weekday", List: true},
			{Name: "at", Label: "At", Type: "text", Default: "07:00", Required: true, List: true, Help: "Hours and minutes, 00:00 to 23:59."},
			{Name: "zone", Label: "Time zone", Type: "text", Default: "UTC", Required: true, List: true, Help: "For example Europe/Vienna or Asia/Dhaka."},
			{Name: "active", Label: "On", Type: "bool", Default: "1", List: true},
			{Name: "last_slot", Label: "Last time", Type: "number", Internal: true},
			{Name: "note", Label: "Last result", Type: "text", Internal: true, List: true},
		},
		Check: func(c *ctx, r Row) error {
			r["name"], r["text"] = wire.Clean(r.S("name"), 200, false), wire.Clean(r.S("text"), 10000, true)
			if r.S("name") == "" {
				return userErr("Give the task a title.")
			}
			if !clockTime.MatchString(r.S("at")) {
				return userErr("Write the time like 07:30.")
			}
			if _, err := time.LoadLocation(r.S("zone")); err != nil || r.S("zone") == "Local" {
				return userErr("This time zone is unknown. Write it like Europe/Vienna.")
			}
			if !wire.GoodName(r.S("project")) || !wire.GoodName(r.S("agent")) || !s.offered(s.a.DB, c.WSID(), newTask{project: r.S("project"), agent: r.S("agent")}) {
				return userErr("No machine offers this agent for this project. Look at the names on the page Machines.")
			}
			r["last_slot"] = s.now() // nothing from before the change is made up for
			return nil
		}}
}

// slot is the newest time at which a timer was due.
func slot(t Row, now int64) int64 {
	loc, err := time.LoadLocation(t.S("zone"))
	if err != nil {
		return 0
	}
	var h, m int
	if _, err := fmt.Sscanf(t.S("at"), "%d:%d", &h, &m); err != nil {
		return 0
	}
	n := time.Unix(now, 0).In(loc)
	for back := range 9 {
		d := time.Date(n.Year(), n.Month(), n.Day()-back, h, m, 0, 0, loc)
		if d.Unix() > now {
			continue
		}
		wd := time.Date(n.Year(), n.Month(), n.Day()-back, 12, 0, 0, 0, loc).Weekday()
		switch e := t.S("every"); {
		case e == "day", e == "weekday" && wd != time.Saturday && wd != time.Sunday, strings.EqualFold(e, wd.String()):
			return d.Unix()
		}
	}
	return 0
}

const lateness = 6 * 3600

// timers puts tasks on the board that are due. A time counts once, also when the clock is set back.
func (s *service) timers() {
	rs, err := s.a.DB.All("SELECT t.* FROM timers t JOIN workspaces w ON w.id=t.workspace_id AND w.status='active' WHERE t.active=1")
	if err != nil {
		slog.Error("schedule", "err", err)
		return
	}
	now := s.now()
	for _, t := range rs {
		last := t.I("last_slot")
		if last > now+26*3600 { // the clock was far ahead once
			last = now
			_, _ = s.a.DB.Run("UPDATE timers SET last_slot=? WHERE id=?", now, t.I("id"))
		}
		at := slot(t, now)
		if at == 0 || at <= last {
			continue
		}
		err := s.tx(func(db store, later func(func())) error {
			n, err := db.Changed("UPDATE timers SET last_slot=? WHERE id=? AND last_slot=? AND active=1", at, t.I("id"), t.I("last_slot"))
			if err != nil || n == 0 {
				return err
			}
			loc, _ := time.LoadLocation(t.S("zone"))
			when, note := time.Unix(at, 0).In(loc).Format("2 Jan 15:04"), ""
			switch {
			case at < now-lateness:
				note = when + ": skipped, the server was not running at that time"
			case db.Int("SELECT COUNT(*) FROM tasks WHERE timer_id=? AND status IN ('waiting','running','held')", t.I("id")) > 0:
				note = when + ": skipped, the task before is still open"
			default:
				id, err := s.add(db, later, t.I("workspace_id"), newTask{title: t.S("name"), text: t.S("text"), project: t.S("project"), agent: t.S("agent"), guide: t.I("guide"), priority: 1, timer: t.I("id"), user: t.I("created_by")})
				if asUser(err) {
					note = when + ": " + err.Error()
				} else if err != nil {
					return err
				} else {
					note = fmt.Sprintf("%s: task %d", when, id)
				}
			}
			_, err = db.Changed("UPDATE timers SET note=? WHERE id=?", note, t.I("id"))
			return err
		})
		if err != nil {
			slog.Error("schedule", "timer", t.I("id"), "err", err)
		}
	}
}

func (s *service) alarmModule() *platform.Resource {
	return &platform.Resource{Key: "alarms", Title: "Alarms", Singular: "alarm", Icon: "bell", Order: "name", Write: "manager",
		Desc: "Who is told what, and how. An alarm goes off once when a state begins, not again while it lasts. What was sent is on the page “Sent alarms”.",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "event", Label: "When", Type: "select", Options: []string{"waits", "stuck", "failed", "quiet", "ready", "clash", "cost", "away", "lost"}, Default: "waits", List: true, Help: "waits for an answer, stuck, failed, quiet, ready to look at, two agents on the same file, limit of cost, no contact with a machine, lost"},
			{Name: "way", Label: "How", Type: "select", Options: []string{"page", "mail", "webhook"}, Default: "page", List: true, Help: "page: a notice in the control room for everybody who may answer."},
			{Name: "target", Label: "To", Type: "text", List: true, Min: "manager", Help: "mail: the address of a member of this workspace. webhook: an address that begins with https://"},
			{Name: "secret", Label: "Key for the signature", Type: "secret", Help: "For webhooks, at least 16 letters. The header Gantry-Signature is made with it."},
			{Name: "project", Label: "Only for the project", Type: "text", List: true, Help: "Empty means all."},
			{Name: "active", Label: "On", Type: "bool", Default: "1", List: true},
		},
		Check: func(c *ctx, r Row) error {
			r["name"], r["target"], r["project"] = wire.Clean(r.S("name"), 100, false), strings.TrimSpace(r.S("target")), strings.TrimSpace(r.S("project"))
			if r.S("name") == "" {
				return userErr("Give the alarm a name.")
			}
			old, _ := s.a.DB.One("SELECT * FROM alarms WHERE id=? AND workspace_id=?", r.I("id"), c.WSID())
			switch r.S("way") {
			case "page":
				r["target"] = ""
			case "mail":
				a, err := mail.ParseAddress(r.S("target"))
				if err != nil || s.a.DB.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=? AND lower(u.email)=lower(?)", c.WSID(), a.Address) == 0 {
					return userErr("Mail goes only to members of this workspace. Write the address of one.")
				}
				r["target"] = a.Address
			case "webhook":
				u := r.S("target")
				if !strings.HasPrefix(u, "https://") && (!s.a.Cfg.AllowPrivateNet || !strings.HasPrefix(u, "http://")) {
					return userErr("The address of a webhook begins with https://")
				}
				moved := old != nil && old.S("target") != u
				if r["secret"] != nil && len(s.a.Open(r.S("secret"))) < 16 {
					return userErr("The key for the signature needs at least 16 letters.")
				}
				if r["secret"] == nil && (old == nil || old.S("secret") == "" || moved) {
					return userErr("Enter the key for the signature. It is asked for again when the address changes.")
				}
			}
			return nil
		}}
}

// starter puts the usual patterns into a new workspace.
func (s *service) starter(ws, owner int64) error {
	now := s.now()
	for _, p := range [][5]string{
		{"Yes or no in brackets", "waits", `[\[(][yY](es)?/[nN](o)?[\])]\s*[:?]?\s*$`, "total", "Write 3 files? [y/n] "},
		{"Question at the beginning", "waits", `(?i)^\W*(do you want|would you like|shall i|should i|may i|allow|approve|proceed|continue)\b.*\?`, "total", "Do you want to make this edit?"},
		{"Choice from a list", "waits", `^\s*[❯›>]\s*1[.)]\s`, "total", "❯ 1. Yes"},
		{"Press a key", "waits", `(?i)\b(press|hit)\b.*\b(enter|return|any key)\b`, "total", "Press Enter to continue"},
		{"Password", "waits", `(?i)\b(password|passphrase)\b[^:]*:\s*$`, "total", "Password for deploy:"},
		{"Limit of a service", "stuck", `(?i)\b(rate limit|too many requests|quota exceeded|usage limit)\b`, "total", "Error: rate limit reached"},
		{"Not signed in", "stuck", `(?i)\b((invalid|expired|missing) (api )?key|not (logged|signed) in|please (log|sign) in|unauthori[sz]ed)\b`, "total", "Please log in first"},
		{"No network", "stuck", `(?i)\b(connection refused|could not (connect|resolve)|network is unreachable|connection timed out)\b`, "total", "dial tcp: connection refused"},
		{"Cost", "cost", `(?i)\bcost\b\D{0,12}\$\s*([\d.,]*\d)`, "total", "cost: $0.0231"},
		{"Tokens in", "tokens_in", `(?i)([\d.,]*\d[km]?)\s*(?:tokens?\s*)?(?:in|input)\b`, "total", "tokens: 1,204 in, 310 out"},
		{"Tokens out", "tokens_out", `(?i)([\d.,]*\d[km]?)\s*(?:tokens?\s*)?(?:out|output)\b`, "total", "tokens: 1,204 in, 310 out"},
	} {
		if _, err := s.a.DB.Insert("patterns", Row{"workspace_id": ws, "created_by": owner, "name": p[0], "kind": p[1], "pattern": p[2], "how": p[3], "sample": p[4], "active": 1, "created_at": now, "updated_at": now}); err != nil {
			return err
		}
	}
	for _, x := range [][2]string{{"Somebody has to answer", "waits"}, {"Two agents on one file", "clash"}} {
		if _, err := s.a.DB.Insert("alarms", Row{"workspace_id": ws, "created_by": owner, "name": x[0], "event": x[1], "way": "page", "active": 1, "created_at": now, "updated_at": now}); err != nil {
			return err
		}
	}
	return nil
}
