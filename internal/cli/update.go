package cli

import (
	"context"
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
	fields := []humanField{}
	if version.Release != nil {
		latest := version.Release.Latest
		if latest == "" {
			latest = "unknown"
		}
		fields = append(fields, humanField{"latest", plain(latest + " (" + version.Release.Status + ")")})
	}
	if verbose && version.Release != nil && version.Release.CheckedAt != "" {
		fields = append(fields, humanField{"release checked", plain(version.Release.CheckedAt)})
	}
	if version.Installation != nil {
		detail := version.Installation.Method
		if verbose && version.Installation.Path != "" {
			detail += " " + version.Installation.Path
		}
		if version.Installation.Reason != "" {
			detail += "; " + version.Installation.Reason
		}
		fields = append(fields, humanField{"installation", plain(detail)})
	}
	if len(fields) == 0 {
		return nil
	}
	return humanFields(w, fields...)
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
