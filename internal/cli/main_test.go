package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// Even mocked bootstrap and audit commands write files. Keep all CLI tests
// away from the operator's registry, credentials and configuration.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "assh-cli-test-*")
	if err != nil {
		panic(err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			panic(err)
		}
	}()
	for key, value := range map[string]string{
		"HOME": dir, "USERPROFILE": dir, "XDG_CONFIG_HOME": filepath.Join(dir, "config"),
		"ASSH_STATE_DIR": filepath.Join(dir, "state"), "ASSH_CLIENT_ID": "cli-test",
	} {
		if err := os.Setenv(key, value); err != nil {
			panic(err)
		}
	}
	m.Run()
}
