//go:build linux

package trust

import "os"

func browserFileIdentity(info os.FileInfo) (string, error) { return sourceIdentity(info) }
