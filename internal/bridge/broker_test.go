package bridge

import (
	"bufio"
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"testing"
)

// broker is a small MQTT broker for the tests: quality 0 and 1, retained messages, + and # in topics.
type broker struct {
	l        net.Listener
	mu       sync.Mutex
	clients  map[*Conn][]string
	retained map[string]string
	got      []string // topic=payload from clients
	user     string
}

func newBroker(t *testing.T) *broker {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &broker{l: l, clients: map[*Conn][]string{}, retained: map[string]string{}}
	t.Cleanup(func() { _ = l.Close(); b.drop() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go b.serve(&Conn{c: c})
		}
	}()
	return b
}

func (b *broker) drop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.clients {
		_ = c.c.Close()
	}
}

func matches(filter, topic string) bool {
	f, t := strings.Split(filter, "/"), strings.Split(topic, "/")
	for i, x := range f {
		if x == "#" {
			return true
		}
		if i >= len(t) || x != "+" && x != t[i] {
			return false
		}
	}
	return len(f) == len(t)
}

func (b *broker) serve(c *Conn) {
	defer func() { _ = c.c.Close(); b.mu.Lock(); delete(b.clients, c); b.mu.Unlock() }()
	r := bufio.NewReader(c.c)
	for {
		h, p, err := readPacket(r)
		if err != nil {
			return
		}
		switch h >> 4 {
		case 1:
			code := byte(0)
			if b.user != "" && !strings.Contains(string(p), b.user) {
				code = 4
			}
			_ = c.write([]byte{0x20, 2, 0, code})
			if code != 0 {
				return
			}
			b.mu.Lock()
			b.clients[c] = nil
			b.mu.Unlock()
		case 3:
			n := 2 + int(binary.BigEndian.Uint16(p))
			topic, body := string(p[2:n]), p[n:]
			b.mu.Lock()
			b.got = append(b.got, topic+"="+string(body))
			b.mu.Unlock()
			b.send(topic, string(body), false)
		case 8:
			ack := append([]byte{}, p[:2]...)
			for q := p[2:]; len(q) > 2; {
				n := int(binary.BigEndian.Uint16(q))
				f := string(q[2 : 2+n])
				q = q[3+n:]
				ack = append(ack, 0)
				b.mu.Lock()
				b.clients[c] = append(b.clients[c], f)
				for t, v := range b.retained {
					if matches(f, t) {
						_ = c.write(packet(0x31, append(text(t), v...)))
					}
				}
				b.mu.Unlock()
			}
			_ = c.write(packet(0x90, ack))
		case 12:
			_ = c.write([]byte{0xd0, 0})
		case 14:
			return
		}
	}
}

// send delivers a message to everybody who asked for it, with quality 1.
func (b *broker) send(topic, payload string, retain bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if retain {
		b.retained[topic] = payload
	}
	for c, fs := range b.clients {
		for _, f := range fs {
			if matches(f, topic) {
				_ = c.write(packet(0x32, append(append(text(topic), 0, 7), payload...)))
				break
			}
		}
	}
}

func (b *broker) sent(s string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, x := range b.got {
		if x == s {
			n++
		}
	}
	return n
}
