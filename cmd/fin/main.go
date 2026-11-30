//line docs/07-Application-Entry-and-Tests.md:14
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fin/internal/store"
	"fin/internal/web"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	dbPath := flag.String("db", "./fin.db", "Path to SQLite database file")
	sampleDir := flag.String("samples", "./testdata", "Directory containing sample UK CSV files")
	flag.Parse()

	st, err := store.OpenSQLite(*dbPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()

	if err := st.SeedDefaultCategories(context.Background()); err != nil {
		log.Fatalf("seed default categories: %v", err)
	}

	srv, err := web.NewServer(st, *sampleDir)
	if err != nil {
		log.Fatalf("initialize web server: %v", err)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Fin listening on http://%s (db: %s)", *addr, *dbPath)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Println("Fin shut down cleanly.")
}
