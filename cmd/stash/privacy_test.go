package main

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestPrivateHTTP(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	defer provider.Shutdown(t.Context())
	mux := http.NewServeMux()
	for _, path := range []string{"/items/page", "/similar", "/items/{id}/preview", "/items/{id}/file"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("q") != "private-query" ||
				(strings.Contains(path, "{id}") && r.PathValue("id") != "private-id") {
				t.Fatal("routing or query lost")
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	handler := privateHTTP(mux, otelhttp.WithTracerProvider(provider))
	for _, path := range []string{"/items/page", "/similar", "/items/private-id/preview", "/items/private-id/file"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path+"?q=private-query", nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("unexpected status %d", w.Code)
		}
	}
	if len(spans.Ended()) != 4 || !strings.Contains(logs.String(), "/items/{id}/preview") {
		t.Fatal("missing HTTP telemetry")
	}
	for _, span := range spans.Ended() {
		if strings.Contains(fmt.Sprint(span.Name(), span.Attributes(), logs.String()), "private-") {
			t.Fatal("private URL in telemetry")
		}
	}
}
