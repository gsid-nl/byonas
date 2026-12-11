// byonas-web serves the byonas interface and asks byonasd for everything that
// needs root. It runs as its own unprivileged user.
//
// Until login exists it listens on localhost only; reach it over an SSH tunnel.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/webapp"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8090", "address to serve on")
	socket := flag.String("socket", "/run/byonas/byonasd.sock", "byonasd's unix socket")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              *listen,
		Handler:           webapp.NewHandler(log, *socket),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()

	log.Info("serving", "listen", *listen, "socket", *socket)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("byonas-web stopped", "err", err)
		os.Exit(1)
	}
}
