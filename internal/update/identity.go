package update

import "strings"

// IdentityOnlyEnvironment requests only immutable identity from a known version
// child. It suppresses optional observations, never authorizes installation.
const IdentityOnlyEnvironment = "BACKLOT_VERSION_IDENTITY_ONLY"

// ProbeEnvironment normalizes private probe keys on a child environment copy.
// Only known version probes request identity-only output; other probes remove
// inherited requests. The caller's environment and its backing slice are untouched.
func ProbeEnvironment(environment []string, identityOnly bool) []string {
	result := make([]string, 0, len(environment)+2)
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if key != IdentityOnlyEnvironment && key != "BACKLOT_NO_UPDATE_CHECK" {
			result = append(result, entry)
		}
	}
	result = append(result, "BACKLOT_NO_UPDATE_CHECK=1")
	if identityOnly {
		result = append(result, IdentityOnlyEnvironment+"=1")
	}
	return result
}
