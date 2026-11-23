// Package selection decides which repository paths are removed.
package selection

import (
	"fmt"
	"regexp"

	"github.com/bmatcuk/doublestar/v4"
)

// Rule is one selecting pattern: a regex from the named template, or an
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

// Selector implements: (any rule matches) AND NOT any exclude glob matches.
type Selector struct {
	rules    []Rule
	regexes  []*regexp.Regexp // parallel to rules; nil for an include glob
	excludes []string
}

// New validates and compiles template regexes, include globs and exclude
// globs. Errors name the offending entry.
func New(templates []Rule, includes, excludes []string) (*Selector, error) {
	s := &Selector{excludes: excludes}
	for _, r := range templates {
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid regex %q: %w", r.Pattern, err)
		}
		s.rules = append(s.rules, r)
		s.regexes = append(s.regexes, re)
	}
	for _, g := range includes {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("invalid include glob %q", g)
		}
		s.rules = append(s.rules, Rule{Pattern: g})
		s.regexes = append(s.regexes, nil)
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
	return len(s.rules) > 0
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
	if re := s.regexes[i]; re != nil {
		return re.MatchString(path)
	}
	ok, _ := doublestar.Match(s.rules[i].Pattern, path)
	return ok
}
