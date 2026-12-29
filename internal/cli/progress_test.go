package cli

import (
	"bytes"
	"testing"
	"time"
)

func TestProgress(t *testing.T) {
	var out bytes.Buffer
	p := StartProgress(&out, "Finding agents")
	p.Step()
	_, _ = p.Write([]byte("warning\n"))
	p.Stop()
	if out.String() != "warning\n" { // not a terminal
		t.Errorf("got %q", &out)
	}

	out.Reset()
	p = &Progress{w: &out, shown: true, Stage: "Reading", started: time.Now(), quit: make(chan struct{})}
	if got := p.Line(3 * time.Second); got != "⠋ Reading  3s" {
		t.Errorf("got %q", got)
	}
	p.Next("Reading", 4)
	p.Step()
	if got := p.Line(3 * time.Second); got != "⠋ Reading [█████░░░░░░░░░░░░░░░] 1/4  3s" {
		t.Errorf("got %q", got)
	}
	out.Reset()
	_, _ = p.Write([]byte("warning\n"))
	if want := clearLine + "warning\n" + clearLine; !bytes.HasPrefix(out.Bytes(), []byte(want)) {
		t.Errorf("a warning lands on the line: %q", &out)
	}
	p.Stop()
	p.Stop()
	if !bytes.HasSuffix(out.Bytes(), []byte(clearLine)) {
		t.Errorf("the line stays: %q", &out)
	}
}
