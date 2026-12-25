package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/app"
	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
	"github.com/imranbru99/homey-alternative-source-code/web"
)

func TestDiscover(t *testing.T) {
	read := func(topic, cfg string) Part {
		p, ok := Discover("homeassistant", "homeassistant/"+topic+"/config", cfg)
		if !ok {
			t.Fatal("not a discovery message:", topic)
		}
		return p
	}
	p := read("light/lamp", `{"~":"z/lamp","name":"Lamp","uniq_id":"l1","stat_t":"~/state","cmd_t":"~/set","bri_stat_t":"~/bri","bri_cmd_t":"~/bri/set","pl_on":"1","pl_off":"0"}`)
	if p.Why != "" || p.Thing.Key != "mqtt:l1" || p.Thing.Values["on"].Topic != "z/lamp/state" || p.Thing.Set["level"].Topic != "z/lamp/bri/set" {
		t.Errorf("%+v", p)
	}
	level := flow.KindOf("light").Prop("level")
	if v, ok := p.Thing.Values["level"].Read(level, "128"); !ok || v < 50 || v > 50.5 {
		t.Error(v)
	}
	if s := p.Thing.Set["level"].Write(level, 40); s != "102" {
		t.Error(s)
	}
	p = read("light/node/j", `{"schema":"json","brightness":true,"state_topic":"a","command_topic":"b"}`)
	if s := p.Thing.Set["level"].Write(level, 100); s != `{"state":"ON","brightness":255}` {
		t.Error(s)
	}
	if v, ok := p.Thing.Values["on"].Read(flow.KindOf("light").Prop("on"), `{"state":"ON","brightness":3}`); !ok || v != 1 {
		t.Error(v, ok)
	}
	// two messages of one device become one device
	a := read("sensor/n/t", `{"device_class":"temperature","unit_of_measurement":"°C","state_topic":"s","value_template":"{{ value_json.temperature | float }}","device":{"identifiers":["x9"],"name":"Attic"}}`)
	b := read("sensor/n/h", `{"device_class":"humidity","state_topic":"s","value_template":"{{ value_json['humidity'] }}","device":{"ids":"x9","name":"Attic"}}`)
	if a.Thing.Key != b.Thing.Key || a.Thing.Name != "Attic" || a.Why+b.Why != "" {
		t.Errorf("%+v %+v", a, b)
	}
	if v, ok := a.Thing.Values["temperature"].Read(flow.KindOf("climate").Prop("temperature"), `{"temperature":21.5,"humidity":40}`); !ok || v != 21.5 {
		t.Error(v, ok)
	}
	for topic, cfg := range map[string]string{
		"sensor/a":        `{"device_class":"temperature","state_topic":"s","value_template":"{{ (value|float - 32) * 5 / 9 }}"}`,
		"sensor/b":        `{"device_class":"temperature","unit_of_measurement":"°F","state_topic":"s"}`,
		"camera/c":        `{"topic":"s"}`,
		"switch/d":        `{"state_topic":"home/+/state"}`,
		"switch/e":        `{}`,
		"binary_sensor/f": `{"device_class":"tamper","state_topic":"s"}`,
		"cover/g":         `{"position_topic":"p","set_position_topic":"q","position_open":0,"position_closed":100}`,
		"light/h":         `not json`,
	} {
		if p := read(topic, cfg); p.Why == "" {
			t.Errorf("%s was taken: %+v", topic, p.Thing)
		}
	}
	if p := read("light/lamp", ""); p.Thing.Key != "" || p.Why != "" {
		t.Error("an empty message removes a device")
	}
	if p := read("lock/l", `{"state_topic":"s","command_topic":"c"}`); p.Thing.Set["locked"].Write(flow.KindOf("lock").Prop("locked"), 0) != "UNLOCK" {
		t.Error("lock")
	}
}

func FuzzDiscover(f *testing.F) {
	f.Add("light/x", `{"~":"a","stat_t":"~/b","val_tpl":"{{ value_json.a.b }}"}`)
	f.Fuzz(func(t *testing.T, topic, cfg string) {
		if p, ok := Discover("homeassistant", "homeassistant/"+topic+"/config", cfg); ok && p.Why == "" && p.Thing.Key != "" {
			if err := p.Thing.Check(); err != nil && len(p.Thing.Key) <= 200 {
				t.Error(err, cfg)
			}
		}
	})
}

func TestConfigMistakes(t *testing.T) {
	for _, s := range []string{`{"key":"","kind":"light"}`, `{"key":"a","kind":"spaceship"}`, `{"key":"a","kind":"light","values":{"on":{}}}`, `{"key":"a","kind":"light","values":{"on":{"topic":"a/#"}}}`, `{"key":"a","kind":"motion","set":{"motion":{"topic":"x"}}}`, `{"key":"a","kind":"plug","get":"file:///etc/passwd"}`, `{"key":"a","kind":"plug","set":{"on":{"url":"ftp://x"}}}`} {
		d := Thing{}
		if err := json.Unmarshal([]byte(s), &d); err != nil {
			t.Fatal(err)
		}
		if _, err := New("http://127.0.0.1:1", "k", Config{Devices: []Thing{d}}); err == nil {
			t.Error("taken:", s)
		}
	}
	for _, s := range []string{"", "home.example.com", "ftp://x"} {
		if _, err := New(s, "k", Config{}); err == nil {
			t.Error("taken:", s)
		}
	}
}

// home is a real server with one person in it.
type home struct {
	t   *testing.T
	a   *platform.App
	srv *httptest.Server
	c   *http.Client
	ws  int64
}

func newHome(t *testing.T) *home {
	t.Helper()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	a, err := platform.New(platform.Config{DataDir: t.TempDir(), Secret: "test", BaseURL: "http://home.test", MailFrom: "a@home.test"}, app.Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := app.Setup(ctx, a); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	jar, _ := cookiejar.New(nil)
	h := &home{t: t, a: a, srv: srv, c: &http.Client{Jar: jar}}
	t.Cleanup(func() {
		cancel()
		srv.CloseClientConnections()
		srv.Close()
		time.Sleep(20 * time.Millisecond)
		_ = a.DB.Close()
	})
	h.post("/register", "name", "Ines", "email", "ines@home.test", "password", "long-enough-pass", "workspace", "Harbour")
	h.ws = a.DB.Int("SELECT MAX(id) FROM workspaces")
	return h
}

func (h *home) post(path string, kv ...string) string {
	h.t.Helper()
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	r, err := h.c.PostForm(h.srv.URL+path, v)
	if err != nil {
		h.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode >= 400 {
		h.t.Fatalf("%s: %d %s", path, r.StatusCode, b)
	}
	return string(b)
}

func (h *home) pair() string {
	h.t.Helper()
	code := regexp.MustCompile(`[A-Z2-9]{4}-[A-Z2-9]{4}`).FindString(h.post("/app/bridges", "name", "Cellar"))
	key, err := Pair(context.Background(), h.srv.URL, strings.ToLower(code))
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := Pair(context.Background(), h.srv.URL, code); err == nil {
		h.t.Error("a code worked twice")
	}
	return key
}

func (h *home) wait(what string, fn func() bool) {
	h.t.Helper()
	for range 400 {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatal("did not happen: ", what)
}

func (h *home) state(name, prop string) string {
	r, _ := h.a.DB.One("SELECT state FROM devices WHERE name=?", name)
	m := map[string]float64{}
	_ = json.Unmarshal([]byte(r.S("state")), &m)
	if v, ok := m[prop]; ok {
		return flow.Number(v)
	}
	return "?"
}

func (h *home) add(name string) int64 {
	h.t.Helper()
	h.wait("found "+name, func() bool { return h.a.DB.Int("SELECT COUNT(*) FROM found WHERE name=?", name) == 1 })
	h.post(fmt.Sprintf("/app/found/%d", h.a.DB.Int("SELECT id FROM found WHERE name=?", name)), "name", name)
	return h.a.DB.Int("SELECT id FROM devices WHERE name=?", name)
}

func (h *home) run(b *Bridge) (stop func() error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	once := sync.OnceValue(func() error { cancel(); return <-done })
	h.t.Cleanup(func() { _ = once() })
	return once
}

func TestThroughTheWholeHouse(t *testing.T) {
	h := newHome(t)
	mq := newBroker(t)
	mq.user = "hub"
	mq.send("homeassistant/light/lamp/config", `{"name":"Desk lamp","unique_id":"l1","state_topic":"lamp/state","command_topic":"lamp/set"}`, true)
	mq.send("homeassistant/binary_sensor/pir/config", `{"name":"Stairs motion","device_class":"motion","unique_id":"m1","state_topic":"pir/state"}`, true)
	mq.send("lamp/state", "OFF", true)
	mq.send("pir/state", "ON", true) // of unknown age

	// a plain HTTP plug
	var mu sync.Mutex
	on, calls := false, []string{}
	plug := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			calls = append(calls, r.URL.String()+" "+string(b))
			on = strings.Contains(string(b), "true")
		}
		fmt.Fprintf(w, `{"relay":{"on":%v},"meter":[{"w":%d}]}`, on, map[bool]int{true: 60}[on])
	}))
	defer plug.Close()
	cfg := Config{}
	if err := json.Unmarshal([]byte(`{"devices":[{"key":"p","name":"Heated towel rail","kind":"plug","get":"`+plug.URL+`/status","poll":2,"values":{"on":{"path":"relay.on"},"power":{"path":"meter.0.w"}},"set":{"on":{"url":"`+plug.URL+`/relay","method":"put","on":"true","off":"false","body":"{\"on\":{{value}}}"}}}]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	key := h.pair()
	b, err := New(h.srv.URL, key, cfg)
	if err != nil {
		t.Fatal(err)
	}
	b.Broker = &Broker{Address: mq.l.Addr().String(), User: "hub", Password: "x", ClientID: "t"}
	stop := h.run(b)

	lamp, pir, rail := h.add("Desk lamp"), h.add("Stairs motion"), h.add("Heated towel rail")
	// what was seen before a device was added is not lost
	h.wait("first values", func() bool {
		return h.state("Desk lamp", "on") == "0" && h.state("Stairs motion", "motion") == "1" && h.state("Heated towel rail", "on") == "0"
	})
	save := fmt.Sprintf(`{"name":"Stairs","flow":{"when":[{"do":"device","dev":%d,"prop":"motion","op":"is","val":{"n":1}}],"then":[{"do":"set","dev":%d,"prop":"on","val":{"n":1}},{"do":"set","dev":%d,"prop":"on","val":{"n":1}}]}}`, pir, lamp, rail)
	r, err := h.c.Post(h.srv.URL+"/app/flows/save", "application/json", strings.NewReader(save))
	if err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	r.Body.Close()
	h.post(fmt.Sprintf("/app/flows/%d/turn", h.a.DB.Int("SELECT id FROM flows")), "on", "1")

	mq.send("pir/state", "OFF", false)
	h.wait("motion ends", func() bool { return h.state("Stairs motion", "motion") == "0" })
	if n := h.a.DB.Int("SELECT COUNT(*) FROM runs"); n != 0 {
		t.Error("a retained message started a flow", n)
	}
	mq.send("pir/state", "ON", false)
	h.wait("the lamp gets its command", func() bool { return mq.sent("lamp/set=ON") == 1 })
	if h.state("Desk lamp", "on") != "0" {
		t.Error("a lamp counts as on before it has said so")
	}
	mq.send("lamp/state", "ON", false)
	h.wait("lamp and plug are on", func() bool {
		return h.state("Desk lamp", "on") == "1" && h.state("Heated towel rail", "on") == "1" && h.state("Heated towel rail", "power") == "60"
	})
	mu.Lock()
	if len(calls) != 1 || calls[0] != `/relay {"on":true}` {
		t.Error(calls)
	}
	mu.Unlock()
	// the change knows its reason although the lamp reported it itself
	m, _ := h.a.DB.One("SELECT * FROM moments WHERE device_id=? AND prop='on' ORDER BY id DESC LIMIT 1", lamp)
	if m.I("flow_id") == 0 || m.I("run_id") == 0 {
		t.Errorf("no reason: %v", m)
	}
	// the broker goes away and comes back
	mq.drop()
	h.wait("reconnected", func() bool { mq.mu.Lock(); defer mq.mu.Unlock(); return len(mq.clients) == 1 })
	time.Sleep(100 * time.Millisecond)
	mq.send("lamp/state", "OFF", false)
	h.wait("lamp off after the reconnect", func() bool { return h.state("Desk lamp", "on") == "0" })

	// with the bridge away nothing waits for it
	if err := stop(); err != nil {
		t.Error(err)
	}
	h.post(fmt.Sprintf("/app/devices/%d/set", lamp), "prop", "on", "value", "1")
	if h.a.DB.Int("SELECT COUNT(*) FROM commands WHERE status='queued'") != 1 {
		t.Error("no command")
	}
	if _, err := h.a.DB.Run("UPDATE commands SET until=? WHERE status='queued'", time.Now().UnixMilli()-1); err != nil {
		t.Fatal(err)
	}
	before := mq.sent("lamp/set=ON")
	b2, _ := New(h.srv.URL, key, cfg)
	b2.Broker = b.Broker
	stop = h.run(b2)
	h.wait("the command is given up", func() bool { return h.a.DB.Int("SELECT COUNT(*) FROM commands WHERE status='expired'") == 1 })
	time.Sleep(300 * time.Millisecond)
	if mq.sent("lamp/set=ON") != before {
		t.Error("an old command was carried out late")
	}
	_ = stop()

	// a removed bridge is told so and ends
	b3, _ := New(h.srv.URL, key, Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b3.Run(ctx) }()
	time.Sleep(200 * time.Millisecond)
	h.post(fmt.Sprintf("/app/bridges/%d/remove", h.a.DB.Int("SELECT id FROM bridges")))
	if err := <-done; !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

func TestWrongPassword(t *testing.T) {
	mq := newBroker(t)
	mq.user = "somebody"
	err := Broker{Address: mq.l.Addr().String(), User: "nobody", ClientID: "t"}.Dial(t.Context(), func(*Conn) error { return nil }, nil)
	if err == nil || !strings.Contains(err.Error(), "wrong user") {
		t.Error(err)
	}
}

// The same report twice, reports out of order, a late command and a clock that is wrong.
func TestReports(t *testing.T) {
	h := newHome(t)
	b, _ := New(h.srv.URL, h.pair(), Config{})
	send := func(in map[string]any) map[string]any {
		t.Helper()
		out := map[string]any{}
		if st, err := b.post(t.Context(), "/webhooks/bridge/sync", in, &out); st != 200 || err != nil {
			t.Fatal(st, err, out)
		}
		return out
	}
	send(map[string]any{"devices": []seen{{"d", "Door", "contact"}, {"x", "Odd", "spaceship"}, {strings.Repeat("k", 300), "Long", "light"}}})
	if n := h.a.DB.Int("SELECT COUNT(*) FROM found"); n != 1 {
		t.Error(n)
	}
	door := h.add("Door")
	// the clock of this bridge is a year behind
	now := time.Now().Add(-365 * 24 * time.Hour).UnixMilli()
	rep := func(id string, v float64, ago int64) report {
		return report{ID: id, Key: "d", Prop: "open", Val: v, At: now - ago}
	}
	send(map[string]any{"now": now, "reports": []report{rep("1", 0, 3000)}})
	send(map[string]any{"now": now, "reports": []report{rep("2", 1, 1000)}})
	send(map[string]any{"now": now, "reports": []report{rep("2", 1, 1000), rep("2", 1, 0)}})
	if n := h.a.DB.Int("SELECT COUNT(*) FROM moments WHERE device_id=?", door); n != 2 {
		t.Error("moments:", n)
	}
	send(map[string]any{"now": now, "reports": []report{rep("0", 0, 2000)}}) // older than what is known
	if h.state("Door", "open") != "1" {
		t.Error("an old report won")
	}
	at := h.a.DB.Int("SELECT MAX(at) FROM moments WHERE device_id=?", door)
	if d := time.Now().UnixMilli() - at; d < 0 || d > 60_000 {
		t.Error("the wrong clock of the bridge was believed", d)
	}
	send(map[string]any{"now": now, "reports": []map[string]any{{"id": "9", "key": "d", "prop": "open", "val": 7}, {"id": "10", "key": "d", "prop": "nonsense", "val": 1}, {"id": "11", "key": "other", "prop": "open", "val": 0}}})
	if h.state("Door", "open") != "1" {
		t.Error("nonsense was taken")
	}
	b.Key = "br_wrong"
	if st, _ := b.post(t.Context(), "/webhooks/bridge/sync", map[string]any{}, &map[string]any{}); st != 401 {
		t.Error(st)
	}
}
