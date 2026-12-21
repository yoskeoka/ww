//go:build !windows

package integration_test

import (
	"context"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/yoskeoka/ww/internal/testutil"
)

func TestInteractivePTYQuitSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: integration test")
	}
	t.Parallel()

	repo := setupRepo(t)
	session := startInteractivePTY(t, repo, "dumb")

	sendInteractivePTYKeys(t, session, "Select action", "4\r")

	stdout, stderr, err := session.Wait(5 * time.Second)
	if err != nil {
		t.Fatalf("ww i quit via PTY: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("ww i quit should not write stdout, got: %q", stdout)
	}
	if !strings.Contains(stderr, "Interactive mode") {
		t.Fatalf("PTY output should include interactive overview, got:\n%s", stderr)
	}
}

func TestInteractivePTYListOpenSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: integration test")
	}
	t.Parallel()

	repo := setupRepo(t)
	writeConfig(t, repo, `default_base = "main"`)
	if _, err := runWW(t, repo, "create", "feat/pty-open"); err != nil {
		t.Fatal(err)
	}

	session := startInteractivePTY(t, repo, "dumb")
	sendInteractivePTYKeys(t, session, "Select action", "2\r")
	sendInteractivePTYKeys(t, session, "Filter worktrees", "\r")
	sendInteractivePTYKeys(t, session, "Select worktree", "2\r")
	sendInteractivePTYKeys(t, session, "Selected worktree", "1\r")

	stdout, stderr, err := session.Wait(5 * time.Second)
	if err != nil {
		t.Fatalf("ww i list -> open via PTY: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	wantPath := path.Join(path.Dir(repo), "myrepo@feat-pty-open")
	if stdout != wantPath+"\n" {
		t.Fatalf("ww i open stdout = %q, want %q\nstderr:\n%s", stdout, wantPath+"\n", stderr)
	}
}

func TestInteractivePTYRenderedQuit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: integration test")
	}
	t.Parallel()

	for _, tc := range []struct {
		name string
		keys string
	}{
		{name: "menu", keys: "k\r"},
		{name: "q", keys: "q"},
		{name: "ctrl-c", keys: "\x03"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := startInteractivePTY(t, setupRepo(t), "xterm-256color")
			sendInteractivePTYKeys(t, session, "Select action", tc.keys)

			stdout, stderr, err := session.Wait(5 * time.Second)
			if err != nil || stdout != "" {
				t.Fatalf("ww i quit: err = %v, stdout = %q, want successful exit with empty stdout\nstderr:\n%s", err, stdout, stderr)
			}
		})
	}
}

func TestInteractivePTYRenderedFilterOpen(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: integration test")
	}
	t.Parallel()

	repo := setupRepo(t)
	writeConfig(t, repo, `default_base = "main"`)
	for _, branch := range []string{"feat/pty-first", "feat/pty-target"} {
		if _, err := runWW(t, repo, "create", branch); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name string
		keys string
	}{
		{name: "typed", keys: "pty-target"},
		{name: "pasted", keys: "\x1b[200~pty-target\x1b[201~"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := startInteractivePTY(t, repo, "xterm-256color")
			navigateInteractivePTYToWorktree(t, session, tc.keys)
			sendInteractivePTYKeys(t, session, "Selected worktree", "\r")

			stdout, stderr, err := session.Wait(5 * time.Second)
			want := path.Join(path.Dir(repo), "myrepo@feat-pty-target") + "\n"
			if err != nil || stdout != want {
				t.Fatalf("ww i open: err = %v, stdout = %q, want successful exit with %q\nstderr:\n%s", err, stdout, want, stderr)
			}
		})
	}
}

func TestInteractivePTYRenderedCancelRemove(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: integration test")
	}
	t.Parallel()

	repo := setupRepo(t)
	writeConfig(t, repo, `default_base = "main"`)
	if _, err := runWW(t, repo, "create", "feat/pty-target"); err != nil {
		t.Fatal(err)
	}
	target := path.Join(path.Dir(repo), "myrepo@feat-pty-target")

	session := startInteractivePTY(t, repo, "xterm-256color")
	navigateInteractivePTYToWorktree(t, session, "pty-target")
	sendInteractivePTYKeys(t, session, "Selected worktree", "\x1b[B\r")
	sendInteractivePTYKeys(t, session, "Remove feat/pty-target?", "\r")
	sendInteractivePTYKeys(t, session, "Filter worktrees", "q")

	stdout, stderr, err := session.Wait(5 * time.Second)
	if err != nil || stdout != "" {
		t.Fatalf("ww i cancel remove: err = %v, stdout = %q, want successful exit with empty stdout\nstderr:\n%s", err, stdout, stderr)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("cancelling remove should preserve %s: %v", target, err)
	}
}

func navigateInteractivePTYToWorktree(t *testing.T, session *testutil.PTYSession, filterKeys string) {
	t.Helper()
	sendInteractivePTYKeys(t, session, "Select action", "\x1b[B\r")
	sendInteractivePTYKeys(t, session, "Filter worktrees", "\r")
	sendInteractivePTYKeys(t, session, "Select worktree", "/")
	sendInteractivePTYKeys(t, session, "set filter", filterKeys+"\r")
}

func sendInteractivePTYKeys(t *testing.T, session *testutil.PTYSession, checkpoint, keys string) {
	t.Helper()
	if err := session.WaitForOutput(checkpoint, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := session.WriteKeys(keys); err != nil {
		t.Fatal(err)
	}
}

func startInteractivePTY(t *testing.T, repo, term string) *testutil.PTYSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	session, err := globalEnv.RunWWPTY(ctx, repo, term, "i")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		session.Close(time.Second)
	})
	return session
}
