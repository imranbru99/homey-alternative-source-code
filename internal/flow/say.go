package flow

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// isolate keeps a name written from right to left from turning the rest of the sentence around.
func isolate(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.Hebrew, unicode.Arabic, unicode.Syriac, unicode.Thaana)
	}) {
		return "\u2068" + s + "\u2069"
	}
	return s
}

// Called returns the name of a device for a sentence.
func (h *Home) Called(id int64) string {
	if x := h.Devs[id]; x != nil {
		return isolate(x.Name)
	}
	return "a device that no longer exists"
}

func (h *Home) prop(id int64, name string) *Prop {
	if x := h.Devs[id]; x != nil {
		return KindOf(x.Kind).Prop(name)
	}
	return nil
}

// Shown writes a value with its unit or position.
func (p *Prop) Shown(v float64) string {
	switch {
	case p == nil:
		return Number(v)
	case p.Type == "switch" && v == 0:
		return p.Off
	case p.Type != "number":
		return p.On
	case p.Unit == "%" || p.Unit == "":
		return Number(v) + p.Unit
	}
	return Number(v) + " " + p.Unit
}

func (h *Home) person(id int64) string {
	if p := h.People[id]; p != nil && p.Named {
		return isolate(p.Name)
	}
	return "a person who does not share this"
}

func (h *Home) val(v Val, p *Prop) string {
	switch {
	case v.Var != "":
		return "the value of “" + isolate(v.Var) + "”"
	case v.Dev != 0:
		q := h.prop(v.Dev, v.Prop)
		if q == nil {
			return "a value that no longer exists"
		}
		return "the " + strings.ToLower(q.Label) + " of " + h.Called(v.Dev)
	}
	return p.Shown(v.N)
}

// Act says what a change does, for example "turn Hall light on".
func (h *Home) Act(id int64, name string, v Val) string {
	n, p := h.Called(id), h.prop(id, name)
	if p == nil {
		return "change " + n
	}
	if v.Var == "" && v.Dev == 0 && p.Type == "switch" {
		switch name {
		case "locked":
			return map[bool]string{true: "lock ", false: "unlock "}[v.N == 1] + n
		case "armed":
			return map[bool]string{true: "arm ", false: "disarm "}[v.N == 1] + n
		case "open":
			return map[bool]string{true: "open ", false: "close "}[v.N == 1] + n
		}
		return "turn " + n + " " + p.Shown(v.N)
	}
	if name == "position" {
		if v.Var == "" && v.Dev == 0 && (v.N == 0 || v.N == 100) {
			return map[bool]string{true: "open ", false: "close "}[v.N == 100] + n
		}
		return "move " + n + " to " + h.val(v, p) + " open"
	}
	return "set " + n + " to " + h.val(v, p)
}

// State says how something is, for example "Hall light is on".
func (h *Home) State(id int64, name string, v float64) string {
	n, p := h.Called(id), h.prop(id, name)
	switch {
	case p == nil:
		return n
	case p.Type == "moment":
		return n + " was pressed"
	case p.Type == "switch" && (strings.HasPrefix(p.On, "sees") || strings.HasPrefix(p.On, "reports") || strings.HasPrefix(p.On, "is ")):
		return n + " " + p.Shown(v)
	case p.Type == "switch":
		return n + " is " + p.Shown(v)
	case name == "position":
		return n + " is " + p.Shown(v) + " open"
	}
	return n + ": " + strings.ToLower(p.Label) + " " + p.Shown(v)
}

func span(sec int) string {
	one := func(n int, w string) string {
		if n == 1 {
			return "1 " + w
		}
		return fmt.Sprintf("%d %ss", n, w)
	}
	switch {
	case sec%3600 == 0:
		return one(sec/3600, "hour")
	case sec%60 == 0:
		return one(sec/60, "minute")
	case sec > 3600:
		return one(sec/3600, "hour") + " " + one(sec%3600/60, "minute")
	case sec > 60:
		return one(sec/60, "minute") + " " + one(sec%60, "second")
	}
	return one(sec, "second")
}

// Span writes a duration in seconds.
func Span(sec int) string { return span(sec) }

var dayNames = []string{"", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

func daysText(ds []int) string {
	switch fmt.Sprint(ds) {
	case "[]", "[1 2 3 4 5 6 7]":
		return ""
	case "[1 2 3 4 5]":
		return " from Monday to Friday"
	case "[6 7]":
		return " at the weekend"
	}
	out := []string{}
	for _, d := range ds {
		if d > 0 && d < 8 {
			out = append(out, dayNames[d])
		}
	}
	return " on " + join(out, "and")
}

func join(xs []string, word string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " " + word + " " + xs[len(xs)-1]
}

// Begins reads a starting card.
func (h *Home) Begins(c *Card) string {
	switch c.Do {
	case "device":
		p := h.prop(c.Dev, c.Prop)
		switch {
		case p == nil:
			return "something happens to " + h.Called(c.Dev)
		case p.Type == "moment":
			return h.Called(c.Dev) + " is pressed"
		case c.Op == "changes":
			return "the " + strings.ToLower(p.Label) + " of " + h.Called(c.Dev) + " changes"
		}
		s := ""
		if p.Type == "switch" {
			s = h.State(c.Dev, c.Prop, c.Val.N)
			if c.For == 0 {
				s = strings.Replace(s, h.Called(c.Dev)+" is "+p.Shown(c.Val.N), h.Called(c.Dev)+" becomes "+p.Shown(c.Val.N), 1)
			}
		} else {
			w := map[string]string{"above": "rises above ", "below": "falls below "}[c.Op]
			if c.For > 0 {
				w = "stays " + c.Op + " "
			}
			s = "the " + strings.ToLower(p.Label) + " of " + h.Called(c.Dev) + " " + w + p.Shown(c.Val.N)
		}
		if c.For > 0 {
			s += " for " + span(c.For*60)
		}
		if c.Gap > 0 {
			back := c.Val.N - c.Gap
			if c.Op == "below" {
				back = c.Val.N + c.Gap
			}
			s += " (and not again before it was back at " + p.Shown(back) + ")"
		}
		return s
	case "time":
		return "it is " + c.At + daysText(c.Days)
	case "sun":
		if c.Offset != 0 {
			w := "after"
			if c.Offset < 0 {
				w = "before"
			}
			return span(max(c.Offset, -c.Offset)*60) + " " + w + " " + c.Sun + daysText(c.Days)
		}
		return "it is " + c.Sun + daysText(c.Days)
	case "mode":
		return "the home changes to " + c.Mode
	case "arrive":
		if c.Who == 0 {
			return "the first person comes home"
		}
		return h.person(c.Who) + " comes home"
	case "leave":
		if c.Who == 0 {
			return "the last person leaves"
		}
		return h.person(c.Who) + " leaves"
	case "every":
		return "another " + span(c.Max*60) + " have passed"
	case "cheap":
		return fmt.Sprintf("one of the %d cheapest hours of the day begins", c.Hours)
	}
	return "something happens"
}

// Holds reads a condition.
func (h *Home) Holds(c *Card) string {
	is := " is "
	if c.Not {
		is = " is not "
	}
	switch c.Do {
	case "device":
		p := h.prop(c.Dev, c.Prop)
		switch {
		case c.Op == "is" && fixed(c) && p != nil && p.Type == "switch":
			v := c.Val.N
			if c.Not { // a switch has two positions
				v = 1 - v
			}
			return h.State(c.Dev, c.Prop, v)
		case c.Op == "is":
			return h.Called(c.Dev) + is + "the same as " + h.val(c.Val, p)
		case p != nil:
			return "the " + strings.ToLower(p.Label) + " of " + h.Called(c.Dev) + is + c.Op + " " + h.val(c.Val, p)
		}
		return h.Called(c.Dev) + is + c.Op + " " + h.val(c.Val, nil)
	case "time":
		return "it" + is + "between " + c.At + " and " + c.Until + daysText(c.Days)
	case "days":
		t := daysText(c.Days)
		if t == "" {
			return "it" + is + "one of all days"
		}
		if strings.HasPrefix(t, " on ") {
			return "it" + is + strings.Replace(strings.TrimPrefix(t, " on "), " and ", " or ", 1)
		}
		return "it" + is + "a day" + t
	case "sun":
		return "the sun" + is + c.Sun
	case "mode":
		return "the home" + is + "set to " + c.Mode
	case "home":
		if c.Who != 0 {
			return h.person(c.Who) + is + "home"
		}
		if c.Not {
			return "nobody is home"
		}
		return "somebody is home"
	case "price":
		w := map[string]string{"above": "more than ", "below": "less than "}[c.Op]
		if c.Not {
			w = "not " + w
		}
		return "a kilowatt-hour costs " + w + h.val(c.Val, nil) + " " + h.Currency
	case "cheap":
		return fmt.Sprintf("this%sone of the %d cheapest hours of the day", is, c.Hours)
	case "var":
		return "“" + isolate(c.Name) + "”" + is + strings.TrimPrefix(c.Op+" ", "is ") + h.val(c.Val, nil)
	}
	return "something holds"
}

func (h *Home) all(cs []Card, any bool) string {
	out := []string{}
	for i := range cs {
		out = append(out, h.Holds(&cs[i]))
	}
	if any {
		return join(out, "or")
	}
	return join(out, "and")
}

// Does reads a step without the cards inside it.
func (h *Home) Does(c *Card) string {
	switch c.Do {
	case "set":
		return h.Act(c.Dev, c.Prop, c.Val)
	case "keep":
		return fmt.Sprintf("turn %s on below %s and off above %s, measured by %s", h.Called(c.Dev), h.edge(c, -1), h.edge(c, 1), h.Called(c.Sensor))
	case "mode":
		return "set the home to " + c.Mode
	case "wait":
		return "wait " + span(c.Secs)
	case "await":
		return "wait until " + h.all(c.If, c.Any) + ", but at most " + span(c.Max*60)
	case "if":
		return "if " + h.all(c.If, c.Any)
	case "repeat":
		s := fmt.Sprintf("repeat every %s, at most %d times", span(c.Secs), c.Max)
		if len(c.If) > 0 {
			s += ", until " + h.all(c.If, c.Any)
		}
		return s
	case "var":
		if c.Op == "add" {
			return "add " + h.val(c.Val, nil) + " to “" + isolate(c.Name) + "”"
		}
		return "remember " + h.val(c.Val, nil) + " as “" + isolate(c.Name) + "”"
	case "say":
		return "send everyone the message “" + isolate(c.Text) + "”"
	case "stop":
		return "stop here"
	}
	return "do something"
}

func (h *Home) edge(c *Card, side float64) string {
	if c.Val.Var != "" || c.Val.Dev != 0 {
		return map[float64]string{-1: "", 1: ""}[side] + h.val(c.Val, nil) + map[float64]string{-1: " minus ", 1: " plus "}[side] + Number(c.Gap/2)
	}
	return Number(c.Val.N+side*c.Gap/2) + " °C"
}

// Line is one line of the plain reading. Deep says how far it is moved in.
type Line struct {
	Deep int    `json:"deep"`
	Card string `json:"card"`
	Text string `json:"text"`
}

func upper(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(unicode.ToUpper(r[0])) + string(r[1:])
}

// Read writes a flow in plain sentences.
func (h *Home) Read(d *Doc) []Line {
	out := []Line{}
	for i := range d.When {
		w := "When "
		if i > 0 {
			w = "Or when "
		}
		if c := &d.When[i]; c.Do == "sun" && c.Offset != 0 {
			out = append(out, Line{0, c.ID, map[bool]string{true: "", false: "Or "}[i == 0] + h.Begins(c) + ":"})
			if i == 0 {
				out[0].Text = upper(out[0].Text)
			}
		} else {
			out = append(out, Line{0, c.ID, w + h.Begins(c) + ":"})
		}
	}
	for i := range out {
		if i < len(out)-1 {
			out[i].Text = strings.TrimSuffix(out[i].Text, ":")
		}
	}
	deep := 1
	if len(d.If) > 0 {
		out = append(out, Line{0, "", "If " + h.all(d.If, d.Any) + ":"})
	}
	var walk func(cs []Card, deep int)
	walk = func(cs []Card, deep int) {
		for i := range cs {
			c := &cs[i]
			s := upper(h.Does(c))
			if c.Do == "if" || c.Do == "repeat" {
				out = append(out, Line{deep, c.ID, s + ":"})
				walk(c.Then, deep+1)
				if len(c.Else) > 0 {
					out = append(out, Line{deep, c.ID, "Otherwise:"})
					walk(c.Else, deep+1)
				}
				continue
			}
			out = append(out, Line{deep, c.ID, dot(s)})
		}
	}
	if len(d.Then) == 0 {
		out = append(out, Line{deep, "", "Do nothing."})
	}
	walk(d.Then, deep)
	if len(d.Else) > 0 {
		out = append(out, Line{0, "", "Otherwise:"})
		walk(d.Else, deep)
	}
	return out
}

// dot ends a sentence, unless a quoted message at its end has already done so.
func dot(s string) string {
	t := strings.TrimSuffix(strings.TrimRight(s, "\u2069"), "”")
	if t != s && strings.ContainsAny(string(lastRune(strings.TrimRight(t, "\u2069"))), ".!?…") {
		return s
	}
	return s + "."
}

func lastRune(s string) rune { r, _ := utf8.DecodeLastRuneInString(s); return r }
