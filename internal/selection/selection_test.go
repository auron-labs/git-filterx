package selection_test

import (
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/selection"
)

func TestSelectionPrecedence(t *testing.T) {
	t.Run("exclude glob protects a path matched by a regex", func(t *testing.T) {
		s, err := selection.New([]selection.Rule{{Template: "t", Pattern: `\.env$`}}, nil, []string{"examples/**"}, nil, nil)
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
		s, err := selection.New(nil, []string{"secrets/**"}, []string{"secrets/keep.txt"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !s.Match("secrets/a.txt") || s.Match("secrets/keep.txt") {
			t.Error("exclude must win over include")
		}
	})
	t.Run("globs are anchored and star does not cross slash", func(t *testing.T) {
		s, err := selection.New(nil, []string{"*.log"}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !s.Match("a.log") || s.Match("dir/a.log") {
			t.Error("* must not cross /")
		}
	})
}

func TestTemplateGlobAndRegex(t *testing.T) {
	s, err := selection.New([]selection.Rule{
		{Template: "keys", Pattern: `(^|/)id_rsa$`},
		{Template: "keys", Pattern: "glob:*.pem"},
		{Template: "keys", Pattern: "glob:**/*.key"},
	}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"home/id_rsa": true,
		"a.pem":       true,
		"dir/a.pem":   false,
		"dir/a.key":   true,
	} {
		if got := s.Match(path); got != want {
			t.Errorf("Match(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestNoTemplateActive(t *testing.T) {
	s, err := selection.New(nil, nil, []string{"x"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Active() || s.Match("anything") {
		t.Error("an empty selection must select nothing")
	}
}

func TestConfigErrors(t *testing.T) {
	_, err := selection.New([]selection.Rule{{Template: "t", Pattern: "("}}, nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `"("`) {
		t.Errorf("bad regex error should name the entry, got %v", err)
	}
	_, err = selection.New(nil, []string{"[a"}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `"[a"`) {
		t.Errorf("bad glob error should name the entry, got %v", err)
	}
	_, err = selection.New([]selection.Rule{{Template: "t", Pattern: "glob:[a"}}, nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `"glob:[a"`) {
		t.Errorf("bad template glob error should name the entry, got %v", err)
	}
}

func TestStripCoauthors(t *testing.T) {
	s, err := selection.New(nil, nil, nil, []string{`(?i)noreply@anthropic\.com`, `^Bot `}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		in, want string
		changed  bool
	}{
		"trailer block emptied": {"fix\n\nCo-authored-by: Claude <noreply@anthropic.com>\n", "fix\n", true},
		"keeps other trailers": {
			"fix\n\nSigned-off-by: A <a@x>\nco-authored-by: Bot <b@x>\nCo-authored-by: Human <h@x>\n",
			"fix\n\nSigned-off-by: A <a@x>\nCo-authored-by: Human <h@x>\n", true,
		},
		"no match":              {"fix\n\nCo-authored-by: Human <h@x>\n", "", false},
		"pattern not a trailer": {"mentions noreply@anthropic.com\n", "", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, changed := s.StripCoauthors([]byte(tc.in))
			if changed != tc.changed || (changed && string(got) != tc.want) {
				t.Errorf("got %q, %v; want %q, %v", got, changed, tc.want, tc.changed)
			}
		})
	}
	if _, err := selection.New(nil, nil, nil, []string{"("}, nil); err == nil {
		t.Error("invalid co-author regex must be rejected")
	}
}

func TestReplaceAuthors(t *testing.T) {
	s, err := selection.New(nil, nil, nil, nil, []selection.AuthorReplacement{
		{Find: `@old\.example\.com>`, Replace: `@new.example.com>`},
		{Find: `^(.*) <[^>]+@new\.example\.com>$`, Replace: `$1 <renamed@example.com>`},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		in, want string
		changed  bool
	}{
		"author and committer": {
			"author Old Name <old@old.example.com> 1700000000 +0000\ncommitter Old Name <old@old.example.com> 1700000060 -0500\nencoding UTF-8\n",
			"author Old Name <renamed@example.com> 1700000000 +0000\ncommitter Old Name <renamed@example.com> 1700000060 -0500\nencoding UTF-8\n",
			true,
		},
		"no match": {"author A <a@elsewhere> 1 +0000\n", "", false},
		"no email part": {
			"author no-brackets 1 +0000\ncommitter C <c@old.example.com> 2 +0000\n",
			"author no-brackets 1 +0000\ncommitter C <renamed@example.com> 2 +0000\n",
			true,
		},
		"committer only line": {
			"committer C <c@old.example.com> 2 +0000\n",
			"committer C <renamed@example.com> 2 +0000\n",
			true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, changed := s.ReplaceAuthors([]byte(tc.in))
			if changed != tc.changed || (changed && string(got) != tc.want) {
				t.Errorf("got %q, %v; want %q, %v", got, changed, tc.want, tc.changed)
			}
		})
	}
	if _, err := selection.New(nil, nil, nil, nil, []selection.AuthorReplacement{{Find: "(", Replace: "x"}}); err == nil {
		t.Error("invalid replace_authors regex must be rejected")
	}
	if _, err := selection.New(nil, nil, nil, nil, []selection.AuthorReplacement{{Find: "", Replace: "x"}}); err == nil {
		t.Error("empty replace_authors find must be rejected")
	}
	if !s.Active() {
		t.Error("a selector with only author replacements must be active")
	}
}

func TestFinder(t *testing.T) {
	f, err := selection.NewFinder([]selection.Rule{{Template: "credentials", Pattern: `(^|/)credentials\.json$`}}, []string{`\.(go|json)$`})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"main.go":                 false,
		"config/app.json":         false,
		"config/credentials.json": true, // a template overrides the allow list
		"dump.sql.gz":             true,
	} {
		if got := f.Match(path); got != want {
			t.Errorf("Match(%q) = %v, want %v", path, got, want)
		}
	}
	if _, err := selection.NewFinder(nil, []string{"("}); err == nil {
		t.Error("invalid allow regex must be rejected")
	}
}
