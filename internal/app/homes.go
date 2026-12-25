package app

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// present notes that a person came or left. Nothing about people who did not agree to it is written down.
func (h *house) present(uid int64, home bool) {
	p := h.m.People[uid]
	if p == nil || p.Home == home {
		return
	}
	before := h.m.Anyone()
	p.Home = home
	after := h.m.Anyone()
	p.Home = !home
	val, verb := 0, "left"
	if home {
		val, verb = 1, "came home"
	}
	id := int64(0)
	if p.Named {
		id = h.moment("presence", Row{"text": p.Name + " " + verb, "val": val, "user_id": uid}, flow.Cause{Kind: "person", User: uid})
	} else if before != after {
		t := "Somebody came home. Nobody had been in before"
		if !home {
			t = "The last person left"
		}
		id = h.moment("presence", Row{"text": t, "val": val}, flow.Cause{Kind: "home"})
	}
	h.run("UPDATE presence SET home=?,at=? WHERE workspace_id=? AND user_id=?", val, h.now()/1000, h.ws, uid)
	h.m.Presence(uid, home, id)
	h.publish(Row{"people": true})
}

func (s *service) homePages() {
	a := s.a
	a.Dashboard = func(c *ctx) (string, Row, error) {
		h, r, err := readHome(a.DB, c.WSID())
		if err != nil {
			return "", nil, err
		}
		now := time.Now()
		tiles := s.tiles(c, h)
		fs, err := a.DB.All("SELECT * FROM flows WHERE workspace_id=? ORDER BY status='on' DESC,ran_at DESC LIMIT 200", c.WSID())
		if err != nil {
			return "", nil, err
		}
		on, drafts := 0, []Row{}
		for _, f := range fs {
			if f.S("status") == "on" {
				on++
			}
			if f.B("unread") {
				drafts = append(drafts, f)
			}
		}
		ms, err := s.moments(c, h, "kind<>'late' AND NOT (kind='change' AND prop IN('power','lux','humidity','temperature'))", nil, 9)
		if err != nil {
			return "", nil, err
		}
		next := []Row{}
		for _, f := range fs {
			if f.S("status") != "on" {
				continue
			}
			d := fromJSON[flow.Doc](f.S("doc"))
			if t := h.Due(&d, now, now.Add(24*time.Hour)); len(t) > 0 {
				next = append(next, Row{"id": f.I("id"), "name": f.S("name"), "At": t[0].In(h.Loc).Format("15:04"), "sort": t[0].Unix()})
			}
		}
		slices.SortFunc(next, func(a, b Row) int { return int(a.I("sort") - b.I("sort")) })
		if len(next) > 5 {
			next = next[:5]
		}
		me, _ := a.DB.One("SELECT * FROM presence WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID())
		return "dashboard", Row{"Title": "Home", "Home": r, "H": h, "Tiles": tiles, "On": on, "Flows": len(fs), "Drafts": drafts, "Moments": ms, "Next": next, "Clashes": len(h.Clashes(flowsOf(fs), false)), "People": s.people(c, h), "Me": me, "Modes": flow.Modes, "Sun": sunText(h, now), "Rate": priceText(h, now), "Empty": len(h.Devs) == 0, "Clock": now.In(h.Loc).Format("Monday 15:04"), "CutAt": recentCut(r)}, nil
	}
	a.Member("POST /app/mode", "viewer", func(c *ctx) error {
		m := c.F("mode")
		if !slices.Contains(flow.Modes, m) {
			return platform.UserError("Choose day, night or away.")
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.advance(time.Now())
			h.m.SetMode(m, flow.Cause{Kind: "person", User: c.UID()})
			return nil
		}); err != nil {
			return err
		}
		return s.done(c, "/app", "")
	})
	a.Member("POST /app/presence", "viewer", func(c *ctx) error {
		if err := s.with(c.WSID(), func(h *house) error {
			if h.m.People[c.UID()] == nil {
				return platform.UserError("You do not share whether you are home. Change this first if you want to.")
			}
			h.advance(time.Now())
			h.present(c.UID(), c.F("home") == "1")
			return nil
		}); err != nil {
			return err
		}
		return s.done(c, "/app", "")
	})
	a.Member("GET /app/me", "viewer", func(c *ctx) error {
		me, err := a.DB.One("SELECT * FROM presence WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		return c.Render("me", Row{"Title": "My presence", "Me": me})
	})
	a.Member("POST /app/me", "viewer", func(c *ctx) error {
		share := c.F("share")
		if !slices.Contains([]string{"off", "count", "name"}, share) {
			return platform.UserError("Choose one of the three answers.")
		}
		if err := s.with(c.WSID(), func(h *house) error {
			old, err := h.tx().One("SELECT * FROM presence WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID())
			if err != nil {
				return err
			}
			if share != "name" {
				// what was written down with the name goes too
				h.run("DELETE FROM moments WHERE workspace_id=? AND kind='presence' AND user_id=?", c.WSID(), c.UID())
			}
			home := old.B("home") && share != "off"
			h.run("INSERT INTO presence(workspace_id,user_id,share,home,at) VALUES(?,?,?,?,?) ON CONFLICT(workspace_id,user_id) DO UPDATE SET share=excluded.share,home=excluded.home", c.WSID(), c.UID(), share, home, platform.Now())
			return h.again()
		}); err != nil {
			return err
		}
		return c.Go("/app/me", "Saved.")
	})
	a.Member("GET /app/house", "manager", func(c *ctx) error {
		h, r, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		return c.Render("house", Row{"Title": "Home settings", "Home": r, "Sun": sunText(h, time.Now()), "Zones": zones, "Virtual": a.DB.Int("SELECT COUNT(*) FROM devices WHERE workspace_id=? AND sim<>''", c.WSID())})
	})
	a.Member("POST /app/house", "manager", func(c *ctx) error {
		zone := c.F("zone")
		if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" || len(zone) > 60 {
			return platform.UserError("Choose a time zone such as Europe/Oslo.")
		}
		price, ok := decimal(c.F("price"))
		if !ok || price < 0 || price > 100 {
			return platform.UserError("Enter the basic price as a number such as 0.31.")
		}
		cur := strings.ToUpper(c.F("currency"))
		if len(cur) != 3 || strings.ContainsFunc(cur, func(r rune) bool { return r < 'A' || r > 'Z' }) {
			return platform.UserError("Enter the currency with three letters such as EUR.")
		}
		placed, lat, lon := 0, 0.0, 0.0
		if c.F("lat") != "" || c.F("lon") != "" {
			var ok2 bool
			lat, ok = decimal(c.F("lat"))
			lon, ok2 = decimal(c.F("lon"))
			if !ok || !ok2 || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
				return platform.UserError("Enter the latitude from -90 to 90 and the longitude from -180 to 180.")
			}
			// two decimals are about a kilometre, which is enough for the sun and does not give an address away
			placed, lat, lon = 1, math.Round(lat*100)/100, math.Round(lon*100)/100
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.run("UPDATE homes SET zone=?,price=?,currency=?,placed=?,lat=?,lon=? WHERE workspace_id=?", zone, price, cur, placed, lat, lon, c.WSID())
			return h.again()
		}); err != nil {
			return err
		}
		c.Audit("home.update", zone)
		return c.Go("/app/house", "Saved.")
	})
	a.Member("POST /app/house/simulate", "manager", func(c *ctx) error {
		if !a.Allow(fmt.Sprintf("simulate:%d", c.WSID()), 5, time.Hour) {
			return platform.UserError("Please wait a while before you try this again.")
		}
		if err := s.makeHome(c.WSID(), c.UID(), 3, false); err != nil {
			return err
		}
		c.Audit("home.simulate", "")
		return c.Go("/app", "The simulated home is ready. It already has three days behind it that you can try flows on.")
	})
	a.Member("POST /app/house/clear", "manager", func(c *ctx) error {
		if c.F("sure") != "1" {
			return platform.UserError("Tick the box first. This cannot be undone.")
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.run("DELETE FROM devices WHERE workspace_id=? AND sim<>''", c.WSID())
			h.run("DELETE FROM moments WHERE workspace_id=? AND device_id<>0 AND device_id NOT IN(SELECT id FROM devices)", c.WSID())
			h.run("UPDATE homes SET sim=0 WHERE workspace_id=?", c.WSID())
			return h.again()
		}); err != nil {
			return err
		}
		c.Audit("home.clear", "")
		return c.Go("/app/house", "The simulated devices are gone. Flows that used them now need attention.")
	})
}

// again makes a home read what was just changed, inside the same transaction.
func (h *house) again() error {
	h.save()
	if h.err != nil {
		return h.err
	}
	h.dirty, h.runs = map[int64]bool{}, map[*flow.Run]bool{}
	return h.load()
}

func (s *service) done(c *ctx, to, msg string) error {
	if c.R.Header.Get("X-Live") != "" {
		c.W.WriteHeader(204)
		return nil
	}
	return c.Go(to, msg)
}

func recentCut(r Row) string {
	if t := r.I("cut_at"); t > time.Now().Add(-12*time.Hour).UnixMilli() {
		return "1"
	}
	return ""
}

func sunText(h *flow.Home, now time.Time) string {
	if !h.Placed {
		return ""
	}
	t := now.In(h.Loc)
	rise, set, up, ok := flow.Sun(t.Year(), t.Month(), t.Day(), h.Lat, h.Lon)
	if !ok {
		if up {
			return "The sun does not set today."
		}
		return "The sun does not rise today."
	}
	return "Sun from " + rise.In(h.Loc).Format("15:04") + " to " + set.In(h.Loc).Format("15:04")
}

func priceText(h *flow.Home, now time.Time) string {
	return flow.Number(h.Price(now)*100) + " " + cents(h.Currency) + " per kWh"
}

func cents(cur string) string {
	if cur == "EUR" || cur == "USD" {
		return "ct"
	}
	return "/100 " + cur
}

func (s *service) people(c *ctx, h *flow.Home) Row {
	named, others := []Row{}, 0
	for id, p := range h.People {
		if p.Named {
			named = append(named, Row{"id": id, "name": p.Name, "home": p.Home})
		} else if p.Home {
			others++
		}
	}
	slices.SortFunc(named, func(a, b Row) int { return strings.Compare(a.S("name"), b.S("name")) })
	return Row{"Named": named, "Anyone": h.Anyone(), "Count": len(h.People)}
}

var zones = []string{"Africa/Cairo", "Africa/Johannesburg", "Africa/Lagos", "Africa/Nairobi", "America/Anchorage", "America/Argentina/Buenos_Aires", "America/Bogota", "America/Chicago", "America/Denver", "America/Halifax", "America/Los_Angeles", "America/Mexico_City", "America/New_York", "America/Phoenix", "America/Santiago", "America/Sao_Paulo", "America/Toronto", "Asia/Bangkok", "Asia/Dhaka", "Asia/Dubai", "Asia/Hong_Kong", "Asia/Jakarta", "Asia/Jerusalem", "Asia/Karachi", "Asia/Kathmandu", "Asia/Kolkata", "Asia/Manila", "Asia/Riyadh", "Asia/Seoul", "Asia/Shanghai", "Asia/Singapore", "Asia/Tokyo", "Atlantic/Reykjavik", "Australia/Brisbane", "Australia/Lord_Howe", "Australia/Perth", "Australia/Sydney", "Europe/Amsterdam", "Europe/Athens", "Europe/Berlin", "Europe/Dublin", "Europe/Helsinki", "Europe/Istanbul", "Europe/Kyiv", "Europe/Lisbon", "Europe/London", "Europe/Madrid", "Europe/Oslo", "Europe/Paris", "Europe/Prague", "Europe/Rome", "Europe/Stockholm", "Europe/Vienna", "Europe/Warsaw", "Europe/Zurich", "Pacific/Auckland", "Pacific/Honolulu", "UTC"}
