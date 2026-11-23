// Package selection decides which repository paths are removed.
package selection

import (
	"fmt"
	"regexp"

	"github.com/bmatcuk/doublestar/v4"
)

// Selector implements: (any regex matches OR any include glob matches) AND NOT any exclude glob matches.
type Selector struct {
	regexes  []*regexp.Regexp
	includes []string
	excludes []string
}

// New validates and compiles the inputs. Errors name the offending entry.
func New(regexes, includes, excludes []string) (*Selector, error) {
	s := &Selector{includes: includes, excludes: excludes}
	for _, expr := range regexes {
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid regex %q: %w", expr, err)
		}
		s.regexes = append(s.regexes, re)
	}
	for _, g := range includes {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("invalid include glob %q", g)
		}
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
	return len(s.regexes)+len(s.includes) > 0
}

// Match reports whether the repository-relative, forward-slash path is selected.
func (s *Selector) Match(path string) bool {
	for _, g := range s.excludes {
		if ok, _ := doublestar.Match(g, path); ok {
			return false
		}
	}
	for _, re := range s.regexes {
		if re.MatchString(path) {
			return true
		}
	}
	for _, g := range s.includes {
		if ok, _ := doublestar.Match(g, path); ok {
			return true
		}
	}
	return false
}
