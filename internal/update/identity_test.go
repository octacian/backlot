package update

import (
	"reflect"
	"strings"
	"testing"
)

func TestProbeEnvironmentNormalizesPrivateRequests(t *testing.T) {
	original := []string{"KEEP=value", IdentityOnlyEnvironment + "=0", IdentityOnlyEnvironment + "=1", "BACKLOT_NO_UPDATE_CHECK=0", "BACKLOT_NO_UPDATE_CHECK=other"}
	before := append([]string(nil), original...)
	for _, identity := range []bool{false, true} {
		result := ProbeEnvironment(original, identity)
		seenIdentity, seenDisabled := 0, 0
		for _, entry := range result {
			if strings.HasPrefix(entry, IdentityOnlyEnvironment+"=") {
				seenIdentity++
				if entry != IdentityOnlyEnvironment+"=1" {
					t.Fatal(entry)
				}
			}
			if strings.HasPrefix(entry, "BACKLOT_NO_UPDATE_CHECK=") {
				seenDisabled++
				if entry != "BACKLOT_NO_UPDATE_CHECK=1" {
					t.Fatal(entry)
				}
			}
		}
		if seenDisabled != 1 || seenIdentity != map[bool]int{false: 0, true: 1}[identity] || result[0] != "KEEP=value" {
			t.Fatal(result)
		}
	}
	if !reflect.DeepEqual(original, before) {
		t.Fatal("mutated caller environment")
	}
}
