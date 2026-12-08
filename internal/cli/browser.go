package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
)

func browserFlags() []urfave.Flag {
	return []urfave.Flag{
		&urfave.BoolFlag{Name: "open", Usage: "Open the published persistent scene after readiness"},
		&urfave.StringFlag{Name: "browser", Usage: "macOS app name or Linux absolute .desktop file; requires --open (T3 unavailable)"},
	}
}

func browserArguments(message string) error {
	return &v1.PlanError{Code: "invalid_arguments", Message: message}
}

func validateBrowserFlags(c *urfave.Command) error {
	if c.IsSet("browser") && !c.Bool("open") {
		return browserArguments("--browser requires --open")
	}
	if strings.EqualFold(c.String("browser"), "t3") {
		return browserArguments("T3 browser opening is unavailable: no supported bridge to the originating T3 thread is configured. Use --open for the system default browser or --open --browser NAME for a system browser.")
	}
	if c.IsSet("browser") {
		name := c.String("browser")
		if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, unicode.IsControl) {
			return browserArguments("--browser requires a nonempty system browser name without controls or a leading dash")
		}
		if runtime.GOOS == "linux" {
			info, err := os.Stat(name)
			if !filepath.IsAbs(name) || filepath.Ext(name) != ".desktop" || err != nil || !info.Mode().IsRegular() {
				return browserArguments("--browser on Linux requires an absolute existing regular .desktop file")
			}
		}
	}
	if c.Bool("open") {
		args := browserActivation(runtime.GOOS, c.String("browser"), "")
		if _, err := exec.LookPath(args[0]); err != nil {
			return browserArguments("--open requires the desktop activation tool " + args[0] + " on PATH")
		}
	}
	return nil
}

func browserActivation(platform, browser, origin string) []string {
	if platform == "darwin" {
		if browser != "" {
			return []string{"open", "-a", browser, origin}
		}
		return []string{"open", origin}
	}
	if browser != "" {
		return []string{"gio", "launch", browser, origin}
	}
	return []string{"gio", "open", origin}
}

// activateBrowser joins only the desktop activation leader. --open explicitly
// transfers the application's lifetime to the user/desktop, so maintenance-child
// group settlement would incorrectly kill a newly launched browser. Separate its
// session and use /dev/null streams so neither terminal signals nor inherited
// pipes bind the application to Backlot. Cancellation kills only the leader;
// acceptance may then be unknown and must never be retried automatically.
func activateBrowser(ctx context.Context, args []string, joinBudget time.Duration) error {
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.WaitDelay = joinBudget
	return command.Run()
}

func openBrowser(ctx context.Context, c *urfave.Command, instance v1.Instance) string {
	return openBrowserWithBudget(ctx, c, instance, 5*time.Second)
}

func openBrowserWithBudget(ctx context.Context, c *urfave.Command, instance v1.Instance, budget time.Duration) string {
	if !c.Bool("open") || instance.Status != v1.RuntimeReady || instance.Plan.Lifetime != v1.Persistent || ctx.Err() != nil {
		return ""
	}
	if instance.Plan.Publish == nil || instance.Execution == nil || instance.Execution.Origin == "" {
		return "Browser activation skipped: the accepted scene has no published origin; runtime is unchanged."
	}
	joinBudget := min(budget/4, time.Second)
	if joinBudget <= 0 {
		return "Browser activation skipped: insufficient attachment renewal margin; runtime is unchanged."
	}
	bounded, cancel := context.WithTimeout(ctx, budget-joinBudget)
	defer cancel()
	if err := activateBrowser(bounded, browserActivation(runtime.GOOS, c.String("browser"), instance.Execution.Origin), joinBudget); err != nil {
		return "Browser activation failed; desktop acceptance may be unknown. Open the published URL manually; runtime is unchanged."
	}
	return ""
}

func browserWarning(c *urfave.Command, message string) {
	if message != "" {
		// Optional presentation cannot change an independently known runtime outcome.
		_, _ = humanPrintln(humanOutputWriter(c, c.ErrWriter), hWarning("Warning:"), message)
	}
}

func validateBrowserPublication(c *urfave.Command, lifetime v1.Lifetime, published bool) error {
	if c.Bool("open") && (lifetime != v1.Persistent || !published) {
		return browserArguments("--open requires a persistent scene with a publication")
	}
	return nil
}

func validateBrowserScene(c *urfave.Command, project, scene string) error {
	declaration, err := plan.DescribeScene(project, scene)
	if err != nil {
		return err
	}
	return validateBrowserPublication(c, declaration.Scene.Lifetime, declaration.Scene.Publication)
}
