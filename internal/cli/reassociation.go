package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
	"github.com/octacian/backlot/internal/projectconfig"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/term"
)

func projectIdentityCommand(name string) *urfave.Command {
	flags := append(daemonFlags(false), &urfave.StringFlag{Name: "project", Usage: "Destination project directory or manifest"}, &urfave.StringFlag{Name: "config", Usage: "Machine configuration for selected destination scenes"}, &urfave.StringFlag{Name: "project-id", Usage: "Exact retained shared-project ID"}, &urfave.StringFlag{Name: "checkout-id", Usage: "Exact retained checkout registration ID"})
	if name == "diagnose" {
		flags = append(flags, &urfave.StringFlag{Name: "section", Value: "all", Usage: "Bounded detail: all, candidates, blockers, consumers or history"}, &urfave.IntFlag{Name: "limit", Value: 20, Usage: "Maximum entries per page (1–100)"}, &urfave.StringFlag{Name: "cursor", Usage: "Continue an unchanged diagnosis query"})
	}
	if name == "reassociate" {
		flags = append(flags, &urfave.StringFlag{Name: "fresh-identity-at", Usage: "Exact checkout path receiving fresh markers; preview first, then apply with its digest"})
		flags = append(flags, &urfave.BoolFlag{Name: "apply", Usage: "Explicitly apply the acknowledged preview after consumers stop"}, &urfave.StringFlag{Name: "preview", Usage: "Exact digest from a fresh read-only preview"})
	}
	return &urfave.Command{Name: name, ArgsUsage: " ", Usage: "Diagnose retained identity and preview explicit reassociation", Description: "Diagnose returns bounded repair advice; use --section candidates for exact retained IDs and preview commands, --section blockers for remedies, or --section history for settled records. Continue with --cursor and the same selectors. No private state-file inspection is needed. Without --apply, reassociate reads identities and blockers without mutation. Reassociation preserves service/instance IDs, data, credentials and allocations; all affected consumers must be stopped. Checkout-only repair omits --project-id; retained shared obligations still require it. Use --fresh-identity-at PATH to select the duplicate path receiving fresh IDs. Private setup is a separate prerequisite for starts; marker publication remains staged. Fresh-only executable or nondefault working-directory relocation can block repair.\nExamples:\n  backlot project diagnose --project PATH\n  backlot project reassociate --project PATH --project-id PROJECT_ID --checkout-id CHECKOUT_ID\n  backlot project reassociate --project PATH --project-id PROJECT_ID --checkout-id CHECKOUT_ID --apply --preview DIGEST", Flags: flags, Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "project identity commands take flags only"})
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		project := c.String("project")
		if project == "" {
			project = cwd
		}
		project, err = filepath.Abs(project)
		if err != nil {
			return err
		}
		source, err := plan.Locate(project)
		if err != nil {
			return output(c, nil, err)
		}
		root, err := projectconfig.Root(source.CheckoutPath)
		if err != nil {
			return output(c, nil, err)
		}
		config := c.String("config")
		if config != "" {
			config, err = filepath.Abs(config)
			if err != nil {
				return err
			}
		}
		request := v1.ReassociationRequest{APIVersion: v1.Version, ProjectPath: source.ProjectPath, ConfigPath: config, RegistryRoot: root, ProjectID: c.String("project-id"), CheckoutID: c.String("checkout-id"), Apply: c.Bool("apply"), Preview: c.String("preview")}
		if c.String("fresh-identity-at") != "" {
			request.FreshIdentityAt, err = filepath.Abs(c.String("fresh-identity-at"))
			if err != nil {
				return err
			}
		}
		if err := request.Validate(); err != nil {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "use exact project/checkout IDs; apply also requires the fresh preview digest"})
		}
		client, err := runtimeClient(c)
		if err != nil {
			return output(c, nil, err)
		}
		defer client.Close()
		if name == "diagnose" {
			q := v1.DiagnosisRequest{Selection: request, Section: c.String("section"), Limit: c.Int("limit"), Cursor: c.String("cursor")}
			if c.IsSet("limit") && q.Limit == 0 {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "limit must be from 1 to 100"})
			}
			if q.Validate() != nil {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "use a valid diagnosis section, limit from 1 to 100 and read-only selectors"})
			}
			response, err := client.Diagnose(ctx, q)
			if err != nil || c.Bool("json") {
				return output(c, response, err)
			}
			return diagnosisOutput(c, response)
		}
		response, err := client.Reassociate(ctx, request)
		if err == nil && name == "reassociate" && !request.Apply && request.FreshIdentityAt == "" && !c.Bool("json") && term.IsTerminal(int(os.Stdin.Fd())) && response.Registration != nil && len(response.Registration.Conflicts) > 0 {
			conflict := response.Registration.Conflicts[0]
			for _, candidate := range response.Registration.Conflicts {
				if candidate.Role == "checkout" {
					conflict = candidate
					break
				}
			}
			chosen, e := chooseRegistrationPath(terminalInput{ctx: ctx, fd: int(os.Stdin.Fd())}, c.ErrWriter, response.Checkout.Path, conflict.ClaimedPath)
			if e != nil {
				return e
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			request.FreshIdentityAt = chosen
			request.CheckoutID = ""
			if chosen == conflict.ClaimedPath {
				request.CheckoutID = conflict.CheckoutID
			}
			response, err = client.Reassociate(ctx, request)
		}
		if err != nil || c.Bool("json") {
			return output(c, response, err)
		}
		if response.Registration != nil {
			for _, conflict := range response.Registration.Conflicts {
				if _, err := humanPrintf(c.Writer, "%s (%s): %s; claimed at %s; retained checkout %s\n", hLabel("Registration conflict"), conflict.Role, conflict.Path, conflict.ClaimedPath, hID(conflict.CheckoutID)); err != nil {
					return err
				}
			}
		}
		if _, err = humanPrintf(c.Writer, "%s %s (%s)\n%s %s\n%s %s (%s)\n%s %s; declared project: %s; observed ID: %s\n", hLabel("Requesting checkout:"), response.Checkout.Path, hID(response.Checkout.ID), hLabel("Per-worktree Git directory:"), response.Checkout.GitDirectory, hLabel("Resolved sharing anchor:"), response.Current.Anchor, response.Current.Filesystem, hLabel("Relative project:"), response.Current.Relative, response.Current.Project, hID(response.Current.ID)); err != nil {
			return err
		}
		for _, fs := range response.Filesystems {
			if _, err = humanPrintf(c.Writer, "%s %s: device=%s inode=%s\n", hLabel("Filesystem"), fs.Path, fs.Device, fs.Inode); err != nil {
				return err
			}
		}
		for _, r := range response.Projects {
			if _, err = humanPrintf(c.Writer, "%s %s: recorded anchor %s (%s); current binding %s (%s)\n", hLabel("Retained project"), hID(r.Origin.ID), r.Origin.Anchor, r.Origin.Filesystem, r.Current.Anchor, r.Current.Filesystem); err != nil {
				return err
			}
		}
		for _, i := range response.Instances {
			if _, err = humanPrintf(c.Writer, "%s %s (%s): recorded checkout %s; current %s; retained checkout ID %s; selected=%t; recorded checkout/Git device/inode: unrecorded\n", hLabel("Instance"), hID(i.ID), hStatus(i.Status), i.Recorded.Path, i.Association.Checkout.Path, hID(i.Association.CheckoutParent), i.Selected); err != nil {
				return err
			}
		}
		for _, service := range response.Services {
			if _, err = humanPrintf(c.Writer, "%s %s (%s): %s\n", hLabel("Retained service"), hID(service.ID), service.Name, hStatus(service.Status)); err != nil {
				return err
			}
		}
		for _, a := range response.Allocations {
			if _, err = humanPrintf(c.Writer, "%s %s (%s/%s): service %s; released=%t\n", hLabel("Allocation"), hID(a.AllocationID), hID(a.InstanceID), a.Resource, hID(a.ServiceID), a.Released); err != nil {
				return err
			}
		}
		if _, err = humanPrintf(c.Writer, "%s reviewed %s; daemon runtime %s; association %s; recorded %s; generation %s; state %s\n", hLabel("Private registry:"), response.Private.OperationRoot, response.Private.RuntimeRoot, hStatus(response.Private.Association), response.Private.RecordedAssociation, response.Private.GenerationPath, hStatus(response.Private.State)); err != nil {
			return err
		}
		for _, line := range response.Changes {
			if _, err = humanPrintln(c.Writer, hLabel("Change:"), line); err != nil {
				return err
			}
		}
		for _, line := range response.Preserved {
			if _, err = humanPrintln(c.Writer, hLabel("Preserved:"), line); err != nil {
				return err
			}
		}
		for _, line := range response.Blockers {
			if _, err = humanPrintln(c.Writer, hLabel("Blocked:"), line); err != nil {
				return err
			}
		}
		_, err = humanPrintf(c.Writer, "%s %s\n%s %t\n", hLabel("Preview:"), hID(response.Preview), hLabel("Applied:"), response.Applied)
		return err
	}}
}

func chooseRegistrationPath(reader io.Reader, writer io.Writer, requesting, claimed string) (string, error) {
	if _, err := humanPrintf(writer, "Choose the checkout receiving fresh identity:\n1. %s\n2. %s\nChoice (1 or 2; preview only): ", requesting, claimed); err != nil {
		return "", err
	}
	var choice string
	if _, err := fmt.Fscanln(reader, &choice); err != nil {
		return "", err
	}
	switch choice {
	case "1":
		return requesting, nil
	case "2":
		return claimed, nil
	}
	return "", &v1.PlanError{Code: "invalid_arguments", Message: "choose 1 or 2; no registration changed"}
}
