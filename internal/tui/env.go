package tui

import (
	"io"
	"log/slog"
	"net/http"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sound"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/system"
	"oldpc2cloud/internal/updater"
)

// Env bundles the real services the interface talks to. Tests inject fakes
// through the same struct.
type Env struct {
	Paths     paths.Paths
	Runner    sysrun.Runner
	Collector *system.Collector
	System    *system.Manager
	Network   *network.Service
	Sound     *sound.Player
	Modules   *modules.Manager
	// StoreHTTP is the HTTP client the App Store uses for GitHub. Nil means a
	// default client with a 20 second timeout.
	StoreHTTP *http.Client
	// Updater runs the system updates (GitHub releases, ISO download, disk
	// installation). Tests inject a service with fake disk operations and a
	// local HTTP client.
	Updater  *updater.Service
	Logger   *slog.Logger
	LogLevel *slog.LevelVar
	Version  string
}

func (e Env) logger() *slog.Logger {
	if e.Logger != nil {
		return e.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func parseLogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// applyRuntimeConfig propagates settings that services read directly.
func (e Env) applyRuntimeConfig(cfg *config.Config) {
	if cfg == nil {
		return
	}
	timeout := time.Duration(cfg.Advanced.CommandTimeoutSeconds) * time.Second
	if e.System != nil {
		e.System.Timeout = timeout
	}
	if e.Network != nil {
		e.Network.Timeout = timeout
	}
	if e.Modules != nil {
		e.Modules.Timeout = timeout
	}
	if e.LogLevel != nil {
		e.LogLevel.Set(parseLogLevel(cfg.Advanced.LogLevel))
	}
}
