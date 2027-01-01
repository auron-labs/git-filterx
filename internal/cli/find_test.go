package cli_test

import (
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

func TestFindListsUnexpectedAndTemplatePaths(t *testing.T) {
	r := testkit.New(t)
	r.Write("main.go", "package main\n")
	r.Write("README.md", "hi\n")
	r.Write("logo.png", "PNG\n")
	r.Write("config/credentials.json", "{}\n")
	r.Commit("init")
	r.Write("dump.sql.gz", "DUMP\n")
	r.Commit("oops")
	r.Git("reset", "-q", "--hard", "HEAD~1")

	res := r.Run("find")
	if res.Err != nil {
		t.Fatalf("find: %v\n%s", res.Err, res.Stderr)
	}
	for _, want := range []string{
		"logo.png  1 commit, 4 B  [not in find_allow]",
		"config/credentials.json  1 commit, 3 B  [template credentials]",
		"dump.sql.gz  1 commit, 5 B  [not in find_allow]", // reachable only from the reflog
	} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, res.Stdout)
		}
	}
	for _, unwanted := range []string{"main.go", "README.md"} {
		if strings.Contains(res.Stdout, unwanted) {
			t.Errorf("allowed path %s listed:\n%s", unwanted, res.Stdout)
		}
	}
}
