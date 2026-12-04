package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"logrelay/internal/relay"
)

func main() {
	configPath := flag.String("c", "relay.yaml", "configuration file")
	flag.Parse()
	cfg, err := relay.LoadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	if err := relay.Prepare(cfg); err != nil {
		log.Fatal(err)
	}
	store, err := relay.OpenStore(cfg.DataDir+"/logrelay.db", cfg.Lease.Duration, cfg.MaxPending.Duration)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	server := relay.NewServer(store, cfg)
	httpServer := &http.Server{Addr: cfg.Listen, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go server.Maintenance(ctx)
	go func() {
		fmt.Printf("logrelay-relay listening on %s\n", cfg.Listen)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdown)
}
