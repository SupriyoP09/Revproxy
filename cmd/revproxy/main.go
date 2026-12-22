package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SupriyoP09/revproxy/internal/balancer"
	"github.com/SupriyoP09/revproxy/internal/config"
	"github.com/SupriyoP09/revproxy/internal/proxy"
	"github.com/SupriyoP09/revproxy/internal/middleware"
	"github.com/joho/godotenv"
	"golang.org/x/time/rate"
)

func main() {
	_ = godotenv.Load(".env")

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	var h http.Handler = proxy.New(balancer.New(cfg.Origins))
	h = middleware.RateLimit(rate.NewLimiter(10, 20), h)
	h = middleware.Auth(cfg.SecretToken, h)
	h = middleware.Logging(h)

	srv := &http.Server{
		Addr:   ":" + cfg.Port,
		Handler: h,
		ReadTimeout:  5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("Starting server on port %s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Server closed: %v", err)
		}
	}()

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("Server forced to shutdown: %v", err)
	}
	log.Println("Server exiting")
}