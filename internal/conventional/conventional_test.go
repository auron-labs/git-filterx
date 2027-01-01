package conventional_test

import (
	"testing"

	"github.com/aaronflorey/git-filterx/internal/conventional"
)

// Each case pins one heuristic from the command's contract. want is the full
// rewritten message; want == in means the message must be left alone.
func TestRewrite(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"scope with add", "Docker: add x y z\n", "feat(docker): add x y z\n"},
		{"scope with fix", "Docker: fix x y z\n", "fix(docker): fix x y z\n"},
		{"scope with refactor", "Docker: refactor the parser\n", "refactor(docker): refactor the parser\n"},
		{"scope is lowercased", "DOCKER: add x\n", "feat(docker): add x\n"},
		{"scope breaking marker", "Docker!: fix x\n", "fix(docker)!: fix x\n"},
		{"two-word scope", "Language packs: add Czech\n", "feat(language-packs): add Czech\n"},
		{"three-word scope", "AI look-ups page: fix x\n", "fix(ai-look-ups-page): fix x\n"},
		{"four words are not a scope", "one two three four: add x\n", "feat: one two three four: add x\n"},
		{"scope separators collapse", "open & write: tweak x\n", "chore(open-write): tweak x\n"},
		{"scope apostrophe dropped", "What's on: tweak x\n", "chore(whats-on): tweak x\n"},
		{"path scope", "ui/editor: fix x\n", "fix(ui/editor): fix x\n"},
		{"scope decides type as a last resort", "lsp tests: inject runner\n", "test(lsp-tests): inject runner\n"},
		{"description type beats scope type", "New chat: fix focus\n", "fix(new-chat): fix focus\n"},
		{"readme scope is docs", "README: remove TOC\n", "docs(readme): remove TOC\n"},
		{"verb-led prefix is a sentence", "Remove dead code: unused helpers\n", "feat: remove dead code: unused helpers\n"},
		{"verb-led breaking prefix", "Remove old API!: use v2\n", "feat!: remove old API!: use v2\n"},
		{"issue reference is not a scope", "Fix #33: stalled scan\n", "fix: fix #33: stalled scan\n"},
		{"lone verb joins description", "Add: Dark mode\n", "feat: add Dark mode\n"},
		{"lone verb yields to another verb", "Update: remove dead files\n", "feat: remove dead files\n"},
		{"bare create", "create the login page\n", "feat: create the login page\n"},
		{"revert beats the quoted subject", "Revert \"Add x\"\n", "revert: revert \"Add x\"\n"},
		{"rename is a refactor", "Rename x to y\n", "refactor: rename x to y\n"},
		{"type alias", "Bugfix: add the missing log\n", "fix: add the missing log\n"},
		{"type alias with scope", "Feature(core): x\n", "feat(core): x\n"},
		{"spaced type prefix", "feat (core) : remove x\n", "feat(core): remove x\n"},
		{"bare fix", "fix the parser\n", "fix: fix the parser\n"},
		{"fixes form", "Fixes the parser\n", "fix: fixes the parser\n"},
		{"bare add", "add x y z\n", "feat: add x y z\n"},
		{"remove is a feat", "remove the old flag\n", "feat: remove the old flag\n"},
		{"change is a feat", "change the login flow\n", "feat: change the login flow\n"},
		{"replace is a feat", "replace the cache\n", "feat: replace the cache\n"},
		{"new is a feat", "new endpoint\n", "feat: new endpoint\n"},
		{"refactor keyword", "refactor the parser\n", "refactor: refactor the parser\n"},
		{"github actions is ci", "update github actions workflow\n", "ci: update github actions workflow\n"},
		{"ci token", "update CI config\n", "ci: update CI config\n"},
		{"docs keyword", "fix docs typo\n", "fix: fix docs typo\n"},
		{"documentation alone", "update documentation\n", "docs: update documentation\n"},
		{"test keyword", "add test for parser\n", "feat: add test for parser\n"},
		{"no keyword is chore", "tweak stuff\n", "chore: tweak stuff\n"},
		{"keyword inside a word", "prefix the parser\n", "chore: prefix the parser\n"},
		{"near conventional type", "feat:add x\n", "feat: add x\n"},
		{"near conventional scope", "fix(core):missing space\n", "fix(core): missing space\n"},
		{"trailing stop dropped", "add x.\n", "feat: add x\n"},
		{"already conventional", "feat(docker): add x y z\n", "feat(docker): add x y z\n"},
		{"already conventional bare", "docs: correct minor typos\n", "docs: correct minor typos\n"},
		{"body preserved", "Docker: fix x\n\nbody line\nsecond line\n", "fix(docker): fix x\n\nbody line\nsecond line\n"},
		{"no trailing newline", "fix the bug", "fix: fix the bug"},
		{"empty message", "\n", "\n"},
		{"prefix without description", "Docker:\n", "Docker:\n"},
		{"lone word colon", "feat:\n", "feat:\n"},
		{"scheme is not a scope", "https://example.com/page\n", "chore: https://example.com/page\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := conventional.Rewrite([]byte(tc.in))
			if string(got) != tc.want {
				t.Errorf("Rewrite(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if changed != (tc.want != tc.in) {
				t.Errorf("Rewrite(%q) changed=%v, want %v", tc.in, changed, tc.want != tc.in)
			}
			if changed {
				if !conventional.IsConventional(got) {
					t.Errorf("rewritten %q is not conventional", got)
				}
				if again, changedAgain := conventional.Rewrite(got); changedAgain {
					t.Errorf("Rewrite is not idempotent: %q -> %q", got, again)
				}
			}
		})
	}
}

func TestIsConventional(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want bool
	}{
		{"feat: x\n", true},
		{"fix(core)!: x\n\nbody\n\nReviewed-by: Z\n", true},
		{"Fix: x\n", true}, // the parser accepts a capitalised type
		{"feat:x\n", false},
		{"feat: x\nbody without a blank line\n", false},
		{"random subject\n", false},
		{"\n", false},
	} {
		if got := conventional.IsConventional([]byte(tc.msg)); got != tc.want {
			t.Errorf("IsConventional(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}
