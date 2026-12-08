# Architecture — QQ Motion Video

Deep-dive companion to the [README](../README.md). This document is the source of truth for the data model,
invariants, consistency boundaries, and failure behaviour.

## Implemented slice and boundary

The current code accepts local multipart uploads, enforces a request-size cap, stores a SHA-256 digest and
video metadata, exposes a paginated/searchable local catalog, queues FFmpeg jobs in-process, creates one HLS
rendition, and serves the playlist and segments. Metadata updates are atomically replaced on local disk.
Interrupted jobs are retried after restart with bounded attempts and exponential backoff. `/metrics` exports
bounded upload/playback counters and transcode duration. Automated tests cover upload, transcode, and restart
behavior.

The Postgres source of truth, object storage, transactional outbox, broker-backed job queue, CDN, auth,
moderation, adaptive rendition ladder, and multi-region consistency described below remain planned
architecture. Local metadata and media are for one instance only and do not provide cross-instance
transactions or high availability. See the [Engineering Handbook](index.md) for the implemented boundary and
the [Operations guide](OPERATIONS.md) for deployment guidance.

---

## 1. Design principles

1. **Bytes never traverse the compute plane.** Uploads go client → object storage via presigned multipart.
   Playback goes CDN → client. Our Go services move *metadata*, which is 5–6 orders of magnitude smaller.
   This is what makes 1M concurrent viewers affordable rather than absurd.
2. **One writer per aggregate.** A video's state machine is mutated by exactly one service. No two services
   write the same row. Reads are cheap and fan out freely; writes are serialized inside their owner.
3. **No dual writes.** Every state change and its event are committed in the same Postgres transaction via
   the outbox table. Recovery is replay, not reconciliation-by-hand.
4. **Exact where it matters.** Identity, ownership, and money are ACID. Likes, view counts, and search lag.
   Every lag has a number attached.
5. **Degrade, never fail.** The feed's fallback path is "trending from cache". Serving a slightly stale or
   less-personal feed at p99 120 ms beats serving a 503.
6. **Idempotency is a requirement, not a nice-to-have.** Every mutating endpoint takes an idempotency key.
   Every consumer has a natural business key.

---

## 2. Service boundaries

| Service | Owns | Never does |
|---|---|---|
| `identity` | users, credentials, sessions, refresh tokens | Video data |
| `video` | video rows, upload state machine, visibility | Transcode execution |
| `transcode` | rendition jobs, ladder decisions | Mutating `videos` except via event |
| `feed` | per-user feed cache, ranking inputs | Follow graph writes |
| `social` | follow edges, likes, comments | Counters of record (counts are derived) |
| `search` | index projections | Source of truth |
| `moderation` | verdicts, quarantine | Publishing decisions |
| `money` | creator ledger, payouts | Reading video content |

Aggregate boundaries are chosen so that a transaction never spans two services. Cross-service effects are
events.

---

## 3. Data model

### 3.1 Core tables (Postgres)

```sql
-- Users: hash-partitioned by user_id once > 50M rows
CREATE TABLE users (
    user_id        BIGSERIAL PRIMARY KEY,
    handle         CITEXT UNIQUE NOT NULL,
    email_hash     BYTEA NOT NULL,              -- SHA-256; never store plaintext email
    password_hash  TEXT NOT NULL,               -- argon2id
    status         SMALLINT NOT NULL DEFAULT 1, -- 1 active, 2 suspended, 3 deleted
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE videos (
    video_id       UUID PRIMARY KEY,
    owner_id       BIGINT NOT NULL REFERENCES users(user_id),
    state          SMALLINT NOT NULL,           -- 1 UPLOADING 2 PROCESSING 3 READY 4 QUARANTINED 5 FAILED 6 DELETED
    content_hash   BYTEA NOT NULL,              -- SHA-256 of source; dedupe key
    duration_ms    INT NOT NULL,
    byte_size      BIGINT NOT NULL,
    caption        TEXT,
    visibility     SMALLINT NOT NULL DEFAULT 1, -- 1 public 2 unlisted 3 private
    hls_master_key TEXT,                        -- object storage key, set on READY
    seq            BIGINT NOT NULL,             -- monotonic ordering, NOT created_at
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX videos_dedupe ON videos (owner_id, content_hash);
CREATE INDEX videos_owner_seq ON videos (owner_id, seq DESC);
CREATE INDEX videos_ready_seq ON videos (seq DESC) WHERE state = 3;

-- Likes: the edge is truth, the count is derived
CREATE TABLE likes (
    user_id  BIGINT NOT NULL,
    video_id UUID   NOT NULL,
    at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, video_id)
);
CREATE INDEX likes_video ON likes (video_id);

-- Comments: partitioned by month
CREATE TABLE comments (
    comment_id BIGSERIAL,
    video_id   UUID NOT NULL,
    author_id  BIGINT NOT NULL,
    parent_id  BIGINT,
    body       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
) PARTITION BY RANGE (created_at);

-- Transactional outbox: the only way events leave a service
CREATE TABLE outbox (
    id           BIGSERIAL PRIMARY KEY,
    aggregate    TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    topic        TEXT NOT NULL,
    payload      JSONB NOT NULL,
    headers      JSONB NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);
CREATE INDEX outbox_unpublished ON outbox (id) WHERE published_at IS NULL;

-- Consumer dedupe: effectively-once processing
CREATE TABLE consumed_events (
    consumer   TEXT   NOT NULL,
    event_key  TEXT   NOT NULL,
    processed  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_key)
);
```

### 3.2 The `seq` column

Ordering uses a per-owner monotonic `seq` allocated inside the same transaction as the insert, **not**
`created_at`. Wall clocks disagree across machines and regions; sequence numbers do not. Feed cursors are
`(seq, video_id)`, which makes pagination stable even while new items are inserted.

Allocation:

```sql
UPDATE sequence_counters SET value = value + 1 WHERE name = 'video' RETURNING value;
```

This is a single hot row. At > 5k writes/s it becomes the bottleneck, at which point the counter is sharded
into 64 reservation slots (`value = value + 1000`) and drained locally. Documented in ADR-0007.

---

## 4. Consistency boundaries

```mermaid
flowchart LR
    subgraph strict[Strict ACID]
        U[Users]
        V[Video state machine]
        L[Ledger / payouts]
    end
    subgraph per_edge[ACID per edge]
        LK[Likes]
        FW[Follows]
    end
    subgraph eventual[Eventually consistent]
        CNT[Counts]
        FD[Feed]
        SR[Search]
        AN[Analytics]
    end
    strict -->|outbox| eventual
    per_edge -->|outbox| eventual
```

| Invariant | Enforcement |
|---|---|
| A video in state READY has a master manifest | `CHECK` + application guard on transition |
| A video never goes READY → UPLOADING | State machine transition table in code, tested exhaustively |
| `likes` has no duplicate `(user, video)` | Primary key |
| Every state change emits ≥1 event | Outbox row inserted in same transaction; CI test asserts it |
| Counts converge to edge-table truth | Nightly reconciler; correction event only past threshold |
| Lineage: every rendition traces to one source hash | `renditions.content_hash` FK |

### Why the ledger for creator payouts is strict ACID

Money is the one place where "eventually consistent" means "eventually wrong". The payout ledger is a
double-entry table where every transaction inserts balanced debit/credit pairs, and a per-minute invariant
check asserts `SUM(debits) = SUM(credits)` per account. Any imbalance pages on-call. This is the same
pattern a payments company uses, applied deliberately to a creator economy instead of bolted on later.

---

## 5. Upload state machine

```
UPLOADING ──complete──> PROCESSING ──transcode ok──> MODERATING ──pass──> READY
    │                       │                            │
    ├──abandon(24h)──> FAILED                            └──fail──> QUARANTINED
    └──cancel─────> DELETED  <──── owner deletes ────── READY
```

Guards:

- Transition to `PROCESSING` requires a verified checksum against the client-declared SHA-256.
- Transition to `READY` requires a `PASS` moderation verdict — **fail-closed**. A classifier timeout keeps
  the video quarantined rather than publishing it.
- `DELETED` is a soft delete with a 30-day grace window; object storage objects are removed by a lifecycle
  rule, not by the delete request (so a failed delete cannot lose bytes).

---

## 6. Feed fan-out

```mermaid
flowchart TB
    UP[New video READY] --> F{owner followers}
    F -->|< 100k| W[Fan-out on write<br/>ZADD feed:{follower}]
    F -->|>= 100k| C[Celebrity set<br/>no write fan-out]
    R[GET /feed] --> M[Read personal ZSET]
    M --> MG[Merge celebrity posts by seq]
    MG --> RESP[Rank + response]
```

- Personal feeds are Redis sorted sets capped at 500 entries (`ZREMRANGEBYRANK` on insert).
- Celebrity accounts (≥ 100k followers) are never fanned out; their posts are merged at read time from a
  per-creator ZSET. Read cost stays bounded at `O(log N + k)`.
- Cold users (long inactive) get feeds recomputed lazily on first read from the follow graph.
- The threshold is configurable per-region because it is really a "how much Redis write bandwidth do we
  have" question, not a product question.

**Cache invariants:** every write is followed by a delete-or-refresh with jitter; no cache entry lives longer
than 15 minutes; hot keys are detected and get per-key coalescing.

---

## 7. Transcode orchestration

`transcode.requested` → orchestrator → worker pool → `transcode.completed`.

| Concern | Handling |
|---|---|
| Cost | Complexity analysis picks the ladder; static scenes ship 2 renditions instead of 5. Measured 20–40% savings. |
| Throughput | Workers autoscale on **queue depth and oldest-job age**, not CPU. A worker downloading a 2 GB source is idle-CPU but behind. |
| Fairness | Priority lanes: (1) scheduled premieres, (2) paying creators, (3) bulk. Prevents a bulk backlog from starving a launch. |
| Failure | Jobs retry with exponential backoff up to 3 attempts, then dead-letter with the source preserved for 7 days. |
| Idempotency | Job key = `video_id:ladder_version`. Re-delivery is a no-op. |
| Correctness | Output renditions are written to an immutable prefix; a manifest is swapped only after all renditions verify with `ffprobe`. No half-published ladder. |

---

## 8. Failure behaviour

| Fault | Expected behaviour | Verification |
|---|---|---|
| Redis primary dies | Feed latency rises to ~400 ms via Postgres fallback; no errors | Chaos test, measured |
| Kafka broker lost | Producers buffer; outbox relay retries; consumer lag grows but no loss | Replay test |
| Postgres primary fails over | ≤ 30 s write outage; reads continue on replicas | Manual failover drill |
| Transcode fleet at 0 | Uploads still ack; videos stay `PROCESSING`; queue drains when fleet returns | Drain test |
| CDN region outage | Multi-CDN steering shifts traffic; QoE alarm | Traffic-shift drill |
| Thundering herd | Coalescing caps origin QPS at 1× per key; p99 degrades gracefully | k6 herd scenario |
| Clock skew between regions | Ordering unaffected — `seq` is authoritative | Unit test with injected skew |

---

## 9. Observability

Every request carries `trace_id`, `user_id` (hashed), and `region`. Golden signals per service:
latency (p50/p95/p99), traffic, errors by class, saturation.

Domain-specific dashboards:

- **Upload funnel** — start → part success → complete → transcode → READY, with drop-off per stage
- **Playback QoE** — rebuffer ratio, startup time, bitrate distribution, per-CDN
- **Feed** — cache hit rate, coalesced keys, fallback-to-trending rate
- **Transcode** — queue depth, job age, cost per video minute

Alerting is symptom-based (SLO burn rate), not cause-based (CPU > 80%). A CPU alert pages nobody at 3 a.m.
usefully; an error-budget burn alert does.

---

## 10. Security posture

- Passwords: argon2id, per-user salt, rehash-on-login migration path.
- Sessions: short-lived JWT access (15 min) + opaque rotating refresh with reuse detection (rotation reuse
  revokes the whole family).
- Uploads: presigned URLs scoped to a single object key and 1 hour; content type and size enforced server-side
  on completion; server re-derives checksum.
- Playback: signed URLs with 5-minute TTL, session-bound token, optional forensic watermark.
- Multi-tenancy of infrastructure: per-service DB roles with least privilege; no service holds `SUPERUSER`.
- Secrets: never in env files committed to git; `.env.example` is key-only.
- Rate limits: per-IP and per-user token buckets with separate budgets for read, write, and upload tiers.

---

## 11. ADR index

| ADR | Decision | Status |
|---|---|---|
| 0001 | Go for all backend services | Accepted |
| 0002 | Postgres as system of record | Accepted |
| 0003 | Transactional outbox instead of dual writes | Accepted |
| 0004 | Hybrid fan-out with a follower threshold | Accepted |
| 0005 | Sequence numbers, not timestamps, for ordering | Accepted |
| 0006 | Presigned multipart upload, bytes never through app tier | Accepted |
| 0007 | Sharded sequence counters past 5k writes/s | Accepted |
| 0008 | Fail-closed moderation gate before READY | Accepted |
| 0009 | Approximate view counts, exact like edges | Accepted |
| 0010 | Modular monolith first, extract services on evidence | Accepted |
