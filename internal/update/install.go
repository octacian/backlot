//go:build darwin || linux

package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
)

const modulePath = "github.com/octacian/backlot"

type receipt struct {
	Format  int    `json:"format"`
	Path    string `json:"path"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// ReceiptPath locates the installer-owned provenance beside the executable.
func ReceiptPath(binary string) string {
	return filepath.Join(filepath.Dir(binary), "."+filepath.Base(binary)+"-receipt.json")
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func safeExecutable(path string) error {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || canonical != path {
		return fmt.Errorf("executable path is not canonical")
	}
	for _, name := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("executable and parent must be owned and not writable by others")
		}
		if name == path && (!info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0) {
			return fmt.Errorf("executable must be a regular executable file")
		}
	}
	return nil
}

// WriteReceipt records verified script installation bytes. The caller must have
// completed release verification. Replacement holds selected-state ownership;
// same-version bootstrap verifies bytes without replacing the executable.
func WriteReceipt(binary, version, expectedDigest string) error {
	if !Stable(version) {
		return fmt.Errorf("invalid receipt version")
	}
	if err := safeExecutable(binary); err != nil {
		return err
	}
	hash, err := fileHash(binary)
	if err != nil {
		return err
	}
	if hash != expectedDigest {
		return fmt.Errorf("installed bytes differ from verified release")
	}
	return writePrivate(ReceiptPath(binary), receipt{Format: 1, Path: binary, Version: version, SHA256: hash})
}

// Detect conservatively identifies the actual caller installation. Custom paths
// and ambiguous metadata never grant replacement authority.
func Detect(ctx context.Context, binary, version string) v1.InstallationObservation {
	result := v1.InstallationObservation{Method: "unknown", Path: binary, Reason: "use the official installer or manual matching-binary upgrade"}
	if !Stable(version) {
		result.Reason = "development or non-stable build requires manual installation"
		return result
	}
	if err := safeExecutable(binary); err != nil {
		result.Reason = "unsafe or symlinked executable requires manual installation"
		return result
	}
	metadata, err := buildinfo.ReadFile(binary)
	if err != nil || metadata.Path != modulePath+"/cmd/backlot" || metadata.Main.Path != modulePath || metadata.Main.Replace != nil {
		return result
	}
	home, err := os.UserHomeDir()
	if err == nil && binary == filepath.Join(home, ".local", "bin", "backlot") {
		var r receipt
		if err := readPrivate(ReceiptPath(binary), &r); err == nil && r.Format == 1 && r.Path == binary && r.Version == version {
			if hash, err := fileHash(binary); err == nil && hash == r.SHA256 {
				result.Method, result.Reason = "script", ""
				return result
			}
		}
		result.Reason = "missing or mismatched script receipt; rerun the official installer to verify and record provenance"
	}
	if metadata.Main.Version != version || !Stable(metadata.Main.Version) {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := exec.Command("go", "env", "-json", "GOBIN", "GOPATH")
	command.Env = append(ProbeEnvironment(os.Environ(), false), "GOTOOLCHAIN=local", "GO111MODULE=off", "GOWORK=off")
	command.WaitDelay = time.Second
	var output environmentOutput
	command.Stdout = &output
	err = native.RunChild(ctx, command, 0)
	data := output.Bytes()
	if err != nil {
		result.Reason = "cannot resolve active Go bin directory; use manual installation"
		return result
	}
	var environment struct {
		GOBIN  string
		GOPATH string
	}
	if len(data) > 8192 || json.Unmarshal(data, &environment) != nil {
		return result
	}
	bin := environment.GOBIN
	if bin == "" {
		paths := filepath.SplitList(environment.GOPATH)
		if len(paths) == 0 || paths[0] == "" {
			return result
		}
		bin = filepath.Join(paths[0], "bin")
	}
	if filepath.IsAbs(bin) && binary == filepath.Join(bin, "backlot") {
		result.Method, result.Reason = "go", ""
	}
	return result
}

// environmentOutput bounds a misconfigured Go executable's diagnostic response.
type environmentOutput struct{ bytes.Buffer }

func (b *environmentOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 8192 {
		return 0, fmt.Errorf("go environment response exceeds limit")
	}
	return b.Buffer.Write(p)
}
