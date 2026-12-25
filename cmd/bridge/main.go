// Command bridge runs in the home. It connects MQTT and HTTP devices with a Switchplate server and only
// connects outwards.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/imranbru99/homey-alternative-source-code/internal/bridge"
)

func run() error {
	server := flag.String("server", os.Getenv("BRIDGE_SERVER"), "address of the server, such as https://home.example.com")
	code := flag.String("pair", "", "pairing code from the page Bridges")
	keyFile := flag.String("key", "bridge.key", "file that keeps the key of this bridge")
	mqtt := flag.String("mqtt", os.Getenv("BRIDGE_MQTT"), "MQTT broker, such as 127.0.0.1:1883 or tls://broker:8883; user and password come from BRIDGE_MQTT_USER and BRIDGE_MQTT_PASSWORD")
	prefix := flag.String("discovery", "homeassistant", "first part of the topics of discovery messages")
	config := flag.String("config", "", "JSON file with devices that do not announce themselves")
	flag.Parse()
	if *server == "" {
		flag.Usage()
		return errors.New("-server is missing")
	}
	if u, err := url.Parse(*server); err == nil && u.Scheme == "http" && u.Hostname() != "localhost" && !strings.HasPrefix(u.Hostname(), "127.") {
		slog.Warn("the connection to the server is not encrypted; use https outside your own network")
	}
	cfg := bridge.Config{}
	if *config != "" {
		b, err := os.ReadFile(*config)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("%s: %w", *config, err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *code != "" {
		key, err := bridge.Pair(ctx, *server, *code)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*keyFile, []byte(key), 0o600); err != nil {
			return err
		}
		slog.Info("paired", "key", *keyFile)
	}
	key, err := os.ReadFile(*keyFile)
	if err != nil {
		return errors.New("this bridge is not paired yet; start it once with -pair and a code from the page Bridges")
	}
	b, err := bridge.New(*server, strings.TrimSpace(string(key)), cfg)
	if err != nil {
		return err
	}
	b.Prefix = strings.Trim(*prefix, "/")
	if *mqtt != "" {
		addr, secure := strings.CutPrefix(*mqtt, "tls://")
		addr = strings.TrimPrefix(addr, "tcp://")
		if !strings.Contains(addr, ":") {
			addr += ":1883"
		}
		b.Broker = &bridge.Broker{Address: addr, TLS: secure, User: os.Getenv("BRIDGE_MQTT_USER"), Password: os.Getenv("BRIDGE_MQTT_PASSWORD"), ClientID: "switchplate-" + strings.TrimPrefix(string(key), "br_")[:8]}
	}
	slog.Info("bridge started", "server", *server)
	return b.Run(ctx)
}

func main() {
	if err := run(); err != nil {
		slog.Error("bridge", "err", err)
		os.Exit(1)
	}
}
