# trading_hands — User Manual

A practical, step-by-step guide to operating `trading_hands` by hand. This is the
operator's guide; for the technical/developer overview see [README.md](README.md).

`trading_hands` is a small local service that lets you read your XTB **demo**
account and open/close positions through simple HTTP calls. It only ever talks to
the XTB **demo** environment — the money is virtual — but the actions are real
trades against that demo account.

---

## 1. One-time setup

You only do this once.

1. **Create the config file** and fill in your values:
   ```bash
   cp config/.env.template config/.env
   ```
   Edit `config/.env` and set your XTB **demo** login (`XTB_EMAIL`,
   `XTB_PASSWORD`, `XTB_ACCOUNT_NUMBER`) and the PostgreSQL values. Leave
   `TRADING_ENABLED=false` for now (safe, read-only).

2. **Start the database** (PostgreSQL runs in Docker):
   ```bash
   docker compose --env-file config/.env up -d db
   ```

3. **Install the browser helper** (one time):
   ```bash
   cd browser-auth
   npm ci --ignore-scripts
   npm run install-browser
   ```

---

## 2. Starting the tool

From the `browser-auth/` folder:

```bash
npm start
```

What happens: a headless browser logs into xStation5 with your credentials, grabs
a login ticket, and starts the local server. **The login is retried automatically**
(XTB's anti-bot layer often rejects the first attempt) — seeing a couple of retries
in the log is normal. Wait until you see:

```
Starting HTTP server  address=127.0.0.1:4000
```

The tool is now running and listening on `http://127.0.0.1:4000`.

To **stop it**, press `Ctrl+C` in that terminal (it shuts down cleanly).

> Tip: for a quick "does login work?" check without the database or any trading,
> run `npm run probe` instead. It should print `SUCCESS: demo CoreAPI
> authentication completed`.

---

## 3. Reading your account (safe, always available)

These are read-only and work even with `TRADING_ENABLED=false`.

```bash
# Is it connected? Which account?
curl -s http://127.0.0.1:4000/status

# Balance / equity / free margin
curl -s http://127.0.0.1:4000/balance

# Open positions
curl -s http://127.0.0.1:4000/positions

# Live price for an exact symbol
curl -s http://127.0.0.1:4000/quote/ETHEREUM

# Search instruments (find exact symbol names)
curl -s http://127.0.0.1:4000/instruments/ethereum
```

Use `/instruments/{query}` first to find the **exact** symbol name — `/quote` and
trading need an exact match (e.g. `ETHEREUM`, `BCHUSD`, `EURUSD`).

---

## 4. Turning trading ON

By default the tool refuses to place any order. To allow trading:

1. Edit `config/.env` and set:
   ```
   TRADING_ENABLED=true
   TRADING_VOLUME=0.02      # the size used for EVERY order
   ```
2. **Restart** the tool (`Ctrl+C`, then `npm start` again).

> ⚠️ Every order uses `TRADING_VOLUME` — the same size each time. Make sure it
> satisfies the instrument's minimum/step (check `/instruments/{query}`:
> `min_volume` and `volume_step`).

---

## 5. Opening a position

Send a "prediction" to `/purchase`. Example — buy `ETHEREUM` with 2% stop-loss and
2% take-profit:

```bash
curl -s -X POST http://127.0.0.1:4000/purchase \
  -H 'Content-Type: application/json' \
  -d '{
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
    "id_model_properties": "manual"
  }'
```

Rules to remember:

- `model_type` is `"Buy"`, `"Sell"`, or `"NoAction"` (exact spelling).
- For a **Buy**, `take_profit` must be **≥ 0**; for a **Sell**, it must be
  **negative** (e.g. `-2`).
- `preds_proba` must be at least `0.5`.
- `stop_loss` / `take_profit` are **percentages** (2 = 2%).

A success looks like:

```json
{"accepted":true,"external_id":"895633411","symbol":"ETHEREUM","side":"buy","volume":0.02}
```

The `external_id` is the position id — you need it to close the position.

---

## 6. Closing a position

Find the position id with `/positions`, then close it:

```bash
curl -s http://127.0.0.1:4000/positions            # copy the "external_id"
curl -s -X POST http://127.0.0.1:4000/close/895633411
```

A success returns `{"accepted":true,...}` and the position disappears from
`/positions`.

---

## 7. Troubleshooting

| Symptom | What it means / what to do |
| --- | --- |
| `FAILED: browser authentication timed out` on **every** retry | XTB is rate-limiting you after too many logins in a short time. **Wait a few minutes** and try again; don't hammer it. |
| A few login retries, then it works | Normal — XTB's anti-bot warm-up. Nothing to do. |
| `Quote unavailable (market may be closed)` | That market is closed right now. Crypto (e.g. `ETHEREUM`, `BCHUSD`) trades 24/7; FX/stocks follow market hours. |
| `503` / "trading is disabled" on `/purchase` or `/close` | `TRADING_ENABLED` is not `true`. Set it and restart. |
| Database connection errors on startup | The DB isn't running. Run `docker compose --env-file config/.env up -d db`. |
| `404` on `/close/{id}` | No open position with that id — re-check `/positions`. |
| `2FA_REQUIRED` in the log | The account has two-factor login enabled; this flow does not support it. |

---

## 8. Safety reminders

- **It's demo money, but real actions.** Orders and closes actually execute on the
  XTB demo account. Keep an eye on `/positions`.
- **This tool never trades on a real account** — it is hard-locked to the demo
  environment.
- **It relies on unofficial XTB internals**, which can break at any time. Treat it
  as a learning/experimentation tool, not a dependable production system.
- **Turn trading back off** (`TRADING_ENABLED=false`) when you're done experimenting
  if you want to be sure nothing places orders.

## Running the stack with Docker Compose

The service reads its configuration from `config/.env`, so pass it explicitly:

```bash
sudo docker compose --env-file config/.env up -d     # start
sudo docker compose --env-file config/.env ps        # status
sudo docker compose --env-file config/.env logs -f   # follow logs
sudo docker compose --env-file config/.env down      # stop
```
