package otel

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
)

func TestProviderDisabledAndMissingExporters(t *testing.T) {
	p, err := New(Config{})
	require.NoError(t, err)
	require.False(t, p.Enabled())
	require.Nil(t, p.LoggerProvider())
	require.NoError(t, p.Flush(t.Context()))
	require.NoError(t, p.Shutdown(t.Context()))
	uninitialized := Provider{config: Config{Enabled: true}}
	require.NoError(t, uninitialized.Flush(t.Context()))
	require.NoError(t, uninitialized.Shutdown(t.Context()))
	_, err = New(Config{Enabled: true})
	require.ErrorContains(t, err, "no log writer or endpoint")
}

func TestProviderFlushesFileAndOTLP(t *testing.T) {
	var file bytes.Buffer
	received := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/logs" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	p, err := New(Config{
		Enabled: true, ServiceName: "synthetic-recorder", BatchTimeout: 2 * time.Second,
		LogWriter: &file, Endpoint: strings.TrimPrefix(server.URL, "http://"), Insecure: true,
	})
	require.NoError(t, err)
	require.True(t, p.Enabled())
	defer p.Shutdown(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	logger := slog.New(otelslog.NewHandler("test", otelslog.WithLoggerProvider(p.LoggerProvider())))
	logger.InfoContext(ctx, "synthetic event")
	require.NoError(t, p.Flush(ctx))
	require.Contains(t, file.String(), "synthetic event")
	require.Contains(t, file.String(), "synthetic-recorder")
	select {
	case data := <-received:
		require.Contains(t, string(data), "synthetic event")
	case <-ctx.Done():
		t.Fatal("OTLP server did not receive the log")
	}
	require.NoError(t, p.Shutdown(ctx))
}

func TestProviderPropagatesCancelledFlushAndShutdown(t *testing.T) {
	p, err := New(Config{Enabled: true, LogWriter: io.Discard, BatchTimeout: time.Second})
	require.NoError(t, err)
	defer p.Shutdown(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, p.Flush(ctx), context.Canceled)
	require.ErrorIs(t, p.Shutdown(ctx), context.Canceled)
}

func TestProviderExporterInitializationErrors(t *testing.T) {
	want := errors.New("synthetic exporter setup error")
	_, err := newProvider(Config{Enabled: true, LogWriter: io.Discard},
		func(...stdoutlog.Option) (*stdoutlog.Exporter, error) { return nil, want }, nil)
	require.ErrorIs(t, err, want)
	require.ErrorContains(t, err, "create file log exporter")

	_, err = newProvider(Config{Enabled: true, LogWriter: io.Discard, Endpoint: "localhost"},
		stdoutlog.New, func(context.Context, ...otlploghttp.Option) (*otlploghttp.Exporter, error) {
			return nil, want
		})
	require.ErrorIs(t, err, want)
	require.ErrorContains(t, err, "create OTLP log exporter")
}
