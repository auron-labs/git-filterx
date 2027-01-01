package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/config"
)

func TestSelectionPrecedence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(p, []byte("default_templates = ['a']\n[templates]\na = ['^x$']\nb = ['^y$']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p, true, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}

	sel, err := resolveSelection(cfg, selectionFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if !sel.Match("x") || sel.Match("y") {
		t.Error("default template a should be active")
	}

	sel, err = resolveSelection(cfg, selectionFlags{templates: []string{"b"}})
	if err != nil {
		t.Fatal(err)
	}
	if sel.Match("x") || !sel.Match("y") {
		t.Error("--template b should replace default template a")
	}

	sel, err = resolveSelection(cfg, selectionFlags{templates: []string{"b"}, excludes: []string{"y"}})
	if err != nil {
		t.Fatal(err)
	}
	if sel.Match("y") {
		t.Error("exclude must protect a template match")
	}
}
