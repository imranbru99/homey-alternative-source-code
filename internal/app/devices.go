package app

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// tiles describes the devices of a home by room.
func (s *service) tiles(c *ctx, h *flow.Home) []Row {
	ds, _ := s.a.DB.All("SELECT d.*,COALESCE(r.name,'') AS room,COALESCE(r.floor,'') AS floor,b.seen_at,b.name AS bridge FROM devices d LEFT JOIN rooms r ON r.id=d.room_id AND r.workspace_id=d.workspace_id LEFT JOIN bridges b ON b.id=d.bridge_id WHERE d.workspace_id=? ORDER BY room='',floor,room,d.name", c.WSID())
	asked := map[string]float64{}
	cs, _ := s.a.DB.All("SELECT device_id,prop,val FROM commands WHERE workspace_id=? AND status IN('queued','sent') ORDER BY id", c.WSID())
	for _, x := range cs {
		asked[flow.Key(x.I("device_id"), x.S("prop"))] = num(x, "val")
	}
	rooms := []Row{}
	for _, d := range ds {
		x := h.Devs[d.I("id")]
		if x == nil {
			continue
		}
		if n := d.S("room"); len(rooms) == 0 || rooms[len(rooms)-1].S("Name") != n || rooms[len(rooms)-1].S("Floor") != d.S("floor") {
			rooms = append(rooms, Row{"Name": n, "Floor": d.S("floor"), "Tiles": []Row{}})
		}
		r := rooms[len(rooms)-1]
		r["Tiles"] = append(r["Tiles"].([]Row), s.tile(c.Can("editor"), x, d, asked))
	}
	return rooms
}

func (s *service) tile(editor bool, x *flow.Dev, d Row, asked map[string]float64) Row {
	k := flow.KindOf(x.Kind)
	ps, main := []Row{}, Row(nil)
	lit := false
	for _, p := range k.Props {
		v, ok := x.State[p.Name]
		r := Row{"Name": p.Name, "Label": p.Label, "Type": p.Type, "Shown": "not known yet", "Val": v, "Known": ok, "Set": p.Set && (editor || !k.Sensitive), "Min": p.Min, "Max": p.Max, "Unit": p.Unit, "On": p.On, "Off": p.Off}
		if ok {
			r["Shown"] = p.Shown(v)
		}
		if p.Type == "moment" {
			r["Shown"] = "ready"
			if t := x.Since[p.Name]; t > 0 {
				r["Shown"] = "pressed"
				r["At"] = t / 1000
			}
		}
		if q, w := asked[flow.Key(x.ID, p.Name)]; w {
			r["Asked"] = p.Shown(q)
		}
		if p.Type == "switch" && v == 1 && x.Kind != "lock" {
			lit = true
		}
		if main == nil {
			main = r
		}
		ps = append(ps, r)
	}
	at := int64(0)
	for _, t := range x.Since {
		at = max(at, t)
	}
	away := d.S("source") == "bridge" && d.I("seen_at") < platform.Now()-90
	return Row{"id": x.ID, "Name": x.Name, "Room": x.Room, "Kind": k.Label, "KindKey": k.Key, "Icon": k.Icon, "Sensitive": k.Sensitive, "Props": ps, "Main": main, "Lit": lit, "At": at / 1000, "Virtual": x.Sim, "Bridge": d.S("bridge"), "Away": away}
}

// order lets a person, a guest or a key change a device. The same rules hold for all of them.
func (h *house) order(id int64, prop string, v float64, c flow.Cause, sensitive bool) (string, error) {
	x := h.m.Devs[id]
	if x == nil {
		return "", platform.ErrNotFound
	}
	k := flow.KindOf(x.Kind)
	p := k.Prop(prop)
	if p == nil || !p.Set {
		return "", platform.UserError(x.Name + " cannot be changed this way.")
	}
	if k.Sensitive && !sensitive {
		return "", platform.UserError("Locks, alarms, garage doors and heaters are only changed in the app by an editor, or by a flow that has permission.")
	}
	if p.Type == "switch" && v != 0 && v != 1 || p.Type == "number" && (v < p.Min || v > p.Max) || v != v {
		return "", platform.UserError(fmt.Sprintf("%s goes from %s to %s.", p.Label, flow.Number(p.Min), flow.Number(max(p.Max, 1))))
	}
	h.advance(time.Now())
	h.m.Order(x, prop, v, c)
	if !x.Sim {
		return "Sent. The page shows the new state when the device confirms it.", nil
	}
	return "", nil
}

func (s *service) devicePages() {
	a := s.a
	a.Member("GET /app/devices", "viewer", func(c *ctx) error {
		h, r, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		return c.Render("devices", Row{"Title": "Devices", "Home": r, "Tiles": s.tiles(c, h), "Count": len(h.Devs), "Limit": a.PlanOf(c.WS).Limits["devices"], "Kinds": flow.Kinds, "Rooms": s.rooms(c.WSID())})
	})
	a.Member("POST /app/devices", "manager", func(c *ctx) error {
		id, err := s.addDevice(c, c.F("name"), c.F("kind"), Row{"n": c.F("room")}.I("n"), nil)
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/devices/%d", id), "Added.")
	})
	a.Member("GET /app/devices/{id}", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		d, err := a.DB.One("SELECT d.*,b.name AS bridge,b.seen_at FROM devices d LEFT JOIN bridges b ON b.id=d.bridge_id WHERE d.id=? AND d.workspace_id=?", c.ID("id"), c.WSID())
		if err != nil {
			return err
		}
		if d == nil {
			return platform.ErrNotFound
		}
		ms, err := s.moments(c, h, "device_id=?", []any{d.I("id")}, 40)
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=? ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		used := []Row{}
		for _, f := range fs {
			if how := uses(f.S("doc"), d.I("id")); how != "" {
				f["How"] = how
				used = append(used, f)
			}
		}
		asked := map[string]float64{}
		cs, _ := a.DB.All("SELECT * FROM commands WHERE device_id=? ORDER BY id DESC LIMIT 6", d.I("id"))
		for _, x := range cs {
			if x.S("status") == "queued" || x.S("status") == "sent" {
				asked[flow.Key(d.I("id"), x.S("prop"))] = num(x, "val")
			}
			x["Act"] = h.Act(d.I("id"), x.S("prop"), flow.Val{N: num(x, "val")})
			x["At"] = x.I("created_at") / 1000
		}
		return c.Render("device", Row{"Title": d.S("name"), "D": d, "T": s.tile(c.Can("editor"), h.Devs[d.I("id")], d, asked), "Moments": ms, "Used": used, "Rooms": s.rooms(c.WSID()), "Commands": cs, "CanPretend": d.S("source") == "virtual" && c.Can("editor")})
	})
	a.Member("POST /app/devices/{id}", "manager", func(c *ctx) error {
		d, err := a.Record("devices", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		name := flow.Clean(c.F("name"), 60)
		if name == "" {
			return platform.UserError("Give the device a name.")
		}
		room, err := s.roomOf(c, Row{"n": c.F("room")}.I("n"))
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE devices SET name=?,room_id=? WHERE id=?", name, room, d.I("id")); err != nil {
			return err
		}
		s.forget(c.WSID())
		return c.Go(fmt.Sprintf("/app/devices/%d", d.I("id")), "Saved.")
	})
	a.Member("POST /app/devices/{id}/remove", "manager", func(c *ctx) error {
		d, err := a.Record("devices", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.run("DELETE FROM devices WHERE id=?", d.I("id"))
			h.run("DELETE FROM moments WHERE device_id=?", d.I("id"))
			return h.again()
		}); err != nil {
			return err
		}
		c.Audit("device.remove", d.S("name"))
		return c.Go("/app/devices", d.S("name")+" was removed with its history. Flows that used it say so on their page.")
	})
	a.Member("POST /app/devices/{id}/set", "viewer", func(c *ctx) error {
		v, ok := decimal(c.F("value"))
		if !ok {
			return platform.UserError("Enter a number.")
		}
		msg := ""
		if err := s.with(c.WSID(), func(h *house) (err error) {
			msg, err = h.order(c.ID("id"), c.F("prop"), v, flow.Cause{Kind: "person", User: c.UID()}, c.Can("editor"))
			return err
		}); err != nil {
			return err
		}
		return s.done(c, back(c, fmt.Sprintf("/app/devices/%d", c.ID("id"))), msg)
	})
	a.Member("POST /app/devices/{id}/pretend", "editor", func(c *ctx) error {
		v, ok := decimal(c.F("value"))
		if !ok {
			return platform.UserError("Enter a number.")
		}
		if err := s.with(c.WSID(), func(h *house) error {
			return h.pretend(c.ID("id"), c.F("prop"), v, flow.Cause{Kind: "person", User: c.UID(), Text: "pretend"})
		}); err != nil {
			return err
		}
		return s.done(c, fmt.Sprintf("/app/devices/%d", c.ID("id")), "The device reported this value.")
	})
}

// pretend lets a virtual device report a value, as if its sensor had measured it.
func (h *house) pretend(id int64, prop string, v float64, c flow.Cause) error {
	x := h.m.Devs[id]
	if x == nil {
		return platform.ErrNotFound
	}
	if !x.Sim {
		return platform.UserError("Only virtual devices take values from here. This one reports through its bridge.")
	}
	p := flow.KindOf(x.Kind).Prop(prop)
	if p == nil {
		return platform.UserError(x.Name + " has no such value.")
	}
	if flow.KindOf(x.Kind).Sensitive && p.Set {
		return platform.UserError("Locks, alarms, garage doors and heaters are changed with their switch.")
	}
	if p.Type == "switch" && v != 0 && v != 1 || p.Type == "number" && (v < p.Min || v > p.Max) || v != v {
		return platform.UserError(fmt.Sprintf("%s goes from %s to %s.", p.Label, flow.Number(p.Min), flow.Number(max(p.Max, 1))))
	}
	h.advance(time.Now())
	h.m.Report(flow.Event{At: max(h.now(), x.Since[prop]), Dev: id, Prop: prop, Val: v, Cause: c})
	return nil
}

func (s *service) rooms(ws int64) []Row {
	rs, _ := s.a.DB.All("SELECT id,name FROM rooms WHERE workspace_id=? ORDER BY floor,name", ws)
	return rs
}

func (s *service) roomOf(c *ctx, id int64) (int64, error) {
	if id == 0 {
		return 0, nil
	}
	if _, err := s.a.Record("rooms", c.WSID(), id); err != nil {
		return 0, platform.UserError("This room does not exist.")
	}
	return id, nil
}

// addDevice creates a device within the limits of the plan. from is set for a device of a bridge.
func (s *service) addDevice(c *ctx, name, kind string, room int64, from Row) (int64, error) {
	name = flow.Clean(name, 60)
	if name == "" {
		return 0, platform.UserError("Give the device a name.")
	}
	if flow.KindOf(kind) == nil {
		return 0, platform.UserError("Choose what kind of device this is.")
	}
	room, err := s.roomOf(c, room)
	if err != nil {
		return 0, err
	}
	id := int64(0)
	err = s.with(c.WSID(), func(h *house) error {
		if lim := s.a.PlanOf(c.WS).Limits["devices"]; lim >= 0 && h.tx().Int("SELECT COUNT(*) FROM devices WHERE workspace_id=?", c.WSID()) >= lim {
			return platform.UserError(fmt.Sprintf("Your plan includes %d devices. Upgrade to add more.", lim))
		}
		r := Row{"workspace_id": c.WSID(), "name": name, "kind": kind, "room_id": room, "created_at": platform.Now()}
		if from != nil {
			r["source"], r["bridge_id"], r["ext"] = "bridge", from.I("bridge_id"), from.S("ext")
			if n, _ := h.tx().Changed("DELETE FROM found WHERE id=?", from.I("id")); n == 0 {
				return platform.UserError("Somebody else has just added this device.")
			}
		}
		id = h.insert("devices", r)
		if h.err != nil {
			return h.err
		}
		return h.again()
	})
	if err == nil {
		c.Audit("device.add", name)
		s.ringAll(c.WSID())
	}
	return id, err
}

func back(c *ctx, def string) string {
	if b := c.F("back"); strings.HasPrefix(b, "/app") && !strings.ContainsAny(b, "\\\r\n") {
		return b
	}
	return def
}

// uses says how a flow refers to a device.
func uses(doc string, id int64) string {
	d := fromJSON[flow.Doc](doc)
	how := map[string]bool{}
	d.Each(func(place string, x *flow.Card) {
		if x.Dev == id {
			how[map[string]string{"when": "starts with it", "if": "asks about it", "then": "changes it"}[place]] = true
		}
		if x.Sensor == id || x.Val.Dev == id {
			how["reads it"] = true
		}
	})
	out := []string{}
	for k := range how {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func flowsOf(rs []Row) []*flow.Flow {
	out := []*flow.Flow{}
	for _, r := range rs {
		out = append(out, flowOf(r))
	}
	slices.SortFunc(out, func(a, b *flow.Flow) int { return int(a.ID - b.ID) })
	return out
}
