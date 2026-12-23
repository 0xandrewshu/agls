package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	commandTimeout = 5 * time.Second
	// parallelGit bounds how many git commands run at once.
	parallelGit = 8
)

type proc struct {
	PID, PPID  int
	TTY        string
	CPUPercent float64
	RSSKB      int
	Elapsed    time.Duration
	Command    string // full argument list, space-joined by ps
	Comm       string // executable name or path; may contain spaces
}

type agent struct {
	cli  string
	proc proc
}

func commandOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: callers pass fixed program names, no shell
	cmd.Env = append(os.Environ(), "LC_NUMERIC=C")
	return cmd.Output()
}

// listProcs runs ps twice: both the argument list and the executable path can
// contain spaces, so each must be the last column of its own call. The calls
// run at the same time, as they take most of the time a listing needs.
func listProcs() (map[int]proc, error) {
	var comms []byte
	var commsErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		comms, commsErr = commandOutput("ps", "-axww", "-o", "pid=,comm=")
	}()
	table, err := commandOutput("ps", "-axww", "-o", "pid=,ppid=,tty=,%cpu=,rss=,etime=,command=")
	<-done
	if err = cmp.Or(err, commsErr); err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	procs := parsePS(string(table))
	for pid, comm := range parseComm(string(comms)) {
		if p, ok := procs[pid]; ok {
			p.Comm = comm
			procs[pid] = p
		}
	}
	return procs, nil
}

// cutFields splits off the first n whitespace-separated fields, keeping the
// spacing of the remainder intact.
func cutFields(line string, n int) ([]string, string) {
	fields := make([]string, 0, n)
	rest := strings.TrimLeft(line, " ")
	for len(fields) < n && rest != "" {
		field, after, _ := strings.Cut(rest, " ")
		fields = append(fields, field)
		rest = strings.TrimLeft(after, " ")
	}
	return fields, rest
}

func parsePS(out string) map[int]proc {
	procs := map[int]proc{}
	for _, line := range strings.Split(out, "\n") {
		f, command := cutFields(line, 6)
		if len(f) < 6 || command == "" {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		elapsed, err3 := parseElapsed(f[5])
		if errors.Join(err1, err2, err3) != nil {
			continue
		}
		cpu, _ := strconv.ParseFloat(f[3], 64)
		rss, _ := strconv.Atoi(f[4])
		tty := f[2]
		if strings.HasPrefix(tty, "?") {
			tty = ""
		}
		procs[pid] = proc{PID: pid, PPID: ppid, TTY: tty, CPUPercent: cpu, RSSKB: rss, Elapsed: elapsed, Command: command}
	}
	return procs
}

func parseComm(out string) map[int]string {
	comms := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		f, comm := cutFields(line, 1)
		if len(f) == 1 {
			if pid, err := strconv.Atoi(f[0]); err == nil {
				comms[pid] = comm
			}
		}
	}
	return comms
}

// parseElapsed reads ps etime: [[days-]hours:]minutes:seconds.
func parseElapsed(s string) (time.Duration, error) {
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, err
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("bad elapsed time %q", s)
	}
	secs := 0
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return 0, err
		}
		secs = secs*60 + n
	}
	return time.Duration(days*86400+secs) * time.Second, nil
}

// agentKind reports which agent a process is: "claude", "codex" or "". Matching
// is case-sensitive so the Claude desktop app ("Claude") isn't counted.
func agentKind(p proc) string {
	argv := strings.Fields(p.Command)
	if len(argv) == 0 {
		return ""
	}
	for _, exe := range []string{p.Comm, argv[0]} {
		switch base := filepath.Base(exe); base {
		case "claude", "codex":
			return base
		}
		// The native Claude installer names its binary after the version.
		if strings.Contains(exe, "/claude/versions/") {
			return "claude"
		}
	}
	// npm installs run as a script under node.
	if filepath.Base(argv[0]) == "node" && len(argv) > 1 {
		script := argv[1]
		switch {
		case filepath.Base(script) == "claude" || strings.Contains(script, "@anthropic-ai/claude-code/"):
			return "claude"
		case filepath.Base(script) == "codex" || strings.Contains(script, "@openai/codex/"):
			return "codex"
		}
	}
	return ""
}

// findAgents returns agent processes sorted by PID. A launcher whose child is
// the same agent (the npm codex wrapper) is dropped in favor of the child.
func findAgents(procs map[int]proc) []agent {
	kinds := map[int]string{}
	for pid, p := range procs {
		if kind := agentKind(p); kind != "" && !summarizes(procs, p) {
			kinds[pid] = kind
		}
	}
	wrappers := map[int]bool{}
	for pid, kind := range kinds {
		parent := procs[procs[pid].PPID]
		if kinds[parent.PID] == kind && isNodeLauncher(parent) {
			wrappers[parent.PID] = true
		}
	}
	var agents []agent
	for pid, kind := range kinds {
		if !wrappers[pid] {
			agents = append(agents, agent{cli: kind, proc: procs[pid]})
		}
	}
	slices.SortFunc(agents, func(a, b agent) int { return a.proc.PID - b.proc.PID })
	return agents
}

// summarizes reports whether p was started by `agls summary` to write its
// summaries, rather than by the user. claude can overwrite its own command line,
// so this goes by the processes above it.
func summarizes(procs map[int]proc, p proc) bool {
	for range 5 { // a launcher or two at most
		parent, ok := procs[p.PPID]
		if !ok {
			return false
		}
		argv := strings.Fields(parent.Command)
		if len(argv) > 1 && filepath.Base(argv[0]) == "agls" && argv[1] == "summary" {
			return true
		}
		p = parent
	}
	return false
}

// isNodeLauncher keeps a real agent that spawned another one (an agent running
// `claude -p`) from being mistaken for a wrapper.
func isNodeLauncher(p proc) bool {
	argv := strings.Fields(p.Command)
	return len(argv) > 0 && filepath.Base(argv[0]) == "node"
}

// descendants lists the processes below pid, stopping at nested agents, which
// get their own entry.
func descendants(procs map[int]proc, pid int) []Child {
	byParent := map[int][]int{}
	for child, p := range procs {
		byParent[p.PPID] = append(byParent[p.PPID], child)
	}
	children := []Child{}
	seen := map[int]bool{pid: true}
	queue := []int{pid}
	for len(queue) > 0 {
		for _, child := range byParent[queue[0]] {
			p := procs[child]
			// Our own ps calls show up when agls is run by an agent.
			if seen[child] || agentKind(p) != "" || child == os.Getpid() || p.PPID == os.Getpid() {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			children = append(children, Child{PID: child, Command: p.Command, MemKB: p.RSSKB})
		}
		queue = queue[1:]
	}
	slices.SortFunc(children, func(a, b Child) int { return a.PID - b.PID })
	return children
}

type processFiles struct {
	cwd   string
	paths []string
}

// openFiles returns each process's working directory and open files. On Linux
// it reads /proc; elsewhere it asks lsof.
func openFiles(pids []int) (map[int]processFiles, error) {
	if len(pids) == 0 {
		return map[int]processFiles{}, nil
	}
	if _, err := os.Stat("/proc/self/cwd"); err == nil {
		return procFiles(pids), nil
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, err := commandOutput("lsof", "-w", "-n", "-P", "-p", strings.Join(list, ","), "-Fpfn")
	// lsof exits 1 if any listed process has gone; keep what it did report.
	if err != nil && len(out) == 0 {
		return map[int]processFiles{}, fmt.Errorf("lsof: %w", err)
	}
	return parseLsof(string(out)), nil
}

func procFiles(pids []int) map[int]processFiles {
	files := map[int]processFiles{}
	for _, pid := range pids {
		dir := "/proc/" + strconv.Itoa(pid)
		var f processFiles
		f.cwd, _ = os.Readlink(dir + "/cwd")
		entries, _ := os.ReadDir(dir + "/fd")
		for _, e := range entries {
			if path, err := os.Readlink(dir + "/fd/" + e.Name()); err == nil {
				f.paths = append(f.paths, path)
			}
		}
		files[pid] = f
	}
	return files
}

// parseLsof reads `lsof -Fpfn` output: one field per line, tagged by its first
// byte (p = process, f = descriptor, n = name).
func parseLsof(out string) map[int]processFiles {
	files := map[int]processFiles{}
	pid, fd := 0, ""
	s := bufio.NewScanner(strings.NewReader(out))
	for s.Scan() {
		line := s.Text()
		if line == "" {
			continue
		}
		switch value := line[1:]; line[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
		case 'f':
			fd = value
		case 'n':
			f := files[pid]
			if fd == "cwd" {
				f.cwd = value
			} else {
				f.paths = append(f.paths, value)
			}
			files[pid] = f
		}
	}
	return files
}

// addProjects fills in the project name and git branch of each session that has
// a working directory, running git for several at a time.
func addProjects(sessions []Session) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelGit)
	for i := range sessions {
		s := &sessions[i]
		if s.CWD == "" {
			continue
		}
		s.ProjectName = filepath.Base(s.CWD)
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			s.GitBranch = gitBranch(s.CWD)
		}()
	}
	wg.Wait()
}

func gitBranch(dir string) string {
	out, err := commandOutput("git", "--no-optional-locks", "-C", dir, "branch", "--show-current")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
