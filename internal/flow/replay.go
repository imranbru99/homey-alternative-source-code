package flow

import (
	"maps"
	"slices"
	"time"
)

// Past is one recorded change of a day.
type Past struct {
	At   int64
	Dev  int64
	Prop string
	Val  float64
	Flow int64 // the flow that caused it
	Mode string
	Who  int64
	Home bool
}

// Line of a trial: what would have happened at a moment.
type TrialLine struct {
	At                     int64
	Flow                   int64
	Name, Card, Kind, Text string
	Start                  bool
}

// Point is a value from a moment on.
type Point struct {
	At  int64
	Val float64
}

// Track compares what a device did with what it would have done.
type Track struct {
	Dev         int64
	Prop        string
	Real, Would []Point
}

// Trial is the result of a replay.
type Trial struct {
	From, To                                     int64
	Lines                                        []TrialLine
	Starts, Moves, Refused, Skipped, Fights, Say int
	Tracks                                       []Track
	Cut                                          bool // more lines than shown
}

// Clone copies a home, so that a trial cannot touch the real one.
func (h *Home) Clone() *Home {
	n := *h
	n.Devs, n.People = map[int64]*Dev{}, map[int64]*Person{}
	for id, x := range h.Devs {
		y := *x
		y.State, y.Since = maps.Clone(x.State), maps.Clone(x.Since)
		if y.State == nil {
			y.State = map[string]float64{}
		}
		if y.Since == nil {
			y.Since = map[string]int64{}
		}
		n.Devs[id] = &y
	}
	for id, p := range h.People {
		q := *p
		n.People[id] = &q
	}
	return &n
}

type trialOut struct {
	m *Machine
	t *Trial
	n int64
}

func (o *trialOut) line(flow int64, name, card, kind, text string, start bool) {
	if len(o.t.Lines) >= 3000 {
		o.t.Cut = true
		return
	}
	o.t.Lines = append(o.t.Lines, TrialLine{o.m.Now.UnixMilli(), flow, name, card, kind, text, start})
}
func (o *trialOut) track(dev int64, prop string) *Track {
	for i := range o.t.Tracks {
		if t := &o.t.Tracks[i]; t.Dev == dev && t.Prop == prop {
			return t
		}
	}
	return nil
}
func (o *trialOut) Changed(e Event, _ float64, _ bool) int64 {
	if t := o.track(e.Dev, e.Prop); t != nil {
		t.Would = append(t.Would, Point{e.At, e.Val})
	}
	return 0
}
func (o *trialOut) Late(Event) {}
func (o *trialOut) Command(*Dev, string, float64, Cause) bool {
	o.t.Moves++
	return true
}
func (o *trialOut) Mode(string, Cause) int64 { return 0 }
func (o *trialOut) Began(r *Run) {
	o.n++
	r.ID = o.n
	o.t.Starts++
	o.line(r.Flow, r.Name, r.Cause.Card, "start", "Starts, because "+r.Cause.Text+".", true)
}
func (o *trialOut) Saved(*Run) {}
func (o *trialOut) Ended(r *Run, how string) {
	if how != "done" {
		o.line(r.Flow, r.Name, "", "end", "Ended: "+how+".", false)
	}
}
func (o *trialOut) Step(r *Run, card, kind, text string) {
	switch kind {
	case "refused":
		o.t.Refused++
	case "fight":
		o.t.Fights++
	}
	o.line(r.Flow, r.Name, card, kind, text, false)
}
func (o *trialOut) Skipped(f *Flow, c Cause, why string) {
	o.t.Skipped++
	o.line(f.ID, f.Name, c.Card, "skip", "Would not start although "+c.Text+". "+why, false)
}
func (o *trialOut) Guard(f *Flow, _ Cause, why string, _ bool) {
	o.t.Refused++
	o.line(f.ID, f.Name, "", "refused", why, false)
}
func (o *trialOut) Missed(*Flow, int, time.Time, bool) {}
func (o *trialOut) Say(*Run, string)                   { o.t.Say++ }

// Replay lets flows meet a recorded day. h is the home at the beginning of that day. The machine is the one
// that runs the live home. Recorded changes that these flows caused themselves are left out.
func Replay(h *Home, flows []*Flow, past []Past, from, to time.Time) *Trial {
	h = h.Clone()
	t := &Trial{From: from.UnixMilli(), To: to.UnixMilli()}
	m := &Machine{Home: h, Now: from, Clock: from.Add(-time.Second)}
	mine := []int64{}
	for _, f := range flows {
		n := *f
		n.On, n.Latch, n.Vars, n.Starts = true, nil, nil, nil
		m.Flows = append(m.Flows, &n)
		mine = append(mine, f.ID)
	}
	o := &trialOut{m: m, t: t}
	m.Out = o
	for _, f := range flows {
		f.Doc.Each(func(place string, c *Card) {
			dev, prop := c.Dev, c.Prop
			if c.Do == "keep" {
				prop = "on"
			}
			if place != "then" || c.Do != "set" && c.Do != "keep" || h.Devs[dev] == nil {
				return
			}
			props := []string{prop}
			if prop == "level" { // brightness means something only while the light is on
				props = []string{prop, "on"}
			}
			for _, prop := range props {
				if o.track(dev, prop) != nil {
					continue
				}
				tr := Track{Dev: dev, Prop: prop, Real: []Point{}, Would: []Point{}}
				if v, ok := h.Devs[dev].State[prop]; ok {
					tr.Real, tr.Would = append(tr.Real, Point{t.From, v}), append(tr.Would, Point{t.From, v})
				}
				t.Tracks = append(t.Tracks, tr)
			}
		})
	}
	for _, x := range h.Devs {
		for k := range x.Since {
			x.Since[k] = min(x.Since[k], t.From)
		}
	}
	m.Ready()
	past = slices.Clone(past)
	slices.SortStableFunc(past, func(a, b Past) int { return int(max(-1, min(1, a.At-b.At))) })
	for _, p := range past {
		if p.At < t.From || p.At >= t.To {
			continue
		}
		if p.Dev != 0 {
			if tr := o.track(p.Dev, p.Prop); tr != nil {
				tr.Real = append(tr.Real, Point{p.At, p.Val})
			}
		}
		if p.Flow != 0 && slices.Contains(mine, p.Flow) {
			continue
		}
		m.Advance(time.UnixMilli(p.At))
		switch {
		case p.Dev != 0:
			m.Report(Event{At: max(p.At, func() int64 {
				if x := h.Devs[p.Dev]; x != nil {
					return x.Since[p.Prop]
				}
				return 0
			}()), Dev: p.Dev, Prop: p.Prop, Val: p.Val, Cause: Cause{Kind: "device"}})
		case p.Mode != "":
			m.SetMode(p.Mode, Cause{Kind: "home"})
		case p.Who != 0:
			m.Presence(p.Who, p.Home, 0)
		}
	}
	m.Advance(to.Add(-time.Second))
	return t
}

// Dimmed is the brightness of a light as one sees it: zero while the light is off.
func Dimmed(level, on []Point) []Point {
	out := []Point{}
	l, o, i, j := 0.0, 0.0, 0, 0
	for i < len(level) || j < len(on) {
		at := int64(0)
		if j >= len(on) || i < len(level) && level[i].At <= on[j].At {
			at, l = level[i].At, level[i].Val
			i++
		} else {
			at, o = on[j].At, on[j].Val
			j++
		}
		if n := len(out); n > 0 && out[n-1].At == at {
			out[n-1].Val = l * o
		} else {
			out = append(out, Point{at, l * o})
		}
	}
	return out
}
