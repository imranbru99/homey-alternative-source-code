package app

import (
	"fmt"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// names finds the people behind entries once per page.
type names map[int64]string

func (s *service) person(c *ctx, n names, id int64) string {
	if v, ok := n[id]; ok {
		return v
	}
	r, _ := s.a.DB.One("SELECT u.name FROM users u JOIN members m ON m.user_id=u.id WHERE u.id=? AND m.workspace_id=?", id, c.WSID())
	n[id] = "Somebody who has left"
	if r != nil {
		n[id] = r.S("name")
	}
	return n[id]
}

// because writes in one sentence why something happened.
func (s *service) because(c *ctx, n names, m Row) string {
	x := fromJSON[flow.Cause](m.S("cause"))
	switch x.Kind {
	case "person":
		if m.S("kind") == "presence" {
			return "They said so themselves."
		}
		if x.Text == "pretend" {
			return s.person(c, n, x.User) + " entered this value by hand."
		}
		return s.person(c, n, x.User) + " did this by hand."
	case "guest":
		return "Through the guest link “" + x.Text + "”."
	case "key":
		return "A program with the API key of " + s.person(c, n, x.User) + "."
	case "flow":
		if r, _ := s.a.DB.One("SELECT name FROM flows WHERE id=? AND workspace_id=?", x.Flow, c.WSID()); r != nil {
			return "The flow “" + r.S("name") + "”."
		}
		if r, _ := s.a.DB.One("SELECT name FROM runs WHERE id=? AND workspace_id=?", x.Run, c.WSID()); r != nil {
			return "The flow “" + r.S("name") + "”, which has since been removed."
		}
		return "A flow that has since been removed."
	case "device":
		if x.Text == "simulated" {
			return "The simulated home."
		}
		return "The device reported this itself."
	}
	return ""
}

func (s *service) moments(c *ctx, h *flow.Home, where string, args []any, n int) ([]Row, error) {
	rs, err := s.a.DB.All("SELECT * FROM moments WHERE workspace_id=? AND "+where+" ORDER BY at DESC,id DESC LIMIT ?", append(append([]any{c.WSID()}, args...), n)...)
	if err != nil {
		return nil, err
	}
	who := names{}
	last := ""
	for _, r := range rs {
		t := time.UnixMilli(r.I("at")).In(h.Loc)
		r["Clock"], r["Because"] = t.Format("15:04:05"), s.because(c, who, r)
		if d := t.Format("Monday, 2 January"); d != last {
			r["Day"], last = d, d
		}
		r["Icon"] = map[string]string{"mode": "home", "presence": "users", "guard": "shield", "failed": "help", "cut": "bolt", "say": "bell", "late": "clock"}[r.S("kind")]
		if x := h.Devs[r.I("device_id")]; x != nil && r.S("kind") == "change" {
			r["Icon"] = flow.KindOf(x.Kind).Icon
		}
	}
	return rs, nil
}

func decorate(h *flow.Home, r Row) {
	x := fromJSON[flow.Cause](r.S("cause"))
	r["At"], r["Clock"] = r.I("began")/1000, time.UnixMilli(r.I("began")).In(h.Loc).Format("Mon 2 Jan 15:04:05")
	r["Because"] = x.Text
	r["Moment"] = x.Moment
	r["Late"] = x.Late
	if r.I("ended") > 0 {
		r["Took"] = flow.Span(int(max(1, (r.I("ended")-r.I("began")+500)/1000)))
	}
	if x.Late > 120 {
		r["LateText"] = flow.Span(x.Late / 60 * 60)
	}
}

func (s *service) linePages() {
	a := s.a
	a.Member("GET /app/timeline", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		where, args := "1=1", []any{}
		dev, fl, kind := Row{"n": c.F("device")}.I("n"), Row{"n": c.F("flow")}.I("n"), c.F("kind")
		if dev > 0 {
			where, args = where+" AND device_id=?", append(args, dev)
		}
		if fl > 0 {
			where, args = where+" AND flow_id=?", append(args, fl)
		}
		switch kind {
		case "flow":
			where += " AND kind='change' AND flow_id>0"
		case "person":
			where += " AND (kind='presence' OR json_extract(cause,'$.kind') IN('person','guest','key'))"
		case "problem":
			where += " AND kind IN('guard','failed','cut','late')"
		case "all":
		default:
			kind = ""
			if dev == 0 {
				where += " AND NOT (kind='change' AND prop IN('power','lux','humidity','temperature'))"
			}
		}
		day := c.F("day")
		if day != "" {
			d, err := s.dayOf(c.WSID(), day, h)
			if err != nil {
				return err
			}
			where, args = where+" AND at>=? AND at<?", append(args, flow.DayStart(d, h.Loc, 0).UnixMilli(), flow.DayStart(d, h.Loc, 1).UnixMilli())
		}
		if b := (Row{"n": c.F("before")}).I("n"); b > 0 {
			where, args = where+" AND at<?", append(args, b)
		}
		ms, err := s.moments(c, h, where, args, 81)
		if err != nil {
			return err
		}
		more := int64(0)
		if len(ms) > 80 {
			ms = ms[:80]
			more = ms[79].I("at")
		}
		fs, _ := a.DB.All("SELECT id,name FROM flows WHERE workspace_id=? ORDER BY name", c.WSID())
		return c.Render("timeline", Row{"Title": "Timeline", "Rows": ms, "Flows": fs, "Devices": catalog(h)["devices"], "Dev": dev, "Flow": fl, "Kind": kind, "Day": day, "More": more, "Today": time.Now().In(h.Loc).Format("2006-01-02")})
	})
	a.Member("GET /app/timeline/{id}", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		m, err := a.Record("moments", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		chain := s.why(c, h, m)
		return c.Render("why", Row{"Title": "Why did this happen?", "M": m, "Chain": chain})
	})
	a.Member("GET /app/history/{id}", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		r, err := a.Record("runs", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		decorate(h, r)
		st, err := a.DB.All("SELECT * FROM steps WHERE run_id=? ORDER BY id LIMIT 500", r.I("id"))
		if err != nil {
			return err
		}
		for _, x := range st {
			x["Clock"] = time.UnixMilli(x.I("at")).In(h.Loc).Format("15:04:05")
		}
		ms, err := s.moments(c, h, "run_id=?", []any{r.I("id")}, 60)
		if err != nil {
			return err
		}
		return c.Render("run", Row{"Title": r.S("name"), "R": r, "Steps": st, "Moments": ms, "Exists": a.DB.Int("SELECT COUNT(*) FROM flows WHERE id=? AND workspace_id=?", r.I("flow_id"), c.WSID())})
	})
}

// why follows a change back to its beginning: the card, the run, what started it, and what caused that.
func (s *service) why(c *ctx, h *flow.Home, m Row) []Row {
	out, who := []Row{}, names{}
	clock := func(ms int64) string { return time.UnixMilli(ms).In(h.Loc).Format("15:04:05") }
	add := func(at int64, title, text, href string) {
		out = append(out, Row{"Clock": clock(at), "Title": title, "Text": text, "Href": href})
	}
	for range 8 {
		x := fromJSON[flow.Cause](m.S("cause"))
		add(m.I("at"), m.S("text"), "", "")
		if x.Kind != "flow" {
			out[len(out)-1]["Text"] = s.because(c, who, m)
			break
		}
		r, _ := s.a.DB.One("SELECT * FROM runs WHERE id=? AND workspace_id=?", x.Run, c.WSID())
		if r == nil {
			out[len(out)-1]["Text"] = s.because(c, who, m)
			break
		}
		if x.Card != "" {
			card := ""
			v, _ := s.a.DB.One("SELECT v.doc FROM versions v JOIN flows f ON f.id=v.flow_id WHERE f.workspace_id=? AND v.flow_id=? AND v.n=?", c.WSID(), r.I("flow_id"), r.I("version"))
			d := fromJSON[flow.Doc](v.S("doc"))
			d.Each(func(place string, k *flow.Card) {
				if k.ID == x.Card && place == "then" {
					card = sentence(h.Does(k))
				}
			})
			if card == "" {
				if st, _ := s.a.DB.One("SELECT text FROM steps WHERE run_id=? AND card=? ORDER BY id LIMIT 1", r.I("id"), x.Card); st != nil {
					card = st.S("text")
				}
			}
			add(m.I("at"), "A card asked for it", card, fmt.Sprintf("/app/flows/%d", r.I("flow_id")))
		}
		rc := fromJSON[flow.Cause](r.S("cause"))
		add(r.I("began"), fmt.Sprintf("“%s” had started (version %d)", r.S("name"), r.I("version")), "Because "+rc.Text+".", fmt.Sprintf("/app/history/%d", r.I("id")))
		if rc.Kind == "person" || rc.Kind == "key" {
			add(r.I("began"), s.person(c, who, rc.User)+" started it", "", "")
			break
		}
		if rc.Moment == 0 {
			if rc.Kind == "clock" {
				add(r.I("began"), "The clock of the home", "", "")
			}
			break
		}
		n, _ := s.a.DB.One("SELECT * FROM moments WHERE id=? AND workspace_id=?", rc.Moment, c.WSID())
		if n == nil {
			break
		}
		m = n
	}
	return out
}

var _ = platform.Now
