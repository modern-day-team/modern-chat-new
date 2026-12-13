# ADR-0001: Deployment topology and message delivery semantics

- Status: Accepted (2026-12-13)
- Decision makers: project maintainers
- Related: architecture review "keep the modular monolith" P0-1; design doc §9.5 / §13.28, ops manual §1

## Context

ModernChat is a single-repo modular monolith: one Go binary serves REST, WebSocket, the plugin runtime and the static frontend, with MySQL 8 as primary storage. Three kinds of state live inside the application process, creating a "half-cluster" risk:

| State | Evidence (at `36c0ce6`) | Multi-replica consequence |
|---|---|---|
| WS connections & Hub routing | `ws/outbox.go` `drainOutbox` → `Hub.ToUsers` writes only to local shards; `DispatchNow` likewise | A message sent on instance A reaches only connections on A; users online on B never receive it |
| Presence | `ws/presence.go` `presenceMu[uid%64]` is process-local memory | Each instance sees an incomplete online list |
| Call signaling state | `ws/call.go` call state lives only in Hub memory with TTL | Busy-state checks break across replicas; P2P media itself is unaffected |

`internal/cluster` already has a Redis Pub/Sub bus, but `cluster/event.go` defines only `kick_user` / `kick_session` events (ban and single-device sign-out); it does not carry messages. `message_outbox` is started by `cmd/server/main.go:291` via `RunOutbox(context.Background())`. Multiple replicas can compete to consume it with `SKIP LOCKED`, but each consumer still ends at its own local Hub — producing silent under-delivery: "the message is persisted, yet online users on other replicas never get it".

The review offered two choices: ① commit to a single instance and scale vertically; ② run multiple application replicas with a Redis Streams shared event channel plus externalized presence/call state. The two differ enormously in cost and blast radius, so the topology must be fixed before designing shutdown semantics, plugin jobs, presence and calls.

## Decision

**Adopt choice ①: production supports exactly one application replica.**

1. **Topology**: a single ModernChat process. MySQL 8 and (optional) Redis may be highly available, but the application is not horizontally scaled. When capacity runs out, scale vertically and apply performance work first (auth caching, merged inbox writes, outbox wake-up are already done).
2. **Delivery semantics**, defined in three explicit layers:
   - Core messages: committed in the same transaction as `message_outbox` (`SKIP LOCKED` + exponential backoff + lease reclaim), guaranteeing "persisted, never lost"; online frames are **best-effort** from the local Hub; missed frames are recovered by client `resync` + cursor pagination, deduped by `message.id` / `clientMsgId`. Semantics = **durable DB + best-effort WS + cursor recovery**.
   - Offline Web Push and plugin events: **at-least-once**, each retries independently, no exactly-once claim; consumers must be idempotent.
   - `message_outbox` is a "DB → local Hub" durable bridge, **not** a cross-instance event bus.
3. **No Redis Streams**; do not externalize presence or call state to Redis. Redis keeps only two uses here: shared rate-limit quotas and ban/sign-out kick broadcasts (both harmless under a single instance and preserving an upgrade path).
4. **No sticky routing** at the reverse proxy: with one replica there is nothing to stick to. If multiple replicas are deployed by mistake, docs state clearly that cross-replica message loss is an **unsupported configuration**, not a bug to paper over.
5. **Keep the upgrade boundary**: the neutral `internal/cluster` Event type and the "consumer-defined narrow interface + composition-root wiring" pattern stay. Moving to multi-replica later only needs a Redis Streams pub/sub adapter on the outbox worker plus externalized presence/call state — no change to the public REST/WS contract.

## Rationale

- Target scale is small-to-medium self-hosting (design doc §9.2 targets 10k+ concurrent WS on one machine); vertical scaling suffices, and distributed complexity (ordering, idempotency, shared state, release orchestration) is not worth it.
- Existing message reliability already closes the loop via "transactional outbox + cursor recovery on reconnect"; Streams are only needed for cross-replica delivery, which this decision excludes.
- Consistent with existing docs: README, design doc §9.5 and ops manual §1 already state single-instance; this ADR makes the implicit decision explicit and removes the "half-cluster" ambiguity.
- Preserves the modular monolith and pluggable boundaries, matching the project-group principle that each component can run standalone and integrate via contracts.

## Consequences

**Positive**: simple runtime topology, small failure surface, message order guaranteed by a single process; no Streams consumer groups, cross-instance idempotency or state externalization to maintain; deterministic release and troubleshooting.

**Negative / accepted costs**:
- The application cannot scale horizontally; a single machine and its WS connection count are a hard ceiling. Beyond it, scale vertically or reconsider this ADR.
- An application outage stops both message ingestion and delivery; MySQL/Redis HA does not replace application HA. Rolling releases need graceful shutdown and client reconnect (see the follow-up shutdown/health-check work).
- Presence and call busy state do not cross instances; multi-replica is unsupported.

## Reconsideration triggers

Reopen this ADR and evaluate choice ② (shared event channel + state externalization) if any of the following occurs:
1. Single-machine WS concurrency persistently approaches the design ceiling and vertical scaling is infeasible;
2. Business requires application-level HA (an instance outage must not interrupt online users);
3. Multi-region or active-active deployment is needed.

## Relation to follow-up work

This decision does **not block** the following topology-independent work, which should proceed separately: graceful shutdown (cancellable Context + WaitGroup + lease retention), splitting `/livez` and `/readyz`, Outbox backlog metrics, bounded worker pools and dead-letter records for plugin jobs, splitting frontend monolith modules, and establishing a contract source of truth.

## Verification criteria

- Single instance: messages are persisted without loss, reconnect recovery works, dedup by id — already covered by integration tests.
- Cross-instance message delivery is explicitly **not** offered; acceptance is based on clear documentation and an explicit note/warning for mistaken multi-replica deploys, not on making that path work.
- Any PR introducing a design that depends on cross-instance message delivery must first amend this ADR.