package app

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// house is one home that is being run. Everything that happens in it goes through one lock and one
// transaction, so two flows at the same moment, a person and a bridge never see half of a change.
type house struct {
	mu    sync.Mutex
	s     *service
	ws    int64
	m     *flow.Machine
	db    *store
	err   error
	row   Row
	plan  platform.Plan
	dirty map[int64]bool // devices to save
	runs  map[*flow.Run]bool
	after []func()
	meter map[int64]int64 // power is counted up to here
	saved int64           // when the clock was last written
	quiet bool            // while a past is being made up for the demo
	pulse int64
}

type memory struct {
	Latch  map[string]*flow.Latch `json:"latch"`
	Vars   map[string]float64     `json:"vars"`
	Starts []int64                `json:"starts"`
}

func (s *service) house(ws int64) *house {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.houses[ws]
	if h == nil {
		h = &house{s: s, ws: ws}
		s.houses[ws] = h
	}
	return h
}

// forget makes a home read its data again before it does anything else.
func (s *service) forget(ws int64) {
	h := s.house(ws)
	h.mu.Lock()
	h.m = nil
	h.mu.Unlock()
}

// with runs fn on a home. If fn fails, nothing of what it did stays, neither in the database nor in memory.
func (s *service) with(ws int64, fn func(h *house) error) error {
	h := s.house(ws)
	h.mu.Lock()
	err := h.work(fn)
	after := h.after
	h.after = nil
	h.mu.Unlock()
	if err == nil {
		for _, f := range after {
			f()
		}
	}
	return err
}

func (h *house) work(fn func(h *house) error) (err error) {
	h.err, h.dirty, h.runs, h.after = nil, map[int64]bool{}, map[*flow.Run]bool{}, nil
	defer func() {
		v := recover()
		if h.db != nil {
			_ = h.db.tx.Rollback()
			h.db = nil
		}
		if v != nil {
			h.m = nil
			panic(v)
		}
		if err != nil {
			h.m = nil
		}
	}()
	if h.m == nil {
		if err := h.load(); err != nil {
			return err
		}
	}
	if err := fn(h); err != nil {
		return err
	}
	if h.err != nil {
		return h.err
	}
	h.save()
	if h.err != nil {
		return h.err
	}
	if h.db != nil {
		err := h.db.tx.Commit()
		h.db = nil
		return err
	}
	return nil
}

// tx begins the transaction with the first write.
func (h *house) tx() store {
	if h.db == nil {
		t, err := h.s.a.DB.Begin()
		if err != nil {
			panic(fmt.Sprintf("database: %v", err))
		}
		h.db = &store{t}
	}
	return *h.db
}

func (h *house) fail(err error) {
	if err != nil && h.err == nil {
		h.err = err
	}
}

func (h *house) insert(table string, r Row) int64 {
	id, err := h.tx().Insert(table, r)
	h.fail(err)
	return id
}

func (h *house) run(q string, args ...any) { h.fail(h.tx().Run(q, args...)) }

func (h *house) now() int64 { return h.m.Now.UnixMilli() }

// home reads what flows can see.
func readHome(db reader, ws int64) (*flow.Home, Row, error) {
	r, err := db.One("SELECT * FROM homes WHERE workspace_id=?", ws)
	if err != nil {
		return nil, nil, err
	}
	if r == nil {
		return nil, nil, errNoHome
	}
	loc, err := time.LoadLocation(r.S("zone"))
	if err != nil {
		loc = time.UTC
	}
	o := &flow.Home{Loc: loc, Lat: num(r, "lat"), Lon: num(r, "lon"), Placed: r.B("placed"), Mode: r.S("mode"), Base: num(r, "price"), Currency: r.S("currency"), Devs: map[int64]*flow.Dev{}, People: map[int64]*flow.Person{}}
	ds, err := db.All("SELECT d.*,COALESCE(r.name,'') AS room FROM devices d LEFT JOIN rooms r ON r.id=d.room_id AND r.workspace_id=d.workspace_id WHERE d.workspace_id=?", ws)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range ds {
		x := &flow.Dev{ID: d.I("id"), Name: d.S("name"), Room: d.S("room"), Kind: d.S("kind"), State: fromJSON[map[string]float64](d.S("state")), Since: fromJSON[map[string]int64](d.S("since")), Sim: d.S("source") == "virtual"}
		if x.State == nil {
			x.State = map[string]float64{}
		}
		if x.Since == nil {
			x.Since = map[string]int64{}
		}
		o.Devs[x.ID] = x
	}
	if o.People, err = readPeople(db, ws); err != nil {
		return nil, nil, err
	}
	rs, err := db.All("SELECT * FROM rates WHERE workspace_id=? ORDER BY from_time,id", ws)
	for _, t := range rs {
		a, _ := wall(t.S("from_time"))
		b, _ := wall(t.S("to_time"))
		p, _ := decimal(t.S("price"))
		o.Rates = append(o.Rates, flow.Rate{Name: t.S("name"), Days: t.S("days"), From: a, To: b, Price: p})
	}
	return o, r, err
}

func readPeople(db reader, ws int64) (map[int64]*flow.Person, error) {
	out := map[int64]*flow.Person{}
	rs, err := db.All("SELECT p.*,u.name FROM presence p JOIN users u ON u.id=p.user_id WHERE p.workspace_id=? AND p.share<>'off'", ws)
	for _, p := range rs {
		out[p.I("user_id")] = &flow.Person{Name: p.S("name"), Home: p.B("home"), Named: p.S("share") == "name"}
	}
	return out, err
}

func flowOf(r Row) *flow.Flow {
	d := fromJSON[flow.Doc](r.S("doc"))
	m := fromJSON[memory](r.S("memory"))
	return &flow.Flow{ID: r.I("id"), Name: r.S("name"), Doc: &d, Version: int(r.I("version")), On: r.S("status") == "on", Catch: r.B("catch"), Allow: fromJSON[[]int64](r.S("allow")), Latch: m.Latch, Vars: m.Vars, Starts: m.Starts}
}

func (h *house) load() error {
	db := reader(h.s.a.DB)
	if h.db != nil {
		db = *h.db
	}
	o, r, err := readHome(db, h.ws)
	if err != nil {
		return err
	}
	w, err := db.One("SELECT * FROM workspaces WHERE id=?", h.ws)
	if err != nil || w == nil {
		return errNoHome
	}
	h.row, h.plan = r, h.s.a.PlanOf(w)
	now := time.Now()
	clock := now
	if c := r.I("clock"); c > 0 && c < now.UnixMilli() {
		clock = time.UnixMilli(c)
	}
	m := &flow.Machine{Home: o, Now: clock, Clock: clock, Out: h, Live: true, Asked: map[string]float64{}}
	fs, err := db.All("SELECT * FROM flows WHERE workspace_id=? ORDER BY id", h.ws)
	if err != nil {
		return err
	}
	for _, f := range fs {
		m.Flows = append(m.Flows, flowOf(f))
	}
	rs, err := db.All("SELECT * FROM runs WHERE workspace_id=? AND status='open' ORDER BY id", h.ws)
	if err != nil {
		return err
	}
	for _, x := range rs {
		run := fromJSON[flow.Run](x.S("data"))
		if run.Doc == nil {
			continue
		}
		run.ID, run.Flow, run.Name = x.I("id"), x.I("flow_id"), x.S("name")
		m.Runs = append(m.Runs, &run)
	}
	cs, err := db.All("SELECT device_id,prop,val FROM commands WHERE workspace_id=? AND status IN('queued','sent') ORDER BY id", h.ws)
	if err != nil {
		return err
	}
	for _, c := range cs {
		m.Asked[flow.Key(c.I("device_id"), c.S("prop"))] = num(c, "val")
	}
	h.meter = map[int64]int64{}
	ds, err := db.All("SELECT id,metered FROM devices WHERE workspace_id=?", h.ws)
	for _, d := range ds {
		h.meter[d.I("id")] = d.I("metered")
	}
	h.m, h.saved = m, clock.UnixMilli()
	m.Ready()
	return err
}

func (h *house) save() {
	for _, f := range h.m.Flows {
		if f.Changed {
			f.Changed = false
			h.run("UPDATE flows SET memory=? WHERE id=?", toJSON(memory{f.Latch, f.Vars, f.Starts}), f.ID)
		}
	}
	for r := range h.runs {
		if slices.Contains(h.m.Runs, r) {
			h.run("UPDATE runs SET data=? WHERE id=?", toJSON(r), r.ID)
		}
	}
	for id := range h.dirty {
		if x := h.m.Devs[id]; x != nil {
			h.run("UPDATE devices SET state=?,since=?,metered=? WHERE id=?", toJSON(x.State), toJSON(x.Since), h.meter[id], id)
		}
	}
	// the clock goes with every other write, so after a crash nothing is done twice
	if h.db != nil || h.now()-h.saved > 30_000 {
		h.saved = h.now()
		h.run("UPDATE homes SET clock=?,mode=? WHERE workspace_id=?", h.m.Clock.UnixMilli(), h.m.Mode, h.ws)
	}
}

func (h *house) later(fn func()) {
	if !h.quiet {
		h.after = append(h.after, fn)
	}
}

func (h *house) moment(kind string, r Row, c flow.Cause) int64 {
	r["workspace_id"], r["kind"], r["cause"] = h.ws, kind, toJSON(c)
	if r["at"] == nil {
		r["at"] = h.now()
	}
	if r["flow_id"] == nil {
		r["flow_id"], r["run_id"] = c.Flow, c.Run
	}
	if r["user_id"] == nil {
		r["user_id"] = c.User
	}
	return h.insert("moments", r)
}

// Changed implements flow.Out.
func (h *house) Changed(e flow.Event, old float64, had bool) int64 {
	x := h.m.Devs[e.Dev]
	if e.Prop == "power" {
		h.count(x, old, had, e.At)
	}
	h.dirty[e.Dev] = true
	r := Row{"at": e.At, "device_id": e.Dev, "prop": e.Prop, "val": e.Val, "text": h.m.State(e.Dev, e.Prop, e.Val)}
	if had {
		r["old"] = old
	}
	id := h.moment("change", r, e.Cause)
	p := flow.KindOf(x.Kind).Prop(e.Prop)
	h.publish(Row{"dev": e.Dev, "prop": e.Prop, "val": e.Val, "shown": p.Shown(e.Val), "text": r["text"], "id": id})
	return id
}

func (h *house) publish(v Row) {
	h.later(func() { h.s.a.Hub.Publish(fmt.Sprintf("ws:%d", h.ws), "home", v) })
}

// Late implements flow.Out.
func (h *house) Late(e flow.Event) {
	h.moment("late", Row{"at": e.At, "device_id": e.Dev, "prop": e.Prop, "val": e.Val, "text": "Arrived after a newer report and changed nothing: " + h.m.State(e.Dev, e.Prop, e.Val)}, e.Cause)
}

const (
	commandLife   = 30 * time.Second
	sensitiveLife = 15 * time.Second
)

// Command implements flow.Out. A virtual device obeys at once; for a real one the command is queued.
func (h *house) Command(x *flow.Dev, prop string, v float64, c flow.Cause) bool {
	if x.Sim {
		return true
	}
	b := h.tx().Int("SELECT bridge_id FROM devices WHERE id=?", x.ID)
	life := commandLife
	if flow.KindOf(x.Kind).Sensitive {
		life = sensitiveLife
	}
	// a newer wish replaces one that has not left yet
	h.run("UPDATE commands SET status='replaced' WHERE device_id=? AND prop=? AND status='queued'", x.ID, prop)
	h.insert("commands", Row{"workspace_id": h.ws, "bridge_id": b, "device_id": x.ID, "prop": prop, "val": v, "cause": toJSON(c), "until": h.now() + life.Milliseconds(), "created_at": h.now()})
	h.later(func() { h.s.ring(b) })
	h.publish(Row{"dev": x.ID, "prop": prop, "asked": v})
	return false
}

// Mode implements flow.Out.
func (h *house) Mode(old string, c flow.Cause) int64 {
	h.run("UPDATE homes SET mode=? WHERE workspace_id=?", h.m.Mode, h.ws)
	h.publish(Row{"mode": h.m.Mode})
	return h.moment("mode", Row{"text": "The home was set from " + old + " to " + h.m.Mode, "prop": h.m.Mode}, c)
}

// Began implements flow.Out.
func (h *house) Began(r *flow.Run) {
	r.ID = h.insert("runs", Row{"workspace_id": h.ws, "flow_id": r.Flow, "name": r.Name, "version": r.Version, "cause": toJSON(r.Cause), "data": toJSON(r), "began": r.Began})
	h.runs[r] = true
	h.run("UPDATE flows SET ran_at=? WHERE id=?", r.Began, r.Flow)
	h.publish(Row{"flow": r.Flow, "run": r.ID})
}

// Saved implements flow.Out.
func (h *house) Saved(r *flow.Run) { h.runs[r] = true; h.tx() }

// Ended implements flow.Out.
func (h *house) Ended(r *flow.Run, how string) {
	h.run("UPDATE runs SET status='ended',how=?,ended=?,data='' WHERE id=?", how, h.now(), r.ID)
	h.publish(Row{"flow": r.Flow, "run": r.ID, "ended": how})
	if how == "given up after a power cut" {
		c := flow.Cause{Kind: "flow", Flow: r.Flow, Run: r.ID}
		h.moment("guard", Row{"text": "“" + r.Name + "” was in the middle of a wait when the power went. It was more than 3 hours late and was ended."}, c)
	}
}

// Step implements flow.Out.
func (h *house) Step(r *flow.Run, card, kind, text string) {
	h.insert("steps", Row{"run_id": r.ID, "at": h.now(), "card": card, "kind": kind, "text": text})
	if kind == "refused" || kind == "fight" {
		h.moment("guard", Row{"text": text}, flow.Cause{Kind: "flow", Flow: r.Flow, Run: r.ID, Card: card})
		if kind == "refused" {
			h.warn(fmt.Sprintf("refused:%d:%s", r.Flow, card), fmt.Sprintf("“%s”: %s", platform.Trunc(50, r.Name), text), fmt.Sprintf("/app/history/%d", r.ID))
		}
	}
}

// warn tells the editors at most once an hour about the same thing.
func (h *house) warn(key, text, href string) {
	h.later(func() {
		if h.s.a.Allow(fmt.Sprintf("warn:%d:%s", h.ws, key), 1, time.Hour) {
			h.s.a.NotifyWorkspace(h.ws, "editor", platform.Trunc(200, text), href)
		}
	})
}

// Skipped implements flow.Out.
func (h *house) Skipped(f *flow.Flow, c flow.Cause, why string) {
	h.run("UPDATE flows SET skip=?,skip_at=? WHERE id=?", why, h.now(), f.ID)
}

// Guard implements flow.Out.
func (h *house) Guard(f *flow.Flow, _ flow.Cause, why string, pause bool) {
	h.moment("guard", Row{"text": "“" + f.Name + "”: " + why}, flow.Cause{Kind: "flow", Flow: f.ID})
	if pause {
		h.run("UPDATE flows SET status='paused',why=? WHERE id=?", why, f.ID)
	}
	h.warn(fmt.Sprintf("guard:%d", f.ID), fmt.Sprintf("“%s”: %s", platform.Trunc(50, f.Name), why), fmt.Sprintf("/app/flows/%d", f.ID))
}

// Missed implements flow.Out.
func (h *house) Missed(f *flow.Flow, n int, last time.Time, made bool) {
	t := fmt.Sprintf("“%s” should have started %s while the power was away, last at %s. ", f.Name, plural(int64(n), "time", "times"), last.In(h.m.Loc).Format("15:04"))
	if made {
		t += "It makes up for this once now."
	} else if f.Catch {
		t += "That is too long ago to make up for."
	} else {
		t += "It is set not to make up for this."
	}
	h.moment("cut", Row{"text": t}, flow.Cause{Kind: "flow", Flow: f.ID})
}

// Say implements flow.Out.
func (h *house) Say(r *flow.Run, text string) {
	h.moment("say", Row{"text": text}, flow.Cause{Kind: "flow", Flow: r.Flow, Run: r.ID})
	h.later(func() {
		h.s.a.NotifyWorkspace(h.ws, "viewer", text, fmt.Sprintf("/app/history/%d", r.ID))
	})
}

// count adds the energy that a device used at a steady power up to a moment, hour by hour at the price of the time.
func (h *house) count(x *flow.Dev, watts float64, known bool, to int64) {
	from := h.meter[x.ID]
	h.meter[x.ID] = max(from, to)
	h.dirty[x.ID] = true
	if !known || from == 0 || to <= from || to-from > 10*60_000 || watts <= 0 {
		return // nobody knows what happened in a longer gap
	}
	const quarter = 15 * 60_000
	for at := from; at < to; {
		end := min(to, (at/quarter+1)*quarter)
		wh := watts * float64(end-at) / 3600_000
		h.run("INSERT INTO energy(device_id,hour,wh,cost) VALUES(?,?,?,?) ON CONFLICT(device_id,hour) DO UPDATE SET wh=wh+excluded.wh,cost=cost+excluded.cost", x.ID, at/3600_000, wh, wh/1000*h.m.Price(time.UnixMilli(at)))
		at = end
	}
}

// advance lets the time pass in a home up to now.
func (h *house) advance(now time.Time) {
	gap := now.Sub(h.m.Now)
	if h.m.Live && gap > flow.Outage && !h.quiet {
		h.moment("cut", Row{"text": fmt.Sprintf("The server was away for %s, from %s to %s.", span(gap), h.m.Now.In(h.m.Loc).Format("15:04"), now.In(h.m.Loc).Format("15:04"))}, flow.Cause{Kind: "home"})
		h.run("UPDATE homes SET cut_at=? WHERE workspace_id=?", now.UnixMilli(), h.ws)
	}
	h.m.Advance(now)
	if m := now.UnixMilli() / 60_000; m != h.pulse {
		h.pulse = m
		for _, x := range h.m.Devs {
			if w, ok := x.State["power"]; ok {
				h.count(x, w, true, now.UnixMilli())
			}
		}
	}
}

func span(d time.Duration) string {
	m := int(math.Round(d.Minutes()))
	if m < 120 {
		return plural(int64(max(1, m)), "minute", "minutes")
	}
	if m < 48*60 {
		return plural(int64(m/60), "hour", "hours") + " " + plural(int64(m%60), "minute", "minutes")
	}
	return plural(int64(m/1440), "day", "days")
}

// expire gives up commands that nobody carried out in time. They are never sent again.
func (h *house) expire() {
	rs, err := h.s.a.DB.All("SELECT * FROM commands WHERE workspace_id=? AND status IN('queued','sent') AND until<?", h.ws, h.now())
	h.fail(err)
	for _, r := range rs {
		st, why := "expired", "The bridge did not fetch the command in time. It was not carried out and will not be."
		if r.S("status") == "sent" {
			if h.now() < r.I("until")+15_000 {
				continue
			}
			st, why = "unknown", "The bridge fetched the command, but no confirmation came."
		}
		h.lost(r, st, why)
	}
}

func (h *house) lost(r Row, st, why string) {
	n, err := h.tx().Changed("UPDATE commands SET status=?,error=? WHERE id=? AND status IN('queued','sent')", st, why, r.I("id"))
	h.fail(err)
	if n == 0 {
		return
	}
	id, prop := r.I("device_id"), r.S("prop")
	delete(h.m.Asked, flow.Key(id, prop))
	act := h.m.Act(id, prop, flow.Val{N: num(r, "val")})
	h.moment("failed", Row{"device_id": id, "prop": prop, "val": num(r, "val"), "text": "Not confirmed: " + act + ". " + why}, fromJSON[flow.Cause](r.S("cause")))
	h.publish(Row{"dev": id, "prop": prop, "lost": true})
	h.warn(fmt.Sprintf("lost:%d", id), "Not confirmed: "+act+". "+why, fmt.Sprintf("/app/devices/%d", id))
}

// tick runs every home that has something to do.
func (s *service) tick(context.Context) {
	now := time.Now()
	rs, err := s.a.DB.All("SELECT h.workspace_id,h.sim FROM homes h JOIN workspaces w ON w.id=h.workspace_id WHERE w.status='active' AND EXISTS(SELECT 1 FROM devices d WHERE d.workspace_id=h.workspace_id)")
	if err != nil {
		slog.Error("homes", "err", err)
		return
	}
	for _, r := range rs {
		err := s.with(r.I("workspace_id"), func(h *house) error {
			minute := now.UnixMilli()/60_000 != h.pulse
			if minute {
				// people who left the workspace or changed their mind
				p, err := readPeople(s.a.DB, h.ws)
				if err != nil {
					return err
				}
				for id, x := range h.m.People {
					if p[id] == nil {
						delete(h.m.People, id)
					} else {
						x.Named, x.Name = p[id].Named, p[id].Name
					}
				}
			}
			h.advance(now)
			h.expire()
			if minute && r.B("sim") {
				h.live(now, r.I("sim") == 2)
			}
			return nil
		})
		if err != nil {
			slog.Error("home", "id", r.I("workspace_id"), "err", err)
		}
	}
}
