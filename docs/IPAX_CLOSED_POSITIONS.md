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
