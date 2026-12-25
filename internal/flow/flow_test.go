package flow

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

type log struct {
	m      *Machine
	lines  []string
	sent   []string
	real   bool
	n      int64
	begun  int
	ended  []string
	pauses int
	missed []string
}

func (l *log) add(f string, a ...any) { l.lines = append(l.lines, fmt.Sprintf(f, a...)) }
func (l *log) Changed(e Event, old float64, had bool) int64 {
	l.n++
	l.add("changed %s=%s by %s", Key(e.Dev, e.Prop), Number(e.Val), e.Cause.Kind)
	return l.n
}
func (l *log) Late(e Event) { l.add("late %s", Key(e.Dev, e.Prop)) }
func (l *log) Command(x *Dev, p string, v float64, c Cause) bool {
	l.sent = append(l.sent, fmt.Sprintf("%s %s=%s", l.m.Now.UTC().Format("15:04:05"), Key(x.ID, p), Number(v)))
	return !l.real
}
func (l *log) Mode(string, Cause) int64 { l.n++; l.add("mode"); return l.n }
func (l *log) Began(r *Run)             { l.n++; r.ID = l.n; l.begun++ }
func (l *log) Saved(*Run)               {}
func (l *log) Ended(r *Run, how string) { l.ended = append(l.ended, how) }
func (l *log) Step(r *Run, card, kind, text string) {
	l.add("%s %s: %s", kind, card, text)
}
func (l *log) Skipped(f *Flow, c Cause, why string) { l.add("skipped %s", why) }
func (l *log) Guard(f *Flow, c Cause, why string, pause bool) {
	l.add("guard %s", why)
	if pause {
		l.pauses++
	}
}
func (l *log) Missed(f *Flow, n int, t time.Time, made bool) {
	l.missed = append(l.missed, fmt.Sprintf("%d %v", n, made))
}
func (l *log) Say(r *Run, s string) { l.add("say %s", s) }
func (l *log) has(s string) bool    { return strings.Contains(strings.Join(l.lines, "\n"), s) }
func (l *log) count(s string) int   { return strings.Count(strings.Join(l.lines, "\n"), s) }

const (
	lamp = iota + 1
	hall
	motion
	thermo
	heater
	lock
	button
	power
)

func home(zone string) *Home {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		panic(err)
	}
	h := &Home{Loc: loc, Lat: 59.9139, Lon: 10.7522, Placed: true, Mode: "day", Currency: "EUR", Base: .3,
		Rates: []Rate{{"Night", "every day", 23 * 60, 6 * 60, .1}, {"Evening", "weekdays", 17 * 60, 20 * 60, .5}},
		Devs:  map[int64]*Dev{}, People: map[int64]*Person{1: {"Ada", false, true}, 2: {"Bo", false, false}}}
	for id, x := range map[int64][2]string{lamp: {"Lamp", "light"}, hall: {"Hall light", "light"}, motion: {"Hall motion", "motion"}, thermo: {"Living room", "climate"}, heater: {"Heater", "heater"}, lock: {"Front door", "lock"}, button: {"Bedside button", "button"}, power: {"Washer", "plug"}} {
		s := map[string]float64{}
		for _, p := range KindOf(x[1]).Props {
			if p.Type != "moment" {
				s[p.Name] = 0
			}
		}
		h.Devs[id] = &Dev{ID: id, Name: x[0], Kind: x[1], State: s, Since: map[string]int64{}}
	}
	return h
}

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04:05", s)
	if err != nil {
		panic(err)
	}
	return t
}

func machine(t *testing.T, h *Home, now time.Time, docs ...string) (*Machine, *log) {
	t.Helper()
	m := &Machine{Home: h, Now: now, Clock: now}
	for i, s := range docs {
		d := &Doc{}
		if err := json.Unmarshal([]byte(s), d); err != nil {
			t.Fatal(err, s)
		}
		Tidy(d)
		if p := Check(d, h); len(p) > 0 {
			t.Fatalf("flow %d: %v", i+1, p)
		}
		m.Flows = append(m.Flows, &Flow{ID: int64(i + 1), Name: fmt.Sprintf("F%d", i+1), Doc: d, On: true})
	}
	l := &log{m: m}
	m.Out = l
	m.Ready()
	return m, l
}

func (m *Machine) put(dev int64, prop string, v float64) {
	m.Report(Event{At: m.Now.UnixMilli(), Dev: dev, Prop: prop, Val: v, Cause: Cause{Kind: "device"}})
}

func TestSun(t *testing.T) {
	// Expected times come from an independent calculator (sunrise-sunset.org), looked up for these places and days.
	for _, c := range []struct {
		lat, lon  float64
		rise, set string
	}{
		{59.9139, 10.7522, "2026-06-21 01:53:39", "2026-06-21 20:43:57"},
		{69.6492, 18.9553, "2026-03-01 06:09:04", "2026-03-01 15:43:55"},
		{-33.8688, 151.2093, "2026-12-20 18:40:40", "2026-12-21 09:05:22"},
		{51.5074, -0.1278, "2026-10-25 06:41:52", "2026-10-25 16:47:16"},
		{0, 0, "2026-03-20 06:04:03", "2026-03-20 18:10:51"},
	} {
		d := at(c.set)
		rise, set, _, ok := Sun(d.Year(), d.Month(), d.Day(), c.lat, c.lon)
		if !ok || math.Abs(rise.Sub(at(c.rise)).Seconds()) > 90 || math.Abs(set.Sub(at(c.set)).Seconds()) > 90 {
			t.Errorf("%v %v: %v %v, expected %s %s", c.lat, c.lon, rise, set, c.rise, c.set)
		}
	}
	// Tromsø: midnight sun in June, polar night in December
	if _, _, up, ok := Sun(2026, 6, 21, 69.6492, 18.9553); ok || !up {
		t.Error("midnight sun")
	}
	if _, _, up, ok := Sun(2026, 12, 21, 69.6492, 18.9553); ok || up {
		t.Error("polar night")
	}
	h := home("Europe/Oslo")
	h.Lat, h.Lon = 69.6492, 18.9553
	if !h.SunUp(at("2026-06-21 23:00:00")) || h.SunUp(at("2026-12-21 11:00:00")) {
		t.Error("sun at high latitude")
	}
	if n := h.SunEvents("sunset", 0, at("2026-06-01 00:00:00"), at("2026-07-01 00:00:00")); len(n) != 0 {
		t.Error("a sunset in the midnight sun", n)
	}
	for d := at("2026-01-01 12:00:00"); d.Year() < 2027; d = d.AddDate(0, 0, 1) {
		for _, lat := range []float64{-90, -89.9, -66.5, 0, 66.5, 69.6, 89.9, 90} {
			for _, lon := range []float64{-180, -75, 0, 179.9} {
				rise, set, _, ok := Sun(d.Year(), d.Month(), d.Day(), lat, lon)
				if ok && !(rise.Before(set) && set.Sub(rise) < 24*time.Hour+10*time.Minute) {
					t.Fatal(lat, lon, d, rise, set)
				}
			}
		}
	}
}

func TestClockChange(t *testing.T) {
	h := home("Europe/Berlin")
	for _, c := range []struct{ day, clock, want string }{
		{"2026-03-29", "02:30", "2026-03-29 01:00:00"}, // does not exist: at the jump
		{"2026-03-29", "03:30", "2026-03-29 01:30:00"},
		{"2026-10-25", "02:30", "2026-10-25 00:30:00"}, // exists twice: the first one
		{"2026-10-25", "03:00", "2026-10-25 02:00:00"},
		{"2026-07-01", "00:00", "2026-06-30 22:00:00"},
	} {
		d, n := at(c.day+" 00:00:00"), 0
		n, _ = clock(c.clock)
		if got := Occur(h.Loc, d.Year(), d.Month(), d.Day(), n).UTC().Format("2006-01-02 15:04:05"); got != c.want {
			t.Errorf("%s %s: %s, expected %s", c.day, c.clock, got, c.want)
		}
	}
	// a zone that skips midnight itself, and one that moves by half an hour
	for _, z := range []string{"America/Santiago", "Australia/Lord_Howe", "Africa/Cairo", "Asia/Kathmandu"} {
		h := home(z)
		n := 0
		for d := at("2026-01-01 12:00:00"); d.Year() == 2026; d = d.AddDate(0, 0, 1) {
			a, b := DayStart(d, h.Loc, 0), DayStart(d, h.Loc, 1)
			if a.In(h.Loc).Day() != d.In(h.Loc).Day() || a.Add(-time.Second).In(h.Loc).Day() == a.In(h.Loc).Day() || b.Sub(a) < 23*time.Hour || b.Sub(a) > 25*time.Hour {
				t.Fatal(z, d, a.In(h.Loc), b.In(h.Loc))
			}
			n++
		}
		got := h.clockEvents(150, nil, at("2026-01-01 00:00:00"), at("2027-01-01 00:00:00"))
		if len(got) < 365 || len(got) > 366 {
			t.Error(z, len(got))
		}
	}
	// every flow at 02:30 starts once on both days, and a wait keeps its true length
	for _, day := range []string{"2026-03-28 23:30:00", "2026-10-24 22:30:00"} {
		m, l := machine(t, h.Clone(), at(day), `{"when":[{"do":"time","at":"02:30"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"wait","secs":7200},{"do":"set","dev":1,"prop":"on","val":{"n":0}}]}`)
		for x := m.Now; x.Before(at(day).Add(12 * time.Hour)); x = x.Add(50 * time.Second) {
			m.Advance(x)
		}
		if l.begun != 1 || len(l.sent) != 2 {
			t.Error(day, l.begun, l.sent)
		}
	}
	if n := len(h.CheapHours(at("2026-10-25 12:00:00"), 23)); n != 23 {
		t.Error(n)
	}
	if n := len(h.clockEvents(0, nil, at("2026-03-28 12:00:00"), at("2026-03-30 12:00:00"))); n != 2 {
		t.Error(n)
	}
	every := &Card{Do: "every", Max: 60}
	if n := len(h.dueCard(every, at("2026-03-28 22:59:59"), at("2026-03-29 21:59:59"))); n != 23 {
		t.Error("spring day", n)
	}
	if n := len(h.dueCard(every, at("2026-10-24 21:59:59"), at("2026-10-25 22:59:59"))); n != 25 {
		t.Error("autumn day", n)
	}
	// the server's own clock is set back: nothing twice
	m, l := machine(t, h.Clone(), at("2026-05-05 10:00:00"), `{"when":[{"do":"every","max":5}],"then":[{"do":"say","text":"x"}]}`)
	m.Advance(at("2026-05-05 10:05:10"))
	m.Advance(at("2026-05-05 10:01:00"))
	m.Advance(at("2026-05-05 10:06:00"))
	if l.count("say") != 1 {
		t.Error(l.lines)
	}
}

func TestPrices(t *testing.T) {
	h := home("Europe/Berlin")
	for s, p := range map[string]float64{"2026-07-01 21:30:00": .1, "2026-07-01 03:59:00": .1, "2026-07-01 04:00:00": .3, "2026-07-01 15:00:00": .5, "2026-07-04 15:00:00": .3} {
		if h.Price(at(s)) != p {
			t.Error(s, h.Price(at(s)))
		}
	}
	if !h.Cheap(at("2026-07-01 00:30:00"), 3) || h.Cheap(at("2026-07-01 02:30:00"), 3) || h.Cheap(at("2026-07-01 12:30:00"), 7) {
		t.Error("cheap hours")
	}
	w := Rate{"x", "weekend", 22 * 60, 4 * 60, 0}
	if !w.covers(time.Monday, 60) || w.covers(time.Saturday, 60) || !w.covers(time.Sunday, 23*60) {
		t.Error("a night belongs to the day on which it begins")
	}
}

func TestHysteresis(t *testing.T) {
	h := home("UTC")
	h.Devs[thermo].State["temperature"] = 22
	m, l := machine(t, h, at("2026-05-05 10:00:00"),
		`{"when":[{"do":"device","dev":4,"prop":"temperature","op":"below","val":{"n":20},"gap":1}],"then":[{"do":"say","text":"cold"}]}`)
	for _, v := range []float64{19.9, 20.1, 19.8, 20.5, 19.9, 21, 20.4, 19.9} {
		m.Advance(m.Now.Add(time.Minute))
		m.put(thermo, "temperature", v)
	}
	if l.count("say cold") != 2 {
		t.Error(l.lines)
	}
	h = home("UTC")
	h.Devs[thermo].State["temperature"] = 20
	m, l = machine(t, h, at("2026-05-05 10:00:00"),
		`{"when":[{"do":"device","dev":4,"prop":"temperature","op":"changes"}],"then":[{"do":"keep","dev":5,"sensor":4,"val":{"n":20},"gap":1}]}`)
	m.Flows[0].Allow = []int64{heater}
	for i := range 100 {
		m.Advance(m.Now.Add(time.Minute))
		m.put(thermo, "temperature", 20+.4*math.Pow(-1, float64(i)))
	}
	if len(l.sent) != 0 {
		t.Error("switched inside the gap", l.sent)
	}
	m.put(thermo, "temperature", 19.4)
	m.put(thermo, "temperature", 19.9)
	m.put(thermo, "temperature", 20.6)
	if fmt.Sprint(l.sent) != "[11:40:00 5/on=1 11:40:00 5/on=0]" {
		t.Error(l.sent)
	}
	// a thermometer that has fallen silent turns the heater off
	m, l = machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"every","max":60}],"then":[{"do":"keep","dev":5,"sensor":4,"val":{"n":20},"gap":1}]}`)
	m.Flows[0].Allow = []int64{heater}
	m.Devs[heater].State["on"] = 1
	m.Devs[thermo].Since["temperature"] = m.Now.Add(-90 * time.Minute).UnixMilli()
	m.Advance(at("2026-05-05 11:00:30"))
	if m.Devs[heater].State["on"] != 0 || !l.has("has reported nothing") {
		t.Error(l.lines)
	}
}

func TestTwiceAndOutOfOrder(t *testing.T) {
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":1}}]}`)
	now := m.Now.UnixMilli()
	e := Event{At: now - 2000, Dev: motion, Prop: "motion", Val: 1}
	m.Report(e)
	m.Report(e)
	m.Report(Event{At: now - 9000, Dev: motion, Prop: "motion", Val: 0})
	if l.begun != 1 || m.Devs[motion].State["motion"] != 1 || !l.has("late 3/motion") {
		t.Error(l.begun, l.lines)
	}
	// an old report changes the value and starts nothing
	m, l = machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":1}}]}`)
	m.Report(Event{At: now - 3600_000, Dev: motion, Prop: "motion", Val: 1})
	if l.begun != 0 || m.Devs[motion].State["motion"] != 1 {
		t.Error(l.lines)
	}
}

func TestFor(t *testing.T) {
	doc := `{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":0},"for":5}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":0}}]}`
	h := home("UTC")
	h.Devs[motion].State["motion"], h.Devs[hall].State["on"] = 1, 1
	m, l := machine(t, h, at("2026-05-05 10:00:00"), doc)
	step := func(d time.Duration) {
		for end := m.Now.Add(d); m.Now.Before(end); {
			m.Advance(m.Now.Add(time.Second * 10))
		}
	}
	m.put(motion, "motion", 0)
	step(4 * time.Minute)
	m.put(motion, "motion", 1)
	step(3 * time.Minute)
	m.put(motion, "motion", 0)
	step(4 * time.Minute)
	if l.begun != 0 {
		t.Fatal(l.lines)
	}
	step(30 * time.Minute)
	if fmt.Sprint(l.sent) != "[10:12:00 2/on=0]" {
		t.Error(l.sent)
	}
}

func TestChainsAndLimits(t *testing.T) {
	on := `{"when":[{"do":"device","dev":%d,"prop":"on","op":"is","val":{"n":%d}}],"then":[{"do":"set","dev":%d,"prop":"on","val":{"n":%d}}]}`
	docs := []string{fmt.Sprintf(on, 1, 1, 2, 1), fmt.Sprintf(on, 2, 1, 1, 0), fmt.Sprintf(on, 1, 0, 2, 0), fmt.Sprintf(on, 2, 0, 1, 1)}
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"), docs...)
	m.put(lamp, "on", 1)
	if l.begun != MostChain+1 || !l.has("guard Not started: 5 flows") {
		t.Error(l.begun, l.lines)
	}
	cl := m.Clashes(m.Flows, false)
	if len(cl) != 1 || cl[0].Kind != "loop" || len(cl[0].Flows) != 4 {
		t.Error(cl)
	}
	// a wait in between does not hide the circle
	m, l = machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":1,"prop":"on","op":"changes"}],"then":[{"do":"wait","secs":1},{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"wait","secs":1},{"do":"set","dev":1,"prop":"on","val":{"n":0}}],"again":"beside"}`)
	m.put(lamp, "on", 1)
	for range 100 {
		m.Advance(m.Now.Add(time.Second))
	}
	if len(m.Runs) != 0 || l.begun > 64 || !l.has("guard") {
		t.Error(len(m.Runs), l.begun)
	}
	// thirty starts within a minute pause a flow, and thousands of reports are only recorded
	m, l = machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"set","dev":1,"prop":"level","val":{"n":50}},{"do":"set","dev":1,"prop":"level","val":{"n":60}}]}`)
	for i := range 6000 {
		m.Advance(at("2026-05-05 10:00:00").Add(time.Duration(i) * 10 * time.Millisecond))
		m.put(button, "pressed", 1)
	}
	if l.begun != MostStarts || l.pauses != 1 || m.Flows[0].On || len(l.sent) != MostMoves || !l.has("changed it 20 times") {
		t.Error(l.begun, l.pauses, len(l.sent))
	}
	// runs side by side
	m, l = machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"wait","secs":60}],"again":"beside"}`)
	for range 9 {
		m.put(button, "pressed", 1)
	}
	if len(m.Runs) != MostBeside {
		t.Error(len(m.Runs))
	}
}

func TestBrightnessOfALampThatIsOff(t *testing.T) {
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"), `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"set","dev":1,"prop":"level","val":{"n":40}}]}`)
	m.Devs[lamp].State["level"] = 40
	m.put(button, "pressed", 1)
	m.put(button, "pressed", 1)
	if m.Devs[lamp].State["on"] != 1 || len(l.sent) != 1 {
		t.Error(l.lines)
	}
}

func TestSameMoment(t *testing.T) {
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"),
		`{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":1}}]}`,
		`{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":0}}]}`)
	m.put(motion, "motion", 1)
	if m.Devs[hall].State["on"] != 0 || !l.has("fight") {
		t.Error(l.lines)
	}
	if c := m.Clashes(m.Flows, false); len(c) != 1 || c[0].Kind != "fight" || !strings.Contains(c[0].Text, "turn Hall light on") {
		t.Error(c)
	}
	m, l = machine(t, home("UTC"), at("2026-05-05 09:59:50"),
		`{"when":[{"do":"time","at":"10:00"}],"then":[{"do":"mode","mode":"night"}]}`,
		`{"when":[{"do":"time","at":"10:00"}],"if":[{"do":"mode","mode":"day"}],"then":[{"do":"say","text":"still day"}]}`,
		`{"when":[{"do":"mode","mode":"night"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}}]}`)
	m.Advance(at("2026-05-05 10:00:10"))
	if l.has("say still day") || m.Devs[lamp].State["on"] != 1 {
		t.Error("order at the same moment", l.lines)
	}
}

func TestRestartInTheMiddle(t *testing.T) {
	doc := `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"repeat","max":3,"secs":60,"then":[{"do":"var","name":"n","op":"add","val":{"n":1}},{"do":"wait","secs":30}]},{"do":"set","dev":6,"prop":"locked","val":{"n":1}},{"do":"set","dev":1,"prop":"on","val":{"n":0}}]}`
	run := func(gap time.Duration) *log {
		h := home("UTC")
		m, l := machine(t, h, at("2026-05-05 10:00:00"), doc)
		m.Live = true
		m.Flows[0].Allow = []int64{lock}
		m.put(button, "pressed", 1)
		for range 100 {
			m.Advance(m.Now.Add(time.Second))
		}
		// only plain data goes over the restart
		b, _ := json.Marshal(m.Runs[0])
		r := &Run{}
		if json.Unmarshal(b, r) != nil {
			t.Fatal(string(b))
		}
		r.ID, r.Flow, r.Name = 9, 1, "F1"
		n := &Machine{Home: h, Now: m.Now, Clock: m.Clock, Flows: m.Flows, Runs: []*Run{r}, Out: l, Live: true}
		l.m = n
		n.Ready()
		n.Advance(n.Now.Add(gap))
		for range 400 {
			n.Advance(n.Now.Add(time.Second))
		}
		if gap < CatchUp && n.Flows[0].Vars["n"] != 3 {
			t.Error(gap, n.Flows[0].Vars)
		}
		return l
	}
	if l := run(time.Second); fmt.Sprint(l.ended) != "[done]" || len(l.sent) != 3 {
		t.Error(l.ended, l.sent)
	}
	if l := run(time.Hour); fmt.Sprint(l.ended) != "[done]" || len(l.sent) != 2 || !l.has("never act on something old") {
		t.Error(l.ended, l.sent, l.lines)
	}
	if l := run(5 * time.Hour); fmt.Sprint(l.ended) != "[given up after a power cut]" {
		t.Error(l.ended)
	}
}

func TestSafeStart(t *testing.T) {
	for _, catch := range []bool{false, true} {
		h := home("UTC")
		h.Devs[heater].State["on"] = 0
		m, l := machine(t, h, at("2026-05-05 05:00:00"), `{"when":[{"do":"time","at":"06:00"},{"do":"time","at":"07:00"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"set","dev":5,"prop":"on","val":{"n":1}}]}`)
		m.Live, m.Flows[0].Allow, m.Flows[0].Catch = true, []int64{heater}, catch
		m.Advance(at("2026-05-05 08:00:00"))
		if fmt.Sprint(l.missed) != fmt.Sprintf("[2 %v]", catch) || h.Devs[heater].State["on"] != 0 || (h.Devs[lamp].State["on"] == 1) != catch {
			t.Error(catch, l.missed, l.lines)
		}
	}
	// switching a heater off late is safe and allowed
	h := home("UTC")
	h.Devs[heater].State["on"] = 1
	m, _ := machine(t, h, at("2026-05-05 05:00:00"), `{"when":[{"do":"time","at":"07:00"}],"then":[{"do":"set","dev":5,"prop":"on","val":{"n":0}}]}`)
	m.Live, m.Flows[0].Allow, m.Flows[0].Catch = true, []int64{heater}, true
	m.Advance(at("2026-05-05 08:00:00"))
	if h.Devs[heater].State["on"] != 0 {
		t.Error("the heater stayed on")
	}
	// a state that lasted before the cut is counted anew
	h = home("UTC")
	m, l := machine(t, h, at("2026-05-05 05:00:00"), `{"when":[{"do":"device","dev":6,"prop":"locked","op":"is","val":{"n":1},"for":10}],"then":[{"do":"say","text":"x"}]}`)
	m.Live = true
	m.put(lock, "locked", 1)
	m.Advance(at("2026-05-05 06:00:00"))
	if l.begun != 0 {
		t.Error("counted time without power")
	}
	for range 11 {
		m.Advance(m.Now.Add(time.Minute))
	}
	if l.begun != 1 {
		t.Error(l.lines)
	}
}

func TestSensitive(t *testing.T) {
	doc := `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"set","dev":6,"prop":"locked","val":{"n":1}}]}`
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"), doc)
	m.put(button, "pressed", 1)
	if len(l.sent) != 0 || !l.has("no permission") {
		t.Error(l.lines)
	}
	m.Flows[0].Allow = []int64{lock}
	m.Report(Event{At: m.Now.UnixMilli() - 90_000, Dev: button, Prop: "pressed", Val: 1})
	if len(l.sent) != 0 {
		t.Error("acted on an old event", l.lines)
	}
	m.Advance(m.Now.Add(time.Second))
	m.put(button, "pressed", 1)
	if len(l.sent) != 1 {
		t.Error(l.lines)
	}
	if s := m.Flows[0].Doc.Sensitive(m.Home); len(s) != 1 || s[0] != lock {
		t.Error(s)
	}
}

func TestDeletedDeviceAndEditing(t *testing.T) {
	doc := `{"when":[{"do":"device","dev":7,"prop":"pressed","op":"is"}],"then":[{"do":"wait","secs":60},{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"if","if":[{"do":"device","dev":1,"prop":"on","op":"is","val":{"n":1},"not":true}],"then":[{"do":"say","text":"wrong"}],"else":[{"do":"say","text":"unknown never holds"}]},{"do":"set","dev":2,"prop":"on","val":{"n":1}}]}`
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"), doc)
	m.put(button, "pressed", 1)
	delete(m.Devs, lamp)
	// the flow is edited while it runs: the run finishes with the cards it began with
	m.Flows[0].Doc = &Doc{When: m.Flows[0].Doc.When, Then: []Card{{ID: "z", Do: "say", Text: "new"}}, Again: "beside"}
	m.Advance(m.Now.Add(61 * time.Second))
	if !l.has("no longer exists") || l.has("say wrong") || !l.has("say unknown never holds") || m.Devs[hall].State["on"] != 1 || l.has("say new") {
		t.Error(l.lines)
	}
	if c := m.Clashes([]*Flow{{ID: 1, Name: "x", On: true, Doc: func() *Doc { d := &Doc{}; _ = json.Unmarshal([]byte(doc), d); Tidy(d); return d }()}}, false); len(c) != 1 || c[0].Kind != "broken" {
		t.Error(c)
	}
}

func TestAwaitRepeatPresence(t *testing.T) {
	m, l := machine(t, home("UTC"), at("2026-05-05 10:00:00"),
		`{"when":[{"do":"arrive"}],"then":[{"do":"await","if":[{"do":"time","at":"10:10","until":"11:00"}],"max":30},{"do":"say","text":"ten past"},{"do":"await","if":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"max":5},{"do":"say","text":"went on"}]}`,
		`{"when":[{"do":"arrive","who":1}],"then":[{"do":"repeat","max":50,"secs":60,"if":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"wait","secs":5},{"do":"set","dev":1,"prop":"on","val":{"n":0}}]}]}`)
	m.Presence(2, true, 0)
	m.Presence(1, true, 0)
	if l.begun != 2 {
		t.Fatal(l.begun)
	}
	for m.Now.Before(at("2026-05-05 10:12:00")) {
		m.Advance(m.Now.Add(5 * time.Second))
	}
	if l.count("say ten past") != 1 || l.has("say went on") {
		t.Error(l.lines)
	}
	m.put(motion, "motion", 1)
	m.Advance(m.Now.Add(2 * time.Minute))
	if !l.has("say went on") || !l.has("Repeating ended") || len(m.Runs) != 0 {
		t.Error(l.lines[len(l.lines)-5:], len(m.Runs))
	}
	bad := &Doc{}
	_ = json.Unmarshal([]byte(`{"when":[{"do":"arrive","who":2}],"then":[{"do":"stop"}]}`), bad)
	Tidy(bad)
	if p := Check(bad, m.Home); len(p) != 1 {
		t.Error("a flow may name a person who keeps their presence private", p)
	}
}

func TestReplayIsTheSameMachine(t *testing.T) {
	h := home("Europe/Berlin")
	doc := &Doc{}
	_ = json.Unmarshal([]byte(`{"when":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"if":[{"do":"sun","sun":"down"}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":1}},{"do":"await","if":[{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":0}}],"max":60},{"do":"wait","secs":120},{"do":"set","dev":2,"prop":"on","val":{"n":0}}]}`), doc)
	Tidy(doc)
	from := DayStart(at("2026-11-10 12:00:00"), h.Loc, 0)
	past := []Past{}
	for _, m := range []int{60, 600, 1100, 1150} {
		past = append(past, Past{At: from.Add(time.Duration(m) * time.Minute).UnixMilli(), Dev: motion, Prop: "motion", Val: 1}, Past{At: from.Add(time.Duration(m+3) * time.Minute).UnixMilli(), Dev: motion, Prop: "motion", Val: 0})
	}
	past = append(past, Past{At: from.Add(1200 * time.Minute).UnixMilli(), Dev: hall, Prop: "on", Val: 1, Flow: 1})
	r := Replay(h, []*Flow{{ID: 1, Name: "Hall", Doc: doc}}, past, from, DayStart(from, h.Loc, 1))
	if r.Starts != 3 || r.Moves != 6 || r.Skipped != 1 || len(r.Tracks) != 1 || len(r.Tracks[0].Would) != 7 || len(r.Tracks[0].Real) != 2 {
		t.Errorf("%+v", r)
	}
	if h.Devs[motion].State["motion"] != 0 || len(h.Devs[hall].Since) != 0 {
		t.Error("a trial touched the real home")
	}
}

func TestFinder(t *testing.T) {
	h := home("UTC")
	never := func(s string) string {
		d := &Doc{}
		if err := json.Unmarshal([]byte(s), d); err != nil {
			t.Fatal(err)
		}
		Tidy(d)
		out := ""
		for _, c := range h.Clashes([]*Flow{{ID: 1, Name: "X", Doc: d, On: true}}, false) {
			out += c.Kind + " "
		}
		return strings.TrimSpace(out)
	}
	then := `"then":[{"do":"say","text":"x"}]}`
	for s, want := range map[string]string{
		`{"when":[{"do":"device","dev":1,"prop":"on","op":"is","val":{"n":1}}],"if":[{"do":"device","dev":1,"prop":"on","op":"is","val":{"n":0}}],`:                                                             "never",
		`{"when":[{"do":"time","at":"12:00"}],"if":[{"do":"time","at":"22:00","until":"06:00"}],`:                                                                                                               "never",
		`{"when":[{"do":"time","at":"23:00"}],"if":[{"do":"time","at":"22:00","until":"06:00"}],`:                                                                                                               "",
		`{"when":[{"do":"time","at":"12:00","days":[1]}],"if":[{"do":"days","days":[6,7]}],`:                                                                                                                    "never",
		`{"when":[{"do":"mode","mode":"day"}],"if":[{"do":"mode","mode":"night"}],`:                                                                                                                             "never",
		`{"when":[{"do":"mode","mode":"day"},{"do":"every","max":5}],"if":[{"do":"mode","mode":"night"}],`:                                                                                                      "",
		`{"when":[{"do":"every","max":5}],"if":[{"do":"device","dev":4,"prop":"temperature","op":"above","val":{"n":25}},{"do":"device","dev":4,"prop":"temperature","op":"below","val":{"n":20}}],`:            "never",
		`{"when":[{"do":"every","max":5}],"any":true,"if":[{"do":"device","dev":4,"prop":"temperature","op":"above","val":{"n":25}},{"do":"device","dev":4,"prop":"temperature","op":"below","val":{"n":20}}],`: "",
		`{"when":[{"do":"leave"}],"if":[{"do":"home","who":1}],`:                                                                                                                                                "never",
		`{"when":[{"do":"leave","who":1}],"if":[{"do":"home"}],`:                                                                                                                                                "",
	} {
		if got := never(s + then); got != want {
			t.Errorf("%s: %q, expected %q", s, got, want)
		}
	}
	// two flows that turn the same lamp on and off at different times are fine
	m, _ := machine(t, h, at("2026-05-05 10:00:00"),
		`{"when":[{"do":"sun","sun":"sunset"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}}]}`,
		`{"when":[{"do":"time","at":"23:00"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":0}}]}`,
		`{"when":[{"do":"device","dev":1,"prop":"on","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":2,"prop":"on","val":{"n":1}}]}`,
		`{"when":[{"do":"device","dev":2,"prop":"on","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}}]}`)
	if c := m.Clashes(m.Flows, false); len(c) != 0 {
		t.Error("harmless flows are reported", c)
	}
	// opposite conditions keep them apart
	m, _ = machine(t, h, at("2026-05-05 10:00:00"),
		`{"when":[{"do":"time","at":"23:00"}],"if":[{"do":"home"}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}}]}`,
		`{"when":[{"do":"time","at":"23:00"}],"if":[{"do":"home","not":true}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":0}}]}`)
	if c := m.Clashes(m.Flows, false); len(c) != 0 {
		t.Error(c)
	}
}

func TestCheckRefuses(t *testing.T) {
	h := home("UTC")
	for _, s := range []string{
		`{}`, `{"when":[{"do":"time","at":"25:00"}],"then":[{"do":"stop"}]}`,
		`{"when":[{"do":"shell"}],"then":[{"do":"stop"}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"run","text":"rm"}]}`,
		`{"when":[{"do":"every","max":1}],"then":[{"do":"stop"}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"set","dev":99,"prop":"on","val":{"n":1}}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"set","dev":4,"prop":"temperature","val":{"n":1}}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"set","dev":1,"prop":"level","val":{"n":101}}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"wait","secs":86401}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"repeat","secs":0,"max":10,"then":[{"do":"stop"}]}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"repeat","secs":60,"max":201,"then":[{"do":"stop"}]}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"keep","dev":5,"sensor":4,"val":{"n":20},"gap":0}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"keep","dev":5,"sensor":4,"val":{"n":60},"gap":1}]}`,
		`{"when":[{"do":"every","max":5}],"else":[{"do":"stop"}]}`,
		`{"when":[{"do":"every","max":5}],"then":[{"do":"stop"}],"again":"twice"}`,
		`{"when":[{"do":"every","max":5}],"then":[` + strings.Repeat(`{"do":"stop"},`, 70) + `{"do":"stop"}]}`,
		`{"when":[{"do":"every","max":5}],"then":[` + strings.Repeat(`{"do":"if","if":[{"do":"home"}],"then":[`, 6) + `{"do":"stop"}` + strings.Repeat(`]}`, 6) + `]}`,
		`{"when":[{"do":"every","max":5,"then":[{"do":"set","dev":6,"prop":"locked"}]}],"then":[{"do":"stop"}]}`,
	} {
		d := &Doc{}
		_ = json.Unmarshal([]byte(s), d)
		Tidy(d)
		if len(Check(d, h)) == 0 {
			t.Error("accepted:", s)
		}
	}
}

func TestReadingAndNames(t *testing.T) {
	h := home("UTC")
	h.Devs[lamp].Name = `İSTANBUL ẞ <b>"x"</b>`
	h.Devs[hall].Name = "מנורת מסדרון"
	d := &Doc{}
	_ = json.Unmarshal([]byte(`{"when":[{"do":"sun","sun":"sunset","offset":-30},{"do":"device","dev":3,"prop":"motion","op":"is","val":{"n":1}}],"if":[{"do":"mode","mode":"away","not":true},{"do":"time","at":"16:00","until":"23:30","days":[1,2,3,4,5]}],"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"set","dev":2,"prop":"level","val":{"n":40}},{"do":"await","if":[{"do":"device","dev":3,"prop":"motion","op":"is"}],"max":90},{"do":"say","text":"a\u0000\u202eb\n\nc"}],"else":[{"do":"set","dev":6,"prop":"locked","val":{"n":1}}]}`), d)
	Tidy(d)
	out := []string{}
	for _, l := range h.Read(d) {
		out = append(out, l.Text)
	}
	want := `30 minutes before sunset|Or when Hall motion sees movement:|If the home is not set to away and it is between 16:00 and 23:30 from Monday to Friday:|Turn İSTANBUL ẞ <b>"x"</b> on.|Set ` + "\u2068מנורת מסדרון\u2069" + ` to 40%.|Wait until Hall motion sees no movement, but at most 90 minutes.|Send everyone the message “a b c”.|Otherwise:|Lock Front door.`
	if got := strings.Join(out, "|"); got != want {
		t.Errorf("\n%s\n%s", got, want)
	}
}

func TestShare(t *testing.T) {
	h := home("UTC")
	h.Devs[lamp].Name = "Ada's secret lamp"
	d := &Doc{}
	_ = json.Unmarshal([]byte(`{"when":[{"do":"arrive","who":1}],"then":[{"do":"var","name":"Ada visits","op":"add","val":{"n":1}},{"do":"set","dev":1,"prop":"on","val":{"n":1}},{"do":"keep","dev":5,"sensor":4,"val":{"var":"Ada visits"},"gap":1},{"do":"say","text":"Ada is home, the key is under the mat"}]}`), d)
	Tidy(d)
	b, _ := json.Marshal(Pack("Arrival", d, h))
	for _, s := range []string{"Ada", "secret", "the mat", "Living", `"who"`} {
		if strings.Contains(string(b), s) {
			t.Error("the file tells", s, string(b))
		}
	}
	f, err := Open(b)
	if err != nil || len(f.Places) != 3 {
		t.Fatal(err, f)
	}
	if _, err := f.Fill(map[int64]int64{1: heater, 2: heater, 3: thermo}, h); err == nil {
		t.Error("a heater took the place of a lamp")
	}
	n, err := f.Fill(map[int64]int64{1: hall, 2: heater, 3: thermo}, h)
	if err != nil || len(Check(n, h)) != 0 || n.Then[1].Dev != hall {
		t.Error(err, Check(n, h))
	}
	for _, s := range []string{"", "{}", `{"format":"switchplate-flow-1"}`, `{"format":"switchplate-flow-1","places":[{"n":1,"kind":"bomb"}],"flow":{}}`, `{"format":"switchplate-flow-1","places":[],"flow":{"then":[{"do":"set","dev":5}]}}`} {
		if _, err := Open([]byte(s)); err == nil {
			t.Error("opened", s)
		}
	}
}

func FuzzDoc(f *testing.F) {
	f.Add(`{"when":[{"do":"every","max":5}],"then":[{"do":"repeat","secs":5,"max":3,"then":[{"do":"set","dev":1,"prop":"on","val":{"n":1}}]}]}`)
	h := home("Europe/Berlin")
	f.Fuzz(func(t *testing.T, s string) {
		d := &Doc{}
		if json.Unmarshal([]byte(s), d) != nil {
			return
		}
		Tidy(d)
		h.Read(d)
		fl := []*Flow{{ID: 1, Name: "x", Doc: d, On: true}}
		h.Clashes(fl, false)
		if len(Check(d, h)) == 0 {
			from := at("2026-03-28 23:00:00")
			Replay(h, fl, []Past{{At: from.Add(time.Hour).UnixMilli(), Dev: 3, Prop: "motion", Val: 1}}, from, from.Add(23*time.Hour))
		}
	})
}

func TestDimmed(t *testing.T) {
	got := Dimmed([]Point{{0, 60}, {50, 40}}, []Point{{0, 0}, {50, 1}, {70, 0}})
	if want := []Point{{0, 0}, {50, 40}, {70, 0}}; !slices.Equal(got, want) {
		t.Error(got)
	}
}
