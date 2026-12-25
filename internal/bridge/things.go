package bridge

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
)

// Source says where a value comes from.
type Source struct {
	Topic string  `json:"topic"`
	Path  string  `json:"path"` // a.b inside a JSON answer; empty takes the whole text
	On    string  `json:"on"`
	Off   string  `json:"off"`
	Scale float64 `json:"scale"` // the value is multiplied by this
}

// Target says how a value is set.
type Target struct {
	Topic  string  `json:"topic"`
	Method string  `json:"method"`
	URL    string  `json:"url"`
	Body   string  `json:"body"` // {{value}} is replaced
	Type   string  `json:"type"`
	On     string  `json:"on"`
	Off    string  `json:"off"`
	Scale  float64 `json:"scale"`
}

// Thing is one device.
type Thing struct {
	Key    string            `json:"key"`
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Get    string            `json:"get"`
	Poll   int               `json:"poll"`
	Values map[string]Source `json:"values"`
	Set    map[string]Target `json:"set"`
}

// Check finds mistakes in a device from the configuration.
func (t *Thing) Check() error {
	k := flow.KindOf(t.Kind)
	switch {
	case t.Key == "" || len(t.Key) > 200:
		return fmt.Errorf("a device needs a key")
	case k == nil:
		return fmt.Errorf("%s: unknown kind %q", t.Key, t.Kind)
	case t.Get != "" && !isWeb(t.Get):
		return fmt.Errorf("%s: get must be an http or https address", t.Key)
	}
	for n, s := range t.Values {
		if k.Prop(n) == nil {
			return fmt.Errorf("%s: a %s has no value %q", t.Key, t.Kind, n)
		}
		if t.Get == "" && (s.Topic == "" || strings.ContainsAny(s.Topic, "+#")) {
			return fmt.Errorf("%s: %s needs a topic without wildcards", t.Key, n)
		}
	}
	for n, s := range t.Set {
		if p := k.Prop(n); p == nil || !p.Set {
			return fmt.Errorf("%s: %q of a %s cannot be set", t.Key, n, t.Kind)
		}
		if s.Topic == "" && !isWeb(s.URL) {
			return fmt.Errorf("%s: set needs a topic or an http address", t.Key)
		}
	}
	return nil
}

func isWeb(u string) bool { return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") }

func pick(payload, path string) (string, bool) {
	if path == "" {
		return strings.TrimSpace(payload), true
	}
	var v any
	if json.Unmarshal([]byte(payload), &v) != nil {
		return "", false
	}
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			n, ok := x[k]
			if !ok {
				return "", false
			}
			v = n
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return "", false
			}
			v = x[i]
		default:
			return "", false
		}
	}
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	}
	return "", false
}

// Read turns a payload into a value.
func (s Source) Read(p *flow.Prop, payload string) (float64, bool) {
	v, ok := pick(payload, s.Path)
	if !ok || p == nil {
		return 0, false
	}
	if p.Type == "moment" {
		return 1, v != "" && (s.On == "" || v == s.On)
	}
	if p.Type == "switch" {
		if s.On != "" || s.Off != "" {
			if v == s.On {
				return 1, true
			}
			if v == s.Off {
				return 0, true
			}
			if s.On != "" && s.Off != "" {
				return 0, false
			}
		}
		switch strings.ToLower(v) {
		case "on", "true", "1", "open", "yes":
			return 1, true
		case "off", "false", "0", "closed", "no":
			return 0, true
		}
		return 0, false
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	if s.Scale != 0 {
		n = math.Round(n*s.Scale*100) / 100
	}
	return n, true
}

// Write turns a value into a payload.
func (t Target) Write(p *flow.Prop, v float64) string {
	s := ""
	if p.Type == "switch" {
		on, off := t.On, t.Off
		if on == "" {
			on = "ON"
		}
		if off == "" {
			off = "OFF"
		}
		if s = off; v == 1 {
			s = on
		}
	} else {
		if t.Scale != 0 {
			v *= t.Scale
		}
		s = strconv.Itoa(int(math.Round(v)))
	}
	if t.Body != "" {
		return strings.ReplaceAll(t.Body, "{{value}}", s)
	}
	return s
}

// short forms that discovery messages use to save memory
var short = map[string]string{
	"avty_t": "availability_topic", "bri_cmd_t": "brightness_command_topic", "bri_scl": "brightness_scale", "bri_stat_t": "brightness_state_topic", "bri_val_tpl": "brightness_value_template", "cmd_t": "command_topic", "dev": "device", "dev_cla": "device_class",
	"ids": "identifiers", "pl_cls": "payload_close", "pl_lock": "payload_lock", "pl_off": "payload_off", "pl_on": "payload_on", "pl_open": "payload_open", "pl_unlk": "payload_unlock", "pos_clsd": "position_closed", "pos_open": "position_open", "pos_t": "position_topic", "pos_tpl": "position_template",
	"set_pos_t": "set_position_topic", "stat_clsd": "state_closed", "stat_locked": "state_locked", "stat_off": "state_off", "stat_on": "state_on", "stat_open": "state_open", "stat_t": "state_topic", "stat_unlocked": "state_unlocked", "stat_val_tpl": "state_value_template", "uniq_id": "unique_id", "unit_of_meas": "unit_of_measurement", "val_tpl": "value_template",
}

var (
	tplJSON = regexp.MustCompile(`^\{\{\s*value_json((?:\.[A-Za-z0-9_]+|\[['"][^'"\]]+['"]\])+)\s*(?:\|\s*(?:float|int|round)(?:\([0-9, ]*\))?\s*)*\}\}$`)
	tplPart = regexp.MustCompile(`\.([A-Za-z0-9_]+)|\[['"]([^'"\]]+)['"]\]`)
	tplText = regexp.MustCompile(`^\{\{\s*value\s*(?:\|\s*(?:float|int|round)(?:\([0-9, ]*\))?\s*)*\}\}$`)
)

// template understands the plain forms {{ value }} and {{ value_json.a.b }}. Anything else is refused, not guessed.
func template(s string) (path string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || tplText.MatchString(s) {
		return "", true
	}
	m := tplJSON.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	parts := []string{}
	for _, x := range tplPart.FindAllStringSubmatch(m[1], -1) {
		if x[1]+x[2] == "" || strings.Contains(x[2], ".") {
			return "", false
		}
		parts = append(parts, x[1]+x[2])
	}
	return strings.Join(parts, "."), true
}

// Part is what one discovery message adds to a device.
type Part struct {
	ID    string // the message
	Thing Thing
	Why   string // set if the message cannot be used
}

// Discover reads a discovery message in the Home Assistant style. An empty payload removes the device.
func Discover(prefix, topic, payload string) (Part, bool) {
	rest, ok := strings.CutPrefix(topic, prefix+"/")
	rest, ok2 := strings.CutSuffix(rest, "/config")
	if !ok || !ok2 {
		return Part{}, false
	}
	p := strings.Split(rest, "/")
	if len(p) < 2 || len(p) > 3 {
		return Part{}, false
	}
	out := Part{ID: rest}
	if strings.TrimSpace(payload) == "" {
		return out, true
	}
	raw := map[string]any{}
	if json.Unmarshal([]byte(payload), &raw) != nil {
		out.Why = "this is not JSON"
		return out, true
	}
	base, _ := raw["~"].(string)
	long := func(m map[string]any) map[string]any {
		o := map[string]any{}
		for k, v := range m {
			if l := short[k]; l != "" {
				k = l
			}
			o[k] = v
		}
		return o
	}
	cfg := long(raw)
	s := func(k string) string {
		switch v := cfg[k].(type) {
		case string:
			if strings.HasSuffix(k, "_topic") && base != "" {
				if t, ok := strings.CutPrefix(v, "~"); ok {
					v = base + t
				} else if t, ok := strings.CutSuffix(v, "~"); ok {
					v = t + base
				}
			}
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(v)
		}
		return ""
	}
	def := func(k, d string) string {
		if v := s(k); v != "" {
			return v
		}
		return d
	}
	numb := func(k string, d float64) float64 {
		if v, ok := cfg[k].(float64); ok && v > 0 {
			return v
		}
		return d
	}
	dev := map[string]any{}
	if d, ok := cfg["device"].(map[string]any); ok {
		dev = long(d)
	}
	ident := ""
	switch v := dev["identifiers"].(type) {
	case string:
		ident = v
	case []any:
		if len(v) > 0 {
			ident = fmt.Sprint(v[0])
		}
	}
	devName, _ := dev["name"].(string)
	name := def("name", devName)
	if name == "" {
		name = p[len(p)-1]
	}
	t := &out.Thing
	*t = Thing{Key: "mqtt:" + def("unique_id", rest), Name: name, Values: map[string]Source{}, Set: map[string]Target{}}
	group := func(family string) { // several messages of one device that belong together
		if ident != "" {
			t.Key = "mqtt:" + ident + ":" + family
			if devName != "" {
				t.Name = devName
			}
		}
	}
	path := func(k string) string {
		x, ok := template(s(k))
		if !ok {
			out.Why = "the template “" + s(k) + "” is not supported"
		}
		return x
	}
	val := func(prop, topicKey, tpl string, src Source) {
		if src.Topic = s(topicKey); src.Topic != "" {
			src.Path = path(tpl)
			t.Values[prop] = src
		}
	}
	set := func(prop, topicKey string, x Target) {
		if x.Topic = s(topicKey); x.Topic != "" {
			t.Set[prop] = x
		}
	}
	on, off := def("payload_on", "ON"), def("payload_off", "OFF")
	class := s("device_class")
	switch p[0] {
	case "light":
		t.Kind = "light"
		if s("schema") == "json" {
			top := s("state_topic")
			scale := numb("brightness_scale", 255)
			if top != "" {
				t.Values["on"] = Source{Topic: top, Path: "state", On: "ON", Off: "OFF"}
				if s("brightness") == "true" {
					t.Values["level"] = Source{Topic: top, Path: "brightness", Scale: 100 / scale}
				}
			}
			set("on", "command_topic", Target{Body: `{"state":"{{value}}"}`})
			if s("brightness") == "true" {
				set("level", "command_topic", Target{Body: `{"state":"ON","brightness":{{value}}}`, Scale: scale / 100})
			}
			break
		}
		if s("schema") == "template" {
			out.Why = "lights with templates are not supported"
			break
		}
		val("on", "state_topic", "state_value_template", Source{On: on, Off: off})
		set("on", "command_topic", Target{On: on, Off: off})
		scale := numb("brightness_scale", 255)
		val("level", "brightness_state_topic", "brightness_value_template", Source{Scale: 100 / scale})
		set("level", "brightness_command_topic", Target{Scale: scale / 100})
	case "switch", "fan":
		t.Kind = map[string]string{"switch": "plug", "fan": "fan"}[p[0]]
		if p[0] == "switch" {
			group("plug")
		}
		tpl := "value_template"
		if p[0] == "fan" {
			tpl = "state_value_template"
		}
		val("on", "state_topic", tpl, Source{On: def("state_on", on), Off: def("state_off", off)})
		set("on", "command_topic", Target{On: on, Off: off})
	case "lock":
		t.Kind = "lock"
		val("locked", "state_topic", "value_template", Source{On: def("state_locked", "LOCKED"), Off: def("state_unlocked", "UNLOCKED")})
		set("locked", "command_topic", Target{On: def("payload_lock", "LOCK"), Off: def("payload_unlock", "UNLOCK")})
	case "cover":
		if class == "garage" || class == "gate" || class == "door" {
			t.Kind = "garage"
			val("open", "state_topic", "value_template", Source{On: def("state_open", "open"), Off: def("state_closed", "closed")})
			set("open", "command_topic", Target{On: def("payload_open", "OPEN"), Off: def("payload_close", "CLOSE")})
			break
		}
		t.Kind = "blind"
		if numb("position_open", 100) != 100 || numb("position_closed", 0) != 0 {
			out.Why = "covers whose positions do not go from 0 to 100 are not supported"
			break
		}
		val("position", "position_topic", "position_template", Source{})
		set("position", "set_position_topic", Target{})
	case "binary_sensor":
		kind := map[string][2]string{"door": {"contact", "open"}, "window": {"contact", "open"}, "opening": {"contact", "open"}, "garage_door": {"contact", "open"}, "motion": {"motion", "motion"}, "occupancy": {"motion", "motion"}, "smoke": {"smoke", "smoke"}, "moisture": {"leak", "wet"}}[class]
		if kind[0] == "" {
			out.Why = "binary sensors of the class “" + class + "” are not supported"
			break
		}
		t.Kind = kind[0]
		val(kind[1], "state_topic", "value_template", Source{On: on, Off: off})
	case "sensor":
		unit := s("unit_of_measurement")
		switch class {
		case "temperature":
			if unit != "" && unit != "°C" {
				out.Why = "temperatures in " + unit + " are not supported"
			}
			t.Kind = "climate"
			group("climate")
			val("temperature", "state_topic", "value_template", Source{})
		case "humidity":
			t.Kind = "climate"
			group("climate")
			val("humidity", "state_topic", "value_template", Source{})
		case "illuminance":
			t.Kind = "lux"
			val("lux", "state_topic", "value_template", Source{})
		case "power":
			t.Kind = "plug"
			group("plug")
			x := Source{}
			if unit == "kW" {
				x.Scale = 1000
			} else if unit != "" && unit != "W" {
				out.Why = "power in " + unit + " is not supported"
			}
			val("power", "state_topic", "value_template", x)
		default:
			out.Why = "sensors of the class “" + class + "” are not supported"
		}
	default:
		out.Why = "“" + p[0] + "” is not supported"
	}
	if out.Why == "" && len(t.Values)+len(t.Set) == 0 {
		out.Why = "it names no topic"
	}
	for _, x := range t.Values {
		if out.Why == "" && strings.ContainsAny(x.Topic, "+#") {
			out.Why = "its topic has a wildcard"
		}
	}
	return out, true
}
