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
	"strings"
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
	acmeDir := flag.String("acme-dir", "/etc/byonas/acme", "where byonasd puts the certificate it gets from Let's Encrypt; served once it is there")
	redirect := flag.String("redirect", "", "also serve plain HTTP on this address, such as :80, that only sends browsers to HTTPS")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	tlsConfig, covers, err := tlsFor(log, *listen, *certFile, *keyFile, *stateDir, *acmeDir)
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
	case covers != nil:
		opts.PasskeyHost = covers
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

	if *redirect != "" && tlsConfig != nil {
		go serveRedirect(ctx, log, *redirect, *listen)
	}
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
// or the Let's Encrypt certificate of byonasd with a self-signed one until
// it is there. covers is set in that last case.
func tlsFor(log *slog.Logger, listen, certFile, keyFile, stateDir, acmeDir string) (cfg *tls.Config, covers func(string) bool, err error) {
	switch {
	case certFile != "" || keyFile != "":
		if certFile == "" || keyFile == "" {
			return nil, nil, errors.New("give both -tls-cert and -tls-key")
		}
		cfg, err = tlsconf.Files(log, certFile, keyFile)
		return cfg, nil, err
	case isLoopback(listen):
		return nil, nil, nil
	default:
		return tlsconf.Managed(log, acmeDir, filepath.Join(stateDir, "tls"))
	}
}

// serveRedirect answers plain HTTP on addr by sending the browser to the
// same page over HTTPS, on the port of listen.
func serveRedirect(ctx context.Context, log *slog.Logger, addr, listen string) {
	_, port, _ := net.SplitHostPort(listen)
	srv := &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if h, _, err := net.SplitHostPort(r.Host); err == nil {
				host = h
			}
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			if port != "443" {
				host += ":" + port
			}
			http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
		}),
	}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Info("redirecting plain http to https", "listen", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("the redirect stopped", "err", err)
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
