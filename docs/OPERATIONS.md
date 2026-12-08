# Operations · QQ Motion

## Local workflow

```powershell
docker compose up --build
```

The current Compose deployment runs one API/worker container with a persistent local data volume. It is suitable for a local demo, not horizontal scaling. To run without Docker, install Go 1.26+ and FFmpeg, then run `go run ./cmd/api`.

## API surface

| Method | Path | Contract |
|---|---|---|
| `GET` | `/healthz` | Liveness only; does not certify storage durability |
| `POST` | `/api/videos` | Multipart `video` plus optional `caption`, max 200 MiB; returns `202` |
| `GET` | `/api/videos?search=&limit=50&offset=0` | Paginated catalog, max page size 100 |
| `GET` | `/api/videos/{id}` | State, digest, timestamps, playback URL, retry count |
| `POST` | `/api/videos/{id}/events` | Accepts bounded event types: startup, buffering, error, ended |
| `GET` | `/media/{id}/index.m3u8` | Local HLS playlist for a ready asset |
| `GET` | `/media/{id}/{segment}` | Local HLS segment |
| `GET` | `/metrics` | Prometheus exposition |

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `PORT` | `8080` | HTTP listener |
| `MEDIA_DIR` | `./data/media` | Local source, output, and metadata; one instance only |
| `FFMPEG_PATH` | Search `PATH` | FFmpeg binary path |
| `CORS_ALLOWED_ORIGIN` | empty | Exact browser origin; configure narrowly for deployment |

## Dashboard signals

- `qq_motion_uploads_total`: accepted uploads.
- `qq_motion_playback_events_total{event=...}`: startup, buffering, playback error, ended. Labels are fixed to prevent cardinality growth.
- `qq_motion_transcode_duration_seconds`: transcode wall-clock histogram.
- Also alert on queue age/depth (when durable queue is introduced), READY latency, FFmpeg failures, retry exhaustion, source/output disk pressure, CDN hit ratio, time-to-first-frame, and rebuffer ratio.

Do not attach user IDs, video IDs, filenames, or arbitrary error strings to metric labels. Put high-cardinality details in structured logs/traces and analytics storage.

## Production rollout checklist

1. Provision managed Postgres, versioned object storage, queue/broker, CDN, secret manager, and centralized metrics/traces.
2. Deploy API and worker separately. API replicas must be stateless; worker concurrency is driven by queue age and resource limits.
3. Use backward-compatible expand/migrate/contract schema changes. Verify outbox lag and consumer idempotency before removing old columns.
4. Configure private buckets, short-lived signed access, upload size/type quotas, checksum validation, virus scanning, and lifecycle cleanup.
5. Set per-process DB pool limits and request/body timeouts; load-test connection budgets before adding replicas.
6. Roll out a canary, compare error rate and playback QoE to SLO, then increase traffic gradually. Keep rollback manifests and worker drain support.
7. Run restore drills for Postgres and object metadata, and replay/re-drive queue messages in a staging environment.

## Deployment boundary

Vercel serves the React/Vite web application. The current Go API, FFmpeg process, local data volume, and future durable workers require long-running compute and durable managed services; deploying the API as a short-lived serverless function is not an equivalent architecture.
