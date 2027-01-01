package rewrite

import (
	"context"
	"fmt"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
)

// Range returns the export arguments that leave out history older than since
// (a commit, or a date git understands) and, when local is set, history any
// remote-tracking ref reaches. Boundaries are resolved to fixed commit ids and
// timestamps so the rewritten history can later be checked against the same
// range. No arguments means the whole history.
func Range(ctx context.Context, g *git.Git, since string, local bool) ([]string, error) {
	var args []string
	if since != "" {
		if out, err := g.Run(ctx, "rev-parse", "--verify", "-q", since+"^{commit}"); err == nil {
			args = append(args, "^"+strings.TrimSpace(string(out)))
		} else {
			// Prints --max-age=<unix time>; git reads any unparseable date as now.
			out, err := g.Run(ctx, "rev-parse", "--since="+since)
			if err != nil {
				return nil, fmt.Errorf("reading --since %q: %w", since, err)
			}
			args = append(args, strings.TrimSpace(string(out)))
		}
	}
	if local {
		out, err := g.Run(ctx, "for-each-ref", "--format=%(objectname)", "refs/remotes/")
		if err != nil {
			return nil, fmt.Errorf("listing remote-tracking refs: %w", err)
		}
		for _, oid := range strings.Fields(string(out)) {
			args = append(args, "^"+oid)
		}
	}
	return args, nil
}
