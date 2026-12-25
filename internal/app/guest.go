package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

func (s *service) guest(c *ctx) (Row, []int64, error) {
	if !s.a.Allow("guest:"+c.IP(), 120, time.Minute) {
		return nil, nil, platform.UserError("Please wait a moment.")
	}
	g, err := s.a.DB.One("SELECT g.*,w.name AS home,w.status AS ws_status FROM guests g JOIN workspaces w ON w.id=g.workspace_id WHERE g.hash=? AND g.closed=0 AND g.until>?", platform.Hash(c.R.PathValue("key")), platform.Now())
	if err != nil {
		return nil, nil, err
	}
	if g == nil || g.S("ws_status") != "active" {
		return nil, nil, platform.ErrNotFound
	}
	return g, fromJSON[[]int64](g.S("devices")), nil
}

func (s *service) guestPages() {
	a := s.a
	a.Member("GET /app/guests", "manager", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		gs, err := a.DB.All("SELECT * FROM guests WHERE workspace_id=? ORDER BY closed OR until<?,id DESC", c.WSID(), platform.Now())
		if err != nil {
			return err
		}
		for _, g := range gs {
			names := []string{}
			for _, id := range fromJSON[[]int64](g.S("devices")) {
				if x := h.Devs[id]; x != nil {
					names = append(names, x.Name)
				}
			}
			g["Names"], g["Over"] = names, g.B("closed") || g.I("until") < platform.Now()
		}
		ds := []Row{}
		for _, d := range catalog(h)["devices"].([]Row) {
			if k := flow.KindOf(d.S("kind")); !k.Sensitive && guestMay(k) {
				ds = append(ds, d)
			}
		}
		return c.Render("guests", Row{"Title": "Guests", "Rows": gs, "Devices": ds})
	})
	a.Member("POST /app/guests", "manager", func(c *ctx) error {
		_ = c.R.ParseForm()
		name := flow.Clean(c.F("name"), 60)
		if name == "" {
			return platform.UserError("Say who the link is for.")
		}
		days := Row{"n": c.F("days")}.I("n")
		if days < 1 || days > 31 {
			return platform.UserError("A guest link works for 1 to 31 days.")
		}
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		ids := []int64{}
		for _, v := range c.R.Form["device"] {
			id := Row{"n": v}.I("n")
			x := h.Devs[id]
			if x == nil || flow.KindOf(x.Kind).Sensitive || !guestMay(flow.KindOf(x.Kind)) {
				return platform.UserError("Guests cannot get this device.")
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return platform.UserError("Choose at least one device.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM guests WHERE workspace_id=? AND closed=0 AND until>?", c.WSID(), platform.Now()) >= 30 {
			return platform.UserError("Close an old guest link first. A home has up to 30 open ones.")
		}
		key := platform.Token(20)
		if _, err := a.DB.Insert("guests", Row{"workspace_id": c.WSID(), "name": name, "hash": platform.Hash(key), "devices": toJSON(ids), "switch": c.F("switch") == "1", "until": platform.Now() + days*86400, "created_by": c.UID(), "created_at": platform.Now()}); err != nil {
			return err
		}
		c.Audit("guest.add", name)
		return c.Render("guestlink", Row{"Title": "Guest link", "Name": name, "Link": a.Cfg.BaseURL + "/guest/" + key, "Days": days})
	})
	a.Member("POST /app/guests/{id}/close", "manager", func(c *ctx) error {
		g, err := a.Record("guests", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE guests SET closed=1 WHERE id=?", g.I("id")); err != nil {
			return err
		}
		c.Audit("guest.close", g.S("name"))
		return c.Go("/app/guests", "The link no longer works.")
	})
	a.Public("GET /guest/{key}", func(c *ctx) error {
		g, ids, err := s.guest(c)
		if err != nil {
			return err
		}
		h, _, err := readHome(a.DB, g.I("workspace_id"))
		if err != nil {
			return err
		}
		tiles := []Row{}
		for _, id := range ids {
			x := h.Devs[id]
			if x == nil || flow.KindOf(x.Kind).Sensitive {
				continue
			}
			t := s.tile(false, x, Row{}, nil)
			ps := []Row{}
			for _, p := range t["Props"].([]Row) {
				if p.S("Name") != "power" { // use of power tells more about the people than a guest needs
					p["Set"] = p["Set"] == true && g.B("switch")
					ps = append(ps, p)
				}
			}
			t["Props"] = ps
			tiles = append(tiles, t)
		}
		c.W.Header().Set("Referrer-Policy", "no-referrer")
		c.W.Header().Set("X-Robots-Tag", "noindex")
		_, _ = a.DB.Run("UPDATE guests SET used_at=? WHERE id=?", platform.Now(), g.I("id"))
		return c.Render("guest", Row{"Title": "Welcome", "G": g, "Tiles": tiles, "Key": c.R.PathValue("key"), "Until": time.Unix(g.I("until"), 0).In(h.Loc).Format("Monday, 2 January, 15:04")})
	})
	a.Public("POST /guest/{key}/set", func(c *ctx) error {
		g, ids, err := s.guest(c)
		if err != nil {
			return err
		}
		id := Row{"n": c.F("device")}.I("n")
		v, ok := decimal(c.F("value"))
		if !g.B("switch") || !slices.Contains(ids, id) {
			return platform.ErrForbidden
		}
		if !ok {
			return platform.UserError("Enter a number.")
		}
		if err := s.with(g.I("workspace_id"), func(h *house) error {
			_, err := h.order(id, c.F("prop"), v, flow.Cause{Kind: "guest", Text: g.S("name")}, false)
			return err
		}); err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/guest/%s", c.R.PathValue("key")), "Done.")
	})
}

// guestMay leaves out sensors that say who is where.
func guestMay(k *flow.Kind) bool {
	return slices.Contains([]string{"light", "plug", "fan", "blind", "climate", "lux"}, k.Key)
}
