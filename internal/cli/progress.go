package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	ProgressTick  = 100 * time.Millisecond
	progressWidth = 20 // of the bar
	clearLine     = "\r\x1b[K"
)

var Spinner = []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")

// Progress is a line at the bottom of the terminal that says what a slow command
// is doing. Anything else for the same terminal goes through Write, which moves
// the line out of its way. All methods can be called from several goroutines.
type Progress struct {
	mu          sync.Mutex
	w           io.Writer
	shown       bool // false if w isn't a terminal: then only Write does anything
	Stage       string
	Done, Total int // no bar if total is 0
	Frame       int
	started     time.Time
	quit        chan struct{}
	// report, if set before the first stage, is told of each stage and step, for a
	// caller that draws its own.
	Report func(stage string, done, total int)
}

// StartProgress shows the line at once and keeps it moving until stop.
func StartProgress(w io.Writer, stage string) *Progress {
	p := &Progress{w: w, shown: IsTerminal(w) && os.Getenv("TERM") != "dumb", Stage: stage, started: time.Now(), quit: make(chan struct{})}
	if !p.shown {
		return p
	}
	p.draw()
	go func() {
		ticks := time.NewTicker(ProgressTick)
		defer ticks.Stop()
		for {
			select {
			case <-p.quit:
				return
			case <-ticks.C:
				p.mu.Lock()
				p.Frame++
				p.draw()
				p.mu.Unlock()
			}
		}
	}()
	return p
}

// draw needs the lock, except before other goroutines have p.
func (p *Progress) draw() {
	if p.shown {
		_, _ = io.WriteString(p.w, clearLine+p.Line(time.Since(p.started)))
	}
}

func (p *Progress) Line(elapsed time.Duration) string {
	bar := ""
	if p.Total > 0 {
		done := min(p.Done, p.Total)
		full := progressWidth * done / p.Total
		bar = fmt.Sprintf(" [%s%s] %d/%d", strings.Repeat("█", full), strings.Repeat("░", progressWidth-full), done, p.Total)
	}
	return fmt.Sprintf("%c %s%s  %ds", Spinner[p.Frame%len(Spinner)], p.Stage, bar, int(elapsed.Seconds()))
}

// Next starts another stage, with a bar if total isn't 0.
func (p *Progress) Next(stage string, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Stage, p.Done, p.Total = stage, 0, total
	p.tell()
	p.draw()
}

// Step moves the bar on by one.
func (p *Progress) Step() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Done++
	p.tell()
	p.draw()
}

// tell needs the lock.
func (p *Progress) tell() {
	if p.Report != nil {
		p.Report(p.Stage, p.Done, p.Total)
	}
}

func (p *Progress) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown {
		_, _ = io.WriteString(p.w, clearLine)
	}
	n, err := p.w.Write(data)
	p.draw()
	return n, err
}

// Stop removes the line for good. It can be called again.
func (p *Progress) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown {
		p.shown = false
		close(p.quit)
		_, _ = io.WriteString(p.w, clearLine)
	}
}
