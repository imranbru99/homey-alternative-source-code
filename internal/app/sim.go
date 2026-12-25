package app

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// The simulated home behaves like a small house: rooms cool down and warm up, somebody walks through the hall,
// the washing machine draws power while it runs. Everything follows from the time, so it can be made up for past days too.

type simDevice struct{ sim, name, kind, room string }

var simDevices = []simDevice{
	{"door", "Front door", "contact", "Hall"}, {"lock", "Front door lock", "lock", "Hall"}, {"motion", "Hall motion", "motion", "Hall"}, {"hall", "Hall light", "light", "Hall"},
	{"living", "Living room light", "light", "Living room"}, {"inside", "Living room thermometer", "climate", "Living room"}, {"heater", "Living room heater", "heater", "Living room"}, {"blind", "Living room blind", "blind", "Living room"},
	{"night", "Bedside button", "button", "Bedroom"}, {"bed", "Bedroom light", "light", "Bedroom"},
	{"washer", "Washing machine", "plug", "Utility room"}, {"leak", "Washing machine floor", "leak", "Utility room"}, {"fridge", "Fridge", "plug", "Kitchen"}, {"smoke", "Kitchen smoke detector", "smoke", "Kitchen"},
	{"garage", "Garage door", "garage", "Outside"}, {"outside", "Garden thermometer", "climate", "Outside"}, {"lux", "Garden daylight", "lux", "Outside"},
	{"meter", "Main meter", "meter", "Utility room"},
}

var simStart = map[string]map[string]float64{
	"door": {"open": 0}, "lock": {"locked": 1}, "motion": {"motion": 0}, "hall": {"on": 0, "level": 40}, "living": {"on": 0, "level": 60}, "inside": {"temperature": 20.4, "humidity": 46},
	"heater": {"on": 0, "power": 0}, "blind": {"position": 0}, "night": {}, "bed": {"on": 0, "level": 50}, "washer": {"on": 0, "power": 0}, "leak": {"wet": 0}, "fridge": {"on": 1, "power": 2},
	"smoke": {"smoke": 0}, "garage": {"open": 0}, "outside": {"temperature": 9, "humidity": 71}, "lux": {"lux": 0}, "meter": {"power": 130},
}

func chance(what string, n int64) float64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s/%d", what, n)
	x := h.Sum64()
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return float64(x%1_000_003) / 1_000_003
}

type simulation struct {
	id   map[string]int64
	warm float64 // the exact temperature between two reports
}

func (h *house) roles() map[string]int64 {
	out := map[string]int64{}
	rs, err := h.s.a.DB.All("SELECT id,sim FROM devices WHERE workspace_id=? AND sim<>''", h.ws)
	if h.db != nil {
		rs, err = h.db.All("SELECT id,sim FROM devices WHERE workspace_id=? AND sim<>''", h.ws)
	}
	h.fail(err)
	for _, r := range rs {
		out[r.S("sim")] = r.I("id")
	}
	return out
}

var warmth = struct {
	m map[int64]float64
}{map[int64]float64{}}

// live makes one minute happen in a simulated home.
func (h *house) live(now time.Time, people bool) {
	s := &simulation{id: h.roles()}
	h.s.mu.Lock()
	s.warm = warmth.m[h.ws]
	h.s.mu.Unlock()
	s.minute(h.m, now)
	if people { // only the invented people of the demo
		h.outings(now)
	}
	h.s.mu.Lock()
	warmth.m[h.ws] = s.warm
	h.s.mu.Unlock()
}

// away reports whether the invented people are out at a time, and whether they have just left or come back.
func outing(t time.Time) (out, leave, back bool) {
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return
	}
	d := t.Unix() / 86400
	a := 8*60 + int(chance("leave", d)*20)
	b := 17*60 + int(chance("back", d)*40)
	m := t.Hour()*60 + t.Minute()
	return m >= a && m < b, m == a, m == b
}

func (s *simulation) minute(m *flow.Machine, now time.Time) {
	t := now.In(m.Loc)
	n := now.Unix() / 60
	get := func(who, prop string) float64 {
		if x := m.Devs[s.id[who]]; x != nil {
			return x.State[prop]
		}
		return 0
	}
	put := func(who, prop string, v float64) {
		if x := m.Devs[s.id[who]]; x != nil && (x.State[prop] != v || prop == "pressed") {
			m.Report(flow.Event{At: max(now.UnixMilli(), x.Since[prop]), Dev: x.ID, Prop: prop, Val: v, Cause: flow.Cause{Kind: "device", Text: "simulated"}})
		}
	}
	hour := float64(t.Hour()) + float64(t.Minute())/60
	out := 9 - 8*math.Cos(2*math.Pi*float64(t.YearDay()-20)/365) + 4*math.Sin(2*math.Pi*(hour-9)/24) + 2*chance("weather", n/1440)
	if n%15 == 0 {
		put("outside", "temperature", math.Round(out*10)/10)
	}
	if n%30 == 0 {
		put("outside", "humidity", math.Round(72-10*math.Sin(2*math.Pi*(hour-9)/24)))
		put("inside", "humidity", math.Round(45+4*chance("air", n/30)))
	}
	if n%10 == 0 {
		lux := 0.0
		if m.Placed && m.SunUp(now) {
			lux = math.Round(300 + 14000*math.Max(0, math.Sin(math.Pi*(hour-6)/13))*(.4+.6*chance("cloud", n/60)))
		}
		put("lux", "lux", lux)
	}
	// warmth
	if s.warm < 5 || math.Abs(s.warm-get("inside", "temperature")) > .3 {
		s.warm = get("inside", "temperature")
	}
	s.warm += (out + 2 - s.warm) / 1700
	if get("heater", "on") == 1 {
		s.warm += .032
	}
	if math.Abs(s.warm-get("inside", "temperature")) >= .1 {
		put("inside", "temperature", math.Round(s.warm*10)/10)
	}
	// people in the hall
	gone, leave, back := outing(t)
	p := .015
	switch {
	case gone:
		p = 0
	case hour >= 6.4 && hour < 8.5:
		p = .3
	case hour >= 8.5 && hour < 17:
		p = .1
	case hour >= 17 && hour < 23:
		p = .17
	}
	if leave || back {
		put("lock", "locked", 0)
		put("door", "open", 1)
		put("motion", "motion", 1)
	} else {
		if get("door", "open") == 1 && now.UnixMilli()-sinceOf(m, s.id["door"], "open") > 50_000 {
			put("door", "open", 0)
		}
		if chance("walk", n) < p {
			put("motion", "motion", 1)
		} else if chance("still", n) < .7 {
			put("motion", "motion", 0)
		}
	}
	if t.Hour() == 23 && t.Minute() == int(chance("sleep", n/1440)*20) {
		put("night", "pressed", 1)
	}
	// machines
	ran := float64(now.UnixMilli()-sinceOf(m, s.id["washer"], "on")) / 60000
	w := 0.0
	if get("washer", "on") == 1 {
		switch {
		case ran < 22:
			w = 1900 + math.Round(60*chance("wash", n/5))
		case ran < 80:
			w = 210 + math.Round(80*chance("wash", n/5))
		default:
			w = 3
		}
	}
	put("washer", "power", w)
	f := 0.0
	if get("fridge", "on") == 1 {
		if f = 2; n%48 < 16 {
			f = 88
		}
	}
	put("fridge", "power", f)
	heat := 1500 * get("heater", "on")
	put("heater", "power", heat)
	if n%5 == 0 {
		sum := 95 + w + f + heat + 9*(get("hall", "on")+get("living", "on")+get("bed", "on")) + math.Round(40*chance("base", n/20))
		if !gone && (hour > 18.4 && hour < 19.1 || hour > 7 && hour < 7.3) {
			sum += 1400
		}
		if !gone && hour > 19 && hour < 23 {
			sum += 130
		}
		put("meter", "power", sum)
	}
}

func sinceOf(m *flow.Machine, id int64, prop string) int64 {
	if x := m.Devs[id]; x != nil {
		return x.Since[prop]
	}
	return 0
}

type simFlow struct {
	name, note, doc, status, origin string
	catch, unread                   bool
	allow                           []string
}

// The placeholders in the flows stand for the simulated devices.
var simFlows = []simFlow{
	{name: "Hall light in the dark", note: "Low light, so nobody is dazzled at night.", status: "on", doc: `{"when":[{"do":"device","dev":"@motion","prop":"motion","op":"is","val":{"n":1}}],"if":[{"do":"sun","sun":"down"},{"do":"mode","mode":"away","not":true}],"then":[{"do":"set","dev":"@hall","prop":"level","val":{"n":40}},{"do":"await","if":[{"do":"device","dev":"@motion","prop":"motion","op":"is","val":{"n":0}}],"max":60},{"do":"wait","secs":120},{"do":"set","dev":"@hall","prop":"on","val":{"n":0}}]}`},
	{name: "Keep the living room warm", note: "Two limits instead of one, so the heater does not switch all the time.", status: "on", catch: true, allow: []string{"heater"}, doc: `{"when":[{"do":"device","dev":"@inside","prop":"temperature","op":"changes"},{"do":"mode","mode":"away"}],"if":[{"do":"mode","mode":"away","not":true}],"then":[{"do":"if","if":[{"do":"mode","mode":"night"}],"then":[{"do":"keep","dev":"@heater","sensor":"@inside","val":{"n":18},"gap":0.6}],"else":[{"do":"keep","dev":"@heater","sensor":"@inside","val":{"n":20.5},"gap":0.6}]}],"else":[{"do":"set","dev":"@heater","prop":"on","val":{"n":0}}]}`},
	{name: "The last one leaves", status: "on", allow: []string{"lock"}, doc: `{"when":[{"do":"leave"}],"then":[{"do":"mode","mode":"away"},{"do":"set","dev":"@living","prop":"on","val":{"n":0}},{"do":"set","dev":"@bed","prop":"on","val":{"n":0}},{"do":"await","if":[{"do":"device","dev":"@door","prop":"open","op":"is","val":{"n":0}}],"max":5},{"do":"if","if":[{"do":"device","dev":"@door","prop":"open","op":"is","val":{"n":0}}],"then":[{"do":"set","dev":"@lock","prop":"locked","val":{"n":1}}],"else":[{"do":"say","text":"Everybody is out and the front door is still open."}]}]}`},
	{name: "Somebody comes home", status: "on", doc: `{"when":[{"do":"arrive"}],"then":[{"do":"mode","mode":"day"},{"do":"if","if":[{"do":"sun","sun":"down"}],"then":[{"do":"set","dev":"@living","prop":"level","val":{"n":60}}]}]}`},
	{name: "Good night", note: "The button next to the bed.", status: "on", allow: []string{"lock"}, doc: `{"when":[{"do":"device","dev":"@night","prop":"pressed","op":"is"}],"then":[{"do":"mode","mode":"night"},{"do":"set","dev":"@living","prop":"on","val":{"n":0}},{"do":"set","dev":"@blind","prop":"position","val":{"n":0}},{"do":"set","dev":"@lock","prop":"locked","val":{"n":1}},{"do":"wait","secs":300},{"do":"set","dev":"@bed","prop":"on","val":{"n":0}}]}`},
	{name: "Good morning", status: "on", catch: true, doc: `{"when":[{"do":"time","at":"06:40","days":[1,2,3,4,5]},{"do":"time","at":"08:15","days":[6,7]}],"if":[{"do":"mode","mode":"away","not":true}],"then":[{"do":"mode","mode":"day"},{"do":"set","dev":"@blind","prop":"position","val":{"n":100}}]}`},
	{name: "Wash when power is cheap", note: "Fill the machine in the evening. It starts with the first cheap hour.", status: "on", doc: `{"when":[{"do":"cheap","hours":5}],"if":[{"do":"days","days":[1,3,6]}],"then":[{"do":"set","dev":"@washer","prop":"on","val":{"n":1}},{"do":"wait","secs":5400},{"do":"set","dev":"@washer","prop":"on","val":{"n":0}}]}`},
	{name: "Living room light in the evening", status: "on", doc: `{"when":[{"do":"sun","sun":"sunset","offset":20}],"if":[{"do":"home"}],"then":[{"do":"set","dev":"@living","prop":"level","val":{"n":70}}]}`},
	{name: "Front door left open", status: "on", doc: `{"when":[{"do":"device","dev":"@door","prop":"open","op":"is","val":{"n":1},"for":10}],"then":[{"do":"repeat","max":3,"secs":600,"if":[{"do":"device","dev":"@door","prop":"open","op":"is","val":{"n":0}}],"then":[{"do":"say","text":"The front door has been open for a while."}]}]}`},
	{name: "Cosy evenings", note: "An idea, not switched on yet.", status: "off", doc: `{"when":[{"do":"sun","sun":"sunset","offset":20}],"then":[{"do":"set","dev":"@living","prop":"level","val":{"n":25}},{"do":"set","dev":"@blind","prop":"position","val":{"n":0}}]}`},
}

func (s *service) fillFlow(doc string, id map[string]int64) *flow.Doc {
	for k, v := range id {
		doc = strings.ReplaceAll(doc, `"@`+k+`"`, fmt.Sprint(v))
	}
	d := fromJSON[flow.Doc](doc)
	flow.Tidy(&d)
	return &d
}

// makeHome fills an empty home with simulated devices, flows and some days that these flows have really run through.
func (s *service) makeHome(ws, owner int64, days int, folk bool) error {
	if err := s.with(ws, func(h *house) error {
		if len(h.m.Devs) > 0 {
			return platform.UserError("This home already has devices.")
		}
		if lim := h.plan.Limits["devices"]; lim >= 0 && lim < int64(len(simDevices)) {
			return platform.UserError("The simulated home does not fit into your plan.")
		}
		start := flow.DayStart(time.Now(), h.m.Loc, -days)
		if !h.m.Placed {
			h.run("UPDATE homes SET placed=1,lat=52.52,lon=13.405,zone='Europe/Berlin',currency='EUR',price=0.31 WHERE workspace_id=?", ws)
			loc, _ := time.LoadLocation("Europe/Berlin")
			start = flow.DayStart(time.Now(), loc, -days)
		}
		sim := 1
		if folk {
			sim = 2
		}
		h.run("UPDATE homes SET sim=?,mode='day' WHERE workspace_id=?", sim, ws)
		if h.tx().Int("SELECT COUNT(*) FROM rates WHERE workspace_id=?", ws) == 0 {
			for _, r := range [][5]string{{"Evening peak", "weekdays", "17:00", "20:00", "0.42"}, {"Night", "every day", "23:00", "05:00", "0.19"}, {"Weekend midday", "weekend", "11:00", "15:00", "0.22"}} {
				h.insert("rates", Row{"workspace_id": ws, "created_by": owner, "created_at": start.Unix(), "name": r[0], "days": r[1], "from_time": r[2], "to_time": r[3], "price": r[4]})
			}
		}
		rooms := map[string]int64{}
		for _, r := range h.mustAll("SELECT id,name FROM rooms WHERE workspace_id=?", ws) {
			rooms[r.S("name")] = r.I("id")
		}
		for _, d := range simDevices {
			if rooms[d.room] == 0 {
				floor := "0"
				if d.room == "Bedroom" {
					floor = "1"
				}
				rooms[d.room] = h.insert("rooms", Row{"workspace_id": ws, "created_by": owner, "created_at": start.Unix(), "name": d.room, "floor": floor})
			}
			since := map[string]int64{}
			for k := range simStart[d.sim] {
				since[k] = start.UnixMilli()
			}
			h.insert("devices", Row{"workspace_id": ws, "room_id": rooms[d.room], "name": d.name, "kind": d.kind, "sim": d.sim, "state": toJSON(simStart[d.sim]), "since": toJSON(since), "metered": start.UnixMilli(), "created_at": start.Unix()})
		}
		id := h.roles()
		for _, f := range simFlows {
			d := s.fillFlow(f.doc, id)
			allow := []int64{}
			for _, k := range f.allow {
				allow = append(allow, id[k])
			}
			if f.origin == "" {
				f.origin = "person"
			}
			n := h.insert("flows", Row{"workspace_id": ws, "name": f.name, "note": f.note, "doc": toJSON(d), "status": f.status, "catch": f.catch, "allow": toJSON(allow), "origin": f.origin, "unread": f.unread, "created_by": owner, "created_at": start.Unix(), "updated_at": start.Unix()})
			h.insert("versions", Row{"flow_id": n, "n": 1, "name": f.name, "doc": toJSON(d), "note": "First version", "user_id": owner, "created_at": start.Unix()})
		}
		if h.err != nil {
			return h.err
		}
		// the days run through the same machine as the live home
		if err := h.load(); err != nil {
			return err
		}
		h.quiet = true
		defer func() { h.quiet = false }()
		h.m.Now, h.m.Clock = start, start
		for _, f := range h.m.Flows {
			f.Latch = nil
		}
		h.m.Ready()
		house := &simulation{id: id}
		for t := start.Add(time.Minute); t.Before(time.Now()); t = t.Add(time.Minute) {
			h.advance(t)
			house.minute(h.m, t)
			if folk {
				h.outings(t)
			}
			if h.err != nil {
				return h.err
			}
		}
		h.advance(time.Now())
		return nil
	}); err != nil {
		return err
	}
	s.forget(ws)
	return nil
}

func (h *house) mustAll(q string, args ...any) []Row {
	rs, err := h.tx().All(q, args...)
	h.fail(err)
	return rs
}

// outings lets the people of the demo leave and come home.
func (h *house) outings(t time.Time) {
	_, leave, back := outing(t.In(h.m.Loc))
	if !leave && !back {
		return
	}
	for id := range h.m.People {
		h.present(id, back)
	}
}
