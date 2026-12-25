package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
)

// Version of the bridge.
const Version = "1.0"

// Config is the file with devices that do not announce themselves.
type Config struct {
	Devices []Thing `json:"devices"`
}

type report struct {
	ID   string  `json:"id"`
	Key  string  `json:"key"`
	Prop string  `json:"prop"`
	Val  float64 `json:"val"`
	At   int64   `json:"at"`
	Old  bool    `json:"old,omitempty"`
}

type result struct {
	ID    int64  `json:"id"`
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type command struct {
	ID    int64   `json:"id"`
	Key   string  `json:"key"`
	Prop  string  `json:"prop"`
	Val   float64 `json:"val"`
	Lives int64   `json:"lives"`
}

type seen struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Bridge carries reports to the server and commands to the devices.
type Bridge struct {
	Server, Key, Prefix string
	Broker              *Broker
	Log                 *slog.Logger

	mu      sync.Mutex
	things  map[string]*Thing
	parts   map[string]Part // discovery messages
	fixed   []Thing
	mqtt    *Conn
	wait    []report
	results []result
	last    map[string]float64
	tell    bool // the list of devices has changed
	boot    string
	n       int64
	known   map[string]bool // devices that the home has taken in
	ring    chan struct{}
	polls   map[string]chan struct{}
	client  *http.Client
	local   *http.Client
}

// ErrUnknown says that the server no longer knows this bridge.
var ErrUnknown = errors.New("the server does not know this bridge any more; pair it again")

const mostWaiting = 5000

// New prepares a bridge.
func New(server, key string, cfg Config) (*Bridge, error) {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("the server address must look like https://home.example.com")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	// neither the key nor a command may travel to another address
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	x := &Bridge{Server: strings.TrimRight(server, "/"), Key: key, Prefix: "homeassistant", Log: slog.Default(), things: map[string]*Thing{}, parts: map[string]Part{}, last: map[string]float64{}, boot: hex.EncodeToString(b), ring: make(chan struct{}, 1), polls: map[string]chan struct{}{}, tell: true,
		client: &http.Client{Timeout: 45 * time.Second, CheckRedirect: stay}, local: &http.Client{Timeout: 5 * time.Second, CheckRedirect: stay}}
	for _, t := range cfg.Devices {
		if err := t.Check(); err != nil {
			return nil, err
		}
		t.Key = "own:" + t.Key
		if slices.ContainsFunc(x.fixed, func(o Thing) bool { return o.Key == t.Key }) {
			return nil, fmt.Errorf("the key %q is used twice", strings.TrimPrefix(t.Key, "own:"))
		}
		x.fixed = append(x.fixed, t)
	}
	x.rebuild()
	return x, nil
}

// Pair exchanges a pairing code for a key.
func Pair(ctx context.Context, server, code string) (string, error) {
	b, err := New(server, "", Config{})
	if err != nil {
		return "", err
	}
	out := struct {
		Key, Error string
	}{}
	st, err := b.post(ctx, "/webhooks/bridge/pair", map[string]string{"code": code}, &out)
	if err != nil {
		return "", err
	}
	if st != 200 || out.Key == "" {
		return "", fmt.Errorf("pairing failed: %s", orElse(out.Error, fmt.Sprintf("status %d", st)))
	}
	return out.Key, nil
}

func orElse(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func (b *Bridge) post(ctx context.Context, path string, in, out any) (int, error) {
	j, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", b.Server+path, bytes.NewReader(j))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	if b.Key != "" {
		r.Header.Set("Authorization", "Bearer "+b.Key)
	}
	a, err := b.client.Do(r)
	if err != nil {
		return 0, err
	}
	defer a.Body.Close()
	body, err := io.ReadAll(io.LimitReader(a.Body, 1<<20))
	if err != nil {
		return a.StatusCode, err
	}
	if json.Unmarshal(body, out) != nil && a.StatusCode == 200 {
		return a.StatusCode, errors.New("the server gave an answer that is not from Switchplate")
	}
	return a.StatusCode, nil
}

// rebuild puts the devices together from the file and the discovery messages. Call it with the lock held.
func (b *Bridge) rebuild() {
	b.things = map[string]*Thing{}
	for _, t := range b.fixed {
		c := t
		b.things[t.Key] = &c
	}
	for _, id := range slices.Sorted(maps.Keys(b.parts)) {
		p := b.parts[id]
		t := b.things[p.Thing.Key]
		if t == nil {
			c := p.Thing
			c.Values, c.Set = maps.Clone(c.Values), maps.Clone(c.Set)
			b.things[c.Key] = &c
			continue
		}
		if t.Kind == p.Thing.Kind {
			maps.Copy(t.Values, p.Thing.Values)
			maps.Copy(t.Set, p.Thing.Set)
		}
	}
	b.tell = true
}

func (b *Bridge) topics() []string {
	out := []string{}
	for _, t := range b.things {
		if t.Get != "" {
			continue
		}
		for _, s := range t.Values {
			if !slices.Contains(out, s.Topic) {
				out = append(out, s.Topic)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (b *Bridge) wake() {
	select {
	case b.ring <- struct{}{}:
	default:
	}
}

// add queues a report. Call it with the lock held.
func (b *Bridge) add(key, prop string, v float64, old bool) {
	k := key + "\x00" + prop
	moment := false
	if t := b.things[key]; t != nil {
		moment = flow.KindOf(t.Kind).Prop(prop).Type == "moment"
	}
	if was, ok := b.last[k]; ok && was == v && !moment && old {
		return
	}
	b.last[k] = v
	b.n++
	if len(b.wait) >= mostWaiting {
		b.wait = b.wait[1:]
	}
	b.wait = append(b.wait, report{fmt.Sprintf("%s-%d", b.boot, b.n), key, prop, v, time.Now().UnixMilli(), old})
	b.wake()
}

// message takes one MQTT message.
func (b *Bridge) message(topic, payload string, retained bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := Discover(b.Prefix, topic, payload); ok {
		_, had := b.parts[p.ID]
		switch {
		case p.Why != "":
			b.Log.Info("left out", "device", p.ID, "why", p.Why)
			if !had {
				return
			}
			delete(b.parts, p.ID)
		case p.Thing.Key == "":
			if !had {
				return
			}
			delete(b.parts, p.ID)
		case !had && len(b.parts) >= 1000:
			return
		default:
			b.parts[p.ID] = p
		}
		before := b.topics()
		b.rebuild()
		more := []string{}
		for _, t := range b.topics() {
			if !slices.Contains(before, t) {
				more = append(more, t)
			}
		}
		if b.mqtt != nil && len(more) > 0 {
			if err := b.mqtt.Subscribe(more...); err != nil {
				b.Log.Warn("mqtt", "err", err)
			}
		}
		b.wake()
		return
	}
	for key, t := range b.things {
		for prop, s := range t.Values {
			if s.Topic != topic || t.Get != "" {
				continue
			}
			p := flow.KindOf(t.Kind).Prop(prop)
			if retained && p.Type == "moment" {
				continue // a button that was pressed some day
			}
			if v, ok := s.Read(p, payload); ok {
				// nobody knows how old a retained message is, so it may set a value but start nothing
				b.add(key, prop, v, retained)
			}
		}
	}
}

// poll asks an HTTP device for its values.
func (b *Bridge) poll(ctx context.Context, t Thing, first bool) error {
	r, err := http.NewRequestWithContext(ctx, "GET", t.Get, nil)
	if err != nil {
		return errors.New("the address is not valid")
	}
	a, err := b.local.Do(r)
	if err != nil {
		return errors.New("the device does not answer")
	}
	defer a.Body.Close()
	body, err := io.ReadAll(io.LimitReader(a.Body, 256<<10))
	if err != nil || a.StatusCode != 200 {
		return fmt.Errorf("the device answered with status %d", a.StatusCode)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for prop, s := range t.Values {
		p := flow.KindOf(t.Kind).Prop(prop)
		if v, ok := s.Read(p, string(body)); ok && p.Type != "moment" {
			if was, had := b.last[t.Key+"\x00"+prop]; !had || was != v {
				b.add(t.Key, prop, v, first || !had)
			}
		}
	}
	return nil
}

// carry does what a command asks for, while it is still worth doing.
func (b *Bridge) carry(ctx context.Context, c command, until time.Time) error {
	b.mu.Lock()
	t := b.things[c.Key]
	conn := b.mqtt
	var x Target
	ok := false
	if t != nil {
		x, ok = t.Set[c.Prop]
	}
	b.mu.Unlock()
	if t == nil {
		return errors.New("this device is not there any more")
	}
	if !ok {
		return errors.New("this device takes no commands")
	}
	if !time.Now().Before(until) {
		return errors.New("the command came too late")
	}
	text := x.Write(flow.KindOf(t.Kind).Prop(c.Prop), c.Val)
	if x.Topic != "" {
		if conn == nil {
			return errors.New("the MQTT broker is not connected")
		}
		if conn.Publish(x.Topic, text) != nil {
			return errors.New("the MQTT broker is not connected")
		}
		return nil
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	plain := x
	plain.Body = ""
	value := plain.Write(flow.KindOf(t.Kind).Prop(c.Prop), c.Val)
	var body io.Reader
	method := orElse(strings.ToUpper(x.Method), "POST")
	if x.Body != "" {
		body = strings.NewReader(text)
	}
	r, err := http.NewRequestWithContext(ctx, method, strings.ReplaceAll(x.URL, "{{value}}", url.QueryEscape(value)), body)
	if err != nil {
		return errors.New("the address is not valid")
	}
	if x.Body != "" {
		r.Header.Set("Content-Type", orElse(x.Type, "application/json"))
	}
	a, err := b.local.Do(r)
	if err != nil {
		return errors.New("the device does not answer")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(a.Body, 64<<10))
	_ = a.Body.Close()
	if a.StatusCode >= 300 {
		return fmt.Errorf("the device answered with status %d", a.StatusCode)
	}
	b.mu.Lock()
	if p := b.polls[t.Key]; p != nil {
		select {
		case p <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
	return nil
}

// sync talks to the server once.
func (b *Bridge) sync(ctx context.Context, wait int) error {
	b.mu.Lock()
	reps := slices.Clone(b.wait[:min(500, len(b.wait))])
	res := slices.Clone(b.results)
	devs := []seen{}
	tell := b.tell && wait == 0
	if tell {
		b.tell = false
		for _, k := range slices.Sorted(maps.Keys(b.things)) {
			t := b.things[k]
			if len(devs) < 500 {
				devs = append(devs, seen{t.Key, orElse(t.Name, t.Key), t.Kind})
			}
		}
	}
	if wait > 0 { // the waiting line carries nothing, so nothing goes out twice
		reps, res = nil, nil
	}
	b.mu.Unlock()
	out := struct {
		Commands []command `json:"commands"`
		Known    []string  `json:"known"`
		Error    string    `json:"error"`
	}{}
	got := time.Now()
	st, err := b.post(ctx, "/webhooks/bridge/sync", map[string]any{"now": time.Now().UnixMilli(), "version": Version, "devices": devs, "reports": reps, "results": res, "wait": wait}, &out)
	if err == nil && st == 401 {
		return ErrUnknown
	}
	if err == nil && st != 200 {
		err = fmt.Errorf("the server answered with status %d: %s", st, out.Error)
	}
	if err != nil {
		b.mu.Lock()
		b.tell = b.tell || tell
		b.mu.Unlock()
		return err
	}
	b.mu.Lock()
	sent := map[string]bool{}
	for _, r := range reps {
		sent[r.ID] = true
	}
	b.wait = slices.DeleteFunc(b.wait, func(r report) bool { return sent[r.ID] })
	done := map[int64]bool{}
	for _, r := range res {
		done[r.ID] = true
	}
	b.results = slices.DeleteFunc(b.results, func(r result) bool { return done[r.ID] })
	// a device that somebody has just added gets the values that were seen before that
	known := map[string]bool{}
	for _, k := range out.Known {
		if known[k] = true; b.known[k] || b.things[k] == nil {
			continue
		}
		for prop := range b.things[k].Values {
			if v, ok := b.last[k+"\x00"+prop]; ok && flow.KindOf(b.things[k].Kind).Prop(prop).Type != "moment" {
				delete(b.last, k+"\x00"+prop)
				b.add(k, prop, v, true)
			}
		}
	}
	b.known = known
	more := len(b.wait)+len(b.results) > 0
	b.mu.Unlock()
	if more {
		b.wake()
	}
	// a long wait makes the age of an answer uncertain only by the time it travelled
	if wait > 0 {
		got = time.Now()
	}
	for _, c := range out.Commands {
		until := got.Add(time.Duration(c.Lives) * time.Millisecond)
		go func() {
			err := b.carry(ctx, c, until)
			r := result{ID: c.ID, Ok: err == nil}
			if err != nil {
				r.Error = err.Error()
			}
			b.Log.Info("command", "device", c.Key, "value", c.Prop, "to", c.Val, "ok", err == nil)
			b.mu.Lock()
			b.results = append(b.results, r)
			b.mu.Unlock()
			b.wake()
		}()
	}
	return nil
}

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Run works until ctx ends or the server no longer knows the bridge.
func (b *Bridge) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	line := func(name string, step func() error) {
		wg.Go(func() {
			back := time.Second
			for ctx.Err() == nil {
				err := step()
				if errors.Is(err, ErrUnknown) {
					cancel(err)
					return
				}
				if err != nil && ctx.Err() == nil {
					b.Log.Warn(name, "err", err, "again_in", back.String())
					if !pause(ctx, back) {
						return
					}
					back = min(back*2, time.Minute)
					continue
				}
				back = time.Second
			}
		})
	}
	line("server", func() error { return b.sync(ctx, 20) })
	line("reports", func() error {
		select {
		case <-ctx.Done():
			return nil
		case <-b.ring:
		case <-time.After(30 * time.Second):
		}
		pause(ctx, 40*time.Millisecond) // values that belong together travel together
		err := b.sync(ctx, 0)
		if err != nil {
			b.wake()
		}
		return err
	})
	if b.Broker != nil {
		line("mqtt", func() error {
			err := b.Broker.Dial(ctx, func(c *Conn) error {
				b.mu.Lock()
				defer b.mu.Unlock()
				b.mqtt = c
				b.Log.Info("mqtt connected", "broker", b.Broker.Address)
				return c.Subscribe(append([]string{b.Prefix + "/+/+/config", b.Prefix + "/+/+/+/config"}, b.topics()...)...)
			}, b.message)
			b.mu.Lock()
			b.mqtt = nil
			b.mu.Unlock()
			return err
		})
	}
	for _, t := range b.fixed {
		if t.Get == "" {
			continue
		}
		ring := make(chan struct{}, 1)
		b.mu.Lock()
		b.polls[t.Key] = ring
		b.mu.Unlock()
		wg.Go(func() {
			first, bad := true, false
			for ctx.Err() == nil {
				err := b.poll(ctx, t, first)
				if first = first && err != nil; err != nil && !bad && ctx.Err() == nil {
					b.Log.Warn("http", "device", t.Key, "err", err)
				}
				bad = err != nil
				select {
				case <-ctx.Done():
				case <-ring:
				case <-time.After(time.Duration(max(2, min(3600, orInt(t.Poll, 15)))) * time.Second):
				}
			}
		})
	}
	b.wake()
	<-ctx.Done()
	wg.Wait()
	if err := context.Cause(ctx); errors.Is(err, ErrUnknown) {
		return err
	}
	return nil
}

func orInt(a, b int) int {
	if a == 0 {
		return b
	}
	return a
}
