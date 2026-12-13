// Package selection decides which repository paths are removed.
package selection

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// GlobPrefix marks a template entry as a glob; unprefixed entries are regexes.
const GlobPrefix = "glob:"

// Rule is one selecting pattern: an entry of the named template, or an
// include glob when Template is empty.
type Rule struct {
	Template string
	Pattern  string
}

// Name identifies the rule in reports: its template, or the include glob.
func (r Rule) Name() string {
	if r.Template == "" {
		return "include " + r.Pattern
	}
	return "template " + r.Template
}

// coauthorTrailer captures the value of a Co-authored-by line.
var coauthorTrailer = regexp.MustCompile(`(?i)^co-authored-by:[ \t]*(.*)$`)

// AuthorReplacement rewrites one commit identity ("Name <email>"): Find is
// an RE2 regex and Replace its replacement text, in which $1, $name and $$
// expand as in regexp.ReplaceAllString.
type AuthorReplacement struct {
	Find    string `mapstructure:"find"`
	Replace string `mapstructure:"replace"`
}

// authorRule is a compiled AuthorReplacement.
type authorRule struct {
	re      *regexp.Regexp
	replace string
}

// Selector implements: (any rule matches) AND NOT any exclude glob matches.
// It also selects Co-authored-by trailers whose value matches a pattern.
type Selector struct {
	rules     []Rule
	matchers  []matcher // parallel to rules
	excludes  []string
	coauthors []*regexp.Regexp
	authors   []authorRule
}

// matcher is a compiled rule: glob applies when re is nil.
type matcher struct {
	re   *regexp.Regexp
	glob string
}

func compileTemplatePattern(p string) (matcher, error) {
	if glob, ok := strings.CutPrefix(p, GlobPrefix); ok {
		if !doublestar.ValidatePattern(glob) {
			return matcher{}, fmt.Errorf("invalid glob %q", p)
		}
		return matcher{glob: glob}, nil
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return matcher{}, fmt.Errorf("invalid regex %q: %w", p, err)
	}
	return matcher{re: re}, nil
}

// ValidateTemplatePattern reports whether a template entry compiles. Errors
// name the entry.
func ValidateTemplatePattern(p string) error {
	_, err := compileTemplatePattern(p)
	return err
}

// New validates and compiles template entries, include globs, exclude globs,
// co-author regexes and author replacements. Errors name the offending entry.
func New(templates []Rule, includes, excludes, coauthors []string, authors []AuthorReplacement) (*Selector, error) {
	s := &Selector{excludes: excludes}
	for _, expr := range coauthors {
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid co-author regex %q: %w", expr, err)
		}
		s.coauthors = append(s.coauthors, re)
	}
	for _, r := range authors {
		if r.Find == "" {
			return nil, fmt.Errorf("replace_authors entry %q has an empty find", r.Replace)
		}
		re, err := regexp.Compile(r.Find)
		if err != nil {
			return nil, fmt.Errorf("invalid replace_authors regex %q: %w", r.Find, err)
		}
		s.authors = append(s.authors, authorRule{re: re, replace: r.Replace})
	}
	for _, r := range templates {
		m, err := compileTemplatePattern(r.Pattern)
		if err != nil {
			return nil, err
		}
		s.rules = append(s.rules, r)
		s.matchers = append(s.matchers, m)
	}
	for _, g := range includes {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("invalid include glob %q", g)
		}
		s.rules = append(s.rules, Rule{Pattern: g})
		s.matchers = append(s.matchers, matcher{glob: g})
	}
	for _, g := range excludes {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("invalid exclude glob %q", g)
		}
	}
	return s, nil
}

// Active reports whether anything can be selected at all.
func (s *Selector) Active() bool {
	return len(s.rules) > 0 || len(s.coauthors) > 0 || len(s.authors) > 0
}

// HasCoauthors reports whether any co-author regex is configured.
func (s *Selector) HasCoauthors() bool { return len(s.coauthors) > 0 }

// StripCoauthors removes every Co-authored-by line of msg whose value ("Name
// <email>") matches a co-author regex, and reports whether any was removed.
func (s *Selector) StripCoauthors(msg []byte) ([]byte, bool) {
	if len(s.coauthors) == 0 {
		return msg, false
	}
	lines := bytes.Split(msg, []byte("\n"))
	kept := make([][]byte, 0, len(lines))
	for _, l := range lines {
		if m := coauthorTrailer.FindSubmatch(l); m != nil && s.coauthored(m[1]) {
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) == len(lines) {
		return msg, false
	}
	// A trailer block that is now empty leaves its separating blank line behind.
	return append(bytes.TrimRight(bytes.Join(kept, []byte("\n")), "\n"), '\n'), true
}

// ReplaceAuthors applies every author replacement, in order, to the
// "Name <email>" identity on the author and committer lines of a commit
// header, keeping timestamps and any other header lines exactly. It reports
// whether any identity changed. A line whose identity has no <email> part is
// left alone.
func (s *Selector) ReplaceAuthors(header []byte) ([]byte, bool) {
	if len(s.authors) == 0 {
		return header, false
	}
	lines := bytes.Split(header, []byte("\n"))
	changed := false
	for i, l := range lines {
		var prefix string
		switch {
		case bytes.HasPrefix(l, []byte("author ")):
			prefix = "author "
		case bytes.HasPrefix(l, []byte("committer ")):
			prefix = "committer "
		default:
			continue
		}
		rest := string(l[len(prefix):])
		lt := strings.LastIndexByte(rest, '<')
		if lt < 0 {
			continue
		}
		end := strings.IndexByte(rest[lt+1:], '>')
		if end < 0 {
			continue
		}
		identity, suffix := rest[:lt+end+2], rest[lt+end+2:]
		replaced := identity
		for _, r := range s.authors {
			replaced = r.re.ReplaceAllString(replaced, r.replace)
		}
		if replaced != identity {
			lines[i] = []byte(prefix + replaced + suffix)
			changed = true
		}
	}
	if !changed {
		return header, false
	}
	return bytes.Join(lines, []byte("\n")), true
}

func (s *Selector) coauthored(value []byte) bool {
	for _, re := range s.coauthors {
		if re.Match(value) {
			return true
		}
	}
	return false
}

// Rules returns the selecting rules in evaluation order.
func (s *Selector) Rules() []Rule { return s.rules }

// Excludes returns the exclude globs.
func (s *Selector) Excludes() []string { return s.excludes }

// Match reports whether the repository-relative, forward-slash path is selected.
func (s *Selector) Match(path string) bool {
	if s.excluded(path) {
		return false
	}
	for i := range s.rules {
		if s.matches(i, path) {
			return true
		}
	}
	return false
}

// Matched returns the indexes into Rules of every rule selecting path, or nil
// when the path is excluded or matches none.
func (s *Selector) Matched(path string) []int {
	if s.excluded(path) {
		return nil
	}
	var out []int
	for i := range s.rules {
		if s.matches(i, path) {
			out = append(out, i)
		}
	}
	return out
}

func (s *Selector) excluded(path string) bool {
	for _, g := range s.excludes {
		if ok, _ := doublestar.Match(g, path); ok {
			return true
		}
	}
	return false
}

func (s *Selector) matches(i int, path string) bool {
	m := s.matchers[i]
	if m.re != nil {
		return m.re.MatchString(path)
	}
	ok, _ := doublestar.Match(m.glob, path)
	return ok
}

// Finder selects, for review, every path a template entry matches (secrets can
// hide behind ordinary extensions) and every path no allow regex matches.
type Finder struct {
	*Selector
	allow []*regexp.Regexp
}

// NewFinder compiles the template rules and allow regexes.
func NewFinder(templates []Rule, allow []string) (*Finder, error) {
	s, err := New(templates, nil, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	f := &Finder{Selector: s}
	for _, expr := range allow {
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid allow regex %q: %w", expr, err)
		}
		f.allow = append(f.allow, re)
	}
	return f, nil
}

// Match reports whether path is worth reviewing.
func (f *Finder) Match(path string) bool {
	return f.Selector.Match(path) || !f.Allowed(path)
}

// Allowed reports whether an allow regex matches path.
func (f *Finder) Allowed(path string) bool {
	for _, re := range f.allow {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}
