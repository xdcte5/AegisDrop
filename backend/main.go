package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(ctx); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	env := map[string]string{}
	for _, name := range []string{"UPLOADER_API_KEY", "BUCKET", "TABLE", "PUBLIC_URL"} {
		env[name] = os.Getenv(name)
		if env[name] == "" {
			return fmt.Errorf("%s is not set", name)
		}
	}
	if len(env["UPLOADER_API_KEY"]) < 16 {
		return errors.New("UPLOADER_API_KEY must be at least 16 characters")
	}

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}
	s := &server{
		apiKey:    env["UPLOADER_API_KEY"],
		publicURL: strings.TrimSuffix(env["PUBLIC_URL"], "/"),
		vaults:    newVaultStore(cfg, env["TABLE"]),
		files:     newFileStore(cfg, env["BUCKET"]),
		attempts:  newLimiter(5, time.Minute),
	}

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", srv.Addr)

	select {
	case err := <-failed:
		return fmt.Errorf("listen: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	return nil
}
