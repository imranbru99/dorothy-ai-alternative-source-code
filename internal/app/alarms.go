package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/agent"
)

// alarm writes down who has to be told. Nothing is sent inside of the transaction.
func (s *service) alarm(db store, later func(func()), ws int64, event string, l Row, text string) error {
	rs, err := db.All("SELECT * FROM alarms WHERE workspace_id=? AND event=? AND active=1", ws, event)
	if err != nil {
		return err
	}
	for _, a := range rs {
		if a.S("project") != "" && l.I("id") > 0 && a.S("project") != l.S("project") {
			continue
		}
		body := Row{"event": event, "text": text, "at": s.now(), "agent": l.I("id"), "name": l.S("agent"), "project": l.S("project"), "title": l.S("title"), "url": s.a.Cfg.BaseURL + laneHref(l.I("id"))}
		if l.I("id") == 0 {
			body["url"] = s.a.Cfg.BaseURL + "/app/machines"
		}
		if _, err := db.Insert("calls", Row{"workspace_id": ws, "alarm_id": a.I("id"), "name": a.S("name"), "way": a.S("way"), "kind": event, "lane_id": l.I("id"), "body": js(body), "next_at": s.now(), "created_at": s.now()}); err != nil {
			return err
		}
	}
	if len(rs) > 0 {
		later(func() { go s.deliver() })
	}
	return nil
}

var waits = []int64{60, 300, 1800}

// deliver sends what is due. Webhooks are tried four times.
func (s *service) deliver() {
	if s.bg.Err() != nil || !s.calls.TryLock() {
		return
	}
	defer s.calls.Unlock()
	rs, err := s.a.DB.All("SELECT * FROM calls WHERE status='open' AND next_at<=? ORDER BY id LIMIT 50", s.now())
	if err != nil {
		slog.Error("alarms", "err", err)
		return
	}
	for _, r := range rs {
		// counted before it is sent, so that a fall in between does not send without end
		if _, err := s.a.DB.Run("UPDATE calls SET tries=tries+1,next_at=? WHERE id=?", s.now()+waits[min(int(r.I("tries")), len(waits)-1)], r.I("id")); err != nil {
			return
		}
		status, note := s.send(r)
		if status == "open" && r.I("tries")+1 > int64(len(waits)) {
			status = "failed"
		}
		if _, err := s.a.DB.Run("UPDATE calls SET status=?,note=? WHERE id=?", status, note, r.I("id")); err != nil {
			slog.Error("alarms", "err", err)
			return
		}
	}
}

func (s *service) send(r Row) (status, note string) {
	b, ws := unjs[Row](r.S("body")), r.I("workspace_id")
	a, err := s.a.DB.One("SELECT * FROM alarms WHERE id=? AND workspace_id=? AND active=1", r.I("alarm_id"), ws)
	if err != nil {
		return "open", "The database did not answer."
	}
	if a == nil {
		return "failed", "The alarm was deleted or switched off."
	}
	href := b.S("url")[len(s.a.Cfg.BaseURL):]
	switch a.S("way") {
	case "page":
		s.a.NotifyWorkspace(ws, "editor", b.S("text"), href)
		return "sent", ""
	case "mail":
		// the person may have left since
		if s.a.DB.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND lower(u.email)=lower(?)", ws, a.S("target")) == 0 {
			return "failed", "This person is not a member any more."
		}
		s.a.Mail(a.S("target"), b.S("text"), b.S("text")+"\n\nProject: "+b.S("project")+"\n"+b.S("url")+"\n\nThis alarm is called “"+a.S("name")+"”. A manager can change it in the control room.")
		return "sent", ""
	}
	q, err := http.NewRequestWithContext(s.bg, "POST", a.S("target"), bytes.NewReader([]byte(r.S("body"))))
	if err != nil {
		return "failed", "The address cannot be used."
	}
	at := fmt.Sprint(s.now())
	h := hmac.New(sha256.New, []byte(s.a.Open(a.S("secret"))))
	h.Write([]byte(at + "." + r.S("body")))
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Gantry-Signature", "t="+at+",v1="+hex.EncodeToString(h.Sum(nil)))
	q.Header.Set("Gantry-Delivery", r.S("id"))
	p, err := agent.ModelClient(s.a.Cfg.AllowPrivateNet, 10*time.Second).Do(q)
	if err != nil {
		return "open", "The address was not reached."
	}
	defer p.Body.Close()
	_, _ = io.CopyN(io.Discard, p.Body, 64<<10)
	if p.StatusCode/100 != 2 {
		return "open", fmt.Sprintf("The address answered with %d.", p.StatusCode)
	}
	return "sent", ""
}

func (s *service) alarmRoutes() {
	s.a.Member("GET /app/calls", "manager", func(c *ctx) error {
		rs, err := s.a.DB.All("SELECT * FROM calls WHERE workspace_id=? ORDER BY id DESC LIMIT 100", c.WSID())
		if err != nil {
			return err
		}
		for _, r := range rs {
			r["text"] = unjs[Row](r.S("body")).S("text")
		}
		return c.Render("calls", Row{"Title": "Sent alarms", "Rows": rs})
	})
}
