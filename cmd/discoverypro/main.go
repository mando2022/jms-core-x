package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"discoverypro/internal/api"
	"discoverypro/internal/licensing"
	"discoverypro/internal/netif"
	"discoverypro/internal/product"
	"discoverypro/internal/sniffer"
)

const restoredExitCode = 75

func main() {
	child := flag.Bool("worker", false, "internal: run one Core-X server process")
	version := flag.Bool("version", false, "print version and licensing build policy")
	flag.Parse()
	if *version {
		fmt.Printf("%s %s (license enforcement: %t)\n", product.Name, product.Version, licensing.EnforcementEmbedded())
		if licensing.QAEmbedded() {
			fmt.Println("QA ONLY — local test build using disposable data")
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *child {
		code, err := serve(ctx)
		if err != nil {
			log.Printf("Core-X stopped: %v", err)
		}
		os.Exit(code)
	}
	if err := supervise(ctx); err != nil {
		log.Fatal(err)
	}
}

func supervise(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	// Use the package's frontend when the EXE was launched from elsewhere.
	if _, err := os.Stat(filepath.Join(dir, "frontend-v2", "dist", "index.html")); err == nil {
		if err := os.Chdir(dir); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, exe, "-worker")
		cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		err := cmd.Run()
		if ctx.Err() != nil || err == nil {
			return nil
		}
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != restoredExitCode {
			return fmt.Errorf("Core-X worker failed: %w", err)
		}
		log.Println("Starting Core-X with the restored data")
	}
	return nil
}

func serve(ctx context.Context) (int, error) {
	addr := strings.TrimSpace(os.Getenv("COREX_LISTEN_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8585"
	}
	certFile := strings.TrimSpace(os.Getenv("COREX_TLS_CERT_FILE"))
	keyFile := strings.TrimSpace(os.Getenv("COREX_TLS_KEY_FILE"))
	if (certFile == "") != (keyFile == "") {
		return 1, errors.New("COREX_TLS_CERT_FILE and COREX_TLS_KEY_FILE must be configured together")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return 1, fmt.Errorf("invalid COREX_LISTEN_ADDR: %w", err)
	}
	ip := net.ParseIP(host)
	local := strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	if licensing.QAEmbedded() {
		if !local {
			return 1, errors.New("the QA executable can only bind to loopback")
		}
		if v := strings.TrimSpace(os.Getenv("COREX_DATA_DIR")); v == "" {
			dir, err := os.UserCacheDir()
			if err != nil {
				return 1, err
			}
			if err := os.Setenv("COREX_DATA_DIR", filepath.Join(dir, "JMS", "CoreX-REV28-QA")); err != nil {
				return 1, err
			}
		}
		log.Println("QA ONLY: source validation and local testing; not a licensed public release")
	}
	requireTLS := envBool("COREX_REQUIRE_TLS") || envBool("COREX_PRODUCTION") || (licensing.EnforcementEmbedded() && !local)
	if requireTLS && certFile == "" {
		return 1, errors.New("TLS is required; configure COREX_TLS_CERT_FILE and COREX_TLS_KEY_FILE")
	}
	if licensing.EnforcementEmbedded() {
		if err := licensing.ValidateEmbeddedBuild(); err != nil {
			return 1, err
		}
		if _, err := os.Stat(filepath.Join("frontend-v2", "dist", "index.html")); err != nil {
			return 1, errors.New("the built frontend is missing; extract the entire Core-X package")
		}
	}
	// Core-X remains usable for manual inventory without packet capture.
	if !envBool("COREX_DISABLE_ANNOUNCEMENT_DISCOVERY") {
		if interfaces, err := netif.LoadInterfaces(); err != nil {
			log.Printf("Discovery capture unavailable (install Npcap on Windows): %v", err)
		} else {
			go sniffer.Start(interfaces)
		}
		go sniffer.StartUbntDiscovery()
		go sniffer.StartMndpDiscovery()
		go sniffer.StartSSDPDiscovery()
	}

	srv := api.NewServer()
	restart := make(chan struct{}, 1)
	srv.SetRestoreRestart(func() {
		select {
		case restart <- struct{}{}:
		default:
		}
	})
	httpServer := &http.Server{
		Addr: addr, Handler: srv, ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20,
	}
	finished := make(chan error, 1)
	go func() {
		if certFile != "" {
			log.Printf("Core-X running with HTTPS on %s", addr)
			finished <- httpServer.ListenAndServeTLS(certFile, keyFile)
		} else {
			log.Printf("Core-X running with HTTP on %s", addr)
			finished <- httpServer.ListenAndServe()
		}
	}()
	shutdown := func() {
		limit, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(limit); err != nil {
			_ = httpServer.Close()
		}
	}
	select {
	case <-ctx.Done():
		shutdown()
		return 0, nil
	case <-restart:
		shutdown()
		return restoredExitCode, nil
	case err := <-finished:
		return 1, err
	}
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
