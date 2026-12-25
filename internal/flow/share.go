package flow

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Place stands for a device in a shared flow. Whoever takes the flow over puts an own device there.
type Place struct {
	N     int64  `json:"n"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// File is a flow to pass on. It holds no names of devices, rooms or people and no messages.
type File struct {
	Format string  `json:"format"`
	Title  string  `json:"title"`
	Places []Place `json:"places"`
	Flow   *Doc    `json:"flow"`
}

// Format names the file format.
const Format = "switchplate-flow-1"

func (d *Doc) copy() *Doc {
	b, _ := json.Marshal(d)
	n := &Doc{}
	_ = json.Unmarshal(b, n)
	return n
}

// Copy returns an independent copy.
func (d *Doc) Copy() *Doc { return d.copy() }

func (d *Doc) devices(fn func(id int64) int64) {
	d.Each(func(_ string, c *Card) {
		for _, p := range []*int64{&c.Dev, &c.Sensor, &c.Val.Dev} {
			if *p != 0 {
				*p = fn(*p)
			}
		}
	})
}

// Pack makes a file from a flow.
func Pack(title string, d *Doc, h *Home) *File {
	f := &File{Format: Format, Title: clean(title, 80), Places: []Place{}, Flow: d.copy()}
	at, count := map[int64]int64{}, map[string]int{}
	f.Flow.devices(func(id int64) int64 {
		if at[id] == 0 {
			kind, label := "", "Removed device"
			if x := h.Devs[id]; x != nil {
				kind, label = x.Kind, KindOf(x.Kind).Label
			}
			count[label]++
			at[id] = int64(len(f.Places) + 1)
			f.Places = append(f.Places, Place{at[id], kind, fmt.Sprintf("%s %d", label, count[label])})
		}
		return at[id]
	})
	vars := map[string]string{}
	name := func(s string) string {
		if s == "" {
			return s
		}
		if vars[s] == "" {
			vars[s] = fmt.Sprintf("value %d", len(vars)+1)
		}
		return vars[s]
	}
	f.Flow.Each(func(_ string, c *Card) {
		c.Who = 0
		c.Name, c.Val.Var = name(c.Name), name(c.Val.Var)
		if c.Do == "say" {
			c.Text = "Write your own message here"
		} else {
			c.Text = ""
		}
	})
	return f
}

// Open reads a file and refuses what is not one.
func Open(b []byte) (*File, error) {
	f := &File{}
	if len(b) > 200_000 || json.Unmarshal(b, f) != nil || f.Format != Format || f.Flow == nil {
		return nil, errors.New("This is not a flow file.")
	}
	n := 0
	f.Flow.Each(func(string, *Card) { n++ })
	if n > MostCards || len(f.Places) > MostCards {
		return nil, errors.New("This flow has too many cards.")
	}
	f.Title = clean(f.Title, 80)
	seen := map[int64]bool{}
	for i := range f.Places {
		p := &f.Places[i]
		p.Label = clean(p.Label, 60)
		if KindOf(p.Kind) == nil || p.N < 1 || seen[p.N] {
			return nil, errors.New("The places for devices in this file are damaged.")
		}
		seen[p.N] = true
	}
	ok := true
	f.Flow.devices(func(id int64) int64 { ok = ok && seen[id]; return id })
	if !ok {
		return nil, errors.New("The places for devices in this file are damaged.")
	}
	f.Flow.Each(func(_ string, c *Card) { c.Who = 0 })
	Tidy(f.Flow)
	return f, nil
}

// Fill puts own devices into the places.
func (f *File) Fill(own map[int64]int64, h *Home) (*Doc, error) {
	for _, p := range f.Places {
		x := h.Devs[own[p.N]]
		if x == nil {
			return nil, fmt.Errorf("Choose a device for %s.", p.Label)
		}
		if x.Kind != p.Kind {
			return nil, fmt.Errorf("%s needs a device of the kind “%s”.", p.Label, KindOf(p.Kind).Label)
		}
	}
	d := f.Flow.copy()
	d.devices(func(id int64) int64 { return own[id] })
	return d, nil
}
