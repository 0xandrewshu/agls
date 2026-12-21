package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	// defaultReuseSeconds is short, as anything running as the user can use a
	// kept connection.
	defaultReuseSeconds = 120
	// maxSocketPath is the longest path macOS allows; Linux allows 4 more bytes.
	maxSocketPath = 103
	// socketNameLength is the longest name in the folder: %C is 40 characters,
	// the hash of the destination 8, and ssh adds 17 while it creates the socket.
	socketNameLength = 40 + 8 + 17
)

// socketFolder creates the folder for the sockets of kept connections. Whoever
// can open a socket can run commands on its machine, so it's private.
func socketFolder(configDir string) (string, error) {
	dir := filepath.Join(configDir, "ssh")
	if len(dir)+1+socketNameLength > maxSocketPath {
		return "", errors.New("the path " + dir + " is too long for SSH sockets")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700) //nolint:gosec // G302: a folder needs the execute bit
}

// reuseConnection has ssh leave its connection to t open in the background, and
// use the one an earlier run left. seconds applies to a connection it opens, not
// to one that's already there.
func reuseConnection(t target, sockets string, seconds int32) target {
	// %C covers the address, port and user, but in older versions of ssh not the
	// jump host, and machines behind different ones can share an address. So add
	// the destination as it was given.
	sum := sha256.Sum256([]byte(t.Dest))
	name := "%C" + hex.EncodeToString(sum[:4])
	// In quotes, as the folder may hold spaces, so escape what ssh unescapes.
	folder := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(sockets)
	t.Opts = append(slices.Clone(t.Opts),
		"-o", "ControlMaster=auto",
		"-o", `ControlPath="`+folder+"/"+name+`"`,
		"-o", "ControlPersist="+strconv.Itoa(int(seconds)),
		// Drop a connection that died, such as while this machine slept.
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=2",
	)
	return t
}
