//go:build !linux

package trust

import "os"

func browserFileIdentity(os.FileInfo) (string, error) {
	return "", problem("browser NSS trust is supported only on Linux")
}
