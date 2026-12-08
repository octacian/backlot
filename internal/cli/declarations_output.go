package cli

import (
	"fmt"
	"io"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func plain(value any) humanSpan { return humanSpan{Text: fmt.Sprint(value)} }

// sceneDescriptionOutput renders declared facts without probing or resolving values.
func sceneDescriptionOutput(c *urfave.Command, r v1.SceneDescriptionResponse) error {
	w := humanOutputWriter(c, c.Writer)
	if _, err := humanPrintf(w, "%s %s/%s (%s); terminal=%s\n", hLabel("Scene"), r.Project, r.Scene.Name, r.Scene.Lifetime, r.Scene.TerminalJob); err != nil {
		return err
	}
	if c.Bool("verbose") {
		if err := humanFields(w, humanField{"API", plain(r.APIVersion)}, humanField{"Manifest", plain(r.ManifestPath)}, humanField{"Checkout", plain(r.CheckoutPath)}, humanField{"Component count", plain(r.Scene.ComponentCount)}, humanField{"Publication", plain(r.Scene.Publication)}); err != nil {
			return err
		}
		if err := humanList(w, "Enabled tasks", r.Scene.Tasks); err != nil {
			return err
		}
	}
	rows := [][]humanSpan{}
	for _, component := range r.Components {
		rows = append(rows, []humanSpan{hLabel(component.Name), plain(component.Runtime), plain(component.Kind)})
	}
	if err := summaryTable(w, []string{"Component", "Runtime", "Kind"}, rows); err != nil {
		return err
	}
	p := r.Prerequisites
	for _, list := range []struct {
		label  string
		values []string
	}{
		{"Prerequisites (not checked): tools", p.Tools}, {"Inputs", declaredInputNames(p.Inputs)}, {"Seeds", p.Seeds}, {"Required", p.Required}, {"Pass-through", p.PassThrough},
	} {
		if err := humanList(w, list.label, list.values); err != nil {
			return err
		}
	}
	if err := humanFields(w, humanField{"Docker required (not checked)", plain(p.Docker)}, humanField{"Caddy required (not checked)", plain(p.Caddy)}); err != nil {
		return err
	}
	if !c.Bool("verbose") {
		return nil
	}
	for _, input := range p.Inputs {
		if err := humanFields(w, humanField{"Input", hLabel(input.Name)}, humanField{"Description", plain(input.Description)}, humanField{"Secret", plain(input.Secret)}, humanField{"Generate", plain(input.Generate)}); err != nil {
			return err
		}
	}
	for _, group := range []struct {
		label      string
		components []v1.DeclaredComponent
	}{{"Components", r.Components}, {"Task declarations", r.Tasks}} {
		if _, err := humanPrintln(w, hLabel(group.label+":")); err != nil {
			return err
		}
		if len(group.components) == 0 {
			if _, err := humanPrintln(w, "  None."); err != nil {
				return err
			}
		}
		for _, component := range group.components {
			if err := declaredComponentOutput(w, component); err != nil {
				return err
			}
		}
	}
	rows = nil
	for _, name := range sortedNames(r.Resources) {
		v := r.Resources[name]
		rows = append(rows, []humanSpan{hLabel(name), plain(v.Kind), plain(v.SharedService)})
	}
	if err := summaryTable(w, []string{"Resource", "Kind", "Shared service"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, name := range sortedNames(r.Outputs) {
		v := r.Outputs[name]
		rows = append(rows, []humanSpan{hLabel(name), plain(v.Path), plain(v.ConcurrencyGroup), plain(v.EmptyBeforeExecution)})
	}
	if err := summaryTable(w, []string{"Output", "Path", "Concurrency group", "Empty before execution (destructive)"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, name := range sortedNames(r.BuildImages) {
		rows = append(rows, []humanSpan{hLabel(name), hLabel(r.BuildImages[name].Producer)})
	}
	if err := summaryTable(w, []string{"Build image", "Producer"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, name := range sortedNames(r.SharedServices) {
		v := r.SharedServices[name]
		rows = append(rows, []humanSpan{hLabel(name), plain(v.Manager), plain(v.Storage), plain(v.Admin), plain(v.Port)})
	}
	if err := summaryTable(w, []string{"Shared service", "Manager", "Storage", "Admin", "Port"}, rows); err != nil {
		return err
	}
	if r.Publication == nil {
		_, err := humanPrintln(w, "Publication: none.")
		return err
	}
	if err := humanFields(w, humanField{"Publication resource", hLabel(r.Publication.Resource)}, humanField{"Probe kind", plain(r.Publication.ProbeKind)}); err != nil {
		return err
	}
	rows = nil
	for _, route := range r.Publication.Routes {
		rows = append(rows, []humanSpan{plain(route.Path), hLabel(route.Service), hLabel(route.Port), plain(route.Prefix)})
	}
	return summaryTable(w, []string{"Route", "Service", "Port", "Prefix"}, rows)
}

func declaredInputNames(inputs []v1.DeclaredInput) []string {
	names := make([]string, 0, len(inputs))
	for _, input := range inputs {
		names = append(names, input.Name)
	}
	return names
}

func declaredComponentOutput(w io.Writer, c v1.DeclaredComponent) error {
	if err := humanFields(w, humanField{"Component", hLabel(c.Name)}, humanField{"Kind", plain(c.Kind)}, humanField{"Runtime", plain(c.Runtime)}, humanField{"Policy", plain(c.Policy)}, humanField{"Readiness", plain(c.Readiness)}); err != nil {
		return err
	}
	rows := [][]humanSpan{}
	for _, dependency := range c.DependsOn {
		rows = append(rows, []humanSpan{hLabel(dependency.Component), plain(dependency.Condition)})
	}
	if err := summaryTable(w, []string{"Dependency", "Condition"}, rows); err != nil {
		return err
	}
	if err := humanList(w, "Resources", c.Resources); err != nil {
		return err
	}
	if err := humanList(w, "Outputs", c.Outputs); err != nil {
		return err
	}
	rows = nil
	for _, name := range sortedNames(c.Ports) {
		v := c.Ports[name]
		rows = append(rows, []humanSpan{hLabel(name), hLabel(v.Resource), plain(v.ContainerPort)})
	}
	if err := summaryTable(w, []string{"Port", "Resource", "Container port"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range c.Mounts {
		rows = append(rows, []humanSpan{plain(v.Resource), plain(v.Output), plain(v.OriginCACert), plain(v.Target), plain(v.ReadOnly)})
	}
	if err := summaryTable(w, []string{"Mount resource", "Output", "Origin CA cert", "Target", "Read only"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range c.HostMappings {
		rows = append(rows, []humanSpan{plain(v.Origin), plain(v.Host)})
	}
	if err := summaryTable(w, []string{"Host mapping origin", "Host"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, name := range sortedNames(c.Artifacts) {
		rows = append(rows, []humanSpan{hLabel(name), plain(c.Artifacts[name].Path)})
	}
	return summaryTable(w, []string{"Artifact", "Path"}, rows)
}
