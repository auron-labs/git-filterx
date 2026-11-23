package selection_test

import (
	"strings"
	"testing"

	"github.com/aaronflorey/git-filter/internal/selection"
)

func TestSelectionPrecedence(t *testing.T) {
	t.Run("exclude glob protects a path matched by a regex", func(t *testing.T) {
		s, err := selection.New([]selection.Rule{{Template: "t", Pattern: `\.env$`}}, nil, []string{"examples/**"})
		if err != nil {
			t.Fatal(err)
		}
		if !s.Match("app/.env") {
			t.Error("app/.env should be selected")
		}
		if s.Match("examples/.env") {
			t.Error("examples/.env should be protected by the exclude glob")
		}
	})
	t.Run("exclude glob protects a path matched by an include glob", func(t *testing.T) {
		s, err := selection.New(nil, []string{"secrets/**"}, []string{"secrets/keep.txt"})
		if err != nil {
			t.Fatal(err)
		}
		if !s.Match("secrets/a.txt") || s.Match("secrets/keep.txt") {
			t.Error("exclude must win over include")
		}
	})
	t.Run("globs are anchored and star does not cross slash", func(t *testing.T) {
		s, err := selection.New(nil, []string{"*.log"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !s.Match("a.log") || s.Match("dir/a.log") {
			t.Error("* must not cross /")
		}
	})
}

func TestNoTemplateActive(t *testing.T) {
	s, err := selection.New(nil, nil, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Active() || s.Match("anything") {
		t.Error("an empty selection must select nothing")
	}
}

func TestConfigErrors(t *testing.T) {
	_, err := selection.New([]selection.Rule{{Template: "t", Pattern: "("}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `"("`) {
		t.Errorf("bad regex error should name the entry, got %v", err)
	}
	_, err = selection.New(nil, []string{"[a"}, nil)
	if err == nil || !strings.Contains(err.Error(), `"[a"`) {
		t.Errorf("bad glob error should name the entry, got %v", err)
	}
}
