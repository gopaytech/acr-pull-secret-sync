// Command acr-pull-secret-sync keeps an image pull secret for an Alibaba Cloud
// Container Registry Enterprise Edition instance fresh in Kubernetes namespaces.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/gopaytech/acr-pull-secret-sync/internal/acr"
	"github.com/gopaytech/acr-pull-secret-sync/internal/config"
	"github.com/gopaytech/acr-pull-secret-sync/internal/syncer"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	if err := run(log); err != nil {
		log.Error("exit", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log.Info("starting", "version", version, "region", cfg.Region, "registries", cfg.Registries,
		"secretName", cfg.SecretName, "refreshInterval", cfg.RefreshInterval.String(), "runOnce", cfg.RunOnce)

	restCfg, err := kubeConfig()
	if err != nil {
		return err
	}
	client, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return err
	}
	tokens, err := acr.NewClient(cfg.Region, cfg.Endpoint, cfg.InstanceID)
	if err != nil {
		return err
	}
	s := syncer.New(client, cfg, tokens, log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.RunOnce {
		return s.SyncAll(ctx)
	}

	if cfg.ListenAddr != "" {
		srv := healthServer(cfg.ListenAddr, s)
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("health server", "error", err)
			}
		}()
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
		}()
	}
	return s.Run(ctx)
}

// kubeConfig uses the in-cluster config, or KUBECONFIG / ~/.kube/config when
// running outside a cluster.
func kubeConfig() (*rest.Config, error) {
	if c, err := rest.InClusterConfig(); err == nil {
		return c, nil
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
}

func healthServer(addr string, s *syncer.Syncer) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !s.Ready() {
			http.Error(w, "first sync not finished", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	return &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}
