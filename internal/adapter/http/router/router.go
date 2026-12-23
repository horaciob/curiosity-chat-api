package router

import (
	"fmt"
	"net/http"
	"os"

	"github.com/horaciobranciforte/curiosity-chat-api/internal/infrastructure/internalkeys"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/infrastructure/requestid"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/infrastructure/telemetry"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/adapter/http/handler"
	custommiddleware "github.com/horaciobranciforte/curiosity-chat-api/internal/adapter/http/middleware"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/infrastructure/logger"
	"go.uber.org/zap"
)

func NewRouter(
	healthHandler *handler.HealthHandler,
	conversationHandler *handler.ConversationHandler,
	messageHandler *handler.MessageHandler,
	wsHandler *handler.WSHandler,
	internalHandler *handler.InternalHandler,
	tokenValidator custommiddleware.TokenValidator,
	internalKeys *internalkeys.Set,
	allowedOrigins []string,
) *chi.Mux {
	r := chi.NewRouter()

	r.Use(chimiddleware.RequestID)
	r.Use(telemetry.RouteName)
	r.Use(requestid.Echo)
	// X-Forwarded-For only from TRUSTED_PROXIES; otherwise anyone could pick their own
	// rate-limit bucket by sending a new address with every request.
	trusted, err := custommiddleware.ParseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		panic("TRUSTED_PROXIES: " + err.Error())
	}
	r.Use(custommiddleware.TrustedRealIP(trusted))
	r.Use(custommiddleware.Metrics)
	// Above everything that can answer on its own. A 429, a 413 or a recovered panic without
	// CORS headers reaches the browser as an opaque "Network Error", and preflights must not
	// use up the caller's rate limit.
	//
	// CORS middleware with logging
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if r.Method == http.MethodOptions {
				logger.Info("[CORS] Preflight request received",
					zap.String("origin", origin),
					zap.String("method", r.Method),
					zap.String("path", r.URL.Path),
					zap.String("access_control_request_method", r.Header.Get("Access-Control-Request-Method")),
					zap.String("access_control_request_headers", r.Header.Get("Access-Control-Request-Headers")),
				)
			}
			next.ServeHTTP(w, r)
		})
	})

	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: allowedOrigins,
		AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions},
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-Internal-Key"},
		ExposedHeaders: []string{"Retry-After"},
	}))

	// Compression wraps the response writer, which a WebSocket upgrade cannot go through.
	r.Use(custommiddleware.SkipForWebSocket(chimiddleware.Compress(5, "application/json", "application/vnd.api+json")))
	r.Use(custommiddleware.NewRateLimiter(custommiddleware.DefaultRateLimiterConfig()).Middleware)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)

	// Swagger UI
	r.Get("/swagger/doc.json", swaggerDocHandler)
	r.Get("/swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/", http.StatusMovedPermanently)
	})
	r.Get("/swagger/", swaggerUIHandler)

	// Scrape endpoint at the root, matching the other services so one scrape config covers
	// all three.
	r.Method(http.MethodGet, "/metrics", promhttp.Handler())

	// Service-to-service routes, at the root like the other services.
	r.Route("/internal", func(r chi.Router) {
		r.Use(custommiddleware.InternalAuthenticateKeys(internalKeys))
		r.Post("/users/{userID}/events", internalHandler.Events)
	})

	r.Get("/health", healthHandler.Health)

	r.Route("/api/v1", func(r chi.Router) {

		// WebSocket — auth via first frame (no middleware needed)
		r.Get("/ws", wsHandler.ServeWS)

		// Protected routes
		r.Group(func(r chi.Router) {
			r.Use(custommiddleware.Authenticate(tokenValidator))

			r.Route("/conversations", func(r chi.Router) {
				r.Post("/", conversationHandler.Create)
				r.Get("/", conversationHandler.List)
				r.Get("/{id}", conversationHandler.Get)
				r.Get("/{id}/messages", messageHandler.List)
				r.Post("/{id}/messages", messageHandler.Send)
			})
		})
	})

	return r
}

func swaggerDocHandler(w http.ResponseWriter, r *http.Request) {
	data, err := os.ReadFile("docs/swagger.json")
	if err != nil {
		http.Error(w, "swagger.json not found — run make docs", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data) //nolint:errcheck
}

func swaggerUIHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!DOCTYPE html>
<html>
<head>
  <title>Curiosity Chat API — Swagger UI</title>
  <meta charset="utf-8"/>
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="stylesheet" type="text/css" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
<div id="swagger-ui"></div>
<script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>
  SwaggerUIBundle({
    url: "/swagger/doc.json",
    dom_id: "#swagger-ui",
    presets: [SwaggerUIBundle.presets.apis, SwaggerUIBundle.SwaggerUIStandalonePreset],
    layout: "BaseLayout",
    deepLinking: true,
  })
</script>
</body>
</html>`)
}
