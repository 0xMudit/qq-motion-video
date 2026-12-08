# QQ Motion Video

**A short-form video platform prototype designed toward 1,000,000 concurrent viewers.**

This repository is not a tutorial clone. It is a load-model-first design: every component exists because a
specific number on the capacity sheet forced it to exist. The goal is to answer, with numbers, the question
*"what actually breaks at a million concurrent users, and what do you do about it?"*

> **Status:** A local multipart upload API, persisted metadata, paginated/searchable catalog, bounded restart-safe retries, Prometheus playback/transcode metrics, and asynchronous single-rendition FFmpeg-to-HLS pipeline are implemented. The 1M viewer and throughput figures below are design targets; they have not been measured. Metadata and media use one local disk and are not shared across instances.

> **Engineering docs:** Start at [docs/index.md](docs/index.md) for the end-to-end handbook, capacity model, data strategy, and current implementation boundary. See [Operations](docs/OPERATIONS.md) for API and deployment runbooks.

## Run locally

Requires Go 1.26 or newer and FFmpeg on `PATH` (or set `FFMPEG_PATH`).

```powershell
go run ./cmd/api
```

Run the correctness suite with `go test ./...`.

Or run the API and its FFmpeg worker in a container with a persistent media volume:

```powershell
docker compose up --build
```

Upload a local video. The API returns `202 Accepted`; poll the returned video URL until `state` is `READY`, then open `playback_url` in an HLS-capable player.

```powershell
curl.exe -X POST http://localhost:8080/api/videos `
  -F "caption=My first upload" `
  -F "video=@sample.mp4"
curl.exe http://localhost:8080/api/videos/VIDEO_ID
```

| Endpoint | Purpose |
|---|---|
| `POST /api/videos` | Upload multipart fields `video` and optional `caption`; returns `202` |
| `GET /api/videos/{id}` | Read upload/transcode state and the HLS playback URL when ready |
| `GET /media/{id}/index.m3u8` | Read the HLS playlist for a ready video |
| `GET /media/{id}/segment_00000.ts` | Read an HLS segment |
| `GET /healthz` | Liveness |

Set `MEDIA_DIR` to choose the local media directory. Metadata is atomically replaced in `videos.json`; the server requeues uploads interrupted during processing after restart. This is a single-process local store, not a multi-instance database or durable distributed queue. Vercel can host a web client while the API, worker, and media storage run separately.

### Demo UI and deployment

`web/` is a React + Vite application styled with Tailwind CSS and shadcn/ui components. Run it locally with `cd web && npm ci && npm run dev`; create a production bundle with `npm run build`. The shadcn component source lives in `web/src/components/ui/`. GitHub Pages builds and publishes `web/dist`, while `vercel.json` points Vercel at the same output. Enter the separately hosted API URL in Creator Studio and set `CORS_ALLOWED_ORIGIN` on the API to the exact frontend origin. Run the API and FFmpeg worker together as a long-lived container with a durable volume; store production media in object storage and serve it through a CDN.

### Load scenario

Install k6, upload a short video, wait for `READY`, then load its playlist and HLS segment using the included scenario:

```powershell
$env:PLAYLIST_URL = "http://localhost:8081/media/VIDEO_ID/index.m3u8"
$env:VUS = "25"
$env:DURATION = "30s"
k6 run loadtest/playback.js
```

This measures one local origin and is not a 1M-viewer benchmark. For a meaningful scale result, place a CDN in front of object storage and report cache hit ratio, edge throughput, and origin load.

---

## The target

| Dimension | Target | Why this number |
|---|---|---|
| Concurrent viewers | **1,000,000** | Peak-event load (a single viral clip, or a scheduled premiere) |
| Sustained bitrate served | **2.5 Mbps average** (ABR ladder 400 kbps → 8 Mbps) | 1080p30 baseline with adaptive fallback |
| Edge egress at peak | **~2.5 Tbps** | 1M × 2.5 Mbps — this is a CDN problem, not an app-server problem |
| Feed requests | **20,000 rps** | 1M concurrent × 1 feed refresh / 50s |
| Video uploads | **250,000 / day** (~20/s peak) | 5M DAU, 5% create content |
| Ingest | **~10 TB/day** | 250k × 40 MB average source |
| Transcode load | **25,000 transcode-hours/day** | 250k × 60s × 6 renditions |
| p99 API latency | **< 120 ms** | Excludes segment delivery (CDN) |
| Availability | **99.95%** (≈ 22 min/month) | Above this, the cost curve is no longer SDE-shaped |
| Durability of user data | **Zero loss** post-ack | Uploads acked only after durable replication |

**The single most important architectural fact:** at 2.5 Tbps, the video bytes *never* traverse our compute
plane. Our origin serves under 3% of total egress. The engineering difficulty is therefore concentrated in
three places — **ingest + transcode orchestration**, **the feed/read path**, and **metadata correctness** —
and that is exactly where this design spends its complexity budget.

---

## Features

### V1 — Core loop (in progress)
- [ ] Email/password + OAuth signup, JWT access + rotating refresh tokens
- [x] Local multipart upload with a 200 MiB request limit, SHA-256 source digest, and durable local metadata
- [ ] Resumable multipart upload directly to object storage (pre-signed URLs, no bytes through app tier)
- [ ] Content-addressed dedupe via SHA-256 (re-uploads cost zero storage)
- [x] Async local FFmpeg worker creates a single-rendition HLS playlist and segments
- [ ] Production transcode ladder (360p/480p/720p/1080p), LL-HLS, thumbnails, and sprites
- [ ] Per-title encoding — complexity analysis picks the ladder per video, not one ladder for all
- [ ] Signed CDN playback URLs with short TTL and per-session watermarking
- [ ] Feed: hybrid fan-out (write for normal users, read-time merge for celebrity accounts)
- [ ] Social: follow, like, comment, share, view counting
- [ ] Search over captions/hashtags/creators (OpenSearch)
- [ ] Moderation queue + async NSFW/CSAM classifiers gating publish

### V2 — Scale hardening
- [ ] Multi-region active-active read path, single-writer region per shard
- [ ] Transactional outbox → Kafka for every state change (no dual writes, ever)
- [ ] Idempotent consumers with a dedupe table (effectively-once side effects)
- [ ] Recommendation service: candidate generation (ANN over embeddings) → ranking → business rules
- [ ] Watch-time analytics pipeline into ClickHouse (used to close the recommendation loop)
- [ ] Per-user rate limiting and admission control with priority classes
- [ ] Live "premiere" mode: synchronized release + chat at 1M concurrent
- [ ] Chaos suite: pod kill, network partition, broker loss, DB failover, clock skew

### V3 — Product depth
- [ ] Creator monetization: ad insertion markers, payout ledger (double-entry, ACID)
- [ ] DM / duet / remix graph
- [ ] Multi-CDN steering with real-time QoE telemetry and automatic failover
- [ ] Recommendation A/B experiment framework with guardrail metrics
- [ ] Cold-start serving path (trending + geo-popularity fallback within 200 ms)

---

## Architecture

```mermaid
flowchart TB
    subgraph clients[Clients]
        APP[Mobile / Web]
    end

    subgraph edge[Edge]
        CDN[(Multi-CDN<br/>2.5 Tbps egress)]
        WAF[WAF / DDoS]
    end

    subgraph gateway[Gateway Tier — stateless, Go]
        GW[HTTP + WebSocket Gateway<br/>authN, rate limit, admission control]
    end

    subgraph core[Domain Services — Go]
        AUTH[Identity]
        VIDEO[Video & Upload]
        TX[Transcode Orchestrator]
        FEED[Feed]
        SOCIAL[Social Graph]
        SEARCH[Search]
        MOD[Moderation]
        REC[Recommendation]
        MONEY[Monetization / Ledger]
    end

    subgraph async[Event Plane]
        K[(Kafka / Redpanda)]
        OBX[(Transactional Outbox)]
    end

    subgraph data[Data Plane]
        PG[(PostgreSQL 16<br/>primary + read replicas<br/>hash-partitioned)]
        REDIS[(Redis Cluster<br/>feeds, counters, sessions)]
        OS[(OpenSearch)]
        S3[(Object Storage S3/MinIO)]
        CH[(ClickHouse<br/>watch analytics)]
    end

    subgraph media[Media Plane — autoscaled on queue depth]
        WORK[FFmpeg Workers<br/>spot + reserved mix]
        PACK[HLS Packager]
    end

    APP --> WAF --> CDN
    APP --> WAF --> GW
    CDN --> S3
    GW --> AUTH & VIDEO & FEED & SOCIAL & SEARCH & REC
    VIDEO --> S3
    VIDEO -.outbox.-> K
    K --> TX --> WORK --> PACK --> S3
    K --> MOD & REC & CH
    FEED --> REDIS
    FEED --> PG
    SOCIAL --> PG
    REC --> REDIS
    MONEY --> PG
    SEARCH --> OS
```

### Request path (read)

```mermaid
sequenceDiagram
    participant C as Client
    participant G as Gateway
    participant F as Feed Svc
    participant R as Redis
    participant P as Postgres Replica
    participant CD as CDN

    C->>G: GET /feed?cursor=...
    G->>G: verify JWT, rate-limit, attach trace
    G->>F: GetFeed(user, cursor)
    F->>R: ZRANGE feed:{user} (precomputed, 500 items)
    alt cache hit (>97% of requests)
        R-->>F: ranked video IDs
    else miss
        F->>P: follow graph + recent uploads
        F->>R: SETEX feed:{user} with jittered TTL
    end
    F->>R: MGET video:meta:{id} (batch, single round trip)
    F-->>G: feed payload
    G-->>C: 200 (p99 < 120 ms)
    C->>CD: GET /hls/{video}/{rendition}.m3u8 + segments
    CD-->>C: signed, edge-cached bytes
```

### Upload + transcode path (write)

```mermaid
sequenceDiagram
    participant C as Client
    participant V as Video Svc
    participant S as Object Storage
    participant K as Kafka
    participant T as Transcode
    participant DB as Postgres

    C->>V: POST /videos (size, sha256, duration)
    V->>DB: BEGIN — insert videos row (status=UPLOADING) — COMMIT
    V-->>C: video_id + pre-signed multipart URLs
    C->>S: PUT parts (direct, parallel, resumable)
    C->>V: POST /videos/{id}/complete (part list)
    V->>S: CompleteMultipartUpload + verify checksum
    V->>DB: BEGIN — status=PROCESSING, insert outbox(transcode.requested) — COMMIT
    Note over V,DB: Single transaction. No dual write. No lost jobs.
    DB-->>K: outbox relay publishes
    K->>T: consume (idempotency key = video_id + ladder_version)
    T->>T: analyze complexity → pick ladder → transcode
    T->>S: write renditions + HLS manifests
    T->>DB: BEGIN — status=READY, outbox(video.ready) — COMMIT
    K-->>T: fan-out to followers' feed caches
```

---

## ACID and consistency — where we choose to be strict

A video platform is *mostly* eventually consistent. Treating it as uniformly ACID is how teams buy a
single-primary Postgres and then die at scale. The design is explicit about the split:

| Data | Guarantee | Mechanism | Rationale |
|---|---|---|---|
| Users, identities, credentials | **Strict ACID** | Postgres, unique constraints, `SERIALIZABLE` where needed | Identity fraud is unrecoverable |
| Upload state machine | **Strict ACID** | Single transaction: state + outbox row | A video acked to a user must never vanish |
| Creator payouts / ledger | **Strict ACID** | Double-entry, `SERIALIZABLE`, invariant: `SUM(debits) = SUM(credits)` checked every minute | Money |
| Like / follow edges | **ACID per edge**, counts eventual | Unique index on `(user_id, video_id)`; denormalized count reconciled by a sweeper | "Did I like it" must be exact; "1.2M likes" may lag 2s |
| View count | **Approximate** | Redis `INCR` + batched flush + HyperLogLog for uniques | ±2% is invisible; exact counting is a self-DoS |
| Feed content | **Eventual (< 5s)** | Async fan-out via Kafka | Deliberate |
| Search index | **Eventual (< 10s)** | Kafka → OpenSearch | Deliberate |
| Video bytes | **Durable** | S3 with versioning + cross-region replication | Never lose a creator's upload |

**The rule:** *exact where it is identity, ownership, or money; eventually consistent where it is social
proof or discovery.* Every deviation from strict ACID is written down with an accepted staleness bound.

### Preventing the classic failures

- **Dual-write bug** (DB write succeeds, Kafka publish fails → lost transcode job): eliminated by the
  transactional outbox. The event is written *in the same transaction* as the state change.
- **Duplicate side effects** (retry creates two transcodes): consumers are idempotent, deduping on
  `(topic, partition, offset)` plus a business key.
- **Double-like**: unique index, `ON CONFLICT DO NOTHING`.
- **Count drift**: periodic reconciliation job recomputes counts from the source-of-truth edge table and
  emits a correction event only when the delta exceeds a threshold.
- **Lost progress on reconnect**: uploads are resumable by part list, not by session.

---

## The hard problems

Each row is a failure mode that has taken down real platforms at this scale, and the specific defense.

| # | Problem | What actually happens at scale | Defense |
|---|---|---|---|
| 1 | **Thundering herd on a viral video** | One clip goes trending; 200k clients request the same key in 50 ms; Redis CPU pins, then Postgres falls over | `singleflight` request coalescing per key, stale-while-revalidate, jittered TTLs, negative caching |
| 2 | **Cache stampede after a Redis node dies** | Failover triggers full recompute; recompute traffic > steady-state traffic | Consistent hashing with bounded load (Redis Cluster + client-side ring), per-key coalescing, warm standby replicas |
| 3 | **Feed fan-out storm** | A celebrity with 40M followers posts; 40M cache writes | Hybrid fan-out: write-fan-out under a follower threshold, read-time merge above it |
| 4 | **Transcode backlog** | One region's queue depth explodes during prime time; SLAs blow | Autoscale on **queue depth and age**, not CPU; priority queue (small creators first? no — *paid/premiere* first); spot + reserved mix; per-title encoding to cut cost 20–40% |
| 5 | **Hot partition** | `videos` table gets one row hammered; a single Postgres shard saturates | Hash-partition by `video_id`; hot-object cache; separate read replicas for feed vs. profile queries |
| 6 | **Connection storm after deploy** | 1M WebSocket clients reconnect simultaneously | Exponential backoff with full jitter, connection draining with 5% rolling batch, resume tokens so clients reattach instead of re-auth |
| 7 | **Cascading failure** | Recommendation service slows → feed blocks → gateway goroutines exhaust → total outage | Per-dependency circuit breakers, aggressive timeouts, bulkheads, **degrade to trending** instead of erroring |
| 8 | **DB connection exhaustion** | Every pod opens 50 conns; 400 pods = 20,000 conns; Postgres dies at ~500 | PgBouncer in transaction mode, bounded per-service pools, and most reads never reach Postgres at all |
| 9 | **Write amplification on counters** | Every view updates a row; 20k writes/s to one table | In-memory aggregation, batched flushes every N seconds, HyperLogLog for uniques |
| 10 | **Republish storms** | Late-arriving segments → players re-request manifests → CDN miss spike | Long-lived signed URLs, immutable segment paths, `Cache-Control: immutable` |
| 11 | **Moderation race** | Video published before the classifier finishes; illegal content serves for 30 s | Gate `status=READY` on moderation verdict; quarantine state; fail-closed for high-risk categories |
| 12 | **Clock skew** | Two regions disagree on ordering; "newest" feeds flicker | Monotonic sequence numbers from the writer, not wall-clock timestamps, for ordering |
| 13 | **Migration at 1M users** | `ALTER TABLE` locks the hottest table for 40 s | Expand/contract migrations only, `NOT VALID` constraints then `VALIDATE`, online backfills via outbox |
| 14 | **Cost explosion** | 2.5 Tbps from your own origin would be ~$1M/month | Multi-CDN with QoE-based steering, 30-day hot tier / archive tier in object storage, per-title encoding |
| 15 | **Retry amplification** | Client retries on timeout, doubling load on an already-struggling service | Server-side idempotency keys + client backoff budgets + load shedding with `429 + Retry-After` |

---

## Scaling plan by phase

The system is designed to be *provably* scalable, so each phase has a concrete bottleneck and a concrete fix.

| Phase | Concurrency | Bottleneck | Move |
|---|---|---|---|
| **P0** | 10k | Single Postgres | Add read replicas, Redis for feeds, CDN for media |
| **P1** | 100k | Feed compute + DB conns | Precompute feeds, PgBouncer, partition large tables, Kafka for async work |
| **P2** | 400k | Single-region egress + write primary | Multi-region read replicas, per-region caches, shard by `user_id` |
| **P3** | **1M** | Hot keys, fan-out, transcode cost, origin egress | Hybrid fan-out, multi-CDN, spot transcode fleet, ClickHouse offload, per-shard single-writer |

### Capacity math (so the numbers are not hand-waving)

- **Edge egress:** 1M × 2.5 Mbps = 2.5 Tbps. Served by ≥2 CDNs at 60/40 split with QoE steering.
- **Origin egress:** ~2% miss ratio × 2.5 Tbps ≈ 50 Gbps. Still large → hot-object tier in front of origin.
- **Gateway fleet:** 1M WebSocket/HTTP conns at ~40 KB/conn ≈ 40 GB RAM; Go's netpoller handles ~100k idle
  conns/core, so ~16 cores of *headroom* plus fan-out — provisioned as ~60 pods at 20k conns each for blast-radius control.
- **Feed QPS:** 20k rps × 97% cache hit = 600 rps to Postgres → comfortably one replica per region.
- **Transcode:** 25,000 transcode-hours/day ÷ (4× realtime per vCPU) ≈ 260 sustained vCPU → 1,000 vCPU peak with spot.
- **Storage growth:** 10 TB/day ingest × 6 renditions ≈ 60 TB/day written, ~55 TB/day after dedupe and
  archive-tiering to cold storage after 30 days.

---

## SLOs

| Service | SLI | Target |
|---|---|---|
| Gateway | p99 request latency | < 120 ms |
| Feed | availability | 99.95% |
| Playback start | p95 time-to-first-frame | < 800 ms |
| Upload | success rate | ≥ 99.9% |
| Transcode | p95 time-to-READY | < 4 min for ≤ 60 s source |
| Consistency | lag for social events | < 5 s p99 |

Error budget policy: if 50% of a service's monthly budget is burned in a week, feature work for that
service pauses until it is back inside.

---

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| Language | **Go 1.22+** | Cheap goroutines, excellent netpoller, predictable p99, single static binary |
| API | REST + gRPC internal, WebSocket for live | gRPC for typed internal contracts; REST for public simplicity |
| Primary DB | **PostgreSQL 16** | Real ACID, `SERIALIZABLE`, strong partitioning, mature replication |
| Cache | **Redis 7 Cluster** | Sub-ms reads, sorted sets for feeds, pub/sub for presence |
| Events | **Kafka / Redpanda** | Durable log, replay for recovery, outbox target |
| Object storage | **S3 / MinIO (local)** | Infinite durable bytes, presigned uploads, lifecycle tiering |
| Search | **OpenSearch** | Text + hashtag + creator search |
| Analytics | **ClickHouse** | Watch-time at billion-event scale, feeds recommendations |
| Media | **FFmpeg + HLS / LL-HLS** | Industry-standard ladder and packaging |
| Observability | OpenTelemetry, Prometheus, Grafana, Tempo, Loki | Trace-first; every request carries correlation ID |
| Local dev | Docker Compose | One command, no cloud account needed |

### Decision records (ADR summary)

| Decision | Alternative rejected | Reason |
|---|---|---|
| Postgres, not DynamoDB | DynamoDB | We need joins for the social graph and real transactions for payouts |
| Kafka, not direct HTTP fan-out | Synchronous service calls | Replayability is the recovery story; a lost event must be re-derivable |
| Outbox, not dual writes | "Just publish after commit" | Dual writes lose events under exactly the conditions that matter |
| Precomputed feeds in Redis | Compute on read | 20k rps × graph traversal is unaffordable |
| Hybrid fan-out | Pure fan-out-on-write | 40M-follower accounts make write fan-out impossible |
| Single Go monolith → split services | Microservices from day one | Premature distribution multiplies failure modes before you have traffic |

---

## Repository layout (planned)

```
qq-motion-video/
├── cmd/                     # service entrypoints
│   ├── gateway/             # HTTP + WS edge
│   ├── video/               # upload + metadata
│   ├── transcode/           # orchestrator
│   ├── feed/                # fan-out + read path
│   └── worker/              # FFmpeg workers
├── internal/
│   ├── auth/  video/  feed/  social/  search/  money/
│   ├── outbox/              # transactional outbox + relay
│   ├── platform/            # db, redis, kafka, obs, config
│   └── domain/              # pure domain types + invariants
├── migrations/              # expand/contract, forward-only
├── deploy/                  # compose, k8s manifests, helm
├── loadtest/                # k6 scenarios that reproduce each failure mode
├── docs/
│   ├── ARCHITECTURE.md      # deep design, data model, sequences
│   └── adr/                 # one file per decision
└── README.md
```

---

## Roadmap

| Milestone | Deliverable | Definition of done |
|---|---|---|
| M0 | Skeleton + Docker Compose + CI | `make up` runs Postgres/Redis/Kafka/MinIO; CI green |
| M1 | Auth + upload + transcode → playable video | Upload from a client, watch it back via HLS |
| M2 | Feed + social + search | Follow a creator, see their posts, search by hashtag |
| M3 | Outbox + idempotency + reconciliation | Kill the app mid-transaction; zero lost events under chaos test |
| M4 | Load test to 100k concurrent | k6 report, p99 within SLO, no error-rate cliff |
| M5 | Multi-region + multi-CDN simulation | Region failover with < 30 s degraded window |
| M6 | 1M concurrent replay | Documented capacity report with measured numbers |

---

## What this project demonstrates

- Design under an explicit load model rather than vibes
- Correct use of ACID vs. eventual consistency, with written staleness bounds
- Transactional outbox, idempotent consumers, reconciliation — the boring parts that separate a demo from a system
- Media pipeline economics: per-title encoding, spot fleets, multi-CDN
- Failure-mode-first thinking: every feature row has a matching row in the hard-problems table

---

## License

MIT
