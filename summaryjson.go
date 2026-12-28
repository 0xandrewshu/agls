package main

import (
	"os"
	"strings"
)

// summaryOutput is what `agls summary --json` prints.
type summaryOutput struct {
	GeneratedAtMS int64           `json:"generated_at_ms"`
	Hosts         []hostStatus    `json:"hosts"`
	Sessions      []summaryRecord `json:"sessions"`
}

// summaryRecord is one running agent. Its fields are named as in Session and
// SavedSession. Like LiveTrace, it leaves out command lines.
type summaryRecord struct {
	Agent   summaryAgent   `json:"agent"`
	Session summarySession `json:"session"`
	State   string         `json:"state"`
	// Doing and Needs are nil unless a model wrote them. Needs is then "" for an
	// agent that needs nothing, and Asks and Effort are only there if it's not.
	Doing  *string      `json:"doing,omitempty"`
	Needs  *string      `json:"needs,omitempty"`
	Asks   []aiAsk      `json:"asks,omitempty"`
	Effort string       `json:"effort,omitempty"`
	Links  []linkRecord `json:"links,omitempty"`
	Jobs   []job        `json:"jobs,omitempty"`
	// Asked and Said are the quotes shown instead.
	Asked string `json:"asked,omitempty"`
	Said  string `json:"said,omitempty"`
	Error string `json:"error,omitempty"`
}

type linkRecord struct {
	link
	About string `json:"about,omitempty"`
	// Ask is the kind of what a question or action asks for, as of an ask.
	Ask string `json:"ask_kind,omitempty"`
}

func linkRecords(e summaryEntry) []linkRecord {
	var records []linkRecord
	for _, l := range e.links {
		a := e.linkAbouts[l.URL]
		if l.Kind != linkBlocker {
			a.Kind = ""
		}
		records = append(records, linkRecord{l, a.About, a.Kind})
	}
	return records
}

type summaryAgent struct {
	Host        string `json:"host"`
	AgentCLI    string `json:"agent_cli"`
	Model       string `json:"model,omitempty"`
	Status      string `json:"status,omitempty"`
	PID         int    `json:"pid"`
	ElapsedSecs int64  `json:"elapsed_secs"`
	CWD         string `json:"cwd,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	GitBranch   string `json:"git_branch,omitempty"`
}

type summarySession struct {
	SessionID    string `json:"session_id,omitempty"`
	SessionMatch string `json:"session_match,omitempty"`
	Name         string `json:"name,omitempty"`
	Transcript   string `json:"transcript_path,omitempty"`
	SizeBytes    int64  `json:"size_bytes,omitempty"`
	ModifiedAtMS int64  `json:"modified_at_ms,omitempty"`
}

func summaryRecords(entries []summaryEntry) []summaryRecord {
	records := make([]summaryRecord, len(entries))
	for i, e := range entries {
		r := summaryRecord{
			Agent: summaryAgent{
				Host: e.Host, AgentCLI: e.AgentCLI, Model: e.Model, Status: e.Status, PID: e.PID,
				ElapsedSecs: e.ElapsedSecs, CWD: e.CWD, ProjectName: e.ProjectName, GitBranch: e.GitBranch,
			},
			Session: summarySession{
				SessionID: e.SessionID, SessionMatch: e.SessionMatch, Name: e.Name,
				Transcript: e.Transcript, SizeBytes: e.file.size, ModifiedAtMS: e.file.modifiedAtMS,
			},
			State: strings.ToLower(e.state()),
			Error: e.Error,
			Links: linkRecords(e),
			Jobs:  e.jobs,
		}
		if e.ai != nil {
			doing, needs := clip(oneLine(e.ai.Doing), summaryChars), ""
			if asks := e.asks(); e.state() == stateWaiting && len(asks) > 0 {
				needs = strings.Join(asks, "; ")
				r.Effort = e.effort()
				for _, a := range e.ai.Asks {
					if oneLine(a.Ask) != "" {
						r.Asks = append(r.Asks, aiAsk{kindWord(a.Kind), clip(oneLine(a.Ask), summaryChars)})
					}
				}
			}
			r.Doing, r.Needs = &doing, &needs
		} else {
			r.Asked, r.Said = e.quotes()
		}
		records[i] = r
	}
	return records
}

// transcriptFile is what is known of a transcript besides its text; 0 if unknown.
type transcriptFile struct{ size, modifiedAtMS int64 }

// transcriptFiles starts asking the other machines that have agents about their
// transcripts, which they don't send whole, and returns how to look one up. That
// waits for the answers.
func transcriptFiles(sessions []Session, targets []target, ssh sshRunner) func(LiveTrace) transcriptFile {
	type key struct{ host, path string }
	files := map[key]transcriptFile{}
	hosts := map[string]bool{}
	for _, s := range sessions {
		hosts[s.Host] = hosts[s.Host] || s.Transcript != ""
	}
	var ask []target
	for _, t := range targets {
		if hosts[t.Name] {
			ask = append(ask, t)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A machine that fails has nothing here; its agents are listed all the same.
		_, saved := queryHosts(ask, ssh, source[SavedSession]{
			command: sessionsCommand,
			setHost: func(s *SavedSession, host string) { s.Host = host },
		})
		for _, s := range saved {
			files[key{s.Host, s.Transcript}] = transcriptFile{s.SizeBytes, s.ModifiedAtMS}
		}
	}()
	return func(t LiveTrace) transcriptFile {
		if t.Host == localName {
			if info, err := os.Stat(t.Transcript); err == nil {
				return transcriptFile{info.Size(), info.ModTime().UnixMilli()}
			}
			return transcriptFile{}
		}
		<-done
		return files[key{t.Host, t.Transcript}]
	}
}
