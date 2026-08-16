// Command app starts the training attendance service on port 8119.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/benzhi/training-attendance/internal/service"
	"github.com/benzhi/training-attendance/internal/store"
	transport "github.com/benzhi/training-attendance/internal/transport/http"
)

const (
	defaultPort = "8119"
	defaultData = "/data/app.db"
	envDataDir  = "DATA_DIR"
	envPort     = "PORT"
)

func main() {
	port := os.Getenv(envPort)
	if port == "" {
		port = defaultPort
	}

	dbPath := defaultData
	if dir := os.Getenv(envDataDir); dir != "" {
		// Ensure the data directory exists for the SQLite file.
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("create data dir %s: %v", dir, err)
		}
		dbPath = filepath.Join(dir, "app.db")
	}

	// When running locally (no DATA_DIR, default /data absent), fall back to ./data.
	if _, err := os.Stat("/data"); err != nil && os.Getenv(envDataDir) == "" {
		_ = os.MkdirAll("./data", 0o755)
		dbPath = "./data/app.db"
	}

	log.Printf("opening database at %s", dbPath)
	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.DB.Close()

	// Seed sample course categories.
	if err := st.SeedCategories(); err != nil {
		log.Printf("seed categories: %v", err)
	}

	threshold, terr := service.ParseThreshold(os.Getenv("CERT_ATTENDANCE_THRESHOLD"))
	if terr != nil {
		log.Printf("invalid CERT_ATTENDANCE_THRESHOLD %q, using default %.2f: %v",
			os.Getenv("CERT_ATTENDANCE_THRESHOLD"), service.DefaultAttendanceThreshold, terr)
	}
	svc := service.NewWithConfig(st, service.Config{AttendanceThreshold: threshold})
	log.Printf("certificate attendance threshold: %.2f", svc.Threshold())
	handler := transport.Router(svc)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Graceful shutdown on SIGINT/SIGTERM.
	go func() {
		log.Printf("training attendance service listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	log.Println("service stopped")
}
