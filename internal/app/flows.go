package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// problems is an answer to a flow that cannot be saved.
type problems []flow.Problem

func (p problems) Error() string { return p[0].Text }

// who stands behind a change.
type who struct {
	uid    int64
	origin string // person, model, file, key
}

// saveFlow is the only way in which a flow gets into the database: for the board, the API, a file and a model.
func (h *house) saveFlow(id int64, name, note string, d *flow.Doc, base int64, by who, what string) (int64, error) {
	name = flow.Clean(name, 80)
	if name == "" {
		return 0, platform.UserError("Give the flow a name.")
	}
	note = strings.TrimSpace(platform.Trunc(500, strings.ToValidUTF8(note, "")))
	flow.Tidy(d)
	if p := flow.Check(d, h.m.Home); len(p) > 0 {
		return 0, problems(p)
	}
	now := platform.Now()
	if id == 0 {
		if lim := h.limit("flows"); lim >= 0 && h.tx().Int("SELECT COUNT(*) FROM flows WHERE workspace_id=?", h.ws) >= lim {
			return 0, platform.UserError(fmt.Sprintf("Your plan includes %d flows. Upgrade to add more.", lim))
		}
		id = h.insert("flows", Row{"workspace_id": h.ws, "name": name, "note": note, "doc": toJSON(d), "origin": by.origin, "unread": by.origin == "model", "created_by": by.uid, "created_at": now, "updated_at": now})
		h.insert("versions", Row{"flow_id": id, "n": 1, "name": name, "doc": toJSON(d), "note": what, "user_id": by.uid, "created_at": now})
		return id, h.again()
	}
	f, err := h.tx().One("SELECT * FROM flows WHERE id=? AND workspace_id=?", id, h.ws)
	if err != nil {
		return 0, err
	}
	if f == nil {
		return 0, platform.ErrNotFound
	}
	if base != 0 && base != f.I("version") {
		return 0, platform.UserError(fmt.Sprintf("Somebody else has saved version %d in the meantime. Open the flow again to see it. Your cards are still on this page.", f.I("version")))
	}
	if f.S("doc") == toJSON(d) {
		h.run("UPDATE flows SET name=?,note=? WHERE id=?", name, note, id)
		return id, h.again()
	}
	n := f.I("version") + 1
	need, allow := d.Sensitive(h.m.Home), []int64{}
	for _, x := range fromJSON[[]int64](f.S("allow")) {
		if slices.Contains(need, x) {
			allow = append(allow, x)
		}
	}
	status, why := f.S("status"), f.S("why")
	if status == "on" && len(allow) < len(need) {
		status, why = "off", "The new version moves a sensitive device. A manager has to permit that first."
	}
	mem := fromJSON[memory](f.S("memory"))
	mem.Latch = nil // the new cards look at the home as it is now and start with the next change
	h.save()
	h.run("UPDATE flows SET name=?,note=?,doc=?,version=?,allow=?,status=?,why=?,memory=?,skip='',updated_at=? WHERE id=?", name, note, toJSON(d), n, toJSON(allow), status, why, toJSON(mem), now, id)
	h.insert("versions", Row{"flow_id": id, "n": n, "name": name, "doc": toJSON(d), "note": what, "user_id": by.uid, "created_at": now})
	return id, h.reload()
}

// reload reads the home again without saving the flows, which were just written.
func (h *house) reload() error {
	for _, f := range h.m.Flows {
		f.Changed = false
	}
	return h.again()
}

func (h *house) limit(k string) int64 {
	if w, _ := h.tx().One("SELECT * FROM workspaces WHERE id=?", h.ws); w != nil {
		return h.s.a.PlanOf(w).Limits[k]
	}
	return 0
}

// turn switches a flow on or off.
func (h *house) turn(id int64, on, read bool) error {
	f, err := h.tx().One("SELECT * FROM flows WHERE id=? AND workspace_id=?", id, h.ws)
	if err != nil {
		return err
	}
	if f == nil {
		return platform.ErrNotFound
	}
	h.advance(time.Now())
	h.save()
	mem := fromJSON[memory](f.S("memory"))
	if !on {
		h.m.Stop(id, "switched off")
		h.run("UPDATE flows SET status='off',why='' WHERE id=?", id)
		return h.reload()
	}
	d := fromJSON[flow.Doc](f.S("doc"))
	if p := flow.Check(&d, h.m.Home); len(p) > 0 {
		return platform.UserError("This flow needs attention first. " + p[0].Text)
	}
	if f.B("unread") && !read {
		return platform.UserError("A language model wrote this flow. Read it on its page and confirm that, then switch it on there.")
	}
	allow := fromJSON[[]int64](f.S("allow"))
	for _, x := range d.Sensitive(h.m.Home) {
		if !slices.Contains(allow, x) {
			return platform.UserError("This flow moves " + h.m.Called(x) + ". A manager has to permit that first.")
		}
	}
	mem.Latch, mem.Starts = nil, nil
	h.run("UPDATE flows SET status='on',why='',unread=0,memory=? WHERE id=?", toJSON(mem), id)
	return h.reload()
}

type board struct {
	ID   int64     `json:"id"`
	Base int64     `json:"base"`
	Name string    `json:"name"`
	Note string    `json:"note"`
	What string    `json:"what"`
	Flow *flow.Doc `json:"flow"`
}

func readBoard(c *ctx) (*board, error) {
	b := &board{}
	raw, err := io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, 300_000))
	if err != nil || json.Unmarshal(raw, b) != nil || b.Flow == nil {
		return nil, platform.UserError("The flow could not be read.")
	}
	return b, nil
}

func answer(c *ctx, err error) error {
	var p problems
	var u platform.UserError
	switch {
	case errors.As(err, &p):
		return c.JSON(422, Row{"error": p[0].Text, "problems": p})
	case errors.As(err, &u):
		return c.JSON(422, Row{"error": u.Error()})
	case errors.Is(err, platform.ErrNotFound):
		return c.JSON(404, Row{"error": "This flow does not exist any more."})
	}
	return err
}

// catalog tells the board which devices, people and kinds there are.
func catalog(h *flow.Home) Row {
	ds, ps := []Row{}, []Row{}
	for _, x := range h.Devs {
		ds = append(ds, Row{"id": x.ID, "name": x.Name, "room": x.Room, "kind": x.Kind})
	}
	slices.SortFunc(ds, func(a, b Row) int {
		return strings.Compare(a.S("room")+"\x00"+a.S("name"), b.S("room")+"\x00"+b.S("name"))
	})
	for id, p := range h.People {
		if p.Named {
			ps = append(ps, Row{"id": id, "name": p.Name})
		}
	}
	slices.SortFunc(ps, func(a, b Row) int { return strings.Compare(a.S("name"), b.S("name")) })
	ks := map[string]any{}
	for _, k := range flow.Kinds {
		props := []Row{}
		for _, p := range k.Props {
			props = append(props, Row{"name": p.Name, "label": p.Label, "type": p.Type, "min": p.Min, "max": p.Max, "unit": p.Unit, "on": p.On, "off": p.Off, "set": p.Set})
		}
		ks[k.Key] = Row{"label": k.Label, "props": props, "sensitive": k.Sensitive}
	}
	return Row{"devices": ds, "people": ps, "kinds": ks, "placed": h.Placed, "currency": h.Currency}
}

func (s *service) flow(c *ctx) (Row, *flow.Doc, *flow.Home, error) {
	f, err := s.a.Record("flows", c.WSID(), c.ID("id"))
	if err != nil {
		return nil, nil, nil, err
	}
	h, _, err := readHome(s.a.DB, c.WSID())
	d := fromJSON[flow.Doc](f.S("doc"))
	return f, &d, h, err
}

func (s *service) flowPages() {
	a := s.a
	a.Member("GET /app/flows", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT f.*,(SELECT COUNT(*) FROM runs r WHERE r.flow_id=f.id AND r.began>?) AS day,(SELECT COUNT(*) FROM runs r WHERE r.flow_id=f.id AND r.status='open') AS open FROM flows f WHERE f.workspace_id=? ORDER BY f.name COLLATE NOCASE", time.Now().Add(-24*time.Hour).UnixMilli(), c.WSID())
		if err != nil {
			return err
		}
		bad := map[int64]string{}
		cl := h.Clashes(flowsOf(fs), false)
		for _, x := range cl {
			for _, id := range x.Flows {
				bad[id] = x.Kind
			}
		}
		for _, f := range fs {
			d := fromJSON[flow.Doc](f.S("doc"))
			ls := h.Read(&d)
			f["Start"] = strings.TrimSuffix(ls[0].Text, ":")
			f["Rest"] = readRest(ls)
			f["Clash"] = bad[f.I("id")]
			f["Ran"] = f.I("ran_at") / 1000
		}
		return c.Render("flows", Row{"Title": "Flows", "Rows": fs, "Clashes": len(cl), "Limit": a.PlanOf(c.WS).Limits["flows"], "Model": s.model(c.WS).Ready()})
	})
	a.Member("GET /app/board", "editor", func(c *ctx) error { return s.boardPage(c, nil, &flow.Doc{}) })
	a.Member("GET /app/flows/{id}/board", "editor", func(c *ctx) error {
		f, d, _, err := s.flow(c)
		if err != nil {
			return err
		}
		return s.boardPage(c, f, d)
	})
	a.Member("GET /app/flows/{id}", "viewer", func(c *ctx) error {
		f, d, h, err := s.flow(c)
		if err != nil {
			return err
		}
		rs, err := a.DB.All("SELECT * FROM runs WHERE flow_id=? ORDER BY id DESC LIMIT 12", f.I("id"))
		if err != nil {
			return err
		}
		for _, r := range rs {
			decorate(h, r)
		}
		all, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		others := flowsOf(all)
		for _, o := range others {
			o.On = o.On || o.ID == f.I("id")
		}
		cl := []flow.Clash{}
		for _, x := range h.Clashes(others, false) {
			if slices.Contains(x.Flows, f.I("id")) {
				cl = append(cl, x)
			}
		}
		allow, need, missing := fromJSON[[]int64](f.S("allow")), []Row{}, false
		for _, x := range d.Sensitive(h) {
			ok := slices.Contains(allow, x)
			missing = missing || !ok
			need = append(need, Row{"id": x, "Name": h.Devs[x].Name, "Ok": ok})
		}
		vars := []Row{}
		for k, v := range fromJSON[memory](f.S("memory")).Vars {
			vars = append(vars, Row{"Name": k, "Val": flow.Number(v)})
		}
		slices.SortFunc(vars, func(a, b Row) int { return strings.Compare(a.S("Name"), b.S("Name")) })
		next := []string{}
		if f.S("status") == "on" {
			for _, t := range h.Due(d, time.Now(), time.Now().Add(48*time.Hour)) {
				if len(next) < 3 {
					next = append(next, t.In(h.Loc).Format("Mon 15:04"))
				}
			}
		}
		return c.Render("flow", Row{"Title": f.S("name"), "F": f, "Cards": s.cards(h, d), "Read": h.Read(d), "Runs": rs, "Clashes": cl, "Need": need, "Missing": missing, "Vars": vars, "Next": next, "Versions": a.DB.Int("SELECT COUNT(*) FROM versions WHERE flow_id=?", f.I("id")), "SkipAt": f.I("skip_at") / 1000, "Yesterday": time.Now().In(h.Loc).AddDate(0, 0, -1).Format("2006-01-02")})
	})
	a.Member("POST /app/flows/save", "editor", func(c *ctx) error {
		b, err := readBoard(c)
		if err != nil {
			return answer(c, err)
		}
		id := int64(0)
		if err := s.with(c.WSID(), func(h *house) (err error) {
			id, err = h.saveFlow(b.ID, b.Name, b.Note, b.Flow, b.Base, who{c.UID(), "person"}, flow.Clean(b.What, 120))
			return err
		}); err != nil {
			return answer(c, err)
		}
		c.Audit("flow.save", flow.Clean(b.Name, 80))
		return c.JSON(200, Row{"id": id, "href": fmt.Sprintf("/app/flows/%d", id)})
	})
	a.Member("POST /app/flows/read", "editor", func(c *ctx) error {
		b, err := readBoard(c)
		if err != nil {
			return answer(c, err)
		}
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		flow.Tidy(b.Flow)
		n := 0
		b.Flow.Each(func(string, *flow.Card) { n++ })
		if n > flow.MostCards {
			return c.JSON(200, Row{"flow": b.Flow, "read": []flow.Line{}, "problems": flow.Check(b.Flow, h), "clashes": []string{}})
		}
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=? AND status='on' AND id<>?", c.WSID(), b.ID)
		if err != nil {
			return err
		}
		me := &flow.Flow{ID: 1 << 60, Name: b.Name, Doc: b.Flow, On: true}
		if me.Name = flow.Clean(b.Name, 80); me.Name == "" {
			me.Name = "This flow"
		}
		cl := []string{}
		ps := flow.Check(b.Flow, h)
		if len(ps) == 0 {
			for _, x := range h.Clashes(append(flowsOf(fs), me), false) {
				if slices.Contains(x.Flows, me.ID) {
					cl = append(cl, x.Text)
				}
			}
		}
		return c.JSON(200, Row{"flow": b.Flow, "read": h.Read(b.Flow), "problems": ps, "clashes": cl})
	})
	a.Member("POST /app/flows/{id}/turn", "editor", func(c *ctx) error {
		on := c.F("on") == "1"
		if err := s.with(c.WSID(), func(h *house) error { return h.turn(c.ID("id"), on, c.F("read") == "1") }); err != nil {
			return err
		}
		c.Audit("flow.turn", fmt.Sprintf("%d %s", c.ID("id"), map[bool]string{true: "on", false: "off"}[on]))
		msg := "Switched off. Runs that were still going have ended."
		if on {
			msg = "Switched on. It starts with the next change, not because of what is already so."
		}
		return c.Go(back(c, fmt.Sprintf("/app/flows/%d", c.ID("id"))), msg)
	})
	a.Member("POST /app/flows/{id}/run", "editor", func(c *ctx) error {
		if err := s.with(c.WSID(), func(h *house) error { return h.byHand(c.ID("id"), flow.Cause{Kind: "person", User: c.UID()}) }); err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/flows/%d", c.ID("id")), "Started by hand. Its conditions and limits still hold.")
	})
	a.Member("POST /app/flows/{id}/allow", "manager", func(c *ctx) error {
		_ = c.R.ParseForm()
		ids := c.R.Form["device"]
		if err := s.with(c.WSID(), func(h *house) error {
			f, err := h.tx().One("SELECT * FROM flows WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
			if err != nil {
				return err
			}
			if f == nil {
				return platform.ErrNotFound
			}
			d := fromJSON[flow.Doc](f.S("doc"))
			allow := []int64{}
			for _, x := range d.Sensitive(h.m.Home) {
				if slices.Contains(ids, fmt.Sprint(x)) {
					allow = append(allow, x)
				}
			}
			for _, r := range h.m.Runs {
				if r.Flow == f.I("id") { // a permission that is taken back counts at once
					r.Allow = slices.DeleteFunc(slices.Clone(r.Allow), func(x int64) bool { return !slices.Contains(allow, x) })
					h.runs[r] = true
				}
			}
			h.run("UPDATE flows SET allow=? WHERE id=?", toJSON(allow), f.I("id"))
			if len(allow) < len(d.Sensitive(h.m.Home)) && f.S("status") == "on" {
				h.run("UPDATE flows SET status='off',why='A permission was taken back.' WHERE id=?", f.I("id"))
			}
			return h.again()
		}); err != nil {
			return err
		}
		c.Audit("flow.allow", fmt.Sprintf("%d: %d devices", c.ID("id"), len(ids)))
		return c.Go(fmt.Sprintf("/app/flows/%d", c.ID("id")), "Permission saved.")
	})
	a.Member("POST /app/flows/{id}/catch", "editor", func(c *ctx) error {
		if _, err := a.Record("flows", c.WSID(), c.ID("id")); err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE flows SET catch=? WHERE id=?", c.F("catch") == "1", c.ID("id")); err != nil {
			return err
		}
		s.forget(c.WSID())
		return c.Go(fmt.Sprintf("/app/flows/%d", c.ID("id")), "Saved.")
	})
	a.Member("POST /app/flows/{id}/remove", "editor", func(c *ctx) error {
		f, err := a.Record("flows", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.m.Stop(f.I("id"), "flow removed")
			h.save()
			h.run("DELETE FROM flows WHERE id=?", f.I("id"))
			return h.again()
		}); err != nil {
			return err
		}
		c.Audit("flow.remove", f.S("name"))
		return c.Go("/app/flows", "The flow is gone. Its past runs stay in the timeline.")
	})
	a.Member("GET /app/flows/{id}/versions", "viewer", func(c *ctx) error {
		f, _, h, err := s.flow(c)
		if err != nil {
			return err
		}
		vs, err := a.DB.All("SELECT v.*,COALESCE(u.name,'') AS person FROM versions v LEFT JOIN users u ON u.id=v.user_id WHERE v.flow_id=? ORDER BY v.n DESC", f.I("id"))
		if err != nil {
			return err
		}
		for i, v := range vs {
			d := fromJSON[flow.Doc](v.S("doc"))
			old := map[string]int{}
			if i+1 < len(vs) {
				p := fromJSON[flow.Doc](vs[i+1].S("doc"))
				for _, l := range h.Read(&p) {
					old[l.Text]++
				}
			}
			out := []Row{}
			for _, l := range h.Read(&d) {
				isNew := i+1 < len(vs) && old[l.Text] == 0
				old[l.Text]--
				out = append(out, Row{"Deep": l.Deep, "Text": l.Text, "New": isNew})
			}
			gone := []string{}
			if i+1 < len(vs) {
				p := fromJSON[flow.Doc](vs[i+1].S("doc"))
				for _, l := range h.Read(&p) {
					if old[l.Text] > 0 {
						gone = append(gone, l.Text)
						old[l.Text]--
					}
				}
			}
			v["Lines"], v["Gone"] = out, gone
		}
		return c.Render("versions", Row{"Title": f.S("name"), "F": f, "Rows": vs})
	})
	a.Member("POST /app/flows/{id}/versions/{n}", "editor", func(c *ctx) error {
		f, err := a.Record("flows", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		v, err := a.DB.One("SELECT * FROM versions WHERE flow_id=? AND n=?", f.I("id"), c.ID("n"))
		if err != nil {
			return err
		}
		if v == nil {
			return platform.ErrNotFound
		}
		d := fromJSON[flow.Doc](v.S("doc"))
		if err := s.with(c.WSID(), func(h *house) error {
			_, err := h.saveFlow(f.I("id"), f.S("name"), f.S("note"), &d, 0, who{c.UID(), "person"}, fmt.Sprintf("Back to version %d", v.I("n")))
			return err
		}); err != nil {
			var p problems
			if errors.As(err, &p) {
				return platform.UserError("This version does not fit the home any more. " + p[0].Text)
			}
			return err
		}
		c.Audit("flow.version", fmt.Sprintf("%s: back to %d", f.S("name"), v.I("n")))
		return c.Go(fmt.Sprintf("/app/flows/%d", f.I("id")), fmt.Sprintf("Version %d is back as a new version.", v.I("n")))
	})
	try := func(c *ctx, d *flow.Doc, f Row, h *flow.Home, unsaved bool) error {
		v, err := s.trial(c, d, f, c.F("day"), c.F("with") == "all")
		if err != nil {
			return err
		}
		v["Title"], v["F"], v["Unsaved"], v["Doc"], v["Read"] = "Try "+f.S("name"), f, unsaved, toJSON(d), h.Read(d)
		return c.Render("try", v)
	}
	a.Member("GET /app/flows/{id}/try", "viewer", func(c *ctx) error {
		f, d, h, err := s.flow(c)
		if err != nil {
			return err
		}
		return try(c, d, f, h, false)
	})
	a.Member("POST /app/try", "editor", func(c *ctx) error {
		f := Row{"id": int64(0), "name": "New flow"}
		if id := (Row{"n": c.F("id")}).I("n"); id != 0 {
			var err error
			if f, err = a.Record("flows", c.WSID(), id); err != nil {
				return err
			}
		}
		if n := flow.Clean(c.F("name"), 80); n != "" {
			f["name"] = n
		}
		d := &flow.Doc{}
		if len(c.F("doc")) > 300_000 || json.Unmarshal([]byte(c.F("doc")), d) != nil {
			return platform.UserError("The flow could not be read.")
		}
		flow.Tidy(d)
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		if p := flow.Check(d, h); len(p) > 0 {
			c.W.WriteHeader(422)
			return c.Render("error", Row{"Title": "This flow is not finished", "Text": p[0].Text + " Go back to the board to change it.", "Code": 422})
		}
		return try(c, d, f, h, true)
	})
	a.Member("GET /app/clashes", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		names := map[int64]Row{}
		for _, f := range fs {
			names[f.I("id")] = f
		}
		now, then := []Row{}, []Row{}
		seen := map[string]bool{}
		for _, x := range h.Clashes(flowsOf(fs), false) {
			seen[x.Kind+fmt.Sprint(x.Flows)] = true
			now = append(now, clashRow(x, names))
		}
		for _, x := range h.Clashes(flowsOf(fs), true) {
			if !seen[x.Kind+fmt.Sprint(x.Flows)] {
				then = append(then, clashRow(x, names))
			}
		}
		gs, err := s.moments(c, h, "kind IN('guard','failed')", nil, 20)
		if err != nil {
			return err
		}
		return c.Render("clashes", Row{"Title": "Conflicts", "Now": now, "Then": then, "Guards": gs, "Flows": len(fs)})
	})
	a.Member("GET /app/flows/{id}/share", "editor", func(c *ctx) error {
		f, d, h, err := s.flow(c)
		if err != nil {
			return err
		}
		title := c.F("title")
		if title == "" {
			title = "My flow"
		}
		p := flow.Pack(title, d, h)
		b, _ := json.MarshalIndent(p, "", "  ")
		if c.F("download") != "" {
			c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
			c.W.Header().Set("Content-Disposition", `attachment; filename="flow.json"`)
			_, err := c.W.Write(b)
			return err
		}
		return c.Render("share", Row{"Title": "Share " + f.S("name"), "F": f, "Pack": p, "JSON": string(b), "Name": p.Title})
	})
	a.Member("GET /app/import", "editor", func(c *ctx) error { return c.Render("import", Row{"Title": "Take over a flow"}) })
	a.Member("POST /app/import", "editor", func(c *ctx) error {
		text := c.F("file")
		if f, _, err := c.R.FormFile("upload"); err == nil {
			defer f.Close()
			b, _ := io.ReadAll(io.LimitReader(f, 200_001))
			if len(b) > 0 {
				text = string(b)
			}
		}
		p, err := flow.Open([]byte(text))
		if err != nil {
			return platform.UserError(err.Error())
		}
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		if c.F("fill") == "" {
			places := []Row{}
			for _, x := range p.Places {
				fit := []Row{}
				for _, d := range catalog(h)["devices"].([]Row) {
					if d.S("kind") == x.Kind {
						fit = append(fit, d)
					}
				}
				places = append(places, Row{"N": x.N, "Label": x.Label, "Fit": fit, "Kind": flow.KindOf(x.Kind).Label})
			}
			g := &flow.Home{Loc: h.Loc, Currency: h.Currency, Devs: map[int64]*flow.Dev{}}
			for _, x := range p.Places {
				g.Devs[x.N] = &flow.Dev{ID: x.N, Name: x.Label, Kind: x.Kind}
			}
			return c.Render("import", Row{"Title": "Take over a flow", "Pack": p, "Places": places, "JSON": text, "Read": g.Read(p.Flow)})
		}
		own := map[int64]int64{}
		for _, x := range p.Places {
			own[x.N] = Row{"n": c.F(fmt.Sprintf("place%d", x.N))}.I("n")
		}
		d, err := p.Fill(own, h)
		if err != nil {
			return platform.UserError(err.Error())
		}
		name := p.Title
		if name == "" {
			name = "Flow from a file"
		}
		id := int64(0)
		if err := s.with(c.WSID(), func(h *house) (err error) {
			id, err = h.saveFlow(0, name, "", d, 0, who{c.UID(), "file"}, "Taken over from a file")
			return err
		}); err != nil {
			var p problems
			if errors.As(err, &p) {
				return platform.UserError(p[0].Text)
			}
			return err
		}
		c.Audit("flow.import", name)
		return c.Go(fmt.Sprintf("/app/flows/%d", id), "The flow is here and switched off. Read it and try it first.")
	})
}

func clashRow(x flow.Clash, names map[int64]Row) Row {
	fs := []Row{}
	for _, id := range x.Flows {
		if f := names[id]; f != nil {
			fs = append(fs, f)
		}
	}
	return Row{"Kind": x.Kind, "Text": x.Text, "Flows": fs, "Label": map[string]string{"fight": "Fight over a device", "loop": "Circle", "never": "Never does anything", "broken": "Needs attention"}[x.Kind]}
}

func (h *house) byHand(id int64, c flow.Cause) error {
	for _, f := range h.m.Flows {
		if f.ID != id {
			continue
		}
		r, _ := h.tx().One("SELECT unread FROM flows WHERE id=?", id)
		if r.B("unread") {
			return platform.UserError("A language model wrote this flow. Read it on its page and confirm that first.")
		}
		if p := flow.Check(f.Doc, h.m.Home); len(p) > 0 {
			return platform.UserError("This flow needs attention first. " + p[0].Text)
		}
		h.advance(time.Now())
		c.Text = "somebody started it by hand"
		h.m.Try(f, c)
		return nil
	}
	return platform.ErrNotFound
}

func readRest(ls []flow.Line) string {
	out := []string{}
	for _, l := range ls[1:] {
		out = append(out, l.Text)
	}
	t := strings.Join(out, " ")
	if cut := platform.Trunc(170, t); cut != t {
		if i := strings.LastIndex(cut, " "); i > 0 {
			return strings.TrimRight(cut[:i], " ,.:;") + " …"
		}
	}
	return t
}

// cards prepares the read-only board.
func (s *service) cards(h *flow.Home, d *flow.Doc) Row {
	icon := func(c *flow.Card) string {
		if x := h.Devs[c.Dev]; x != nil && c.Dev != 0 {
			return flow.KindOf(x.Kind).Icon
		}
		return map[string]string{"time": "clock", "every": "clock", "days": "clock", "wait": "clock", "await": "clock", "sun": "sun", "mode": "home", "home": "users", "arrive": "users", "leave": "users", "price": "gauge", "cheap": "gauge", "say": "bell", "var": "list", "if": "branch", "repeat": "loop", "stop": "check"}[c.Do]
	}
	when, ifs := []Row{}, []Row{}
	for i := range d.When {
		when = append(when, Row{"Icon": icon(&d.When[i]), "Text": sentence(h.Begins(&d.When[i])), "id": d.When[i].ID})
	}
	for i := range d.If {
		ifs = append(ifs, Row{"Icon": icon(&d.If[i]), "Text": sentence(h.Holds(&d.If[i])), "id": d.If[i].ID})
	}
	var steps func(cs []flow.Card) []Row
	steps = func(cs []flow.Card) []Row {
		out := []Row{}
		for i := range cs {
			c := &cs[i]
			out = append(out, Row{"Icon": icon(c), "Text": sentence(h.Does(c)), "id": c.ID, "Then": steps(c.Then), "Else": steps(c.Else), "Do": c.Do})
		}
		return out
	}
	return Row{"When": when, "If": ifs, "Any": d.Any, "Then": steps(d.Then), "Else": steps(d.Else)}
}

func sentence(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func (s *service) boardPage(c *ctx, f Row, d *flow.Doc) error {
	h, _, err := readHome(s.a.DB, c.WSID())
	if err != nil {
		return err
	}
	flow.Tidy(d)
	v := Row{"id": f.I("id"), "base": f.I("version"), "name": f.S("name"), "note": f.S("note"), "flow": d, "catalog": catalog(h)}
	title := "New flow"
	if f != nil {
		title = "Change " + f.S("name")
	}
	return c.Render("board", Row{"Title": title, "F": f, "Data": toJSON(v), "Yesterday": time.Now().In(h.Loc).AddDate(0, 0, -1).Format("2006-01-02"), "Devices": len(h.Devs)})
}

// past rebuilds the home at the beginning of a day and lists what was recorded on it.
func (s *service) past(ws int64, day time.Time) (*flow.Home, []flow.Past, time.Time, time.Time, error) {
	h, _, err := readHome(s.a.DB, ws)
	if err != nil {
		return nil, nil, day, day, err
	}
	from, to := flow.DayStart(day, h.Loc, 0), flow.DayStart(day, h.Loc, 1)
	if now := time.Now(); to.After(now) {
		to = now
	}
	a, b := from.UnixMilli(), to.UnixMilli()
	fail := func(err error) (*flow.Home, []flow.Past, time.Time, time.Time, error) { return nil, nil, from, to, err }
	// the last known value before the day, or else what the first later change replaced
	for id, x := range h.Devs {
		x.Since = map[string]int64{}
		for _, p := range flow.KindOf(x.Kind).Props {
			r, err := s.a.DB.One("SELECT val FROM moments WHERE device_id=? AND kind='change' AND prop=? AND at<? ORDER BY at DESC,id DESC LIMIT 1", id, p.Name, a)
			if err != nil {
				return fail(err)
			}
			if r != nil {
				x.State[p.Name] = num(r, "val")
				continue
			}
			n, err := s.a.DB.One("SELECT old FROM moments WHERE device_id=? AND kind='change' AND prop=? AND at>=? ORDER BY at,id LIMIT 1", id, p.Name, a)
			if err != nil {
				return fail(err)
			}
			if n != nil && n["old"] == nil {
				delete(x.State, p.Name)
			} else if n != nil {
				x.State[p.Name] = num(n, "old")
			}
		}
	}
	if r, _ := s.a.DB.One("SELECT prop FROM moments WHERE workspace_id=? AND kind='mode' AND at<? ORDER BY at DESC,id DESC LIMIT 1", ws, a); r != nil {
		h.Mode = r.S("prop")
	}
	h.People[-1] = &flow.Person{}
	for id, p := range h.People {
		uid := max(0, id)
		p.Home = false
		if r, _ := s.a.DB.One("SELECT val FROM moments WHERE workspace_id=? AND kind='presence' AND user_id=? AND at<? ORDER BY at DESC,id DESC LIMIT 1", ws, uid, a); r != nil {
			p.Home = num(r, "val") == 1
		}
		if !p.Named && id > 0 {
			delete(h.People, id) // counted together as “somebody”
		}
	}
	rs, err := s.a.DB.All("SELECT * FROM moments WHERE workspace_id=? AND at>=? AND at<? AND kind IN('change','mode','presence') ORDER BY at,id LIMIT 60000", ws, a, b)
	if err != nil {
		return fail(err)
	}
	out := []flow.Past{}
	for _, r := range rs {
		p := flow.Past{At: r.I("at"), Flow: r.I("flow_id")}
		switch r.S("kind") {
		case "change":
			p.Dev, p.Prop, p.Val = r.I("device_id"), r.S("prop"), num(r, "val")
		case "mode":
			p.Mode = r.S("prop")
		case "presence":
			p.Who, p.Home = r.I("user_id"), num(r, "val") == 1
			if p.Who == 0 {
				p.Who = -1
			}
		}
		out = append(out, p)
	}
	return h, out, from, to, nil
}

func (s *service) dayOf(ws int64, text string, h *flow.Home) (time.Time, error) {
	now := time.Now().In(h.Loc)
	if text == "" {
		return now.AddDate(0, 0, -1), nil
	}
	d, err := time.Parse("2006-01-02", text)
	if err != nil {
		return now, platform.UserError("Choose a day such as 2026-05-04.")
	}
	d = flow.Occur(h.Loc, d.Year(), d.Month(), d.Day(), 12*60)
	if flow.DayStart(d, h.Loc, 0).After(now) {
		return now, platform.UserError("This day has not happened yet. Choose one that was recorded.")
	}
	return d, nil
}

// trial runs a flow against a recorded day.
func (s *service) trial(c *ctx, d *flow.Doc, f Row, day string, all bool) (Row, error) {
	if !s.a.Allow(fmt.Sprintf("trial:%d", c.UID()), 60, time.Minute) {
		return nil, platform.UserError("Please wait a moment before the next trial.")
	}
	h, _, err := readHome(s.a.DB, c.WSID())
	if err != nil {
		return nil, err
	}
	at, err := s.dayOf(c.WSID(), day, h)
	if err != nil {
		return nil, err
	}
	h, past, from, to, err := s.past(c.WSID(), at)
	if err != nil {
		return nil, err
	}
	if p := flow.Check(d, h); len(p) > 0 {
		return nil, platform.UserError("This flow needs attention first. " + p[0].Text)
	}
	me := &flow.Flow{ID: f.I("id"), Name: f.S("name"), Doc: d, On: true}
	if me.ID == 0 {
		me.ID = 1 << 60
	}
	// a trial moves nothing, so it may show what the flow would do with its permission
	me.Allow = d.Sensitive(h)
	fs := []*flow.Flow{me}
	if all {
		rs, err := s.a.DB.All("SELECT * FROM flows WHERE workspace_id=? AND status='on' AND id<>? ORDER BY id", c.WSID(), f.I("id"))
		if err != nil {
			return nil, err
		}
		fs = append(fs, flowsOf(rs)...)
	}
	t := flow.Replay(h, fs, past, from, to)
	total := float64(flow.DayStart(from, h.Loc, 1).UnixMilli() - t.From)
	tracks := []Row{}
	lamps := map[int64]flow.Track{} // a light with a brightness gets one ribbon, not two
	for _, x := range t.Tracks {
		if x.Prop == "level" {
			lamps[x.Dev] = x
		}
	}
	for _, x := range t.Tracks {
		if d := h.Devs[x.Dev]; d != nil && len(tracks) < 14 {
			if l, ok := lamps[x.Dev]; ok {
				if x.Prop == "level" {
					continue
				}
				x = flow.Track{Dev: x.Dev, Prop: "level", Real: flow.Dimmed(l.Real, x.Real), Would: flow.Dimmed(l.Would, x.Would)}
			}
			p := flow.KindOf(d.Kind).Prop(x.Prop)
			tracks = append(tracks, Row{"Name": d.Name, "Label": p.Label, "Real": ribbon(x.Real, p, t.From, t.To, total, h.Loc), "Would": ribbon(x.Would, p, t.From, t.To, total, h.Loc)})
		}
	}
	lines := []Row{}
	last := ""
	for _, l := range t.Lines {
		if l.Flow != me.ID && all && l.Kind == "skip" {
			continue
		}
		at := time.UnixMilli(l.At).In(h.Loc).Format("15:04")
		show := at
		if at == last {
			show = ""
		}
		last = at
		lines = append(lines, Row{"At": show, "Min": at, "Kind": l.Kind, "Text": l.Text, "Name": l.Name, "Card": l.Card, "Mine": l.Flow == me.ID, "Start": l.Start})
	}
	hours := []Row{}
	for x := from; x.Before(flow.DayStart(from, h.Loc, 1)); x = x.Add(3 * time.Hour) {
		hours = append(hours, Row{"Left": fmt.Sprintf("%.3f", float64(x.UnixMilli()-t.From)/total*100), "Text": x.In(h.Loc).Format("15:04")})
	}
	days := []Row{}
	first := s.a.DB.Int("SELECT MIN(at) FROM moments WHERE workspace_id=?", c.WSID())
	for i := 0; i < 14; i++ {
		x := flow.DayStart(time.Now(), h.Loc, -i)
		if first > 0 && flow.DayStart(x, h.Loc, 1).UnixMilli() > first {
			days = append(days, Row{"Key": x.Format("2006-01-02"), "Text": x.Format("Mon 2 Jan"), "On": x.Equal(from)})
		}
	}
	slices.Reverse(days)
	heat := false
	d.Each(func(_ string, c *flow.Card) { heat = heat || c.Do == "keep" })
	return Row{"T": t, "Tracks": tracks, "Lines": lines, "Hours": hours, "Days": days, "Day": from.In(h.Loc).Format("2006-01-02"), "DayText": from.In(h.Loc).Format("Monday, 2 January 2006"), "All": all, "Records": len(past), "Heat": heat, "Long": h.Loc != time.UTC && int(total) != 86400000, "Hours24": flow.Number(total / 3600_000)}, nil
}

func ribbon(ps []flow.Point, p *flow.Prop, from, to int64, total float64, loc *time.Location) []Row {
	out := []Row{}
	for i, x := range ps {
		end := to
		if i+1 < len(ps) {
			end = ps[i+1].At
		}
		if end <= x.At {
			continue
		}
		o := x.Val
		if p.Type == "number" {
			o = (x.Val - p.Min) / (p.Max - p.Min)
		}
		if n := len(out) - 1; n >= 0 && out[n]["val"] == x.Val {
			out[n]["Width"] = fmt.Sprintf("%.3f", float64(end-out[n].I("at"))/total*100)
			continue
		}
		out = append(out, Row{"val": x.Val, "at": x.At, "Left": fmt.Sprintf("%.3f", float64(x.At-from)/total*100), "Width": fmt.Sprintf("%.3f", float64(end-x.At)/total*100), "Alpha": fmt.Sprintf("%.2f", .35+.65*o), "On": x.Val != 0, "Text": time.UnixMilli(x.At).In(loc).Format("15:04") + " " + p.Shown(x.Val)})
	}
	return out
}
