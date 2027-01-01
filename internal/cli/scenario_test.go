package cli_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

type scenario struct {
	name     string
	includes []string
	sel      func(string) bool
	removed  []string // refs that may legitimately disappear
	noop     bool     // nothing is selected, so the run must change nothing
	build    func(t *testing.T, r *testkit.Repo)
	check    func(t *testing.T, r *testkit.Repo) // extra assertions after the run
}

func hasSuffix(s string) func(string) bool {
	return func(p string) bool { return strings.HasSuffix(p, s) }
}

func exactly(paths ...string) func(string) bool {
	return func(p string) bool {
		for _, x := range paths {
			if p == x {
				return true
			}
		}
		return false
	}
}

const secretGlob = "**/*.secret"

// setupSigning makes commits and tags signed with a throwaway SSH key.
func setupSigning(t *testing.T, r *testkit.Repo) {
	t.Helper()
	key := filepath.Join(r.Root, "signing-key")
	if out, err := exec.CommandContext(context.Background(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil { //nolint:gosec // fixed binary, fixture path
		t.Skipf("ssh-keygen unavailable: %v: %s", err, out)
	}
	r.Git("config", "gpg.format", "ssh")
	r.Git("config", "user.signingkey", key)
}

func isSigned(r *testkit.Repo, rev string) bool {
	return strings.Contains(r.Git("cat-file", "commit", rev), "\ngpgsig")
}

func scenarios() []scenario {
	secrets := hasSuffix(".secret")
	return []scenario{
		{
			name: "add modify delete re-add", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Write("k.secret", "1\n")
				r.Commit("add secret")
				r.Write("k.secret", "2\n")
				r.Write("a.txt", "a2\n")
				r.Commit("modify secret and a")
				r.Remove("k.secret")
				r.Commit("delete secret")
				r.Write("k.secret", "3\n")
				r.Commit("re-add secret")
			},
		},
		{
			name: "renames into and out of selection", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("plain.txt", "plain content\n")
				r.Write("hidden.secret", "hidden content\n")
				r.Commit("base")
				r.Git("mv", "plain.txt", "now.secret")
				r.Commit("rename into selection")
				r.Git("mv", "hidden.secret", "visible.txt")
				r.Commit("rename out of selection")
			},
		},
		{
			name: "pruned and originally empty commits", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.CommitEmpty("originally empty")
				r.Write("s.secret", "s\n")
				r.Commit("secret only")
				r.Write("s.secret", "s2\n")
				r.Commit("secret only again")
				r.CommitEmpty("empty after secrets")
				r.Write("b.txt", "b\n")
				r.Commit("ordinary")
			},
		},
		{
			name: "selected-only root commit", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("root.secret", "r\n")
				r.Commit("root with only a secret")
				r.Write("a.txt", "a\n")
				r.Commit("first real commit")
				r.Write("b.txt", "b\n")
				r.Commit("second real commit")
			},
		},
		{
			name: "ordinary merge", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Git("checkout", "-q", "-b", "feature")
				r.Write("f.txt", "f\n")
				r.Write("f.secret", "fs\n")
				r.Commit("feature work")
				r.Git("checkout", "-q", "main")
				r.Write("m.txt", "m\n")
				r.Commit("main work")
				r.Merge("merge feature", "feature")
			},
		},
		{
			name: "collapsing merge", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Git("checkout", "-q", "-b", "one")
				r.Write("one.secret", "1\n")
				r.Commit("one adds secret")
				r.Git("checkout", "-q", "main")
				r.Git("checkout", "-q", "-b", "two")
				r.Write("two.secret", "2\n")
				r.Commit("two adds secret")
				r.Git("checkout", "-q", "main")
				r.Merge("merge secret-only branches", "one", "two")
				r.Write("after.txt", "x\n")
				r.Commit("after merge")
			},
		},
		{
			name: "merge whose side branch only touches selected paths", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Git("checkout", "-q", "-b", "side")
				r.Write("side.secret", "s\n")
				r.Commit("side secret")
				r.Git("checkout", "-q", "main")
				r.Write("m.txt", "m\n")
				r.Commit("main work")
				r.Merge("merge side", "side")
			},
		},
		{
			name: "merge losing its first parent", includes: []string{secretGlob}, sel: secrets,
			removed: []string{"refs/heads/orphan-secret"},
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Write("b.txt", "b\n")
				r.Commit("main work")
				r.Git("checkout", "-q", "--orphan", "joined")
				r.Git("rm", "-rfq", ".")
				r.Write("only.secret", "o\n")
				r.Commit("first parent is secret only")
				r.Git("branch", "orphan-secret")
				r.Git("merge", "-q", "--allow-unrelated-histories", "--no-ff", "-m", "join", "main")
				r.Git("checkout", "-q", "main")
			},
		},
		{
			name: "octopus merge", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				for _, b := range []string{"b1", "b2", "b3"} {
					r.Git("checkout", "-q", "-b", b, "main")
					r.Write(b+".txt", b+"\n")
					if b == "b2" {
						r.Write("b2.secret", "s\n")
					}
					r.Commit("work on " + b)
				}
				r.Git("checkout", "-q", "main")
				r.Merge("octopus", "b1", "b2", "b3")
			},
		},
		{
			name: "multiple and orphan branches", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Write("a.secret", "s\n")
				r.Commit("base")
				r.Git("branch", "release")
				r.Write("b.txt", "b\n")
				r.Commit("main work")
				r.Git("checkout", "-q", "release")
				r.Write("r.txt", "r\n")
				r.Write("r.secret", "rs\n")
				r.Commit("release work")
				r.Git("checkout", "-q", "--orphan", "docs")
				r.Git("rm", "-rfq", ".")
				r.Write("docs/readme.txt", "docs\n")
				r.Commit("docs root")
				r.Git("checkout", "-q", "main")
			},
		},
		{
			name: "lightweight annotated and pruned-commit tags", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Git("tag", "light-base")
				r.Write("s.secret", "s\n")
				r.Commit("secret only")
				r.Git("tag", "-a", "-m", "annotated on pruned", "ann-pruned")
				r.Git("tag", "light-pruned")
				r.Write("b.txt", "b\n")
				r.Write("t.secret", "t\n")
				r.Commit("rewritten")
				r.Git("tag", "-a", "-m", "annotated on rewritten", "ann-rewritten")
				r.Git("tag", "light-rewritten")
			},
		},
		{
			name: "signed tags and commits around the first affected commit", includes: []string{secretGlob}, sel: secrets,
			build: func(t *testing.T, r *testkit.Repo) {
				setupSigning(t, r)
				r.Git("config", "commit.gpgsign", "true")
				r.Write("a.txt", "a\n")
				r.Commit("signed before")
				r.Git("tag", "-s", "-m", "signed tag before", "signed-before")
				r.Write("s.secret", "s\n")
				r.Write("b.txt", "b\n")
				r.Commit("signed affected")
				r.Git("tag", "-s", "-m", "signed tag on affected", "signed-affected")
				r.Write("c.txt", "c\n")
				r.Commit("signed after")
			},
			check: func(t *testing.T, r *testkit.Repo) {
				if !isSigned(r, "main~2") {
					t.Error("commit before the first affected commit lost its signature")
				}
				if !strings.Contains(r.Git("cat-file", "tag", "signed-before"), "BEGIN SSH SIGNATURE") {
					t.Error("tag on an untouched commit lost its signature")
				}
			},
		},
		{
			name: "wholly selected branch", includes: []string{secretGlob}, sel: secrets,
			removed: []string{"refs/heads/secrets-only", "refs/tags/secrets-tag"},
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Git("checkout", "-q", "--orphan", "secrets-only")
				r.Git("rm", "-rfq", ".")
				r.Write("x.secret", "x\n")
				r.Commit("secret one")
				r.Git("tag", "-a", "-m", "secrets tag", "secrets-tag")
				r.Write("y.secret", "y\n")
				r.Commit("secret two")
				r.Git("checkout", "-q", "main")
			},
		},
		{
			name: "second remote tracking refs", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("base")
				r.Write("s.secret", "s\n")
				r.Commit("add secret")
				r.Write("b.txt", "b\n")
				r.Commit("tip")
				other := r.NewBare("other.git")
				r.Git("remote", "add", "upstream", other)
				r.Git("push", "-q", "upstream", "main", "main~1:refs/heads/behind")
				r.Git("fetch", "-q", "upstream")
			},
		},
		{
			name: "file versus directory path", includes: []string{"vault"}, sel: exactly("vault"),
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("vault", "a file called vault\n")
				r.Commit("vault is a file")
				r.Remove("vault")
				r.Write("vault/keep.txt", "in a directory\n")
				r.Commit("vault becomes a directory")
				r.Write("vault/more.txt", "more\n")
				r.Commit("more in the directory")
			},
		},
		{
			name: "directory selection", includes: []string{"vault/**"}, sel: func(p string) bool { return strings.HasPrefix(p, "vault/") },
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Write("vault/one", "1\n")
				r.Write("vault/deep/two", "2\n")
				r.Commit("base")
				r.Write("vault/one", "1b\n")
				r.Write("b.txt", "b\n")
				r.Commit("edit")
			},
		},
		{
			name: "symlinks executables and submodule entries", includes: []string{secretGlob}, sel: secrets,
			build: func(t *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.WriteMode("bin/tool", "#!/bin/sh\n", 0o755)
				r.WriteMode("run.secret", "#!/bin/sh\nsecret\n", 0o755)
				r.Symlink("link.secret", "a.txt")
				r.Symlink("link.txt", "a.txt")
				r.Commit("modes")
				const sha = "1234567890123456789012345678901234567890"
				r.Git("update-index", "--add", "--cacheinfo", "160000,"+sha+",vendor/lib")
				r.Git("update-index", "--add", "--cacheinfo", "160000,"+sha+",mod.secret")
				r.CommitEmpty("gitlinks")
				// An empty directory is how an uninitialised submodule looks.
				for _, d := range []string{"vendor/lib", "mod.secret"} {
					if err := os.MkdirAll(filepath.Join(r.Work, d), 0o750); err != nil {
						t.Fatal(err)
					}
				}
			},
			check: func(t *testing.T, r *testkit.Repo) {
				out := r.Git("ls-tree", "-r", "HEAD")
				for _, want := range []string{"100755 blob", "120000 blob", "160000 commit"} {
					if !strings.Contains(out, want) {
						t.Errorf("HEAD tree lost %q entries:\n%s", want, out)
					}
				}
			},
		},
		{
			name: "unusual path characters", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("keep me/a b.txt", "k\n")
				r.Write("q\"uote.txt", "q\n")
				r.Write("sp ace/a b.secret", "1\n")
				r.Write("quo\"te.secret", "2\n")
				r.Write("uni/é ü.secret", "3\n")
				r.Write("new\nline.secret", "4\n")
				r.Write("back\\slash.secret", "5\n")
				r.Write("uni/ünï.txt", "6\n")
				r.Commit("odd names")
				r.Write("uni/ünï.txt", "7\n")
				r.Commit("edit odd names")
			},
		},
		{
			name: "non-UTF-8 messages", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Commit("latin1 caf\xe9 before")
				r.Write("s.secret", "s\n")
				r.Write("b.txt", "b\n")
				r.Commit("latin1 na\xefve affected\n\nbody \xff\xfe bytes")
				r.Write("c.txt", "c\n")
				r.Commit("after")
			},
		},
		{
			name: "duplicated blob at an unselected path", includes: []string{secretGlob}, sel: secrets,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Write("dup.secret", "same bytes\n")
				r.Write("copy.txt", "same bytes\n")
				r.Commit("duplicate content")
				r.Write("b.txt", "b\n")
				r.Commit("later")
			},
			check: func(t *testing.T, r *testkit.Repo) {
				if got := r.Git("show", "HEAD:copy.txt"); got != "same bytes\n" {
					t.Errorf("copy.txt = %q", got)
				}
			},
		},
		{
			name: "nothing selected", includes: []string{"**/no-such-file"}, sel: func(string) bool { return false }, noop: true,
			build: func(_ *testing.T, r *testkit.Repo) {
				r.Write("a.txt", "a\n")
				r.Write("s.secret", "s\n")
				r.Commit("base")
				r.Git("tag", "-a", "-m", "tag", "v1")
			},
		},
	}
}

func TestScenarioMatrix(t *testing.T) {
	for _, sc := range scenarios() {
		t.Run(sc.name, func(t *testing.T) {
			r := testkit.New(t)
			sc.build(t, r)
			snap := r.Snapshot()

			args := []string{"run", "--yes"}
			for _, g := range sc.includes {
				args = append(args, "--include", g)
			}
			if res := r.Run(args...); res.Err != nil {
				t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
			}

			if sc.noop {
				for _, p := range snap.VerifyRestored(r) {
					t.Error(p)
				}
				return
			}
			for _, p := range snap.Verify(r, testkit.Expect{Selected: sc.sel, RemovedRefs: sc.removed}) {
				t.Error(p)
			}
			if sc.check != nil {
				sc.check(t, r)
			}

			if res := r.Run("restore", "--yes"); res.Err != nil {
				t.Fatalf("restore: %v\n%s", res.Err, res.Stderr)
			}
			for _, p := range snap.VerifyRestored(r) {
				t.Errorf("after restore: %s", p)
			}
		})
	}
}

func TestScenarioMatrixOriginAheadBehind(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("base")
	r.Write("s.secret", "s\n")
	r.Commit("add secret")
	remote := r.NewBare("origin.git")
	r.Git("remote", "add", "origin", remote)
	r.Git("push", "-q", "origin", "main", "main~1:refs/heads/behind")
	r.Git("fetch", "-q", "origin")
	r.Write("b.txt", "b\n")
	r.Commit("local only ahead")
	upstream := r.NewBare("other.git")
	r.Git("remote", "add", "upstream", upstream)
	r.Git("push", "-q", "upstream", "main")
	r.Git("fetch", "-q", "upstream")
	snap := r.Snapshot()

	if res := r.Run("run", "--yes", "--include", secretGlob); res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}

	var gone []string
	for ref := range snap.Refs {
		if strings.HasPrefix(ref, "refs/remotes/origin/") {
			gone = append(gone, ref)
		}
	}
	for _, p := range snap.Verify(r, testkit.Expect{Selected: hasSuffix(".secret"), RemovedRefs: gone}) {
		// Origin's branches become local branches; the oracle only sees refs
		// that already existed.
		if !strings.HasPrefix(p, "unexpected new ref refs/heads/") {
			t.Error(p)
		}
	}
	if got := strings.TrimSpace(r.Git("log", "-1", "--format=%s", "behind")); got != "base" {
		t.Errorf("behind branch at %q, want base", got)
	}
	if got := strings.TrimSpace(r.Git("log", "-1", "--format=%s", "main")); got != "local only ahead" {
		t.Errorf("main at %q", got)
	}
}
