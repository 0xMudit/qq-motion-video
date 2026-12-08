package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/0xMudit/qq-motion-video/internal/video"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	mediaDir := os.Getenv("MEDIA_DIR")
	if mediaDir == "" {
		mediaDir = "./data/media"
	}

	app, err := video.NewServer(mediaDir, os.Getenv("FFMPEG_PATH"), os.Getenv("CORS_ALLOWED_ORIGIN"))
	if err != nil {
		log.Fatal(err)
	}
	supabaseURL, supabaseKey := os.Getenv("SUPABASE_URL"), os.Getenv("SUPABASE_ANON_KEY")
	if supabaseURL != "" || supabaseKey != "" {
		if err := app.SetSupabaseAuth(supabaseURL, supabaseKey); err != nil {
			log.Fatal(err)
		}
	}
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("QQ Motion Video API listening on :%s; media directory %s", port, mediaDir)
	log.Fatal(server.ListenAndServe())
}
