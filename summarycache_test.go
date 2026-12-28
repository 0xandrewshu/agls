package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSummaryCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agls", "summaries.json")
	now := time.Now()
	agents := func() []summaryEntry {
		entries := testEntries()
		for i, id := range []string{"shop-1", "api-1", "new-1"} {
			entries[i].SessionID = id
		}
		return entries
	}
	run := func(entries []summaryEntry, at time.Time) (asked int) {
		t.Helper()
		c := loadSummaryCache(path, at)
		c.fill(entries)
		err := addSummaries(entries, func(request []byte) ([]aiSummary, error) {
			asked++
			return []aiSummary{{N: 1, Doing: "shop"}, {N: 2, Doing: "api", Asks: []aiAsk{{"answer", "it"}}}}, nil
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.add(entries, at)
		if err := c.save(at); err != nil {
			t.Fatal(err)
		}
		if entries[1].ai == nil || entries[1].ai.Doing != "api" || len(entries[1].asks()) != 1 || entries[2].ai != nil {
			t.Errorf("summaries: %+v, %+v", entries[1].ai, entries[2].ai)
		}
		return asked
	}
	if run(agents(), now) != 1 || run(agents(), now) != 0 {
		t.Error("the second run should use the cache")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file: %v, %v", info, err)
	}
	changed := agents()
	changed[1].messages = append(changed[1].messages, message{2, "agent", "Added.", ""})
	if run(changed, now) != 1 {
		t.Error("a changed conversation should be summarized again")
	}
	other := agents()
	other[0].Host, other[1].Host = "box", "box"
	if run(other, now) != 1 {
		t.Error("another machine's session isn't the same one")
	}

	// Use keeps a summary; a day without it doesn't.
	run(changed, now.Add(20*time.Hour))
	if n := len(loadSummaryCache(path, now.Add(30*time.Hour)).entries); n != 2 {
		t.Errorf("%d summaries left, want the 2 that were used", n)
	}
	c := loadSummaryCache(path, now.Add(45*time.Hour))
	if err := c.save(now); err != nil || len(c.entries) != 0 {
		t.Errorf("%d summaries left, %v", len(c.entries), err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the empty file stays: %v", err)
	}
	if err := c.save(now); err != nil {
		t.Errorf("nothing to remove: %v", err)
	}

	// Old by the time it's saved, and a file from a killed run.
	run(agents(), now)
	c = loadSummaryCache(path, now)
	killed, saving := filepath.Join(filepath.Dir(path), "summaries-1.tmp"), filepath.Join(filepath.Dir(path), "summaries-2.tmp")
	writeFile(t, killed, "{}")
	writeFile(t, saving, "{}")
	if err := os.Chtimes(killed, now, now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := c.save(now.Add(time.Minute)); err != nil || len(c.entries) != 2 {
		t.Errorf("%d summaries, %v", len(c.entries), err)
	}
	if _, err := os.Stat(killed); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the killed run's file stays: %v", err)
	}
	if _, err := os.Stat(saving); err != nil {
		t.Errorf("another run's new file: %v", err)
	}
	if err := c.save(now.Add(25 * time.Hour)); err != nil || len(c.entries) != 0 {
		t.Errorf("saved %d summaries that are too old, %v", len(c.entries), err)
	}

	// An earlier agls saves an entry without the fields it doesn't know, under the old name.
	writeFile(t, path, `{"local/api-1":{"input":"`+inputHash(agents()[1])+`","doing":"api","used_at_ms":`+
		strconv.FormatInt(now.UnixMilli(), 10)+`}}`)
	stale := agents()
	loadSummaryCache(path, now).fill(stale)
	if stale[1].ai != nil {
		t.Error("used an entry that another version wrote")
	}

	for _, broken := range []string{"oops", "null", "[]"} {
		writeFile(t, path, broken)
		if run(agents(), now) != 1 {
			t.Errorf("%s: should count as empty", broken)
		}
	}
}
