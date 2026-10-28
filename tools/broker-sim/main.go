// Command broker-sim simulates a forex broker for local development, until
// Zentrix is connected to a real one. It plays the three broker roles of the
// data contract (docs/business/broker-data-contract.md):
//
//   - SSO: an OpenID Connect provider (Authorization Code + PKCE);
//   - push: signed webhooks (clients, accounts, trades) to broker-svc;
//   - pull: GET /statements?date= for the daily statement, with clawbacks.
//
// Usage:
//
//	broker-sim setup            write .sim.env and .sim-seed.sql (tenant + dev admin)
//	broker-sim                  run the simulator (reads SIM_* env, see .sim.env)
//	broker-sim login <client>   sign a broker client in to auth-svc end to end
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
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "setup":
		err = setup(args)
	case "login":
		err = login(args)
	default:
		err = fmt.Errorf("unknown command %q (serve | setup | login)", cmd)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func serve() error {
	addr := env("SIM_ADDR", "127.0.0.1:9100")
	issuer := env("SIM_ISSUER", "http://localhost:9100")
	secret := os.Getenv("SIM_WEBHOOK_SECRET")
	token := os.Getenv("SIM_STATEMENT_TOKEN")
	if len(secret) < 32 || token == "" {
		return errors.New("SIM_WEBHOOK_SECRET (>= 32 chars) and SIM_STATEMENT_TOKEN are required: run `make sim-setup` and load .sim.env")
	}
	// The control API has no auth, so never listen beyond this machine.
	if host, _, err := net.SplitHostPort(addr); err != nil || !(host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return fmt.Errorf("SIM_ADDR must be a loopback address, got %q", addr)
	}

	state, err := LoadState(env("SIM_STATE_FILE", ".sim-state.json"))
	if err != nil {
		return err
	}
	idp, err := NewIdP(issuer, env("SIM_CLIENT_ID", "zentrix-local"), os.Getenv("SIM_CLIENT_SECRET"),
		strings.Split(env("SIM_REDIRECT_URIS", "http://localhost:3000/auth/sso/callback"), ","), state)
	if err != nil {
		return err
	}
	broker := &Broker{
		state:          state,
		webhookURL:     env("SIM_WEBHOOK_URL", "http://localhost:8082/api/v1/brokers/webhooks/sim"),
		webhookSecret:  []byte(secret),
		statementToken: token,
		http:           &http.Client{Timeout: 30 * time.Second},
		now:            time.Now,
	}

	mux := http.NewServeMux()
	idp.Register(mux)
	broker.Register(mux)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	go func() {
		log.Printf("broker-sim on http://%s (issuer %s, webhooks -> %s)", addr, issuer, broker.webhookURL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// login signs a broker client in to auth-svc without a browser: it runs the
// same Authorization Code + PKCE flow the frontend would, using login_hint to
// skip the picker, and prints the Zentrix tokens.
func login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	authURL := fs.String("auth", env("SIM_AUTH_URL", "http://localhost:8080"), "auth-svc base URL")
	tenant := fs.String("tenant", env("SIM_BROKER_CODE", "sim"), "tenant code")
	redirect := fs.String("redirect", strings.Split(env("SIM_REDIRECT_URIS", "http://localhost:3000/auth/sso/callback"), ",")[0], "frontend redirect_uri")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: broker-sim login [-auth URL] [-tenant code] <client_id>")
	}
	out, err := runLogin(context.Background(), &http.Client{Timeout: 30 * time.Second}, *authURL, *tenant, *redirect, fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
