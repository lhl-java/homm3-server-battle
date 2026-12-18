package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lhl-java/homm3-server-battle/internal/config"
	"github.com/lhl-java/homm3-server-battle/internal/ws"
)

func main() {
	cfg := config.LoadFromEnv()
	srv := ws.NewServer(cfg)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("homm3 standalone battle server listening on %s (llm_config=%s)", cfg.ListenAddr, cfg.FreeLLMConfigPath)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("battle server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Println("homm3 standalone battle server stopped cleanly")
}
