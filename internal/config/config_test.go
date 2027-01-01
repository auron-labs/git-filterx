package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/config"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNoTemplateActive(t *testing.T) {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "missing.toml"), false, env(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.DefaultTemplates) != 0 {
		t.Errorf("no default template should be active, got %v", cfg.DefaultTemplates)
	}
	if len(cfg.TemplateNames()) == 0 {
		t.Error("built-in templates should be available")
	}
}

func TestSelectionPrecedence(t *testing.T) {
	p := write(t, `backup_dir = "from-file"
restore_origin = false
`)
	cfg, err := config.Load(p, true, env(nil), nil)
	if err != nil || cfg.BackupDir != "from-file" {
		t.Fatalf("file value: %v %q", err, cfg.BackupDir)
	}
	e := env(map[string]string{"GIT_FILTERX_BACKUP_DIR": "from-env", "GIT_FILTERX_RESTORE_ORIGIN": "true"})
	cfg, err = config.Load(p, true, e, nil)
	if err != nil || cfg.BackupDir != "from-env" || !cfg.RestoreOrigin {
		t.Fatalf("env should override file: %v %+v", err, cfg)
	}
	cfg, err = config.Load(p, true, e, map[string]any{config.OverrideBackupDir: "from-flag"})
	if err != nil || cfg.BackupDir != "from-flag" {
		t.Fatalf("flag should override env: %v %q", err, cfg.BackupDir)
	}
}

func TestBackupDirExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := write(t, `backup_dir = "~/from-file"`)
	for _, tc := range []struct {
		name      string
		getenv    func(string) string
		overrides map[string]any
		want      string
	}{
		{"file", env(nil), nil, filepath.Join(home, "from-file")},
		{"env", env(map[string]string{"GIT_FILTERX_BACKUP_DIR": "~/from-env"}), nil, filepath.Join(home, "from-env")},
		{"flag", env(nil), map[string]any{config.OverrideBackupDir: "~/from-flag"}, filepath.Join(home, "from-flag")},
		{"bare", env(nil), map[string]any{config.OverrideBackupDir: "~"}, home},
		{"user form untouched", env(nil), map[string]any{config.OverrideBackupDir: "~other/x"}, "~other/x"},
	} {
		cfg, err := config.Load(p, true, tc.getenv, tc.overrides)
		if err != nil || cfg.BackupDir != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, cfg.BackupDir, err, tc.want)
		}
	}
}

func TestConfigErrors(t *testing.T) {
	cases := map[string]struct{ content, want string }{
		"unknown key":      {"bogus_key = 1\n", "bogus_key"},
		"invalid regex":    {"[templates]\nbad = ['(']\n", `"("`},
		"unknown template": {"default_templates = ['nope']\n", `"nope"`},
		"invalid glob":     {"[templates]\nbad = ['glob:[a']\n", `"glob:[a"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(write(t, tc.content), true, env(nil), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want error naming %s, got %v", tc.want, err)
			}
		})
	}
}

func TestConfigInit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.toml")
	if err := config.Init(p, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p) //nolint:gosec // test path
	if err != nil || string(got) != string(config.Default) {
		t.Fatalf("written file differs from embedded config: %v", err)
	}
	if err := config.Init(p, false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second init without force should refuse, got %v", err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.Init(p, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(config.Default) { //nolint:gosec // test path
		t.Error("force should overwrite")
	}
}
