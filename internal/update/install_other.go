//go:build !darwin && !linux

package update

import (
	"context"
	"fmt"
	v1 "github.com/octacian/backlot/api/v1"
)

// Detect reports unsupported platform installation handling.
func Detect(_ context.Context, binary, _ string) v1.InstallationObservation {
	return v1.InstallationObservation{Method: "unknown", Path: binary, Reason: "self-upgrade requires macOS ARM64 or Linux amd64"}
}

// WriteReceipt refuses unsupported platform receipts.
func WriteReceipt(string, string, string) error {
	return fmt.Errorf("installer requires macOS or Linux")
}
