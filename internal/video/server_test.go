package video

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("QQ_FFMPEG_TEST_HELPER") == "1" {
		os.Exit(writeFakeTranscodeOutputs(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestUploadTranscodesAndPersistsReadyVideo(t *testing.T) {
	t.Setenv("QQ_FFMPEG_TEST_HELPER", "1")
	mediaDir := t.TempDir()
	server, err := NewServer(mediaDir, os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	body, contentType := uploadBody(t, "sample.mp4", []byte("pretend video bytes"))
	request := httptest.NewRequest(http.MethodPost, "/api/videos", body)
	request.Header.Set("Content-Type", contentType)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("upload status = %d, body = %s", response.Code, response.Body.String())
	}
	var uploaded Video
	if err := json.Unmarshal(response.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if len(uploaded.SHA256) != 64 || uploaded.State == "" {
		t.Fatalf("upload response is missing digest or state: %+v", uploaded)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if current, exists := server.get(uploaded.ID); exists && current.State == "READY" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ready, exists := server.get(uploaded.ID)
	if !exists || ready.State != "READY" {
		t.Fatalf("video did not reach READY: %+v", ready)
	}

	restarted, err := NewServer(mediaDir, os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	recovered, exists := restarted.get(uploaded.ID)
	if !exists || recovered.State != "READY" || recovered.PlaybackURL != "/media/"+uploaded.ID+"/index.m3u8" {
		t.Fatalf("video was not recovered after restart: %+v", recovered)
	}
	playlist := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(playlist, httptest.NewRequest(http.MethodGet, recovered.PlaybackURL, nil))
	if playlist.Code != http.StatusOK || !strings.Contains(playlist.Body.String(), "#EXTM3U") {
		t.Fatalf("playlist response status=%d body=%s", playlist.Code, playlist.Body.String())
	}
}

func TestUploadRejectsUnsupportedFileExtension(t *testing.T) {
	server, err := NewServer(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	body, contentType := uploadBody(t, "sample.txt", []byte("not a video"))
	request := httptest.NewRequest(http.MethodPost, "/api/videos", body)
	request.Header.Set("Content-Type", contentType)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported extension status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestRestartRequeuesInterruptedTranscode(t *testing.T) {
	t.Setenv("QQ_FFMPEG_TEST_HELPER", "1")
	mediaDir := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	videoDir := filepath.Join(mediaDir, id)
	if err := os.MkdirAll(videoDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(videoDir, "source.mp4"), []byte("source"), 0o640); err != nil {
		t.Fatal(err)
	}
	server := &Server{
		videos:       map[string]*Video{id: {ID: id, State: "PROCESSING", SourceExt: ".mp4", CreatedAt: time.Now().UTC()}},
		mediaDir:     mediaDir,
		metadataPath: filepath.Join(mediaDir, "videos.json"),
	}
	if err := server.persistLocked(); err != nil {
		t.Fatal(err)
	}

	restarted, err := NewServer(mediaDir, os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if current, exists := restarted.get(id); exists && current.State == "READY" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, _ := restarted.get(id)
	t.Fatalf("interrupted transcode was not requeued: %+v", current)
}

func uploadBody(t *testing.T, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("video", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(part, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("caption", "test upload"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, writer.FormDataContentType()
}

func writeFakeTranscodeOutputs(args []string) int {
	var segments, playlist string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-hls_segment_filename" {
			segments = args[i+1]
		}
	}
	if len(args) > 0 {
		playlist = args[len(args)-1]
	}
	if segments == "" || playlist == "" {
		return 2
	}
	segment := strings.Replace(segments, "%05d", "00000", 1)
	if err := os.MkdirAll(filepath.Dir(playlist), 0o750); err != nil {
		return 3
	}
	if err := os.WriteFile(segment, []byte("segment"), 0o640); err != nil {
		return 4
	}
	if err := os.WriteFile(playlist, []byte("#EXTM3U\n#EXTINF:6.0,\nsegment_00000.ts\n#EXT-X-ENDLIST\n"), 0o640); err != nil {
		return 5
	}
	return 0
}
