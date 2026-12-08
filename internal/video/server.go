// Package video provides a local upload and asynchronous HLS processing prototype.
package video

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const maxUploadBytes = 200 << 20

var uploadsTotal = prometheus.NewCounter(prometheus.CounterOpts{Namespace: "qq_motion", Name: "uploads_total", Help: "Accepted video uploads."})
var playbackEvents = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "qq_motion", Name: "playback_events_total", Help: "Client playback events by bounded event type."}, []string{"event"})
var transcodeDuration = prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: "qq_motion", Name: "transcode_duration_seconds", Help: "Video transcode duration in seconds.", Buckets: prometheus.DefBuckets})

func init() { prometheus.MustRegister(uploadsTotal, playbackEvents, transcodeDuration) }

type Video struct {
	ID          string    `json:"id"`
	Caption     string    `json:"caption"`
	State       string    `json:"state"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	PlaybackURL string    `json:"playback_url,omitempty"`
	Error       string    `json:"error,omitempty"`
	Attempts    int       `json:"attempts"`
	OwnerID     string    `json:"owner_id,omitempty"`

	SourceExt string `json:"source_ext"`
}

type Server struct {
	mu            sync.RWMutex
	videos        map[string]*Video
	mediaDir      string
	metadataPath  string
	ffmpeg        string
	jobs          chan string
	allowedOrigin string
	supabaseURL   string
	supabaseKey   string
	authHTTP      *http.Client
}

func NewServer(mediaDir, ffmpegPath string, allowedOrigins ...string) (*Server, error) {
	if err := os.MkdirAll(mediaDir, 0o750); err != nil {
		return nil, fmt.Errorf("create media directory: %w", err)
	}
	if ffmpegPath == "" {
		ffmpegPath, _ = exec.LookPath("ffmpeg")
	}
	server := &Server{
		videos:       make(map[string]*Video),
		mediaDir:     mediaDir,
		metadataPath: filepath.Join(mediaDir, "videos.json"),
		ffmpeg:       ffmpegPath,
		jobs:         make(chan string, 100),
		authHTTP:     &http.Client{Timeout: 4 * time.Second},
	}
	if len(allowedOrigins) > 0 {
		server.allowedOrigin = strings.TrimSpace(allowedOrigins[0])
	}
	pending, err := server.load()
	if err != nil {
		return nil, err
	}
	for range 2 {
		go server.worker()
	}
	for _, id := range pending {
		server.jobs <- id
	}
	return server, nil
}

// SetSupabaseAuth enables Supabase token verification for upload requests.
// The publishable/anon key is used only to call Supabase Auth, never as a DB credential.
func (s *Server) SetSupabaseAuth(projectURL, publishableKey string) error {
	projectURL = strings.TrimRight(strings.TrimSpace(projectURL), "/")
	if projectURL == "" || publishableKey == "" {
		return errors.New("SUPABASE_URL and SUPABASE_ANON_KEY must both be set")
	}
	s.supabaseURL, s.supabaseKey = projectURL, publishableKey
	return nil
}

func (s *Server) verifiedOwner(r *http.Request) (string, error) {
	if s.supabaseURL == "" {
		return "", nil
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" {
		return "", errors.New("sign in is required")
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.supabaseURL+"/auth/v1/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("apikey", s.supabaseKey)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.authHTTP.Do(req)
	if err != nil {
		return "", errors.New("could not verify Supabase session")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("invalid or expired Supabase session")
	}
	var user struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&user); err != nil || user.ID == "" {
		return "", errors.New("Supabase returned an invalid user")
	}
	return user.ID, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/videos", s.createVideo)
	mux.HandleFunc("GET /api/videos", s.listVideos)
	mux.HandleFunc("GET /api/videos/{id}", s.getVideo)
	mux.HandleFunc("POST /api/videos/{id}/events", s.recordPlaybackEvent)
	mux.HandleFunc("GET /media/{id}/{file}", s.getMedia)
	mux.Handle("GET /metrics", promhttp.Handler())
	return cors(s.allowedOrigin, mux)
}

func (s *Server) createVideo(w http.ResponseWriter, r *http.Request) {
	ownerID, authErr := s.verifiedOwner(r)
	if authErr != nil {
		writeError(w, http.StatusUnauthorized, authErr.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart form with a video file under 200 MiB")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("video")
	if err != nil {
		writeError(w, http.StatusBadRequest, "multipart field 'video' is required")
		return
	}
	defer file.Close()
	if header.Size == 0 {
		writeError(w, http.StatusBadRequest, "video file is empty")
		return
	}

	ext := strings.ToLower(filepath.Ext(header.Filename))
	if !allowedVideoExtension(ext) {
		writeError(w, http.StatusUnsupportedMediaType, "supported extensions: .mp4, .mov, .webm, .mkv")
		return
	}
	id, err := newID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create video id")
		return
	}
	dir := filepath.Join(s.mediaDir, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		writeError(w, http.StatusInternalServerError, "could not create upload directory")
		return
	}
	tempPath := filepath.Join(dir, "source.uploading")
	temp, err := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create upload file")
		return
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temp, hasher), file)
	closeErr := temp.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tempPath)
		writeError(w, http.StatusInternalServerError, "upload could not be stored")
		return
	}
	if written == 0 || written > maxUploadBytes {
		_ = os.Remove(tempPath)
		writeError(w, http.StatusRequestEntityTooLarge, "video must be between 1 byte and 200 MiB")
		return
	}
	sourcePath := filepath.Join(dir, "source"+ext)
	if err := os.Rename(tempPath, sourcePath); err != nil {
		_ = os.Remove(tempPath)
		writeError(w, http.StatusInternalServerError, "could not finalize upload")
		return
	}
	now := time.Now().UTC()
	video := &Video{
		ID: id, Caption: strings.TrimSpace(r.FormValue("caption")), State: "UPLOADED",
		SHA256: hex.EncodeToString(hasher.Sum(nil)), CreatedAt: now, UpdatedAt: now, SourceExt: ext, OwnerID: ownerID,
	}
	s.mu.Lock()
	s.videos[id] = video
	if err := s.persistLocked(); err != nil {
		delete(s.videos, id)
		s.mu.Unlock()
		_ = os.RemoveAll(dir)
		writeError(w, http.StatusInternalServerError, "upload metadata could not be committed")
		return
	}
	s.mu.Unlock()
	uploadsTotal.Inc()
	select {
	case s.jobs <- id:
	default:
		s.setFailure(id, "processing_queue_full")
	}
	w.Header().Set("Location", "/api/videos/"+id)
	created, _ := s.get(id)
	writeJSON(w, http.StatusAccepted, created)
}

func (s *Server) getVideo(w http.ResponseWriter, r *http.Request) {
	video, exists := s.get(r.PathValue("id"))
	if !exists {
		writeError(w, http.StatusNotFound, "video not found")
		return
	}
	writeJSON(w, http.StatusOK, video)
}

func (s *Server) listVideos(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			offset = n
		}
	}
	s.mu.RLock()
	records := make([]Video, 0, len(s.videos))
	for _, video := range s.videos {
		if query == "" || strings.Contains(strings.ToLower(video.Caption), query) {
			records = append(records, *video)
		}
	}
	s.mu.RUnlock()
	sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.After(records[j].CreatedAt) })
	total := len(records)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	writeJSON(w, http.StatusOK, map[string]any{"videos": records[offset:end], "total": total, "limit": limit, "offset": offset})
}

func (s *Server) recordPlaybackEvent(w http.ResponseWriter, r *http.Request) {
	if _, exists := s.get(r.PathValue("id")); !exists {
		writeError(w, http.StatusNotFound, "video not found")
		return
	}
	var body struct {
		Event string `json:"event"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "event JSON required")
		return
	}
	switch body.Event {
	case "startup", "buffering", "error", "ended":
	default:
		writeError(w, http.StatusBadRequest, "event must be startup, buffering, error, or ended")
		return
	}
	playbackEvents.WithLabelValues(body.Event).Inc()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getMedia(w http.ResponseWriter, r *http.Request) {
	id, file := r.PathValue("id"), r.PathValue("file")
	video, exists := s.get(id)
	if !exists || video.State != "READY" {
		writeError(w, http.StatusNotFound, "playable video not found")
		return
	}
	if file != "index.m3u8" && (!strings.HasPrefix(file, "segment_") || filepath.Ext(file) != ".ts" || filepath.Base(file) != file) {
		writeError(w, http.StatusNotFound, "media object not found")
		return
	}
	path := filepath.Join(s.mediaDir, id, "hls", file)
	if file == "index.m3u8" {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		w.Header().Set("Content-Type", "video/mp2t")
	}
	http.ServeFile(w, r, path)
}

func (s *Server) worker() {
	for id := range s.jobs {
		s.process(id)
	}
}

func (s *Server) process(id string) {
	started := time.Now()
	defer func() { transcodeDuration.Observe(time.Since(started).Seconds()) }()
	s.mu.Lock()
	video := s.videos[id]
	if video == nil {
		s.mu.Unlock()
		return
	}
	video.State = "PROCESSING"
	video.Attempts++
	video.UpdatedAt = time.Now().UTC()
	sourceExt := video.SourceExt
	s.mu.Unlock()
	if err := s.persist(); err != nil {
		s.setFailure(id, "metadata_write_failed")
		return
	}

	if s.ffmpeg == "" {
		s.setFailure(id, "ffmpeg_not_found: install FFmpeg or set FFMPEG_PATH")
		return
	}
	outputDir := filepath.Join(s.mediaDir, id, "hls")
	if err := os.MkdirAll(outputDir, 0o750); err != nil {
		s.setFailure(id, "could_not_create_output_directory")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	playlist := filepath.Join(outputDir, "index.m3u8")
	segments := filepath.Join(outputDir, "segment_%05d.ts")
	cmd := exec.CommandContext(ctx, s.ffmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", filepath.Join(s.mediaDir, id, "source"+sourceExt),
		"-vf", "scale=-2:720:force_original_aspect_ratio=decrease",
		"-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac",
		"-hls_time", "6", "-hls_playlist_type", "vod",
		"-hls_segment_filename", segments, playlist,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			s.setFailure(id, "transcode_timeout")
		} else {
			log.Printf("ffmpeg failed for video %s: %s", id, strings.TrimSpace(string(output)))
			s.setFailure(id, "transcode_failed")
		}
		return
	}
	if info, err := os.Stat(playlist); err != nil || info.Size() == 0 {
		s.setFailure(id, "transcode_output_missing")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.videos[id]; current != nil {
		current.State = "READY"
		current.PlaybackURL = "/media/" + id + "/index.m3u8"
		current.UpdatedAt = time.Now().UTC()
		if err := s.persistLocked(); err != nil {
			current.State = "FAILED"
			current.PlaybackURL = ""
			current.Error = "metadata_write_failed"
			current.UpdatedAt = time.Now().UTC()
			_ = s.persistLocked()
		}
	}
}

func (s *Server) get(id string) (Video, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	video, exists := s.videos[id]
	if !exists {
		return Video{}, false
	}
	return *video, true
}

func (s *Server) setFailure(id, message string) {
	s.mu.Lock()
	var retry bool
	if video := s.videos[id]; video != nil {
		retry = video.Attempts < 5
		video.State = "FAILED"
		if retry {
			video.State = "UPLOADED"
		}
		video.Error = message
		video.UpdatedAt = time.Now().UTC()
		if err := s.persistLocked(); err != nil {
			log.Printf("persist failed video state for %s: %v", id, err)
			retry = false
		}
	}
	s.mu.Unlock()
	if retry {
		backoff := time.Duration(1<<min(5, s.getAttempts(id))) * time.Second
		time.AfterFunc(backoff, func() {
			select {
			case s.jobs <- id:
			default:
				s.setFailure(id, "processing_queue_full")
			}
		})
	}
}

func (s *Server) getAttempts(id string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v := s.videos[id]; v != nil {
		return v.Attempts
	}
	return 5
}

func (s *Server) load() ([]string, error) {
	data, err := os.ReadFile(s.metadataPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read video metadata: %w", err)
	}
	var records []Video
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("decode video metadata: %w", err)
	}
	pending := make([]string, 0)
	for i := range records {
		video := records[i]
		if video.ID == "" || !allowedVideoExtension(video.SourceExt) {
			return nil, fmt.Errorf("invalid video metadata record %q", video.ID)
		}
		if video.State == "UPLOADED" || video.State == "PROCESSING" {
			if _, err := os.Stat(filepath.Join(s.mediaDir, video.ID, "source"+video.SourceExt)); err != nil {
				video.State = "FAILED"
				video.Error = "source_missing_after_restart"
			} else {
				video.State = "UPLOADED"
				video.UpdatedAt = time.Now().UTC()
				if video.Attempts < 5 {
					pending = append(pending, video.ID)
				}
			}
		}
		s.videos[video.ID] = &video
	}
	if err := s.persist(); err != nil {
		return nil, fmt.Errorf("save recovered video metadata: %w", err)
	}
	return pending, nil
}

func (s *Server) persist() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistLocked()
}

func (s *Server) persistLocked() error {
	ids := make([]string, 0, len(s.videos))
	for id := range s.videos {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	records := make([]Video, 0, len(ids))
	for _, id := range ids {
		records = append(records, *s.videos[id])
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode video metadata: %w", err)
	}
	tempPath := s.metadataPath + ".tmp"
	temp, err := os.OpenFile(tempPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create metadata temp file: %w", err)
	}
	if _, err := temp.Write(append(data, '\n')); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return fmt.Errorf("write metadata temp file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return fmt.Errorf("sync metadata temp file: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close metadata temp file: %w", err)
	}
	if err := os.Rename(tempPath, s.metadataPath); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("replace video metadata: %w", err)
	}
	return nil
}

func allowedVideoExtension(ext string) bool {
	switch ext {
	case ".mp4", ".mov", ".webm", ".mkv":
		return true
	default:
		return false
	}
}

func newID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil && !errors.Is(err, http.ErrHandlerTimeout) {
		log.Printf("write JSON response: %v", err)
	}
}

func cors(allowedOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin == allowedOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
