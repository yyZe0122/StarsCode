package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/core"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/tui"
)

type coreTUIRun func(context.Context, tui.CoreConfig) (tui.CoreExit, error)

func runTUI(ctx context.Context, args []string, out, errOut io.Writer, isTerminal func(*os.File) bool, connector coreConnector, render coreTUIRun) error {
	options, err := parseAgentOptions("tui", args, errOut)
	if errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprint(out, usage)
		return err
	}
	if err != nil {
		return err
	}
	output, ok := out.(*os.File)
	if !ok || !isTerminal(os.Stdin) || !isTerminal(output) {
		return errors.New("TUI requires an interactive terminal; use starscode run for scripts")
	}
	dir, err := homeDir()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cfg := tui.CoreConfig{
		ConfigDir: dir, Workspace: cwd, Persistent: !options.ephemeral,
		Target:       tui.CoreTarget{TreeID: options.sessionID, Continue: options.resume},
		InitialModel: options.modelRef, InitialRole: options.role, Input: os.Stdin, Output: output,
	}
	if options.explicitMode {
		cfg.InitialMode = driver.Mode(options.mode)
	}
	if options.ephemeral {
		// Cover the entire in-process Core lifetime with the same log policy.
		return withTUILogging(dir, true, func() error {
			return runTUICore(ctx, cfg, errOut, connector, render)
		})
	}
	return runTUICore(ctx, cfg, errOut, connector, render)
}

func runTUICore(ctx context.Context, cfg tui.CoreConfig, errOut io.Writer, connector coreConnector, render coreTUIRun) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	connection, err := connector.openCoreConnection(ctx, cfg.ConfigDir, !cfg.Persistent, core.EphemeralOptions{EnableNativeAskUser: true})
	if err != nil {
		return fmt.Errorf("connect Core for STARSCODE_HOME %q: %w", cfg.ConfigDir, err)
	}
	defer connection.close(&resultErr)
	// Inspections open a second client while the primary stream stays live.
	cfg.Redial = connection.dialAgain
	client, err := openTurnIPC(ctx, connection, "tui")
	if err != nil {
		return err
	}
	cfg.Client = client
	defer client.Close()

	if !cfg.Persistent {
		_, err := render(ctx, cfg)
		return err
	}
	if cfg.Target == (tui.CoreTarget{}) {
		cfg.FirstSetup, err = tuiFirstSetup(ctx, cfg, errOut)
		if err != nil {
			return err
		}
	}
	return withTUILogging(cfg.ConfigDir, false, func() error {
		exit, err := render(ctx, cfg)
		// RunCore has restored the alternate screen and released the client.
		if validTurnID(exit.TreeID) && validTurnID(exit.RunID) {
			_, writeErr := fmt.Fprintf(errOut, "starscode attach %[1]s %[2]s\nstarscode cancel %[1]s %[2]s\n", exit.TreeID, exit.RunID)
			if err == nil {
				err = writeErr
			}
		}
		return err
	})
}

func tuiFirstSetup(ctx context.Context, cfg tui.CoreConfig, errOut io.Writer) (bool, error) {
	file, err := providerconfig.OpenActive(cfg.ConfigDir)
	if err != nil {
		return false, err
	}
	if file != nil {
		return false, file.Close()
	}
	if !cfg.Client.Negotiated().Allows(localipc.ConfigGet) {
		_, err := fmt.Fprintln(errOut, "First setup requires the Core profiles capability.")
		return false, err
	}
	// A different client may have initialized the home during startup.
	view, err := cfg.Client.ConfigGet(ctx, localipc.ConfigGetParams{})
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.New("could not check the configuration for first setup")
	}
	return view.Config.State == "missing" && view.Config.ActiveFile == nil && view.Config.Diagnostic == nil, nil
}

func withTUILogging(dir string, ephemeral bool, run func() error) (resultErr error) {
	// Bubble Tea can log keys and paste events independently of Go's loggers.
	// Ephemeral command goroutines can outlive Run, so keep diagnostics off.
	for _, key := range []string{"TEA_TRACE", "TEA_DEBUG"} {
		if old, exists := os.LookupEnv(key); exists {
			if err := os.Unsetenv(key); err != nil {
				return err
			}
			if !ephemeral {
				defer os.Setenv(key, old)
			}
		}
	}
	handler := slog.DiscardHandler
	if !ephemeral {
		logFile, err := os.OpenFile(filepath.Join(dir, "starscode.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer func() {
			if err := logFile.Close(); resultErr == nil {
				resultErr = err
			}
		}()
		handler = slog.NewJSONHandler(logFile, nil)
	}
	previous := slog.Default()
	prevLogOut, prevLogFlags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(handler))
	defer func() {
		slog.SetDefault(previous)
		log.SetOutput(prevLogOut)
		log.SetFlags(prevLogFlags)
	}()
	return run()
}
