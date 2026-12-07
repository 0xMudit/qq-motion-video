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
	"strings"
	"sync"
	"time"
)

const maxUploadBytes = 200 << 20

type Video struct {
	ID          string    `json:"id"`
	Caption     string    `json:"caption"`
	State       string    `json:"state"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	PlaybackURL string    `json:"playback_url,omitempty"`
	Error       string    `json:"error,omitempty"`

	sourceExt string
}

type Server struct {
	mu       sync.RWMutex
	videos   map[string]*Video
	mediaDir string
	ffmpeg   string
	jobs     chan string
}

func NewServer(mediaDir, ffmpegPath string) (*Server, error) {
	if err := os.MkdirAll(mediaDir, 0o750); err != nil {
		return nil, fmt.Errorf("create media directory: %w", err)
	}
	if ffmpegPath == "" {
		ffmpegPath, _ = exec.LookPath("ffmpeg")
	}
	server := &Server{
		videos:   make(map[string]*Video),
		mediaDir: mediaDir,
		ffmpeg:   ffmpegPath,
		jobs:     make(chan string, 100),
	}
	for range 2 {
		go server.worker()
	}
	return server, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/videos", s.createVideo)
	mux.HandleFunc("GET /api/videos/{id}", s.getVideo)
	mux.HandleFunc("GET /media/{id}/{file}", s.getMedia)
	return mux
}

func (s *Server) createVideo(w http.ResponseWriter, r *http.Request) {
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
		SHA256: hex.EncodeToString(hasher.Sum(nil)), CreatedAt: now, UpdatedAt: now, sourceExt: ext,
	}
	s.mu.Lock()
	s.videos[id] = video
	s.mu.Unlock()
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
	s.mu.Lock()
	video := s.videos[id]
	if video == nil {
		s.mu.Unlock()
		return
	}
	video.State = "PROCESSING"
	video.UpdatedAt = time.Now().UTC()
	sourceExt := video.sourceExt
	s.mu.Unlock()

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
	defer s.mu.Unlock()
	if video := s.videos[id]; video != nil {
		video.State = "FAILED"
		video.Error = message
		video.UpdatedAt = time.Now().UTC()
	}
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
