package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"go-vod/internal/config"
	"go-vod/internal/handlers"
	"go-vod/internal/logger"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"
)

var version = "dev"
var commit = "unknown"

// An installed archive is self-contained. Development binaries can also
// pick up the project config when launched from the project directory.
func defaultConfig() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for _, dir := range []string{filepath.Dir(exe), cwd} {
		name := filepath.Join(dir, "config.json")
		if _, err := os.Stat(name); err == nil {
			return name, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

func main() { os.Exit(run()) }
func run() int {
	configPath := flag.String("config", "", "configuration JSON file")
	check := flag.Bool("check", false, "validate configuration and optional FFmpeg capabilities")
	showVersion := flag.Bool("version", false, "show build version")
	flag.Parse()
	if *showVersion {
		fmt.Printf("go-vod %s (%s)\n", version, commit)
		return 0
	}
	if *configPath == "" {
		path, err := defaultConfig()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if path != "" {
			if err = os.Chdir(filepath.Dir(path)); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			*configPath = path
		}
	}
	c, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Honor a stricter host GOMEMLIMIT, including container service settings.
	if limit := c.MemoryLimitMiB << 20; limit < debug.SetMemoryLimit(-1) {
		debug.SetMemoryLimit(limit)
	}
	log, closer, err := logger.New(c.LogPath, c.LogLevel)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if closer != nil {
		defer closer.Close()
	}
	router, err := handlers.NewRouter(c, log, version)
	if err != nil {
		log.Error("initialization failed", "error", err)
		return 1
	}
	defer router.Close()
	var tlsConf *tls.Config
	if c.TLSCertFile != "" {
		pair, err := tls.LoadX509KeyPair(c.TLSCertFile, c.TLSKeyFile)
		if err != nil {
			log.Error("invalid TLS certificate or key", "error", err)
			return 1
		}
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	if *check {
		fmt.Printf("configuration and enabled capabilities: OK (file=%q, mode=%s, locations=%d, tls=%t)\n", *configPath, c.Mode, len(c.Locations), tlsConf != nil)
		return 0
	}
	server := &http.Server{Addr: c.Listen, Handler: router, TLSConfig: tlsConf, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() {
		log.Info("go-vod started", "listen", c.Listen, "mode", c.Mode, "config", *configPath, "locations", len(c.Locations), "max_concurrent_requests", c.MaxConcurrentRequests, "memory_limit_mib", debug.SetMemoryLimit(-1)>>20, "tls", tlsConf != nil, "version", version)
		if tlsConf != nil {
			done <- server.ListenAndServeTLS("", "")
			return
		}
		done <- server.ListenAndServe()
	}()
	select {
	case err = <-done:
		if err != http.ErrServerClosed {
			log.Error("server failed", "error", err)
			return 1
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err = server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			log.Error("shutdown deadline", "error", err)
		}
	}
	return 0
}
