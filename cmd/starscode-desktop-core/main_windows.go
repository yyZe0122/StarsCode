// The paired executable has one internal entry point. It never dispatches CLI
// commands, creates configuration roots or connects to a terminal Core.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/core"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/version"
)

func main() {
	if err := serve(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "StarsCode Desktop Core %s (%s, %s): %v\n",
			version.Version, version.Commit, version.Date, err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	if len(args) != 2 || args[0] != "--desktop-core" {
		return errors.New("start Core from StarsCode Desktop")
	}
	ep, err := endpoint.ResolveDesktop()
	if err != nil {
		return err
	}
	// The argument is an assertion about the canonical directory, never a
	// caller-selected path. Check it before reading configuration or writing.
	if args[1] != ep.ConfigDir() {
		return errors.New("desktop configuration directory mismatch")
	}
	file, err := providerconfig.OpenActive(ep.ConfigDir())
	if err != nil {
		return err
	}
	if file != nil {
		if err := file.Close(); err != nil {
			return err
		}
	}
	c, err := core.StartOnEndpoint(context.Background(), ep)
	if errors.Is(err, endpoint.ErrAlreadyRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.Wait()
}
