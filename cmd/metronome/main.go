package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"metronome/internal/actions"
	"metronome/internal/capabilities"
	"metronome/internal/collector"
	"metronome/internal/config"
	"metronome/internal/modules"
	"metronome/internal/monitor"
	"metronome/internal/server"
	"metronome/internal/store"
	"metronome/internal/vault"
)

func main() {
	cfg := config.Load()

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	v, err := vault.New(st, cfg.Passphrase)
	if err != nil {
		log.Fatalf("init vault: %v", err)
	}

	caps := capabilities.Detect()
	registry := modules.Build(caps)
	coll := collector.New(registry, &modules.Context{Store: st, Vault: v}, cfg.CollectInterval)
	handler := server.New(server.Options{
		Store:           st,
		Vault:           v,
		Registry:        registry,
		Collector:       coll,
		Caps:            caps,
		Token:           cfg.Token,
		Passphrase:      cfg.Passphrase,
		MaintenancePath: filepath.Join(filepath.Dir(cfg.DBPath), "maintenance.flag"),
		Version:         config.Version,
	})

	runner := &actions.Runner{Store: st, Vault: v, Registry: registry}

	monitorCtx, stopMonitor := context.WithCancel(context.Background())
	defer stopMonitor()
	probe := func(_ context.Context, hostID string) error {
		_, err := runner.Execute("probe", "check", map[string]any{"hostId": hostID})
		return err
	}
	go monitor.Run(monitorCtx, st, probe, cfg.CheckInterval, registry.Maintenance)
	log.Printf("auto-checking hosts every %s", cfg.CheckInterval)

	collectCtx, stopCollect := context.WithCancel(context.Background())
	defer stopCollect()
	coll.Start(collectCtx)
	log.Printf("collecting module state every %s", cfg.CollectInterval)

	borgCtx, stopBorg := context.WithCancel(context.Background())
	defer stopBorg()
	go modules.RunBorgScheduler(borgCtx, st, func(id string) {
		_, err := runner.Execute("borg", "run-backup", map[string]any{"backupId": id})
		if err != nil {
			log.Printf("borg: scheduled backup %q: %v", id, err)
		}
		coll.Refresh("borg")
	}, registry.Maintenance)
	log.Printf("borg: managed backups follow their schedules")

	if cfg.PassphraseIsDefault {
		log.Println("[warn] METRONOME_PASSPHRASE not set - using an insecure dev passphrase")
	}
	if cfg.Token == "" {
		log.Println("[warn] METRONOME_TOKEN not set - API authentication is DISABLED (dev mode)")
	}

	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port)),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	ln, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	log.Printf("metronome listening on http://%s", ln.Addr().String())
	log.Printf("state: %s", cfg.DBPath)

	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	stopMonitor()
	stopCollect()
	stopBorg()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
