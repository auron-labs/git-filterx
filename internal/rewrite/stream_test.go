package rewrite

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func parseAll(t *testing.T, s string) ([]Event, error) {
	t.Helper()
	p := NewParser(strings.NewReader(s))
	var evs []Event
	for {
		ev, err := p.Next()
		if errors.Is(err, io.EOF) {
			return evs, nil
		}
		if err != nil {
			return evs, err
		}
		evs = append(evs, ev)
	}
}

const head = "feature done\ncommit refs/heads/main\nmark :1\nauthor A <a@x> 1 +0000\ncommitter A <a@x> 1 +0000\ndata 3\nmsg\n"

func TestScanParserQuotedPaths(t *testing.T) {
	stream := head + "M 100644 abc \"dir/a\\tb \\303\\251\\\"q\"\nD plain name.txt\n\ndone\n"
	evs, err := parseAll(t, stream)
	if err != nil {
		t.Fatal(err)
	}
	c := evs[0].(*Commit)
	if got := c.Changes[0].Path; got != "dir/a\tb é\"q" {
		t.Errorf("quoted path decoded as %q", got)
	}
	if c.Changes[1].Op != 'D' || c.Changes[1].Path != "plain name.txt" {
		t.Errorf("delete parsed as %+v", c.Changes[1])
	}
}

func TestScanParserCommitStructure(t *testing.T) {
	stream := head + "M 100644 abc a\n\ncommit refs/heads/main\nmark :2\ncommitter A <a@x> 1 +0000\ndata 0\nfrom :1\nmerge :1\nD a\n\ntag v1\nfrom :2\ntagger A <a@x> 1 +0000\ndata 2\nhi\nreset refs/tags/l\nfrom :2\n\ndone\n"
	evs, err := parseAll(t, stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 5 {
		t.Fatalf("got %d events: %v", len(evs), evs)
	}
	c := evs[1].(*Commit)
	if c.From != ":1" || len(c.Merges) != 1 || c.Mark != ":2" {
		t.Errorf("commit parsed as %+v", c)
	}
	if tg := evs[2].(*Tag); tg.Name != "v1" || tg.From != ":2" {
		t.Errorf("tag parsed as %+v", tg)
	}
	if r := evs[3].(*Reset); r.Ref != "refs/tags/l" || r.From != ":2" {
		t.Errorf("reset parsed as %+v", r)
	}
}

func TestScanParserFailsClosed(t *testing.T) {
	cases := map[string]string{
		"rename":      head + "R a b\n\ndone\n",
		"copy":        head + "C a b\n\ndone\n",
		"deleteall":   head + "deleteall\n\ndone\n",
		"inline data": head + "M 100644 inline a\n\ndone\n",
		"mark data":   head + "M 100644 :5 a\n\ndone\n",
		"odd mode":    head + "M 100600 abc a\n\ndone\n",
		"blob":        "blob\nmark :1\ndata 1\nx\ndone\n",
		"bad escape":  head + "M 100644 abc \"a\\qb\"\n\ndone\n",
		"unknown":     head + "M 100644 abc a\n\nbogus\ndone\n",
	}
	for name, stream := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAll(t, stream); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestScanParserTruncated(t *testing.T) {
	for name, stream := range map[string]string{
		"no done":        head + "M 100644 abc a\n\n",
		"cut in message": "commit refs/heads/main\nmark :1\ndata 50\nshort",
		"cut in header":  "commit refs/heads/main\nmark :1\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseAll(t, stream)
			if !errors.Is(err, ErrTruncated) {
				t.Errorf("want ErrTruncated, got %v", err)
			}
		})
	}
}
