# trading_hands — AI Agent Manual

This document is written to be given to an AI agent as context. After reading it,
the agent has everything it needs to operate `trading_hands` autonomously.

---

## 1. Your role

`trading_hands` is the **execution layer** ("the hands") for an XTB **demo**
trading account. **You are the brain.** You decide *what* to trade; this tool
executes it. You interact with it **only** over HTTP — you never touch XTB, the
database, or the browser directly.

- Base URL: `http://127.0.0.1:4000` (loopback; configurable via `HTTP_ADDRESS`).
- Content type for request bodies: `application/json`.
- The account is a **demo** account: money is virtual, but every open/close is a
  **real action** on that demo account. Act deliberately.

Assume the service is already running. If a call fails to connect, the operator
must start it (`cd browser-auth && npm start`); that is not something you can do.

---

## 2. How it works under the hood (context only)

You do not need to act on this, but it explains behavior you will observe:

- The tool authenticates to XTB via a headless browser, then connects to XTB's
  demo CoreAPI over a WebSocket. Reads (balance/positions/quotes/instruments) and
  trades (open/close) all go over that WebSocket.
- Orders use XTB's `IXServerAPI.addOrder` / `closeOrder` commands.
- Predictions and orders you submit are persisted to PostgreSQL.
- Trading is gated by an operator config flag `TRADING_ENABLED`. If it is `false`,
  every trade call returns `503`. You cannot change this flag.

---

## 3. HTTP API reference

### Read endpoints (always available, even when trading is disabled)

#### `GET /status`
Connection and account summary.
```json
{ "connected": true, "account": "21842412", "environment": "demo", "trading_enabled": false }
```

#### `GET /balance`
```json
{ "balance": 49999.08, "equity": 49999.08, "free_margin": 49999.08,
  "currency": "RON", "account": "21842412" }
```
All monetary values are floats in the account currency.

#### `GET /positions`
Array of open positions (empty array if none):
```json
[ { "symbol": "ETHEREUM", "instrument_id": 5, "volume": 0.02,
    "open_price": 1826.315, "stop_loss": 1790.07, "take_profit": 1863.14,
    "side": "buy", "external_id": "895633411" } ]
```
- `side` is `"buy"` or `"sell"`.
- `external_id` is the **position id** — a numeric string. You need it to close.
- `stop_loss` / `take_profit` are `0` when not set.
- (`instrument_id` here is the internal quote id, not the tradable id — ignore it;
  use `symbol` and `external_id`.)

#### `GET /quote/{symbol}`
Live quote for an **exact** symbol (case-insensitive but must be the full name).
```json
{ "symbol": "ETHEREUM", "bid": 1821.255, "ask": 1826.185, "time": 1783800069405 }
```
`503` with `{"error":"Quote unavailable (market may be closed)"}` means the symbol
is unknown **or** its market is closed right now.

#### `GET /instruments/{query}`
Search instruments; returns up to 20 matches on symbol or description.
```json
[ { "symbol": "ETHEREUM", "description": "Ethereum", "symbol_key": "10_ETHEREUM_Crypto_CRT",
    "instrument_id": 6595, "quote_id": 5, "asset_class": "10", "group_id": "Crypto_CRT",
    "precision": 3, "tradeable": true, "session_type": 1,
    "min_volume": 0.02, "volume_step": 0.01 } ]
```
Use this to resolve the exact symbol and to read trading constraints:
- `tradeable` must be `true`.
- `session_type` must be `1` (market open) to trade **now**.
- `min_volume` / `volume_step` constrain the order volume.

### Action endpoints (require `TRADING_ENABLED=true`)

#### `POST /purchase` — open a position

Request body (a "prediction"). Send exactly these fields; **unknown extra fields
are rejected** with `400`.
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
  "id_model_properties": "agent"
}
```

Field semantics and **hard rules** (violations are rejected):

| Field | Type | Rule |
| --- | --- | --- |
| `symbol` | string | Must be an exact, tradable, open instrument. |
| `model_setup.model_type` | string | Exactly `"Buy"`, `"Sell"`, or `"NoAction"` (case-sensitive). |
| `preds_proba` | number | Must be **≥ 0.5**, else the order is rejected. |
| `take_profit` | number | **Sign encodes direction:** `≥ 0` for Buy, `< 0` for Sell. Magnitude is a **percentage**. |
| `stop_loss` | number | **Percentage** distance (use a positive value). |
| `allocation` | number | Stored only. **Does not size the order.** |
| others | string/int | Metadata; stored, not used for the decision. |

Sizing: **you cannot set volume.** Every order uses the operator's fixed
`TRADING_VOLUME`. It must satisfy the instrument's `min_volume` and `volume_step`,
or the order is rejected.

SL/TP are computed from the live quote:
- Buy: `tp = ask * (1 + |take_profit|/100)`, `sl = ask * (1 - stop_loss/100)`
- Sell: `tp = bid * (1 - |take_profit|/100)`, `sl = bid * (1 + stop_loss/100)`

Responses:
| Status | Meaning |
| --- | --- |
| `201` | Opened. Body is a TradeResult (see below). |
| `204` | `model_type` was `NoAction` (or logic decided no action). Nothing happened. |
| `400` | Malformed JSON or unknown field. |
| `503` | Trading is disabled (`TRADING_ENABLED=false`). |
| `502` | Execution error (bad proba, sign mismatch, closed market, volume/step, etc.). |

TradeResult:
```json
{ "accepted": true, "external_id": "895633411", "symbol": "ETHEREUM",
  "side": "buy", "volume": 0.02 }
```
Keep `external_id` — it is how you close this position.

#### `POST /close/{id}` — close a position

`{id}` is the `external_id` from `/positions` or from the open TradeResult.
No request body.

Responses:
| Status | Meaning |
| --- | --- |
| `200` | Closed. Body is a TradeResult for the closed position. |
| `404` | No open position with that id. |
| `503` | Trading is disabled. |
| `502` | Close failed. |

```
POST /close/895633411  ->  200  { "accepted": true, "external_id": "895633411", ... }
```

### Error body shape

All error responses are: `{ "error": "<short message>" }`. The status code is the
primary signal; the message is human-oriented.

---

## 4. Recommended agent loop

```
1. GET /status                     → confirm connected + demo + trading_enabled=false.
2. Resolve instrument:
   GET /instruments/{query}        → pick exact `symbol`;
                                      require tradeable==true and session_type==1;
                                      note min_volume / volume_step.
3. GET /quote/{symbol}             → current bid/ask (also confirms market open).
4. Decide: direction (Buy/Sell/NoAction), preds_proba (≥0.5 to act),
   stop_loss% and take_profit% (respect the sign rule).
5. POST /purchase                  → open. On 201, store external_id.
6. Monitor: GET /positions, GET /balance.
7. POST /close/{external_id}       → exit when your logic says so.
```

If you only want to observe, stay on steps 1–3 and 6; those never place orders.

---

## 5. Error handling & behavior rules

- **`503` on a trade call** → trading is disabled by the operator. Do not retry in
  a loop; report that trading must be enabled.
- **`502` on `/purchase`** → your request violated a rule (proba < 0.5,
  take_profit sign wrong for the direction, volume below min/step, market closed,
  or symbol not tradable). Fix the input; do not blindly retry.
- **`503` on `/quote`** → the market for that symbol is closed, or the symbol is
  wrong. Crypto (e.g. `ETHEREUM`, `BCHUSD`) trades 24/7; FX/stocks follow market
  hours. Re-resolve the symbol or pick an open one.
- **`400` on `/purchase`** → your JSON is malformed or has an unknown field. Send
  exactly the documented fields.
- **`404` on `/close`** → the position is already gone (closed or hit SL/TP).
  Re-read `/positions`.
- **Connection refused** → the service is not running; you cannot fix this.

---

## 6. Guardrails you must respect

- **Demo only, but real actions.** Treat opens/closes as consequential; do not spam
  orders. One `/purchase` opens one new position each time — there is no netting.
- **You cannot control size.** Volume is fixed by `TRADING_VOLUME`. Do not assume
  you can vary position size per trade.
- **Never assume you can enable trading or restart the service.** Those are operator
  actions.
- **Exact symbols only.** Always resolve via `/instruments` before quoting/trading;
  guessing symbol names leads to `503`.
- **The API is unofficial and demo-scoped.** It can change or break; handle non-2xx
  responses gracefully and report rather than loop.

---

## 7. Quick reference

| Call | Effect | Trading needed |
| --- | --- | --- |
| `GET /status` | connection/account | no |
| `GET /balance` | balance/equity/margin | no |
| `GET /positions` | open positions | no |
| `GET /quote/{symbol}` | live bid/ask | no |
| `GET /instruments/{query}` | search instruments | no |
| `POST /purchase` | open a position | yes |
| `POST /close/{id}` | close a position | yes |

Side values: `"buy"`, `"sell"`. Money values: floats in the account currency.
Position id (`external_id`): numeric string.
