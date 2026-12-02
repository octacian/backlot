package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/localipc"
)

// CheckAccess verifies local administrative directory/socket permissions without mutation.
func CheckAccess(directory string) error {
	return localipc.Access(SocketPath(directory))
}

// DefaultStartupTimeout bounds background daemon recovery and the API handshake.
const DefaultStartupTimeout = 5 * time.Minute

// Start backgrounds this executable's daemon and waits for typed API connectivity.
// A failed startup terminates/reaps only the child it created.
func Start(ctx context.Context, options Options) (v1.DaemonStatusResponse, error) {
	var empty v1.DaemonStatusResponse
	if options.StartupTimeout < 0 {
		return empty, problem("invalid_arguments", "startup-timeout must be positive")
	}
	if options.StartupTimeout == 0 {
		options.StartupTimeout = DefaultStartupTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, options.StartupTimeout)
	defer cancel()
	if options.RetentionAttempts == 0 {
		options.RetentionAttempts = DefaultRetentionAttempts
	}
	if options.LeaseDuration == 0 {
		options.LeaseDuration = DefaultLeaseDuration
	}
	if options.LeaseDuration < 100*time.Millisecond || options.LeaseDuration > 24*time.Hour {
		return empty, problem("invalid_lease", "lease duration must be between 100ms and 24h")
	}
	if err := localipc.Directory(options.Directory, true); err != nil {
		return empty, err
	}
	c := client.New(SocketPath(options.Directory))
	defer c.Close()
	if _, err := os.Lstat(SocketPath(options.Directory)); err == nil {
		if err := CheckAccess(options.Directory); err != nil {
			return empty, err
		}
		if status, err := c.Status(ctx); err == nil {
			return status, nil
		} else {
			var detail *v1.PlanError
			if !errors.As(err, &detail) || detail.Code != "daemon_unavailable" {
				return empty, err
			}
		}
	} else if !os.IsNotExist(err) {
		return empty, problem("permissions", "cannot inspect daemon socket")
	}
	if ctx.Err() != nil {
		return empty, problem("start_cancelled", "daemon start cancelled before spawning")
	}
	executable, err := os.Executable()
	if err != nil {
		return empty, err
	}
	logPath := filepath.Join(options.Directory, "daemon.log")
	if _, err := os.Lstat(logPath); err == nil {
		if err := localipc.File(logPath, false); err != nil {
			return empty, err
		}
	} else if !os.IsNotExist(err) {
		return empty, err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return empty, problem("permissions", "cannot open private daemon startup log")
	}
	command := exec.Command(executable, "daemon", "serve", "--state-dir", options.Directory, "--lease-duration", options.LeaseDuration.String(), "--retention-age", options.RetentionAge.String(), "--retention-bytes", strconv.FormatInt(options.RetentionBytes, 10), "--retention-attempts", strconv.Itoa(options.RetentionAttempts))
	command.Dir = options.Directory
	command.Stdout = log
	command.Stderr = log
	detach(command)
	startErr := command.Start()
	closeErr := log.Close()
	if startErr != nil {
		return empty, errors.Join(problem("start_failed", "cannot spawn daemon; check executable permissions"), closeErr)
	}
	status, waitErr := waitStartup(ctx, command, c, options)
	return status, errors.Join(waitErr, closeErr)
}

// waitStartup owns the sole Wait call. On failure it kills and joins only the
// spawned child; after a handshake the waiter reaps that child when it exits.
func waitStartup(ctx context.Context, command *exec.Cmd, c *client.Client, options Options) (v1.DaemonStatusResponse, error) {
	var empty v1.DaemonStatusResponse
	exited := make(chan struct{})
	probeCtx, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()
	go func() {
		_ = command.Wait()
		cancelProbe() // Interrupt an in-flight handshake when its child exits.
		close(exited)
	}()
	// invariant: a caller-owned progress writer cannot delay child settlement.
	// Handoff and the watchdog's kill share one lock; cancellation after successful
	// handoff never grants authority to terminate the background daemon.
	var ownership sync.Mutex
	handedOff := false
	stopWatch, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			ownership.Lock()
			kill := !handedOff
			if kill {
				_ = command.Process.Kill()
			}
			ownership.Unlock()
			if kill {
				<-exited
			}
		case <-exited:
		case <-stopWatch:
		}
	}()
	defer func() { close(stopWatch); <-watched }()
	failed := func(err error) (v1.DaemonStatusResponse, error) {
		_ = command.Process.Kill()
		<-exited
		return empty, err
	}
	started := time.Now()
	progress := time.NewTicker(time.Second)
	defer progress.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return failed(startupContextError(ctx))
		case <-exited:
			if ctx.Err() != nil {
				return empty, startupContextError(ctx)
			}
			return empty, problem("start_failed", "daemon exited before becoming available; inspect private daemon.log")
		case <-progress.C:
			if options.StartupProgress != nil {
				err := options.StartupProgress(time.Since(started))
				if ctx.Err() != nil {
					return failed(startupContextError(ctx))
				}
				if err != nil {
					return failed(err)
				}
			}
		case <-ticker.C:
			if err := CheckAccess(options.Directory); err != nil {
				continue
			}
			status, err := c.Status(probeCtx)
			if err == nil && probeCtx.Err() == nil {
				select {
				case <-exited:
					if ctx.Err() != nil {
						return empty, startupContextError(ctx)
					}
					return empty, problem("start_failed", "daemon exited before startup completed; inspect private daemon.log")
				default:
					ownership.Lock()
					if ctx.Err() != nil {
						ownership.Unlock()
						return failed(startupContextError(ctx))
					}
					handedOff = true
					ownership.Unlock()
					return status, nil
				}
			}
		}
	}
}

func startupContextError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return problem("start_failed", "daemon startup timed out; inspect private daemon.log")
	}
	return problem("start_cancelled", "daemon start cancelled")
}

// Doctor inspects only local permissions, connectivity and versioned state access.
// It never opens the daemon database independently or contacts external providers.
func Doctor(ctx context.Context, directory string) v1.DoctorResponse {
	response := v1.DoctorResponse{APIVersion: v1.Version, Healthy: true, Scope: "daemon", Paths: []v1.DoctorPath{}, Checks: []v1.DoctorCheck{}}
	addStoragePaths(&response, directory, "")
	if configDir, err := os.UserConfigDir(); err == nil {
		addPath(&response, "default_machine_config_candidate_not_loaded", filepath.Join(configDir, "backlot", "config.yaml"), "")
	}
	diagnosticAdd(&response, "selection", "cli/host", v1.DoctorDeferred, "no project or machine configuration selected or loaded; default config path is only a candidate, select --scene/--project or --instance for provider diagnostics")
	add := func(name string, err error, message string) {
		check := v1.DoctorCheck{Name: name, Status: v1.DoctorOK, Context: "cli/host", Message: message}
		if err != nil {
			check.Status = "failed"
			check.Message = err.Error()
			response.Healthy = false
		}
		response.Checks = append(response.Checks, check)
	}
	err := CheckAccess(directory)
	add("permissions", err, "private user-owned daemon directory and socket")
	if err == nil {
		stateErr := localipc.File(filepath.Join(directory, "state.db"), false)
		add("state_permissions", stateErr, "private user-owned database")
		c := client.New(SocketPath(directory))
		defer c.Close()
		_, err = c.Status(ctx)
		add("connectivity_api_state", err, "v1 API and supported state format reachable")
	}
	response.Checks = append(response.Checks, v1.DoctorCheck{Name: "providers", Context: "daemon", Status: "deferred", Message: "Docker/Caddy checks are deferred; metadata preparation requires neither"})
	return response
}
