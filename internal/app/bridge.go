package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

const letters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func pairingCode() string {
	pick := make([]byte, 8)
	_, _ = rand.Read(pick) // 30 letters: the small lean towards the first ones does not matter here
	b := make([]byte, 0, 9)
	for i := range 8 {
		if i == 4 {
			b = append(b, '-')
		}
		b = append(b, letters[int(pick[i])%len(letters)])
	}
	return string(b)
}

func (s *service) bell(id int64) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bells[id] == nil {
		s.bells[id] = make(chan struct{}, 1)
	}
	return s.bells[id]
}

func (s *service) ring(id int64) {
	select {
	case s.bell(id) <- struct{}{}:
	default:
	}
}

func (s *service) ringAll(ws int64) {
	rs, _ := s.a.DB.All("SELECT id FROM bridges WHERE workspace_id=?", ws)
	for _, r := range rs {
		s.ring(r.I("id"))
	}
}

// What a bridge sends and gets.
type (
	syncIn struct {
		Now     int64    `json:"now"` // the clock of the bridge in milliseconds
		Version string   `json:"version"`
		Devices []seen   `json:"devices"`
		Reports []report `json:"reports"`
		Results []result `json:"results"`
		Wait    int      `json:"wait"` // seconds
	}
	seen struct {
		Key  string `json:"key"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	report struct {
		ID   string  `json:"id"`
		Key  string  `json:"key"`
		Prop string  `json:"prop"`
		Val  float64 `json:"val"`
		At   int64   `json:"at"`
		Old  bool    `json:"old"` // nobody knows how old it is: it sets a value and starts nothing
	}
	result struct {
		ID    int64  `json:"id"`
		Ok    bool   `json:"ok"`
		Error string `json:"error"`
	}
	order struct {
		ID    int64   `json:"id"`
		Key   string  `json:"key"`
		Prop  string  `json:"prop"`
		Val   float64 `json:"val"`
		Lives int64   `json:"lives"` // milliseconds until the command is worthless
	}
)

func (s *service) bridgeOf(r *http.Request) Row {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !strings.HasPrefix(key, "br_") {
		return nil
	}
	b, _ := s.a.DB.One("SELECT b.*,w.status FROM bridges b JOIN workspaces w ON w.id=b.workspace_id WHERE b.hash=?", platform.Hash(key))
	return b
}

func readJSON(c *ctx, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, 1<<20))
	return err == nil && json.Unmarshal(b, v) == nil
}

func (s *service) bridgePages() {
	a := s.a
	a.Member("GET /app/bridges", "manager", func(c *ctx) error {
		bs, err := a.DB.All("SELECT b.*,(SELECT COUNT(*) FROM devices d WHERE d.bridge_id=b.id) AS n FROM bridges b WHERE b.workspace_id=? ORDER BY b.name", c.WSID())
		if err != nil {
			return err
		}
		for _, b := range bs {
			b["On"] = b.I("seen_at") > platform.Now()-90
			b["Found"], _ = a.DB.All("SELECT * FROM found WHERE bridge_id=? ORDER BY name LIMIT 200", b.I("id"))
			for _, f := range b["Found"].([]Row) {
				f["Label"] = flow.KindOf(f.S("kind")).Label
			}
		}
		return c.Render("bridges", Row{"Title": "Bridges", "Rows": bs, "Rooms": s.rooms(c.WSID()), "Base": a.Cfg.BaseURL})
	})
	a.Member("POST /app/bridges", "manager", func(c *ctx) error {
		name := flow.Clean(c.F("name"), 60)
		if name == "" {
			return platform.UserError("Give the bridge a name, for example the place where it stands.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM bridges WHERE workspace_id=?", c.WSID()) >= 10 {
			return platform.UserError("A home has up to 10 bridges.")
		}
		code := pairingCode()
		_, _ = a.DB.Run("DELETE FROM pairings WHERE workspace_id=?", c.WSID())
		if _, err := a.DB.Insert("pairings", Row{"workspace_id": c.WSID(), "user_id": c.UID(), "name": name, "hash": platform.Hash(code), "until": platform.Now() + 600}); err != nil {
			return err
		}
		c.Audit("bridge.code", name)
		return c.Render("pair", Row{"Title": "Connect a bridge", "Code": code, "Name": name, "Base": a.Cfg.BaseURL})
	})
	a.Member("POST /app/bridges/{id}/remove", "manager", func(c *ctx) error {
		b, err := a.Record("bridges", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.with(c.WSID(), func(h *house) error {
			h.run("DELETE FROM moments WHERE device_id IN(SELECT id FROM devices WHERE bridge_id=?)", b.I("id"))
			h.run("DELETE FROM bridges WHERE id=?", b.I("id"))
			return h.again()
		}); err != nil {
			return err
		}
		s.ring(b.I("id"))
		c.Audit("bridge.remove", b.S("name"))
		return c.Go("/app/bridges", "The bridge and its devices are gone, and its key no longer works.")
	})
	a.Member("POST /app/found/{id}", "manager", func(c *ctx) error {
		f, err := a.DB.One("SELECT f.* FROM found f JOIN bridges b ON b.id=f.bridge_id WHERE f.id=? AND b.workspace_id=?", c.ID("id"), c.WSID())
		if err != nil {
			return err
		}
		if f == nil {
			return platform.ErrNotFound
		}
		name := c.F("name")
		if name == "" {
			name = f.S("name")
		}
		if _, err := s.addDevice(c, name, f.S("kind"), Row{"n": c.F("room")}.I("n"), f); err != nil {
			return err
		}
		return c.Go("/app/bridges", "Added. Its values appear with the next report.")
	})

	a.Public("POST /webhooks/bridge/pair", func(c *ctx) error {
		if !a.Allow("pair:"+c.IP(), 10, 10*time.Minute) || !a.Allow("pair", 300, 10*time.Minute) {
			return c.JSON(429, Row{"error": "too many attempts, wait ten minutes"})
		}
		in := struct {
			Code string `json:"code"`
		}{}
		if !readJSON(c, &in) {
			return c.JSON(400, Row{"error": "this is not JSON"})
		}
		code := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(in.Code), " ", ""))
		if len(code) == 8 {
			code = code[:4] + "-" + code[4:]
		}
		p, err := a.DB.One("SELECT * FROM pairings WHERE hash=? AND until>?", platform.Hash(code), platform.Now())
		if err != nil {
			return err
		}
		if p == nil {
			return c.JSON(403, Row{"error": "this code is wrong or has expired"})
		}
		if n, err := a.DB.Changed("DELETE FROM pairings WHERE id=?", p.I("id")); err != nil || n == 0 {
			return c.JSON(403, Row{"error": "this code is wrong or has expired"})
		}
		key := "br_" + platform.Token(24)
		id, err := a.DB.Insert("bridges", Row{"workspace_id": p.I("workspace_id"), "name": p.S("name"), "hash": platform.Hash(key), "created_by": p.I("user_id"), "created_at": platform.Now(), "seen_at": platform.Now()})
		if err != nil {
			return err
		}
		a.Notify(p.I("user_id"), "The bridge “"+p.S("name")+"” is connected.", "/app/bridges")
		return c.JSON(200, Row{"key": key, "id": id, "name": p.S("name")})
	})

	a.Public("POST /webhooks/bridge/sync", func(c *ctx) error {
		b := s.bridgeOf(c.R)
		if b == nil {
			if !a.Allow("bridge:"+c.IP(), 60, time.Minute) {
				return c.JSON(429, Row{"error": "too many attempts"})
			}
			return c.JSON(401, Row{"error": "this bridge is not known here"})
		}
		if b.S("status") != "active" {
			return c.JSON(403, Row{"error": "this workspace is not active"})
		}
		if !a.Allow(fmt.Sprintf("sync:%d", b.I("id")), 1200, time.Minute) {
			return c.JSON(429, Row{"error": "too many requests"})
		}
		in := syncIn{}
		if !readJSON(c, &in) || len(in.Reports) > 2000 || len(in.Devices) > 500 || len(in.Results) > 500 {
			return c.JSON(400, Row{"error": "this is not a valid report"})
		}
		if err := s.take(b, &in); err != nil {
			return err
		}
		wait := time.Duration(max(0, min(25, in.Wait))) * time.Second
		// the server closes a silent request after 30 seconds, so a bridge asks again before that
		end := time.After(wait)
		for {
			out, err := s.fetch(b)
			if err != nil {
				return err
			}
			if len(out) > 0 || wait == 0 {
				return c.JSON(200, Row{"now": time.Now().UnixMilli(), "commands": out, "known": s.keysOf(b.I("id"))})
			}
			select {
			case <-s.bell(b.I("id")):
				if a.DB.Int("SELECT COUNT(*) FROM bridges WHERE id=?", b.I("id")) == 0 {
					return c.JSON(401, Row{"error": "this bridge is not known here"})
				}
			case <-end:
				wait = 0
			case <-c.R.Context().Done():
				return nil
			case <-s.stopping():
				wait = 0
			}
		}
	})
}

func (s *service) stopping() <-chan struct{} {
	if s.bg == nil {
		return context.Background().Done()
	}
	return s.bg.Done()
}

func (s *service) keysOf(id int64) []string {
	out := []string{}
	rs, _ := s.a.DB.All("SELECT ext FROM devices WHERE bridge_id=? ORDER BY ext", id)
	for _, r := range rs {
		out = append(out, r.S("ext"))
	}
	return out
}

// take stores what a bridge reports. A report that comes twice counts once.
func (s *service) take(b Row, in *syncIn) error {
	id, now := b.I("id"), time.Now()
	if _, err := s.a.DB.Run("UPDATE bridges SET seen_at=?,version=? WHERE id=?", now.Unix(), flow.Clean(in.Version, 20), id); err != nil {
		return err
	}
	if len(in.Devices)+len(in.Reports)+len(in.Results) == 0 {
		return nil
	}
	return s.with(b.I("workspace_id"), func(h *house) error {
		for _, d := range in.Devices {
			key, name := strings.ToValidUTF8(d.Key, ""), flow.Clean(d.Name, 60)
			if key == "" || len(key) > 200 || flow.KindOf(d.Kind) == nil {
				continue
			}
			if name == "" {
				name = flow.KindOf(d.Kind).Label
			}
			h.run("INSERT INTO found(bridge_id,ext,name,kind,at) SELECT ?1,?2,?3,?4,?5 WHERE NOT EXISTS(SELECT 1 FROM devices WHERE bridge_id=?1 AND ext=?2) AND (SELECT COUNT(*) FROM found WHERE bridge_id=?1)<500 ON CONFLICT(bridge_id,ext) DO UPDATE SET name=excluded.name,kind=excluded.kind,at=excluded.at", id, key, name, d.Kind, now.Unix())
		}
		dev := map[string]int64{}
		for _, r := range h.mustAll("SELECT id,ext FROM devices WHERE bridge_id=?", id) {
			dev[r.S("ext")] = r.I("id")
		}
		if h.err != nil {
			return h.err
		}
		h.advance(now)
		for _, r := range in.Results {
			x, err := h.tx().One("SELECT * FROM commands WHERE id=? AND bridge_id=?", r.ID, id)
			if err != nil {
				return err
			}
			if x == nil || r.Ok || x.S("status") != "sent" && x.S("status") != "queued" {
				continue
			}
			h.lost(x, "failed", "The bridge says: "+orText(flow.Clean(r.Error, 160), "it did not work")+".")
		}
		// the clock of the bridge may be wrong, so only the age of a report counts
		skew := int64(0)
		if in.Now > 0 {
			skew = h.now() - in.Now
		}
		for _, r := range in.Reports {
			d := dev[r.Key]
			if d == 0 || r.ID == "" || len(r.ID) > 100 || math.IsNaN(r.Val) || math.IsInf(r.Val, 0) {
				continue
			}
			n, err := h.tx().Changed("INSERT OR IGNORE INTO heard(bridge_id,ext,at) VALUES(?,?,?)", id, r.ID, now.Unix())
			if err != nil {
				return err
			}
			if n == 0 {
				continue
			}
			x := h.m.Devs[d]
			p := flow.KindOf(x.Kind).Prop(r.Prop)
			if p == nil || p.Type == "switch" && r.Val != 0 && r.Val != 1 {
				continue
			}
			v := r.Val
			if p.Type == "number" {
				v = max(p.Min, min(p.Max, v))
			}
			at := h.now()
			if r.At > 0 {
				at = min(at, r.At+skew)
			}
			c := flow.Cause{Kind: "device"}
			// a report that matches a command which was just carried out was caused by whoever asked for it
			if q, _ := h.tx().One("SELECT * FROM commands WHERE device_id=? AND prop=? AND status='sent' AND created_at>? ORDER BY id DESC LIMIT 1", d, r.Prop, h.now()-60_000); q != nil && math.Abs(num(q, "val")-v) < .51 && at >= q.I("created_at")-2000 {
				c = fromJSON[flow.Cause](q.S("cause"))
				h.run("UPDATE commands SET status='done' WHERE id=?", q.I("id"))
				delete(h.m.Asked, flow.Key(d, r.Prop))
			}
			h.m.Report(flow.Event{At: at, Dev: d, Prop: r.Prop, Val: v, Cause: c, Old: r.Old})
		}
		return nil
	})
}

func orText(s, d string) string {
	if s == "" {
		return d
	}
	return strings.TrimSuffix(s, ".")
}

// fetch hands out commands. Each one leaves the server at most once, and only while it is still wanted.
func (s *service) fetch(b Row) ([]order, error) {
	out, now := []order{}, time.Now().UnixMilli()
	if s.a.DB.Int("SELECT COUNT(*) FROM commands WHERE bridge_id=? AND status='queued'", b.I("id")) == 0 {
		return out, nil
	}
	rs, err := s.a.DB.All("SELECT c.*,d.ext FROM commands c JOIN devices d ON d.id=c.device_id WHERE c.bridge_id=? AND c.status='queued' AND c.until>? ORDER BY c.id LIMIT 100", b.I("id"), now)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		n, err := s.a.DB.Changed("UPDATE commands SET status='sent' WHERE id=? AND status='queued' AND until>?", r.I("id"), time.Now().UnixMilli())
		if err != nil {
			return nil, err
		}
		if n == 1 {
			out = append(out, order{r.I("id"), r.S("ext"), r.S("prop"), num(r, "val"), r.I("until") - now})
		}
	}
	return out, nil
}
