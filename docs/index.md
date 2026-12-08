# QQ Motion · Engineering Handbook

<p align="center"><strong>One media graph. Three planes. A path from local prototype to global playback.</strong></p>

| [Architecture](ARCHITECTURE.md) | [Operations](OPERATIONS.md) | [Supabase setup](SUPABASE_SETUP.md) | [README](../README.md) | [Open roadmap issue](https://github.com/0xMudit/qq-motion-video/issues/1) |
|:--|:--|:--|:--|

## Start here

QQ Motion is a streaming platform portfolio project inspired by Prime Video and Netflix. Its engineering story is the separation of metadata, asynchronous processing, and media delivery. The current Go service provides a working single-node upload/transcode/catalog prototype. The scale architecture below explains the systems needed to move from that prototype to a measured one-million-viewer service.

```mermaid
flowchart LR
  Browser -->|metadata, auth, signed upload| API[Go API]
  Browser -->|video bytes| Object[(S3-compatible object storage)]
  API --> DB[(Postgres: ownership + state)]
  DB --> Outbox[Transactional outbox]
  Outbox --> Queue[(Durable queue)]
  Queue --> Workers[Autoscaled FFmpeg workers]
  Workers --> Object
  Browser --> CDN[Multi-CDN / edge cache]
  CDN --> Object
  API --> Metrics[Prometheus / traces]
```

## What is real today

- Go HTTP API accepts bounded multipart uploads and records a SHA-256 digest.
- A local metadata catalog supports `GET /api/videos?search=&limit=&offset=` and `GET /api/videos/{id}`.
- FFmpeg produces an HLS playlist and segments; interrupted local jobs are recovered after process restart, with bounded retry and exponential backoff.
- Playback event counters and transcode duration are exported from `/metrics`.
- React/Vite frontend uses Tailwind and shadcn/ui; Vercel or GitHub Pages serves the static UI.

## Deliberate production boundary

The current upload, metadata file, and worker queue share a local volume and one API process. It is **not** multi-instance safe and does not yet include S3 presigned upload, Postgres/outbox, broker-backed workers, multi-rendition HLS, account auth/quotas, or a CDN integration. Those are the next production milestones, not claims about the current deployment. A one-million-viewer target is a capacity-design objective, not a measured result.

## End-to-end request stories

### Catalog and discovery

1. Client calls `GET /api/videos?search=signal&limit=24&offset=0`.
2. API applies a bounded page size and returns `{ videos, total, limit, offset }` ordered newest first.
3. In the local prototype the index is in memory and persisted to `videos.json`; production moves queryable metadata into Postgres and search into OpenSearch. Cache only public, non-personalized catalog pages at the edge; invalidate by catalog version, not by purging every object.

### Upload and processing

**Current:** browser sends multipart bytes to the API; API caps the body, hashes and atomically stores the source, persists metadata, then queues a local worker. Worker marks `PROCESSING`, runs FFmpeg, and marks `READY` or retries/fails. On restart, `UPLOADED`/`PROCESSING` records with a source file are requeued.

**Target:** API creates an ownership-bound `UPLOADING` row plus upload intent in one database transaction, then returns multipart presigned URLs. Browser uploads directly to object storage. Completion verifies parts and checksum; a transactional outbox emits a transcode event. Workers claim with leases, write immutable output keys, and commit `READY` with a compare-and-swap state transition. Outbox and consumers use `(video_id, pipeline_version)` idempotency keys; expired leases are reclaimable and poison jobs move to a DLQ with a redrive tool.

### Playback

**Current:** player requests the local HLS playlist and transport stream segments from the API process. **Target:** player receives a short-lived, audience-scoped manifest URL; the manifest points at immutable HLS rendition segments cached at the CDN. Origin bytes do not pass through API pods. Signed cookies are preferred over signing every segment; cache keys exclude credentials while edge authorization verifies them. HLS variants adapt to measured bandwidth and device capability.

## Data-intensive design and consistency

| Data | Source of truth | Consistency | Scale tactic |
|---|---|---|---|
| Account, ownership, upload intent | Postgres | ACID transaction | partition by account/video ID; bounded pools via PgBouncer |
| Processing state and outbox | Postgres | ACID state + event write | lease claims, `SKIP LOCKED`, idempotent consumers |
| Source and rendition bytes | Versioned object storage | durable immutable objects | multipart direct upload, lifecycle tiers, CDN |
| Search documents | OpenSearch | eventual, target under 10 s | partition by tenant/region; rebuild from outbox |
| Playback telemetry | Kafka then ClickHouse | at-least-once, deduped by event ID | batch writes, TTL/retention, approximate unique viewers |
| View totals | Redis counters then batch aggregates | explicitly approximate | shard hot counters; reconcile asynchronously |

Never put a per-view `UPDATE videos SET views = views + 1` on the synchronous path. At 1M viewers, bytes are served from CDNs, event writes are buffered and partitioned, and API reads use cache or replicas. Exactness is reserved for ownership, upload state, and financial records; analytics can be delayed and reconciled.

## Low latency and scale envelope

- Keep API requests metadata-sized; stream bytes directly between clients, object storage, and CDNs.
- Cache immutable playlists/segments with long TTLs and versioned keys; place authorization before shared cache lookup.
- Use regional catalog caches with stale-while-revalidate, request coalescing, jittered expiration, and a degraded trending fallback.
- Autoscale transcoders on queue age and oldest-message SLA, not just CPU. Apply per-tenant concurrency limits and separate interactive/high-priority jobs from bulk backfills.
- Bound DB connections and request queues. Time out dependencies, shed load with `429 Retry-After`, and isolate search/analytics outages from playback.
- At 1M concurrent streams × 2.5 Mbps, edge egress is **2.5 Tbps**. If CDN miss rate is 2%, origin still needs about **50 Gbps**. These are planning assumptions; validate with real bitrate distributions and CDN logs before claiming capacity.
- A 100 ms catalog API p99 does not imply a 100 ms video start. Track playback time-to-first-frame, manifest/segment cache hit, rebuffer ratio, and transcode queue age separately.

## Failure playbook

| Failure | User impact | Response |
|---|---|---|
| Worker dies during transcode | Delay | Lease expires; retry same pipeline key; write to temporary object prefix and publish manifest last |
| Duplicate queue delivery | Duplicate compute attempt | Claim/idempotency table and deterministic output keys; only one state transition wins |
| Object upload completes but API callback is lost | Orphaned object | Reconcile multipart intents and object tags; expire abandoned uploads |
| Viral title misses CDN | Origin surge | CDN shielding, request coalescing, staged TTL, prewarm on launch |
| Search or analytics unavailable | Degraded discovery/metrics | Continue catalog and playback; queue events; serve cached/fallback discovery |
| Poison media repeatedly crashes FFmpeg | Queue starvation | Per-job memory/time limits, bounded retries, DLQ quarantine and operator redrive |
| DB connection exhaustion | API latency/errors | Small per-pod pools, PgBouncer, admission control, read replicas for catalog |

## Implementation sequence

1. Replace JSON metadata with Postgres migrations; add account ownership and upload state constraints.
2. Add presigned multipart storage and checksum-verified completion; keep local filesystem adapter for development.
3. Add outbox dispatcher, durable broker, worker leases, retries, DLQ, and replay tooling.
4. Generate a tested HLS ladder and master playlist; publish immutable variants, serve through CDN and signed access.
5. Add auth, quotas, moderation gates, and account-scoped access controls.
6. Add trace IDs, RED metrics, QoE analytics pipeline, dashboards, SLO alerts, and cost attribution.
7. Measure one API instance, then 10k/100k concurrency, then multi-region and CDN capacity. Publish results and failure-injection evidence.

See [operations and local workflow](OPERATIONS.md) for env vars, API examples, instrumentation, and deployment boundaries.
