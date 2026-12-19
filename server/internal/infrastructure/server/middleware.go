package server

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jherrma/caldav-server/internal/adapter/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/jherrma/caldav-server/internal/config"
)

// SetupMiddleware configures global middleware for the Fiber app
func SetupMiddleware(app *fiber.App, cfg *config.Config) {
	// Request ID
	app.Use(requestid.New())

	// Access log: failed requests only (status >= 400). Logging every request
	// buries the output in static-asset and polling lines; the full per-request
	// log is the CALDAV_LOG_PAYLOADS debug flag (which already covers failures,
	// so this stays off when it is on).
	if !cfg.LogPayloads {
		app.Use(errorLogger(slog.Default()))
	}

	// Debug payload logging (opt-in). Registered before auth and rate limiting
	// so rejected requests are visible too.
	if cfg.LogPayloads {
		slog.Warn("CALDAV_LOG_PAYLOADS is on: DAV request bodies are being logged. Debugging only.")
		app.Use(PayloadLogger(slog.Default()))
	}

	// Recover from panics
	app.Use(recover.New())

	// Security Headers
	if cfg.Security.Enabled {
		// Helmet
		app.Use(helmet.New(helmet.Config{
			XSSProtection:             "1; mode=block",
			ContentTypeNosniff:        "nosniff",
			XFrameOptions:             "DENY",
			ReferrerPolicy:            "strict-origin-when-cross-origin",
			CrossOriginEmbedderPolicy: "require-corp",
			CrossOriginOpenerPolicy:   "same-origin",
			CrossOriginResourcePolicy: "same-site",
			OriginAgentCluster:        "?1",
			XDNSPrefetchControl:       "off",
			XDownloadOptions:          "noopen",
		}))

		// HSTS
		if cfg.Security.HSTSEnabled {
			app.Use(func(c fiber.Ctx) error {
				if c.Protocol() == "https" {
					c.Set("Strict-Transport-Security", fmt.Sprintf("max-age=%d; includeSubDomains", cfg.Security.HSTSMaxAge))
				}
				return c.Next()
			})
		}

		// Permissions Policy
		app.Use(func(c fiber.Ctx) error {
			c.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=(), payment=()")
			return c.Next()
		})
	}

	// CORS
	app.Use(middleware.CORSMiddleware(cfg.CORS))

	// Rate Limiting
	app.Use(middleware.GlobalRateLimiter(cfg.RateLimit))
}

// errorLogger logs requests that ended with a 4xx/5xx status.
func errorLogger(logger *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		if status := c.Response().StatusCode(); status >= 400 {
			logger.Warn("http request failed",
				slog.String("method", c.Method()),
				slog.String("path", redactPath(c.Path())),
				slog.Int("status", status),
				slog.Duration("latency", time.Since(start)),
			)
		}
		return err
	}
}
