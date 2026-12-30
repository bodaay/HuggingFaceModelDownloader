// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bodaay/HuggingFaceModelDownloader/pkg/hfdownloader"
	"gopkg.in/yaml.v3"
)

// ConfigFile represents the persistent configuration file format.
// This matches the CLI config file format for consistency.
type ConfigFile struct {
	CacheDir           string       `json:"cache-dir,omitempty" yaml:"cache-dir,omitempty"`
	Token              string       `json:"token,omitempty" yaml:"token,omitempty"`
	Connections        int          `json:"connections,omitempty" yaml:"connections,omitempty"`
	MaxActive          int          `json:"max-active,omitempty" yaml:"max-active,omitempty"`
	MultipartThreshold string       `json:"multipart-threshold,omitempty" yaml:"multipart-threshold,omitempty"`
	Verify             string       `json:"verify,omitempty" yaml:"verify,omitempty"`
	VerifyWhileJoining *bool        `json:"verify-while-joining,omitempty" yaml:"verify-while-joining,omitempty"` // nil = true
	Retries            int          `json:"retries,omitempty" yaml:"retries,omitempty"`
	Endpoint           string       `json:"endpoint,omitempty" yaml:"endpoint,omitempty"`
	BackoffInitial     string       `json:"backoff-initial,omitempty" yaml:"backoff-initial,omitempty"`
	BackoffMax         string       `json:"backoff-max,omitempty" yaml:"backoff-max,omitempty"`
	Proxy              *ProxyConfig `json:"proxy,omitempty" yaml:"proxy,omitempty"`
	LinkMode           string       `json:"link-mode,omitempty" yaml:"link-mode,omitempty"`
	ExportDir          string       `json:"export-dir,omitempty" yaml:"export-dir,omitempty"`
}

// ProxyConfig holds proxy settings for the config file.
type ProxyConfig struct {
	URL                string `json:"url,omitempty" yaml:"url,omitempty"`
	Username           string `json:"username,omitempty" yaml:"username,omitempty"`
	Password           string `json:"password,omitempty" yaml:"password,omitempty"`
	NoProxy            string `json:"no_proxy,omitempty" yaml:"no_proxy,omitempty"`
	NoEnvProxy         bool   `json:"no_env_proxy,omitempty" yaml:"no_env_proxy,omitempty"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify,omitempty" yaml:"insecure_skip_verify,omitempty"`
}

var configMu sync.Mutex

// configPathOverride is the file given with --config; empty = the default one.
var configPathOverride string

// SetConfigPath makes path the config file, for reading and for saving
// settings. Call it at startup, before anything uses the config; "" goes back
// to the default file.
func SetConfigPath(path string) { configPathOverride = path }

// ConfigPath returns the path to the config file: the one set with
// SetConfigPath, else the first that exists of hfdownloader.json,
// hfdownloader.yaml and hfdownloader.yml in ~/.config (the JSON path if none).
func ConfigPath() string {
	if configPathOverride != "" {
		return configPathOverride
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	configDir := filepath.Join(home, ".config")

	// Check for existing files in order of preference
	jsonPath := filepath.Join(configDir, "hfdownloader.json")
	yamlPath := filepath.Join(configDir, "hfdownloader.yaml")
	ymlPath := filepath.Join(configDir, "hfdownloader.yml")

	if _, err := os.Stat(jsonPath); err == nil {
		return jsonPath
	}
	if _, err := os.Stat(yamlPath); err == nil {
		return yamlPath
	}
	if _, err := os.Stat(ymlPath); err == nil {
		return ymlPath
	}

	// Default to JSON if no file exists
	return jsonPath
}

// LoadConfigFile loads configuration from the config file.
// Returns empty config if file doesn't exist (not an error).
func LoadConfigFile() (*ConfigFile, error) {
	path := ConfigPath()
	if path == "" {
		return &ConfigFile{}, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &ConfigFile{}, nil
		}
		return nil, err
	}

	cfg := &ConfigFile{}
	ext := strings.ToLower(filepath.Ext(path))

	switch ext {
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, err
		}
	default:
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, err
		}
	}

	return cfg, nil
}

// SaveConfigFile saves configuration to the config file.
func SaveConfigFile(cfg *ConfigFile) error {
	configMu.Lock()
	defer configMu.Unlock()

	path := ConfigPath()
	if path == "" {
		return nil
	}

	// Ensure config directory exists
	configDir := filepath.Dir(path)
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return err
	}

	ext := strings.ToLower(filepath.Ext(path))
	var data []byte
	var err error

	switch ext {
	case ".yaml", ".yml":
		data, err = yaml.Marshal(cfg)
	default:
		data, err = json.MarshalIndent(cfg, "", "  ")
	}

	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o644)
}

// UpdateConfigFile sets (or, for nil values, removes) the given keys in the
// config file and keeps every other key as it is. Saving settings from the web
// UI used to rewrite the whole file from the server's few web-managed fields,
// dropping cache-dir, backoff, stall-timeout and every other CLI key. The file
// is written 0600 since it may hold the HF token.
func UpdateConfigFile(updates map[string]any) error {
	configMu.Lock()
	defer configMu.Unlock()

	path := ConfigPath()
	if path == "" {
		return nil
	}
	isYAML := strings.HasSuffix(strings.ToLower(path), ".yaml") || strings.HasSuffix(strings.ToLower(path), ".yml")

	current := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if isYAML {
			err = yaml.Unmarshal(data, &current)
		} else {
			err = json.Unmarshal(data, &current)
		}
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if current == nil {
			current = map[string]any{}
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	for k, v := range updates {
		if v == nil {
			delete(current, k)
		} else {
			current[k] = v
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var data []byte
	var err error
	if isYAML {
		data, err = yaml.Marshal(current)
	} else {
		data, err = json.MarshalIndent(current, "", "  ")
	}
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ApplyConfigToServer applies config file settings to server config.
// CLI flags take precedence (non-zero values are not overwritten).
func ApplyConfigToServer(serverCfg *Config) error {
	fileCfg, err := LoadConfigFile()
	if err != nil {
		return err
	}

	// Only apply values that are not already set via CLI
	if serverCfg.CacheDir == "" && fileCfg.CacheDir != "" {
		serverCfg.CacheDir = fileCfg.CacheDir
	}
	if serverCfg.Token == "" && fileCfg.Token != "" {
		serverCfg.Token = fileCfg.Token
	}
	if serverCfg.Concurrency == 0 && fileCfg.Connections > 0 {
		serverCfg.Concurrency = fileCfg.Connections
	}
	if serverCfg.MaxActive == 0 && fileCfg.MaxActive > 0 {
		serverCfg.MaxActive = fileCfg.MaxActive
	}
	if serverCfg.MultipartThreshold == "" && fileCfg.MultipartThreshold != "" {
		serverCfg.MultipartThreshold = fileCfg.MultipartThreshold
	}
	if serverCfg.Verify == "" && fileCfg.Verify != "" {
		serverCfg.Verify = fileCfg.Verify
	}
	if fileCfg.VerifyWhileJoining != nil {
		serverCfg.VerifyAfterJoining = !*fileCfg.VerifyWhileJoining
	}
	if serverCfg.Retries == 0 && fileCfg.Retries > 0 {
		serverCfg.Retries = fileCfg.Retries
	}
	if serverCfg.Endpoint == "" && fileCfg.Endpoint != "" {
		serverCfg.Endpoint = fileCfg.Endpoint
	}
	if serverCfg.LinkMode == "" && fileCfg.LinkMode != "" {
		serverCfg.LinkMode = fileCfg.LinkMode
	}
	if serverCfg.ExportDir == "" && fileCfg.ExportDir != "" {
		serverCfg.ExportDir = fileCfg.ExportDir
	}

	// Apply proxy settings if not already set
	if serverCfg.Proxy == nil && fileCfg.Proxy != nil {
		serverCfg.Proxy = &hfdownloader.ProxyConfig{
			URL:                fileCfg.Proxy.URL,
			Username:           fileCfg.Proxy.Username,
			Password:           fileCfg.Proxy.Password,
			NoProxy:            fileCfg.Proxy.NoProxy,
			NoEnvProxy:         fileCfg.Proxy.NoEnvProxy,
			InsecureSkipVerify: fileCfg.Proxy.InsecureSkipVerify,
		}
	}

	return nil
}
