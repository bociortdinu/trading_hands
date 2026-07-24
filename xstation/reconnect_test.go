package xstation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// mockCoreAPI is a stand-in CoreAPI WebSocket server: enough of the handshake (register +
// login) and of the heartbeat (balance) for a client to establish a session, plus the ability
// to DROP the live connection so a session death can be simulated deterministically.
//
// It exists because reconnect could previously only be argued for, not shown: the real tests
// covered the no-op paths (already-alive / closed) and never proved the client actually
// re-establishes a session it lost.
type mockCoreAPI struct {
	server    *httptest.Server
	accountNo string

	conns atomic.Int64 // how many WebSocket connections were established in total

	mu      sync.Mutex
	current *websocket.Conn // the live server-side socket (nil once dropped)

	loginsMu sync.Mutex
	logins   int // successful logins served (a reconnect must log in again)
}

func newMockCoreAPI(t *testing.T, accountNo string) *mockCoreAPI {
	t.Helper()
	m := &mockCoreAPI{accountNo: accountNo}
	upgrader := websocket.Upgrader{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		m.conns.Add(1)
		m.mu.Lock()
		m.current = conn
		m.mu.Unlock()
		m.serve(conn)
	}))
	t.Cleanup(m.server.Close)
	return m
}

// serve answers requests until the socket dies. Responses are keyed by reqId, exactly like the
// real CoreAPI, so the client's pending-call plumbing is exercised for real.
func (m *mockCoreAPI) serve(conn *websocket.Conn) {
	defer conn.Close()
	for {
		var req struct {
			ReqID   string           `json:"reqId"`
			Command []map[string]any `json:"command"`
		}
		if err := conn.ReadJSON(&req); err != nil {
			return
		}
		var core map[string]any
		if len(req.Command) > 0 {
			core = asMap(req.Command[0]["CoreAPI"])
		}
		reply := map[string]any{"reqId": req.ReqID, "response": []any{map[string]any{}}}
		switch {
		case core["registerClientInfo"] != nil:
			// nothing to assert: any non-error reply completes registration
		case core["logonWithServiceTicket"] != nil:
			m.loginsMu.Lock()
			m.logins++
			m.loginsMu.Unlock()
			reply["response"] = []any{map[string]any{"xloginresult": map[string]any{
				"accountList": []any{map[string]any{
					"wtAccountId": map[string]any{"accountNo": m.accountNo},
					"currency":    "EUR",
				}},
			}}}
		case core["getAndSubscribeElement"] != nil:
			reply["response"] = []any{map[string]any{"element": map[string]any{
				"elements": []any{map[string]any{"value": map[string]any{
					"xtotalbalance": map[string]any{
						"balance": 1000.0, "equity": 1000.0, "freeMargin": 900.0,
					},
				}}},
			}}}
		}
		if err := conn.WriteJSON(reply); err != nil {
			return
		}
	}
}

// dropCurrent kills the live session the way a real drop does: the socket dies with the client
// none the wiser until its next heartbeat.
func (m *mockCoreAPI) dropCurrent() {
	m.mu.Lock()
	conn := m.current
	m.current = nil
	m.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (m *mockCoreAPI) loginCount() int {
	m.loginsMu.Lock()
	defer m.loginsMu.Unlock()
	return m.logins
}

// mockedClient builds a real Client (the endpoint allowlist in NewClient still applies — cfg.URL
// stays the demo URL) and only swaps the package-private dial/ticket seams so the session is
// established against the mock instead of the internet.
func mockedClient(t *testing.T, m *mockCoreAPI, keepAlive time.Duration) *Client {
	t.Helper()
	// Short RequestTimeout: a heartbeat sent into a dead socket waits for a reply that will
	// never come, so this timeout — not the keepalive interval — bounds how fast a drop is
	// noticed. The mock answers instantly, so 300ms is ample for the happy path.
	c := newTestClient(t, Config{KeepAliveInterval: keepAlive, RequestTimeout: 300 * time.Millisecond})
	c.cfg.AccountNumber = m.accountNo
	wsURL := "ws" + strings.TrimPrefix(m.server.URL, "http")
	c.ticketFn = func(context.Context, string) (string, error) { return "ST-mock", nil }
	c.dialFn = func(ctx context.Context, _ string) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	}
	return c
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, what)
}

func TestConnectEstablishesALiveSession(t *testing.T) {
	m := newMockCoreAPI(t, "12345678")
	c := mockedClient(t, m, time.Hour) // no heartbeat interference
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()

	if !c.Alive() {
		t.Fatal("session must be alive after a successful connect")
	}
	if got := c.Account(); got.Number != "12345678" || got.Currency != "EUR" {
		t.Fatalf("account from login: got %+v", got)
	}
	if n := m.conns.Load(); n != 1 {
		t.Fatalf("connections: want 1, got %d", n)
	}
}

// The test the reviewer asked for: prove the client RECOVERS a dropped session, rather than
// only proving the no-op paths.
func TestReconnectAfterDropReestablishesOnANewConnection(t *testing.T) {
	m := newMockCoreAPI(t, "12345678")
	c := mockedClient(t, m, 40*time.Millisecond) // heartbeat fast enough to notice quickly
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()
	waitFor(t, 2*time.Second, "initial session alive", c.Alive)
	first := c.currentConn()

	m.dropCurrent() // the session dies underneath the client

	waitFor(t, 2*time.Second, "session marked dead after the drop", func() bool { return !c.Alive() })
	// The keepalive loop must notice the failed heartbeat and re-establish.
	waitFor(t, 5*time.Second, "session recovered by reconnect", c.Alive)

	if c.currentConn() == first {
		t.Fatal("reconnect must swap in a NEW connection, not reuse the dead one")
	}
	if n := m.conns.Load(); n < 2 {
		t.Fatalf("reconnect must dial again: connections = %d, want >= 2", n)
	}
	if n := m.loginCount(); n < 2 {
		t.Fatalf("reconnect must log in again: logins = %d, want >= 2", n)
	}
	// And the recovered session must actually work.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.GetBalance(ctx); err != nil {
		t.Fatalf("GetBalance on the recovered session: %v", err)
	}
}

// parseLogin REWRITES c.account on every reconnect while callers read it. Run with -race.
//
// This test only has teeth if reconnects (i.e. the concurrent WRITES) actually complete while
// the readers run, so it WAITS for each re-login instead of sleeping a fixed amount — a fixed
// sleep let the window close with just the initial login and the race went undetected.
func TestAccountIsRaceFreeAcrossReconnect(t *testing.T) {
	m := newMockCoreAPI(t, "12345678")
	c := mockedClient(t, m, 20*time.Millisecond)
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()
	waitFor(t, 2*time.Second, "initial session alive", c.Alive)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { // hammer the reader while reconnects rewrite it
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = c.Account()
				}
			}
		}()
	}
	for i := 0; i < 3; i++ {
		want := m.loginCount() + 1
		m.dropCurrent()
		waitFor(t, 5*time.Second, "reconnect to re-login (the concurrent write)",
			func() bool { return m.loginCount() >= want })
	}
	close(stop)
	wg.Wait()

	if n := m.loginCount(); n < 4 { // 1 initial + 3 reconnects
		t.Fatalf("test lacked teeth: only %d logins, so no concurrent write was exercised", n)
	}
}

// Close() while a dial is ALREADY IN FLIGHT. establish checks `closed` before ticketFn/dialFn,
// but those are slow network calls — by the time the socket comes back that check is stale, and
// the connection would be installed AFTER shutdown, leaving a live socket and its readLoop
// running forever. The re-check happens under connMu, the same lock Close takes.
func TestCloseDuringAnInFlightDialLeavesNoConnectionBehind(t *testing.T) {
	m := newMockCoreAPI(t, "12345678")
	c := mockedClient(t, m, time.Hour)

	dialing := make(chan struct{})
	release := make(chan struct{})
	realDial := c.dialFn
	c.dialFn = func(ctx context.Context, u string) (*websocket.Conn, *http.Response, error) {
		close(dialing)
		<-release // hold the dial open so Close() lands in the middle of it
		return realDial(ctx, u)
	}

	done := make(chan error, 1)
	go func() { done <- c.establish(context.Background()) }()

	<-dialing
	c.Close()      // shutdown arrives while the dial is still outstanding
	close(release) // now let the dial complete

	if err := <-done; err == nil {
		t.Fatal("establish must fail once the client has been closed mid-dial")
	}
	if conn := c.currentConn(); conn != nil {
		t.Fatal("a connection was installed AFTER Close: shutdown leaked a live socket")
	}
	if c.Alive() {
		t.Fatal("a closed client must not be alive")
	}
}

func TestCloseStopsReconnecting(t *testing.T) {
	m := newMockCoreAPI(t, "12345678")
	c := mockedClient(t, m, 20*time.Millisecond)
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	waitFor(t, 2*time.Second, "initial session alive", c.Alive)

	c.Close()
	m.dropCurrent()
	before := m.conns.Load()
	time.Sleep(150 * time.Millisecond) // several heartbeat intervals

	if c.Alive() {
		t.Fatal("a closed client must never come back alive")
	}
	if after := m.conns.Load(); after != before {
		t.Fatalf("a closed client must not redial: connections went %d -> %d", before, after)
	}
}
