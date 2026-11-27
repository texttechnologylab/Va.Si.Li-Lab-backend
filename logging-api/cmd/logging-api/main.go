// Command logging-api receives Va.Si.Li-Lab study data (segment files) and stores it in ClickHouse.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/api"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clickhouse"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("logging-api stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	keys := splitKeys(os.Getenv("LOGGING_API_KEYS"))
	if len(keys) == 0 {
		return errors.New("LOGGING_API_KEYS must contain at least one key")
	}
	maxBodyMB, err := envInt("LOGGING_API_MAX_BODY_MB", 16)
	if err != nil {
		return err
	}
	maxSegmentMB, err := envInt("LOGGING_API_MAX_SEGMENT_MB", 64)
	if err != nil {
		return err
	}

	client := clickhouse.New(
		env("CLICKHOUSE_URL", "http://localhost:8123"),
		env("CLICKHOUSE_DATABASE", "vasili_logging"),
		env("CLICKHOUSE_USER", "logging"),
		os.Getenv("CLICKHOUSE_PASSWORD"))
	st := store.NewClickHouseStore(client)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := waitForDatabase(ctx, st); err != nil {
		return err
	}
	if err := st.Migrate(ctx); err != nil {
		return err
	}

	handler := api.NewServer(st, api.Config{
		Keys:                 keys,
		OperatorKeys:         splitKeys(os.Getenv("LOGGING_API_OPERATOR_KEYS")),
		MaxBodyBytes:         int64(maxBodyMB) << 20,
		MaxUncompressedBytes: int64(maxSegmentMB) << 20,
		Limits:               protocol.DefaultLimits(),
	})
	server := &http.Server{
		Addr:              env("LOGGING_API_ADDR", ":8020"),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
	}

	errs := make(chan error, 1)
	go func() {
		slog.Info("logging-api listening", "addr", server.Addr)
		errs <- server.ListenAndServe()
	}()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func waitForDatabase(ctx context.Context, st *store.ClickHouseStore) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		err := st.Ping(ctx)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		slog.Info("waiting for ClickHouse", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func splitKeys(value string) []string {
	var keys []string
	for _, key := range strings.Split(value, ",") {
		if key = strings.TrimSpace(key); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, errors.New(name + " must be a positive integer")
	}
	return n, nil
}
