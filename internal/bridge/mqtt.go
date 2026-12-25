// Package bridge connects devices in the home, over MQTT or plain HTTP, with a Switchplate server.
package bridge

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// Broker says how to reach an MQTT 3.1.1 broker.
type Broker struct {
	Address, User, Password, ClientID string
	TLS                               bool
}

// Conn is a connection to a broker.
type Conn struct {
	c  net.Conn
	mu sync.Mutex
	id uint16
}

func text(s string) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(s)))
	return append(b, s...)
}

func packet(head byte, body []byte) []byte {
	out, n := []byte{head}, len(body)
	for {
		b := byte(n % 128)
		if n /= 128; n > 0 {
			b |= 128
		}
		if out = append(out, b); n == 0 {
			break
		}
	}
	return append(out, body...)
}

const mostPacket = 1 << 20

func readPacket(r *bufio.Reader) (byte, []byte, error) {
	head, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, shift := 0, 0
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		if n |= int(b&127) << shift; b&128 == 0 {
			break
		}
		if shift += 7; shift > 21 {
			return 0, nil, errors.New("the broker sent a damaged length")
		}
	}
	if n > mostPacket {
		return 0, nil, errors.New("the broker sent a message over 1 MB")
	}
	body := make([]byte, n)
	_, err = io.ReadFull(r, body)
	return head, body, err
}

func (c *Conn) write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.c.Write(b)
	return err
}

// Publish sends a message with quality 0. It is never repeated.
func (c *Conn) Publish(topic, payload string) error {
	if topic == "" || strings.ContainsAny(topic, "+#\x00") || len(topic) > 60000 {
		return errors.New("this topic cannot be written to")
	}
	return c.write(packet(0x30, append(text(topic), payload...)))
}

// Subscribe asks for topics.
func (c *Conn) Subscribe(topics ...string) error {
	if len(topics) == 0 {
		return nil
	}
	c.mu.Lock()
	c.id++
	if c.id == 0 {
		c.id = 1
	}
	b := binary.BigEndian.AppendUint16(nil, c.id)
	c.mu.Unlock()
	for _, t := range topics {
		b = append(append(b, text(t)...), 0)
	}
	return c.write(packet(0x82, b))
}

// Close ends the connection.
func (c *Conn) Close() error { _ = c.write([]byte{0xe0, 0}); return c.c.Close() }

// Dial connects and delivers messages to fn until ctx ends or the connection breaks. up is called once connected.
func (b Broker) Dial(ctx context.Context, up func(*Conn) error, fn func(topic, payload string, retained bool)) error {
	d := &net.Dialer{Timeout: 10 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", b.Address)
	if err != nil {
		return err
	}
	if b.TLS {
		host, _, _ := net.SplitHostPort(b.Address)
		t := tls.Client(nc, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := t.HandshakeContext(ctx); err != nil {
			_ = nc.Close()
			return err
		}
		nc = t
	}
	c := &Conn{c: nc}
	defer nc.Close()
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stop()
	flags := byte(2)
	body := append(text("MQTT"), 4)
	tail := text(b.ClientID)
	if b.User != "" {
		flags |= 0x80
		tail = append(tail, text(b.User)...)
		if b.Password != "" {
			flags |= 0x40
			tail = append(tail, text(b.Password)...)
		}
	}
	const alive = 30
	body = append(append(body, flags, 0, alive), tail...)
	if err := c.write(packet(0x10, body)); err != nil {
		return err
	}
	r := bufio.NewReader(nc)
	_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))
	h, p, err := readPacket(r)
	if err != nil {
		return err
	}
	if h>>4 != 2 || len(p) != 2 {
		return errors.New("this is not an MQTT broker")
	}
	if p[1] != 0 {
		return fmt.Errorf("the broker refused the connection: %s", map[byte]string{1: "it does not speak MQTT 3.1.1", 2: "client name refused", 3: "not available", 4: "wrong user or password", 5: "not allowed"}[p[1]])
	}
	if err := up(c); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(alive * time.Second / 2)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if c.write([]byte{0xc0, 0}) != nil {
					return
				}
			}
		}
	}()
	for {
		_ = nc.SetReadDeadline(time.Now().Add(2 * alive * time.Second))
		h, p, err := readPacket(r)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch h >> 4 {
		case 3:
			if len(p) < 2 {
				return errors.New("the broker sent a damaged message")
			}
			n := 2 + int(binary.BigEndian.Uint16(p))
			q := h >> 1 & 3
			if len(p) < n || q > 0 && len(p) < n+2 || q == 3 {
				return errors.New("the broker sent a damaged message")
			}
			topic, rest := string(p[2:n]), p[n:]
			if q > 0 {
				id := rest[:2]
				rest = rest[2:]
				kind := byte(0x40)
				if q == 2 {
					kind = 0x50
				}
				if err := c.write(packet(kind, id)); err != nil {
					return err
				}
			}
			fn(topic, string(rest), h&1 == 1)
		case 6: // the second half of quality 2
			if len(p) >= 2 {
				_ = c.write(packet(0x70, p[:2]))
			}
		case 9:
			for _, x := range p[min(2, len(p)):] {
				if x == 0x80 {
					return errors.New("the broker refused a topic")
				}
			}
		}
	}
}
