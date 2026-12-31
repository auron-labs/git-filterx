// Package conventional decides whether a commit message is a conventional
// commit and, when it is not, rewrites its subject line into one. Only the
// subject changes; the body and footers are preserved exactly.
package conventional

import (
	"cmp"
	"regexp"
	"strings"
	"unicode"

	cc "github.com/leodido/go-conventionalcommits"
	"github.com/leodido/go-conventionalcommits/parser"
)

// machine parses messages with the conventional type set. It is only used
// from the single-threaded export streams.
var machine = parser.NewMachine(cc.WithTypes(cc.TypesConventional))

// IsConventional reports whether msg parses as a conventional commit.
func IsConventional(msg []byte) bool {
	_, err := machine.Parse(msg)
	return err == nil
}

// Subject returns the first line of msg, trimmed of surrounding whitespace.
func Subject(msg []byte) string {
	line, _, _ := strings.Cut(string(msg), "\n")
	return strings.TrimSpace(line)
}

var (
	// typePrefix matches a near-conventional subject whose type is known, or
	// is an alias of a known one, but which the parser rejects, such as
	// "feat:add x", "feat (core): add x" or "Bugfix: x".
	typePrefix = regexp.MustCompile(`^(?i)(build|ci|chore|docs?|documentation|feat|features?|fix|bugfix|hotfix|perf|refactor|revert|style|tests?)[ \t]*(?:\(([^)]*)\))?(!)?[ \t]*:[ \t]*(.+)$`)
	// wordPrefix matches a prefix of one to three words such as "Docker: add
	// x" or "Language packs: add x". Whitespace after the colon is required so
	// a scheme such as "https://…" is not mistaken for a scope, and "#" is not
	// a word character so that issue references stay in the description.
	wordPrefix = regexp.MustCompile(`^([A-Za-z][\w./,&+'-]*(?:[ \t]+[\w./,&+'-]+){0,2})(!)?[ \t]*:[ \t]+(.+)$`)
	// leadingVerb matches text that opens with a verb. "Fix tvOS build: x" is a
	// sentence with a colon in it, not a change scoped to "fix-tvos-build".
	leadingVerb = regexp.MustCompile(`^(?i)(?:(?:add|allow|bump|fix|implement|refactor|revert)(?:e?s|ed|ing)?|(?:chang|creat|improv|mov|remov|renam|replac|updat|upgrad)(?:es?|ed|ing)|(?:make|use)s?)(?:[ \t]|$)`)
)

// typeAliases maps the spellings typePrefix accepts to the type they mean.
var typeAliases = map[string]string{
	"doc": "docs", "documentation": "docs",
	"feature": "feat", "features": "feat",
	"bugfix": "fix", "hotfix": "fix",
	"tests": "test",
}

// Rewrite returns msg with a conventional subject line when msg is not
// already conventional and a subject can be derived from it. The second
// result reports whether msg changed.
func Rewrite(msg []byte) ([]byte, bool) {
	subject, rest, found := strings.Cut(string(msg), "\n")
	if found {
		rest = "\n" + rest
	}
	subject = strings.TrimSpace(subject)
	if subject == "" || IsConventional(msg) {
		return msg, false
	}
	typ, scope, desc, bang := parseSubject(subject)
	if desc = cleanDescription(desc); desc == "" {
		return msg, false
	}
	var b strings.Builder
	b.WriteString(typ)
	if scope != "" {
		b.WriteString("(" + scope + ")")
	}
	if bang {
		b.WriteByte('!')
	}
	b.WriteString(": " + desc)
	if b.String() == subject {
		return msg, false
	}
	// rest keeps its leading newline and the body exactly as it was.
	return []byte(b.String() + rest), true
}

// parseSubject splits a non-conventional subject into a type, an optional
// scope and a description. A known type prefix wins; a prefix of up to three
// words becomes the scope unless it opens with a verb; otherwise the type is
// inferred from the whole subject.
func parseSubject(subject string) (typ, scope, desc string, bang bool) {
	if m := typePrefix.FindStringSubmatch(subject); m != nil {
		typ = strings.ToLower(m[1])
		return cmp.Or(typeAliases[typ], typ), sanitizeScope(m[2]), m[4], m[3] == "!"
	}
	if m := wordPrefix.FindStringSubmatch(subject); m != nil {
		prefix, desc, bang := m[1], m[3], m[2] == "!"
		if !leadingVerb.MatchString(prefix) {
			scope = sanitizeScope(prefix)
			if strings.HasPrefix(scope, "readme") {
				return "docs", scope, desc, bang
			}
			// The prefix only decides the type when the description does not.
			return inferType(desc + " " + prefix), scope, desc, bang
		}
		switch {
		case strings.ContainsAny(prefix, " \t"):
			desc = subject
		case !leadingVerb.MatchString(desc):
			desc = prefix + " " + desc // "Add: dark mode" reads "add dark mode"
		}
		return inferType(desc), "", desc, bang
	}
	if strings.HasSuffix(subject, ":") && !strings.Contains(subject, " ") {
		return "", "", "", false // a lone "word:" has no description to keep
	}
	return inferType(subject), "", subject, false
}

// keywords maps a description word to the type it suggests. Matching is on
// whole words, so "prefix" does not suggest "fix". The first mapped word in
// the description decides the type.
var keywords = map[string]string{
	"fix": "fix", "fixes": "fix", "fixed": "fix", "fixing": "fix",
	"add": "feat", "adds": "feat", "added": "feat", "adding": "feat",
	"create": "feat", "creates": "feat", "created": "feat", "creating": "feat",
	"remove": "feat", "removes": "feat", "removed": "feat", "removing": "feat",
	"change": "feat", "changes": "feat", "changed": "feat", "changing": "feat",
	"replace": "feat", "replaces": "feat", "replaced": "feat", "replacing": "feat",
	"new":       "feat",
	"implement": "feat", "implements": "feat", "implemented": "feat", "implementing": "feat",
	"improve": "feat", "improves": "feat", "improved": "feat", "improving": "feat",
	"allow": "feat", "allows": "feat",
	"enable": "feat", "enables": "feat",
	"support": "feat", "supports": "feat",
	"refactor": "refactor", "refactors": "refactor", "refactored": "refactor", "refactoring": "refactor",
	"rename": "refactor", "renames": "refactor", "renamed": "refactor", "renaming": "refactor",
	"simplify": "refactor", "simplifies": "refactor", "simplified": "refactor", "simplifying": "refactor",
	"revert": "revert", "reverts": "revert", "reverted": "revert", "reverting": "revert",
	"ci":  "ci",
	"doc": "docs", "docs": "docs", "documentation": "docs", "readme": "docs",
	"test": "test", "tests": "test", "testing": "test",
	"feat": "feat", "chore": "chore", "perf": "perf", "style": "style",
}

// inferType returns the type suggested by the earliest keyword in desc, or
// "chore" when no word suggests one.
func inferType(desc string) string {
	tokens := strings.FieldsFunc(strings.ToLower(desc), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, tok := range tokens {
		if tok == "github" && i+1 < len(tokens) && tokens[i+1] == "actions" {
			return "ci"
		}
		if typ, ok := keywords[tok]; ok {
			return typ
		}
	}
	return "chore"
}

// cleanDescription trims desc, drops one trailing full stop and lowercases
// an initial capital that starts an ordinary word ("Add x" becomes "add x",
// while an acronym such as "API" is kept).
func cleanDescription(desc string) string {
	desc = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(desc), "."))
	r := []rune(desc)
	if len(r) > 0 && unicode.IsUpper(r[0]) && (len(r) == 1 || unicode.IsLower(r[1])) {
		r[0] = unicode.ToLower(r[0])
		desc = string(r)
	}
	return desc
}

// sanitizeScope turns text into a scope slug: lowercased, apostrophes dropped
// and every other run of characters a scope cannot carry replaced by a dash.
func sanitizeScope(scope string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(scope) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' || r == '/':
			if dash {
				b.WriteByte('-')
				dash = false
			}
			b.WriteRune(r)
		case r != '\'':
			dash = true
		}
	}
	return strings.Trim(b.String(), "-._/")
}
