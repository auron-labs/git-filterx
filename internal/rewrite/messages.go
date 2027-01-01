package rewrite

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
)

// MessageChange is one commit whose message a transform rewrites: the
// original commit id and its old and new subject lines.
type MessageChange struct {
	OID string
	Old string
	New string
}

// messageTransform rewrites one commit message and reports whether it
// changed. Merge commits are never passed to it: their messages usually
// describe the merge itself, but their hashes still change when an ancestor
// is rewritten.
type messageTransform func(msg []byte) ([]byte, bool)

// AnalyzeMessages streams the history in rng and lists, newest first, every
// commit a transform would rewrite. Nothing is changed.
func AnalyzeMessages(ctx context.Context, g *git.Git, transform messageTransform, rng ...string) ([]MessageChange, error) {
	proc, err := g.Start(ctx, append(ExportArgs(g.Version), rng...)...)
	if err != nil {
		return nil, fmt.Errorf("starting export: %w", err)
	}
	changes, err := collectMessageChanges(NewParser(proc.Stdout), transform)
	if err != nil {
		if errors.Is(err, ErrTruncated) {
			if werr := proc.Wait(); werr != nil {
				return nil, fmt.Errorf("export failed: %w", werr)
			}
		}
		proc.Abort()
		return nil, err
	}
	if err := proc.Wait(); err != nil {
		return nil, fmt.Errorf("export failed: %w", err)
	}
	return changes, nil
}

func collectMessageChanges(p *Parser, transform messageTransform) ([]MessageChange, error) {
	var changes []MessageChange
	tips := map[string]string{} // ref -> mark of its tip commit
	for {
		ev, err := p.Next()
		if err != nil {
			return nil, err
		}
		switch e := ev.(type) {
		case Done:
			// Stream order is parents before children; report newest first.
			for i, j := 0, len(changes)-1; i < j; i, j = i+1, j-1 {
				changes[i], changes[j] = changes[j], changes[i]
			}
			return changes, nil
		case *Commit:
			parents := len(e.Merges)
			if e.From != "" {
				parents++
			} else if _, ok := tips[e.Ref]; ok {
				parents++
			}
			tips[e.Ref] = e.Mark
			if parents > 1 {
				continue
			}
			newMsg, changed := transform(e.Message)
			if !changed {
				continue
			}
			changes = append(changes, MessageChange{
				OID: e.OID,
				Old: subjectLine(e.Message),
				New: subjectLine(newMsg),
			})
		case *Reset:
			if e.From == "" {
				delete(tips, e.Ref)
			} else {
				tips[e.Ref] = e.From
			}
		case *Tag:
			// A tag does not continue its ref's commit chain here; the tags
			// a commit ref later grows are separate commit events.
		}
	}
}

func subjectLine(msg []byte) string {
	line, _, _ := strings.Cut(string(msg), "\n")
	return strings.TrimSpace(line)
}

// Messages streams the history in rng through fast-import, replacing
// each message a transform rewrites and recreating every descendant of a
// rewritten commit. Trees, authorship and order are otherwise preserved, and
// refs move only once the whole import has succeeded.
func Messages(ctx context.Context, g *git.Git, transform messageTransform, rng []string) (*Result, error) {
	w := &rewriter{
		match: func(string) bool { return false },
		msg:   transform,
		g:     g,
		tips:  map[string]string{}, nodes: map[string]*node{}, byOID: map[string]*node{},
		tags: map[string]*tagOutcome{},
	}
	return w.rewrite(ctx, rng)
}

// VerifyMessages proves a finished message rewrite: no commit in rng is one
// a transform would still rewrite, and git's integrity check passes.
func VerifyMessages(ctx context.Context, g *git.Git, transform messageTransform, rng []string) error {
	changes, err := AnalyzeMessages(ctx, g, transform, rng...)
	if err != nil {
		return fmt.Errorf("analysing the rewritten history: %w", err)
	}
	if len(changes) > 0 {
		return fmt.Errorf("%d commits still would be rewritten", len(changes))
	}
	if _, err := g.Run(ctx, "fsck", "--strict", "--full"); err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	return nil
}
