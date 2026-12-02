package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	AccessKey string `toml:"access_key"`
	SecretKey string `toml:"secret_key"`
	Bucket    string `toml:"bucket"`
	Domain    string `toml:"domain"`
	Prefix    string `toml:"prefix"`
	Quality   int    `toml:"quality"`
	MaxWidth  int    `toml:"max_width"`
	MDRoot    string `toml:"md_root"`
}

func configDir() string {
	if d := os.Getenv("DOGEUP_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "dogeup")
}

func cacheDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "dogeup")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

func loadConfig() (*Config, error) {
	cfg := &Config{Prefix: "blog/", Quality: 80, MaxWidth: 2000}
	path := filepath.Join(configDir(), "config.toml")

	if st, err := os.Stat(path); err == nil {
		if st.Mode().Perm()&0o077 != 0 {
			warnf("%s is readable by others; run: chmod 600 %s", path, path)
		}
		if _, err := toml.DecodeFile(path, cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if v := os.Getenv("DOGECLOUD_ACCESS_KEY"); v != "" {
		cfg.AccessKey = v
	}
	if v := os.Getenv("DOGECLOUD_SECRET_KEY"); v != "" {
		cfg.SecretKey = v
	}

	var missing []string
	for name, v := range map[string]string{
		"access_key": cfg.AccessKey, "secret_key": cfg.SecretKey,
		"bucket": cfg.Bucket, "domain": cfg.Domain,
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing config %s (in %s or env)", strings.Join(missing, ", "), path)
	}

	cfg.Domain = strings.TrimRight(cfg.Domain, "/")
	if !strings.HasPrefix(cfg.Domain, "http://") && !strings.HasPrefix(cfg.Domain, "https://") {
		return nil, fmt.Errorf("domain must start with http:// or https://")
	}
	cfg.Prefix = strings.TrimLeft(cfg.Prefix, "/")
	if cfg.Prefix != "" && !strings.HasSuffix(cfg.Prefix, "/") {
		cfg.Prefix += "/"
	}
	if cfg.Quality <= 0 || cfg.Quality > 100 {
		cfg.Quality = 80
	}
	cfg.MDRoot = expandHome(cfg.MDRoot)
	return cfg, nil
}

func (c *Config) URLFor(key string) string { return c.Domain + "/" + key }

// KeyFromURL returns the object key if u points at our domain and prefix.
func (c *Config) KeyFromURL(u string) (string, bool) {
	for _, d := range []string{c.Domain, strings.Replace(c.Domain, "https://", "http://", 1)} {
		if rest, ok := strings.CutPrefix(u, d+"/"); ok {
			rest, _, _ = strings.Cut(rest, "?")
			return rest, strings.HasPrefix(rest, c.Prefix)
		}
	}
	return "", false
}
