package main

import (
	"bytes"
	"testing"
	"time"
)

func TestProgress(t *testing.T) {
	var out bytes.Buffer
	p := startProgress(&out, "Finding agents")
	p.step()
	_, _ = p.Write([]byte("warning\n"))
	p.stop()
	if out.String() != "warning\n" { // not a terminal
		t.Errorf("got %q", &out)
	}

	out.Reset()
	p = &progress{w: &out, shown: true, stage: "Reading", started: time.Now(), quit: make(chan struct{})}
	if got := p.line(3 * time.Second); got != "⠋ Reading  3s" {
		t.Errorf("got %q", got)
	}
	p.next("Reading", 4)
	p.step()
	if got := p.line(3 * time.Second); got != "⠋ Reading [█████░░░░░░░░░░░░░░░] 1/4  3s" {
		t.Errorf("got %q", got)
	}
	out.Reset()
	_, _ = p.Write([]byte("warning\n"))
	if want := clearLine + "warning\n" + clearLine; !bytes.HasPrefix(out.Bytes(), []byte(want)) {
		t.Errorf("a warning lands on the line: %q", &out)
	}
	p.stop()
	p.stop()
	if !bytes.HasSuffix(out.Bytes(), []byte(clearLine)) {
		t.Errorf("the line stays: %q", &out)
	}
}
