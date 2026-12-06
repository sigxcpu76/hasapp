package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sigxcpu/hasapp/internal/config"
	"github.com/sigxcpu/hasapp/internal/driver"
	_ "github.com/sigxcpu/hasapp/internal/driver/daly"
	_ "github.com/sigxcpu/hasapp/internal/driver/deye"
	_ "github.com/sigxcpu/hasapp/internal/driver/goodwe"
	_ "github.com/sigxcpu/hasapp/internal/driver/growatt"
	_ "github.com/sigxcpu/hasapp/internal/driver/jkbms"
	_ "github.com/sigxcpu/hasapp/internal/driver/pylontech"
	_ "github.com/sigxcpu/hasapp/internal/driver/pylontech/console"
	_ "github.com/sigxcpu/hasapp/internal/driver/seplos"
	_ "github.com/sigxcpu/hasapp/internal/driver/sofar"
	_ "github.com/sigxcpu/hasapp/internal/driver/victron"
	_ "github.com/sigxcpu/hasapp/internal/driver/voltronic"
	_ "github.com/sigxcpu/hasapp/internal/driver/voltronic/pi17"
	"github.com/sigxcpu/hasapp/internal/engine"
	"github.com/sigxcpu/hasapp/internal/mqtt"
	"github.com/sigxcpu/hasapp/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bootLogger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	appCfg, err := config.Load(ctx, bootLogger)
	if err != nil {
		bootLogger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(appCfg.LogLevel),
	}))
	slog.SetDefault(logger)

	logger.Info("starting hasapp",
		"data_dir", appCfg.DataDir,
		"listen", appCfg.ListenAddr,
		"drivers", len(driver.DefaultRegistry.List()),
	)

	store, err := config.NewDeviceStore(appCfg.DataDir)
	if err != nil {
		logger.Error("failed to open device store", "error", err)
		os.Exit(1)
	}

	eng := engine.New(driver.DefaultRegistry, logger)
	if err := eng.Start(ctx, store.List()); err != nil {
		logger.Error("failed to start device engine", "error", err)
		os.Exit(1)
	}

	mqttBridge := mqtt.NewBridge(appCfg.MQTT, eng, logger)
	if err := mqttBridge.Start(ctx); err != nil {
		logger.Error("failed to start MQTT bridge", "error", err)
		os.Exit(1)
	}

	webSrv := web.NewServer(
		appCfg.ListenAddr,
		appCfg.MQTT.Host,
		appCfg.MQTT.TopicPrefix,
		mqttBridge,
		store,
		eng,
		driver.DefaultRegistry,
		logger,
	)

	if err := webSrv.Start(ctx); err != nil {
		logger.Error("web server error", "error", err)
	}

	logger.Info("shutting down hasapp")
	mqttBridge.Stop()
	eng.Stop()
}

func parseLogLevel(lvl string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
