// Package flow holds flows as data: their cards, a plain-language reading, the machine that carries
// them out, a replay on recorded days and a search for conflicts. It knows neither the database nor the web,
// so the live home and the replay run exactly the same code.
package flow

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Prop is one value that a device has.
type Prop struct {
	Name, Label, Type string // Type: switch, number, moment
	Min, Max          float64
	Unit, On, Off     string
	Set               bool
}

// Kind is a sort of device.
type Kind struct {
	Key, Label, Icon string
	Props            []Prop
	Sensitive        bool // locks, alarm, garage doors, heaters
}

// Kinds lists every sort of device that Switchplate knows.
var Kinds = []Kind{
	{Key: "light", Label: "Light", Icon: "bulb", Props: []Prop{{Name: "on", Label: "Light", Type: "switch", On: "on", Off: "off", Set: true}, {Name: "level", Label: "Brightness", Type: "number", Min: 0, Max: 100, Unit: "%", Set: true}}},
	{Key: "plug", Label: "Plug", Icon: "plug", Props: []Prop{{Name: "on", Label: "Plug", Type: "switch", On: "on", Off: "off", Set: true}, {Name: "power", Label: "Power", Type: "number", Min: 0, Max: 25000, Unit: "W"}}},
	{Key: "fan", Label: "Fan", Icon: "fan", Props: []Prop{{Name: "on", Label: "Fan", Type: "switch", On: "on", Off: "off", Set: true}}},
	{Key: "blind", Label: "Blind", Icon: "blind", Props: []Prop{{Name: "position", Label: "Open", Type: "number", Min: 0, Max: 100, Unit: "%", Set: true}}},
	{Key: "heater", Label: "Heater", Icon: "flame", Sensitive: true, Props: []Prop{{Name: "on", Label: "Heater", Type: "switch", On: "on", Off: "off", Set: true}, {Name: "power", Label: "Power", Type: "number", Min: 0, Max: 25000, Unit: "W"}}},
	{Key: "lock", Label: "Lock", Icon: "lock", Sensitive: true, Props: []Prop{{Name: "locked", Label: "Lock", Type: "switch", On: "locked", Off: "unlocked", Set: true}}},
	{Key: "alarm", Label: "Alarm", Icon: "shield", Sensitive: true, Props: []Prop{{Name: "armed", Label: "Alarm", Type: "switch", On: "armed", Off: "disarmed", Set: true}}},
	{Key: "garage", Label: "Garage door", Icon: "garage", Sensitive: true, Props: []Prop{{Name: "open", Label: "Door", Type: "switch", On: "open", Off: "closed", Set: true}}},
	{Key: "contact", Label: "Door or window contact", Icon: "door", Props: []Prop{{Name: "open", Label: "Contact", Type: "switch", On: "open", Off: "closed"}}},
	{Key: "motion", Label: "Motion sensor", Icon: "walk", Props: []Prop{{Name: "motion", Label: "Motion", Type: "switch", On: "sees movement", Off: "sees no movement"}}},
	{Key: "climate", Label: "Thermometer", Icon: "thermo", Props: []Prop{{Name: "temperature", Label: "Temperature", Type: "number", Min: -50, Max: 90, Unit: "°C"}, {Name: "humidity", Label: "Humidity", Type: "number", Min: 0, Max: 100, Unit: "%"}}},
	{Key: "lux", Label: "Daylight sensor", Icon: "sun", Props: []Prop{{Name: "lux", Label: "Daylight", Type: "number", Min: 0, Max: 200000, Unit: "lx"}}},
	{Key: "smoke", Label: "Smoke detector", Icon: "smoke", Props: []Prop{{Name: "smoke", Label: "Smoke", Type: "switch", On: "reports smoke", Off: "reports no smoke"}}},
	{Key: "leak", Label: "Water sensor", Icon: "drop", Props: []Prop{{Name: "wet", Label: "Water", Type: "switch", On: "is wet", Off: "is dry"}}},
	{Key: "button", Label: "Button", Icon: "button", Props: []Prop{{Name: "pressed", Label: "Button", Type: "moment", On: "pressed"}}},
	{Key: "meter", Label: "Power meter", Icon: "gauge", Props: []Prop{{Name: "power", Label: "Power", Type: "number", Min: 0, Max: 100000, Unit: "W"}}},
}

// KindOf returns a kind, or nil.
func KindOf(key string) *Kind {
	for i := range Kinds {
		if Kinds[i].Key == key {
			return &Kinds[i]
		}
	}
	return nil
}

// Prop returns a value of a kind, or nil.
func (k *Kind) Prop(name string) *Prop {
	if k == nil {
		return nil
	}
	for i := range k.Props {
		if k.Props[i].Name == name {
			return &k.Props[i]
		}
	}
	return nil
}

// Val is a number, a variable or the present value of a device.
type Val struct {
	N    float64 `json:"n"`
	Var  string  `json:"var,omitempty"`
	Dev  int64   `json:"dev,omitempty"`
	Prop string  `json:"prop,omitempty"`
}

// Card is one card on the board. Which fields count depends on Do.
type Card struct {
	ID     string  `json:"id"`
	Do     string  `json:"do"`
	Dev    int64   `json:"dev,omitempty"`
	Prop   string  `json:"prop,omitempty"`
	Op     string  `json:"op,omitempty"`
	Val    Val     `json:"val"`
	Sensor int64   `json:"sensor,omitempty"`
	Gap    float64 `json:"gap,omitempty"`
	For    int     `json:"for,omitempty"` // minutes
	At     string  `json:"at,omitempty"`
	Until  string  `json:"until,omitempty"`
	Days   []int   `json:"days,omitempty"` // 1 is Monday
	Sun    string  `json:"sun,omitempty"`
	Offset int     `json:"offset,omitempty"` // minutes
	Mode   string  `json:"mode,omitempty"`
	Who    int64   `json:"who,omitempty"`
	Hours  int     `json:"hours,omitempty"`
	Not    bool    `json:"not,omitempty"`
	Name   string  `json:"name,omitempty"`
	Text   string  `json:"text,omitempty"`
	Secs   int     `json:"secs,omitempty"`
	Max    int     `json:"max,omitempty"`
	Any    bool    `json:"any,omitempty"`
	If     []Card  `json:"if,omitempty"`
	Then   []Card  `json:"then,omitempty"`
	Else   []Card  `json:"else,omitempty"`
}

// Doc is a whole flow: when something happens, and conditions hold, then do.
type Doc struct {
	When  []Card `json:"when"`
	If    []Card `json:"if"`
	Any   bool   `json:"any,omitempty"`
	Then  []Card `json:"then"`
	Else  []Card `json:"else"`
	Again string `json:"again,omitempty"` // restart, ignore, beside
}

// Dev is a device with its present state. Switches are 0 or 1.
type Dev struct {
	ID         int64
	Name, Room string
	Kind       string
	State      map[string]float64
	Since      map[string]int64 // time of the last report in milliseconds
	Sim        bool
}

// Person is a member who lets the home know whether they are in.
type Person struct {
	Name  string
	Home  bool
	Named bool // flows and pages may use the name
}

// Home is what flows can see.
type Home struct {
	Loc      *time.Location
	Lat, Lon float64
	Placed   bool
	Mode     string
	Devs     map[int64]*Dev
	People   map[int64]*Person
	Rates    []Rate
	Base     float64
	Currency string
}

// Modes of a home.
var Modes = []string{"day", "night", "away"}

// Problem is a mistake on one card.
type Problem struct {
	Card string `json:"card"`
	Text string `json:"text"`
}

// Limits that hold for every flow, whoever or whatever wrote it.
const (
	MostCards   = 60
	MostDepth   = 4
	MostWait    = 24 * 3600
	MostRepeats = 200
)

// Number writes a value without needless digits.
func Number(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func clock(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}

// Tidy cleans texts and gives every card an id of its own.
func Tidy(d *Doc) {
	seen, n := map[string]bool{}, 0
	good := func(s string) bool {
		return s != "" && len(s) <= 12 && !strings.ContainsFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	}
	var walk func(cs []Card)
	walk = func(cs []Card) {
		for i := range cs {
			c := &cs[i]
			for !good(c.ID) || seen[c.ID] {
				n++
				c.ID = fmt.Sprintf("c%d", n)
			}
			seen[c.ID] = true
			c.Text, c.Name = clean(c.Text, 200), clean(c.Name, 24)
			slices.Sort(c.Days)
			c.Days = slices.Compact(c.Days)
			walk(c.If)
			walk(c.Then)
			walk(c.Else)
		}
	}
	for _, p := range []*[]Card{&d.When, &d.If, &d.Then, &d.Else} {
		if *p == nil {
			*p = []Card{}
		}
		walk(*p)
	}
	if d.Again == "" {
		d.Again = "restart"
	}
}

func clean(s string, most int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	r := []rune(strings.Join(strings.Fields(s), " "))
	return strings.TrimSpace(string(r[:min(len(r), most)]))
}

// Clean makes one line of text without control signs.
func Clean(s string, most int) string { return clean(s, most) }

// Each visits every card of a flow with its place: when, if or then.
func (d *Doc) Each(fn func(place string, c *Card)) {
	var walk func(place string, cs []Card)
	walk = func(place string, cs []Card) {
		for i := range cs {
			fn(place, &cs[i])
			walk("if", cs[i].If)
			walk("then", cs[i].Then)
			walk("then", cs[i].Else)
		}
	}
	walk("when", d.When)
	walk("if", d.If)
	walk("then", d.Then)
	walk("then", d.Else)
}

// Sensitive returns the locks, alarms, garage doors and heaters that a flow would move.
func (d *Doc) Sensitive(h *Home) []int64 {
	out := []int64{}
	d.Each(func(place string, c *Card) {
		if place == "then" && (c.Do == "set" || c.Do == "keep") {
			if x := h.Devs[c.Dev]; x != nil && KindOf(x.Kind) != nil && KindOf(x.Kind).Sensitive && !slices.Contains(out, c.Dev) {
				out = append(out, c.Dev)
			}
		}
	})
	return out
}

// Check finds mistakes that keep a flow from being saved. The same rules hold for the page, the API,
// a file and a language model.
func Check(d *Doc, h *Home) []Problem {
	out, cards, vars := []Problem{}, 0, map[string]bool{}
	bad := func(c *Card, f string, a ...any) { out = append(out, Problem{c.ID, fmt.Sprintf(f, a...)}) }
	d.Each(func(place string, c *Card) {
		cards++
		if place == "then" && c.Do == "var" {
			vars[c.Name] = true
		}
	})
	if cards > MostCards {
		return []Problem{{"", fmt.Sprintf("A flow has up to %d cards.", MostCards)}}
	}
	prop := func(c *Card, id int64, name string) (*Dev, *Prop) {
		x := h.Devs[id]
		if x == nil {
			bad(c, "Choose a device.")
			return nil, nil
		}
		p := KindOf(x.Kind).Prop(name)
		if p == nil {
			bad(c, "%s has no such value.", x.Name)
		}
		return x, p
	}
	within := func(c *Card, p *Prop, v float64) {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			bad(c, "This is not a number.")
		} else if p.Type == "switch" && v != 0 && v != 1 {
			bad(c, "Choose one of the two positions.")
		} else if p.Type == "number" && (v < p.Min || v > p.Max) {
			bad(c, "%s goes from %s to %s %s.", p.Label, Number(p.Min), Number(p.Max), p.Unit)
		}
	}
	days := func(c *Card) {
		if slices.ContainsFunc(c.Days, func(n int) bool { return n < 1 || n > 7 }) {
			bad(c, "Days are numbers from 1 for Monday to 7 for Sunday.")
		}
	}
	mode := func(c *Card) {
		if !slices.Contains(Modes, c.Mode) {
			bad(c, "Choose day, night or away.")
		}
	}
	who := func(c *Card) {
		if c.Who != 0 && (h.People[c.Who] == nil || !h.People[c.Who].Named) {
			bad(c, "This person does not share their presence by name. Choose “somebody” or ask them.")
		}
	}
	place := func(c *Card) {
		if !h.Placed {
			bad(c, "Enter where the home is under Home settings first. Sunrise is calculated from that.")
		}
	}
	hours := func(c *Card) {
		if c.Hours < 1 || c.Hours > 23 {
			bad(c, "Choose from 1 to 23 hours.")
		}
	}
	varName := func(c *Card, s string) {
		if s == "" || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' }) {
			bad(c, "Give the variable a name of letters and digits.")
		}
	}
	val := func(c *Card, p *Prop) {
		switch {
		case c.Val.Var != "":
			if !vars[c.Val.Var] {
				bad(c, "No card sets the variable “%s”.", c.Val.Var)
			}
		case c.Val.Dev != 0:
			if _, q := prop(c, c.Val.Dev, c.Val.Prop); q != nil && q.Type == "moment" {
				bad(c, "A button has no value to read.")
			}
		case p != nil:
			within(c, p, c.Val.N)
		case math.IsNaN(c.Val.N) || math.Abs(c.Val.N) > 1e9:
			bad(c, "This number is too large.")
		}
	}
	compare := func(c *Card, when bool) {
		_, p := prop(c, c.Dev, c.Prop)
		if p == nil {
			return
		}
		ops := map[string][]string{"switch": {"is"}, "number": {"above", "below"}, "moment": {}}[p.Type]
		if when {
			ops = append(ops, "changes")
			if p.Type == "moment" {
				ops = []string{"is"}
			}
		}
		if !slices.Contains(ops, c.Op) {
			bad(c, "Choose how %s should be compared.", strings.ToLower(p.Label))
			return
		}
		if c.Op != "changes" && p.Type != "moment" {
			if when && (c.Val.Var != "" || c.Val.Dev != 0) {
				bad(c, "A flow starts at a fixed value.")
				return
			}
			val(c, p)
		}
		if c.Gap < 0 || c.Gap > 0 && (p.Type != "number" || !when) || c.Gap > p.Max-p.Min {
			bad(c, "The gap does not fit this value.")
		}
		if c.For < 0 || c.For > 24*60 || c.For > 0 && (p.Type == "moment" || c.Op == "changes" || !when) {
			bad(c, "“For” takes 1 minute to 24 hours and needs a state that can last.")
		}
	}
	var conds func(cs []Card, owner *Card)
	conds = func(cs []Card, owner *Card) {
		for i := range cs {
			c := &cs[i]
			if len(c.If)+len(c.Then)+len(c.Else) > 0 {
				bad(c, "A condition has no cards inside.")
			}
			switch c.Do {
			case "device":
				compare(c, false)
			case "time":
				a, ok := clock(c.At)
				b, ok2 := clock(c.Until)
				if !ok || !ok2 || a == b {
					bad(c, "Enter two different times such as 22:00 and 06:30.")
				}
				days(c)
			case "days":
				if days(c); len(c.Days) == 0 {
					bad(c, "Choose at least one day.")
				}
			case "sun":
				if place(c); c.Sun != "up" && c.Sun != "down" {
					bad(c, "Choose whether the sun is up or down.")
				}
			case "mode":
				mode(c)
			case "home":
				who(c)
			case "price":
				if c.Op != "above" && c.Op != "below" {
					bad(c, "Choose above or below.")
				}
				val(c, nil)
			case "cheap":
				hours(c)
			case "var":
				if varName(c, c.Name); c.Name != "" && !vars[c.Name] {
					bad(c, "No card sets the variable “%s”.", c.Name)
				}
				if c.Op != "above" && c.Op != "below" && c.Op != "is" {
					bad(c, "Choose above, below or is.")
				}
				val(c, nil)
			default:
				bad(c, "This card does not exist as a condition.")
			}
		}
	}
	var steps func(cs []Card, depth int)
	steps = func(cs []Card, depth int) {
		for i := range cs {
			c := &cs[i]
			if depth > MostDepth {
				bad(c, "Cards can be nested up to %d deep.", MostDepth)
				return
			}
			nested := c.Do == "if" || c.Do == "repeat"
			if !nested && len(c.Then)+len(c.Else) > 0 || !nested && c.Do != "await" && len(c.If) > 0 {
				bad(c, "This card has no cards inside.")
			}
			switch c.Do {
			case "set":
				if x, p := prop(c, c.Dev, c.Prop); p != nil {
					if !p.Set {
						bad(c, "%s can only be read.", x.Name)
					} else {
						val(c, p)
					}
				}
			case "keep":
				if x, p := prop(c, c.Dev, "on"); p != nil && !p.Set {
					bad(c, "%s cannot be switched.", x.Name)
				}
				if x := h.Devs[c.Sensor]; x == nil || KindOf(x.Kind).Prop("temperature") == nil {
					bad(c, "Choose a thermometer.")
				}
				if c.Val.Var != "" || c.Val.Dev != 0 {
					val(c, nil)
				} else if c.Val.N < 5 || c.Val.N > 35 {
					bad(c, "Choose a temperature from 5 to 35 °C.")
				}
				if c.Gap < .2 || c.Gap > 5 {
					bad(c, "The gap goes from 0.2 to 5 degrees. Without one the heater would switch all the time.")
				}
			case "mode":
				mode(c)
			case "wait":
				if c.Secs < 1 || c.Secs > MostWait {
					bad(c, "Wait from 1 second to 24 hours.")
				}
			case "await":
				if len(c.If) == 0 {
					bad(c, "Say what to wait for.")
				}
				if c.Max < 1 || c.Max > 24*60 {
					bad(c, "Give up after 1 minute to 24 hours.")
				}
				conds(c.If, c)
			case "if":
				if len(c.If) == 0 {
					bad(c, "Add a condition.")
				}
				if len(c.Then)+len(c.Else) == 0 {
					bad(c, "Add a card to do.")
				}
				conds(c.If, c)
				steps(c.Then, depth+1)
				steps(c.Else, depth+1)
			case "repeat":
				if len(c.Then) == 0 {
					bad(c, "Add a card to repeat.")
				}
				if len(c.Else) > 0 {
					bad(c, "A repetition has no “otherwise”.")
				}
				if c.Secs < 5 || c.Secs > MostWait {
					bad(c, "Leave 5 seconds to 24 hours between two rounds.")
				}
				if c.Max < 1 || c.Max > MostRepeats {
					bad(c, "Stop after 1 to %d rounds at the latest.", MostRepeats)
				}
				conds(c.If, c)
				steps(c.Then, depth+1)
			case "var":
				if varName(c, c.Name); c.Op != "set" && c.Op != "add" {
					bad(c, "Choose set or add.")
				}
				val(c, nil)
			case "say":
				if c.Text == "" {
					bad(c, "Write the message.")
				}
			case "stop":
			default:
				bad(c, "This card does not exist as a step.")
			}
		}
	}
	if len(d.When) == 0 {
		out = append(out, Problem{"", "Add a card that says when the flow starts."})
	}
	for i := range d.When {
		c := &d.When[i]
		if len(c.If)+len(c.Then)+len(c.Else) > 0 {
			bad(c, "A starting card has no cards inside.")
		}
		switch c.Do {
		case "device":
			compare(c, true)
		case "time":
			if _, ok := clock(c.At); !ok {
				bad(c, "Enter a time such as 06:30.")
			}
			days(c)
		case "sun":
			if place(c); c.Sun != "sunrise" && c.Sun != "sunset" {
				bad(c, "Choose sunrise or sunset.")
			}
			if c.Offset < -180 || c.Offset > 180 {
				bad(c, "The offset goes up to 180 minutes.")
			}
			days(c)
		case "mode":
			mode(c)
		case "arrive", "leave":
			who(c)
		case "every":
			if !slices.Contains([]int{5, 10, 15, 20, 30, 60, 120, 180, 240, 360, 720}, c.Max) {
				bad(c, "Choose one of the listed intervals.")
			}
		case "cheap":
			hours(c)
		default:
			bad(c, "This card does not exist as a start.")
		}
	}
	conds(d.If, nil)
	if len(d.Then)+len(d.Else) == 0 {
		out = append(out, Problem{"", "Add a card that says what to do."})
	}
	if len(d.Else) > 0 && len(d.If) == 0 {
		out = append(out, Problem{"", "“Otherwise” needs a condition."})
	}
	steps(d.Then, 1)
	steps(d.Else, 1)
	if !slices.Contains([]string{"restart", "ignore", "beside"}, d.Again) {
		out = append(out, Problem{"", "Choose what happens when the flow starts while it is still running."})
	}
	return out
}
