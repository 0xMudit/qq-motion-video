# Supabase setup · QQ Motion

1. Create a Supabase project and enable Email in **Authentication → Providers**. Set email confirmation behavior in Auth settings.
2. Add GitHub Actions secrets `VITE_SUPABASE_URL` and `VITE_SUPABASE_ANON_KEY` in this repo. The publishable/anon key is browser-visible by design; do not use the service-role key here.
3. Configure the Go API with `SUPABASE_URL`, `SUPABASE_ANON_KEY`, and `CORS_ALLOWED_ORIGIN=https://0xmudit.github.io`. The upload endpoint checks the bearer token with Supabase Auth when those server variables are set.
4. The shared `qq-portfolio-beta` project has the owner-scoped catalog and private `qq-motion-private` bucket from `supabase/migrations/202612080002_video_catalog.sql`.
5. Rebuild the Pages site and connect the backend URL in Creator Studio. Create an account, sign in, then upload.

## Current implementation boundary

The browser uploads the original to the private Supabase bucket, inserts an owner-scoped catalog row, and mirrors worker state transitions to Supabase. The Go API separately stores a working copy, local JSON metadata, and HLS output on its host disk so its current in-process FFmpeg worker can run. Playback does not yet read HLS output from Supabase Storage or a CDN, and the API catalog is not yet backed by Postgres. Keep this as a single-instance demo until the durable worker/storage adapter is implemented and verified. Free Supabase Storage is limited (50 MB per upload on the Free plan); it is suitable for portfolio samples, not a movie library or a million-viewer CDN. A sleeping free service with ephemeral disk can lose the worker's copy and HLS output.

The UI's catalog is illustrative. Upload processing is a local FFmpeg prototype, not a Netflix-scale pipeline. One million concurrent viewers remains an architecture target, not a measured capability.
