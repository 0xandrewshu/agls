package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	progressTick  = 100 * time.Millisecond
	progressWidth = 20 // of the bar
	clearLine     = "\r\x1b[K"
)

var spinner = []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")

// progress is a line at the bottom of the terminal that says what a slow command
// is doing. Anything else for the same terminal goes through Write, which moves
// the line out of its way. All methods can be called from several goroutines.
type progress struct {
	mu          sync.Mutex
	w           io.Writer
	shown       bool // false if w isn't a terminal: then only Write does anything
	stage       string
	done, total int // no bar if total is 0
	frame       int
	started     time.Time
	quit        chan struct{}
	// report, if set before the first stage, is told of each stage and step, for a
	// caller that draws its own.
	report func(stage string, done, total int)
}

// startProgress shows the line at once and keeps it moving until stop.
func startProgress(w io.Writer, stage string) *progress {
	p := &progress{w: w, shown: isTerminal(w) && os.Getenv("TERM") != "dumb", stage: stage, started: time.Now(), quit: make(chan struct{})}
	if !p.shown {
		return p
	}
	p.draw()
	go func() {
		ticks := time.NewTicker(progressTick)
		defer ticks.Stop()
		for {
			select {
			case <-p.quit:
				return
			case <-ticks.C:
				p.mu.Lock()
				p.frame++
				p.draw()
				p.mu.Unlock()
			}
		}
	}()
	return p
}

// draw needs the lock, except before other goroutines have p.
func (p *progress) draw() {
	if p.shown {
		_, _ = io.WriteString(p.w, clearLine+p.line(time.Since(p.started)))
	}
}

func (p *progress) line(elapsed time.Duration) string {
	bar := ""
	if p.total > 0 {
		done := min(p.done, p.total)
		full := progressWidth * done / p.total
		bar = fmt.Sprintf(" [%s%s] %d/%d", strings.Repeat("█", full), strings.Repeat("░", progressWidth-full), done, p.total)
	}
	return fmt.Sprintf("%c %s%s  %ds", spinner[p.frame%len(spinner)], p.stage, bar, int(elapsed.Seconds()))
}

// next starts another stage, with a bar if total isn't 0.
func (p *progress) next(stage string, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stage, p.done, p.total = stage, 0, total
	p.tell()
	p.draw()
}

// step moves the bar on by one.
func (p *progress) step() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done++
	p.tell()
	p.draw()
}

// tell needs the lock.
func (p *progress) tell() {
	if p.report != nil {
		p.report(p.stage, p.done, p.total)
	}
}

func (p *progress) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown {
		_, _ = io.WriteString(p.w, clearLine)
	}
	n, err := p.w.Write(data)
	p.draw()
	return n, err
}

// stop removes the line for good. It can be called again.
func (p *progress) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown {
		p.shown = false
		close(p.quit)
		_, _ = io.WriteString(p.w, clearLine)
	}
}
