# Routing, affinity, and half-flow safeguards

This page defines the wire-protocol rules for routing client requests across
multiple `fs-relay` backends. Like [`docs/limits.md`](limits.md), these rules
are planned protocol safeguards, not arbitrary caps.

## Core principles

1. **No long-lived hard stickiness.**
   Do not pin a client or a session to one backend for its lifetime. Normal
   traffic must spread across all healthy backends.
2. **Server-controlled affinity only.**
   When two requests must land on the same backend, the server or router
   decides that binding. A client must never choose which backend handles its
   requests.
3. **Correctness only.**
   Apply same-backend routing only when the protocol requires it for
   correctness (for example, pairing a raw transfer socket with the backend
   that holds its open file handle). Never use stickiness as a substitute for
   load distribution.
4. **Short continuation windows.**
   When step 1 of a multi-step flow lands on a backend, the window for step 2
   to reach that same backend must be short. When the window expires, the
   binding is removed.
5. **Fixed per-client budget on in-transit half-flows.**
   An in-transit half-flow is a flow where step 1 has started on a backend
   and step 2 has not yet completed. The router enforces a small, fixed
   per-client budget on concurrent in-transit half-flows.
6. **Penalize excess half-flows with `429 Too Many Requests`.**
   If a client exceeds its half-flow budget, the router refuses new half-flow
   starts with HTTP `429 Too Many Requests` ("too many in-transit
   half-flows"). A well-behaving client completes each flow right away and
   never sees this error.
7. **DoS protection by design.**
   Because backend choice is server-controlled, windows are short, and
   in-transit half-flows are budgeted, a faulty or hostile client cannot pin
   load onto a backend of its choice or exhaust one backend with half-open
   flows.

## Use of server-signed client IDs

`fs-relay` already issues server-signed, server-controlled client IDs
(`<uuidv7>.<hmac>`).

- Clients cannot forge or pick a backend inside this ID.
- When a protocol flow requires a follow-up request to reach the same backend,
  the client presents the server-signed ID (or a short-lived server-signed
  flow token) on the follow-up request.
- The router verifies the signature and routes the follow-up only if an
  unexpired server-created binding exists for it.
- Once the follow-up completes, or the short window expires, the half-flow
  slot is freed.

## Classification of routes

| Route / flow | Routing rule | Reason |
|---|---|---|
| `GET`/`HEAD /http/{ns}/{path...}` | Per-request round-robin / least-inflight with retry | Path-based and stateless; no affinity needed |
| New `GET /ws/{ns}` or `POST /fs/{ns}` (`join`) | Router picks next healthy backend; opens short-window half-flow slot | Client cannot choose backend; new mounts spread across healthy backends |
| Reconnect `GET /ws/{ns}` or `POST /fs/{ns}` (`join`) with signed client ID | Reattaches to same backend within grace window; returns `503` while backend is in cooldown and `410` after binding expires on multi-backend | Preserves cooldown recovery while preventing silent cross-backend inode mismatch |
| `GET /raw/{ns}` with server-signed `Fsr-Client` | Verified against active server-created binding within short window; frees half-flow slot on attach | Required for `Fh`/`Ino` correctness only; no IP stickiness |
| `GET /raw/{ns}` without valid binding (multi-backend) | Refused (`501` if header missing, `400`/`409` if expired/invalid) | Prevents cross-backend `Fh` mismatch; client falls back to main connection |
| Excess uncompleted half-flows | Refused with `429 Too Many Requests` | Fixed per-client safeguard against half-flow DoS |
