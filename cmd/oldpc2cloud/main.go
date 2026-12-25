// Command oldpc2cloud runs the OldPC2Cloud server console.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/adminapi"
	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sound"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/system"
	"oldpc2cloud/internal/tui"
	"oldpc2cloud/internal/updater"
	pcversion "oldpc2cloud/internal/version"
	"oldpc2cloud/internal/vmm"
)

// version can be overridden with -ldflags "-X main.version=x.y.z".
var version = pcversion.Version

func main() {
	// Hidden helper commands used by image modules and the module screen.
	// They are handled before the flag parser so they never touch the TUI.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "vm-run":
			os.Exit(runVMRun(os.Args[2:]))
		case "vm-console":
			os.Exit(runVMConsole(os.Args[2:]))
		}
	}
	root := flag.String("root", "/", "alternate root directory for UI previews (host commands are disabled)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "OldPC2Cloud %s - home server console\n\n", version)
		fmt.Fprintln(flag.CommandLine.Output(), "Usage:")
		fmt.Fprintln(flag.CommandLine.Output(), "  oldpc2cloud                 start the server console on the current terminal")
		fmt.Fprintln(flag.CommandLine.Output(), "  oldpc2cloud --version       print the version")
		fmt.Fprintln(flag.CommandLine.Output(), "")
		fmt.Fprintln(flag.CommandLine.Output(), "Development preview:")
		fmt.Fprintln(flag.CommandLine.Output(), "  oldpc2cloud --root DIR      use DIR for settings and state; host commands are disabled")
		fmt.Fprintln(flag.CommandLine.Output(), "")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("OldPC2Cloud " + version)
		return
	}
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument: %s\n", flag.Arg(0))
		flag.Usage()
		os.Exit(2)
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid root directory %q: %v\n", *root, err)
		os.Exit(2)
	}
	p := paths.New(absRoot)
	if p.IsAltRoot() {
		if err := os.MkdirAll(p.Root, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "cannot create preview root %s: %v\n", p.Root, err)
			os.Exit(2)
		}
	}

	var runner sysrun.Runner = sysrun.ExecRunner{}
	if p.IsAltRoot() {
		// Never touch the host when a preview root is active.
		runner = sysrun.GuardedRunner{}
	}

	levelVar := &slog.LevelVar{}
	levelVar.Set(slog.LevelInfo)
	var logOut io.Writer = os.Stderr
	var logFile *os.File
	if p.IsAltRoot() {
		if err := os.MkdirAll(p.StateDir(), 0o755); err == nil {
			if f, err := os.OpenFile(p.LogFile(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				logFile = f
				logOut = f
			}
		}
	}
	if logFile != nil {
		defer logFile.Close()
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: levelVar}))

	updates := updater.NewService(p, runner, logger)
	if !p.IsAltRoot() {
		// Confirm a freshly booted update slot as early as possible. When the
		// new slot never reaches this point, GRUB falls back to the previous
		// slot on the next boot.
		commitCtx, commitCancel := context.WithTimeout(context.Background(), 20*time.Second)
		if err := updates.CommitBoot(commitCtx); err != nil {
			logger.Warn("could not confirm the booted update slot", "error", err.Error())
		}
		commitCancel()
	}

	systemManager := system.NewManager(runner, p, 30)
	networkService := network.NewService(runner, p, 30)
	env := tui.Env{
		Paths:     p,
		Runner:    runner,
		Collector: system.NewCollector(),
		System:    systemManager,
		Network:   networkService,
		Sound:     sound.NewPlayer(runner),
		Modules:   modules.NewManager(runner, p, version, 30),
		Updater:   updates,
		Logger:    logger,
		LogLevel:  levelVar,
		Version:   version,
	}

	logger.Info("OldPC2Cloud starting", "version", version, "root", p.Root, "preview", p.IsAltRoot())
	app := tui.NewApp(env)
	program := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseAllMotion())
	admin := adminapi.New(p, version, systemManager, networkService, logger)
	if !p.IsAltRoot() {
		if err := admin.Start(); err != nil {
			logger.Error("admin API could not start", "error", err)
		} else {
			admin.SetOnConfigChange(func(cfg *config.Config) {
				program.Send(tui.ExternalSettingsChangedMsg{Config: cfg})
			})
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := admin.Close(ctx); err != nil {
					logger.Warn("admin API shutdown failed", "error", err)
				}
			}()
			logger.Info("admin API listening", "port", adminapi.Port, "api_version", adminapi.APIVersion)
		}
	}
	if !p.IsAltRoot() {
		// The local text console has no terminal mouse protocol. Read the real
		// mouse device so the white pointer ball and clicks work on tty1.
		go tui.WatchConsoleMouse(func(msg tea.Msg) { program.Send(msg) })
	}
	if _, err := program.Run(); err != nil {
		logger.Error("interface stopped with an error", "error", err.Error())
		fmt.Fprintln(os.Stderr, "OldPC2Cloud interface error:", err)
		os.Exit(1)
	}
	logger.Info("OldPC2Cloud interface exited")
}

// runVMRun is started by the systemd unit of an ISO module
// (ExecStart=/usr/bin/oldpc2cloud vm-run <id>). It boots the ISO in QEMU and
// waits until the virtual machine stops.
func runVMRun(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: oldpc2cloud vm-run <module-id>")
		return 2
	}
	id := args[0]
	p := paths.New("/")
	runner := sysrun.ExecRunner{}
	manager := modules.NewManager(runner, p, version, 30)
	mods, _ := manager.Scan()
	var mod *modules.Module
	for i := range mods {
		if mods[i].ID == id {
			mod = &mods[i]
			break
		}
	}
	if mod == nil {
		fmt.Fprintf(os.Stderr, "vm-run: module %q is not installed\n", id)
		return 1
	}
	if mod.VM == nil {
		fmt.Fprintf(os.Stderr, "vm-run: module %q is not an ISO image module\n", id)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := vmm.RunVM(ctx, vmm.Deps{Paths: p, Runner: runner}, *mod); err != nil {
		fmt.Fprintln(os.Stderr, "vm-run:", err)
		return 1
	}
	return 0
}

// runVMConsole is started by the module screen's View action. It connects the
// terminal to the serial console socket of a running VM. Ctrl+] returns to the
// interface.
func runVMConsole(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: oldpc2cloud vm-console <socket-path>")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if fi, err := os.Stat(args[0]); err != nil || fi.Mode()&os.ModeSocket == 0 {
		fmt.Fprintln(os.Stderr, "vm-console: the VM console is not ready yet; start the module and wait until the virtual machine has booted")
		return 1
	}
	fmt.Fprintln(os.Stdout, "OldPC2Cloud VM console - press Ctrl+] to return to the interface.")
	if err := vmm.AttachConsole(ctx, args[0], os.Stdin, os.Stdout, vmm.ConsoleExitByte); err != nil {
		fmt.Fprintln(os.Stderr, "vm-console:", err)
		return 1
	}
	return 0
}
