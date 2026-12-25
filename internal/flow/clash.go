package flow

import (
	"fmt"
	"slices"
	"strings"
)

// Clash is a problem between flows, or inside one, that the finder sees before it happens.
type Clash struct {
	Kind  string  `json:"kind"` // fight, loop, never, broken
	Flows []int64 `json:"flows"`
	Text  string  `json:"text"`
}

type effect struct {
	dev   int64
	prop  string
	vals  []float64 // empty means any value
	mode  string
	delay bool // happens only after a wait
	conds []Card
}

// effects lists what a flow may do, with the conditions that must hold for it.
func effects(d *Doc) []effect {
	out := []effect{}
	var walk func(cs []Card, conds []Card, delay bool) bool
	walk = func(cs []Card, conds []Card, delay bool) bool {
		for i := range cs {
			c := &cs[i]
			switch c.Do {
			case "set":
				e := effect{dev: c.Dev, prop: c.Prop, delay: delay, conds: conds}
				if c.Val.Var == "" && c.Val.Dev == 0 {
					e.vals = []float64{c.Val.N}
				}
				out = append(out, e)
			case "keep":
				out = append(out, effect{dev: c.Dev, prop: "on", vals: []float64{0, 1}, delay: delay, conds: conds})
			case "mode":
				out = append(out, effect{mode: c.Mode, delay: delay, conds: conds})
			case "wait", "await":
				delay = true
			case "if":
				in := conds
				if !c.Any || len(c.If) == 1 {
					in = append(slices.Clone(conds), c.If...)
				}
				a := walk(c.Then, in, delay)
				b := walk(c.Else, conds, delay)
				delay = a || b
			case "repeat":
				delay = walk(c.Then, conds, delay) || delay
			}
		}
		return delay
	}
	base := []Card{}
	if !d.Any || len(d.If) == 1 {
		base = append(base, d.If...)
	}
	walk(d.Then, base, false)
	walk(d.Else, nil, false)
	return out
}

func win(c *Card) [][2]int {
	a, ok := clock(c.At)
	b, ok2 := clock(c.Until)
	if !ok || !ok2 {
		return [][2]int{{0, 1440}}
	}
	if a < b {
		return [][2]int{{a, b}}
	}
	return [][2]int{{a, 1440}, {0, b}}
}

func daysMeet(a, b []int) bool {
	return len(a) == 0 || len(b) == 0 || slices.ContainsFunc(a, func(d int) bool { return slices.Contains(b, d) })
}

func fixed(c *Card) bool { return c.Val.Var == "" && c.Val.Dev == 0 }

// against reports whether two conditions can never hold together. It says so only when it is certain.
func against(a, b *Card) bool {
	if a.Do != b.Do {
		if a.Do == "price" || b.Do == "price" {
			return false
		}
		if a.Do == "days" && b.Do == "time" {
			a, b = b, a
		}
		if a.Do == "time" && b.Do == "days" && !a.Not && !b.Not {
			// after midnight the window belongs to the day before
			if x, y := win(a), 1; len(x) == y {
				return !daysMeet(a.Days, b.Days)
			}
		}
		return false
	}
	switch a.Do {
	case "device":
		if a.Dev != b.Dev || a.Prop != b.Prop || !fixed(a) || !fixed(b) {
			return false
		}
		if a.Op == "is" && b.Op == "is" {
			// switches have two positions, so “not on” is “off”
			x, y := a.Val.N, b.Val.N
			if a.Not {
				x = 1 - x
			}
			if b.Not {
				y = 1 - y
			}
			return x != y
		}
		lo, hi := -1e18, 1e18
		loIn, hiIn := false, false
		for _, c := range []*Card{a, b} {
			up := c.Op == "above"
			if c.Op == "is" {
				return false
			}
			if up != c.Not { // above, or not below
				if c.Val.N > lo || c.Val.N == lo && !c.Not {
					lo, loIn = c.Val.N, c.Not
				}
			} else if c.Val.N < hi || c.Val.N == hi && !c.Not {
				hi, hiIn = c.Val.N, c.Not
			}
		}
		return lo > hi || lo == hi && !(loIn && hiIn)
	case "mode":
		return !a.Not && !b.Not && a.Mode != b.Mode || a.Not != b.Not && a.Mode == b.Mode
	case "home":
		if a.Who == b.Who {
			return a.Not != b.Not
		}
		return a.Who == 0 && a.Not && !b.Not || b.Who == 0 && b.Not && !a.Not
	case "sun":
		return (a.Sun == b.Sun) == (a.Not != b.Not)
	case "days":
		return !a.Not && !b.Not && !daysMeet(a.Days, b.Days)
	case "time":
		if a.Not || b.Not {
			return a.Not != b.Not && a.At == b.At && a.Until == b.Until && slices.Equal(a.Days, b.Days)
		}
		wa, wb := win(a), win(b)
		meet := false
		for _, x := range wa {
			for _, y := range wb {
				if x[0] < y[1] && y[0] < x[1] {
					meet = true
				}
			}
		}
		return !meet || len(wa) == 1 && len(wb) == 1 && !daysMeet(a.Days, b.Days)
	}
	return false
}

func contradictory(a, b []Card) (x, y *Card) {
	for i := range a {
		for j := range b {
			if against(&a[i], &b[j]) {
				return &a[i], &b[j]
			}
		}
	}
	return nil, nil
}

// asCond is what is certainly true at the moment a card starts a flow.
func asCond(w *Card) []Card {
	switch w.Do {
	case "device":
		if w.Op == "is" || w.Op == "above" || w.Op == "below" {
			return []Card{{ID: w.ID, Do: "device", Dev: w.Dev, Prop: w.Prop, Op: w.Op, Val: w.Val}}
		}
	case "time":
		if n, ok := clock(w.At); ok {
			until := fmt.Sprintf("%02d:%02d", (n+1)%1440/60, (n+1)%60)
			c := Card{ID: w.ID, Do: "time", At: w.At, Until: until, Days: w.Days}
			if n == 1439 {
				c.Days = nil
			}
			return []Card{c}
		}
	case "mode":
		return []Card{{ID: w.ID, Do: "mode", Mode: w.Mode}}
	case "arrive":
		return []Card{{ID: w.ID, Do: "home", Who: w.Who}}
	case "leave":
		return []Card{{ID: w.ID, Do: "home", Who: w.Who, Not: true}}
	}
	return nil
}

// together reports whether two cards can start their flows at the same moment.
func together(a, b *Card) bool {
	if a.Do != b.Do {
		return false
	}
	switch a.Do {
	case "device":
		if a.Dev != b.Dev || a.Prop != b.Prop || a.For != b.For {
			return false
		}
		if a.Op == "changes" || b.Op == "changes" {
			return true
		}
		return a.Op == b.Op && a.Val.N == b.Val.N
	case "time":
		return a.At == b.At && daysMeet(a.Days, b.Days)
	case "sun":
		return a.Sun == b.Sun && a.Offset == b.Offset && daysMeet(a.Days, b.Days)
	case "mode":
		return a.Mode == b.Mode
	case "arrive", "leave":
		return a.Who == b.Who
	case "every":
		return true
	case "cheap":
		return a.Hours == b.Hours
	}
	return false
}

// sets reports whether an effect can make a starting card true, and whether it can end it.
func (e effect) sets(w *Card) (starts, clears bool) {
	if e.mode != "" {
		return w.Do == "mode" && w.Mode == e.mode, w.Do == "mode" && w.Mode != e.mode
	}
	if w.Do != "device" || w.Dev != e.dev || w.Prop != e.prop {
		return false, false
	}
	if len(e.vals) == 0 || w.Op == "changes" {
		return true, true
	}
	for _, v := range e.vals {
		if trips(w, v, false) {
			starts = true
		} else {
			clears = true
		}
	}
	return
}

func quote(f *Flow) string { return "“" + isolate(f.Name) + "”" }

// Clashes looks for flows that fight over a device, that start each other in a circle, that can never start
// or that refer to something that is gone. Flows that are off are included when all is true.
func (h *Home) Clashes(flows []*Flow, all bool) []Clash {
	fs := []*Flow{}
	for _, f := range flows {
		if f.On || all {
			fs = append(fs, f)
		}
	}
	out := []Clash{}
	eff := map[int64][]effect{}
	for _, f := range fs {
		eff[f.ID] = effects(f.Doc)
		for _, p := range Check(f.Doc, h) {
			out = append(out, Clash{"broken", []int64{f.ID}, quote(f) + " needs attention. " + p.Text})
			break
		}
		if s := h.never(f.Doc); s != "" {
			out = append(out, Clash{"never", []int64{f.ID}, quote(f) + " can never do anything: " + s + "."})
		}
	}
	for i, a := range fs {
		for _, b := range fs[i+1:] {
			if s := h.fight(a, b, eff); s != "" {
				out = append(out, Clash{"fight", []int64{a.ID, b.ID}, s})
			}
		}
	}
	return append(out, h.loops(fs, eff)...)
}

func (h *Home) never(d *Doc) string {
	if len(d.Else) > 0 {
		return ""
	}
	if !d.Any {
		for i := range d.If {
			if x, y := contradictory(d.If[i:i+1], d.If[i+1:]); x != nil {
				return h.Holds(x) + ", and at the same time " + h.Holds(y)
			}
		}
	}
	if d.Any && len(d.If) > 1 || len(d.When) == 0 {
		return ""
	}
	s := ""
	for i := range d.When {
		x, y := contradictory(asCond(&d.When[i]), d.If)
		if x == nil {
			return ""
		}
		if s == "" {
			s = "it starts when " + h.Begins(&d.When[i]) + ", but asks that " + h.Holds(y)
		}
	}
	return s
}

func (h *Home) fight(a, b *Flow, eff map[int64][]effect) string {
	for i := range a.Doc.When {
		for j := range b.Doc.When {
			x, y := &a.Doc.When[i], &b.Doc.When[j]
			if !together(x, y) {
				continue
			}
			for _, e := range eff[a.ID] {
				for _, g := range eff[b.ID] {
					if e.delay != g.delay || len(e.vals) != 1 && e.mode == "" || len(g.vals) != 1 && g.mode == "" {
						continue
					}
					if c, _ := contradictory(e.conds, g.conds); c != nil {
						continue
					}
					if c, _ := contradictory(asCond(x), append(slices.Clone(e.conds), g.conds...)); c != nil {
						continue
					}
					if e.mode != "" && g.mode != "" && e.mode != g.mode {
						return fmt.Sprintf("%s and %s both start when %s. One sets the home to %s, the other to %s.", quote(a), quote(b), h.Begins(x), e.mode, g.mode)
					}
					if e.dev != 0 && e.dev == g.dev && e.prop == g.prop && len(e.vals) == 1 && len(g.vals) == 1 && e.vals[0] != g.vals[0] {
						return fmt.Sprintf("%s and %s both start when %s. One would %s, the other would %s.", quote(a), quote(b), h.Begins(x), h.Act(e.dev, e.prop, Val{N: e.vals[0]}), h.Act(g.dev, g.prop, Val{N: g.vals[0]}))
					}
				}
			}
		}
	}
	return ""
}

func (h *Home) loops(fs []*Flow, eff map[int64][]effect) []Clash {
	type edge struct {
		to int
		w  *Card
	}
	next := map[int][]edge{}
	for i, a := range fs {
		for j, b := range fs {
			for k := range b.Doc.When {
				w := &b.Doc.When[k]
				hit := false
				for _, e := range eff[a.ID] {
					if s, _ := e.sets(w); s {
						// what the first flow has just done may rule out the conditions of the second
						made := []Card{}
						if e.mode != "" {
							made = append(made, Card{Do: "mode", Mode: e.mode})
						} else if len(e.vals) == 1 {
							if p := h.prop(e.dev, e.prop); p != nil && p.Type == "switch" {
								made = append(made, Card{Do: "device", Dev: e.dev, Prop: e.prop, Op: "is", Val: Val{N: e.vals[0]}})
							}
						}
						if !b.Doc.Any || len(b.Doc.If) == 1 {
							if c, _ := contradictory(made, b.Doc.If); c != nil && len(b.Doc.Else) == 0 {
								continue
							}
						}
						hit = true
					}
				}
				if hit {
					next[i] = append(next[i], edge{j, w})
				}
			}
		}
	}
	out, seen := []Clash{}, map[string]bool{}
	var path []int
	var via []*Card
	steps := 0
	var walk func(at int)
	walk = func(at int) {
		if steps++; steps > 20000 {
			return
		}
		path = append(path, at)
		for _, e := range next[at] {
			if e.to < path[0] {
				continue // found from the smaller one
			}
			if e.to == path[0] {
				cards := append(slices.Clone(via), e.w)
				// a circle goes on only if every start is also ended by one of its flows
				alive := true
				for _, w := range cards {
					cleared := false
					for _, i := range path {
						for _, x := range eff[fs[i].ID] {
							if _, c := x.sets(w); c {
								cleared = true
							}
						}
					}
					alive = alive && cleared
				}
				ids, names := []int64{}, []string{}
				for _, i := range path {
					ids, names = append(ids, fs[i].ID), append(names, quote(fs[i]))
				}
				sorted := slices.Clone(ids)
				slices.Sort(sorted)
				if k := fmt.Sprint(sorted); alive && !seen[k] {
					seen[k] = true
					s := names[0] + " can start itself again and again."
					if len(names) > 1 {
						s = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " can start each other in a circle."
					}
					out = append(out, Clash{"loop", ids, s + fmt.Sprintf(" The home cuts such a chain after %d starts.", MostChain)})
				}
				continue
			}
			if !slices.Contains(path, e.to) && len(path) < 6 {
				via = append(via, e.w)
				walk(e.to)
				via = via[:len(via)-1]
			}
		}
		path = path[:len(path)-1]
	}
	for i := range fs {
		walk(i)
	}
	return out
}
