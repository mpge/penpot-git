package panel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// Listen serves until ctx ends, then lets the current run and requests finish.
func (s *Server) Listen(ctx context.Context, addr string) error {
	httpServer := &http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	failed := make(chan error, 1)
	go func() { failed <- httpServer.ListenAndServe() }()
	slog.Info("listening", "address", addr)
	scheduleCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { s.RunSchedule(scheduleCtx); close(done) }()
	var err error
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	cancel()
	<-done
	shutdown, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	if cerr := httpServer.Shutdown(shutdown); err == nil {
		err = cerr
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
