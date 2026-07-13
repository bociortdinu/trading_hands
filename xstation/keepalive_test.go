package xstation

import (
	"testing"
	"time"
)

func newTestClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	cfg.URL = DemoURL
	cfg.AccountNumber = "12345"
	cfg.TGT = "TGT-test"
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestKeepAliveIntervalDefaults(t *testing.T) {
	c := newTestClient(t, Config{})
	if c.cfg.KeepAliveInterval != 15*time.Second {
		t.Fatalf("keepalive default: want 15s, got %v", c.cfg.KeepAliveInterval)
	}
	if c.cfg.RequestTimeout != 15*time.Second {
		t.Fatalf("request timeout default: want 15s, got %v", c.cfg.RequestTimeout)
	}
}

func TestKeepAliveIntervalRespectsExplicit(t *testing.T) {
	c := newTestClient(t, Config{KeepAliveInterval: 5 * time.Second})
	if c.cfg.KeepAliveInterval != 5*time.Second {
		t.Fatalf("keepalive: want 5s, got %v", c.cfg.KeepAliveInterval)
	}
}

func TestReconnectNoOpWhenAlive(t *testing.T) {
	c := newTestClient(t, Config{})
	c.alive.Store(true)
	c.reconnect() // alive -> must return immediately without dialing
	if !c.alive.Load() {
		t.Fatal("reconnect must not disturb a live session")
	}
}

func TestAliveReflectsSessionState(t *testing.T) {
	c := newTestClient(t, Config{})
	if c.Alive() {
		t.Fatal("must not be alive before connect")
	}
	c.alive.Store(true)
	if !c.Alive() {
		t.Fatal("Alive() must report the live session")
	}
	c.Close()
	if c.Alive() {
		t.Fatal("must not be alive after Close")
	}
}

func TestCloseMarksClosedAndReconnectIsNoOp(t *testing.T) {
	c := newTestClient(t, Config{})
	c.Close()
	if !c.closed.Load() {
		t.Fatal("Close must set closed")
	}
	if c.alive.Load() {
		t.Fatal("Close must mark the session not alive")
	}
	c.reconnect()                     // closed -> no-op, must not block or panic
	if err := c.Close(); err != nil { // idempotent
		t.Fatalf("second Close returned error: %v", err)
	}
}
