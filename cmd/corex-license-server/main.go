package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"discoverypro/internal/licenseserver"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = cmdKeygen(os.Args[2:])
	case "serve":
		err = cmdServe(os.Args[2:])
	case "code-create":
		err = cmdCodeCreate(os.Args[2:])
	case "license-list":
		err = cmdLicenseList(os.Args[2:])
	case "renew":
		err = cmdRenew(os.Args[2:])
	case "suspend", "resume", "revoke":
		err = cmdStatus(os.Args[1], os.Args[2:])
	case "rebind-code":
		err = cmdRebindCode(os.Args[2:])
	case "rebind":
		err = cmdRebind(os.Args[2:])
	case "audit":
		err = cmdAudit(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Core-X JMS License Server

Commands:
  keygen       Generate Ed25519 server signing key pair
  serve        Run activation/refresh HTTP service
  code-create  Create one-time monthly/annual activation code
  license-list List licenses
  renew        Renew a license by calendar month/year
  suspend      Suspend a license
  resume       Resume a license
  revoke       Permanently revoke a license
  rebind-code  Create one-time code for an explicit host replacement
  rebind       Emergency direct bind to a replacement host/install
  audit        Show recent license audit events`)
}

func cmdKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	privatePath := fs.String("private", "license_signing_private.key", "private key file")
	publicPath := fs.String("public", "license_signing_public.key", "public key file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if exists(*privatePath) || exists(*publicPath) {
		return errors.New("refusing to overwrite existing key file")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := writeSecretFile(*privatePath, []byte(base64.RawURLEncoding.EncodeToString(priv)+"\n")); err != nil {
		return err
	}
	if err := os.WriteFile(*publicPath, []byte(base64.RawURLEncoding.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("private=%s\npublic=%s\npublic_key_b64=%s\n", *privatePath, *publicPath, base64.RawURLEncoding.EncodeToString(pub))
	return nil
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	dbPath := fs.String("db", "license-server.db", "license database")
	keyPath := fs.String("private-key", "license_signing_private.key", "server signing private key")
	listen := fs.String("listen", "127.0.0.1:9443", "listen address")
	cert := fs.String("tls-cert", "", "TLS certificate file")
	key := fs.String("tls-key", "", "TLS key file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*cert == "") != (*key == "") {
		return errors.New("--tls-cert and --tls-key must be configured together")
	}
	if *cert == "" && !listenIsLoopback(*listen) {
		return errors.New("plain HTTP is allowed only on loopback; configure TLS for a non-loopback listener or reverse proxy from loopback")
	}
	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		return err
	}
	srv, err := licenseserver.Open(licenseserver.Config{DBPath: *dbPath, SigningKey: priv})
	if err != nil {
		return err
	}
	defer srv.Close()
	hs := &http.Server{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20}
	log.Printf("Core-X license server listening on %s", *listen)
	if *cert != "" {
		return hs.ListenAndServeTLS(*cert, *key)
	}
	return hs.ListenAndServe()
}

func cmdCodeCreate(args []string) error {
	fs, dbPath, keyPath := adminFlags("code-create")
	customer := fs.String("customer", "", "customer identifier")
	plan := fs.String("plan", "monthly", "monthly or annual")
	terms := fs.Int("terms", 1, "number of plan terms")
	actor := fs.String("actor", "admin-cli", "audit actor")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		code, err := s.CreateActivationCode(context.Background(), *customer, *plan, *terms, *actor)
		if err != nil {
			return err
		}
		fmt.Println(code)
		return nil
	})
}

func cmdLicenseList(args []string) error {
	fs, dbPath, keyPath := adminFlags("license-list")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		rows, err := s.ListLicenses(context.Background())
		if err != nil {
			return err
		}
		return printJSON(rows)
	})
}

func cmdRenew(args []string) error {
	fs, dbPath, keyPath := adminFlags("renew")
	id := fs.String("license", "", "license id")
	plan := fs.String("plan", "annual", "monthly or annual")
	terms := fs.Int("terms", 1, "number of terms")
	actor := fs.String("actor", "admin-cli", "audit actor")
	reason := fs.String("reason", "renewal", "audit reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*id) == "" {
		return errors.New("--license is required")
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		row, err := s.RenewLicense(context.Background(), *id, *plan, *terms, *actor, *reason)
		if err != nil {
			return err
		}
		return printJSON(row)
	})
}

func cmdStatus(command string, args []string) error {
	fs, dbPath, keyPath := adminFlags(command)
	id := fs.String("license", "", "license id")
	actor := fs.String("actor", "admin-cli", "audit actor")
	reason := fs.String("reason", command, "audit reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*id) == "" {
		return errors.New("--license is required")
	}
	status := command
	switch command {
	case "resume":
		status = "active"
	case "suspend":
		status = "suspended"
	case "revoke":
		status = "revoked"
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		row, err := s.SetLicenseStatus(context.Background(), *id, status, *actor, *reason)
		if err != nil {
			return err
		}
		return printJSON(row)
	})
}

func cmdRebindCode(args []string) error {
	fs, dbPath, keyPath := adminFlags("rebind-code")
	id := fs.String("license", "", "license id")
	actor := fs.String("actor", "admin-cli", "audit actor")
	reason := fs.String("reason", "", "required rebind reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*id) == "" {
		return errors.New("--license is required")
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		code, err := s.CreateRebindCode(context.Background(), *id, *actor, *reason)
		if err != nil {
			return err
		}
		fmt.Println(code)
		return nil
	})
}

func cmdRebind(args []string) error {
	fs, dbPath, keyPath := adminFlags("rebind")
	id := fs.String("license", "", "license id")
	host := fs.String("host", "", "new host id")
	deviceKey := fs.String("device-public-key", "", "new installation Ed25519 public key")
	install := fs.String("install-id", "", "new installation id")
	actor := fs.String("actor", "admin-cli", "audit actor")
	reason := fs.String("reason", "", "required rebind reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		return s.RebindLicense(context.Background(), *id, *host, *deviceKey, *install, *actor, *reason)
	})
}

func cmdAudit(args []string) error {
	fs, dbPath, keyPath := adminFlags("audit")
	limit := fs.Int("limit", 100, "max events")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withServer(*dbPath, *keyPath, func(s *licenseserver.Server) error {
		rows, err := s.ListAudit(context.Background(), *limit)
		if err != nil {
			return err
		}
		return printJSON(rows)
	})
}

func adminFlags(name string) (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	dbPath := fs.String("db", "license-server.db", "license database")
	keyPath := fs.String("private-key", "license_signing_private.key", "server signing private key")
	return fs, dbPath, keyPath
}

func withServer(dbPath, keyPath string, fn func(*licenseserver.Server) error) error {
	priv, err := loadPrivateKey(keyPath)
	if err != nil {
		return err
	}
	s, err := licenseserver.Open(licenseserver.Config{DBPath: dbPath, SigningKey: priv})
	if err != nil {
		return err
	}
	defer s.Close()
	return fn(s)
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key file")
	}
	return ed25519.PrivateKey(raw), nil
}

func writeSecretFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil && filepath.Dir(path) != "." {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func listenIsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }
func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
