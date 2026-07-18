# trading_hands

`trading_hands` is the **execution layer** ("the hands") for automated trading on an
XTB **xStation5 demo** account. It is a small Go service that hides all of XTB's
messy internals — browser-based login, service tickets, the CoreAPI WebSocket,
order framing — behind a handful of simple HTTP endpoints.

It does **not** make trading decisions. It exposes read endpoints (balance,
positions, quotes, instruments) and two action endpoints (open / close a
position). A separate "brain" — an ML model, a script, or a human with `curl` —
decides *what* to trade and calls this API to make it happen.

> ⚠️ **Unofficial & demo-only.** This project uses reverse-engineered internal
> XTB APIs, is not affiliated with or endorsed by XTB, and is hard-restricted to
> the demo environment. It must not be treated as a stable or production API, and
> it is not suitable for real-money trading.

## Architecture

```
   ┌───────────────┐   HTTP    ┌──────────────────────┐   WebSocket   ┌──────────────┐
   │  caller/brain │ ────────► │     trading_hands    │ ────────────► │  XTB xStation │
   │ (AI / script) │  /purchase │      (Go service)    │  CoreAPI/WS   │   demo CoreAPI│
   └───────────────┘  /close    └──────────┬───────────┘               └──────────────┘
                                           │ PostgreSQL
                                           ▼
                                  predictions / orders / users
```

Authentication uses an isolated headless Chromium process because XTB's CAS REST
login is protected by a WAF:

1. `browser-auth/launcher.mjs` opens a temporary headless Chromium context.
2. Credentials are submitted only to `https://xstation5.xtb.com/`. The first CAS
   response is often an anti-bot HTML warm-up, so login is retried with backoff.
3. The TGT is intercepted in memory and passed to the Go child process through an
   anonymous pipe (file descriptor 3) — never via environment variables or disk.
4. Go exchanges the TGT for an `xapi5` service ticket.
5. `xstation.Client` authenticates to the allowlisted demo CoreAPI WebSocket for
   instruments, quotes, balance, and positions.
6. Orders (open/close) are placed over that same WebSocket using the
   `IXServerAPI.addOrder` / `IXServerAPI.closeOrder` commands the xStation web
   client uses for CFD/crypto/FX.
7. The HTTP service exposes read-only account operations plus `POST /purchase`
   (open) and `POST /close/{id}` (close), backed by PostgreSQL.

No TGT, service ticket, email, or password is written to disk by the application.
The browser context is destroyed after authentication.

## Requirements

- Go 1.26+
- Node.js 20+
- Docker (only for PostgreSQL)
- An XTB **demo** account (email, password, demo account number)

## Setup

```bash
cp config/.env.template config/.env
```

Fill in the PostgreSQL values and the demo-only `XTB_EMAIL`, `XTB_PASSWORD`, and
`XTB_ACCOUNT_NUMBER`. Keep `TRADING_ENABLED=false` for read-only use.

Start only PostgreSQL:

```bash
docker compose --env-file config/.env up -d db
```

Install the browser helper and Chromium:

```bash
cd browser-auth
npm ci --ignore-scripts
npm run install-browser
```

The launcher runs Go as `$GO_BINARY`, defaulting to `go` on your `PATH`. Set
`GO_BINARY=$(command -v go)` only to pin a specific install. The launcher
**validates Go (`go version`) before it opens the browser**, so a missing or
broken toolchain fails immediately — never after a one-time XTB ticket has
already been spent.

## Running

From `browser-auth/`:

```bash
npm start        # full service: browser login + Go HTTP server on 127.0.0.1:4000
npm run probe    # read-only authentication smoke test (no DB, no market data)
```

Both launch headless Chromium, log in using `config/.env`, capture the TGT, and
hand off to the Go process.

## HTTP API

The server binds to `127.0.0.1:4000` by default.

| Method & path            | Purpose                                            |
| ------------------------ | -------------------------------------------------- |
| `GET  /status`           | Connection, account, environment + trading safety flag |
| `GET  /balance`          | Balance, equity, free margin                       |
| `GET  /positions`        | Open positions                                     |
| `GET  /quote/{symbol}`   | Live bid/ask for an **exact** symbol               |
| `GET  /instruments/{q}`  | Search instruments (max 20 matches)                |
| `POST /purchase`         | Open a position from a prediction payload          |
| `POST /close/{id}`       | Close a position by its broker position id         |

### `POST /purchase`

Accepts a JSON "prediction" and opens a market order. Refuses unless
`TRADING_ENABLED=true`. Volume comes from `TRADING_VOLUME` (not from the payload).

```json
{
  "symbol": "ETHEREUM",
  "prediction_date": "2026-07-12",
  "allocation": 1,
  "preds_proba": 0.9,
  "stop_loss": 2,
  "take_profit": 2,
  "model_setup": { "forecast_horizon": 1, "target_change": 1, "model_type": "Buy" },
  "runtimestamp": "2026-07-12T10:00:00Z",
  "sl_tp_logic": "percent",
  "interval": "1d",
  "id_model_properties": "example"
}
```

Decision rules ([model/predictiondetails.go](model/predictiondetails.go)):

- `model_setup.model_type` is `"Buy"`, `"Sell"`, or `"NoAction"` (exact, case-sensitive).
- `NoAction` → `204 No Content` (nothing happens).
- `preds_proba` must be ≥ `0.5`.
- `take_profit` sign validates the direction: **≥ 0 for Buy, < 0 for Sell**.
- `stop_loss` / `take_profit` are **percentage** distances; SL/TP price levels are
  computed from the live quote.

Responses: `201 Created` with the trade result, `204` for `NoAction`,
`400` for malformed JSON, `503` when trading is disabled, `502` on execution error.

### `POST /close/{id}`

Closes the open position whose broker id is `{id}` (from `GET /positions`).
Returns `200` with the trade result, `404` if no such position, `503` when trading
is disabled.

```bash
curl -s http://127.0.0.1:4000/positions            # find the external_id
curl -s -X POST http://127.0.0.1:4000/close/895633411
```

## Configuration (`config/.env`)

| Variable                         | Meaning                                             |
| -------------------------------- | --------------------------------------------------- |
| `XTB_EMAIL` / `XTB_PASSWORD`     | xStation5 demo login                                |
| `XTB_ACCOUNT_NUMBER`             | Numeric demo account number                         |
| `XSTATION_WEBSOCKET_URL`         | Demo CoreAPI WebSocket (allowlisted)                |
| `TRADING_ENABLED`                | `false` = read-only; `true` = allow open/close      |
| `TRADING_VOLUME`                 | Fixed volume for every order (fractional allowed)   |
| `HTTP_ADDRESS`                   | Bind address (default `127.0.0.1:4000`)             |
| `PSQL_*`                         | PostgreSQL connection                               |

## Verification

```bash
go test ./...
go vet ./...
go build ./...
cd browser-auth && npm audit
cd browser-auth && npm test   # go-runner: Go-absent + Go-dies-before-ticket-read paths
```

Unit tests never read `config/.env` or contact XTB. The `browser-auth` node
tests mock `child_process`, so they run offline without Go, Chromium, or XTB. The browser probe performs
real authentication against the demo account but sends no market-data or trading
command.

## Safety notes & limitations

- **Demo-only by construction.** The client hard-restricts authentication, market
  data, and trading to the demo WebSocket host, and refuses to trade unless
  `TRADING_ENABLED=true`.
- **Fixed sizing.** Every order uses `TRADING_VOLUME`; the payload's `allocation`
  is stored but not used for position sizing.
- **SL/TP precision** is rounded to two decimals, which is imprecise for
  higher-precision instruments.
- **Reverse-engineered.** XTB can change these internal APIs at any time; this may
  break without warning and can conflict with XTB's terms of service.

## License

MIT — see [LICENSE](LICENSE). See [NOTICE](NOTICE) for upstream attribution.
