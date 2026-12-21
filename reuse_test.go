package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReuseConnection(t *testing.T) {
	socket := func(dest target) string {
		opts := reuseConnection(dest, `/home/me/100% "a\b"/ssh`, 90).Opts
		i := slices.IndexFunc(opts, func(o string) bool { return strings.HasPrefix(o, "ControlPath=") })
		if i < 0 || !slices.Contains(opts, "ControlMaster=auto") || !slices.Contains(opts, "ControlPersist=90") {
			t.Fatalf("options %v don't keep the connection", opts)
		}
		return opts[i]
	}
	if got := socket(target{Dest: "a"}); !strings.HasPrefix(got, `ControlPath="/home/me/100%% \"a\\b\"/ssh/%C`) {
		t.Errorf("socket = %s", got)
	}
	// SSH aliases can have the same address behind two jump hosts.
	if socket(target{Dest: "vm1"}) == socket(target{Dest: "vm2"}) {
		t.Error("two destinations share a socket")
	}
}

func TestSocketFolder(t *testing.T) {
	// Not t.TempDir(): on macOS its path is too long for a socket.
	root, err := os.MkdirTemp("/tmp", "agls")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)                                            //nolint:errcheck // a temporary folder
	if err := os.Mkdir(filepath.Join(root, "ssh"), 0o755); err != nil { //nolint:gosec // G301: too open on purpose
		t.Fatal(err)
	}
	dir, err := socketFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("folder = %v, %v; want it private", info.Mode(), err)
	}
	if _, err := socketFolder("/" + strings.Repeat("x", 60)); err == nil {
		t.Error("accepted a path too long for a socket")
	}
}

func TestReuseSeconds(t *testing.T) {
	dir := t.TempDir()
	load := func(settings string) (int32, error) {
		writeFile(t, filepath.Join(dir, "config.toml"), "[network]\n"+settings)
		c, err := loadConfig(dir)
		return c.Network.ReuseSeconds, err
	}
	if got, err := load("reuse_connections = true"); got != 120 || err != nil {
		t.Errorf("default = %d, %v; want 120", got, err)
	}
	if got, err := load("reuse_connections_duration_seconds = 45"); got != 45 || err != nil {
		t.Errorf("set to 45 = %d, %v", got, err)
	}
	for _, bad := range []string{"0", "-5", "1.5", `"10m"`, "99999999999"} {
		if got, err := load("reuse_connections_duration_seconds = " + bad); err == nil {
			t.Errorf("accepted %s as %d", bad, got)
		}
	}
}
