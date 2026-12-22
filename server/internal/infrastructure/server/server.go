package server

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
)

// Server represents the HTTP server
type Server struct {
	app      *fiber.App
	cfg      *config.Config
	db       database.Database
	services *BackgroundServices

	// stopBackground cancels the background services' context; bgDone is
	// closed once they have all returned, so shutdown can wait for them.
	stopBackground context.CancelFunc
	bgDone         chan struct{}
}

// New creates a new Server instance
func New(cfg *config.Config, db database.Database) *Server {
	// Honour the configured limits, falling back to safe defaults when unset
	// (zero) so directly-constructed configs and tests keep working.
	bodyLimit := int(cfg.Security.MaxRequestSize)
	if bodyLimit <= 0 {
		bodyLimit = int(config.DefaultMaxRequestSize)
	}
	reqTimeout := cfg.Security.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = 30 * time.Second
	}

	app := fiber.New(fiber.Config{
		AppName:      "CalDAV Server",
		ReadTimeout:  reqTimeout,
		WriteTimeout: reqTimeout,
		IdleTimeout:  120 * time.Second,
		BodyLimit:    bodyLimit,
		RequestMethods: append(fiber.DefaultMethods,
			"PROPFIND", "PROPPATCH", "MKCOL", "COPY", "MOVE", "LOCK", "UNLOCK", "REPORT", "MKCALENDAR",
		),
	})

	SetupMiddleware(app, cfg)
	services := SetupRoutes(app, db, cfg)

	return &Server{
		app:      app,
		cfg:      cfg,
		db:       db,
		services: services,
	}
}

// startBackground launches the long-running jobs SetupRoutes built.
//
// They are started explicitly rather than from SetupRoutes because a goroutine
// spawned during wiring has no owner: tests construct a Server per case, and
// each one would leave a worker polling the database for the rest of the run.
func (s *Server) startBackground() {
	if s.services == nil {
		return
	}
	var runners []func(context.Context)
	if s.services.SubscriptionWorker != nil {
		runners = append(runners, s.services.SubscriptionWorker.Run)
	}
	if s.services.AlarmAckCleanup != nil {
		runners = append(runners, s.services.AlarmAckCleanup.Run)
	}
	if s.services.BirthdayCalendars != nil {
		runners = append(runners, s.services.BirthdayCalendars.Run)
	}
	if s.services.SyncLogPrune != nil {
		runners = append(runners, s.services.SyncLogPrune.Run)
	}
	if len(runners) == 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.stopBackground = cancel
	s.bgDone = done

	var wg sync.WaitGroup
	for _, run := range runners {
		wg.Add(1)
		go func(run func(context.Context)) {
			defer wg.Done()
			run(ctx)
		}(run)
	}
	go func() {
		wg.Wait()
		close(done)
	}()
}

// stopBackgroundAndWait cancels the background services and waits for them,
// bounded by ctx so a wedged job cannot hold shutdown open indefinitely.
func (s *Server) stopBackgroundAndWait(ctx context.Context) {
	if s.stopBackground == nil {
		return
	}
	s.stopBackground()
	select {
	case <-s.bgDone:
	case <-ctx.Done():
	}
}

// Run starts the server and listens for shutdown signals
func (s *Server) Run() error {
	// Start server in a goroutine
	addr := fmt.Sprintf("%s:%s", s.cfg.Server.Host, s.cfg.Server.Port)
	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("Server starting on %s\n", addr)
		var err error
		if s.cfg.TLS.Enabled {
			fmt.Printf("TLS Enabled. Cert: %s, Key: %s\n", s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile)
			err = s.app.Listen(addr, fiber.ListenConfig{
				CertFile:    s.cfg.TLS.CertFile,
				CertKeyFile: s.cfg.TLS.KeyFile,
			})
		} else {
			err = s.app.Listen(addr)
		}

		if err != nil {
			errCh <- err
		}
	}()

	s.startBackground()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	// Fail fast if the listener never came up; otherwise wait for a signal (M17).
	select {
	case err := <-errCh:
		return fmt.Errorf("server failed to start: %w", err)
	case <-quit:
	}
	fmt.Println("\nShutting down server...")

	// Create a deadline to wait for
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Stop the background jobs before closing the database they query.
	s.stopBackgroundAndWait(ctx)

	if err := s.app.ShutdownWithContext(ctx); err != nil {
		fmt.Printf("Server forced to shutdown: %v\n", err)
	}

	// Close database connection
	if err := s.db.Close(); err != nil {
		fmt.Printf("Error closing database: %v\n", err)
	}

	fmt.Println("Server exited cleanly")
	return nil
}

// Start binds a TCP listener on addr and serves HTTP in a background goroutine.
// It returns the actual bound address (useful when addr uses port 0) and any
// bind error. Intended for tests and embedded use; production should call Run()
// which handles signal-driven graceful shutdown. The returned address has the
// form "host:port" and never includes a scheme.
func (s *Server) Start(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	go func() {
		if err := s.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}); err != nil {
			fmt.Printf("Server listener exited: %v\n", err)
		}
	}()
	// Background jobs run here too, so an embedded/integration server is the
	// same server production runs; Shutdown stops them again.
	s.startBackground()
	return ln.Addr().String(), nil
}

// Shutdown gracefully stops the server. Intended for tests; production code
// should use Run() which installs its own signal-driven shutdown.
func (s *Server) Shutdown(ctx context.Context) error {
	s.stopBackgroundAndWait(ctx)
	return s.app.ShutdownWithContext(ctx)
}
