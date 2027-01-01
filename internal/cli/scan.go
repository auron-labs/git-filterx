package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/preflight"
	"github.com/aaronflorey/git-filterx/internal/rewrite"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

func writeScanReport(w io.Writer, sel *selection.Selector, r *rewrite.Report) {
	rules := sel.Rules()
	counts := make([]int, len(rules))
	labels := make([]string, len(r.Paths))
	for i, p := range r.Paths {
		var names []string
		for _, ri := range sel.Matched(p.Path) {
			counts[ri]++
			if n := rules[ri].Name(); !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		labels[i] = strings.Join(names, ", ")
	}

	// Every rule is listed with what it selected, so one that selects
	// nothing (a path never committed, a mistyped glob) is visible.
	_, _ = fmt.Fprintln(w, "Rules:")
	for i, rule := range rules {
		desc := rule.Name()
		if rule.Template != "" {
			desc += " " + rule.Pattern
		}
		_, _ = fmt.Fprintf(w, "  %-9s  %s\n", plural(counts[i], "path"), desc)
	}
	for _, g := range sel.Excludes() {
		_, _ = fmt.Fprintf(w, "  %-9s  exclude %s\n", "", g)
	}
	_, _ = fmt.Fprintln(w)

	if len(r.Paths) == 0 && r.Coauthored == 0 && r.AuthorsReplaced == 0 {
		_, _ = fmt.Fprintln(w, "Nothing matched: no path in the repository's history is selected.")
		return
	}

	if len(r.Paths) > 0 {
		_, _ = fmt.Fprintf(w, "Selected paths (%d):\n", len(r.Paths))
		for i, p := range r.Paths {
			_, _ = fmt.Fprintf(w, "  %s  %s, %s  [%s]\n", p.Path, plural(p.Commits, "commit"), formatSize(p.Size), labels[i])
		}
	}
	if r.Coauthored > 0 {
		_, _ = fmt.Fprintf(w, "Co-author trailers would be removed from %s.\n", plural(r.Coauthored, "commit"))
	}
	if r.AuthorsReplaced > 0 {
		_, _ = fmt.Fprintf(w, "Author and committer identities would be replaced in %s.\n", plural(r.AuthorsReplaced, "commit"))
	}

	_, _ = fmt.Fprintf(w, "\nRefs that would change (%d):\n", len(r.Refs))
	for _, line := range refLines(r.Refs) {
		_, _ = fmt.Fprintf(w, "  %s\n", line)
	}

	if len(r.Duplicates) > 0 {
		_, _ = fmt.Fprintln(w, "\nWarnings:")
		for _, d := range r.Duplicates {
			_, _ = fmt.Fprintf(w, "  %s has content that also exists at %s, which is not selected and will keep it\n", d.Path, d.Other)
		}
	}
}

func writeFindReport(w io.Writer, f *selection.Finder, r *rewrite.Report) {
	if len(r.Paths) == 0 {
		_, _ = fmt.Fprintln(w, "Nothing found: every path in history matches find_allow and no template.")
		return
	}
	rules := f.Rules()
	_, _ = fmt.Fprintf(w, "Paths that may be unwanted (%d):\n", len(r.Paths))
	for _, p := range r.Paths {
		var names []string
		for _, ri := range f.Matched(p.Path) {
			if n := rules[ri].Name(); !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if !f.Allowed(p.Path) {
			names = append(names, "not in find_allow")
		}
		_, _ = fmt.Fprintf(w, "  %s  %s, %s  [%s]\n", p.Path, plural(p.Commits, "commit"), formatSize(p.Size), strings.Join(names, ", "))
	}
	_, _ = fmt.Fprintln(w, "\nPreview removing paths with `git filterx scan --template <name>` or `--include <glob>`.")
}

func writePreflightWarnings(w io.Writer, conds []preflight.Condition) {
	if len(conds) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "\nWarnings: `run` would refuse in this repository:")
	for _, c := range conds {
		_, _ = fmt.Fprintf(w, "  %s\n", c)
	}
}

// refLines names branches, tags and remote-tracking refs individually and
// collapses each other namespace holding several refs (tools such as editors
// keep hundreds of checkpoint refs) into one counted line. refs must be sorted.
func refLines(refs []string) []string {
	var lines []string
	for i := 0; i < len(refs); {
		ns := refNamespace(refs[i])
		j := i + 1
		for ns != "" && j < len(refs) && refNamespace(refs[j]) == ns {
			j++
		}
		if j-i == 1 {
			lines = append(lines, refs[i])
		} else {
			lines = append(lines, fmt.Sprintf("%s/* (%d refs)", ns, j-i))
		}
		i = j
	}
	return lines
}

// refNamespace returns the first two components of a ref outside branches,
// tags and remote-tracking refs, or "" for those and for two-component refs.
func refNamespace(ref string) string {
	for _, p := range []string{"refs/heads/", "refs/tags/", "refs/remotes/"} {
		if strings.HasPrefix(ref, p) {
			return ""
		}
	}
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) < 3 {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	f, suffix := float64(n), "KMGTPE"
	i := -1
	for f >= unit && i < len(suffix)-1 {
		f /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", f, suffix[i])
}

func writeFinalReport(w io.Writer, paths, coauthored, authorsReplaced int, res *rewrite.Result, backupPath string) {
	if paths > 0 || (coauthored == 0 && authorsReplaced == 0) {
		_, _ = fmt.Fprintf(w, "\nRemoved %s from history: ", plural(paths, "path"))
	} else {
		_, _ = fmt.Fprint(w, "\nHistory rewritten: ")
	}
	_, _ = fmt.Fprintf(w, "%s rewritten, %s dropped, %s updated.\n",
		plural(res.Recreated, "commit"), plural(res.Pruned, "commit"), plural(len(res.Updated), "ref"))
	if coauthored > 0 {
		_, _ = fmt.Fprintf(w, "Co-author trailers removed from %s.\n", plural(coauthored, "commit"))
	}
	if authorsReplaced > 0 {
		_, _ = fmt.Fprintf(w, "Author and committer identities replaced in %s.\n", plural(authorsReplaced, "commit"))
	}
	if len(res.Deleted) > 0 {
		_, _ = fmt.Fprintf(w, "\nRefs deleted because no history was left (%d):\n", len(res.Deleted))
		for _, line := range refLines(res.Deleted) {
			_, _ = fmt.Fprintf(w, "  %s\n", line)
		}
	}
	_, _ = fmt.Fprintf(w, "\nBackup: %s\n", backupPath)
	_, _ = fmt.Fprintln(w, "It contains the removed files, including any secrets, until you delete it.")
	_, _ = fmt.Fprintln(w, "\nNext steps:")
	_, _ = fmt.Fprintln(w, "  1. Re-add the remote if this repository had one (git remote add origin <url>).")
	_, _ = fmt.Fprintln(w, "  2. Force-push every branch and tag. A normal push is rejected because history changed.")
	_, _ = fmt.Fprintln(w, "  3. Re-clone every other copy of this repository.")
	_, _ = fmt.Fprintln(w, "  4. Rotate any credentials that were leaked; they must be treated as compromised.")
	_, _ = fmt.Fprintln(w, "  5. Delete the backup once you no longer need it.")
	_, _ = fmt.Fprintln(w, "\nFetching or pulling from any remote that still holds the old history brings the removed files back.")
}
