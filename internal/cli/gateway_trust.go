package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/trust"
	urfave "github.com/urfave/cli/v3"
)

func gatewayTrustCommand() *urfave.Command {
	var children []*urfave.Command
	for _, name := range []string{"status", "install", "retire"} {
		flags := daemonFlags(false)
		flags = append(flags,
			&urfave.StringFlag{Name: "browser", Usage: "Explicit Linux NSS consumer: chromium or firefox; requires --store"},
			&urfave.StringFlag{Name: "store", Usage: "Absolute NSS database directory actually selected by the browser; requires --browser"},
			&urfave.StringFlag{Name: "certutil", Usage: "Absolute stock NSS certutil executable; default searches PATH"})
		if name != "status" {
			flags = append(flags, &urfave.StringFlag{Name: "fingerprint", Usage: "Exact lowercase DER SHA-256 root fingerprint", Required: true})
		}
		if name == "status" {
			flags = append(flags, &urfave.StringFlag{Name: "fingerprint", Usage: "Observe this exact retained root without a live source daemon"})
		}
		if name == "install" {
			flags = append(flags, &urfave.BoolFlag{Name: "new-tracking", Usage: "Preserve old evidence and track only new validated effects; old unknown effects stay manual"})
		}
		if name == "retire" {
			flags = append(flags, &urfave.BoolFlag{Name: "acknowledge-impact", Usage: "Accept breakage of known and unknown consumers; does not waive ownership"}, &urfave.BoolFlag{Name: "replacement", Usage: "Require replacement root trust in the same selected OS or NSS target first"})
		}
		children = append(children, &urfave.Command{Name: name, ArgsUsage: " ", Description: "Example: backlot gateway trust " + name + map[string]string{"status": " --json", "install": " --fingerprint ROOT_SHA256 --json", "retire": " --fingerprint OLD_ROOT_SHA256 --acknowledge-impact --json\nmacOS retirement may require interactive Security administrator authentication even under sudo; unattended headless removal is unproven. Preserve receipts and inspect exact OS state after interruption."}[name] + "\nLinux browser trust requires --browser chromium|firefox --store /absolute/NSS-directory. Close browsers during mutation. Firefox uses launchPersistentContext with that same profile; Chromium uses its effective launch account NSS store. NSS trust observation does not establish actual navigation.", Usage: map[string]string{"status": "Observe exact managed CA OS or selected browser trust without effects", "install": "Explicitly authorize selected OS or Linux NSS trust installation", "retire": "Retire only exact receipt-proven Backlot effects; preserve external trust"}[name], Flags: flags, Action: func(ctx context.Context, c *urfave.Command) error {
			if c.Args().Len() != 0 {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "gateway trust commands take flags only"})
			}
			browser := trust.BrowserTarget{Browser: c.String("browser"), Store: c.String("store"), Certutil: c.String("certutil")}
			browserSelected := c.IsSet("browser") || c.IsSet("store") || c.IsSet("certutil")
			if browserSelected {
				if err := browser.Validate(); err != nil {
					return output(c, nil, err)
				}
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			tracking, err := trust.Directory()
			if err != nil {
				return output(c, nil, err)
			}
			var ca v1.GatewayCA
			if (c.Name != "retire" || c.Bool("replacement")) && (c.Name != "status" || c.String("fingerprint") == "") {
				dir, err := directory(c)
				if err != nil {
					return output(c, nil, err)
				}
				if err = daemon.CheckAccess(dir); err != nil {
					return output(c, nil, err)
				}
				cli := client.New(daemon.SocketPath(dir))
				defer cli.Close()
				ca, err = cli.GatewayCA(ctx)
				if err != nil {
					return output(c, nil, err)
				}
			}
			var result v1.GatewayTrustResult
			switch c.Name {
			case "status":
				if browserSelected {
					result, err = trust.BrowserStatus(ctx, tracking, browser, ca, c.String("fingerprint"))
				} else if c.String("fingerprint") != "" {
					result, err = trust.StoredStatus(ctx, tracking, c.String("fingerprint"))
				} else {
					result = trust.Status(ctx, ca)
				}
			case "install":
				if c.String("fingerprint") != ca.Fingerprint {
					return output(c, nil, &v1.PlanError{Code: "gateway_ca", Message: "selected managed CA fingerprint changed or mismatches; inspect trust status before authorizing installation"})
				}
				if browserSelected {
					result, err = trust.BrowserInstall(ctx, tracking, browser, ca, c.Bool("new-tracking"))
				} else {
					result, err = trust.Install(ctx, tracking, ca, c.Bool("new-tracking"))
				}
			case "retire":
				var replacement *v1.GatewayCA
				if c.Bool("replacement") {
					replacement = &ca
				}
				if runtime.GOOS == "darwin" {
					if _, warnErr := humanPrintln(c.ErrWriter, hWarning("Warning: macOS Security may require interactive administrator authentication even under sudo. Unattended headless retirement is unproven; use an interactive login session. After interruption, preserve the receipt and inspect exact-root OS state before manual recovery.")); warnErr != nil {
						return warnErr
					}
				}
				if browserSelected {
					result, err = trust.BrowserRetire(ctx, tracking, browser, c.String("fingerprint"), c.Bool("acknowledge-impact"), replacement)
				} else {
					result, err = trust.Retire(ctx, tracking, c.String("fingerprint"), c.Bool("acknowledge-impact"), replacement)
				}
			}
			result.Retained, result.Warnings = appendTracking(tracking, result.Warnings)
			if !browserSelected && c.Name == "install" && result.CA.Fingerprint != "" {
				result.Effective = v1.TrustObservation{Status: "unknown", Store: result.Host.Store, Context: "daemon-effective", Message: "source daemon could not be freshly observed after mutation"}
				dir, dirErr := directory(c)
				if dirErr == nil {
					observer := client.New(daemon.SocketPath(dir))
					current, observeErr := observer.GatewayCA(ctx)
					observer.Close()
					if observeErr == nil && current.Fingerprint == result.CA.Fingerprint {
						result.Effective = current.DaemonEffective
					}
				}
			}
			if err != nil && result.Error == nil {
				result.Error = &v1.PlanError{Code: "gateway_trust", Message: "foreground trust has a tracking/cleanup error; inspect retained receipt and OS state before retrying"}
				result.Outcome = "partial"
			}
			// Partial effects remain visible in a typed result even when the exit fails.
			if result.Error != nil {
				if writeErr := output(c, result, nil); writeErr != nil {
					return writeErr
				}
				return &ExitError{Code: 1}
			}
			return output(c, result, err)
		}})
	}
	return &urfave.Command{Name: "trust", Usage: "Explicit foreground OS or selected Linux browser NSS trust", Commands: children}
}

func gatewayTrustOutput(w io.Writer, r v1.GatewayTrustResult, verbose bool) error {
	if r.Browser != nil {
		if _, err := humanPrintf(w, "%s %s (%s)\n%s\n", hLabel("Browser NSS trust:"), hStatus(r.Browser.Status), r.Browser.Store, r.Browser.Message); err != nil {
			return err
		}
	}
	if _, err := humanPrintf(w, "%s %s\n%s %s\n%s %s (%s)\n%s %s\n%s\n%s %s; entry: %s\n%s %s\n%s\n", hLabel("CA SHA-256:"), hID(r.CA.Fingerprint), hLabel("Source:"), r.CA.StateDirectory, hLabel("Host trust:"), hStatus(r.Host.Status), r.Host.Store, hLabel("Effective trust:"), hStatus(r.Effective.Status), r.Effective.Message, hLabel("Outcome:"), hStatus(r.Outcome), r.Entry, hLabel("Receipt:"), r.Receipt, r.Host.Message); err != nil {
		return err
	}
	for _, warning := range r.Warnings {
		if _, err := humanPrintln(w, hWarning("Warning:"), warning); err != nil {
			return err
		}
	}
	for _, receipt := range r.Retained {
		if !verbose && receipt.Phase != "partial" && receipt.Phase != "intent" {
			continue
		}
		if _, err := humanPrintf(w, "%s %s: %s, owned effects: %t\n", hLabel("Retained"), hID(receipt.Fingerprint), hStatus(receipt.Phase), receipt.OwnedEffects); err != nil {
			return err
		}
		if err := humanList(w, "Recorded sources (observations, not enrollment)", receipt.Sources); err != nil {
			return err
		}
	}
	if r.Error != nil {
		_, err := humanPrintln(w, hFailure("Failure:"), hFailure(r.Error.Message))
		return err
	}
	return nil
}

func appendTracking(dir string, warnings []string) ([]v1.TrustReceiptSummary, []string) {
	retained, damaged := trust.Retained(dir)
	return retained, append(warnings, damaged...)
}
