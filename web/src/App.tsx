import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from "react"
import { Bookmark, Check, ChevronRight, CirclePlay, Clapperboard, Compass, Home, ListPlus, Upload, Video } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Separator } from "@/components/ui/separator"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { supabaseClient } from "@/lib/supabase"

const titles = [
  { name: "After the Last Signal", description: "A lone engineer follows a transmission into a city erased from every map. Eight episodes. One signal left.", kind: "New series · 8 episodes", art: "poster-p1", short: "AFTER THE\nLAST SIGNAL" },
  { name: "Velvet City", description: "An ambitious composer finds the hidden rhythm of a city that never sleeps.", kind: "Drama · 6 episodes", art: "poster-p2", short: "VELVET\nCITY" },
  { name: "Wild Meridian", description: "A field biologist crosses the last untouched valley to protect a species no one has ever seen.", kind: "Adventure · Film", art: "poster-p3", short: "WILD\nMERIDIAN" },
  { name: "The Quiet Orbit", description: "A repair crew discovers a message waiting in the dark beyond Earth's orbit.", kind: "Sci-fi · 10 episodes", art: "poster-p4", short: "THE QUIET\nORBIT" },
  { name: "A Summer Elsewhere", description: "Two strangers take the long way home, and find a reason to stay.", kind: "Romance · Film", art: "poster-p5", short: "A SUMMER\nELSEWHERE" },
]

export default function App() {
  const [selected, setSelected] = useState(titles[0])
  const [query, setQuery] = useState("")
  const [savedTitle, setSavedTitle] = useState(() => localStorage.getItem("qq-motion-saved-title") || "")
  const [apiBase, setApiBase] = useState(() => localStorage.getItem("qq-motion-api-base") ?? "")
  const [status, setStatus] = useState("Connect a backend API to start an upload.")
  const [progress, setProgress] = useState(0)
  const [videoId, setVideoId] = useState("")
  const [videoState, setVideoState] = useState("")
  const [playlist, setPlaylist] = useState("")
  const [authEmail, setAuthEmail] = useState("")
  const [authPassword, setAuthPassword] = useState("")
  const [authOpen, setAuthOpen] = useState(false)
  const [authMode, setAuthMode] = useState<"signIn" | "signUp">("signIn")
  const [authToken, setAuthToken] = useState("")
  const [authUser, setAuthUser] = useState("")
  const fileRef = useRef<HTMLInputElement>(null)
  const playerRef = useRef<HTMLVideoElement>(null)
  const studioRef = useRef<HTMLElement>(null)

  useEffect(() => {
    if (!supabaseClient) return
    let active = true
    void supabaseClient.auth.getSession().then(({ data }) => { if (active) { setAuthToken(data.session?.access_token ?? ""); setAuthUser(data.session?.user.email ?? (data.session?.user.is_anonymous ? "Demo viewer" : "")) } })
    const { data: { subscription } } = supabaseClient.auth.onAuthStateChange((_event, session) => { setAuthToken(session?.access_token ?? ""); setAuthUser(session?.user.email ?? (session?.user.is_anonymous ? "Demo viewer" : "")) })
    return () => { active = false; subscription.unsubscribe() }
  }, [])

  async function authenticate(mode: "signIn" | "signUp") {
    if (!supabaseClient) { setStatus("Supabase Auth is not configured in this deployment."); return }
    if (!authEmail.trim() || authPassword.length < 8) { setStatus("Enter an email and password with at least 8 characters."); return }
    const result = mode === "signUp" ? await supabaseClient.auth.signUp({ email: authEmail.trim(), password: authPassword }) : await supabaseClient.auth.signInWithPassword({ email: authEmail.trim(), password: authPassword })
    if (result.error) { setStatus(result.error.message); return }
    if (mode === "signUp" && !result.data.session) setStatus("Account created. Confirm your email, then sign in.")
    else { setStatus("Signed in. Uploads will be linked to your account."); setAuthOpen(false) }
  }

  async function continueAsDemo() {
    if (!supabaseClient) { setStatus("Supabase Auth is not configured in this deployment."); return }
    setStatus("Starting a private demo session…")
    const { error } = await supabaseClient.auth.signInAnonymously()
    if (error) { setStatus(`Demo sign-in unavailable · ${error.message}`); return }
    setStatus("Demo session ready. Your activity is saved to this browser session.")
    setAuthOpen(false)
  }
  function chooseTitle(title: typeof titles[number]) { setSelected(title); window.scrollTo({ top: 0, behavior: "smooth" }) }
  function saveApi() { const clean = apiBase.trim().replace(/\/$/, ""); setApiBase(clean); localStorage.setItem("qq-motion-api-base", clean); setStatus(clean ? "API URL saved. Upload will check whether the backend is reachable." : "Enter the backend URL to save it.") }
  useEffect(() => {
    const video = playerRef.current
    if (!playlist || !video) return
    if (video.canPlayType("application/vnd.apple.mpegurl")) { video.src = playlist; return }
    let player: import("hls.js").default | undefined
    let cancelled = false
    void import("hls.js").then(({ default: Hls }) => { if (!cancelled && Hls.isSupported()) { player = new Hls(); player.loadSource(playlist); player.attachMedia(video) } })
    return () => { cancelled = true; player?.destroy() }
  }, [playlist])
  function poll(id: string, base: string, ownerId: string) {
    const timer = window.setInterval(async () => {
      try {
        const response = await fetch(`${base}/api/videos/${id}`)
        const video = await response.json()
        setVideoState(`${video.state} · SHA-256 ${video.sha256}`)
        if (supabaseClient) void supabaseClient.from("videos").update({ state: video.state, attempts: video.attempts, updated_at: new Date().toISOString() }).eq("id", id).eq("owner_id", ownerId)
        if (video.state === "READY") { window.clearInterval(timer); setStatus("Transcode complete. Your HLS video is ready."); setPlaylist(base + video.playback_url) }
        if (video.state === "FAILED") { window.clearInterval(timer); setStatus(`Processing failed: ${video.error || "unknown error"}`) }
      } catch (error) { window.clearInterval(timer); setStatus(`Could not read processing status: ${String(error)}`) }
    }, 1500)
  }
  async function upload(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const base = apiBase.trim().replace(/\/$/, "")
    const file = fileRef.current?.files?.[0]
    const caption = String(new FormData(event.currentTarget).get("caption") || "")
    if (!base) { setStatus("Connect the deployed backend API before uploading."); return }
    if (supabaseClient && !authToken) { setStatus("Sign in or create an account before uploading."); return }
    if (!file) return
    if (supabaseClient && file.size > 50 * 1024 * 1024) { setStatus("Supabase Free Storage supports files up to 50 MB. Choose a smaller file."); return }
    let ownerId = ""
    let sourceObjectKey = ""
    if (supabaseClient) {
      const { data: sessionData } = await supabaseClient.auth.getSession()
      if (!sessionData.session) { setStatus("Your session expired. Sign in again."); return }
      ownerId = sessionData.session.user.id
      sourceObjectKey = `${ownerId}/${crypto.randomUUID()}/${file.name.replace(/[^a-zA-Z0-9._-]/g, "_")}`
      setStatus("Saving source video to your private Supabase bucket…")
      const stored = await supabaseClient.storage.from("qq-motion-private").upload(sourceObjectKey, file, { contentType: file.type || "application/octet-stream", upsert: false })
      if (stored.error) { setStatus(`Supabase Storage upload failed: ${stored.error.message}`); return }
    }
    const data = new FormData(); data.append("video", file); data.append("caption", caption)
    const request = new XMLHttpRequest(); request.open("POST", `${base}/api/videos`)
    if (authToken) request.setRequestHeader("Authorization", `Bearer ${authToken}`)
    request.upload.onprogress = e => { if (e.lengthComputable) { const percent = Math.round(e.loaded / e.total * 100); setProgress(percent); setStatus(`Uploading · ${percent}%`) } }
    request.onerror = () => { if (supabaseClient && sourceObjectKey) void supabaseClient.storage.from("qq-motion-private").remove([sourceObjectKey]); setStatus("Upload failed. Check the API URL and CORS settings.") }
    request.onload = async () => {
      let result: { id?: string; state?: string; error?: string; sha256?: string }
      try { result = JSON.parse(request.responseText) as typeof result } catch { if (supabaseClient && sourceObjectKey) void supabaseClient.storage.from("qq-motion-private").remove([sourceObjectKey]); setStatus("API returned an invalid response."); return }
      if (request.status !== 202 || !result.id) { if (supabaseClient && sourceObjectKey) void supabaseClient.storage.from("qq-motion-private").remove([sourceObjectKey]); setStatus(result.error || `Upload failed (${request.status})`); return }
      if (supabaseClient) {
        const { error } = await supabaseClient.from("videos").insert({ id: result.id, owner_id: ownerId, caption, state: result.state || "QUEUED", source_sha256: result.sha256, source_object_key: sourceObjectKey })
        if (error) { void supabaseClient.storage.from("qq-motion-private").remove([sourceObjectKey]); setStatus(`Video processed, but catalog save failed: ${error.message}`); return }
      }
      setVideoId(result.id); setVideoState(result.state || "QUEUED"); setStatus("Upload stored · waiting for the worker…"); poll(result.id, base, ownerId)
    }
    request.send(data)
  }
  function searchChange(event: ChangeEvent<HTMLInputElement>) { setQuery(event.target.value) }
  const visibleTitles = titles.filter(title => title.name.toLowerCase().includes(query.toLowerCase()))
  const saved = savedTitle === selected.name
  function toggleSavedTitle() { const next = saved ? "" : selected.name; setSavedTitle(next); if (next) localStorage.setItem("qq-motion-saved-title", next); else localStorage.removeItem("qq-motion-saved-title") }

  return <div className="min-h-screen bg-background text-foreground">
    <nav className="motion-nav"><a href="#home" className="motion-brand"><img className="motion-logo-image" src={`${import.meta.env.BASE_URL}logo.webp`} alt="" aria-hidden="true"/>motion</a><div className="motion-breadcrumb">STREAMING STUDIO / DISCOVER</div><div className="motion-tools"><Input aria-label="Search titles" placeholder="Search titles" className="h-8 w-36 border-white/20 bg-black/30 text-xs text-white placeholder:text-white/60" value={query} onChange={searchChange}/>{authToken ? <><span className="motion-user">{authUser || "Demo viewer"}</span><Button variant="ghost" size="sm" className="text-white" onClick={() => void supabaseClient?.auth.signOut().then(() => setStatus("Signed out."))}>Sign out</Button></> : <><Button variant="secondary" size="sm" onClick={() => void continueAsDemo()}>Try demo</Button><Button variant="outline" size="sm" onClick={() => { setAuthMode("signIn"); setAuthOpen(true) }}>Sign in</Button><Button size="sm" onClick={() => { setAuthMode("signUp"); setAuthOpen(true) }}>Join QQ</Button></>}</div></nav>
<aside className="motion-sidebar"><div className="sidebar-eyebrow">BROWSE</div><a className="motion-side-link active" href="#home"><Home/> Home</a><a className="motion-side-link" href="#series"><Compass/> Discover</a><a className="motion-side-link" href="#films"><Clapperboard/> Films & series</a><a className="motion-side-link" href="#studio"><Video/> Creator studio</a><a className="motion-side-link" href="#my-list"><Bookmark/> My list</a><div className="sidebar-spacer"/></aside>
<header id="home" className="motion-hero"><div className="hero-copy"><div className="hero-kicker">QQ Motion Original · Limited series</div><h1 className="hero-title">{selected.name.toUpperCase()}</h1><div className="hero-meta"><span>2026</span><span>·</span><span>8 episodes</span><Badge variant="outline" className="border-white/35 text-white">4K</Badge><Badge variant="outline" className="border-white/35 text-white">16+</Badge></div><p className="hero-desc">{selected.description}</p><div className="hero-actions"><Button size="lg" onClick={() => studioRef.current?.scrollIntoView({ behavior: "smooth" })}><CirclePlay/> Open creator studio</Button><Button size="lg" variant="secondary" onClick={toggleSavedTitle}>{saved ? <Check/> : <ListPlus/>}{saved ? "Added to My List" : "My List"}</Button></div></div></header>
    <main className="motion-main"><div className="mb-7 flex items-center gap-2 text-xs text-zinc-300"><span className="size-2 rounded-full bg-emerald-400 shadow-[0_0_12px_#48d597]"/>Discover stories <span className="text-zinc-600">·</span> Upload and process videos in Creator Studio</div>
      <section className="section" id="series"><div className="mb-4 flex items-end justify-between"><h2 className="text-xl font-semibold tracking-tight">Continue discovering</h2><span className="text-xs text-zinc-400">Curated catalog</span></div><div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5 lg:gap-4">{visibleTitles.map(title => <Card key={title.name} role="button" tabIndex={0} aria-label={`View ${title.name}`} className="catalog-card group cursor-pointer overflow-hidden border-0 bg-transparent text-left shadow-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-violet-400" onClick={() => chooseTitle(title)} onKeyDown={event => { if (event.key === "Enter" || event.key === " ") { event.preventDefault(); chooseTitle(title) } }}><div className={`poster ${title.art}`}><span className="poster-title">{title.short.split("\n").map((part, i) => <span key={i} className="block">{part}</span>)}</span></div><CardContent className="px-0 pt-2"><div className="flex items-center justify-between"><CardTitle className="text-sm font-medium">{title.name}</CardTitle><Badge variant="outline" className="border-zinc-700 text-[10px] text-zinc-300">4K</Badge></div><CardDescription className="mt-1 text-xs text-zinc-500">{title.kind}</CardDescription></CardContent></Card>)}</div>{visibleTitles.length === 0 && <p className="py-8 text-sm text-zinc-500">No titles match “{query}”.</p>}</section>
      <section className="section" id="films"><div className="mb-4 flex items-end justify-between"><h2 className="text-xl font-semibold tracking-tight">Top picks this week</h2><Button variant="ghost" size="sm" className="text-zinc-400" onClick={() => document.getElementById("series")?.scrollIntoView({ behavior: "smooth" })}>See all <ChevronRight className="size-4"/></Button></div><div className="rank-row">{titles.slice(2).concat(titles.slice(0, 2)).map((title, index) => <div className="rank-item" key={title.name}><span className="rank-num">{index + 1}</span><button type="button" aria-label={`View ${title.name}`} className={`poster ${title.art}`} onClick={() => chooseTitle(title)}><span className="poster-title">{title.short.split("\n").map(part => <span key={part} className="block">{part}</span>)}</span></button></div>)}</div></section>
      <section className="section" id="my-list"><div className="mb-4 flex items-end justify-between"><h2 className="text-xl font-semibold tracking-tight">My list</h2><span className="text-xs text-zinc-500">Saved on this device</span></div>{savedTitle ? <div className="grid max-w-xs grid-cols-1 gap-2">{titles.filter(title => title.name === savedTitle).map(title => <div key={title.name}><Card role="button" tabIndex={0} aria-label={`Open ${title.name}`} className="catalog-card cursor-pointer overflow-hidden border-0 bg-transparent text-left shadow-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-violet-400" onClick={() => chooseTitle(title)} onKeyDown={event => { if (event.key === "Enter" || event.key === " ") { event.preventDefault(); chooseTitle(title) } }}><div className={`poster ${title.art}`}><span className="poster-title">{title.short.split("\n").map(part => <span key={part} className="block">{part}</span>)}</span></div><CardContent className="px-0 pt-2"><CardTitle className="text-sm font-medium">{title.name}</CardTitle></CardContent></Card><Button type="button" size="sm" variant="outline" className="mt-2" onClick={() => { setSavedTitle(""); localStorage.removeItem("qq-motion-saved-title") }}>Remove from My List</Button></div>)}</div> : <p className="text-sm text-zinc-500">Save a title with the My List button to keep it here.</p>}</section>
      <section className="studio-wrap section" id="studio" ref={studioRef}><Card className="border-zinc-800 bg-zinc-950/70"><CardHeader className="gap-2 sm:grid-cols-[1fr_auto]"><div><div className="mb-2 flex items-center gap-2"><Clapperboard className="size-4 text-rose-400"/><Badge variant="secondary">Creator studio</Badge><Badge variant="outline" className="border-zinc-700">HLS pipeline</Badge></div><CardTitle className="text-xl">Bring your own video</CardTitle><CardDescription className="mt-2 max-w-xl">Upload a source file to QQ Motion. The worker stores it, creates an HLS stream, and returns a playable playlist. Connect a deployed API to run the workflow.</CardDescription></div><CardAction><Video className="size-7 text-zinc-500"/></CardAction></CardHeader><Separator className="bg-zinc-800"/><CardContent className="grid gap-5 pt-5 lg:grid-cols-[.8fr_1.2fr]"><div className="space-y-2"><label className="text-xs text-zinc-400" htmlFor="api">Backend API URL</label><div className="flex gap-2"><Input id="api" placeholder="https://your-motion-api.example.com" value={apiBase} onChange={e => setApiBase(e.target.value)} className="border-zinc-700 bg-black/40"/><Button type="button" variant="secondary" onClick={saveApi}>Save API URL</Button></div><p className="text-xs text-zinc-500">API URL is stored in this browser only.</p></div><div className="space-y-4">{supabaseClient && !authToken && <Button type="button" variant="secondary" onClick={() => { setAuthMode("signIn"); setAuthOpen(true) }}>Sign in or create account</Button>}<form onSubmit={upload} className="space-y-3"><Input ref={fileRef} type="file" accept="video/mp4,video/quicktime,video/webm,video/x-matroska,.mkv" required className="border-zinc-700 bg-black/40 file:text-zinc-200"/><Input name="caption" maxLength={500} placeholder="Give this upload a title (optional)" className="border-zinc-700 bg-black/40"/><div className="flex items-center gap-3"><Button type="submit"><Upload/> Upload &amp; process</Button><span className="text-xs text-zinc-500">{supabaseClient ? "Up to 50 MB (Supabase Free)" : "Up to 200 MiB"}</span></div><div className="studio-progress"><span style={{ width: `${progress}%` }}/></div><p className="studio-status" role="status">{status}</p>{videoId && <p className="text-xs text-zinc-400">Video {videoId} · {videoState}</p>}{playlist && <div className="space-y-2"><video ref={playerRef} controls playsInline className="studio-video"/><a className="text-xs text-violet-300 underline" href={playlist} target="_blank" rel="noreferrer">Open HLS playlist</a></div>}</form></div></CardContent></Card></section>
      <footer className="motion-footer">QQ Motion · Streaming experience and video pipeline portfolio demo. The catalog is illustrative. Media processing requires a connected backend; this project uses local disk storage and an in-process worker. One million concurrent viewers is a design target, not a measured result.</footer>
    </main>
    <Dialog open={authOpen} onOpenChange={setAuthOpen}><DialogContent className="motion-auth-dialog"><DialogHeader><DialogTitle className="text-2xl font-black uppercase">{authMode === "signIn" ? "Welcome back" : "Join QQ Motion"}</DialogTitle><DialogDescription>Your My List stays on this device. Sign in to upload videos to your private creator studio.</DialogDescription></DialogHeader><div className="grid gap-3"><Input type="email" autoComplete="email" placeholder="Email" aria-label="Account email" value={authEmail} onChange={e => setAuthEmail(e.target.value)}/><Input type="password" autoComplete={authMode === "signIn" ? "current-password" : "new-password"} minLength={8} placeholder="Password (8+ characters)" aria-label="Account password" value={authPassword} onChange={e => setAuthPassword(e.target.value)}/><Button onClick={() => void authenticate(authMode)}>{authMode === "signIn" ? "Sign in" : "Create account"}</Button><Button variant="secondary" onClick={() => void continueAsDemo()}>Continue as demo viewer</Button><p className="text-xs text-muted-foreground" role="status">{status}</p><button className="auth-switch" onClick={() => setAuthMode(authMode === "signIn" ? "signUp" : "signIn")}>{authMode === "signIn" ? "New to QQ Motion? Create account" : "Already a member? Sign in"}</button></div></DialogContent></Dialog>
  </div>
}
