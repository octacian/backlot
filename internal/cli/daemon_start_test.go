package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestDaemonStartTimeoutValidation(t *testing.T) {
	for _, value := range []string{"0s", "-1s"} {
		t.Run(value, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "uncreated")
			var out, diagnostic bytes.Buffer
			command := NewCommand(v1.VersionResponse{}, &out, &diagnostic)
			err := command.Run(context.Background(), []string{"backlot", "daemon", "start", "--json", "--state-dir", dir, "--startup-timeout", value})
			var response v1.ErrorResponse
			if err == nil || json.Unmarshal(out.Bytes(), &response) != nil || response.Error.Code != "invalid_arguments" {
				t.Fatal("invalid timeout framing", out.String(), err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("invalid timeout created state directory", err)
			}
		})
	}
}
