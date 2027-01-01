// Package config loads, merges and validates the git-filterx configuration.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/viper"

	"github.com/aaronflorey/git-filterx/internal/selection"
)

// Default is the embedded configuration used when no config file exists.
//
//go:embed default.toml
var Default []byte

const (
	// EnvPrefix prefixes every environment variable that overrides a setting.
	EnvPrefix = "GIT_FILTERX_"
	// EnvConfigPath names the environment variable that selects the config file.
	EnvConfigPath = EnvPrefix + "CONFIG"

	keyDefaultTemplates = "default_templates"
	keyRestoreOrigin    = "restore_origin"
	keyBackupDir        = "backup_dir"
	keySkipDirs         = "skip_dirs"
	keyStripCoauthors   = "strip_coauthors"
	keyReplaceAuthors   = "replace_authors"
	keyFindAllow        = "find_allow"
)

// Override keys accepted by Load.
const (
	OverrideRestoreOrigin = keyRestoreOrigin
	OverrideBackupDir     = keyBackupDir
)

// Config is the validated configuration.
type Config struct {
	DefaultTemplates []string                      `mapstructure:"default_templates"`
	RestoreOrigin    bool                          `mapstructure:"restore_origin"`
	BackupDir        string                        `mapstructure:"backup_dir"`
	SkipDirs         []string                      `mapstructure:"skip_dirs"`
	StripCoauthors   []string                      `mapstructure:"strip_coauthors"`
	ReplaceAuthors   []selection.AuthorReplacement `mapstructure:"replace_authors"`
	FindAllow        []string                      `mapstructure:"find_allow"`
	Templates        map[string][]string           `mapstructure:"templates"`
}

// ResolvePath returns the config file location: the flag value, else the
// GIT_FILTERX_CONFIG variable, else $XDG_CONFIG_HOME or ~/.config.
// explicit reports whether the location was requested rather than defaulted.
func ResolvePath(flagValue string, getenv func(string) string) (path string, explicit bool, err error) {
	if flagValue != "" {
		return flagValue, true, nil
	}
	if v := getenv(EnvConfigPath); v != "" {
		return v, true, nil
	}
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		// ~/.config on macOS too, rather than os.UserConfigDir's Library/Application Support.
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false, fmt.Errorf("locate home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "git-filterx", "config.toml"), false, nil
}

// Load reads the config file at path (the embedded default when it does not
// exist and was not explicitly requested), applies environment variables and
// then overrides, and validates the result once.
func Load(path string, explicit bool, getenv func(string) string, overrides map[string]any) (*Config, error) {
	data := Default
	if path != "" {
		b, err := os.ReadFile(path) //nolint:gosec // the config location is user-chosen
		switch {
		case err == nil:
			data = b
		case errors.Is(err, fs.ErrNotExist) && !explicit:
		default:
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	defaults, err := read(Default)
	if err != nil {
		return nil, fmt.Errorf("embedded default config: %w", err)
	}
	v, err := read(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	for _, key := range []string{keyDefaultTemplates, keyRestoreOrigin, keyBackupDir, keySkipDirs, keyStripCoauthors, keyReplaceAuthors, keyFindAllow} {
		v.SetDefault(key, defaults.Get(key))
	}

	if err := applyEnv(v, getenv); err != nil {
		return nil, err
	}
	for key, val := range overrides {
		v.Set(key, val)
	}

	var cfg Config
	if err := v.UnmarshalExact(&cfg); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	// Shells leave ~ alone after = (--backup-dir=~/x), and TOML and
	// environment values are never expanded.
	if cfg.BackupDir == "~" || strings.HasPrefix(cfg.BackupDir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("backup_dir: locate home directory: %w", err)
		}
		cfg.BackupDir = filepath.Join(home, cfg.BackupDir[1:])
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, nil
}

// read parses TOML into a local viper instance. The key delimiter is
// non-default so template names containing dots stay single keys.
func read(data []byte) (*viper.Viper, error) {
	v := viper.NewWithOptions(viper.KeyDelimiter("::"))
	v.SetConfigType("toml")
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("parse TOML: %w", err)
	}
	return v, nil
}

func applyEnv(v *viper.Viper, getenv func(string) string) error {
	for _, key := range []string{keyDefaultTemplates, keySkipDirs, keyStripCoauthors, keyFindAllow} {
		if val := getenv(EnvPrefix + strings.ToUpper(key)); val != "" {
			v.Set(key, splitList(val))
		}
	}
	if val := getenv(EnvPrefix + "BACKUP_DIR"); val != "" {
		v.Set(keyBackupDir, val)
	}
	if val := getenv(EnvPrefix + "RESTORE_ORIGIN"); val != "" {
		b, err := strconv.ParseBool(val)
		if err != nil {
			return fmt.Errorf("environment variable %sRESTORE_ORIGIN: invalid boolean %q", EnvPrefix, val)
		}
		v.Set(keyRestoreOrigin, b)
	}
	return nil
}

func splitList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (c *Config) validate() error {
	for _, name := range c.TemplateNames() {
		for _, expr := range c.Templates[name] {
			if err := selection.ValidateTemplatePattern(expr); err != nil {
				return fmt.Errorf("template %q: %w", name, err)
			}
		}
	}
	for key, list := range map[string][]string{keyStripCoauthors: c.StripCoauthors, keyFindAllow: c.FindAllow} {
		for _, expr := range list {
			if _, err := regexp.Compile(expr); err != nil {
				return fmt.Errorf("%s: invalid regex %q: %w", key, expr, err)
			}
		}
	}
	for _, r := range c.ReplaceAuthors {
		if r.Find == "" {
			return fmt.Errorf("%s: entry has an empty find", keyReplaceAuthors)
		}
		if _, err := regexp.Compile(r.Find); err != nil {
			return fmt.Errorf("%s: invalid regex %q: %w", keyReplaceAuthors, r.Find, err)
		}
	}
	for _, name := range c.DefaultTemplates {
		if _, ok := c.Templates[strings.ToLower(name)]; !ok {
			return fmt.Errorf("default_templates: unknown template %q", name)
		}
	}
	return nil
}

// TemplateNames returns the configured template names in sorted order.
func (c *Config) TemplateNames() []string {
	names := make([]string, 0, len(c.Templates))
	for name := range c.Templates {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TemplatePatterns returns the entries of the named template under its
// canonical name. Names are case-insensitive because the config reader
// lowercases table keys.
func (c *Config) TemplatePatterns(name string) (canonical string, patterns []string, err error) {
	canonical = strings.ToLower(name)
	patterns, ok := c.Templates[canonical]
	if !ok {
		return "", nil, fmt.Errorf("unknown template %q", name)
	}
	return canonical, patterns, nil
}

// Init writes the embedded default config to path, creating parent
// directories. Without force an existing file is left untouched and an error
// is returned.
func Init(path string, force bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0o600) //nolint:gosec // the config location is user-chosen
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("config file %s already exists (use --force to overwrite)", path)
	}
	if err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	if _, err := f.Write(Default); err != nil {
		_ = f.Close()
		return fmt.Errorf("write config %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}
