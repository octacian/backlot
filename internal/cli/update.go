package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/update"
	urfave "github.com/urfave/cli/v3"
)

type callerVersionKey struct{}

func updateDisabled() bool {
	return os.Getenv("BACKLOT_NO_UPDATE_CHECK") == "1" || os.Getenv("CI") != ""
}

func diagnosticVersion(ctx context.Context, version v1.VersionResponse) v1.VersionResponse {
	release := (update.Cache{}).Observe(ctx, true, updateDisabled())
	version.Release = &release
	binary, err := os.Executable()
	installation := v1.InstallationObservation{Method: "unknown", Reason: "cannot resolve running executable"}
	if err == nil {
		installation = update.Detect(ctx, binary, version.Version)
	}
	version.Installation = &installation
	return version
}

func versionDetails(w io.Writer, version v1.VersionResponse, verbose bool) error {
	if version.Release != nil {
		latest := version.Release.Latest
		if latest == "" {
			latest = "unknown"
		}
		if _, err := fmt.Fprintf(w, "latest: %s (%s)\n", latest, version.Release.Status); err != nil {
			return err
		}
	}
	if verbose && version.Release != nil && version.Release.CheckedAt != "" {
		if _, err := fmt.Fprintf(w, "release checked: %s\n", version.Release.CheckedAt); err != nil {
			return err
		}
	}
	if version.Installation != nil {
		detail := version.Installation.Method
		if verbose && version.Installation.Path != "" {
			detail += " " + version.Installation.Path
		}
		if version.Installation.Reason != "" {
			detail += "; " + version.Installation.Reason
		}
		_, err := fmt.Fprintf(w, "installation: %s\n", detail)
		return err
	}
	return nil
}

// configureReleaseNotices adds cache-only observation after ordinary human actions.
// Protocol, helper and daemon-serving paths retain complete ownership of their bytes.
func configureReleaseNotices(c *urfave.Command, version string, path string) {
	if path != "" {
		path += "/"
	}
	path += c.Name
	excluded := false
	for _, part := range strings.Split(path, "/") {
		switch part {
		case "mcp", "serve", "install-replace", "upgrade", "licenses", "schema", "setup":
			excluded = true
		}
	}
	if c.Action != nil && len(c.Commands) == 0 && !excluded {
		action := c.Action
		c.Action = func(ctx context.Context, command *urfave.Command) error {
			err := action(ctx, command)
			if !command.Bool("json") && !updateDisabled() {
				(update.Cache{}).Notice(command.ErrWriter, version)
			}
			return err
		}
	}
	for _, child := range c.Commands {
		configureReleaseNotices(child, version, path)
	}
}
