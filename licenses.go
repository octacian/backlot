// Package backlot provides bundled attribution and the canonical release installer
// shared by the executable and stock-shell installation entry point.
package backlot

import (
	_ "embed"
	"io"
)

//go:embed LICENSE
var license string

//go:embed THIRD_PARTY_NOTICES.md
var notices string

//go:embed install.sh
var installer string

// InstallerScript returns the canonical stock-shell release installer.
func InstallerScript() string { return installer }

// WriteLicenses writes the full project license and generated dependency notices.
func WriteLicenses(w io.Writer) error {
	_, err := io.WriteString(w, license+"\n"+notices)
	return err
}
