// Package rewrite holds the engine that reads and rewrites git fast-export
// streams. The stream parser supports exactly the constructs produced by the
// export options in ExportArgs and fails closed on anything else.
package rewrite

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Event is one command in a fast-export stream: *Commit, *Reset, *Tag or Done.
type Event any

// Change is a file modification or deletion within a commit.
type Change struct {
	Op   byte // 'M' or 'D'
	Mode string
	Blob string // object id; empty for deletions
	Path string
	Line string // the command exactly as exported, for re-emitting the path
}

// Commit is a fast-export commit command. Identities are only kept, verbatim,
// when the parser has KeepRaw set.
type Commit struct {
	Ref     string
	Mark    string
	OID     string // original-oid, when exported
	From    string // empty when the commit continues the ref's previous tip
	Merges  []string
	Changes []Change
	// Header is the author, committer and encoding lines, exactly as exported.
	Header []byte
	// Message is the commit message, exactly as exported.
	Message []byte
}

// Reset points a ref at From, or clears it when From is empty.
type Reset struct {
	Ref  string
	From string
}

// Tag is an annotated tag command.
type Tag struct {
	Name string
	Mark string
	OID  string // original-oid, when exported
	From string
	// Header is the tagger line and counted message block, exactly as exported.
	Header []byte
}

// Done marks the end of a complete stream.
type Done struct{}

// ErrTruncated means the stream ended before the done marker.
var ErrTruncated = errors.New("export stream ended before the done marker")

// Parser reads a fast-export stream.
type Parser struct {
	// KeepRaw makes the parser retain the verbatim identity and message bytes
	// of commits and tags in Header; analysis leaves it off.
	KeepRaw bool

	r       *bufio.Reader
	pending string
	hasPend bool
	done    bool
}

// NewParser returns a parser reading from r.
func NewParser(r io.Reader) *Parser {
	return &Parser{r: bufio.NewReaderSize(r, 64<<10)}
}

func (p *Parser) readLine() (string, error) {
	if p.hasPend {
		p.hasPend = false
		return p.pending, nil
	}
	s, err := p.r.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && s == "" {
			return "", io.EOF
		}
		if errors.Is(err, io.EOF) {
			return "", ErrTruncated
		}
		return "", fmt.Errorf("reading export stream: %w", err)
	}
	return s[:len(s)-1], nil
}

func (p *Parser) unread(line string) {
	p.pending, p.hasPend = line, true
}

// requireLine reads a line inside a construct, where end of input is truncation.
func (p *Parser) requireLine() (string, error) {
	line, err := p.readLine()
	if errors.Is(err, io.EOF) {
		return "", ErrTruncated
	}
	return line, err
}

// Next returns the next event. After Done it returns io.EOF.
func (p *Parser) Next() (Event, error) {
	if p.done {
		return nil, io.EOF
	}
	for {
		line, err := p.readLine()
		if errors.Is(err, io.EOF) {
			return nil, ErrTruncated
		}
		if err != nil {
			return nil, err
		}
		switch {
		case line == "":
			continue
		case line == "feature done":
			continue
		case line == "done":
			p.done = true
			return Done{}, nil
		case strings.HasPrefix(line, "commit "):
			return p.commit(strings.TrimPrefix(line, "commit "))
		case strings.HasPrefix(line, "reset "):
			return p.reset(strings.TrimPrefix(line, "reset "))
		case strings.HasPrefix(line, "tag "):
			return p.tag(strings.TrimPrefix(line, "tag "))
		default:
			return nil, unsupported(line)
		}
	}
}

func unsupported(line string) error {
	if len(line) > 80 {
		line = line[:80] + "..."
	}
	return fmt.Errorf("unsupported construct in export stream: %q", line)
}

func (p *Parser) commit(ref string) (Event, error) {
	c := &Commit{Ref: ref}
header:
	for {
		line, err := p.requireLine()
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(line, "mark "):
			c.Mark = strings.TrimPrefix(line, "mark ")
		case strings.HasPrefix(line, "original-oid "):
			c.OID = strings.TrimPrefix(line, "original-oid ")
		case strings.HasPrefix(line, "author "),
			strings.HasPrefix(line, "committer "),
			strings.HasPrefix(line, "encoding "):
			if p.KeepRaw {
				c.Header = append(append(c.Header, line...), '\n')
			}
		case strings.HasPrefix(line, "data "):
			msg, err := p.readData(line, true)
			if err != nil {
				return nil, err
			}
			c.Message = msg
			break header
		default:
			return nil, unsupported(line)
		}
	}
	if c.Mark == "" {
		return nil, errors.New("unsupported construct in export stream: commit without a mark")
	}

	for {
		line, err := p.readLine()
		if errors.Is(err, io.EOF) {
			return c, nil
		}
		if err != nil {
			return nil, err
		}
		switch {
		case line == "":
			return c, nil
		case strings.HasPrefix(line, "from "):
			c.From = strings.TrimPrefix(line, "from ")
		case strings.HasPrefix(line, "merge "):
			c.Merges = append(c.Merges, strings.TrimPrefix(line, "merge "))
		case strings.HasPrefix(line, "M "):
			ch, err := parseModify(strings.TrimPrefix(line, "M "))
			if err != nil {
				return nil, err
			}
			ch.Line = line
			c.Changes = append(c.Changes, ch)
		case strings.HasPrefix(line, "D "):
			path, err := parsePath(strings.TrimPrefix(line, "D "))
			if err != nil {
				return nil, err
			}
			c.Changes = append(c.Changes, Change{Op: 'D', Path: path, Line: line})
		case strings.HasPrefix(line, "R "), strings.HasPrefix(line, "C "),
			strings.HasPrefix(line, "N "), line == "deleteall":
			return nil, unsupported(line)
		default:
			p.unread(line)
			return c, nil
		}
	}
}

func (p *Parser) reset(ref string) (Event, error) {
	r := &Reset{Ref: ref}
	line, err := p.readLine()
	if errors.Is(err, io.EOF) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(line, "from ") {
		r.From = strings.TrimPrefix(line, "from ")
	} else {
		p.unread(line)
	}
	return r, nil
}

func (p *Parser) tag(name string) (Event, error) {
	t := &Tag{Name: name}
	for {
		line, err := p.requireLine()
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(line, "from "):
			t.From = strings.TrimPrefix(line, "from ")
		case strings.HasPrefix(line, "mark "):
			t.Mark = strings.TrimPrefix(line, "mark ")
		case strings.HasPrefix(line, "original-oid "):
			t.OID = strings.TrimPrefix(line, "original-oid ")
		case strings.HasPrefix(line, "tagger "):
			if p.KeepRaw {
				t.Header = append(append(t.Header, line...), '\n')
			}
		case strings.HasPrefix(line, "data "):
			msg, err := p.readData(line, p.KeepRaw)
			if err != nil {
				return nil, err
			}
			if p.KeepRaw {
				t.Header = append(t.Header, dataBlock(msg)...)
			}
			if t.From == "" {
				return nil, errors.New("unsupported construct in export stream: tag without a from")
			}
			return t, nil
		default:
			return nil, unsupported(line)
		}
	}
}

// dataBlock frames a payload as a counted "data <n>" block ending in one LF.
func dataBlock(payload []byte) []byte {
	return append(append(fmt.Appendf(nil, "data %d\n", len(payload)), payload...), '\n')
}

// readData consumes a counted "data <n>" block and its optional trailing LF.
// With keep it returns the payload.
func (p *Parser) readData(line string, keep bool) ([]byte, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(line, "data "), 10, 64)
	if err != nil || n < 0 {
		return nil, unsupported(line)
	}
	var payload []byte
	if keep {
		// Grow with the bytes actually read: n is untrusted and may vastly
		// exceed the input.
		var buf bytes.Buffer
		if got, err := io.CopyN(&buf, p.r, n); err != nil {
			if errors.Is(err, io.EOF) && got < n {
				return nil, ErrTruncated
			}
			return nil, fmt.Errorf("reading export stream: %w", err)
		}
		payload = buf.Bytes()
	} else if got, err := io.CopyN(io.Discard, p.r, n); err != nil {
		if errors.Is(err, io.EOF) && got < n {
			return nil, ErrTruncated
		}
		return nil, fmt.Errorf("reading export stream: %w", err)
	}
	if b, err := p.r.Peek(1); err == nil && b[0] == '\n' {
		_, _ = p.r.Discard(1)
	}
	return payload, nil
}

func parseModify(rest string) (Change, error) {
	f := strings.SplitN(rest, " ", 3)
	if len(f) != 3 {
		return Change{}, unsupported("M " + rest)
	}
	mode, blob := f[0], f[1]
	switch mode {
	case "100644", "100755", "120000", "160000":
	default:
		return Change{}, unsupported("M " + rest)
	}
	if blob == "" || blob == "inline" || strings.HasPrefix(blob, ":") {
		return Change{}, unsupported("M " + rest)
	}
	path, err := parsePath(f[2])
	if err != nil {
		return Change{}, err
	}
	return Change{Op: 'M', Mode: mode, Blob: blob, Path: path}, nil
}

// parsePath decodes a path that is either raw or C-style quoted.
func parsePath(s string) (string, error) {
	if s == "" {
		return "", unsupported("empty path")
	}
	if s[0] != '"' {
		return s, nil
	}
	if len(s) < 2 || s[len(s)-1] != '"' {
		return "", unsupported(s)
	}
	body := s[1 : len(s)-1]
	var out []byte
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(body) {
			return "", unsupported(s)
		}
		switch e := body[i]; e {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, e)
		case '0', '1', '2', '3':
			if i+2 >= len(body) {
				return "", unsupported(s)
			}
			v, err := strconv.ParseUint(body[i:i+3], 8, 8)
			if err != nil {
				return "", unsupported(s)
			}
			out = append(out, byte(v))
			i += 2
		default:
			return "", unsupported(s)
		}
	}
	return string(out), nil
}
