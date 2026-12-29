package summary

import (
	"regexp"
	"slices"
	"strings"
)

// Link is a URL that an agent's conversation holds and that helps to answer it.
type Link struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

const (
	LinkBlocker = "blocker"
	linkPlan    = "plan"
	LinkPR      = "pr"
)

// Only these parts of a URL are taken, so that nothing else in one, such as a
// token in its query, is printed. A host with a user name doesn't match.
var (
	urlPattern = regexp.MustCompile("https?://[^\\s<>()\\[\\]{}\"'`|]+")
	// A plan's slug in gad starts with its date.
	planPattern = regexp.MustCompile(`^(https?://[A-Za-z0-9.:-]+/plans/\d{4}-\d{2}-\d{2}-[A-Za-z0-9_-]+)/?(?:\?[^#]*)?(#[A-Za-z0-9_-]+)?`)
	prPattern   = regexp.MustCompile(`^https?://[A-Za-z0-9.:-]+/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/\d+`)
)

var (
	planLabel = regexp.MustCompile(`/plans/\d{4}-\d{2}-\d{2}-([A-Za-z0-9_-]+)(?:#blockers-([A-Za-z0-9_-]+))?$`)
	prLabel   = regexp.MustCompile(`/([A-Za-z0-9_.-]+)/pull/(\d+)$`)
)

// Label names a link in a few words: a pull request's repository and number, or a
// plan's name without its date, with the question's number. A question that is
// linked by its ID gets the last 4 characters of it.
func (l Link) Label() string {
	if m := prLabel.FindStringSubmatch(l.URL); l.Kind == LinkPR && m != nil {
		return m[1] + "#" + m[2]
	}
	m := planLabel.FindStringSubmatch(l.URL)
	if m == nil {
		return l.URL
	}
	name, id := m[1], m[2]
	switch {
	case id == "":
		return name
	case strings.HasPrefix(id, "B"):
		return name + " " + id
	}
	return name + " …" + id[max(len(id)-4, 0):]
}

// linkPrompt is a link for the model to say what it is. L is its place among the
// agent's, from 1.
type linkPrompt struct {
	L    int    `json:"l"`
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// linkAbout is what the model says one of those links is for.
type linkAbout struct {
	L     int    `json:"l"`
	Kind  string `json:"kind"` // of a question or action, as of an ask
	About string `json:"about"`
}

// linkPrompts are the question, action and plan links, whose URLs say little. A
// pull request's repository and number say enough.
func linkPrompts(links []Link) []linkPrompt {
	var prompts []linkPrompt
	for _, l := range links {
		if l.Kind != LinkPR {
			prompts = append(prompts, linkPrompt{len(prompts) + 1, l.Kind, l.URL})
		}
	}
	return prompts
}

// Text is what's printed after a link, such as "Label: 40 pairs". Only a question
// or action asks for something, so only it has a kind.
func (a linkAbout) Text(Link string) string {
	if Link != LinkBlocker {
		a.Kind = ""
	}
	return AiAsk{a.Kind, a.About}.text()
}

// describeLinks takes the model's words on each agent's links, by URL.
func describeLinks(entries []Entry) {
	for i := range entries {
		e := &entries[i]
		if e.Ai == nil {
			continue
		}
		abouts := map[string]linkAbout{}
		for _, p := range linkPrompts(e.Links) {
			for _, a := range e.Ai.Links {
				if a.L == p.L && OneLine(a.About) != "" {
					abouts[p.URL] = linkAbout{Kind: kindWord(a.Kind), About: Clip(OneLine(a.About), jobChars)}
				}
			}
		}
		e.LinkAbouts = abouts
	}
}

// textLinks are the links in a text. A link to a part of a plan other than a
// question or action is one to the plan.
func textLinks(text string) []Link {
	var links []Link
	for _, url := range urlPattern.FindAllString(text, -1) {
		if pr := prPattern.FindString(url); pr != "" {
			links = append(links, Link{LinkPR, pr})
		} else if m := planPattern.FindStringSubmatch(url); m != nil {
			if strings.HasPrefix(m[2], "#blockers-") {
				links = append(links, Link{LinkBlocker, m[1] + m[2]})
			} else {
				links = append(links, Link{linkPlan, m[1]})
			}
		}
	}
	return links
}

// conversationLinks are all the blocker, plan and pull request links in the
// replies to the last prompt that has any reply, in that order. Older ones may
// have been dealt with. A pull request stays open for longer, so without one
// there, it's those of the latest message that has any.
func conversationLinks(messages []Message) []Link {
	turn := -1
	for _, m := range messages {
		if m.Role != "user" {
			turn = m.Turn
		}
	}
	var links []Link
	add := func(l Link) {
		if !slices.Contains(links, l) {
			links = append(links, l)
		}
	}
	for _, m := range messages {
		if m.Role != "user" && m.Turn == turn {
			for _, l := range textLinks(m.Text) {
				add(l)
			}
		}
	}
	isPR := func(l Link) bool { return l.Kind == LinkPR }
	for i := len(messages) - 1; i >= 0 && !slices.ContainsFunc(links, isPR); i-- {
		for _, l := range textLinks(messages[i].Text) {
			if isPR(l) {
				add(l)
			}
		}
	}
	order := []string{LinkBlocker, linkPlan, LinkPR}
	slices.SortStableFunc(links, func(a, b Link) int { return slices.Index(order, a.Kind) - slices.Index(order, b.Kind) })
	return links
}
