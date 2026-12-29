package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"agls/internal/summary"

	"agls/internal/trace"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"
)

// listAgents is `agls agents`: the agents on this machine or on all of them. A
// machine or source that fails is a warning; it errors only if none answered.
func listAgents(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls agents", flag.ContinueOnError)
	flags.SetOutput(stderr)
	asJSON := cli.BoolFlag(flags, "json", "j", cli.JsonHelp)
	allHosts := remote.AllHostsFlag(flags)
	host := remote.HostFlag(flags)
	current := cli.CurrentFlag(flags)
	full := cli.BoolFlag(flags, "all-columns", "l", cli.FullHelp)
	raw := cli.BoolFlag(flags, "raw", "r", cli.RawHelp)
	expr := cli.FilterFlag(flags)
	timeout := remote.TimeoutFlag(flags)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, remote.AgentsHelp) }
	if err := cli.ParseFlags(flags, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}

	matching, err := cli.NewFilter(*expr)
	if err != nil {
		return err
	}

	var dirs []string
	if *current {
		if dirs, err = cli.CurrentDirs(); err != nil {
			return err
		}
	}

	if err := remote.ChooseHosts(flags, allHosts, stderr); err != nil {
		return err
	}
	statuses, sessions, answered, _ := remote.Gather(*allHosts, *host, remote.NewSSHRunner(context.Background(), *timeout), stderr, remote.RunningAgents)
	if *current {
		sessions = cli.InDirs(dirs, sessions, func(s agent.Session) string { return s.CWD })
	}
	if sessions, err = cli.ApplyFilter(matching, sessions); err != nil {
		return err
	}
	agent.SortAgents(sessions)

	switch {
	case *asJSON:
		err = cli.WriteJSON(stdout, remote.RemoteOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: sessions})
	case len(sessions) > 0:
		err = printTable(stdout, sessions, *full, *raw)
	case answered > 0 && matching != nil:
		_, err = fmt.Fprintln(stdout, cli.NoMatch)
	case answered > 0 && *current:
		_, err = fmt.Fprintln(stdout, "No agents in the current directory.")
	case answered > 0 && *host != cli.LocalName:
		_, err = fmt.Fprintf(stdout, "No running Claude or Codex agents on %s.\n", cli.Dash(*host))
	case answered > 0 && !*allHosts:
		_, err = fmt.Fprintln(stdout, "No running Claude or Codex agents on this machine. -a asks the others too.")
	case answered > 0:
		_, err = fmt.Fprintf(stdout, "No running Claude or Codex agents on %d machine(s).\n", answered)
	}
	if err == nil && answered == 0 {
		err = errors.New("no machine answered")
	}
	return err
}

func printTable(w io.Writer, sessions []agent.Session, full, raw bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// tabwriter buffers, so write errors surface from Flush.
	_, _ = fmt.Fprintln(tw, strings.Join(tableHeader(full, raw), "\t"))
	home := cli.UserHome()
	for i, s := range sessions {
		_, _ = fmt.Fprintln(tw, strings.Join(tableRow(i+1, s, home, full, raw), "\t"))
	}
	return tw.Flush()
}

func tableHeader(full, raw bool) []string {
	up := "UPTIME"
	if raw {
		up = "UPTIME (s)"
	}
	return columns(full, "#", "MACHINE", "AGENT", "PID", "STATUS", up, "MEM", "MODEL", "SESSION ID", "BRANCH", "CWD")
}

func tableRow(number int, s agent.Session, home string, full, raw bool) []string {
	up, cwd := cli.Uptime(s.ElapsedSecs), cli.TablePath(s.CWD, home)
	if raw {
		up, cwd = strconv.FormatInt(s.ElapsedSecs, 10), s.CWD
	}
	machine := s.Host
	if machine == "" {
		machine = cli.LocalName
	}
	return columns(full, strconv.Itoa(number), cli.Dash(machine), cli.Dash(s.AgentCLI), strconv.Itoa(s.PID), cli.Dash(s.Status),
		up, fmt.Sprintf("%dM", s.MemMB), cli.Dash(s.Model), cli.Dash(s.SessionID), cli.Dash(s.GitBranch), cli.Dash(cwd))
}

// columns takes every cell and, unless full, drops PID, UPTIME, MEM and MODEL.
func columns(full bool, number, machine, agent, pid, status, up, mem, model, id, branch, cwd string) []string {
	if full {
		return []string{number, machine, agent, pid, status, up, mem, model, id, branch, cwd}
	}
	return []string{number, machine, agent, status, id, branch, cwd}
}

const (
	// helpTip ends both help texts.
	helpTip = "Tip: prompt an agent with\n" +
		"  Run `agls live -k full_agents,last_5` to summarize what we've been working on."

	defaultTip = "Tip: use `default_command` to set a default command when running `agls` without arguments"

	usage = `List Claude Code and Codex agents on this machine and others, and print their transcripts.

Usage:
  ` + remote.AgentsSyntax + `
      list running agents

  ` + trace.SessionsSyntax + `
      list every transcript, running or ended

  ` + trace.TracesSyntax + `
      print a transcript; without an ID, that of the agent in the current directory, or if
      there are several, a list to pick an INDEX from. Default format:
      -k ` + trace.TracesFilter + ` (colored text)

  ` + trace.LiveSyntax + `
      print what each running agent has been doing, as JSON. Default format:
      -k ` + trace.LiveFilter + ` (the last 10 turns)

  ` + summary.Syntax + `
      print a few lines on what each running agent is doing and what it needs from you

Other:
  agls traces    the old name of agls trace
  agls init      create the config file, after a few questions
  agls config    change a setting: agls config KEY VALUE
  agls doctor    check the config file for errors and leftovers
  agls version   print this version and whether there is a newer one
  agls update    install the latest release, if newer
  agls jq        list the ready-made filters for -k
  agls help      read for a more detailed reference than this message

` + defaultTip + "\n\n" + helpTip
)
