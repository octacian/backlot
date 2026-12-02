package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

// observeFinite retains foreground child joins and transaction/receipt boundaries.
// Only explicit signals normalize clean interruption; unknown writes keep their error.
func observeFinite(ctx context.Context, passive bool, run func(context.Context) error) error {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	return finiteSignals(ctx, signals, passive, run)
}
func finiteSignals(ctx context.Context, signals <-chan os.Signal, passive bool, run func(context.Context) error) error {
	observed, cancel := context.WithCancel(ctx)
	defer cancel()
	var code atomic.Int32
	stop, joined := make(chan struct{}), make(chan struct{})
	receive := func(sig os.Signal) {
		value := int32(130)
		if sig == syscall.SIGTERM {
			value = 143
		}
		code.Store(value)
		cancel()
	}
	go func() {
		defer close(joined)
		select {
		case sig := <-signals:
			receive(sig)
		case <-stop:
		case <-ctx.Done():
		}
	}()
	err := run(observed)
	close(stop)
	<-joined
	if code.Load() == 0 {
		select {
		case sig := <-signals:
			receive(sig)
		default:
		}
	}
	if code.Load() == 0 {
		return err
	}
	if err == nil {
		if passive && observed.Err() != nil {
			return &ExitError{Code: int(code.Load())}
		}
		return nil
	}
	var detail *v1.PlanError
	if errors.As(err, &detail) {
		switch detail.Code {
		case "cancelled", "setup_cancelled", "start_cancelled":
			return &ExitError{Code: int(code.Load())}
		}
		return err
	}
	if errors.Is(err, context.Canceled) {
		return &ExitError{Code: int(code.Load())}
	}
	return err
}

// configureFiniteSignals selects only finite metadata, local-input and passive
// boundaries. Initiated runtime work has its own explicit control adapter.
func configureFiniteSignals(c *urfave.Command, path string) {
	if path != "" {
		path += "/"
	}
	path += c.Name
	switch strings.TrimPrefix(path, "backlot/") {
	case "logs", "prepare", "cancel", "renew", "daemon/start", "daemon/status", "daemon/config", "infra/status", "gateway/status", "gateway/trust/status", "shared/list", "shared/inspect", "history/prune", "project/setup", "project/diagnose", "project/reassociate", "doctor":
		action := c.Action
		passive := c.Name == "logs" || c.Name == "status" || c.Name == "inspect" || c.Name == "list" || c.Name == "config" || c.Name == "diagnose" || c.Name == "doctor"
		c.Action = func(ctx context.Context, c *urfave.Command) error {
			if c.Name == "doctor" && c.String("container-probe-image") != "" {
				return action(ctx, c)
			}
			return observeFinite(ctx, passive, func(ctx context.Context) error { return action(ctx, c) })
		}
	}
	for _, child := range c.Commands {
		configureFiniteSignals(child, path)
	}
}
