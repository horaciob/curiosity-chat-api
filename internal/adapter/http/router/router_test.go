package router

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/horaciobranciforte/curiosity-chat-api/internal/infrastructure/internalkeys"

	"github.com/go-chi/chi/v5"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/adapter/http/handler"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTokens struct{}

func (stubTokens) Validate(tok string) (string, error) {
	if tok == "good" {
		return "user-1", nil
	}
	return "", assert.AnError
}

func newTestRouter() *chi.Mux {
	hub := ws.NewHub()
	return NewRouter(handler.NewHealthHandler(), &handler.ConversationHandler{}, &handler.MessageHandler{},
		&handler.WSHandler{}, handler.NewInternalHandler(hub), stubTokens{}, internalkeys.Single("key"), nil)
}

// The route table is the API contract (API.md).
func TestRouteTableMatchesContract(t *testing.T) {
	var got []string
	require.NoError(t, chi.Walk(newTestRouter(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/swagger") {
			got = append(got, method+" "+strings.TrimSuffix(route, "/"))
		}
		return nil
	}))
	sort.Strings(got)
	want := []string{
		"GET /api/v1/conversations",
		"GET /api/v1/conversations/{id}",
		"GET /api/v1/conversations/{id}/messages",
		"GET /api/v1/ws",
		"GET /health",
		"GET /metrics",
		"POST /api/v1/conversations",
		"POST /api/v1/conversations/{id}/messages",
		"POST /internal/users/{userID}/events",
	}
	assert.Equal(t, want, got)
}

func TestConversationsRequireToken(t *testing.T) {
	r := newTestRouter()
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/conversations", nil))
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestInternalEventsRequireKeyAndValidJSON(t *testing.T) {
	r := newTestRouter()
	send := func(key, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/internal/users/u1/events", strings.NewReader(body))
		if key != "" {
			req.Header.Set("X-Internal-Key", key)
		}
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		return rr.Code
	}
	assert.Equal(t, http.StatusUnauthorized, send("", `{"type":"notification"}`))
	assert.Equal(t, http.StatusUnauthorized, send("wrong", `{"type":"notification"}`))
	assert.Equal(t, http.StatusBadRequest, send("key", `not json`))
	assert.Equal(t, http.StatusNoContent, send("key", `{"type":"notification"}`))
}

// A 429 is written by the limiter itself: without CORS headers the browser hides it from the
// panel, which then reports a "Network Error" and cannot wait and retry.
func TestRateLimitedResponsesCarryCORSHeaders(t *testing.T) {
	r := newTestRouter()

	send := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/health", nil)
		req.Header.Set("Origin", "http://localhost:3000")
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", http.MethodGet)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Preflights do not use up the limit…
	for range 100 {
		assert.NotEqual(t, http.StatusTooManyRequests, send(http.MethodOptions).Code)
	}
	// …and once it is used up, the refusal is readable from the browser.
	for range 100 {
		if w := send(http.MethodGet); w.Code == http.StatusTooManyRequests {
			assert.NotEmpty(t, w.Header().Get("Access-Control-Allow-Origin"))
			assert.NotEmpty(t, w.Header().Get("Retry-After"))
			return
		}
	}
	t.Fatal("the limiter never refused a request")
}
