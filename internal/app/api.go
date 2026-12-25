package app

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

func (s *service) apiPages() {
	a := s.a
	bad := func(c *ctx, err error) error {
		var p problems
		if errors.As(err, &p) {
			return c.JSON(422, Row{"error": p[0].Text, "problems": p})
		}
		return err
	}
	a.API("GET /api/v1/home", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		now := time.Now()
		out := Row{"mode": h.Mode, "somebody_home": h.Anyone(), "time": now.In(h.Loc).Format(time.RFC3339), "price_per_kwh": h.Price(now), "currency": h.Currency, "flows_on": a.DB.Int("SELECT COUNT(*) FROM flows WHERE workspace_id=? AND status='on'", c.WSID())}
		if h.Placed {
			out["sun_is_up"] = h.SunUp(now)
		}
		return c.JSON(200, out)
	})
	a.API("POST /api/v1/home/mode", "editor", func(c *ctx) error {
		in := struct {
			Mode string `json:"mode"`
		}{}
		if !readJSON(c, &in) || in.Mode != "day" && in.Mode != "night" && in.Mode != "away" {
			return platform.UserError(`send {"mode": "day"}, "night" or "away"`)
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.advance(time.Now())
			h.m.SetMode(in.Mode, flow.Cause{Kind: "key", User: c.UID()})
			return nil
		}); err != nil {
			return err
		}
		return c.JSON(200, Row{"mode": in.Mode})
	})
	device := func(x *flow.Dev) Row {
		k := flow.KindOf(x.Kind)
		vals := Row{}
		for _, p := range k.Props {
			v := Row{"value": nil, "can_be_set": p.Set && !k.Sensitive}
			if n, ok := x.State[p.Name]; ok {
				v["value"], v["shown"] = n, p.Shown(n)
				v["since"] = time.UnixMilli(x.Since[p.Name]).UTC().Format(time.RFC3339)
			}
			vals[p.Name] = v
		}
		return Row{"id": x.ID, "name": x.Name, "room": x.Room, "kind": x.Kind, "virtual": x.Sim, "values": vals}
	}
	a.API("GET /api/v1/devices", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		out := []Row{}
		for _, d := range catalog(h)["devices"].([]Row) {
			out = append(out, device(h.Devs[d.I("id")]))
		}
		return c.JSON(200, Row{"data": out})
	})
	a.API("GET /api/v1/devices/{id}", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		if h.Devs[c.ID("id")] == nil {
			return platform.ErrNotFound
		}
		return c.JSON(200, device(h.Devs[c.ID("id")]))
	})
	value := func(c *ctx) (string, float64, error) {
		in := struct {
			Prop  string   `json:"prop"`
			Value *float64 `json:"value"`
		}{}
		if !readJSON(c, &in) || in.Value == nil || in.Prop == "" || math.IsNaN(*in.Value) {
			return "", 0, platform.UserError(`send {"prop": "on", "value": 1}`)
		}
		return in.Prop, *in.Value, nil
	}
	a.API("POST /api/v1/devices/{id}/set", "editor", func(c *ctx) error {
		prop, v, err := value(c)
		if err != nil {
			return err
		}
		var out Row
		if err := s.with(c.WSID(), func(h *house) error {
			if _, err := h.order(c.ID("id"), prop, v, flow.Cause{Kind: "key", User: c.UID()}, false); err != nil {
				return err
			}
			out = device(h.m.Devs[c.ID("id")])
			return nil
		}); err != nil {
			return err
		}
		return c.JSON(200, out)
	})
	a.API("POST /api/v1/devices/{id}/report", "editor", func(c *ctx) error {
		prop, v, err := value(c)
		if err != nil {
			return err
		}
		var out Row
		if err := s.with(c.WSID(), func(h *house) error {
			if err := h.pretend(c.ID("id"), prop, v, flow.Cause{Kind: "key", User: c.UID()}); err != nil {
				return err
			}
			out = device(h.m.Devs[c.ID("id")])
			return nil
		}); err != nil {
			return err
		}
		return c.JSON(200, out)
	})
	brief := func(h *flow.Home, f Row, full bool) Row {
		d := fromJSON[flow.Doc](f.S("doc"))
		read := []string{}
		for _, l := range h.Read(&d) {
			read = append(read, l.Text)
		}
		out := Row{"id": f.I("id"), "name": f.S("name"), "status": f.S("status"), "version": f.I("version"), "reading": read, "written_by_model": f.S("origin") == "model", "read_by_a_person": !f.B("unread")}
		if full {
			out["flow"] = d
			out["may_move"] = fromJSON[[]int64](f.S("allow"))
		}
		return out
	}
	a.API("GET /api/v1/flows", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		out := []Row{}
		for _, f := range fs {
			out = append(out, brief(h, f, false))
		}
		return c.JSON(200, Row{"data": out})
	})
	one := func(c *ctx, id int64, code int) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		f, err := a.Record("flows", c.WSID(), id)
		if err != nil {
			return err
		}
		return c.JSON(code, brief(h, f, true))
	}
	a.API("GET /api/v1/flows/{id}", "viewer", func(c *ctx) error { return one(c, c.ID("id"), 200) })
	save := func(c *ctx, id int64, code int) error {
		in := struct {
			Name string    `json:"name"`
			Note string    `json:"note"`
			Base int64     `json:"version"`
			Flow *flow.Doc `json:"flow"`
		}{}
		if !readJSON(c, &in) || in.Flow == nil {
			return platform.UserError(`send {"name": "…", "flow": {"when": […], "then": […]}}`)
		}
		if err := s.with(c.WSID(), func(h *house) (err error) {
			id, err = h.saveFlow(id, in.Name, in.Note, in.Flow, in.Base, who{c.UID(), "key"}, "Through the API")
			return err
		}); err != nil {
			return bad(c, err)
		}
		c.Audit("flow.save", "through the API")
		return one(c, id, code)
	}
	a.API("POST /api/v1/flows", "editor", func(c *ctx) error { return save(c, 0, 201) })
	a.API("PUT /api/v1/flows/{id}", "editor", func(c *ctx) error { return save(c, c.ID("id"), 200) })
	a.API("POST /api/v1/flows/{id}/turn", "editor", func(c *ctx) error {
		in := struct {
			On *bool `json:"on"`
		}{}
		if !readJSON(c, &in) || in.On == nil {
			return platform.UserError(`send {"on": true} or {"on": false}`)
		}
		if err := s.with(c.WSID(), func(h *house) error { return h.turn(c.ID("id"), *in.On, false) }); err != nil {
			return err
		}
		c.Audit("flow.turn", fmt.Sprintf("%d %v through the API", c.ID("id"), *in.On))
		return one(c, c.ID("id"), 200)
	})
	a.API("POST /api/v1/flows/{id}/run", "editor", func(c *ctx) error {
		if err := s.with(c.WSID(), func(h *house) error { return h.byHand(c.ID("id"), flow.Cause{Kind: "key", User: c.UID()}) }); err != nil {
			return err
		}
		return one(c, c.ID("id"), 200)
	})
	a.API("GET /api/v1/flows/{id}/try", "viewer", func(c *ctx) error {
		f, err := a.Record("flows", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		d := fromJSON[flow.Doc](f.S("doc"))
		v, err := s.trial(c, &d, f, c.F("day"), c.F("with") == "all")
		if err != nil {
			return err
		}
		t := v["T"].(*flow.Trial)
		lines := []Row{}
		for _, l := range v["Lines"].([]Row) {
			lines = append(lines, Row{"at": l["Min"], "flow": l["Name"], "kind": l["Kind"], "text": l["Text"]})
		}
		return c.JSON(200, Row{"day": v["Day"], "starts": t.Starts, "changes": t.Moves, "not_started": t.Skipped, "refused": t.Refused, "messages": t.Say, "lines": lines})
	})
	a.API("GET /api/v1/conflicts", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": h.Clashes(flowsOf(fs), c.F("all") == "1")})
	})
	a.API("GET /api/v1/timeline", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		where, args := "1=1", []any{}
		if d := (Row{"n": c.F("device")}).I("n"); d > 0 {
			where, args = "device_id=?", []any{d}
		}
		ms, err := s.moments(c, h, where, args, 100)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, m := range ms {
			out = append(out, Row{"id": m.I("id"), "at": time.UnixMilli(m.I("at")).UTC().Format(time.RFC3339), "kind": m.S("kind"), "text": m.S("text"), "because": m.S("Because"), "device": m.I("device_id"), "flow": m.I("flow_id")})
		}
		return c.JSON(200, Row{"data": out})
	})
	a.API("GET /api/v1/energy", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		day := time.Now()
		if c.F("day") != "" {
			if day, err = s.dayOf(c.WSID(), c.F("day"), h); err != nil {
				return err
			}
		}
		hs, wh, cost := s.energyDay(c.WSID(), h, day)
		out := []Row{}
		for _, x := range hs {
			out = append(out, Row{"hour": x["Text"], "kwh": math.Round(num(x, "wh")) / 1000, "price": x["price"], "cheap": x["Cheap"]})
		}
		return c.JSON(200, Row{"day": flow.DayStart(day, h.Loc, 0).Format("2006-01-02"), "kwh": math.Round(wh) / 1000, "cost": math.Round(cost*100) / 100, "currency": h.Currency, "hours": out})
	})
}
