-- Allow an uploader to mirror processing state from the authenticated API.
drop policy if exists "owners update their video records" on public.videos;
create policy "owners update their video records" on public.videos
  for update to authenticated using (auth.uid() = owner_id) with check (auth.uid() = owner_id);
