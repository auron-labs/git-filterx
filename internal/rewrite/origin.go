package rewrite

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
)

const originPrefix = "refs/remotes/origin/"

// Origin is the configuration of the origin remote as it was before migration.
type Origin struct {
	URLs     []string
	PushURLs []string
}

// MigrateOrigin turns origin's remote-tracking branches into local branches
// (an existing local branch of the same name wins), deletes the tracking refs
// and removes the remote. It returns nil when there is no origin. Other
// remotes are left alone, so the rewrite updates their tracking refs in place.
func MigrateOrigin(ctx context.Context, g *git.Git) (*Origin, error) {
	urls, err := configValues(ctx, g, "remote.origin.url")
	if err != nil {
		return nil, err
	}
	if len(urls) == 0 {
		return nil, nil //nolint:nilnil // no origin remote means nothing to migrate
	}
	pushURLs, err := configValues(ctx, g, "remote.origin.pushurl")
	if err != nil {
		return nil, err
	}

	locals := map[string]bool{}
	out, err := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, fmt.Errorf("listing branches: %w", err)
	}
	for _, ref := range strings.Fields(string(out)) {
		locals[ref] = true
	}

	out, err = g.Run(ctx, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", originPrefix)
	if err != nil {
		return nil, fmt.Errorf("listing origin refs: %w", err)
	}
	var cmds strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 { // empty, or a symref such as origin/HEAD
			continue
		}
		local := "refs/heads/" + strings.TrimPrefix(f[0], originPrefix)
		if !locals[local] {
			fmt.Fprintf(&cmds, "create %s %s\n", local, f[1])
		}
	}
	if cmds.Len() > 0 {
		if _, err := g.RunInput(ctx, strings.NewReader(cmds.String()), "update-ref", "--stdin"); err != nil {
			return nil, fmt.Errorf("creating branches from origin: %w", err)
		}
	}
	if _, err := g.Run(ctx, "remote", "remove", "origin"); err != nil {
		return nil, fmt.Errorf("removing origin: %w", err)
	}
	return &Origin{URLs: urls, PushURLs: pushURLs}, nil
}

// RestoreOrigin adds origin back with its recorded URLs. It does not fetch.
func RestoreOrigin(ctx context.Context, g *git.Git, o *Origin) error {
	if o == nil {
		return nil
	}
	if _, err := g.Run(ctx, "remote", "add", "origin", o.URLs[0]); err != nil {
		return fmt.Errorf("restoring origin: %w", err)
	}
	for _, u := range o.URLs[1:] {
		if _, err := g.Run(ctx, "config", "--add", "remote.origin.url", u); err != nil {
			return fmt.Errorf("restoring origin: %w", err)
		}
	}
	for _, u := range o.PushURLs {
		if _, err := g.Run(ctx, "config", "--add", "remote.origin.pushurl", u); err != nil {
			return fmt.Errorf("restoring origin: %w", err)
		}
	}
	return nil
}

func configValues(ctx context.Context, g *git.Git, key string) ([]string, error) {
	out, err := g.Run(ctx, "config", "--get-all", key)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, nil
		}
		var ge *git.Error
		if errors.As(err, &ge) && errors.As(ge.Err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	var vals []string
	for _, l := range strings.Split(string(out), "\n") {
		if l != "" {
			vals = append(vals, l)
		}
	}
	return vals, nil
}
