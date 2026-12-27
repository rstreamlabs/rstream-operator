// See LICENSE file in the project root for license information.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	tunnelsv1alpha1 "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/agent"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(tunnelsv1alpha1.AddToScheme(scheme))
}

func main() {
	var configPath string
	var healthBindAddress string
	requireGuest := flag.Bool("require-guest", false, "Refuse to start without a guest policy")
	flag.StringVar(&configPath, "config", "/etc/rstream-agent/config.yaml", "Path to the agent configuration file")
	flag.StringVar(&healthBindAddress, "health-bind-address", ":8081", "The address the health endpoint binds to")
	flag.Parse()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	if err := run(configPath, healthBindAddress, logger, *requireGuest); err != nil {
		logger.Error("Agent failed", "error", err)
		os.Exit(1)
	}
}

func run(configPath, healthBindAddress string, logger *slog.Logger, requireGuest bool) error {
	cfg, err := agent.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	if requireGuest && (cfg.Tunnel.HTTP == nil || cfg.Tunnel.HTTP.Auth == nil || cfg.Tunnel.HTTP.Auth.Guest == nil) {
		return fmt.Errorf("guest policy required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	health := &agent.HealthState{}
	reporter := agent.Reporter(agent.NoopReporter{})
	if cfg.Kubernetes.Enabled {
		clusterConfig, err := ctrl.GetConfig()
		if err != nil {
			return fmt.Errorf("load Kubernetes configuration: %w", err)
		}
		k8sClient, err := client.New(clusterConfig, client.Options{Scheme: scheme})
		if err != nil {
			return fmt.Errorf("create Kubernetes client: %w", err)
		}
		reporter = agent.NewKubernetesReporter(k8sClient, cfg.Kubernetes)
	}
	runner := agent.Runner{
		Config:   cfg,
		Reporter: reporter,
		Health:   health,
		Logger:   logger.With("component", "runner"),
	}
	if healthBindAddress == "" {
		return runner.Run(ctx)
	}
	// Whichever component fails first stops its sibling. Wait for both so the
	// process exit status includes listener and teardown errors.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	healthDone := make(chan error, 1)
	go func() {
		err := agent.RunHealthServer(runCtx, healthBindAddress, health, logger.With("component", "health"))
		cancel()
		healthDone <- err
	}()
	runErr := runner.Run(runCtx)
	cancel()
	return errors.Join(runErr, <-healthDone)
}
