package serv

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type timedOutResponseWriter struct{ *httptest.ResponseRecorder }

func (timedOutResponseWriter) Write([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

func TestResponseHandlerWriteTimeout(t *testing.T) {
	w := timedOutResponseWriter{httptest.NewRecorder()}
	req := httptest.NewRequest("POST", "/api/v1/graphql", nil)
	svc := &graphjinService{}
	svc.responseHandler(req.Context(), w, req, time.Now(), core.RequestConfig{}, &core.Result{}, nil)
}

func TestGraphQLRequestLogging(t *testing.T) {
	dbPath := createSQLiteDBFile(t, "app.sqlite3", true)
	svc := newControlPlaneGraphQLTestServiceWithConfig(t, MCPConfig{}, dbPath, func(conf *Config) {
		conf.LogLevel = "debug"
		conf.Debug = true
		conf.LogVars = true
		conf.Core.Sources[0].Access.Read = core.AccessModeAuthenticated
	})
	logCore, observed := observer.New(zap.DebugLevel)
	svc.zlog = zap.New(logCore)
	svc.log = svc.zlog.Sugar()
	spans := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	svc.tracer = tracerProvider.Tracer("test")
	hs := &HttpService{}
	hs.Store(svc)
	handler := hs.apiV1GraphQL(nil)

	for _, tc := range []struct {
		name, field string
		wantError   bool
	}{
		{name: "success", field: "name"},
		{name: "failure", field: "missing_column", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := url.Values{
				"query":     {`query Lookup($name: String!) { users(where: {name: {eq: $name}}) { ` + tc.field + ` } }`},
				"variables": {`{"name":"Ada"}`},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/graphql?"+params.Encode(), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req.WithContext(sourceModeUserTestContext()))

			var result core.Result
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			entries := observed.TakeAll()
			if tc.wantError {
				if len(result.Errors) == 0 || len(entries) != 1 || entries[0].Message != "query failed" || entries[0].Level != zap.ErrorLevel {
					t.Fatalf("expected logged query failure, got response %s and logs %v", w.Body, entries)
				}
				fields := entries[0].ContextMap()
				if fields["sql"] != nil || fields["vars"] != nil || fields["name"] != "Lookup" {
					t.Fatalf("unexpected failure log fields: %v", fields)
				}
				return
			}
			if len(result.Errors) != 0 || !strings.Contains(string(result.Data), "Ada") || len(entries) != 0 {
				t.Fatalf("expected silent query success, got response %s and logs %v", w.Body, entries)
			}
		})
	}
	for _, span := range spans.Ended() {
		for _, attr := range span.Attributes() {
			if attr.Key == "http.path" && attr.Value.AsString() != "/api/v1/graphql" {
				t.Fatalf("request trace included the query string: %s", attr.Value.AsString())
			}
		}
	}
}
