# Faza 4 — ipax.xtb.com authoritative closed-trade outcome (spike findings)

The xStation CoreAPI does **not** expose an authoritative closed-trade outcome (close price /
profit / close time). The xStation5 web client gets it from a **separate gRPC-Web API at
`https://ipax.xtb.com`**. Captured live (`browser-auth/capture-ipax.mjs`, 2026-07-14).

## Endpoints (Phase 4 target)

Service `pl.xtb.ipax.pub.grpc.portfolioclosedposition.v1.PortfolioClosedPositionService`:

| RPC | Purpose |
|---|---|
| `GetClosedPositions` | authoritative closed-position history (close price, profit, close time) |
| `GetClosedPositionsNetProfit` | aggregate net profit |
| `GetClosedPositionFilters` | available filters (date range, symbol, …) |
| `SubscribeToClosedPositionEvent` | stream of new close events (live reconciliation) |

Auth: `pl.xtb.ipax.pub.grpc.auth.v2.AuthService/CreateAccessToken` mints an ipax access token
(the `GetClosedPositions` request carries a token string in protobuf field 8).

## Protocol

- Transport: **gRPC-Web** over HTTPS POST to `ipax.xtb.com`.
- Content-type: `application/grpc-web-text` (request) / `application/grpc-web-text+proto`
  (response) — the body is **base64** of length-prefixed gRPC frames
  (`[1B flag][4B big-endian length][protobuf message]`; flag `0x80` = trailer).
- Decodable without the `.proto` via protobuf wire-format (field number + wire type).

## Status / blockers

- **Endpoints + encoding: confirmed.** Auth + `GetClosedPositions` request shape partially
  read (field 8 = token/cursor).
- **Response message shape: NOT yet fully known** — the demo account currently has **no
  closed positions** (36-byte empty response), so the position fields (close price/profit/
  time/symbol/volume) can only be mapped from a response that actually contains positions.
- **Auth flow (`CreateAccessToken` input→token): to be reverse-engineered** from the captured
  request/response bodies.

## Why Phase 4 stays deferred

trading_brain is **shadow-only** — there are no real executed trades to reconcile, so ipax has
nothing authoritative to return yet. Building the full gRPC-Web client is only worthwhile once
we execute live (real closed positions to fetch + validate against). This spike re-established
the exact endpoints so the client can be built quickly when the live phase begins.

---

## Re-capture 2026-07-21 — the assumed blocker was wrong

The section above deferred this work on the grounds that the demo account had no closed
positions, so `GetClosedPositions` had nothing to return. The account now HAS one: order
`897936493` (sell GOLD 0.02 @ 4058.02) was opened and closed on 2026-07-21, and the account
balance moved from 50000.00 to 49986.69 RON, so the broker certainly recorded it.

`GetClosedPositions` still returns an **empty message**, and the window it was called with
(2026-06-20 22:00 → 2026-07-21 21:59 UTC) contains the trade. `GetClosedPositionsNetProfit`
over the same window returns literally `\x12\x03RON` — field 2 is the currency and there is
**no profit field at all**, i.e. zero, not -13.31 RON.

So ipax does not hold this trade even though the account balance does. Why is unknown; the
candidates are an indexing delay, or positions opened through the CoreAPI order path not
flowing into the ipax closed-position store the same way the web client's do. Until a
non-empty response exists, the response shape still cannot be mapped — the blocker moved, it
did not clear.

### Decoded since the first spike

- **`grpc-web-text` bodies are base64 TWICE.** The HTTP body is base64 text whose decoding is
  itself the length-prefixed gRPC frames. Decoding once yields ASCII that looks like plausible
  protobuf and decodes to garbage — a convincing false positive worth knowing about.
- **Request shape (`GetClosedPositions`)**: field 1 = range start, field 2 = range end, both
  varint **milliseconds** since epoch; field 4 = page size (observed 20). Field 8 (the token /
  cursor guessed at in the first spike) is ABSENT on a first-page request.
- **`GetClosedPositionsNetProfit`** takes the same field 1/2 range and returns the currency in
  field 2, with the profit omitted when zero (standard protobuf default-omission).
- `SubscribeToClosedPositionEvent` takes an empty request.

### What to try next

1. Re-run the capture some hours after a close, to rule out indexing delay.
2. Close a position from the xStation5 web UI rather than the API, and see whether THAT one
   appears — that would isolate whether the CoreAPI order path is the difference.
3. Until then, realized P&L is available without ipax: the account balance delta across a
   close is exact while at most one position is open at a time.
