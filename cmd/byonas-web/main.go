// byonas-web serves the byonas interface and asks byonasd for everything that
// needs root. It runs as its own unprivileged user.
//
// HTTPS: with -tls-cert and -tls-key it serves those files (reloaded after a
// renewal). Without them it makes a self-signed certificate in -state-dir,
// except on a loopback address, where it serves plain HTTP for development
// and SSH tunnels.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/passkey"
	"github.com/gsid-nl/byonas/internal/tlsconf"
	"github.com/gsid-nl/byonas/internal/webapp"
)

func main() {
	listen := flag.String("listen", ":8443", "address to serve on")
	socket := flag.String("socket", "/run/byonas/byonasd.sock", "byonasd's unix socket")
	certFile := flag.String("tls-cert", "", "certificate file (full chain, PEM); must be readable by user byonas")
	keyFile := flag.String("tls-key", "", "private key file (PEM) for -tls-cert")
	stateDir := flag.String("state-dir", "/var/lib/byonas", "where byonas-web keeps passkeys, sessions and its self-signed certificate")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	tlsConfig, err := tlsFor(log, *listen, *certFile, *keyFile, *stateDir)
	if err != nil {
		log.Error("no certificate", "err", err)
		os.Exit(1)
	}
	passkeys, err := passkey.Open(filepath.Join(*stateDir, "passkeys.json"))
	if err != nil {
		log.Error("cannot read the passkeys", "err", err)
		os.Exit(1)
	}
	opts := webapp.Options{Socket: *socket, Passkeys: passkeys, SessionFile: filepath.Join(*stateDir, "sessions.json")}
	switch {
	case *certFile != "":
		opts.PasskeyHost = func(host string) bool { return tlsconf.Covers(tlsConfig, host) }
	case tlsConfig == nil:
		// Plain HTTP on loopback: browsers treat http://localhost as secure.
		opts.PasskeyHost = func(host string) bool { return host == "localhost" }
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              *listen,
		Handler:           webapp.NewHandler(log, opts),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		// A browser that refuses the self-signed certificate logs a TLS
		// handshake error per request; that is noise, not news.
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()

	if tlsConfig != nil {
		log.Info("serving https", "listen", *listen, "socket", *socket)
		err = srv.ListenAndServeTLS("", "")
	} else {
		log.Info("serving plain http on loopback", "listen", *listen, "socket", *socket)
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("byonas-web stopped", "err", err)
		os.Exit(1)
	}
}

// tlsFor decides how to serve: the configured files, plain HTTP on loopback,
// or a self-signed certificate.
func tlsFor(log *slog.Logger, listen, certFile, keyFile, stateDir string) (*tls.Config, error) {
	switch {
	case certFile != "" || keyFile != "":
		if certFile == "" || keyFile == "" {
			return nil, errors.New("give both -tls-cert and -tls-key")
		}
		return tlsconf.Files(log, certFile, keyFile)
	case isLoopback(listen):
		return nil, nil
	default:
		return tlsconf.SelfSigned(log, filepath.Join(stateDir, "tls"))
	}
}

func isLoopback(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
