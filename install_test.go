package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeArchive is a release archive holding an agls that's only text.
func fakeArchive(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "agls", Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestInstallFromAnotherRepo runs install.sh against a fake GitHub where each repo has a build of
// its own: an rc comes from AGLS_RC_REPO, a dev build from AGLS_DEV_REPO, and a release only from AGLS_REPO.
func TestInstallFromAnotherRepo(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("install.sh is for Linux and macOS")
	}
	name := fmt.Sprintf("agls_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	builds := []struct{ repo, tag, content string }{
		{"acme/agls", "v0.2.0", "release"},
		{"acme/agls-dev", "v0.3.0-rc.1", "rc from agls-dev"},
		{"acme/agls-dev", "v0.3.0-dev.2", "dev from agls-dev"},
		{"acme/agls", "v0.3.0-rc.1", "rc from agls"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GITHUB_API_URL isn't GitHub, so no token may come here, also when one is set.
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("a token was sent to GITHUB_API_URL: %s", r.URL.Path)
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		for i, b := range builds {
			archive := fakeArchive(t, b.content)
			base := "/repos/" + b.repo + "/releases"
			sums, arch := fmt.Sprintf("%s/assets/%d", base, 10*i+1), fmt.Sprintf("%s/assets/%d", base, 10*i+2)
			switch strings.ToLower(r.URL.Path) { // GitHub ignores case in names
			case base + "/tags/" + b.tag:
				_, _ = fmt.Fprintf(w, `{"tag_name": %q, "assets": [{"url": "x%s", "name": "checksums.txt"}, {"url": "x%s", "name": %q}]}`,
					b.tag, sums, arch, name)
				return
			case sums:
				_, _ = fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(archive), name)
				return
			case arch:
				_, _ = w.Write(archive)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	run := func(env ...string) (string, string, error) {
		dir := t.TempDir()
		cmd := exec.Command("sh", "utils/release/external/install.sh")
		cmd.Env = append([]string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "AGLS_INSTALL_DIR=" + dir,
			"GITHUB_API_URL=" + srv.URL, "AGLS_REPO=acme/agls",
		}, env...)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		got, _ := os.ReadFile(filepath.Join(dir, "agls"))
		return string(got), out.String(), err
	}

	for _, c := range []struct {
		env  []string
		want string
	}{
		{[]string{"AGLS_VERSION=v0.2.0", "AGLS_RC_REPO=acme/agls-dev"}, "release"},
		{[]string{"AGLS_VERSION=v0.3.0-rc.1", "AGLS_RC_REPO=acme/agls-dev", "GH_TOKEN=x"}, "rc from agls-dev"},
		{[]string{"AGLS_VERSION=v0.3.0-rc.1", "AGLS_DEV_REPO=acme/agls-dev"}, "rc from agls"},
		{[]string{"AGLS_VERSION=v0.3.0-dev.2", "AGLS_DEV_REPO=Acme/Agls-dev", "GITHUB_TOKEN=x"}, "dev from agls-dev"},
	} {
		got, out, err := run(c.env...)
		if err != nil || got != c.want {
			t.Errorf("%v: installed %q, want %q (%v)\n%s", c.env, got, c.want, err, out)
		}
	}

	// Another repo needs a token. gh isn't asked here: GITHUB_API_URL isn't GitHub.
	_, out, err := run("AGLS_VERSION=v0.3.0-rc.1", "AGLS_RC_REPO=acme/agls-dev")
	if err == nil || !strings.Contains(out, "acme/agls-dev is read with a token") {
		t.Errorf("without a token: %v\n%s", err, out)
	}
	for _, bad := range []string{"acme", "acme/agls/x", "../x", ".acme/x", "-acme/x", "acme/.."} {
		_, out, err := run("AGLS_VERSION=v0.3.0-rc.1", "AGLS_RC_REPO="+bad, "GH_TOKEN=x")
		if err == nil || !strings.Contains(out, "must look like OWNER/NAME") {
			t.Errorf("AGLS_RC_REPO=%s: %v\n%s", bad, err, out)
		}
	}
}
