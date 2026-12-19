package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// DefaultConfigPaths defines the strict disk-only search order for the baseline YAML.
var DefaultConfigPaths = []string{
	"/etc/forge/default.yaml",
	"config/default.yaml",
}

// Options injects external I/O dependencies for deterministic unit testing.
type Options struct {
	DefaultPaths []string
	Getenv       func(string) string
	ReadFile     func(string) ([]byte, error)
}

func (o Options) withDefaults() Options {
	if len(o.DefaultPaths) == 0 {
		o.DefaultPaths = DefaultConfigPaths
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.ReadFile == nil {
		o.ReadFile = os.ReadFile
	}
	return o
}

// Load resolves configuration using the ADR 0011 4-layer precedence:
// 1. default.yaml (strict disk lookup: /etc/forge/default.yaml -> config/default.yaml)
// 2. CONFIG_FILE YAML overlay
// 3. Explicit environment variables
// 4. *_FILE secret files (trimmed)
func Load() (Config, error) {
	return LoadWithOptions(Options{})
}

// LoadWithOptions resolves configuration using custom I/O hooks.
func LoadWithOptions(opts Options) (Config, error) {
	opts = opts.withDefaults()

	cfg, err := loadYAMLBaseAndOverlay(opts)
	if err != nil {
		return Config{}, err
	}
	if err := applyEnvOverrides(&cfg, opts.Getenv); err != nil {
		return Config{}, err
	}
	if err := applySecretFiles(&cfg, opts); err != nil {
		return Config{}, err
	}
	if err := finalizeAndValidate(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// LoadHealthcheckPort resolves only server.port (default.yaml -> CONFIG_FILE -> PORT)
// without loading or validating any secrets, keeping --healthcheck lightweight.
func LoadHealthcheckPort() (int, error) {
	return LoadHealthcheckPortWithOptions(Options{})
}

// LoadHealthcheckPortWithOptions resolves only server.port using custom I/O hooks.
func LoadHealthcheckPortWithOptions(opts Options) (int, error) {
	opts = opts.withDefaults()

	cfg, err := loadYAMLBaseAndOverlay(opts)
	if err != nil {
		return 0, err
	}
	if err := overrideInt(opts.Getenv, "PORT", &cfg.Server.Port); err != nil {
		return 0, err
	}
	if err := validatePort("server.port", cfg.Server.Port); err != nil {
		return 0, err
	}
	return cfg.Server.Port, nil
}

func loadYAMLBaseAndOverlay(opts Options) (Config, error) {
	defaultPath, rawDefault, err := readFirstExistingFile(opts.DefaultPaths, opts.ReadFile)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	if err := decodeStrictYAML(defaultPath, rawDefault, &cfg, false); err != nil {
		return Config{}, err
	}

	if overlayPath := strings.TrimSpace(opts.Getenv("CONFIG_FILE")); overlayPath != "" {
		rawOverlay, err := opts.ReadFile(overlayPath)
		if err != nil {
			return Config{}, fmt.Errorf("read CONFIG_FILE %q: %w", overlayPath, err)
		}
		if err := decodeStrictYAML(overlayPath, rawOverlay, &cfg, true); err != nil {
			return Config{}, err
		}
	}

	return cfg, nil
}

func readFirstExistingFile(paths []string, readFile func(string) ([]byte, error)) (string, []byte, error) {
	for _, p := range paths {
		data, err := readFile(p)
		if err == nil {
			return p, data, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return "", nil, fmt.Errorf("read default config %q: %w", p, err)
	}
	return "", nil, fmt.Errorf("default config file not found (searched: %s)", strings.Join(paths, ", "))
}

func decodeStrictYAML(source string, data []byte, target *Config, allowEmpty bool) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	err := dec.Decode(target)
	if errors.Is(err, io.EOF) {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("parse YAML %q: file is empty", source)
	}
	if err != nil {
		return fmt.Errorf("parse YAML %q: %w", source, err)
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("parse YAML %q: unexpected trailing YAML document", source)
	}
	return nil
}
