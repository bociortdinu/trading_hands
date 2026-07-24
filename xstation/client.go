package xstation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const casBaseURL = "https://xstation.xtb.com/signon/"

type response struct {
	ReqID    string           `json:"reqId"`
	Response []map[string]any `json:"response"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type pendingCall struct {
	result chan callResult
}

type callResult struct {
	response response
	err      error
}

type Client struct {
	cfg Config

	connMu      sync.RWMutex // guards conn (swapped on reconnect)
	conn        *websocket.Conn
	writeMu     sync.Mutex
	tradeMu     sync.Mutex
	pendingMu   sync.Mutex
	pending     map[string]pendingCall
	sequence    atomic.Uint64
	done        chan struct{}
	closeOnce   sync.Once
	closed      atomic.Bool // permanent shutdown requested (Close)
	alive       atomic.Bool // is the current CoreAPI session usable
	reconnectMu sync.Mutex  // serializes reconnect attempts

	// Seams for tests ONLY (package-private, set by NewClient to the real implementations).
	// They exist so reconnect can be exercised against a mock CoreAPI server; the endpoint
	// allowlist in NewClient still applies to every real caller and is NOT weakened.
	dialFn   func(ctx context.Context, urlStr string) (*websocket.Conn, *http.Response, error)
	ticketFn func(ctx context.Context, tgt string) (string, error)

	accountMu sync.RWMutex // guards account: parseLogin REWRITES it on every reconnect
	account   Account

	instrumentsMu sync.RWMutex
	instruments   map[string]Instrument
}

func NewClient(cfg Config) (*Client, error) {
	if cfg.URL == "" {
		cfg.URL = DemoURL
	}
	parsed, err := url.Parse(cfg.URL)
	if err != nil || parsed.Scheme != "wss" || parsed.Hostname() != "api5demoa.x-station.eu" || parsed.Path != "/v1/xstation" {
		return nil, errors.New("only the allowlisted xStation demo WebSocket endpoint is supported")
	}
	if _, err := strconv.ParseUint(cfg.AccountNumber, 10, 64); err != nil {
		return nil, errors.New("account number must be numeric")
	}
	if !strings.HasPrefix(cfg.TGT, "TGT-") {
		return nil, errors.New("a browser-issued XTB_TGT is required")
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 15 * time.Second
	}
	if cfg.KeepAliveInterval <= 0 {
		cfg.KeepAliveInterval = 15 * time.Second
	}
	c := &Client{
		cfg:         cfg,
		pending:     make(map[string]pendingCall),
		done:        make(chan struct{}),
		instruments: make(map[string]Instrument),
	}
	c.ticketFn = getServiceTicket
	c.dialFn = func(ctx context.Context, urlStr string) (*websocket.Conn, *http.Response, error) {
		dialer := websocket.Dialer{HandshakeTimeout: cfg.RequestTimeout}
		return dialer.DialContext(ctx, urlStr, nil)
	}
	return c, nil
}

func (c *Client) Connect(ctx context.Context) error {
	if err := c.establish(ctx); err != nil {
		return err
	}
	go c.keepaliveLoop()
	return nil
}

// establish (re)opens the CoreAPI WebSocket and logs in. Reused by Connect and by the
// keepalive loop's reconnect. Any existing connection is dropped first; on success the
// session is marked alive. On failure the caller decides whether to retry.
func (c *Client) establish(ctx context.Context) error {
	if c.closed.Load() {
		return errors.New("xStation client is closed")
	}
	ticket, err := c.ticketFn(ctx, c.cfg.TGT)
	if err != nil {
		return err
	}
	// Drop any existing connection; its readLoop observes the closure and exits.
	c.connMu.Lock()
	if c.conn != nil {
		c.conn.Close()
	}
	c.connMu.Unlock()

	conn, resp, err := c.dialFn(ctx, c.cfg.URL)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			return fmt.Errorf("xStation WebSocket handshake: HTTP %d", resp.StatusCode)
		}
		return errors.New("xStation WebSocket connection failed")
	}
	// Close() can land while we are dialling (ticketFn + dialFn are slow network calls, and the
	// `closed` check at the top of establish is long stale by now). Re-check UNDER connMu, the
	// same lock Close takes to tear the socket down, so the two orderings are both safe:
	//   - we win the lock  -> we install conn, then Close sees it and closes it;
	//   - Close wins       -> closed is already true, so we close this conn ourselves and never
	//                         install it.
	// Without this a shutdown could leave a live socket (and its readLoop) behind forever.
	c.connMu.Lock()
	if c.closed.Load() {
		c.connMu.Unlock()
		conn.Close()
		return errors.New("xStation client is closed")
	}
	c.conn = conn
	c.connMu.Unlock()
	go c.readLoop(conn)

	if _, err := c.send(ctx, "register", map[string]any{
		"registerClientInfo": map[string]any{"clientInfo": map[string]any{
			"appName": "xStation5", "appVersion": "2.94.1", "appBuildNumber": "0",
			"device": "Linux x86_64", "osVersion": "", "comment": "Go",
			"apiVersion": "2.73.0", "osType": 0, "deviceType": 1,
		}},
	}, false); err != nil {
		return fmt.Errorf("register client: %w", err)
	}

	login, err := c.send(ctx, "login", map[string]any{
		"logonWithServiceTicket": map[string]string{"serviceTicket": ticket},
	}, false)
	if err != nil {
		return fmt.Errorf("login with service ticket: %w", err)
	}
	if err := c.parseLogin(login); err != nil {
		return err
	}
	c.alive.Store(true)
	return nil
}

// keepaliveLoop sends a lightweight heartbeat on a fixed interval so the CoreAPI session
// never idles out, and reconnects if the heartbeat fails (a dropped session).
func (c *Client) keepaliveLoop() {
	ticker := time.NewTicker(c.cfg.KeepAliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if c.closed.Load() {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), c.cfg.RequestTimeout)
			// Heartbeat: keeps the session active AND probes liveness.
			//
			// KNOWN, UNVERIFIED: GetBalance uses getAndSubscribeElement(eid 1043) and never
			// unsubscribes, so this re-subscribes on every tick. Whether the server accumulates
			// a subscription per call (a leak) or treats a repeat for the same eid as idempotent
			// is NOT established — sessions have held for hours without visible degradation,
			// which is suggestive but not proof. `unsubscribeElement` IS a real command (GetQuote
			// uses it for eid 2, keyed by symbol), but the keyless shape an eid-1043 unsubscribe
			// would need has never been exercised against the live API. Verify against a live
			// session before "fixing" this; do not ship a guessed command shape.
			_, err := c.GetBalance(ctx)
			cancel()
			if err != nil {
				// A failed heartbeat means the session is not usable even if the socket is
				// still open (e.g. a request timeout). Mark it dead so reconnect proceeds
				// (reconnect() no-ops while alive is true).
				c.alive.Store(false)
				c.reconnect()
			}
		}
	}
}

// reconnect re-establishes the session with bounded backoff. Serialized, and a no-op if the
// session was already recovered (alive) so a burst of heartbeat failures reconnects once.
func (c *Client) reconnect() {
	c.reconnectMu.Lock()
	defer c.reconnectMu.Unlock()
	if c.closed.Load() || c.alive.Load() {
		return
	}
	backoff := time.Second
	for attempt := 0; attempt < 5 && !c.closed.Load(); attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), c.cfg.RequestTimeout)
		err := c.establish(ctx)
		cancel()
		if err == nil {
			return
		}
		time.Sleep(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) currentConn() *websocket.Conn {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.alive.Store(false)
		close(c.done)
		// WRITE lock (not RLock): this must be mutually exclusive with establish's install step,
		// which re-checks `closed` under the same lock. `closed` is stored BEFORE we take it, so
		// an establish that acquires the lock after us always observes the shutdown.
		c.connMu.Lock()
		conn := c.conn
		c.conn = nil
		c.connMu.Unlock()
		if conn != nil {
			err = conn.Close()
		}
		c.failPending()
	})
	return err
}

// Account is safe to call concurrently with a reconnect (parseLogin rewrites it on each login).
func (c *Client) Account() Account {
	c.accountMu.RLock()
	defer c.accountMu.RUnlock()
	return c.account
}

// Alive reports whether the CoreAPI session is currently usable (true only between a
// successful login and the next detected drop). Used by the /status healthcheck.
func (c *Client) Alive() bool { return c.alive.Load() }

func (c *Client) GetBalance(ctx context.Context) (Balance, error) {
	res, err := c.send(ctx, "balance", map[string]any{
		"getAndSubscribeElement": map[string]any{"eid": 1043},
	}, true)
	if err != nil {
		return Balance{}, err
	}
	acct := c.Account() // read once under the lock: a reconnect can rewrite it concurrently
	for _, element := range extractElements(res) {
		value := asMap(element["value"])
		balance := asMap(value["xtotalbalance"])
		if len(balance) == 0 {
			continue
		}
		return Balance{
			Balance: number(balance["balance"]), Equity: number(balance["equity"]),
			FreeMargin: number(balance["freeMargin"]), Currency: acct.Currency,
			Account: acct.Number,
		}, nil
	}
	return Balance{}, errors.New("balance data missing from CoreAPI response")
}

func (c *Client) GetPositions(ctx context.Context) ([]Position, error) {
	res, err := c.send(ctx, "positions", map[string]any{
		"getAndSubscribeElement": map[string]any{"eid": 1},
	}, true)
	if err != nil {
		return nil, err
	}
	positions := make([]Position, 0)
	for _, element := range extractElements(res) {
		trade := asMap(asMap(element["value"])["xcfdtrade"])
		if len(trade) == 0 {
			continue
		}
		side := Sell
		if int(number(trade["side"])) == 0 {
			side = Buy
		}
		positions = append(positions, Position{
			Symbol: stringValue(trade["symbol"]), InstrumentID: int64(number(trade["idQuote"])),
			Volume: number(trade["volume"]), OpenPrice: number(trade["openPrice"]),
			StopLoss: number(trade["sl"]), TakeProfit: number(trade["tp"]), Side: side,
			ExternalID: idString(trade["positionId"]),
		})
	}
	return positions, nil
}

func (c *Client) FindInstrument(ctx context.Context, symbol string) (Instrument, error) {
	key := strings.ToUpper(strings.TrimSpace(symbol))
	c.instrumentsMu.RLock()
	instrument, ok := c.instruments[key]
	c.instrumentsMu.RUnlock()
	if ok {
		return instrument, nil
	}
	if err := c.ensureInstruments(ctx); err != nil {
		return Instrument{}, err
	}
	c.instrumentsMu.RLock()
	instrument, ok = c.instruments[key]
	c.instrumentsMu.RUnlock()
	if !ok {
		return Instrument{}, fmt.Errorf("exact instrument not found: %s", symbol)
	}
	return instrument, nil
}

// searchResultLimit caps how many matches SearchInstruments returns.
const searchResultLimit = 20

func (c *Client) SearchInstruments(ctx context.Context, query string) ([]Instrument, error) {
	if err := c.ensureInstruments(ctx); err != nil {
		return nil, err
	}
	c.instrumentsMu.RLock()
	instruments := make([]Instrument, 0, len(c.instruments))
	for _, instrument := range c.instruments {
		instruments = append(instruments, instrument)
	}
	c.instrumentsMu.RUnlock()
	return rankAndCapInstruments(instruments, query, searchResultLimit), nil
}

// instrumentMatchRank ranks how well an instrument matches the query. Lower is
// better: 0 exact symbol, 1 symbol prefix, 2 symbol substring, 3 description-only.
func instrumentMatchRank(inst Instrument, query string) int {
	sym := strings.ToUpper(inst.Symbol)
	switch {
	case sym == query:
		return 0
	case strings.HasPrefix(sym, query):
		return 1
	case strings.Contains(sym, query):
		return 2
	default:
		return 3
	}
}

// rankAndCapInstruments filters by query, sorts deterministically (exact symbol
// match first, then prefix/substring, then alphabetically), and caps the result.
// The cap is applied AFTER sorting, so an exact match is never crowded out.
func rankAndCapInstruments(instruments []Instrument, query string, limit int) []Instrument {
	query = strings.ToUpper(strings.TrimSpace(query))
	matches := make([]Instrument, 0, len(instruments))
	for _, instrument := range instruments {
		if query == "" || strings.Contains(strings.ToUpper(instrument.Symbol+" "+instrument.Description), query) {
			matches = append(matches, instrument)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		ri, rj := instrumentMatchRank(matches[i], query), instrumentMatchRank(matches[j], query)
		if ri != rj {
			return ri < rj
		}
		return matches[i].Symbol < matches[j].Symbol
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

func (c *Client) GetQuote(ctx context.Context, symbol string) (Quote, error) {
	instrument, err := c.FindInstrument(ctx, symbol)
	if err != nil {
		return Quote{}, err
	}
	keys := uniqueStrings(
		instrument.SymbolKey,
		fmt.Sprintf("%s_%s_%d", instrument.AssetClass, instrument.Symbol, instrument.QuoteID),
		instrument.Symbol,
	)
	if instrument.AssetClass == "9" {
		keys = uniqueStrings(append(keys, fmt.Sprintf("9_%s_6", instrument.Symbol))...)
	}
	for _, key := range keys {
		res, sendErr := c.send(ctx, "quote", map[string]any{
			"getAndSubscribeElement": map[string]any{"eid": 2, "keys": []string{key}},
		}, true)
		if sendErr != nil {
			continue
		}
		_, _ = c.send(ctx, "unsubscribe-quote", map[string]any{
			"unsubscribeElement": map[string]any{"eid": 2, "keys": []string{key}},
		}, true)
		for _, element := range extractElements(res) {
			tick := asMap(asMap(element["value"])["xcfdtick"])
			if len(tick) == 0 {
				continue
			}
			quote := Quote{Symbol: instrument.Symbol, Bid: number(tick["bid"]), Ask: number(tick["ask"]), Time: int64(number(tick["timestamp"]))}
			if quote.Bid > 0 && quote.Ask > 0 {
				return quote, nil
			}
		}
	}
	return Quote{}, errors.New("quote data missing from CoreAPI response")
}

// periodIntervalMs maps the supported chart periods to the CoreAPI `interval` (bar
// duration in MILLISECONDS, e.g. M1 == 60000 as observed from the xStation5 web client).
var periodIntervalMs = map[string]int64{
	"M15": 900000, "H1": 3600000, "H4": 14400000, "D1": 86400000,
}

const (
	maxCandleCount = 10000 // upper bound a single /candles request may ask for
	candlesPerPage = 2000  // XTB returns up to `number` per getNCandlesToDate call
	maxCandlePages = 10    // pagination safety bound (maxCandlePages * candlesPerPage)
)

// GetCandles returns up to `count` CLOSED OHLCV bars for (symbol, period), oldest-first,
// via the IXServerAPI.getNCandlesToDate command the xStation5 web client uses. It paginates
// BACKWARDS (walking lastCandleTime older) since XTB returns at most ~`number` bars per
// call. Bars flagged `complete:false` (the still-forming bar) are dropped; OHLC are absolute.
func (c *Client) GetCandles(ctx context.Context, symbol, period string, count int) (CandleSeries, error) {
	interval, ok := periodIntervalMs[period]
	if !ok {
		return CandleSeries{}, fmt.Errorf("unsupported period %q (want M15|H1|H4|D1)", period)
	}
	if count <= 0 || count > maxCandleCount {
		return CandleSeries{}, fmt.Errorf("count must be in 1..%d", maxCandleCount)
	}
	instrument, err := c.FindInstrument(ctx, symbol)
	if err != nil {
		return CandleSeries{}, err
	}
	assetClass, err := strconv.Atoi(instrument.AssetClass)
	if err != nil {
		return CandleSeries{}, errors.New("instrument asset class is not numeric")
	}

	collected := make(map[int64]Candle, count)
	lastCandleTime := time.Now().UnixMilli()
	for pages := 0; pages < maxCandlePages && len(collected) < count; pages++ {
		number := count - len(collected) + 1
		if number > candlesPerPage {
			number = candlesPerPage
		}
		res, err := c.sendIX(ctx, "getNCandlesToDate", map[string]any{
			"getNCandlesToDate": map[string]any{
				"symbol": instrument.Symbol, "quoteId": instrument.QuoteID, "assetClass": assetClass,
				"interval": interval, "number": number, "lastCandleTime": lastCandleTime,
			},
		})
		if err != nil {
			return CandleSeries{}, err
		}
		page := candlesFromResponse(res)
		if len(page) == 0 {
			break
		}
		oldest := lastCandleTime
		for _, cd := range page {
			collected[cd.Time] = cd
			if cd.Time < oldest {
				oldest = cd.Time
			}
		}
		if oldest >= lastCandleTime {
			break // no older data returned -> reached the start of history
		}
		lastCandleTime = oldest
	}

	candles := make([]Candle, 0, len(collected))
	for _, cd := range collected {
		candles = append(candles, cd)
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Time < candles[j].Time })
	if len(candles) > count {
		candles = candles[len(candles)-count:]
	}
	return CandleSeries{Symbol: instrument.Symbol, Period: period, IntervalMs: interval, Candles: candles}, nil
}

// candlesFromResponse extracts CLOSED bars from a getNCandlesToDate response
// (response[].xcharthistory.xRateInfos[]), keeping only complete==true, oldest-first.
func candlesFromResponse(res response) []Candle {
	var rates []any
	for _, item := range res.Response {
		if infos := asSlice(asMap(item["xcharthistory"])["xRateInfos"]); len(infos) > 0 {
			rates = infos
			break
		}
	}
	candles := make([]Candle, 0, len(rates))
	for _, raw := range rates {
		info := asMap(raw)
		if len(info) == 0 {
			continue
		}
		if complete, ok := info["complete"].(bool); ok && !complete {
			continue // skip the still-forming bar
		}
		candles = append(candles, Candle{
			Time: int64(number(info["time"])), Open: number(info["open"]),
			High: number(info["high"]), Low: number(info["low"]),
			Close: number(info["close"]), Volume: number(info["volume"]),
		})
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Time < candles[j].Time })
	return candles
}

func (c *Client) PlaceMarketOrder(ctx context.Context, order MarketOrder) (TradeResult, error) {
	c.tradeMu.Lock()
	defer c.tradeMu.Unlock()
	if !c.cfg.TradingEnabled {
		return TradeResult{}, errors.New("trading is disabled; set TRADING_ENABLED=true explicitly")
	}
	if c.cfg.URL != DemoURL {
		return TradeResult{}, errors.New("trading is restricted to the demo endpoint")
	}
	if order.Side != Buy && order.Side != Sell {
		return TradeResult{}, errors.New("invalid trade side")
	}
	if order.Volume <= 0 {
		return TradeResult{}, errors.New("trade volume must be positive")
	}
	instrument, err := c.FindInstrument(ctx, order.Symbol)
	if err != nil {
		return TradeResult{}, err
	}
	if !instrument.Tradeable {
		return TradeResult{}, errors.New("instrument is not tradeable")
	}
	if instrument.SessionType != 1 {
		return TradeResult{}, errors.New("instrument trading session is not open")
	}
	if instrument.MinVolume > 0 && order.Volume+1e-12 < instrument.MinVolume {
		return TradeResult{}, fmt.Errorf("trade volume %.8g is below minimum %.8g", order.Volume, instrument.MinVolume)
	}
	if instrument.VolumeStep > 0 {
		steps := order.Volume / instrument.VolumeStep
		if math.Abs(steps-math.Round(steps)) > 1e-7 {
			return TradeResult{}, fmt.Errorf("trade volume %.8g is not aligned to step %.8g", order.Volume, instrument.VolumeStep)
		}
	}
	if order.StopLoss != nil {
		if instrument.Precision < 0 {
			return TradeResult{}, errors.New("instrument price precision is unknown; refusing stop-loss order")
		}
	}
	if order.TakeProfit != nil {
		if instrument.Precision < 0 {
			return TradeResult{}, errors.New("instrument price precision is unknown; refusing take-profit order")
		}
	}
	return c.placeWSMarketOrder(ctx, instrument, order)
}

// placeWSMarketOrder submits a market order over the CoreAPI WebSocket using the
// IXServerAPI.addOrder command the xStation web client uses for CFD/crypto/FX.
// Success is confirmed by the resulting position appearing, which also yields the
// broker position id.
func (c *Client) placeWSMarketOrder(ctx context.Context, instrument Instrument, order MarketOrder) (TradeResult, error) {
	quote, err := c.GetQuote(ctx, instrument.Symbol)
	if err != nil {
		return TradeResult{}, fmt.Errorf("get order price: %w", err)
	}
	side := 0
	price := quote.Ask
	if order.Side == Sell {
		side = 1
		price = quote.Bid
	}
	assetClass, err := strconv.Atoi(instrument.AssetClass)
	if err != nil {
		return TradeResult{}, errors.New("instrument asset class is not numeric")
	}
	stopLoss := 0.0
	if order.StopLoss != nil {
		stopLoss = *order.StopLoss
	}
	takeProfit := 0.0
	if order.TakeProfit != nil {
		takeProfit = *order.TakeProfit
	}
	orderRequest := map[string]any{
		"type": 0, "tradeType": 0, "side": side, "order": 0,
		"symbol": instrument.Symbol, "quoteId": instrument.QuoteID, "assetClass": assetClass,
		"volume": order.Volume, "price": price, "sl": stopLoss, "tp": takeProfit,
		"ieDeviation": 0, "comment": "", "expiration": nil, "customerValue": nil,
		"offset": 0, "sysComment": "",
	}

	baseline, _ := c.GetPositions(ctx)
	baselineMatches := matchingPositionCount(baseline, order)
	res, err := c.sendIX(ctx, "addOrder", map[string]any{
		"addOrder": map[string]any{"orderRequest": orderRequest},
	})
	if err != nil {
		if reconciled, ok := c.reconcileNewPosition(ctx, order, baselineMatches); ok {
			return reconciled, nil
		}
		return TradeResult{}, fmt.Errorf("submit market order: %w", err)
	}
	if reconciled, ok := c.reconcileNewPosition(ctx, order, baselineMatches); ok {
		return reconciled, nil
	}
	raw, _ := json.Marshal(res.Response)
	return TradeResult{}, fmt.Errorf("market order accepted by API but no position appeared: %s", string(raw))
}

// ClosePosition closes an open position by its broker position id, subject to the
// same demo/trading-enabled guards as opening an order.
func (c *Client) ClosePosition(ctx context.Context, positionID string) (TradeResult, error) {
	c.tradeMu.Lock()
	defer c.tradeMu.Unlock()
	if !c.cfg.TradingEnabled {
		return TradeResult{}, errors.New("trading is disabled; set TRADING_ENABLED=true explicitly")
	}
	if c.cfg.URL != DemoURL {
		return TradeResult{}, errors.New("trading is restricted to the demo endpoint")
	}
	positionID = strings.TrimSpace(positionID)
	if positionID == "" {
		return TradeResult{}, errors.New("position id is required")
	}
	positions, err := c.GetPositions(ctx)
	if err != nil {
		return TradeResult{}, err
	}
	for _, position := range positions {
		if position.ExternalID == positionID {
			return c.closeWSPosition(ctx, position)
		}
	}
	return TradeResult{}, fmt.Errorf("no open position with id %s", positionID)
}

// closeWSPosition submits the IXServerAPI.closeOrder command the xStation web
// client uses to close a position, confirming success by the position vanishing.
func (c *Client) closeWSPosition(ctx context.Context, position Position) (TradeResult, error) {
	instrument, err := c.FindInstrument(ctx, position.Symbol)
	if err != nil {
		return TradeResult{}, err
	}
	assetClass, err := strconv.Atoi(instrument.AssetClass)
	if err != nil {
		return TradeResult{}, errors.New("instrument asset class is not numeric")
	}
	orderID, err := strconv.ParseInt(position.ExternalID, 10, 64)
	if err != nil {
		return TradeResult{}, errors.New("position id is not numeric")
	}
	quote, err := c.GetQuote(ctx, position.Symbol)
	if err != nil {
		return TradeResult{}, fmt.Errorf("get close price: %w", err)
	}
	side := 0
	price := quote.Bid // closing a long exits at the bid
	if position.Side == Sell {
		side = 1
		price = quote.Ask
	}
	orderRequest := map[string]any{
		"type": 2, "tradeType": 0, "side": side, "order": orderID,
		"symbol": position.Symbol, "quoteId": instrument.QuoteID, "assetClass": assetClass,
		"volume": position.Volume, "price": price, "sl": position.StopLoss, "tp": position.TakeProfit,
		"ieDeviation": 0, "comment": "", "expiration": nil, "customerValue": nil,
		"offset": 0, "sysComment": "",
	}
	res, err := c.sendIX(ctx, "closeOrder", map[string]any{
		"closeOrder": map[string]any{"orderRequest": orderRequest},
	})
	if err != nil {
		if c.positionClosed(ctx, position.ExternalID) {
			return closedResult(position), nil
		}
		return TradeResult{}, fmt.Errorf("submit close order: %w", err)
	}
	if c.positionClosed(ctx, position.ExternalID) {
		return closedResult(position), nil
	}
	raw, _ := json.Marshal(res.Response)
	return TradeResult{}, fmt.Errorf("close order accepted by API but position still open: %s", string(raw))
}

func closedResult(position Position) TradeResult {
	return TradeResult{
		Accepted: true, ExternalID: position.ExternalID, Symbol: position.Symbol,
		Side: position.Side, Volume: position.Volume,
	}
}

func (c *Client) loadInstruments(ctx context.Context) error {
	res, err := c.send(ctx, "instruments", map[string]any{
		"getAndSubscribeElement": map[string]any{"eid": 3},
	}, true)
	if err != nil {
		return err
	}
	loaded := make(map[string]Instrument)
	for _, element := range extractElements(res) {
		symbol := asMap(asMap(element["value"])["xcfdsymbol"])
		name := stringValue(symbol["name"])
		if name == "" {
			continue
		}
		instrument, ok := parseInstrument(symbol)
		if !ok {
			continue
		}
		loaded[strings.ToUpper(name)] = instrument
	}
	if len(loaded) == 0 {
		return errors.New("CoreAPI returned no instruments")
	}
	c.instrumentsMu.Lock()
	c.instruments = loaded
	c.instrumentsMu.Unlock()
	return nil
}

func parseInstrument(symbol map[string]any) (Instrument, bool) {
	name := stringValue(symbol["name"])
	assetClass := stringValue(symbol["idAssetClass"])
	groupID := stringValue(symbol["groupId"])
	if name == "" || assetClass == "" || groupID == "" {
		return Instrument{}, false
	}
	precision := -1
	if raw, ok := symbol["precision"]; ok {
		precision = int(number(raw))
	} else if raw, ok := symbol["digits"]; ok {
		precision = int(number(raw))
	}
	if precision < 0 || precision > 10 {
		precision = -1
	}
	instrumentID := int64(number(symbol["instrumentId"]))
	quoteID := int64(number(symbol["quoteId"]))
	if instrumentID == 0 {
		instrumentID = quoteID
	}
	marketVolume := asMap(symbol["marketVolume"])
	return Instrument{
		Symbol: name, Description: stringValue(symbol["description"]),
		InstrumentID: instrumentID, QuoteID: quoteID, Precision: precision,
		AssetClass: assetClass, GroupID: groupID,
		SymbolKey: assetClass + "_" + name + "_" + groupID,
		Tradeable: boolValue(symbol["tradeable"]), SessionType: int(number(symbol["sessionType"])),
		MinVolume: number(marketVolume["lotMin"]), VolumeStep: number(marketVolume["lotStep"]),
	}, true
}

func (c *Client) ensureInstruments(ctx context.Context) error {
	c.instrumentsMu.RLock()
	loaded := len(c.instruments) > 0
	c.instrumentsMu.RUnlock()
	if loaded {
		return nil
	}
	return c.loadInstruments(ctx)
}

func (c *Client) parseLogin(res response) error {
	for _, item := range res.Response {
		login := asMap(item["xloginresult"])
		for _, raw := range asSlice(login["accountList"]) {
			account := asMap(raw)
			wt := asMap(account["wtAccountId"])
			if stringValue(wt["accountNo"]) == c.cfg.AccountNumber {
				c.accountMu.Lock()
				c.account = Account{Number: c.cfg.AccountNumber, Currency: stringValue(account["currency"])}
				c.accountMu.Unlock()
				return nil
			}
		}
	}
	return errors.New("configured demo account missing from CoreAPI login result")
}

func (c *Client) send(ctx context.Context, name string, payload map[string]any, withAccount bool) (response, error) {
	conn := c.currentConn()
	if conn == nil {
		return response{}, errors.New("xStation client is not connected")
	}
	reqID := fmt.Sprintf("%s_%d_%d", name, time.Now().UnixMilli(), c.sequence.Add(1))
	core := map[string]any{"endpoint": "meta1"}
	for key, value := range payload {
		core[key] = value
	}
	if withAccount {
		core["accountId"] = "meta1_" + c.cfg.AccountNumber
	}
	request := map[string]any{"reqId": reqID, "command": []any{map[string]any{"CoreAPI": core}}}
	call := pendingCall{result: make(chan callResult, 1)}
	c.pendingMu.Lock()
	c.pending[reqID] = call
	c.pendingMu.Unlock()

	c.writeMu.Lock()
	err := conn.WriteJSON(request)
	c.writeMu.Unlock()
	if err != nil {
		c.removePending(reqID)
		return response{}, errors.New("write CoreAPI request")
	}
	timer := time.NewTimer(c.cfg.RequestTimeout)
	defer timer.Stop()
	select {
	case result := <-call.result:
		if result.err != nil {
			return response{}, result.err
		}
		if result.response.Error != nil {
			return response{}, fmt.Errorf("CoreAPI: %s", result.response.Error.Message)
		}
		return result.response, nil
	case <-ctx.Done():
		c.removePending(reqID)
		return response{}, ctx.Err()
	case <-timer.C:
		c.removePending(reqID)
		return response{}, fmt.Errorf("CoreAPI request %s timed out", name)
	case <-c.done:
		return response{}, errors.New("xStation connection closed")
	}
}

// sendIX issues an IXServerAPI command over the CoreAPI WebSocket. It mirrors
// send but uses the IXServerAPI envelope the web client uses for order actions.
func (c *Client) sendIX(ctx context.Context, name string, payload map[string]any) (response, error) {
	conn := c.currentConn()
	if conn == nil {
		return response{}, errors.New("xStation client is not connected")
	}
	reqID := fmt.Sprintf("%s_%d_%d", name, time.Now().UnixMilli(), c.sequence.Add(1))
	core := map[string]any{"endpoint": "meta1", "accountId": "meta1_" + c.cfg.AccountNumber}
	for key, value := range payload {
		core[key] = value
	}
	request := map[string]any{"reqId": reqID, "command": []any{map[string]any{"IXServerAPI": core}}}
	call := pendingCall{result: make(chan callResult, 1)}
	c.pendingMu.Lock()
	c.pending[reqID] = call
	c.pendingMu.Unlock()

	c.writeMu.Lock()
	err := conn.WriteJSON(request)
	c.writeMu.Unlock()
	if err != nil {
		c.removePending(reqID)
		return response{}, errors.New("write IXServerAPI request")
	}
	timer := time.NewTimer(c.cfg.RequestTimeout)
	defer timer.Stop()
	select {
	case result := <-call.result:
		if result.err != nil {
			return response{}, result.err
		}
		if result.response.Error != nil {
			return response{}, fmt.Errorf("IXServerAPI: %s", result.response.Error.Message)
		}
		return result.response, nil
	case <-ctx.Done():
		c.removePending(reqID)
		return response{}, ctx.Err()
	case <-timer.C:
		c.removePending(reqID)
		return response{}, fmt.Errorf("IXServerAPI request %s timed out", name)
	case <-c.done:
		return response{}, errors.New("xStation connection closed")
	}
}

func (c *Client) readLoop(conn *websocket.Conn) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			// This connection died. Only react if it is STILL the current socket — an old
			// connection's readLoop must not mark a freshly reconnected session dead or fail
			// the new connection's in-flight calls. The keepalive loop handles reconnect.
			c.connMu.RLock()
			isCurrent := c.conn == conn
			c.connMu.RUnlock()
			if isCurrent {
				c.alive.Store(false)
				c.failPending()
			}
			return
		}
		var res response
		if json.Unmarshal(data, &res) != nil {
			continue
		}
		if res.ReqID == "" {
			continue
		}
		c.pendingMu.Lock()
		call, ok := c.pending[res.ReqID]
		if ok {
			delete(c.pending, res.ReqID)
		}
		c.pendingMu.Unlock()
		if ok {
			call.result <- callResult{response: res}
		}
	}
}

func (c *Client) removePending(id string) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *Client) failPending() {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, call := range c.pending {
		call.result <- callResult{err: errors.New("xStation connection closed")}
		delete(c.pending, id)
	}
}

func getServiceTicket(ctx context.Context, tgt string) (string, error) {
	endpoint := casBaseURL + "v1/tickets/" + url.PathEscape(tgt)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader("service=xapi5"))
	if err != nil {
		return "", errors.New("create service ticket request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "xStation5/2.94.1 (Linux x86_64)")
	req.Header.Set("Cookie", "CASTGC="+tgt)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("service ticket request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("service ticket request: HTTP %d", resp.StatusCode)
	}
	ticket, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", errors.New("read service ticket response")
	}
	value := strings.TrimSpace(string(ticket))
	if !strings.HasPrefix(value, "ST-") {
		return "", errors.New("invalid service ticket response")
	}
	return value, nil
}

func extractElements(res response) []map[string]any {
	for _, item := range res.Response {
		element := asMap(item["element"])
		items := asSlice(element["elements"])
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if value, ok := item.(map[string]any); ok {
				result = append(result, value)
			}
		}
		return result
	}
	return nil
}

func asMap(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func asSlice(value any) []any {
	result, _ := value.([]any)
	return result
}

func number(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case json.Number:
		result, _ := typed.Float64()
		return result
	case string:
		result, _ := strconv.ParseFloat(typed, 64)
		return result
	default:
		return 0
	}
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// idString renders a numeric identifier without scientific notation. CoreAPI
// sends ids such as positionId as JSON numbers, which decode to float64 and
// would otherwise format as e.g. "8.95632181e+08".
func idString(value any) string {
	switch typed := value.(type) {
	case float64:
		return strconv.FormatInt(int64(typed), 10)
	case json.Number:
		return typed.String()
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

func boolValue(value any) bool {
	result, _ := value.(bool)
	return result
}

func uniqueStrings(values ...string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
