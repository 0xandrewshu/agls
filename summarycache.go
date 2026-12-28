package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// summaryCacheAge is how long a summary is kept after its last use.
const summaryCacheAge = 24 * time.Hour

// summaryCache holds the model's summaries between runs, so that an agent is
// summarized again only once there is something new to say.
type summaryCache struct {
	path    string
	entries map[string]cachedSummary // by cacheKey
}

// An agls with other fields drops the ones it doesn't know when it saves the file.
// So the hash gets a new name whenever the fields change, and neither version
// takes an entry that the other rewrote.
type cachedSummary struct {
	Input    string      `json:"input_v5"` // what the model was sent, hashed
	Doing    string      `json:"doing"`
	Asks     []aiAsk     `json:"asks"`
	Effort   string      `json:"effort"`
	Jobs     []jobAbout  `json:"jobs,omitempty"`
	Links    []linkAbout `json:"links,omitempty"`
	UsedAtMS int64       `json:"used_at_ms"`
}

func summaryCachePath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agls", "summaries.json"), nil
}

// loadSummaryCache leaves out summaries that are too old. A file that can't be
// read counts as empty: it only costs asking the model again.
func loadSummaryCache(path string, now time.Time) *summaryCache {
	c := &summaryCache{path: path, entries: map[string]cachedSummary{}}
	data, err := os.ReadFile(path) //nolint:gosec // G304: agls's own cache folder
	if err != nil || json.Unmarshal(data, &c.entries) != nil || c.entries == nil {
		c.entries = map[string]cachedSummary{}
	}
	c.expire(now)
	return c
}

func (c *summaryCache) expire(now time.Time) {
	for key, s := range c.entries {
		if now.Sub(time.UnixMilli(s.UsedAtMS)) > summaryCacheAge {
			delete(c.entries, key)
		}
	}
}

func cacheKey(e summaryEntry) string { return e.Host + "/" + e.SessionID }

// inputHash changes with anything that the summary depends on.
func inputHash(e summaryEntry) string {
	data, err := json.Marshal([]any{summaryModel, summaryPrompt, summarySchema, newAgentInput(0, e)})
	if err != nil {
		return "" // never reused
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fill sets the summaries of agents that haven't changed since they were made.
func (c *summaryCache) fill(entries []summaryEntry) {
	for i, e := range entries {
		s, ok := c.entries[cacheKey(e)]
		if ok && len(e.messages) > 0 && s.Input != "" && s.Input == inputHash(e) {
			entries[i].ai = &aiSummary{N: i + 1, Doing: s.Doing, Asks: s.Asks, Effort: s.Effort, Jobs: s.Jobs, Links: s.Links}
		}
	}
}

// add takes the agents' summaries, each replacing the session's earlier one.
func (c *summaryCache) add(entries []summaryEntry, now time.Time) {
	for _, e := range entries {
		if e.ai != nil && e.SessionID != "" {
			c.entries[cacheKey(e)] = cachedSummary{inputHash(e), e.ai.Doing, e.ai.Asks, e.ai.Effort, e.ai.Jobs, e.ai.Links, now.UnixMilli()}
		}
	}
}

// save replaces the file, or removes it if there is nothing to keep. Only this
// user can read it. Of two runs at once, the last one's file stays.
func (c *summaryCache) save(now time.Time) error {
	c.expire(now) // some may have become too old since loading
	// A run that was killed while saving leaves its file. A new one can be in use.
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(c.path), "summaries-*.tmp"))
	for _, file := range left {
		if info, err := os.Lstat(file); err == nil && now.Sub(info.ModTime()) > summaryCacheAge {
			_ = os.Remove(file) // the next run tries again
		}
	}
	if len(c.entries) == 0 {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(c.entries)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "summaries-*.tmp") // readable only by this user
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(file.Name(), c.path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}
