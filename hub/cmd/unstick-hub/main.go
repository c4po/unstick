// Command unstick-hub runs the Unstick hub and its operator tools.
//
//	unstick-hub [serve]                 run the HTTP server
//	unstick-hub migrate                 apply database migrations and exit
//	unstick-hub admin create-user [--key-name NAME]
//	unstick-hub admin list-users
//	unstick-hub admin delete-user HUB_ID
//
// Configuration is read from the environment (see internal/config); HUB_DATABASE_URL (or DATABASE_URL) is required.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/httpapi"
	"github.com/c4po/unstick/hub/internal/hub"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/notify"
	"github.com/c4po/unstick/hub/internal/notify/apns"
)

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "migrate":
		err = migrate()
	case "admin":
		err = admin(args)
	default:
		fmt.Fprintln(os.Stderr, "usage: unstick-hub [serve|migrate|admin create-user|list-users|delete-user]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "unstick-hub:", err)
		os.Exit(1)
	}
}

func loadConfig() (*config.Config, error) {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return nil, err
	}
	if cfg.DatabaseURL == "" {
		return nil, errors.New("HUB_DATABASE_URL (or DATABASE_URL) is required")
	}
	return cfg, nil
}

func migrate() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := core.Open(ctx, cfg.DatabaseURL, 2, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := core.Migrate(ctx, pool); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}

func serve() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.MessageKey {
			a.Key = "msg"
		}
		return a
	}}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	pool, err := core.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	// Self-hosted and development: migrate on start. On Kubernetes the chart runs `migrate` as a Job and sets HUB_AUTO_MIGRATE=0.
	if os.Getenv("HUB_AUTO_MIGRATE") != "0" {
		if err := core.Migrate(ctx, pool); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if err := core.CheckSchema(ctx, pool); err != nil {
		return err
	}

	var channels []notify.Channel
	var apple *apns.Channel
	if cfg.APNs != nil {
		if apple, err = apns.New(cfg, log); err != nil { // a key Apple cannot use stops the hub here, not at the first push
			return err
		}
		channels = append(channels, apple)
	}
	h := hub.New(cfg, pool, clock.System{}, log, nil, channels...)
	if apple != nil {
		apple.Bind(h.Accounts) // the account store is created inside hub.New
	}
	api := httpapi.New(h) // registers its tick hooks, so it must exist before the scheduler starts
	if err := h.Start(ctx); err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           api,
		ReadHeaderTimeout: 15 * time.Second,                                // bounds how long a client may take to SEND a request (slow-loris);
		ReadTimeout:       30 * time.Second,                                // it does not limit how long a response is held, so long-polls are unaffected
		IdleTimeout:       time.Duration(cfg.IdleTimeoutSec) * time.Second, // longer than the load balancer's (see config.IdleTimeoutSec)
	}
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.Port))
	if err != nil {
		return err
	}
	log.Info("unstick hub listening", "port", ln.Addr().(*net.TCPAddr).Port, "notifiers", h.Notifier.Channels(), "publicUrl", nilIfEmpty(cfg.PublicURL),
		"registration", cfg.Registration, "graceSec", cfg.GraceSec)
	if cfg.APNs == nil {
		log.Warn("no push channel configured (APNs): asks are only logged and require_delivery asks are refused")
	}
	if cfg.Registration == "open" && cfg.RegisterToken == "" {
		log.Warn("sign-up is open without HUB_REGISTER_TOKEN: fine on localhost; before exposing this server set HUB_REGISTER_TOKEN or HUB_REGISTRATION=closed")
	}

	var metricsSrv *http.Server
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", h.Metrics.Handler())
		metricsSrv = &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("metrics listener stopped", "error", err.Error())
			}
		}()
		log.Info("metrics listening", "addr", cfg.MetricsAddr)
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	// Graceful shutdown, in this order: (1) /readyz turns 503 so the load balancer stops choosing this instance; (2) keep serving
	// for DrainSec while it notices; (3) stop accepting connections and end every long-poll with "shutdown" (agents reconnect to
	// another instance) — repeatedly, because a poll that was already on its way in would otherwise hold the shutdown for its whole
	// wait; (4) stop the scheduler, release this instance's claims and the push channels.
	log.Info("shutting down", "drainSec", cfg.DrainSec)
	h.Drain()
	if cfg.DrainSec > 0 {
		time.Sleep(time.Duration(cfg.DrainSec) * time.Second)
	}
	stopWaking := make(chan struct{})
	woken := make(chan struct{})
	go func() {
		defer close(woken)
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			h.Store.Waiters().WakeAll("shutdown")
			select {
			case <-t.C:
			case <-stopWaking:
				return
			}
		}
	}()
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = srv.Shutdown(sctx)
	close(stopWaking)
	<-woken
	h.Stop()
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(sctx)
	}
	return err
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func admin(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: admin create-user [--key-name NAME] | list-users | delete-user HUB_ID")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := core.Open(ctx, cfg.DatabaseURL, 2, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := core.CheckSchema(ctx, pool); err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	h := hub.New(cfg, pool, clock.System{}, log, nil)
	switch args[0] {
	case "create-user":
		keyName := "default"
		for i := 1; i+1 < len(args); i++ {
			if args[i] == "--key-name" {
				keyName = args[i+1]
			}
		}
		out, err := h.Accounts.Register(ctx, core.RegisterOpts{KeyName: keyName})
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(map[string]any{"hub_id": out.HubID, "agent_key": out.KeySecret, "device_credential": out.DeviceCred, "note": "secrets are shown once"}, "", "  ")
		fmt.Println(string(b))
	case "list-users":
		users, err := h.Accounts.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			n, err := h.Store.PendingCount(ctx, u.ID)
			if err != nil {
				return err
			}
			paused := ""
			if u.Paused {
				paused = "PAUSED "
			}
			fmt.Printf("%s  created %s  pending %d  %s\n", ids.FormatHubID(u.HubID), ids.ISO(u.CreatedAt), n, paused)
		}
	case "delete-user":
		if len(args) < 2 {
			return errors.New("delete-user needs a HUB_ID")
		}
		u, err := h.Accounts.UserByHubID(ctx, args[1])
		if err != nil {
			return err
		}
		if u == nil {
			return errors.New("no such hub id")
		}
		if err := h.Accounts.DeleteUser(ctx, u); err != nil {
			return err
		}
		fmt.Println("deleted")
	default:
		return errors.New("usage: admin create-user|list-users|delete-user")
	}
	return nil
}
