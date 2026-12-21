package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParseWorktreeList(t *testing.T) {
	input := `worktree /home/user/myrepo
HEAD abc1234def5678901234567890123456789012
branch refs/heads/main

worktree /home/user/myrepo@feat-auth
HEAD def5678abc1234901234567890123456789012
branch refs/heads/feat/auth

`
	entries := parseWorktreeList(input)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	if entries[0].Path != "/home/user/myrepo" {
		t.Errorf("entry[0].Path = %q, want /home/user/myrepo", entries[0].Path)
	}
	if entries[0].Branch != "main" {
		t.Errorf("entry[0].Branch = %q, want main", entries[0].Branch)
	}
	if entries[0].Head != "abc1234" {
		t.Errorf("entry[0].Head = %q, want abc1234", entries[0].Head)
	}
	if !entries[0].Main {
		t.Error("entry[0].Main should be true (first entry is main worktree)")
	}

	if entries[1].Branch != "feat/auth" {
		t.Errorf("entry[1].Branch = %q, want feat/auth", entries[1].Branch)
	}
	if entries[1].Main {
		t.Error("entry[1].Main should be false")
	}
}

func TestParseWorktreeListBare(t *testing.T) {
	input := `worktree /home/user/myrepo.git
bare

`
	entries := parseWorktreeList(input)
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if !entries[0].Bare {
		t.Error("expected bare = true")
	}
}

func TestIsWorktreeRemoveSubmoduleError(t *testing.T) {
	err := errors.New("git worktree remove --force /tmp/repo@feat: exit status 128\nfatal: working trees containing submodules cannot be moved or removed")
	if !IsWorktreeRemoveSubmoduleError(err) {
		t.Fatal("expected submodule worktree remove failure to be recognized")
	}

	otherErr := errors.New("git worktree remove /tmp/repo@feat: exit status 128\nfatal: '/tmp/repo@feat' contains modified or untracked files")
	if IsWorktreeRemoveSubmoduleError(otherErr) {
		t.Fatal("dirty worktree failure should not be recognized as a submodule failure")
	}

	if IsWorktreeRemoveSubmoduleError(nil) {
		t.Fatal("nil error should not be recognized as a submodule failure")
	}
}

func TestMergedBranches(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("checkout", "-b", "feat/merged"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "merged.txt", "merged\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: merged branch"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("merge", "--ff-only", "feat/merged"); err != nil {
		t.Fatal(err)
	}

	branches, err := runner.MergedBranches("main")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(branches, "feat/merged") {
		t.Fatalf("MergedBranches did not include feat/merged: %v", branches)
	}
}

// TestMergedBranchesWorktreePrefix verifies that MergedBranches strips the "+"
// prefix that git uses when a branch is currently checked out in another worktree.
func TestMergedBranchesWorktreePrefix(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	// Create and merge feat/wt-merged
	if _, err := runner.Run("checkout", "-b", "feat/wt-merged"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "wt-merged.txt", "wt-merged\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: wt-merged"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("merge", "--ff-only", "feat/wt-merged"); err != nil {
		t.Fatal(err)
	}

	// Create a sibling worktree that checks out feat/wt-merged, causing git to
	// display it as "+ feat/wt-merged" in branch listings.
	sibling := t.TempDir()
	if _, err := runner.Run("worktree", "add", sibling, "feat/wt-merged"); err != nil {
		t.Fatal(err)
	}

	branches, err := runner.MergedBranches("main")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(branches, "feat/wt-merged") {
		t.Fatalf("MergedBranches did not include feat/wt-merged (got %v); '+' prefix may not be stripped", branches)
	}
}

func TestPatchEquivalentBranches(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("checkout", "-b", "feat/squash"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "squash-1.txt", "squash one\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: squash source 1"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "squash-2.txt", "squash two\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: squash source 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("-c", "merge.ff=true", "merge", "--squash", "feat/squash"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: squash merged"); err != nil {
		t.Fatal(err)
	}

	if _, err := runner.Run("checkout", "-b", "feat/rebased"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "rebased.txt", "rebased\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: rebased source"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "rebase-base.txt", "base shift\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "chore: rebase base shift"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("cherry-pick", "feat/rebased"); err != nil {
		t.Fatal(err)
	}

	if _, err := runner.Run("checkout", "-b", "feat/partial"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "partial.txt", "integrated\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: partial integrated"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("cherry-pick", "feat/partial"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "feat/partial"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "partial-extra.txt", "pending\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: partial pending"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "main"); err != nil {
		t.Fatal(err)
	}

	branches, err := runner.PatchEquivalentBranches("main", []string{"feat/squash", "feat/rebased", "feat/partial"})
	if err != nil {
		t.Fatal(err)
	}
	if !contains(branches, "feat/squash") {
		t.Fatalf("PatchEquivalentBranches did not include feat/squash: %v", branches)
	}
	if !contains(branches, "feat/rebased") {
		t.Fatalf("PatchEquivalentBranches did not include feat/rebased: %v", branches)
	}
	if contains(branches, "feat/partial") {
		t.Fatalf("PatchEquivalentBranches should exclude feat/partial with extra work: %v", branches)
	}
}

func TestPatchEquivalentBranchesCachesBasePatchIDsByMergeBase(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}
	run := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	commitBranch := func(branch, stem string) {
		t.Helper()
		run("checkout", "-b", branch)
		for i := 1; i <= 2; i++ {
			file := fmt.Sprintf("%s-%d.txt", stem, i)
			writeGitFile(t, repo, file, fmt.Sprintf("%s change %d\n", stem, i))
			run("add", file)
			run("commit", "-m", file)
		}
		run("checkout", "main")
	}
	squashMerge := func(branch string) {
		t.Helper()
		run("-c", "merge.ff=true", "merge", "--squash", branch)
		run("commit", "-m", "squash "+branch)
	}

	// The first two branches share a merge-base. The other two fork after an
	// equivalent patch has entered and left main, so that patch cannot count
	// toward their integration.
	commitBranch("feat/squash-one", "one")
	commitBranch("feat/squash-two", "two")
	squashMerge("feat/squash-one")
	firstSquash := run("rev-parse", "HEAD")
	squashMerge("feat/squash-two")
	run("revert", "--no-edit", firstSquash)
	commitBranch("feat/out-of-range", "one")
	commitBranch("feat/squash-three", "three")
	squashMerge("feat/squash-three")

	var history strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&history, "commit refs/heads/main\ncommitter Test <test@example.com> %d +0000\ndata 7\nfiller\n", 1700000000+i)
		if i == 0 {
			fmt.Fprintln(&history, "from refs/heads/main^0")
		}
		content := strconv.Itoa(i)
		fmt.Fprintf(&history, "M 100644 inline filler.txt\ndata %d\n%s\n\n", len(content), content)
	}
	if _, err := runner.runWithInput([]string{"fast-import"}, history.String(), false); err != nil {
		t.Fatal(err)
	}

	logPath := filepath.Join(t.TempDir(), "git-commands.log")
	gitBin := filepath.Join(t.TempDir(), "recording-git")
	escapedLogPath := strings.ReplaceAll(logPath, "'", "'\\''")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + escapedLogPath + "'\nexec git \"$@\"\n"
	if err := os.WriteFile(gitBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runner.GitBin = gitBin
	want := []string{"feat/squash-one", "feat/squash-two", "feat/squash-three"}
	candidates := append(slices.Clone(want), "feat/out-of-range")
	branches, err := runner.PatchEquivalentBranches("main", candidates)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(branches, want) {
		t.Fatalf("PatchEquivalentBranches = %v, want %v", branches, want)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]int{"rev-list ": 2, "show --stdin ": 1, "patch-id ": 5} {
		if got := strings.Count(string(log), command); got != want {
			t.Errorf("%s calls = %d, want %d\n%s", command, got, want, log)
		}
	}
}

func TestBasePatchIDsMatchSingleCommitPatches(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}
	run := func(args ...string) string {
		t.Helper()
		out, err := runner.Run(args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	writeGitFile(t, repo, "conflict.txt", "common\n")
	writeGitFile(t, repo, "other-conflict.txt", "another common\n")
	run("add", ".")
	run("commit", "-m", "common content")
	start := run("rev-parse", "HEAD")
	run("checkout", "-b", "side")
	writeGitFile(t, repo, "conflict.txt", "side\n")
	writeGitFile(t, repo, "other-conflict.txt", "another side\n")
	run("commit", "-am", "side edit")
	run("checkout", "main")
	writeGitFile(t, repo, "conflict.txt", "main\n")
	writeGitFile(t, repo, "other-conflict.txt", "another main\n")
	run("commit", "-am", "main edit")
	if _, err := runner.Run("-c", "merge.ff=true", "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}
	writeGitFile(t, repo, "conflict.txt", "resolved\n")
	writeGitFile(t, repo, "other-conflict.txt", "another resolved\n")
	run("add", ".")
	run("commit", "-m", "resolve merge")
	writeGitFile(t, repo, "binary", "\x00one\x00")
	writeGitFile(t, repo, "text", "text alongside binary\n")
	run("add", ".")
	run("commit", "-m", "binary and text")
	run("mv", "text", "renamed")
	run("commit", "-m", "rename")
	run("commit", "--allow-empty", "-m", "empty")
	writeGitFile(t, repo, "binary", "\x00two\x00")
	run("commit", "-am", "binary only")
	writeGitFile(t, repo, "text", "text after binary\n")
	run("add", ".")
	run("commit", "-m", "text after binary")

	state := &patchEquivalenceState{
		basePatchIDs:   make(map[string]map[string]struct{}),
		commitPatchIDs: make(map[string]string),
	}
	got, err := runner.basePatchIDs("main", start, state)
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]struct{})
	for _, commit := range strings.Fields(run("rev-list", start+"..main")) {
		patch, err := runner.diffPatchID("show", "--format=", "--patch", commit)
		if err != nil {
			t.Fatal(err)
		}
		if patch != "" {
			want[patch] = struct{}{}
			if _, ok := got[patch]; !ok {
				t.Errorf("missing patch %s for %s", patch, commit)
			}
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestBasePatchIDsDiscardsPartialResults(t *testing.T) {
	for _, command := range []string{"show", "patch-id"} {
		t.Run(command, func(t *testing.T) {
			repo := setupGitRepo(t)
			runner := &Runner{Dir: repo}
			start, err := runner.Run("rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			writeGitFile(t, repo, "change", "base change\n")
			if _, err := runner.Run("add", "."); err != nil {
				t.Fatal(err)
			}
			if _, err := runner.Run("commit", "-m", "change"); err != nil {
				t.Fatal(err)
			}
			gitBin := filepath.Join(t.TempDir(), "failing-git")
			script := fmt.Sprintf(`#!/bin/sh
git "$@" || exit
if [ "$1" = %s ]; then
  echo "injected failure after output" >&2
  exit 1
fi
`, command)
			if err := os.WriteFile(gitBin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			runner.GitBin = gitBin
			state := &patchEquivalenceState{
				basePatchIDs:   make(map[string]map[string]struct{}),
				commitPatchIDs: make(map[string]string),
			}
			got, err := runner.basePatchIDs("main", start, state)
			if got != nil || err == nil || !strings.Contains(err.Error(), "injected failure after output") {
				t.Fatalf("basePatchIDs = %v, %v, want failure without IDs", got, err)
			}
			if len(state.basePatchIDs) != 0 || len(state.commitPatchIDs) != 0 {
				t.Fatalf("partial IDs were cached: %+v", state)
			}
		})
	}
}

func TestBranchRemote(t *testing.T) {
	repo, remote := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("checkout", "-b", "feat/pushed"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, repo, "pushed.txt", "pushed\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "feat: pushed branch"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("push", "-u", "origin", "feat/pushed"); err != nil {
		t.Fatal(err)
	}

	remoteName, err := runner.BranchRemote("feat/pushed")
	if err != nil {
		t.Fatal(err)
	}
	if remoteName != "origin" {
		t.Fatalf("BranchRemote(feat/pushed) = %q, want origin", remoteName)
	}

	exists, err := runner.RemoteBranchExists("origin", "feat/pushed")
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatalf("expected origin/feat/pushed to exist in %s", remote)
	}

	if _, err := runner.Run("push", "origin", ":feat/pushed"); err != nil {
		t.Fatal(err)
	}
	exists, err = runner.RemoteBranchExists("origin", "feat/pushed")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("expected origin/feat/pushed to be deleted")
	}
}

func TestRemoteURLsReturnsAllConfiguredFetchValues(t *testing.T) {
	repo, remote := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}
	second := filepath.Join(t.TempDir(), "mirror.git")
	if _, err := runner.Run("remote", "set-url", "--add", "origin", second); err != nil {
		t.Fatal(err)
	}

	urls, err := runner.RemoteURLs("origin")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{remote, second}
	if len(urls) != len(want) {
		t.Fatalf("RemoteURLs(origin) = %v, want %v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Fatalf("RemoteURLs(origin)[%d] = %q, want %q", i, urls[i], want[i])
		}
	}
}

func TestListRemoteBranchesPreservesBranchNamesAndReportsFailures(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}
	branch := "release/v1.2.3_with-dots"
	if _, err := runner.Run("branch", branch); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("push", "origin", branch); err != nil {
		t.Fatal(err)
	}

	branches, err := runner.ListRemoteBranches("origin")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := branches[branch]; !ok {
		t.Fatalf("ListRemoteBranches(origin) omitted %q: %v", branch, branches)
	}
	if _, err := runner.ListRemoteBranches("missing"); err == nil {
		t.Fatal("ListRemoteBranches(missing) error = nil, want live query failure")
	}
}

func TestBranchRemoteMissingTracking(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	remoteName, err := runner.BranchRemote("main")
	if err != nil {
		t.Fatal(err)
	}
	if remoteName != "" {
		t.Fatalf("BranchRemote(main) = %q, want empty", remoteName)
	}
}

func TestBranchMergeRefMissingTracking(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	mergeRef, err := runner.BranchMergeRef("main")
	if err != nil {
		t.Fatal(err)
	}
	if mergeRef != "" {
		t.Fatalf("BranchMergeRef(main) = %q, want empty", mergeRef)
	}
}

func TestHeuristicDefaultBranchPrefersLocalMainTrackingOriginMain(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	ref, ok, err := runner.HeuristicDefaultBranch()
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("HeuristicDefaultBranch() = not found, want found")
	}
	if ref != "origin/main" {
		t.Fatalf("HeuristicDefaultBranch() = %q, want %q", ref, "origin/main")
	}
}

func TestHeuristicDefaultBranchFindsAnyLocalBranchTrackingOriginMain(t *testing.T) {
	repo, remote := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("checkout", "-b", "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("branch", "--set-upstream-to=origin/main", "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("checkout", "--detach"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("branch", "--unset-upstream", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("update-ref", "-d", "refs/remotes/origin/HEAD"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("remote", "set-url", "origin", remote); err != nil {
		t.Fatal(err)
	}

	ref, ok, err := runner.HeuristicDefaultBranch()
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("HeuristicDefaultBranch() = not found, want found")
	}
	if ref != "origin/main" {
		t.Fatalf("HeuristicDefaultBranch() = %q, want %q", ref, "origin/main")
	}
}

func TestHeuristicDefaultBranchFallsBackToRemoteHeadLookup(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("branch", "--unset-upstream", "main"); err != nil {
		t.Fatal(err)
	}

	ref, ok, err := runner.HeuristicDefaultBranch()
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("HeuristicDefaultBranch() = not found, want found")
	}
	if ref != "origin/main" {
		t.Fatalf("HeuristicDefaultBranch() = %q, want %q", ref, "origin/main")
	}
}

func TestHeuristicDefaultBranchRequiresLocalRemoteTrackingRef(t *testing.T) {
	repo, remote := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("branch", "--unset-upstream", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("update-ref", "-d", "refs/remotes/origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("update-ref", "-d", "refs/remotes/origin/HEAD"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("remote", "set-url", "origin", remote); err != nil {
		t.Fatal(err)
	}

	ref, ok, err := runner.HeuristicDefaultBranch()
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("HeuristicDefaultBranch() unexpectedly found %q without local remote-tracking ref", ref)
	}
	if ref != "" {
		t.Fatalf("HeuristicDefaultBranch() ref = %q, want empty", ref)
	}
}

func TestHeuristicDefaultBranchNotFound(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	ref, ok, err := runner.HeuristicDefaultBranch()
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("HeuristicDefaultBranch() unexpectedly found %q", ref)
	}
	if ref != "" {
		t.Fatalf("HeuristicDefaultBranch() ref = %q, want empty", ref)
	}
}

func TestBranchTrackingConfig(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("checkout", "-b", "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("branch", "--set-upstream-to=origin/main", "dev"); err != nil {
		t.Fatal(err)
	}

	tracking, err := runner.BranchTrackingConfig()
	if err != nil {
		t.Fatal(err)
	}
	if tracking["main"].Remote != "origin" {
		t.Fatalf("tracking[main].Remote = %q, want %q", tracking["main"].Remote, "origin")
	}
	if tracking["main"].MergeRef != "refs/heads/main" {
		t.Fatalf("tracking[main].MergeRef = %q, want %q", tracking["main"].MergeRef, "refs/heads/main")
	}
	if tracking["dev"].Remote != "origin" {
		t.Fatalf("tracking[dev].Remote = %q, want %q", tracking["dev"].Remote, "origin")
	}
	if tracking["dev"].MergeRef != "refs/heads/main" {
		t.Fatalf("tracking[dev].MergeRef = %q, want %q", tracking["dev"].MergeRef, "refs/heads/main")
	}
}

func TestBranchRemotesUsesOneNULDelimitedConfigQuery(t *testing.T) {
	callsPath := filepath.Join(t.TempDir(), "git-calls")
	gitBin := filepath.Join(t.TempDir(), "fake-git.sh")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
if [ "$1" = "config" ] && [ "$2" = "--null" ] && [ "$3" = "--get-regexp" ]; then
  printf 'branch.feat/one.remote\norigin\000branch.release/two.remote\nbackup\000branch.unrequested.remote\norigin\000'
  exit 0
fi
exit 1
`, callsPath)
	if err := os.WriteFile(gitBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	runner := &Runner{GitBin: gitBin}
	remotes, err := runner.BranchRemotes([]string{
		"feat/one",
		"release/two",
		"local-only",
		"configured-without-merge",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"feat/one": "origin", "release/two": "backup"}
	if len(remotes) != len(want) {
		t.Fatalf("BranchRemotes() = %#v, want %#v", remotes, want)
	}
	for branch, remote := range want {
		if remotes[branch] != remote {
			t.Fatalf("BranchRemotes()[%q] = %q, want %q", branch, remotes[branch], remote)
		}
	}

	calls, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(calls)); got != "config --null --get-regexp ^branch\\..*\\.remote$" {
		t.Fatalf("git invocation = %q, want one NUL-delimited remote query", got)
	}
}

func TestBranchRemotesParsesRealGitConfigOutput(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	runner := &Runner{Dir: repo}
	if _, err := runner.Run("branch", "feat/one"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("branch", "release/two"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("config", "branch.feat/one.remote", "origin"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("config", "branch.release/two.remote", "backup"); err != nil {
		t.Fatal(err)
	}

	remotes, err := runner.BranchRemotes([]string{"feat/one", "release/two", "local-only"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"feat/one": "origin", "release/two": "backup"}
	if len(remotes) != len(want) {
		t.Fatalf("BranchRemotes() = %#v, want %#v", remotes, want)
	}
	for branch, remote := range want {
		if remotes[branch] != remote {
			t.Fatalf("BranchRemotes()[%q] = %q, want %q", branch, remotes[branch], remote)
		}
	}
}

func TestRepoPathHelpersStandaloneRepo(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	topLevel, err := runner.TopLevelDir()
	if err != nil {
		t.Fatal(err)
	}
	if topLevel != repo {
		t.Fatalf("TopLevelDir() = %q, want %q", topLevel, repo)
	}

	gitDir, err := runner.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	if gitDir != filepath.Join(repo, ".git") {
		t.Fatalf("GitDir() = %q, want %q", gitDir, filepath.Join(repo, ".git"))
	}

	gitCommonDir, err := runner.GitCommonDir()
	if err != nil {
		t.Fatal(err)
	}
	if gitCommonDir != filepath.Join(repo, ".git") {
		t.Fatalf("GitCommonDir() = %q, want %q", gitCommonDir, filepath.Join(repo, ".git"))
	}
}

func TestRepoPathHelpersLinkedWorktree(t *testing.T) {
	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}

	if _, err := runner.Run("branch", "feat/worktree-paths"); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(t.TempDir(), "wt")
	if _, err := runner.Run("worktree", "add", worktree, "feat/worktree-paths"); err != nil {
		t.Fatal(err)
	}

	wtRunner := &Runner{Dir: worktree}
	topLevel, err := wtRunner.TopLevelDir()
	if err != nil {
		t.Fatal(err)
	}
	if topLevel != worktree {
		t.Fatalf("TopLevelDir() = %q, want %q", topLevel, worktree)
	}

	gitDir, err := wtRunner.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	gitCommonDir, err := wtRunner.GitCommonDir()
	if err != nil {
		t.Fatal(err)
	}
	if gitDir == gitCommonDir {
		t.Fatalf("linked worktree should not have gitDir == gitCommonDir (got %q)", gitDir)
	}
}

func setupGitRepo(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	runner := &Runner{Dir: dir}
	if _, err := runner.Run("init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("config", "user.name", "Test User"); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, dir, "README.md", "# repo\n")
	if _, err := runner.Run("add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("commit", "-m", "initial"); err != nil {
		t.Fatal(err)
	}
	return dir
}

func setupGitRepoWithRemote(t *testing.T) (string, string) {
	t.Helper()

	remote := filepath.Join(t.TempDir(), "remote.git")
	if _, err := (&Runner{Dir: t.TempDir()}).Run("init", "--bare", remote); err != nil {
		t.Fatal(err)
	}

	repo := setupGitRepo(t)
	runner := &Runner{Dir: repo}
	if _, err := runner.Run("remote", "add", "origin", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run("push", "-u", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	return repo, remote
}

func writeGitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestBranchRecoveryOperations(t *testing.T) {
	repo, _ := setupGitRepoWithRemote(t)
	r := &Runner{Dir: repo}
	oid, err := r.ResolveCommit("origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if len(oid) != 40 && len(oid) != 64 {
		t.Fatalf("not a complete OID: %q", oid)
	}
	configPath := filepath.Join(repo, ".git", "config")
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	lock := configPath + ".lock"
	if err := os.WriteFile(lock, []byte("preserve lock"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.BranchCreateNoTrack("topic/recover", oid); err != nil {
		t.Fatal(err)
	}
	got, sym, err := r.BranchRef("topic/recover")
	if err != nil || got != oid || sym != "" {
		t.Fatalf("BranchRef = %q %q %v", got, sym, err)
	}
	if err := r.BranchCreateNoTrack("topic/recover", oid); err == nil {
		t.Fatal("duplicate creation succeeded")
	}
	if err := r.BranchDeleteExpected("topic/recover", strings.Repeat("1", len(oid))); err == nil {
		t.Fatal("deleted with wrong expected OID")
	}
	if !r.BranchExists("topic/recover") {
		t.Fatal("mismatch removed branch")
	}
	if err := r.BranchDeleteExpected("topic/recover", oid); err != nil {
		t.Fatal(err)
	}
	got, _, err = r.BranchRef("topic/recover")
	if err != nil || got != "" {
		t.Fatalf("missing ref = %q %v", got, err)
	}
	// Prefix matches must not be mistaken for the exact ref.
	if err := r.BranchCreateNoTrack("topic/recover/child", oid); err != nil {
		t.Fatal(err)
	}
	got, _, err = r.BranchRef("topic/recover")
	if err != nil || got != "" {
		t.Fatalf("prefix ref = %q %v", got, err)
	}
	if _, err := r.Run("symbolic-ref", "refs/heads/topic/symbolic", "refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	got, sym, err = r.BranchRef("topic/symbolic")
	if err != nil || got != oid || sym != "refs/heads/main" {
		t.Fatalf("symbolic ref = %q %q %v", got, sym, err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(after) != string(before) {
		t.Fatal("config changed", err)
	}
	data, err := os.ReadFile(lock)
	if err != nil || string(data) != "preserve lock" {
		t.Fatal("lock changed", err)
	}
	if _, err := r.ResolveCommit("missing"); err == nil {
		t.Fatal("missing commit resolved")
	}
	r.GitBin = filepath.Join(t.TempDir(), "missing-git")
	if _, _, err := r.BranchRef("topic/recover"); err == nil {
		t.Fatal("lookup error treated as absence")
	}
}

func TestWorktreeListDecodesQuotedPaths(t *testing.T) {
	repo := setupGitRepo(t)
	r := &Runner{Dir: repo}
	target := filepath.Join(t.TempDir(), "quote\" tab\t unicode-é")
	if _, err := r.Run("worktree", "add", "--detach", target, "main"); err != nil {
		t.Fatal(err)
	}
	entries, err := r.WorktreeList()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.Path == resolved {
			found = true
		}
	}
	if !found {
		t.Fatalf("decoded target %q missing in %#v", resolved, entries)
	}
}

func TestWorktreeListQuotedRecordAndMalformedOutput(t *testing.T) {
	target := "/tmp/quote\" tab\t newline\n unicode-é"
	for _, malformed := range []bool{false, true} {
		t.Run(fmt.Sprint(malformed), func(t *testing.T) {
			output := "worktree " + strconv.Quote(target) + "\nHEAD " + strings.Repeat("1", 40) + "\ndetached\n\n"
			if malformed {
				output = "worktree /tmp/truncated\nunknown continuation\n\n"
			}
			quoted := "'" + strings.ReplaceAll(output, "'", "'\"'\"'") + "'"
			script := filepath.Join(t.TempDir(), "git")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' "+quoted+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			r := &Runner{GitBin: script}
			entries, err := r.WorktreeList()
			if malformed {
				if err == nil {
					t.Fatal("malformed output treated as known state", entries)
				}
			} else if err != nil || len(entries) != 1 || entries[0].Path != target {
				t.Fatalf("quoted path not preserved: %#v %v", entries, err)
			}
		})
	}
}

func TestWorktreeListRawNewlineNeverTruncatesSuccessfully(t *testing.T) {
	repo := setupGitRepo(t)
	r := &Runner{Dir: repo}
	target := filepath.Join(t.TempDir(), "newline\ncontinuation")
	if _, err := r.Run("worktree", "add", "--detach", target, "main"); err != nil {
		t.Fatal(err)
	}
	entries, err := r.WorktreeList()
	if err != nil {
		if !strings.Contains(err.Error(), "cannot parse worktree listing") {
			t.Fatal(err)
		}
		return // Legacy Git output is ambiguous: callers must preserve unknown state.
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Path == resolved {
			return
		}
	}
	t.Fatalf("worktree listing silently lost newline path: %#v", entries)
}
