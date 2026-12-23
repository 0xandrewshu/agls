package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilter(t *testing.T) {
	sessions := []Session{
		{PID: 1, Status: "busy", Model: "model-a", Host: "box"},
		{PID: 2, Status: "idle"},
	}
	for expr, want := range map[string][]int{
		"":                                      {1, 2},
		`.status == "busy"`:                     {1},
		`select(.status == "idle")`:             {2},
		`.host == "box" and .pid < 2`:           {1},
		`(.model // "") | startswith("model-")`: {1},
		`.model`:                                {1}, // absent is null
		`empty`:                                 {},
	} {
		f, err := newFilter(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		got, err := applyFilter(f, sessions)
		if err != nil || len(got) != len(want) {
			t.Errorf("%s: got %+v, %v; want PIDs %v", expr, got, err, want)
			continue
		}
		for i := range got {
			if got[i].PID != want[i] {
				t.Errorf("%s: got PID %d, want %d", expr, got[i].PID, want[i])
			}
		}
	}
	for _, bad := range []string{`.status ==`, `nosuchfunction`} {
		if _, err := newFilter(bad); err == nil {
			t.Errorf("%s compiled", bad)
		}
	}
	f, err := newFilter(`.model | startswith("m")`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyFilter(f, sessions); err == nil {
		t.Error("an error on a missing field was swallowed")
	}
}

func TestCurrentDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, link := filepath.Join(root, "app"), filepath.Join(root, "link")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	sessions := []Session{
		{PID: 1, CWD: dir},
		{PID: 2, CWD: filepath.Join(dir, "sub")},
		{PID: 3, CWD: dir + "2"},
		{PID: 4, CWD: root},
		{PID: 5},
	}
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(before) })
	for _, from := range []string{dir, link} {
		if err := os.Chdir(from); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PWD", from) // as a shell does, which keeps the symlink's name
		dirs, err := currentDirs()
		if err != nil {
			t.Fatal(err)
		}
		got := inDirs(dirs, sessions, func(s Session) string { return s.CWD })
		if len(got) != 1 || got[0].PID != 1 {
			t.Errorf("from %s: got %+v, want only PID 1", from, got)
		}
	}
}
