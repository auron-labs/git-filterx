package cli_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// propertySeeds is the number of random histories to try. CI uses the small
// default; scheduled runs raise it with GIT_FILTERX_PROPERTY_SEEDS.
func propertySeeds(t *testing.T) int {
	t.Helper()
	v := os.Getenv("GIT_FILTERX_PROPERTY_SEEDS")
	if v == "" {
		return 8
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("GIT_FILTERX_PROPERTY_SEEDS=%q: want a positive integer", v)
	}
	return n
}

// buildRandomHistory creates a history of branches, merges, tags and
// secret/plain file churn. Every branch owns a directory, so merges never
// conflict, and the root commit always holds a plain file.
func buildRandomHistory(t *testing.T, r *testkit.Repo, rng *rand.Rand) {
	t.Helper()
	n := 0
	msg := func(what string) string {
		n++
		return fmt.Sprintf("%s %d", what, n)
	}
	r.Write("root.txt", "root\n")
	r.Commit(msg("root"))

	branches := []string{"main"}
	dirs := map[string]string{"main": "m"}
	names := []string{"plain.txt", "data.bin", "k.secret", "sub/deep.secret", "sub/plain.txt", "notes.md"}

	for range 10 + rng.IntN(20) {
		cur := branches[rng.IntN(len(branches))]
		r.Git("checkout", "-q", cur)
		dir := dirs[cur]
		switch op := rng.IntN(10); {
		case op < 5:
			for range 1 + rng.IntN(3) {
				r.Write(dir+"/"+names[rng.IntN(len(names))], fmt.Sprintf("content %d\n", rng.Uint32()))
			}
			r.Commit(msg("change"))
		case op < 6:
			p := dir + "/" + names[rng.IntN(len(names))]
			if _, err := os.Stat(r.Work + "/" + p); err == nil {
				r.Remove(p)
			}
			r.Commit(msg("delete"))
		case op < 7:
			r.CommitEmpty(msg("empty"))
		case op < 8 && len(branches) < 4:
			name := fmt.Sprintf("b%d", len(branches))
			r.Git("checkout", "-q", "-b", name)
			branches = append(branches, name)
			dirs[name] = name
			r.Write(name+"/"+names[rng.IntN(len(names))], "branch\n")
			r.Commit(msg("branch start"))
		case op < 9 && len(branches) > 1:
			other := branches[1+rng.IntN(len(branches)-1)]
			if other != cur {
				r.Merge(msg("merge"), other)
			}
		default:
			n++
			tag := fmt.Sprintf("t%d", n)
			if rng.IntN(2) == 0 {
				r.Git("tag", tag)
			} else {
				r.Git("tag", "-a", "-m", msg("tag"), tag)
			}
		}
	}
	r.Git("checkout", "-q", "main")
}

func TestRandomHistories(t *testing.T) {
	for seed := range propertySeeds(t) {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			defer func() {
				if t.Failed() {
					t.Logf("replay with GIT_FILTERX_PROPERTY_SEEDS=%d -run 'TestRandomHistories/seed-%d$' (failing seed: %d)", seed+1, seed, seed)
				}
			}()
			rng := rand.New(rand.NewPCG(uint64(seed), 0x5eed)) //nolint:gosec // deterministic fixture generator
			r := testkit.New(t)
			buildRandomHistory(t, r, rng)
			snap := r.Snapshot()

			if res := r.Run("run", "--yes", "--include", "**/*.secret"); res.Err != nil {
				t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
			}
			sel := func(p string) bool { return strings.HasSuffix(p, ".secret") }
			for _, p := range snap.Verify(r, testkit.Expect{Selected: sel}) {
				t.Error(p)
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
