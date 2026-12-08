-- Supabase catalog baseline for the next persistent-storage adapter.
-- Current Go demo still writes videos.json on its local media volume.
create table if not exists public.videos (
  id text primary key,
  owner_id uuid not null references auth.users(id) on delete cascade,
  caption text not null default '' check (char_length(caption) <= 500),
  state text not null check (state in ('UPLOADED', 'QUEUED', 'PROCESSING', 'READY', 'FAILED')),
  source_sha256 text not null check (source_sha256 ~ '^[0-9a-f]{64}$'),
  source_object_key text,
  playback_object_key text,
  attempts integer not null default 0 check (attempts >= 0),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);
create index if not exists videos_owner_created_idx on public.videos(owner_id, created_at desc);
create index if not exists videos_state_created_idx on public.videos(state, created_at);
alter table public.videos enable row level security;
drop policy if exists "owners read their video records" on public.videos;
create policy "owners read their video records" on public.videos for select to authenticated using (auth.uid() = owner_id);
drop policy if exists "owners create their video records" on public.videos;
create policy "owners create their video records" on public.videos for insert to authenticated with check (auth.uid() = owner_id);

-- Store media in private object storage; publish via signed CDN URLs after authorization.
insert into storage.buckets(id, name, public) values ('qq-motion-private', 'qq-motion-private', false) on conflict (id) do nothing;
drop policy if exists "owners access their motion objects" on storage.objects;
create policy "owners access their motion objects" on storage.objects for select to authenticated
  using (bucket_id = 'qq-motion-private' and (storage.foldername(name))[1] = auth.uid()::text);
drop policy if exists "owners upload their motion objects" on storage.objects;
create policy "owners upload their motion objects" on storage.objects for insert to authenticated
  with check (bucket_id = 'qq-motion-private' and (storage.foldername(name))[1] = auth.uid()::text);
