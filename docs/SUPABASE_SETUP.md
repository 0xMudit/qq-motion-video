# Supabase setup · QQ Motion

1. Create a Supabase project and enable Email in **Authentication → Providers**. Set email confirmation behavior in Auth settings.
2. Add GitHub Actions secrets `VITE_SUPABASE_URL` and `VITE_SUPABASE_ANON_KEY` in this repo. The publishable/anon key is browser-visible by design; do not use the service-role key here.
3. Configure the Go API with `SUPABASE_URL`, `SUPABASE_ANON_KEY`, and `CORS_ALLOWED_ORIGIN=https://0xmudit.github.io`. The upload endpoint checks the bearer token with Supabase Auth when those server variables are set.
4. Apply `supabase/migrations/202612080001_video_catalog.sql` to create the owner-scoped catalog and private storage bucket baseline.
5. Rebuild the Pages site and connect the backend URL in Creator Studio. Create an account, sign in, then upload.

## Current implementation boundary

Supabase Auth is wired into the web client and Go upload API, and the migration defines the intended RLS-protected catalog and private bucket. The current worker still stores its catalog JSON and media on the API host's local disk; it does **not yet write to the Supabase `videos` table or Supabase Storage**. Therefore, the SQL migration alone does not make uploads durable, private, or multi-instance safe. Keep this as a single-instance demo until the storage/repository adapter is implemented and verified. Use a paid persistent host or managed object store for real media; a sleeping free service with ephemeral disk can lose uploads.

The UI's catalog is illustrative. Upload processing is a local FFmpeg prototype, not a Netflix-scale pipeline. One million concurrent viewers remains an architecture target, not a measured capability.
