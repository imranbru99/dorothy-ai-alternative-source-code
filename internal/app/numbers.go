package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
)

// span writes a time in words.
func span(sec int64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", (sec+30)/60)
	case sec < 48*3600:
		return fmt.Sprintf("%d h %02d min", sec/3600, sec%3600/60)
	}
	return fmt.Sprintf("%d days", sec/86400)
}

// waited adds up how long agents stood in a state, from the marks.
func waited(db reader, ws, since, now int64, state string) (map[int64]int64, error) {
	rs, err := db.All("SELECT k.lane_id,k.text,k.at,COALESCE((SELECT MIN(n.at) FROM marks n WHERE n.lane_id=k.lane_id AND n.kind='state' AND n.id>k.id),CASE l.ended_at WHEN 0 THEN ? ELSE l.ended_at END) AS until FROM marks k JOIN lanes l ON l.id=k.lane_id WHERE l.workspace_id=? AND l.created_at>=? AND k.kind='state' AND k.text=?", now, ws, since, state)
	out := map[int64]int64{}
	for _, r := range rs {
		out[r.I("lane_id")] += max(0, r.I("until")-r.I("at"))
	}
	return out, err
}

func (s *service) numberRoutes() {
	a := s.a
	a.Member("GET /app/numbers", "viewer", func(c *ctx) error {
		days := int64(30)
		if c.F("days") == "7" || c.F("days") == "90" {
			days = Row{"v": c.F("days")}.I("v")
		}
		now := s.now()
		since := now - days*86400
		rs, err := a.DB.All("SELECT id,agent,project,state,status,verdict,cost,tokens_in,tokens_out,created_at,started_at,ended_at FROM lanes WHERE workspace_id=? AND created_at>=? ORDER BY id LIMIT 20000", c.WSID(), since)
		if err != nil {
			return err
		}
		wait, err := waited(a.DB, c.WSID(), since, now, "waits")
		if err != nil {
			return err
		}
		type sums struct {
			name                      string
			n, ended, ok, merged, bad int64
			cost, wait                int64
			lasted                    []int64
		}
		add := func(m map[string]*sums, k string, l Row) {
			x := m[k]
			if x == nil {
				x = &sums{name: k}
				m[k] = x
			}
			x.n++
			x.cost += l.I("cost")
			x.wait += wait[l.I("id")]
			if l.S("status") == "ended" {
				x.ended++
				if l.I("started_at") > 0 {
					x.lasted = append(x.lasted, l.I("ended_at")-l.I("started_at"))
				}
				if l.S("state") == "ended" {
					x.ok++
				} else {
					x.bad++
				}
			}
			if l.S("verdict") == "merged" {
				x.merged++
			}
		}
		agents, projects, all := map[string]*sums{}, map[string]*sums{}, map[string]*sums{}
		perDay := map[string]int64{}
		for _, l := range rs {
			add(agents, l.S("agent"), l)
			add(projects, l.S("project"), l)
			add(all, "all", l)
			perDay[time.Unix(l.I("created_at"), 0).UTC().Format("2006-01-02")]++
		}
		rows := func(m map[string]*sums) []Row {
			out := []Row{}
			for _, x := range m {
				slices.Sort(x.lasted)
				r := Row{"Name": x.name, "N": x.n, "OK": x.ok, "Bad": x.bad, "Merged": x.merged, "Cost": coins(x.cost), "Wait": span(x.wait), "Each": "–", "Mid": "–"}
				if x.merged > 0 {
					r["Each"] = coins(x.cost / x.merged)
				}
				if len(x.lasted) > 0 {
					r["Mid"] = span(x.lasted[len(x.lasted)/2])
				}
				out = append(out, r)
			}
			slices.SortFunc(out, func(a, b Row) int {
				if a.I("N") != b.I("N") {
					return int(b.I("N") - a.I("N"))
				}
				if a.S("Name") < b.S("Name") {
					return -1
				}
				return 1
			})
			return out
		}
		pts := []platform.Point{}
		for i := min(days, 30) - 1; i >= 0; i-- {
			d := time.Unix(now-i*86400, 0).UTC()
			label := ""
			if i%5 == 0 || days == 7 {
				label = d.Format("2 Jan")
			}
			pts = append(pts, platform.Point{Label: label, N: perDay[d.Format("2006-01-02")]})
		}
		sum := Row{"N": int64(0), "Merged": int64(0), "Cost": coins(0), "Wait": span(0), "Each": "–"}
		if t := rows(all); len(t) > 0 {
			sum = t[0]
		}
		return c.Render("numbers", Row{"Title": "Numbers", "Days": days, "Sum": sum, "Agents": rows(agents), "Projects": rows(projects), "Points": pts})
	})
	a.Member("GET /app/rules", "viewer", func(c *ctx) error {
		return c.Render("rules", Row{"Title": "States and limits", "States": states, "P": s.prefs(a.DB, c.WSID())})
	})
	a.Member("POST /app/rules", "manager", func(c *ctx) error {
		q, k := Row{"v": c.F("quiet")}.I("v"), Row{"v": c.F("keep")}.I("v")
		if q < 1 || q > 600 || k < 1 || k > 3650 {
			return userErr("Minutes: 1 to 600. Days: 1 to 3650.")
		}
		if _, err := a.DB.Run("INSERT INTO prefs(workspace_id,quiet,keep_days) VALUES(?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET quiet=excluded.quiet,keep_days=excluded.keep_days", c.WSID(), q, k); err != nil {
			return err
		}
		c.Audit("rules.update", fmt.Sprintf("%d minutes, %d days", q, k))
		return c.Go("/app/rules", "Saved.")
	})
}
