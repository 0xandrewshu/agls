package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestConversationLinks(t *testing.T) {
	const host = "http://gad.example:8989"
	const plan = host + "/plans/2026-01-02-demo"
	got := conversationLinks([]message{
		{1, "agent", "Opened https://github.com/o/r/pull/1", ""},
		{2, "agent", "Opened https://github.com/o/r/pull/2/files. Old: " + plan + "#blockers-B1", ""},
		{3, "user", "and " + plan + "#blockers-B9", ""},
		{3, "agent", "- [B2](" + plan + "#blockers-B2)\n- " + plan + "#blockers-abc-12, task " + plan + "#task_3.", ""},
		{3, "agent", "Plan: `" + plan + "`, " + plan + "#blockers-B2 and " + host + "/plans/2026-01-03-other?token=x", ""},
		{3, "agent", plan + "?view=review#blockers-B4", ""},
		{3, "agent", "Not these: https://me:pw@github.com/o/r/pull/3 https://x.example/plans/pro " +
			"https://github.com/o/r/blob/main/plans/2026-01-02-demo.md", ""},
		{4, "user", "thanks", ""},
	})
	want := []link{
		{linkBlocker, plan + "#blockers-B2"},
		{linkBlocker, plan + "#blockers-abc-12"},
		{linkBlocker, plan + "#blockers-B4"},
		{linkPlan, plan},
		{linkPlan, host + "/plans/2026-01-03-other"},
		{linkPR, "https://github.com/o/r/pull/2"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if got := conversationLinks(nil); got != nil {
		t.Errorf("no messages: %v", got)
	}
}

func TestLinkLabel(t *testing.T) {
	const plan = "http://gad.example:8989/plans/2026-01-02-demo"
	for l, want := range map[link]string{
		{linkPlan, plan}:                               "demo",
		{linkBlocker, plan + "#blockers-B2"}:           "demo B2",
		{linkBlocker, plan + "#blockers-01a2-9aba1e9"}: "demo …a1e9",
		{linkPR, "https://github.com/o/repo/pull/17"}:  "repo#17",
	} {
		if got := l.label(); got != want {
			t.Errorf("%s: got %q, want %q", l.URL, got, want)
		}
	}
}

func TestShortLinks(t *testing.T) {
	var out strings.Builder
	summaryView{short: true}.writeLinks(&out, summaryEntry{links: []link{{linkPR, "https://github.com/o/repo/pull/17"}}}, "  ", 40)
	const want = "  PR       \x1b]8;;https://github.com/o/repo/pull/17\x1b\\repo#17\x1b]8;;\x1b\\\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// The model says what question and plan links are for, shown with short links.
func TestDescribeLinks(t *testing.T) {
	const plan = "http://gad.example:8989/plans/2026-01-02-demo"
	entries := []summaryEntry{{
		links: []link{{linkBlocker, plan + "#blockers-B2"}, {linkPR, "https://github.com/o/repo/pull/17"}, {linkPlan, plan}},
		ai:    &aiSummary{Links: []linkAbout{{1, "Decision", "Pick a\nregion"}, {2, "run", "Ship it"}, {9, "", "none"}}},
	}}
	if got := newAgentInput(1, entries[0]).Links; len(got) != 2 || got[1] != (linkPrompt{2, linkPlan, plan}) {
		t.Errorf("input: %+v", got)
	}
	describeLinks(entries)
	var out strings.Builder
	summaryView{short: true}.writeLinks(&out, entries[0], "", 25)
	text := regexp.MustCompile("\x1b]8;;[^\x1b]*\x1b\\\\").ReplaceAllString(out.String(), "")
	const want = "blocker  demo B2         Decision: Pick a region\nPR       repo#17\nplan     demo            Ship it\n"
	if text != want {
		t.Errorf("got:\n%q\nwant:\n%q", text, want)
	}
	out.Reset()
	summaryView{}.writeLinks(&out, entries[0], "", 25)
	if strings.Contains(out.String(), "region") {
		t.Errorf("full URLs: %s", &out)
	}
}
