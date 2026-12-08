package cli

import (
	"io"

	v1 "github.com/octacian/backlot/api/v1"
)

// historicalMetadataOutput retains the rest of the safe recorded attempt view.
// These identities and observations grant no current lifecycle or secret authority.
func historicalMetadataOutput(w io.Writer, a v1.Attempt) error {
	r := a.Result
	if err := humanFields(w, humanField{"Completed", plain(r.CompletedAt)}, humanField{"Evidence observed (legacy inferred retention start)", plain(r.EvidenceObservedAt)}); err != nil {
		return err
	}
	rows := [][]humanSpan{}
	for _, name := range sortedNames(r.Ports) {
		rows = append(rows, []humanSpan{hLabel(name), plain(r.Ports[name])})
	}
	if err := summaryTable(w, []string{"Recorded port", "Value"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range r.BuildImages {
		rows = append(rows, []humanSpan{hLabel(v.Name), hLabel(v.Producer), hID(v.Attempt), plain(v.Tag), hID(v.ID)})
	}
	if err := summaryTable(w, []string{"Build image", "Producer", "Attempt", "Tag", "Image ID (provenance only)"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range r.Artifacts {
		rows = append(rows, []humanSpan{hLabel(v.Component), hLabel(v.Name), hID(v.Attempt), plain(v.Path)})
	}
	if err := summaryTable(w, []string{"Artifact component", "Name", "Attempt", "Recorded path"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range r.Fixtures {
		value := v.Value
		if v.Sensitive {
			value = "[redacted]"
		}
		rows = append(rows, []humanSpan{hLabel(v.Component), hLabel(v.Name), plain(v.Description), plain(value), plain(v.Sensitive)})
	}
	if err := summaryTable(w, []string{"Fixture component", "Name", "Description", "Value", "Sensitive"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range r.NativeCleanup {
		rows = append(rows, []humanSpan{hLabel(v.Component), hID(v.Attempt)})
	}
	if err := summaryTable(w, []string{"Native cleanup component", "Recorded cleanup attempt"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range r.ImageChangeWarnings {
		rows = append(rows, []humanSpan{hLabel(v.Component), plain(v.Image), hID(v.PreviousID), hID(v.ID), hWarning(v.Message)})
	}
	if err := summaryTable(w, []string{"Image change component", "Image", "Previous ID", "ID", "Warning"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, v := range a.NativeOwnershipWarnings {
		rows = append(rows, []humanSpan{hID(v.Attempt), plain(v.RecordedAt), hWarning(v.Message)})
	}
	if err := summaryTable(w, []string{"Abandoned native attempt", "Recorded at", "Warning"}, rows); err != nil {
		return err
	}
	if v := r.Settlement; v != nil {
		return humanFields(w, humanField{"Settlement instance (diagnostic only)", hID(v.InstanceID)}, humanField{"Settlement attempt", hID(v.Attempt)}, humanField{"Settlement generation", hID(v.Generation)})
	}
	return nil
}
