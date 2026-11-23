package rewrite

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
)

func selectedPath(p string) bool {
	return strings.HasSuffix(p, ".secret") || strings.HasPrefix(p, "secret/")
}

// generatedStream is a valid export stream plus the change lines that must
// appear in the filtered output. Commits untouched by the selection, directly
// or through an ancestor, are not re-emitted, so only the unselected changes of
// affected commits are expected.
type generatedStream struct {
	data     []byte
	unselect map[string]int
}

type genPath struct {
	line     string // path as written in a change command
	selected bool
}

var genPaths = []genPath{
	{"a.txt", false},
	{"dir/b.go", false},
	{"with space.txt", false},
	{`"q\ttab.txt"`, false},
	{"secret.txt", false},
	{"docs/secret/readme", false},
	{"x.secret", true},
	{"secret/k", true},
	{"secret/deep/y.txt", true},
	{"dir/token.secret", true},
}

func genOID(r *rand.Rand) string {
	return fmt.Sprintf("%016x%016x%08x", r.Uint64(), r.Uint64(), r.Uint32())
}

func genStream(seed uint64) generatedStream {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)) //nolint:gosec // deterministic fixture generator
	var b bytes.Buffer
	g := generatedStream{unselect: map[string]int{}}
	b.WriteString("feature done\n")

	// changes writes a commit's change lines and returns whether any is
	// selected, recording the unselected ones in own.
	changes := func(root bool, own map[string]int) (hasSelected bool) {
		var lines []string
		n := r.IntN(5)
		if root {
			lines = append(lines, genPaths[r.IntN(6)].line) // always keep something
		}
		for range n {
			lines = append(lines, genPaths[r.IntN(len(genPaths))].line)
		}
		for _, p := range lines {
			var sel bool
			for _, gp := range genPaths {
				if gp.line == p {
					sel = gp.selected
				}
			}
			var l string
			if r.IntN(4) == 0 {
				l = "D " + p
			} else {
				l = fmt.Sprintf("M %s %s %s", []string{"100644", "100755", "120000"}[r.IntN(3)], genOID(r), p)
			}
			b.WriteString(l + "\n")
			if sel {
				hasSelected = true
			} else {
				own[l]++
			}
		}
		return hasSelected
	}
	affected := map[int]bool{}

	refs := []string{"refs/heads/main", "refs/heads/side", "refs/heads/other"}
	tips := map[string]int{}
	var marks []int
	n := 3 + r.IntN(25)
	for i := 1; i <= n; i++ {
		ref := refs[r.IntN(len(refs))]
		fmt.Fprintf(&b, "commit %s\nmark :%d\noriginal-oid %s\n", ref, i, genOID(r))
		fmt.Fprintf(&b, "author A <a@x> %d +0000\ncommitter C <c@x> %d +0000\n", i, i)
		msg := fmt.Sprintf("commit %d\nM 100644 %s secret/in-message\n", i, genOID(r))
		fmt.Fprintf(&b, "data %d\n%s\n", len(msg), msg)
		var parents []int
		root := false
		switch tip, ok := tips[ref]; {
		case ok:
			if r.IntN(2) == 0 {
				fmt.Fprintf(&b, "from :%d\n", tip)
				parents = append(parents, tip)
			} else {
				parents = append(parents, tip)
			}
		case len(marks) > 0 && r.IntN(4) != 0:
			from := marks[r.IntN(len(marks))]
			fmt.Fprintf(&b, "from :%d\n", from)
			parents = append(parents, from)
		default:
			root = true
		}
		if len(parents) > 0 && len(marks) > 1 && r.IntN(4) == 0 {
			m := marks[r.IntN(len(marks))]
			fmt.Fprintf(&b, "merge :%d\n", m)
			parents = append(parents, m)
		}
		own := map[string]int{}
		aff := changes(root, own)
		for _, p := range parents {
			aff = aff || affected[p]
		}
		affected[i] = aff
		if aff {
			for l, c := range own {
				g.unselect[l] += c
			}
		}
		b.WriteString("\n")
		tips[ref] = i
		marks = append(marks, i)
		if r.IntN(6) == 0 {
			msg := "release\n"
			fmt.Fprintf(&b, "tag v%d\nfrom :%d\noriginal-oid %s\ntagger T <t@x> %d +0000\ndata %d\n%s\n", i, i, genOID(r), i, len(msg), msg)
		}
		if r.IntN(8) == 0 {
			fmt.Fprintf(&b, "reset refs/tags/light%d\nfrom :%d\n\n", i, i)
		}
	}
	b.WriteString("done\n")
	g.data = b.Bytes()
	return g
}

// outputChanges parses a filter's output and returns its change lines.
func outputChanges(t testing.TB, out []byte) []Change {
	t.Helper()
	p := NewParser(bytes.NewReader(out))
	var all []Change
	for {
		ev, err := p.Next()
		if errors.Is(err, io.EOF) {
			return all
		}
		if err != nil {
			t.Fatalf("filter output does not parse: %v\n%s", err, out)
		}
		if c, ok := ev.(*Commit); ok {
			all = append(all, c.Changes...)
		}
	}
}

func TestStreamFilterGeneratedStreams(t *testing.T) {
	for seed := range uint64(200) {
		g := genStream(seed)
		var out bytes.Buffer
		if err := Filter(bytes.NewReader(g.data), &out, selectedPath); err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, g.data)
		}
		got := map[string]int{}
		for _, c := range outputChanges(t, out.Bytes()) {
			if selectedPath(c.Path) {
				t.Errorf("seed %d: selected path %q survived", seed, c.Path)
			}
			got[c.Line]++
		}
		for l, n := range g.unselect {
			if got[l] != n {
				t.Errorf("seed %d: change %q appears %d times, want %d", seed, l, got[l], n)
			}
		}
		for l := range got {
			if _, ok := g.unselect[l]; !ok {
				t.Errorf("seed %d: unexpected change %q in output", seed, l)
			}
		}
	}
}

func TestStreamFilterKeepsMessageText(t *testing.T) {
	// Change-like lines inside a message are message text, not changes.
	g := genStream(1)
	var out bytes.Buffer
	if err := Filter(bytes.NewReader(g.data), &out, selectedPath); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("secret/in-message")) {
		t.Error("commit message text was altered")
	}
}

func TestStreamFilterNoOutputOnFailure(t *testing.T) {
	valid := string(genStream(3).data)
	cases := map[string]string{
		"truncated":   valid[:len(valid)/2],
		"no done":     strings.TrimSuffix(valid, "done\n"),
		"rename":      head + "R a b\n\ndone\n",
		"unknown":     valid[:len(valid)-len("done\n")] + "bogus\ndone\n",
		"empty":       "",
		"binary junk": "\x00\xff\xfe commit \n",
		"huge count":  "commit refs/heads/main\nmark :1\ndata 1099511627776\n",
		"max count":   "commit refs/heads/main\nmark :1\ndata 9223372036854775807\n",
		"huge tag":    "tag t\nfrom " + strings.Repeat("a", 40) + "\ndata 9223372036854775807\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := Filter(strings.NewReader(in), &out, selectedPath); err == nil {
				t.Fatal("expected an error")
			}
			if out.Len() != 0 {
				t.Errorf("wrote %d bytes for a failed stream", out.Len())
			}
		})
	}
}

func FuzzStreamFilter(f *testing.F) {
	for seed := range uint64(8) {
		f.Add(genStream(seed).data)
	}
	f.Add([]byte(head + "M 100644 abc a\n\ndone\n"))
	f.Add([]byte("commit refs/heads/main\nmark :1\ndata 50\nshort"))
	f.Add([]byte(head + "R a b\n\ndone\n"))
	f.Add([]byte("commit refs/heads/main\nmark :1\ndata 9223372036854775807\n"))
	f.Add([]byte("commit refs/heads/main\nmark :1\ndata 1099511627776\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		var out bytes.Buffer
		err := Filter(bytes.NewReader(data), &out, selectedPath)
		if err != nil {
			if out.Len() != 0 {
				t.Fatalf("output for a failed stream: %q", out.Bytes())
			}
			return
		}
		for _, c := range outputChanges(t, out.Bytes()) {
			if selectedPath(c.Path) {
				t.Fatalf("selected path %q survived", c.Path)
			}
		}
	})
}
