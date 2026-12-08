package v1

// ReleaseObservation describes advisory public release information for the caller.
type ReleaseObservation struct {
	// Latest is the last successfully observed stable tag, if any.
	Latest string `json:"latest,omitempty"`
	// CheckedAt is the successful observation time in UTC RFC3339.
	CheckedAt string `json:"checked_at,omitempty"`
	// Status is fresh, stale, unavailable, or disabled.
	Status string `json:"status"`
}

// InstallationObservation describes the caller's conservative upgrade eligibility.
type InstallationObservation struct {
	// Method is script, go, or unknown.
	Method string `json:"method"`
	// Path is the actual executable selected by the operating system.
	Path string `json:"path,omitempty"`
	// Reason explains an unknown installation without implying ownership.
	Reason string `json:"reason,omitempty"`
}

// UpgradeRecord is one plan or result in the upgrade command's NDJSON stream.
type UpgradeRecord struct {
	// APIVersion identifies the shared contract namespace.
	APIVersion string `json:"api_version"`
	// Type distinguishes the pre-effect plan from the final result.
	Type string `json:"type"`
	// Version is the freshly resolved stable target.
	Version string `json:"version"`
	// Installation identifies the selected executable and method.
	Installation InstallationObservation `json:"installation"`
	// StateDirectory identifies the only daemon scope selected for maintenance.
	StateDirectory string `json:"state_directory"`
	// Commands contains argument vectors; no shell interpretation is implied.
	Commands [][]string `json:"commands"`
	// Installed reports binary installation independently of subsequent failures.
	Installed bool `json:"installed"`
	// Receipt reports written, not_required, or failed when installation completed.
	Receipt string `json:"receipt,omitempty"`
	// Skills reports skipped, installed, unavailable, or failed.
	Skills string `json:"skills,omitempty"`
	// Failure describes a failed phase without including arbitrary subprocess output.
	Failure string `json:"failure,omitempty"`
}
