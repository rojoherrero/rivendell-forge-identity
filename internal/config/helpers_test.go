package config_test

import (
	"io/fs"
	"os"
	"testing"
)

const repoDefaultYAML = "../../config/default.yaml"

func mapEnv(vals map[string]string) func(string) string {
	return func(k string) string {
		return vals[k]
	}
}

func memFiles(files map[string]string) func(string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		v, ok := files[path]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(v), nil
	}
}

func readRepoDefault(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(repoDefaultYAML)
	if err != nil {
		t.Fatalf("read repo default.yaml: %v", err)
	}
	return string(b)
}
