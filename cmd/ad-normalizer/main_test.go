package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/matryer/is"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTraceQueryStrings(t *testing.T) {
	cases := []struct {
		name              string
		traceQueryStrings bool
		wantTraced        bool
	}{
		{"on", true, true},
		{"off", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			recorder := tracetest.NewSpanRecorder()
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
			defer otel.SetTracerProvider(previous)

			var handled string
			handler := setupMiddleWare(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handled = r.URL.Query().Get("consent")
			}), "api", true, c.traceQueryStrings)
			request := httptest.NewRequest(http.MethodGet, "/vast?consent=secret", nil)
			handler.ServeHTTP(httptest.NewRecorder(), request)

			is.Equal(handled, "secret") // the handler always gets the query string
			spans := recorder.Ended()
			is.Equal(len(spans), 1)
			path, traced := "", false
			for _, attribute := range spans[0].Attributes() {
				if attribute.Key == "url.path" {
					path = attribute.Value.AsString()
				}
				traced = traced || strings.Contains(attribute.Value.String(), "secret")
			}
			is.Equal(path, "/vast") // other attributes are kept
			is.Equal(traced, c.wantTraced)
		})
	}
}
