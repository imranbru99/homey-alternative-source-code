package flow

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Limits against runaway flows.
const (
	MostChain    = 5                // flows that may start each other in a row
	MostStarts   = 30               // starts of one flow in a minute before it is paused
	MostMoves    = 20               // changes of one device by flows in a minute
	MostBeside   = 5                // runs of one flow at the same time
	MostRuns     = 100              // runs in a home at the same time
	Fresh        = 5 * time.Minute  // older reports start nothing
	Punctual     = 60               // seconds; a later run does not touch sensitive devices
	Outage       = 2 * time.Minute  // a longer pause of the server counts as a power cut
	CatchUp      = 3 * time.Hour    // older things are not made up for
	fightSeconds = 10 * time.Second // two flows that move a device apart in this time fight
)

// Cause says why something happened.
type Cause struct {
	Kind   string `json:"kind"` // person, guest, key, flow, device, clock, home
	Flow   int64  `json:"flow,omitempty"`
	Run    int64  `json:"run,omitempty"`
	Card   string `json:"card,omitempty"`
	User   int64  `json:"user,omitempty"`
	Moment int64  `json:"moment,omitempty"` // the entry in the timeline that started it
	Depth  int    `json:"depth,omitempty"`
	Late   int    `json:"late,omitempty"` // seconds
	Text   string `json:"text,omitempty"`
}

// Event is a report of a value.
type Event struct {
	At    int64
	Dev   int64
	Prop  string
	Val   float64
	Cause Cause
	Old   bool // of unknown age: it sets a value and starts nothing
}

// Latch remembers whether a starting card is true, so that it starts a flow once and not with every report.
type Latch struct {
	On    bool  `json:"on"`
	Since int64 `json:"since,omitempty"`
	Fired bool  `json:"fired,omitempty"`
}

// Flow is a flow that a machine carries out.
type Flow struct {
	ID      int64
	Name    string
	Doc     *Doc
	Version int
	On      bool
	Catch   bool    // make up for a start that a power cut swallowed
	Allow   []int64 // sensitive devices it may move
	Latch   map[string]*Latch
	Vars    map[string]float64
	Starts  []int64
	Changed bool // memory must be saved
}

// Frame is a place in a list of cards.
type Frame struct {
	In    string `json:"in"`
	I     int    `json:"i"`
	Round int    `json:"round,omitempty"`
}

// Run is one execution. It is plain data, so a restart in the middle of a wait loses nothing.
type Run struct {
	ID      int64   `json:"-"`
	Flow    int64   `json:"-"`
	Name    string  `json:"-"`
	Version int     `json:"version"`
	Doc     *Doc    `json:"doc"`
	Allow   []int64 `json:"allow"`
	Began   int64   `json:"began"`
	Cause   Cause   `json:"cause"`
	Stack   []Frame `json:"stack"`
	Wait    string  `json:"wait,omitempty"`
	Wake    int64   `json:"wake,omitempty"`
	Steps   int     `json:"steps"`
	ended   bool
	cut     bool
}

// Out receives what a machine does. The live home writes it down and sends commands; a replay collects it.
type Out interface {
	Changed(e Event, old float64, had bool) int64 // returns the entry in the timeline
	Late(e Event)
	Command(x *Dev, prop string, v float64, c Cause) bool // true if the value may be taken over at once
	Mode(old string, c Cause) int64
	Began(r *Run)
	Saved(r *Run)
	Ended(r *Run, how string)
	Step(r *Run, card, kind, text string) // kind: did, same, wait, refused, fight, skip
	Skipped(f *Flow, c Cause, why string)
	Guard(f *Flow, c Cause, why string, pause bool)
	Missed(f *Flow, n int, last time.Time, made bool)
	Say(r *Run, text string)
}

type touch struct {
	flow int64
	v    float64
	at   int64
}

// Machine carries out the flows of one home. It is not safe for use by several goroutines at once.
type Machine struct {
	*Home
	Now   time.Time
	Clock time.Time // starting cards with a time are done up to here
	Flows []*Flow
	Runs  []*Run
	Asked map[string]float64 // sent to a real device and not yet confirmed
	Out   Out
	Live  bool // a long gap between two moments was a power cut
	queue []func()
	moves map[int64][]int64
	last  map[string]touch
}

// Key names one value of one device.
func Key(dev int64, prop string) string { return fmt.Sprintf("%d/%s", dev, prop) }

// Ready prepares a machine. A flow that has just been switched on does not start because of what is already so.
func (m *Machine) Ready() {
	m.moves, m.last = map[int64][]int64{}, map[string]touch{}
	if m.Asked == nil {
		m.Asked = map[string]float64{}
	}
	for _, f := range m.Flows {
		m.arm(f)
	}
}

func (m *Machine) arm(f *Flow) {
	if f.Latch == nil {
		f.Latch = map[string]*Latch{}
	}
	if f.Vars == nil {
		f.Vars = map[string]float64{}
	}
	for i := range f.Doc.When {
		c := &f.Doc.When[i]
		if c.Do != "device" || c.Op == "changes" || f.Latch[c.ID] != nil {
			continue
		}
		l := &Latch{}
		if x := m.Devs[c.Dev]; x != nil {
			if v, ok := x.State[c.Prop]; ok {
				l.On = trips(c, v, false)
				l.Since, l.Fired = m.Now.UnixMilli(), l.On && c.For == 0
			}
		}
		f.Latch[c.ID], f.Changed = l, true
	}
}

func trips(c *Card, v float64, was bool) bool {
	switch c.Op {
	case "above":
		return v > c.Val.N || was && v > c.Val.N-c.Gap
	case "below":
		return v < c.Val.N || was && v < c.Val.N+c.Gap
	}
	return v == c.Val.N
}

// Report takes a value from a device, a person or a simulation.
func (m *Machine) Report(e Event) {
	m.report(e)
	m.drain()
}

func (m *Machine) drain() {
	for len(m.queue) > 0 {
		fn := m.queue[0]
		m.queue = m.queue[1:]
		fn()
	}
}

func (m *Machine) report(e Event) {
	x := m.Devs[e.Dev]
	if x == nil {
		return
	}
	p := KindOf(x.Kind).Prop(e.Prop)
	if p == nil || math.IsNaN(e.Val) || math.IsInf(e.Val, 0) {
		return
	}
	if e.At < x.Since[e.Prop] {
		m.Out.Late(e)
		return
	}
	old, had := x.State[e.Prop]
	x.State[e.Prop], x.Since[e.Prop] = e.Val, e.At
	if a, ok := m.Asked[Key(e.Dev, e.Prop)]; ok && a == e.Val {
		delete(m.Asked, Key(e.Dev, e.Prop))
	}
	if had && old == e.Val && p.Type != "moment" {
		return
	}
	id := m.Out.Changed(e, old, had)
	c := Cause{Kind: "device", Moment: id, Late: int(max(0, m.Now.UnixMilli()-e.At) / 1000)}
	if e.Cause.Kind == "flow" {
		c.Depth, c.Late = e.Cause.Depth+1, max(c.Late, e.Cause.Late)
	}
	fresh := !e.Old && m.Now.UnixMilli()-e.At <= Fresh.Milliseconds()
	for _, f := range m.Flows {
		if !f.On {
			continue
		}
		for i := range f.Doc.When {
			w := &f.Doc.When[i]
			if w.Do != "device" || w.Dev != e.Dev || w.Prop != e.Prop {
				continue
			}
			go1 := false
			if p.Type == "moment" {
				go1 = true
			} else if w.Op == "changes" {
				go1 = had
			} else {
				l := f.Latch[w.ID]
				if l == nil {
					l = &Latch{}
					f.Latch[w.ID] = l
				}
				on := trips(w, e.Val, l.On)
				if on != l.On {
					f.Changed = true
					*l = Latch{On: on, Since: e.At}
					if on && (w.For == 0 || !had) {
						l.Fired, go1 = w.For == 0, w.For == 0 && had
					}
				}
			}
			if go1 && fresh {
				c := c
				c.Card, c.Text = w.ID, m.Begins(w)
				m.queue = append(m.queue, func() { m.start(f, c) })
			}
		}
	}
	m.look()
}

// look wakes runs that wait for a condition.
func (m *Machine) look() {
	for _, r := range slices.Clone(m.Runs) {
		if c := r.waiting(); !r.ended && c != nil && c.Do == "await" && m.hold(r, c.If, c.Any) {
			m.queue = append(m.queue, func() {
				if !r.ended && r.Wait == c.ID {
					m.Out.Step(r, c.ID, "did", "It came true: "+m.all(c.If, c.Any)+".")
					m.on(r)
				}
			})
		}
	}
}

func (r *Run) waiting() *Card {
	if r.Wait == "" {
		return nil
	}
	return r.Doc.find(r.Wait)
}

func (d *Doc) find(id string) *Card {
	var out *Card
	d.Each(func(_ string, c *Card) {
		if c.ID == id {
			out = c
		}
	})
	return out
}

func (d *Doc) list(in string) []Card {
	switch in {
	case "then":
		return d.Then
	case "else":
		return d.Else
	}
	id, part, _ := strings.Cut(in, ".")
	c := d.find(id)
	if c == nil {
		return nil
	}
	if part == "else" {
		return c.Else
	}
	return c.Then
}

// SetMode changes the mode of the home.
func (m *Machine) SetMode(mode string, c Cause) {
	m.setMode(mode, c)
	m.drain()
}

func (m *Machine) setMode(mode string, c Cause) {
	if m.Mode == mode {
		return
	}
	old := m.Mode
	m.Mode = mode
	id := m.Out.Mode(old, c)
	n := Cause{Kind: "home", Moment: id, Late: c.Late}
	if c.Kind == "flow" {
		n.Depth = c.Depth + 1
	}
	m.each(func(w *Card) bool { return w.Do == "mode" && w.Mode == mode }, n)
	m.look()
}

func (m *Machine) each(is func(*Card) bool, c Cause) {
	for _, f := range m.Flows {
		if !f.On {
			continue
		}
		for i := range f.Doc.When {
			if w := &f.Doc.When[i]; is(w) {
				c := c
				c.Card, c.Text = w.ID, m.Begins(w)
				m.queue = append(m.queue, func() { m.start(f, c) })
				break
			}
		}
	}
}

// Anyone reports whether somebody who shares this is home.
func (h *Home) Anyone() bool {
	for _, p := range h.People {
		if p.Home {
			return true
		}
	}
	return false
}

// Presence notes that a person has come or gone. moment is the entry in the timeline, if there is one.
func (m *Machine) Presence(who int64, home bool, moment int64) {
	p := m.People[who]
	if p == nil || p.Home == home {
		return
	}
	before := m.Anyone()
	p.Home = home
	after := m.Anyone()
	do := map[bool]string{true: "arrive", false: "leave"}[home]
	m.each(func(w *Card) bool {
		return w.Do == do && (w.Who == who && p.Named || w.Who == 0 && before != after)
	}, Cause{Kind: "home", Moment: moment})
	m.look()
	m.drain()
}

// Try starts a flow by hand.
func (m *Machine) Try(f *Flow, c Cause) {
	m.start(f, c)
	m.drain()
}

func (m *Machine) start(f *Flow, c Cause) {
	if !f.On && c.Kind != "person" && c.Kind != "key" {
		return
	}
	if c.Depth > MostChain {
		m.Out.Guard(f, c, fmt.Sprintf("Not started: %d flows had already started each other in a row.", MostChain), false)
		return
	}
	now := m.Now.UnixMilli()
	f.Starts = slices.DeleteFunc(f.Starts, func(t int64) bool { return t <= now-60000 || t > now })
	if len(f.Starts) >= MostStarts {
		if f.On {
			f.On, f.Changed = false, true
			m.Out.Guard(f, c, fmt.Sprintf("Paused: it started %d times within a minute.", MostStarts), true)
		}
		return
	}
	mine := []*Run{}
	for _, r := range m.Runs {
		if r.Flow == f.ID && !r.ended {
			mine = append(mine, r)
		}
	}
	r := &Run{Flow: f.ID, Name: f.Name, Version: f.Version, Doc: f.Doc, Allow: f.Allow, Began: now, Cause: c}
	in := "then"
	if !m.hold(r, f.Doc.If, f.Doc.Any) {
		if in = "else"; len(f.Doc.Else) == 0 {
			m.Out.Skipped(f, c, m.why(r, f.Doc))
			return
		}
	}
	if len(mine) > 0 {
		switch f.Doc.Again {
		case "ignore":
			m.Out.Skipped(f, c, "It was still running.")
			return
		case "beside":
			if len(mine) >= MostBeside {
				m.Out.Skipped(f, c, fmt.Sprintf("It was already running %d times.", MostBeside))
				return
			}
		default:
			for _, o := range mine {
				m.end(o, "started again")
			}
		}
	}
	if len(m.Runs) >= MostRuns {
		m.Out.Guard(f, c, fmt.Sprintf("Not started: %d runs were already open in this home.", MostRuns), false)
		return
	}
	f.Starts, f.Changed = append(f.Starts, now), true
	r.Stack = []Frame{{In: in}}
	m.Runs = append(m.Runs, r)
	m.Out.Began(r)
	m.exec(r)
}

func (m *Machine) why(r *Run, d *Doc) string {
	for i := range d.If {
		if ok, known := m.test(r, &d.If[i]); !ok || !known {
			if d.Any {
				return "None of its conditions held."
			}
			if !known {
				return "This could not be checked: " + m.Holds(&d.If[i]) + "."
			}
			return "This did not hold: " + m.Holds(&d.If[i]) + "."
		}
	}
	return "Its conditions did not hold."
}

// Stop ends the runs of a flow.
func (m *Machine) Stop(flow int64, how string) {
	for _, r := range slices.Clone(m.Runs) {
		if r.Flow == flow && !r.ended {
			m.end(r, how)
		}
	}
}

func (m *Machine) end(r *Run, how string) {
	r.ended, r.Wait, r.Wake = true, "", 0
	m.Runs = slices.DeleteFunc(m.Runs, func(o *Run) bool { return o == r })
	m.Out.Ended(r, how)
}

func (m *Machine) flow(id int64) *Flow {
	for _, f := range m.Flows {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// on goes on after a wait.
func (m *Machine) on(r *Run) {
	r.Wait, r.Wake = "", 0
	m.exec(r)
}

func (m *Machine) rest(r *Run, c *Card, sec int) {
	r.Wait, r.Wake = c.ID, m.Now.UnixMilli()+int64(sec)*1000
	m.Out.Saved(r)
}

func (m *Machine) exec(r *Run) {
	for !r.ended {
		if r.Steps++; r.Steps > 5000 {
			m.end(r, "stopped after 5000 steps")
			return
		}
		if len(r.Stack) == 0 {
			m.end(r, "done")
			return
		}
		top := &r.Stack[len(r.Stack)-1]
		list := r.Doc.list(top.In)
		id, _, nested := strings.Cut(top.In, ".")
		if nested && top.I == 0 {
			if c := r.Doc.find(id); c != nil && c.Do == "repeat" && len(c.If) > 0 && m.hold(r, c.If, c.Any) {
				m.Out.Step(r, c.ID, "did", "Repeating ended: "+m.all(c.If, c.Any)+".")
				r.Stack = r.Stack[:len(r.Stack)-1]
				continue
			}
		}
		if top.I >= len(list) {
			if c := r.Doc.find(id); nested && c != nil && c.Do == "repeat" {
				if top.Round++; top.Round < c.Max && !(len(c.If) > 0 && m.hold(r, c.If, c.Any)) {
					top.I = 0
					m.rest(r, c, c.Secs)
					return
				}
				m.Out.Step(r, c.ID, "did", fmt.Sprintf("Repeating ended after round %d.", top.Round))
			}
			r.Stack = r.Stack[:len(r.Stack)-1]
			continue
		}
		c := &list[top.I]
		top.I++
		switch c.Do {
		case "set":
			if v, ok := m.value(r, c.Val); !ok {
				m.Out.Step(r, c.ID, "skip", "Left out: "+m.Does(c)+". The value is not known.")
			} else {
				m.move(r, c, c.Dev, c.Prop, v)
			}
		case "keep":
			m.keep(r, c)
		case "mode":
			m.Out.Step(r, c.ID, "did", dot(upper(m.Does(c))))
			m.setMode(c.Mode, r.cause(c))
		case "wait":
			m.Out.Step(r, c.ID, "wait", dot(upper(m.Does(c))))
			m.rest(r, c, c.Secs)
			return
		case "await":
			if !m.hold(r, c.If, c.Any) {
				m.Out.Step(r, c.ID, "wait", dot(upper(m.Does(c))))
				m.rest(r, c, c.Max*60)
				return
			}
		case "if":
			if m.hold(r, c.If, c.Any) {
				r.Stack = append(r.Stack, Frame{In: c.ID + ".then"})
			} else if len(c.Else) > 0 {
				r.Stack = append(r.Stack, Frame{In: c.ID + ".else"})
			}
		case "repeat":
			r.Stack = append(r.Stack, Frame{In: c.ID + ".then"})
		case "var":
			f := m.flow(r.Flow)
			v, ok := m.value(r, c.Val)
			if f == nil || !ok {
				m.Out.Step(r, c.ID, "skip", "Left out: "+m.Does(c)+". The value is not known.")
				continue
			}
			if c.Op == "add" {
				v += f.Vars[c.Name]
			}
			f.Vars[c.Name], f.Changed = max(-1e12, min(1e12, v)), true
			m.Out.Step(r, c.ID, "did", "“"+isolate(c.Name)+"” is now "+Number(v)+".")
		case "say":
			m.Out.Step(r, c.ID, "did", dot(upper(m.Does(c))))
			m.Out.Say(r, c.Text)
		case "stop":
			m.Out.Step(r, c.ID, "did", "Stopped here.")
			m.end(r, "done")
			return
		}
	}
}

func (r *Run) cause(c *Card) Cause {
	return Cause{Kind: "flow", Flow: r.Flow, Run: r.ID, Card: c.ID, Depth: r.Cause.Depth, Late: r.Cause.Late, Moment: r.Cause.Moment}
}

func (m *Machine) keep(r *Run, c *Card) {
	t, ok := m.value(r, Val{Dev: c.Sensor, Prop: "temperature"})
	goal, ok2 := m.value(r, c.Val)
	if !ok || !ok2 {
		m.Out.Step(r, c.ID, "skip", "Left out: the temperature of "+m.Called(c.Sensor)+" is not known.")
		return
	}
	if s := m.Devs[c.Sensor].Since["temperature"]; m.Now.UnixMilli()-s > 2*time.Hour.Milliseconds() {
		m.Out.Step(r, c.ID, "skip", m.Called(c.Sensor)+" has reported nothing for over 2 hours. "+m.Called(c.Dev)+" is turned off to be safe.")
		m.move(r, c, c.Dev, "on", 0)
		return
	}
	switch {
	case t < goal-c.Gap/2:
		m.move(r, c, c.Dev, "on", 1)
	case t > goal+c.Gap/2:
		m.move(r, c, c.Dev, "on", 0)
	default:
		m.Out.Step(r, c.ID, "same", fmt.Sprintf("%s °C lies between the two limits, so %s stays as it is.", Number(t), m.Called(c.Dev)))
	}
}

func (m *Machine) move(r *Run, c *Card, dev int64, prop string, v float64) {
	x := m.Devs[dev]
	k := (*Kind)(nil)
	if x != nil {
		k = KindOf(x.Kind)
	}
	p := k.Prop(prop)
	if p == nil || !p.Set {
		m.Out.Step(r, c.ID, "skip", "Left out: this device no longer exists.")
		return
	}
	if p.Type == "switch" && v != 0 {
		v = 1
	} else if p.Type == "number" {
		v = max(p.Min, min(p.Max, math.Round(v)))
	}
	act := upper(m.Act(dev, prop, Val{N: v}))
	if k.Sensitive {
		if !slices.Contains(r.Allow, dev) {
			m.Out.Step(r, c.ID, "refused", "Not done: "+act+". This flow has no permission for it.")
			return
		}
		if r.Cause.Late > Punctual && !(k.Key == "heater" && v == 0) {
			m.Out.Step(r, c.ID, "refused", fmt.Sprintf("Not done: %s. The run is %s late, and locks, alarms, garage doors and heaters never act on something old.", act, span(r.Cause.Late)))
			return
		}
	}
	key, now := Key(dev, prop), m.Now.UnixMilli()
	cur, ok := m.Asked[key]
	if !ok {
		cur, ok = x.State[prop]
	}
	if t := m.last[key]; t.flow != 0 && t.flow != r.Flow && t.v != v && now-t.at < fightSeconds.Milliseconds() {
		if f := m.flow(t.flow); f != nil {
			m.Out.Step(r, c.ID, "fight", fmt.Sprintf("“%s” had asked %s for the opposite a moment before.", isolate(f.Name), m.Called(dev)))
		}
	}
	m.last[key] = touch{r.Flow, v, now}
	// a lamp that is off does not have its brightness, whatever the last one was
	dark := x.Kind == "light" && prop == "level" && ok && (x.State["on"] == 1) != (v > 0)
	if on, asked := m.Asked[Key(dev, "on")]; asked && dark {
		dark = (on == 1) != (v > 0)
	}
	if ok && cur == v && !dark {
		m.Out.Step(r, c.ID, "same", act+": this was already so.")
		return
	}
	mv := slices.DeleteFunc(m.moves[dev], func(t int64) bool { return t <= now-60000 })
	if m.moves[dev] = mv; len(mv) >= MostMoves {
		m.Out.Step(r, c.ID, "refused", fmt.Sprintf("Not done: %s. Flows have already changed it %d times within a minute.", act, MostMoves))
		return
	}
	m.moves[dev] = append(mv, now)
	m.Out.Step(r, c.ID, "did", act+".")
	m.Command(x, prop, v, r.cause(c))
}

// Command asks a device for a value.
func (m *Machine) Command(x *Dev, prop string, v float64, c Cause) {
	if !m.Out.Command(x, prop, v, c) {
		m.Asked[Key(x.ID, prop)] = v
		return
	}
	e := Event{At: max(m.Now.UnixMilli(), x.Since[prop]), Dev: x.ID, Prop: prop, Val: v, Cause: c}
	m.report(e)
	// a lamp that gets a brightness is on, and one at zero is off
	if x.Kind == "light" && prop == "level" {
		e.Prop, e.Val = "on", 0
		if v > 0 {
			e.Val = 1
		}
		e.At = max(e.At, x.Since["on"])
		m.report(e)
	}
}

// Order is Command for a person: what follows from it is carried out before it returns.
func (m *Machine) Order(x *Dev, prop string, v float64, c Cause) {
	m.Command(x, prop, v, c)
	m.drain()
}

func (m *Machine) value(r *Run, v Val) (float64, bool) {
	switch {
	case v.Var != "":
		if f := m.flow(r.Flow); f != nil {
			return f.Vars[v.Var], true
		}
		return 0, false
	case v.Dev != 0:
		x := m.Devs[v.Dev]
		if x == nil {
			return 0, false
		}
		n, ok := x.State[v.Prop]
		return n, ok
	}
	return v.N, true
}

func (m *Machine) hold(r *Run, cs []Card, any bool) bool {
	for i := range cs {
		ok, known := m.test(r, &cs[i])
		if any && ok && known {
			return true
		}
		if !any && (!ok || !known) {
			return false
		}
	}
	return !any || len(cs) == 0
}

// test checks one condition. What cannot be known, such as a value of a removed device, never holds, with or without “not”.
func (m *Machine) test(r *Run, c *Card) (ok, known bool) {
	known = true
	t := m.Now.In(m.Loc)
	cmp := func(a, b float64) bool {
		return c.Op == "above" && a > b || c.Op == "below" && a < b || c.Op == "is" && math.Abs(a-b) < 1e-9
	}
	switch c.Do {
	case "device":
		a, k := m.value(r, Val{Dev: c.Dev, Prop: c.Prop})
		b, k2 := m.value(r, c.Val)
		ok, known = cmp(a, b), k && k2 && c.Dev != 0
	case "time":
		a, _ := clock(c.At)
		b, _ := clock(c.Until)
		n := t.Hour()*60 + t.Minute()
		if a < b {
			ok = n >= a && n < b && onDay(c.Days, t)
		} else {
			// the part after midnight belongs to the day on which it began
			ok = n >= a && onDay(c.Days, t) || n < b && onDay(c.Days, t.AddDate(0, 0, -1))
		}
	case "days":
		ok = onDay(c.Days, t)
	case "sun":
		ok, known = m.SunUp(m.Now) == (c.Sun == "up"), m.Placed
	case "mode":
		ok = m.Mode == c.Mode
	case "home":
		if c.Who == 0 {
			ok = m.Anyone()
		} else {
			p := m.People[c.Who]
			known = p != nil && p.Named
			ok = known && p.Home
		}
	case "price":
		b, k := m.value(r, c.Val)
		ok, known = cmp(m.Price(m.Now), b), k
	case "cheap":
		ok = m.Cheap(m.Now, c.Hours)
	case "var":
		a, _ := m.value(r, Val{Var: c.Name})
		b, k := m.value(r, c.Val)
		ok, known = cmp(a, b), k
	default:
		known = false
	}
	return ok != c.Not, known
}

type due struct {
	at time.Time
	f  *Flow
	c  *Card
}

// Due lists when the cards with a time start their flows in (from, to].
func (h *Home) Due(d *Doc, from, to time.Time) []time.Time {
	out := []time.Time{}
	for i := range d.When {
		out = append(out, h.dueCard(&d.When[i], from, to)...)
	}
	slices.SortFunc(out, time.Time.Compare)
	return out
}

func (h *Home) dueCard(c *Card, from, to time.Time) []time.Time {
	out := []time.Time{}
	switch c.Do {
	case "time":
		if n, ok := clock(c.At); ok {
			return h.clockEvents(n, c.Days, from, to)
		}
	case "sun":
		if h.Placed {
			for _, t := range h.SunEvents(c.Sun, c.Offset, from, to) {
				if onDay(c.Days, t.In(h.Loc)) {
					out = append(out, t)
				}
			}
		}
	case "every":
		if c.Max < 1 {
			return out
		}
		step := time.Duration(c.Max) * time.Minute
		for d := dayStart(from, h.Loc); !d.After(to); d = DayStart(d, h.Loc, 1) {
			end := DayStart(d, h.Loc, 1)
			for t := d.Add(max(0, from.Sub(d)/step) * step); t.Before(end) && !t.After(to); t = t.Add(step) {
				if t.After(from) {
					out = append(out, t)
				}
			}
		}
	case "cheap":
		for d := dayStart(from, h.Loc); !d.After(to); d = DayStart(d, h.Loc, 1) {
			for _, t := range h.CheapHours(d, c.Hours) {
				if t.After(from) && !t.After(to) && !h.Cheap(t.Add(-time.Minute), c.Hours) {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// Advance lets time pass up to a moment and does everything that falls due on the way, in order.
func (m *Machine) Advance(to time.Time) {
	if !to.After(m.Now) {
		return // the clock of the server was set back: nothing happens twice
	}
	if m.Clock.IsZero() {
		m.Clock = m.Now
	}
	if m.Live && to.Sub(m.Now) > Outage {
		m.resume(to)
	}
	starts := []due{}
	tick := to.Unix()/60 != m.Clock.Unix()/60
	if tick {
		for _, f := range m.Flows {
			if !f.On {
				continue
			}
			for i := range f.Doc.When {
				for _, t := range m.dueCard(&f.Doc.When[i], m.Clock, to) {
					starts = append(starts, due{t, f, &f.Doc.When[i]})
				}
			}
		}
		slices.SortStableFunc(starts, func(a, b due) int { return a.at.Compare(b.at) })
		m.Clock = to
	}
	limit := to.UnixMilli()
	for {
		next, do := int64(math.MaxInt64), func() {}
		if len(starts) > 0 {
			s := starts[0]
			next, do = s.at.UnixMilli(), func() {
				starts = starts[1:]
				m.start(s.f, Cause{Kind: "clock", Card: s.c.ID, Text: m.Begins(s.c), Late: int(max(0, m.Now.Sub(s.at)) / time.Second)})
			}
		}
		for _, f := range m.Flows {
			for i := range f.Doc.When {
				c := &f.Doc.When[i]
				l := f.Latch[c.ID]
				if !f.On || c.Do != "device" || c.For == 0 || l == nil || !l.On || l.Fired || m.Devs[c.Dev] == nil {
					continue
				}
				if at := l.Since + int64(c.For)*60000; at < next {
					next, do = at, func() {
						l.Fired, f.Changed = true, true
						m.start(f, Cause{Kind: "device", Card: c.ID, Text: m.Begins(c), Late: int(max(0, m.Now.UnixMilli()-at) / 1000)})
					}
				}
			}
		}
		for _, r := range m.Runs {
			if r.Wait == "" {
				continue
			}
			at := r.Wake
			if c := r.waiting(); c == nil {
				at = m.Now.UnixMilli()
			} else if c.Do == "await" {
				if mark := (m.Now.Unix()/60 + 1) * 60000; mark < at && mark < next && mark <= limit {
					next, do = mark, m.look
				}
			}
			if at < next {
				next, do = at, func() {
					r.Cause.Late = max(r.Cause.Late, int((m.Now.UnixMilli()-at)/1000))
					if c := r.waiting(); c != nil && c.Do == "await" {
						m.Out.Step(r, c.ID, "did", "Waited long enough and went on.")
					}
					m.on(r)
				}
			}
		}
		if next > limit {
			break
		}
		if t := time.UnixMilli(next); t.After(m.Now) {
			m.Now = t
		}
		do()
		m.drain()
	}
	m.Now = to
}

// resume is the safe start after a power cut.
func (m *Machine) resume(to time.Time) {
	from := m.Clock
	m.Now, m.Clock = to, to
	for _, f := range m.Flows {
		if !f.On {
			continue
		}
		missed := []due{}
		for i := range f.Doc.When {
			c := &f.Doc.When[i]
			for _, t := range m.dueCard(c, from, to) {
				missed = append(missed, due{t, f, c})
			}
			// nobody knows whether the state lasted, so the time begins again
			if l := f.Latch[c.ID]; l != nil && l.On && !l.Fired && c.For > 0 {
				l.Since, f.Changed = to.UnixMilli(), true
			}
		}
		if len(missed) == 0 {
			continue
		}
		slices.SortStableFunc(missed, func(a, b due) int { return a.at.Compare(b.at) })
		x := missed[len(missed)-1]
		late := to.Sub(x.at)
		made := f.Catch && late <= CatchUp
		m.Out.Missed(f, len(missed), x.at, made)
		if made {
			c := Cause{Kind: "clock", Card: x.c.ID, Text: m.Begins(x.c), Late: int(late / time.Second)}
			m.queue = append(m.queue, func() { m.start(f, c) })
		}
	}
	for _, r := range slices.Clone(m.Runs) {
		if r.Wait != "" && to.UnixMilli()-r.Wake > CatchUp.Milliseconds() {
			m.end(r, "given up after a power cut")
		}
	}
	m.drain()
}
