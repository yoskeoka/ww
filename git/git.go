package git

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var heuristicDefaultBranchCandidates = []string{"main", "master"}

const worktreeRemoveSubmoduleFailure = "working trees containing submodules cannot be moved or removed"

// Runner executes git commands by shelling out to the git binary.
type Runner struct {
	GitBin string // path to git binary, defaults to "git"
	Dir    string // working directory for git commands
}

// WorktreeEntry represents a single git worktree.
type WorktreeEntry struct {
	Commit string // full HEAD object ID for snapshot timestamp lookup
	Path   string
	Head   string
	Branch string
	Bare   bool
	Main   bool // true for the main working tree (first entry from git)
}

type BranchTracking struct {
	Remote   string
	MergeRef string
}

func (r *Runner) gitBin() string {
	if r.GitBin != "" {
		return r.GitBin
	}
	return "git"
}

// Run executes a git command and returns stdout.
func (r *Runner) Run(args ...string) (string, error) {
	return r.run(args, false)
}

func (r *Runner) run(args []string, allowExitCode1 bool) (string, error) {
	return r.runWithInput(args, "", allowExitCode1)
}

func (r *Runner) command(args ...string) *exec.Cmd {
	cmd := exec.Command(r.gitBin(), args...)
	cmd.Dir = r.Dir
	return cmd
}

func (r *Runner) runWithInput(args []string, input string, allowExitCode1 bool) (string, error) {
	cmd := r.command(args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	return gitCommandOutput(cmd, allowExitCode1)
}

func gitCommandOutput(cmd *exec.Cmd, allowExitCode1 bool) (string, error) {
	out, err := cmd.Output()
	args := cmd.Args[1:]
	if err != nil {
		var pathErr *exec.Error
		if errors.As(err, &pathErr) {
			return "", fmt.Errorf("git not found in PATH: install git and try again")
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			if allowExitCode1 && exitErr.ExitCode() == 1 && len(exitErr.Stderr) == 0 {
				return "", nil
			}
			return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, string(exitErr.Stderr))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// WorktreeAdd creates a new worktree with a new branch from base.
func (r *Runner) WorktreeAdd(path, branch, base string) error {
	_, err := r.Run("worktree", "add", "-b", branch, path, base)
	return err
}

// ResolveCommit resolves a start point to its complete commit OID.
func (r *Runner) ResolveCommit(ref string) (string, error) {
	return r.Run("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

// BranchCreateNoTrack creates a branch without writing tracking configuration.
func (r *Runner) BranchCreateNoTrack(branch, oid string) error {
	_, err := r.Run("branch", "--no-track", branch, oid)
	return err
}

// BranchRef returns the complete OID and symbolic target of an exact local ref.
// An empty OID with no error means absence; lookup errors remain errors.
func (r *Runner) BranchRef(branch string) (oid, symbolic string, err error) {
	ref := "refs/heads/" + branch
	out, err := r.Run("for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)", ref)
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) == 3 && fields[0] == ref {
			return fields[1], fields[2], nil
		}
	}
	return "", "", nil
}

// BranchDeleteExpected deletes only the named ref at the expected complete OID.
// Callers must separately establish ownership, direct-ref status and non-use.
func (r *Runner) BranchDeleteExpected(branch, oid string) error {
	_, err := r.Run("update-ref", "--no-deref", "-d", "refs/heads/"+branch, oid)
	return err
}

// BranchUnsetUpstream removes any upstream configured for branch.
func (r *Runner) BranchUnsetUpstream(branch string) error {
	remote, err := r.BranchRemote(branch)
	if err != nil {
		return err
	}
	mergeRef, err := r.BranchMergeRef(branch)
	if err != nil {
		return err
	}
	if remote == "" && mergeRef == "" {
		return nil
	}
	_, err = r.Run("branch", "--unset-upstream", branch)
	return err
}

// WorktreeAddGuessRemote creates a worktree by asking Git to resolve a
// same-named remote branch.
func (r *Runner) WorktreeAddGuessRemote(path, branch string) error {
	_, err := r.Run("worktree", "add", "--guess-remote", path, branch)
	return err
}

// WorktreeAddExisting creates a worktree for an existing branch.
func (r *Runner) WorktreeAddExisting(path, branch string) error {
	_, err := r.Run("worktree", "add", path, branch)
	return err
}

// CheckSparseIsolation rejects legacy shared sparse settings before mutation.
func (r *Runner) CheckSparseIsolation() error {
	sparse, err := r.run([]string{"config", "--bool", "--get", "core.sparseCheckout"}, true)
	if err != nil {
		return err
	}
	extension, err := r.run([]string{"config", "--bool", "--get", "extensions.worktreeConfig"}, true)
	if err != nil {
		return err
	}
	if sparse == "true" && extension != "true" {
		return fmt.Errorf("shared sparse checkout cannot be safely isolated; configure worktree-specific Git settings before retrying")
	}
	return nil
}

// WorktreeAddWithoutCheckout registers a worktree without writing tracked files.
func (r *Runner) WorktreeAddWithoutCheckout(path, branch string, guess bool) error {
	args := []string{"worktree", "add", "--no-checkout"}
	if guess {
		args = append(args, "--guess-remote")
	}
	args = append(args, path, branch)
	_, err := r.Run(args...)
	return err
}

// RestrictedCheckout configures the new worktree before populating its index.
func (r *Runner) RestrictedCheckout(path string, excludes []string) error {
	w := &Runner{GitBin: r.GitBin, Dir: path}
	if _, err := w.Run("sparse-checkout", "init", "--no-cone"); err != nil {
		return fmt.Errorf("initializing sparse checkout: %w", err)
	}
	extension, err := w.run([]string{"config", "--bool", "--get", "extensions.worktreeConfig"}, true)
	if err != nil {
		return err
	}
	if extension != "true" {
		return fmt.Errorf("Git did not enable isolated worktree configuration")
	}
	if _, err := w.Run("config", "--worktree", "core.sparseCheckout", "true"); err != nil {
		return fmt.Errorf("enabling worktree sparse checkout: %w", err)
	}
	if _, err := w.Run("config", "--worktree", "core.sparseCheckoutCone", "false"); err != nil {
		return fmt.Errorf("selecting non-cone patterns: %w", err)
	}
	patterns := []string{"/*"}
	for _, p := range excludes {
		patterns = append(patterns, "!"+p)
	}
	if _, err := w.runWithInput([]string{"sparse-checkout", "set", "--stdin"}, strings.Join(patterns, "\n")+"\n", false); err != nil {
		return fmt.Errorf("setting sparse patterns: %w", err)
	}
	if _, err := w.Run("read-tree", "-mu", "HEAD"); err != nil {
		return fmt.Errorf("checking out files: %w", err)
	}
	return nil
}

// WorktreeList returns all worktrees using porcelain format.
func (r *Runner) WorktreeList() ([]WorktreeEntry, error) {
	out, err := r.Run("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	// Older Git can emit unescaped line breaks in paths. Reject malformed
	// records rather than using a truncated location for safety checks.
	for _, line := range strings.Split(out, "\n") {
		if line == "" || line == "bare" || line == "detached" ||
			line == "locked" || line == "prunable" ||
			strings.HasPrefix(line, "worktree ") || strings.HasPrefix(line, "HEAD ") ||
			strings.HasPrefix(line, "branch ") || strings.HasPrefix(line, "locked ") ||
			strings.HasPrefix(line, "prunable ") {
			continue
		}
		return nil, fmt.Errorf("cannot parse worktree listing: unexpected record %q", line)
	}
	entries := parseWorktreeList(out)
	for i := range entries {
		if strings.HasPrefix(entries[i].Path, "\"") {
			decoded, err := strconv.Unquote(entries[i].Path)
			if err != nil {
				return nil, fmt.Errorf("decoding worktree path %q: %w", entries[i].Path, err)
			}
			entries[i].Path = decoded
		}
	}
	return entries, nil
}

// WorktreeRoot returns the root of the current worktree.
func (r *Runner) WorktreeRoot() (string, error) {
	out, err := r.Run("rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.Abs(strings.TrimSpace(out))
}

// MergedBranches returns local branches merged into base.
func (r *Runner) MergedBranches(base string) ([]string, error) {
	out, err := r.Run("branch", "--merged", base)
	if err != nil {
		return nil, err
	}

	var branches []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "*+ ")
		line = strings.TrimSpace(line)
		if line != "" {
			branches = append(branches, line)
		}
	}
	return branches, nil
}

// PatchEquivalentBranches returns candidate branches whose branch-intended
// changes are already present in base even though the branch tip is not a
// direct ancestor of base (for example after rebase/cherry-pick, or after a
// typical squash merge that lands as a single commit on base).
func (r *Runner) PatchEquivalentBranches(base string, branches []string) ([]string, error) {
	state := patchEquivalenceState{
		basePatchIDs:   make(map[string]map[string]struct{}),
		commitPatchIDs: make(map[string]string),
	}
	integrated := make([]string, 0, len(branches))
	for _, branch := range branches {
		ok, err := r.branchPatchEquivalent(base, branch, &state)
		if err != nil {
			return nil, err
		}
		if ok {
			integrated = append(integrated, branch)
		}
	}
	return integrated, nil
}

// patchEquivalenceState contains only data valid for one PatchEquivalentBranches
// invocation. Repository refs can change between listings, so it must not outlive
// the current command.
type patchEquivalenceState struct {
	basePatchIDs   map[string]map[string]struct{}
	commitPatchIDs map[string]string
}

func (r *Runner) branchPatchEquivalent(base, branch string, state *patchEquivalenceState) (bool, error) {
	out, err := r.Run("cherry", base, branch)
	if err != nil {
		return false, fmt.Errorf("git cherry %s %s: %w", base, branch, err)
	}
	if cherryOutputFullyIntegrated(out) {
		return true, nil
	}
	return r.branchSquashEquivalent(base, branch, state)
}

func cherryOutputFullyIntegrated(output string) bool {
	sawCommit := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sawCommit = true
		switch line[0] {
		case '-':
			continue
		case '+':
			return false
		default:
			return false
		}
	}
	return sawCommit
}

func (r *Runner) branchSquashEquivalent(base, branch string, state *patchEquivalenceState) (bool, error) {
	mergeBase, err := r.Run("merge-base", base, branch)
	if err != nil {
		return false, fmt.Errorf("git merge-base %s %s: %w", base, branch, err)
	}

	branchPatchID, err := r.diffPatchID("diff", mergeBase, branch)
	if err != nil {
		return false, fmt.Errorf("branch aggregate patch-id for %s against %s: %w", branch, base, err)
	}
	if branchPatchID == "" {
		return false, nil
	}

	basePatchIDs, err := r.basePatchIDs(base, mergeBase, state)
	if err != nil {
		return false, fmt.Errorf("base patch-ids for %s while checking %s: %w", base, branch, err)
	}
	_, ok := basePatchIDs[branchPatchID]
	return ok, nil
}

func (r *Runner) basePatchIDs(base, mergeBase string, state *patchEquivalenceState) (map[string]struct{}, error) {
	if patchIDs, ok := state.basePatchIDs[mergeBase]; ok {
		return patchIDs, nil
	}

	commits, err := r.Run("rev-list", mergeBase+".."+base)
	if err != nil {
		return nil, fmt.Errorf("git rev-list %s..%s: %w", mergeBase, base, err)
	}
	commitsInRange := strings.Fields(commits)
	var pending []string
	for _, commit := range commitsInRange {
		if _, ok := state.commitPatchIDs[commit]; !ok {
			pending = append(pending, commit)
		}
	}
	if len(pending) != 0 {
		newIDs, err := r.commitPatchIDs(pending)
		if err != nil {
			return nil, err
		}
		for commit, patchID := range newIDs {
			state.commitPatchIDs[commit] = patchID
		}
	}

	patchIDs := make(map[string]struct{})
	for _, commit := range commitsInRange {
		if patchID := state.commitPatchIDs[commit]; patchID != "" {
			patchIDs[patchID] = struct{}{}
		}
	}
	state.basePatchIDs[mergeBase] = patchIDs
	return patchIDs, nil
}

// commitPatchIDs streams Git's show output using full commit markers that
// patch-id uses to keep adjacent patches separate. Using show preserves the
// single-commit diff behavior, including diffs for merge commits.
func (r *Runner) commitPatchIDs(commits []string) (map[string]string, error) {
	show := r.command("show", "--stdin", "--format=commit%x20%H", "--patch")
	show.Stdin = strings.NewReader(strings.Join(commits, "\n") + "\n")
	var stderr bytes.Buffer
	show.Stderr = &stderr
	patches, err := show.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer patches.Close()
	if err := show.Start(); err != nil {
		return nil, fmt.Errorf("starting git show: %w", err)
	}

	patchID := r.command("patch-id", "--stable")
	patchID.Stdin = patches
	out, patchErr := gitCommandOutput(patchID, false)
	// Close before waiting so the producer can exit if patch-id stopped
	// reading before consuming the entire stream.
	patches.Close()
	showErr := show.Wait()
	if patchErr != nil {
		return nil, patchErr
	}
	if showErr != nil {
		return nil, fmt.Errorf("git show --stdin: %w\n%s", showErr, stderr.String())
	}
	// Record commits with no patch too, so overlapping ranges do not
	// regenerate patches for empty commits.
	ids := make(map[string]string, len(commits))
	for _, commit := range commits {
		ids[commit] = ""
	}
	zeroCommit := strings.Repeat("0", len(commits[0]))
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("unexpected git patch-id output: %q", line)
		}
		patchID, commit := fields[0], fields[1]
		if commit == zeroCommit {
			// Git can emit additional, unlabelled fragments from one
			// combined merge diff. The single-commit path ignores them.
			continue
		}
		id, ok := ids[commit]
		if !ok {
			return nil, fmt.Errorf("git patch-id returned an unexpected commit: %q", commit)
		}
		if id == "" {
			// Preserve the first patch, as in the single-commit path.
			ids[commit] = patchID
		}
	}
	return ids, nil
}

func (r *Runner) diffPatchID(args ...string) (string, error) {
	diff, err := r.Run(args...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(diff) == "" {
		return "", nil
	}

	out, err := r.runWithInput([]string{"patch-id", "--stable"}, diff, false)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", nil
	}
	return fields[0], nil
}

// BranchRemote returns the remote configured for branch, or empty string if
// the branch has no tracking remote.
func (r *Runner) BranchRemote(branch string) (string, error) {
	out, err := r.run([]string{"config", "--get", "branch." + branch + ".remote"}, true)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// BranchRemotes returns configured remotes for the requested local branches.
// It reads branch remote configuration once for the repository. Branches with
// no configured remote are omitted from the result.
func (r *Runner) BranchRemotes(branches []string) (map[string]string, error) {
	wanted := make(map[string]struct{}, len(branches))
	for _, branch := range branches {
		wanted[branch] = struct{}{}
	}
	remotes := make(map[string]string, len(wanted))
	if len(wanted) == 0 {
		return remotes, nil
	}

	out, err := r.run([]string{"config", "--null", "--get-regexp", `^branch\..*\.remote$`}, true)
	if err != nil {
		return nil, err
	}
	for _, record := range strings.Split(out, "\x00") {
		key, remote, ok := strings.Cut(record, "\n")
		if !ok {
			continue
		}
		branch, ok := branchNameFromConfigKey(key, ".remote")
		if !ok {
			continue
		}
		if _, ok := wanted[branch]; ok && remote != "" {
			remotes[branch] = remote
		}
	}
	return remotes, nil
}

// BranchMergeRef returns the merge ref configured for branch, or empty string if
// the branch has no configured upstream merge target.
func (r *Runner) BranchMergeRef(branch string) (string, error) {
	out, err := r.run([]string{"config", "--get", "branch." + branch + ".merge"}, true)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// HasRemote reports whether a remote is configured locally.
func (r *Runner) HasRemote(remote string) (bool, error) {
	out, err := r.run([]string{"config", "--get", "remote." + remote + ".url"}, true)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// RemoteURLs returns all effective fetch URL values configured for remote.
// The values are intended for in-memory identity hashing and are not included
// in cache entries or user-facing errors.
func (r *Runner) RemoteURLs(remote string) ([]string, error) {
	out, err := r.Run("remote", "get-url", "--all", remote)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	urls := make([]string, 0, strings.Count(out, "\n")+1)
	for _, value := range strings.Split(out, "\n") {
		if value != "" {
			urls = append(urls, value)
		}
	}
	return urls, nil
}

// RemoteBranchExists reports whether remote/branch exists on the remote.
func (r *Runner) RemoteBranchExists(remote, branch string) (bool, error) {
	out, err := r.Run("ls-remote", "--heads", remote, branch)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// ListRemoteBranches returns the set of branch names present on a remote.
// It makes a single ls-remote --heads call so callers can batch lookups.
func (r *Runner) ListRemoteBranches(remote string) (map[string]struct{}, error) {
	out, err := r.Run("ls-remote", "--heads", remote)
	if err != nil {
		return nil, err
	}
	branches := make(map[string]struct{})
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		// format: "<sha>\trefs/heads/<branch>"
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		ref := strings.TrimSpace(parts[1])
		branch := strings.TrimPrefix(ref, "refs/heads/")
		if branch != ref {
			branches[branch] = struct{}{}
		}
	}
	return branches, nil
}

func parseWorktreeList(output string) []WorktreeEntry {
	var entries []WorktreeEntry
	var current WorktreeEntry
	isFirst := true

	for _, line := range strings.Split(output, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			current = WorktreeEntry{Path: strings.TrimPrefix(line, "worktree ")}
		case strings.HasPrefix(line, "HEAD "):
			hash := strings.TrimPrefix(line, "HEAD ")
			current.Commit = hash
			if len(hash) > 7 {
				hash = hash[:7]
			}
			current.Head = hash
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			current.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			current.Bare = true
		case line == "":
			if current.Path != "" {
				if isFirst {
					current.Main = true
					isFirst = false
				}
				entries = append(entries, current)
				current = WorktreeEntry{}
			}
		}
	}
	if current.Path != "" {
		if isFirst {
			current.Main = true
		}
		entries = append(entries, current)
	}
	return entries
}

// WorktreeRemove removes a worktree at the given path.
func (r *Runner) WorktreeRemove(path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, path)
	_, err := r.Run(args...)
	return err
}

// IsWorktreeRemoveSubmoduleError reports whether err is Git's known refusal to
// remove a worktree that contains submodules.
func IsWorktreeRemoveSubmoduleError(err error) bool {
	return err != nil && strings.Contains(err.Error(), worktreeRemoveSubmoduleFailure)
}

// BranchDelete deletes a local branch.
func (r *Runner) BranchDelete(branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := r.Run("branch", flag, branch)
	return err
}

// BranchExists checks if a local branch exists.
func (r *Runner) BranchExists(branch string) bool {
	_, err := r.Run("rev-parse", "--verify", "refs/heads/"+branch)
	return err == nil
}

// RefExists checks if a ref exists locally.
func (r *Runner) RefExists(ref string) bool {
	_, err := r.Run("rev-parse", "--verify", ref)
	return err == nil
}

// DefaultBranch returns the default branch name (e.g., "origin/main").
func (r *Runner) DefaultBranch() (string, error) {
	out, err := r.Run("symbolic-ref", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", fmt.Errorf("cannot detect default branch: %w", err)
	}
	// refs/remotes/origin/main -> origin/main
	ref := strings.TrimPrefix(out, "refs/remotes/")
	return ref, nil
}

// HeuristicDefaultBranch attempts to infer a usable base ref when origin/HEAD
// is unavailable. It returns the resolved remote ref and true on success.
func (r *Runner) HeuristicDefaultBranch() (string, bool, error) {
	hasOrigin, err := r.HasRemote("origin")
	if err != nil {
		return "", false, err
	}
	if !hasOrigin {
		return "", false, nil
	}

	tracking, err := r.BranchTrackingConfig()
	if err != nil {
		return "", false, err
	}

	for _, candidate := range heuristicDefaultBranchCandidates {
		mergeRef := "refs/heads/" + candidate
		resolvedRef := "origin/" + candidate
		localTrackingRef := "refs/remotes/" + resolvedRef
		if cfg, ok := tracking[candidate]; ok && cfg.Remote == "origin" && cfg.MergeRef == mergeRef {
			if r.RefExists(localTrackingRef) {
				return resolvedRef, true, nil
			}
		}

		if tracksRemoteBranch(tracking, "origin", mergeRef) && r.RefExists(localTrackingRef) {
			return resolvedRef, true, nil
		}

		exists, err := r.RemoteBranchExists("origin", candidate)
		if err != nil {
			return "", false, err
		}
		if exists && r.RefExists(localTrackingRef) {
			return resolvedRef, true, nil
		}
	}

	return "", false, nil
}

func (r *Runner) BranchTrackingConfig() (map[string]BranchTracking, error) {
	remoteConfig, err := r.run([]string{"config", "--get-regexp", `^branch\..*\.remote$`}, true)
	if err != nil {
		return nil, err
	}
	mergeConfig, err := r.run([]string{"config", "--get-regexp", `^branch\..*\.merge$`}, true)
	if err != nil {
		return nil, err
	}

	tracking := make(map[string]BranchTracking)
	for _, line := range strings.Split(remoteConfig, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		branch, ok := branchNameFromConfigKey(fields[0], ".remote")
		if !ok {
			continue
		}
		cfg := tracking[branch]
		cfg.Remote = fields[1]
		tracking[branch] = cfg
	}
	for _, line := range strings.Split(mergeConfig, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		branch, ok := branchNameFromConfigKey(fields[0], ".merge")
		if !ok {
			continue
		}
		cfg := tracking[branch]
		cfg.MergeRef = fields[1]
		tracking[branch] = cfg
	}
	return tracking, nil
}

func tracksRemoteBranch(tracking map[string]BranchTracking, wantRemote, wantMergeRef string) bool {
	for _, cfg := range tracking {
		if cfg.Remote == wantRemote && cfg.MergeRef == wantMergeRef {
			return true
		}
	}
	return false
}

func branchNameFromConfigKey(key, suffix string) (string, bool) {
	branch := strings.TrimPrefix(key, "branch.")
	branch = strings.TrimSuffix(branch, suffix)
	if branch == "" || branch == key {
		return "", false
	}
	return branch, true
}

// Fetch fetches from origin.
func (r *Runner) Fetch() error {
	_, err := r.Run("fetch", "origin")
	return err
}

// MainWorktreeDir returns the absolute path of the main working tree.
// This works correctly even when called from inside a secondary worktree.
func (r *Runner) MainWorktreeDir() (string, error) {
	out, err := r.GitCommonDir()
	if err != nil {
		return "", err
	}
	// --git-common-dir returns the .git directory; parent is the repo root
	return filepath.Dir(out), nil
}

// TopLevelDir returns the absolute path of the current repository worktree root.
func (r *Runner) TopLevelDir() (string, error) {
	return r.Run("rev-parse", "--path-format=absolute", "--show-toplevel")
}

// GitDir returns the absolute path to the current repository git dir.
func (r *Runner) GitDir() (string, error) {
	return r.Run("rev-parse", "--path-format=absolute", "--git-dir")
}

// GitCommonDir returns the absolute path to the current repository shared git dir.
func (r *Runner) GitCommonDir() (string, error) {
	return r.Run("rev-parse", "--path-format=absolute", "--git-common-dir")
}

// RepoName returns the repository directory name.
// Uses the main working tree to determine the name, so it returns the
// correct name even when called from a secondary worktree.
func (r *Runner) RepoName() (string, error) {
	dir, err := r.MainWorktreeDir()
	if err != nil {
		return "", err
	}
	return filepath.Base(dir), nil
}

// CommitterTimes reads commit timestamps in a single process without walking history.
func (r *Runner) CommitterTimes(commits []string) (map[string]time.Time, error) {
	result := make(map[string]time.Time, len(commits))
	if len(commits) == 0 {
		return result, nil
	}
	args := []string{"show", "--no-patch", "--no-walk=unsorted", "--no-notes", "--no-show-signature", "--format=%H %ct"}
	args = append(args, commits...)
	args = append(args, "--")
	out, err := r.Run(args...)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid committer timestamp record %q", line)
		}
		seconds, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid committer timestamp for %s: %w", fields[0], err)
		}
		result[fields[0]] = time.Unix(seconds, 0)
	}
	for _, commit := range commits {
		if _, ok := result[commit]; !ok {
			return nil, fmt.Errorf("missing committer timestamp for %s", commit)
		}
	}
	return result, nil
}
