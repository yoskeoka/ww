package worktree

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yoskeoka/ww/git"
	"github.com/yoskeoka/ww/validate"
	"github.com/yoskeoka/ww/workspace"
)

// Exported status constants for WorktreeInfo.Status.
const (
	StatusActive  = "active"
	StatusMerged  = "merged"
	StatusStale   = "stale"
	StatusUnknown = "unknown"
)

// Config holds the configuration values that Manager needs to operate.
// This is decoupled from the TOML config file format (internal/config)
// so that library consumers can construct it directly.
type Config struct {
	StaleDays int64
	// StaleRemoveDirty defaults to true when nil.
	StaleRemoveDirty *bool
	// StaleDaysOverride preserves an explicit command-level zero.
	StaleDaysOverride *int64
	WorktreeDir       string
	DefaultBase       string
	CopyFiles         []string
	CheckoutExclude   []string
	SymlinkFiles      []string
	PreCreateHook     string
	PostCreateHook    string
	PreRemoveHook     string
	PostRemoveHook    string
	Sandbox           bool
	RemoteCache       RemoteBranchCache
}

// RemoteBranchCache supplies optional positive remote-branch evidence for
// status evaluation. Implementations must treat cache failures as misses.
type RemoteBranchCache interface {
	LoadRemote(commonDir, remote string, urls, candidates []string) (map[string]struct{}, bool)
	SaveRemote(commonDir, remote string, urls []string, branches map[string]struct{})
}

// Manager coordinates worktree operations.
type Manager struct {
	Git       *git.Runner
	Config    Config
	RepoDir   string // absolute path to the main repository
	Workspace *workspace.Workspace
	// SandboxFlag records whether the caller explicitly selected --sandbox.
	SandboxFlag bool

	// ResolveConfig resolves configuration for each repository main root.
	ResolveConfig func(repoPath string) (Config, error)
	// Now optionally supplies a clock; a List invocation samples it once.
	Now          func() time.Time
	snapshotTime time.Time
	// listRepoFn tests workspace scheduling without Git subprocesses.
	listRepoFn func(repoName, repoPath string) ([]WorktreeInfo, error)
}

// CreateOpts configures worktree creation.
type CreateOpts struct {
	DryRun      bool
	Output      io.Writer // destination for text-mode output (nil defaults to os.Stdout)
	TextMode    bool      // when true, print human-readable progress (e.g. hook announcement)
	GuessRemote bool
}

// RemoveOpts configures worktree removal.
type RemoveOpts struct {
	Force bool
	// RemoveDirty permits dirty worktree removal without forcing branch deletion.
	RemoveDirty bool
	KeepBranch  bool
	DryRun      bool
	Output      io.Writer // destination for text-mode output (nil defaults to os.Stdout)
	TextMode    bool      // when true, print human-readable progress (e.g. hook announcement)
}

// WorktreeInfo holds information about a created/listed worktree.
type WorktreeInfo struct {
	StaleReason  string `json:"stale_reason,omitempty"`
	RemoveDirty  bool   `json:"remove_dirty,omitempty"`
	Path         string `json:"path"`
	Branch       string `json:"branch"`
	Repo         string `json:"repo,omitempty"`
	Status       string `json:"status,omitempty"`
	StatusDetail string `json:"status_detail,omitempty"`
	Head         string `json:"head,omitempty"`
	Bare         bool   `json:"bare,omitempty"`
	Main         bool   `json:"main,omitempty"`
	Created      bool   `json:"created,omitempty"`
	Base         string `json:"base,omitempty"`
	// WorktreeIndex is the one-based position from git worktree list. It is
	// retained for dry-run lifecycle-hook previews and is not CLI output.
	WorktreeIndex int `json:"-"`
}

type baseRefInfo struct {
	Ref          string
	StatusDetail string
}

// RemoveResult holds information about a removed worktree.
type RemoveResult struct {
	Path          string `json:"path"`
	Branch        string `json:"branch"`
	Removed       bool   `json:"removed"`
	BranchDeleted bool   `json:"branch_deleted"`
	BranchError   string `json:"branch_error,omitempty"`
}

// ReplayOpts configures post-create materialization replay.
type ReplayOpts struct {
	DryRun   bool
	Output   io.Writer
	TextMode bool
}

// ReplayResult describes post-create materialization replay for an existing
// worktree.
type ReplayResult struct {
	Path    string   `json:"path"`
	Branch  string   `json:"branch"`
	Actions []string `json:"actions"`
	DryRun  bool     `json:"dry_run"`
}

// SanitizeBranch converts a branch name into a safe directory name component.
func SanitizeBranch(branch string) string {
	return strings.ReplaceAll(branch, "/", "-")
}

func (m *Manager) isWorkspaceMode() bool {
	return m.Workspace != nil && m.Workspace.Mode == workspace.ModeWorkspace
}

func (m *Manager) worktreeLocation(branch string) (string, string, error) {
	repoName := filepath.Base(m.RepoDir)
	dirName := repoName + "@" + SanitizeBranch(branch)
	repoParent := filepath.Dir(m.RepoDir)

	if m.Config.WorktreeDir != "" {
		base := m.Config.WorktreeDir
		if !filepath.IsAbs(base) {
			var anchor string
			if m.isWorkspaceMode() {
				anchor = m.Workspace.Root
			} else if m.Config.Sandbox {
				anchor = m.RepoDir
			} else {
				anchor = repoParent
			}
			cleanAnchor := filepath.Clean(anchor)
			base = filepath.Join(cleanAnchor, base)
			// Reject relative paths that escape the anchor root via ".." traversal.
			rel, relErr := filepath.Rel(cleanAnchor, base)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", "", fmt.Errorf("worktree_dir %q resolves outside the allowed area %q", m.Config.WorktreeDir, anchor)
			}
			if m.isWorkspaceMode() {
				return filepath.Join(base, dirName), m.Workspace.Root, nil
			}
			return filepath.Join(base, dirName), m.RepoDir, nil
		}
		return filepath.Join(base, dirName), base, nil
	}

	if m.isWorkspaceMode() {
		base := filepath.Join(m.Workspace.Root, ".worktrees")
		return filepath.Join(base, dirName), m.Workspace.Root, nil
	}

	if m.Config.Sandbox {
		base := filepath.Join(m.RepoDir, ".worktrees")
		return filepath.Join(base, dirName), m.RepoDir, nil
	}

	return filepath.Join(repoParent, dirName), m.RepoDir, nil
}

// WorktreePath computes the worktree directory path for a branch.
func (m *Manager) WorktreePath(branch string) (string, error) {
	path, _, err := m.worktreeLocation(branch)
	return path, err
}

// Create creates a worktree for the given branch.
func (m *Manager) Create(branch string, opts CreateOpts) (*WorktreeInfo, []string, error) {
	for _, pattern := range m.Config.CheckoutExclude {
		if strings.TrimSpace(pattern) == "" || strings.ContainsAny(pattern, "\r\n\x00") || strings.HasPrefix(pattern, "!") || strings.HasPrefix(pattern, "#") {
			return nil, nil, fmt.Errorf("invalid checkout_exclude pattern %q", pattern)
		}
	}
	restricted := len(m.Config.CheckoutExclude) > 0
	if restricted {
		if err := m.Git.CheckSparseIsolation(); err != nil {
			return nil, nil, fmt.Errorf("checking sparse checkout isolation: %w", err)
		}
	}
	if err := validate.BranchName(branch); err != nil {
		return nil, nil, err
	}

	wtPath, validationRoot, err := m.worktreeLocation(branch)
	if err != nil {
		return nil, nil, err
	}

	if err := validate.WorktreePath(wtPath, validationRoot); err != nil {
		return nil, nil, err
	}

	if _, err := os.Lstat(wtPath); err == nil {
		return nil, nil, fmt.Errorf("worktree already exists at %s", wtPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("cannot access worktree path %s: %w", wtPath, err)
	}

	branchExists := m.Git.BranchExists(branch)
	guessRemote := opts.GuessRemote && !branchExists
	worktreeIndex := 0

	var base string
	if !branchExists && !guessRemote {
		baseInfo, err := m.baseRef(m.Git)
		if err != nil {
			return nil, nil, unresolvedCreateBaseError(err)
		}
		base = baseInfo.Ref
	}

	if !opts.DryRun && (m.Config.PreCreateHook != "" || m.Config.PostCreateHook != "") {
		worktreeIndex = m.nextCreateWorktreeIndex()
	}

	if opts.DryRun {
		var dryRunLog []string
		if m.Config.PreCreateHook != "" {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would run pre_create_hook: %s", m.Config.PreCreateHook))
		}
		if branchExists {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would create worktree at %s (existing branch: %s)", wtPath, branch))
		} else if guessRemote {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would fetch origin and create worktree at %s (remote branch: %s, mode: guess-remote)", wtPath, branch))
		} else {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would create worktree at %s (branch: %s, base: %s)", wtPath, branch, base))
		}
		if restricted {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would configure sparse checkout excluding: %q", m.Config.CheckoutExclude))
		}
		for _, f := range m.Config.CopyFiles {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would copy: %s", f))
		}
		for _, f := range m.Config.SymlinkFiles {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would symlink: %s", f))
		}
		if m.Config.PostCreateHook != "" {
			dryRunLog = append(dryRunLog, fmt.Sprintf("Would run post_create_hook: %s", m.Config.PostCreateHook))
		}
		info := &WorktreeInfo{Path: wtPath, Branch: branch, Created: true, Base: base}
		return info, dryRunLog, nil
	}

	m.runLifecycleHook(lifecycleHookPreCreate, wtPath, branch, worktreeIndex, hookExecOpts{
		Output:   opts.Output,
		TextMode: opts.TextMode,
	})

	add := func(guess bool) error {
		if restricted {
			return m.Git.WorktreeAddWithoutCheckout(wtPath, branch, guess)
		}
		if guess {
			return m.Git.WorktreeAddGuessRemote(wtPath, branch)
		}
		return m.Git.WorktreeAddExisting(wtPath, branch)
	}
	if branchExists {
		if err := add(false); err != nil {
			if restricted {
				return nil, nil, m.createFailure(fmt.Errorf("adding worktree for existing branch: %w", err), wtPath, branch, "")
			}
			return nil, nil, fmt.Errorf("adding worktree for existing branch: %w", err)
		}
	} else if guessRemote {
		if err := m.Git.Fetch(); err != nil {
			return nil, nil, fmt.Errorf("refreshing origin before remote checkout: %w", err)
		}
		if err := add(true); err != nil {
			return nil, nil, m.createFailure(guessRemoteCreateError(err, wtPath, branch), wtPath, branch, "")
		}
	} else {
		oid, err := m.Git.ResolveCommit(base)
		if err != nil {
			return nil, nil, fmt.Errorf("resolving new branch base: %w", err)
		}
		if err := m.Git.BranchCreateNoTrack(branch, oid); err != nil {
			return nil, nil, m.createFailure(fmt.Errorf("creating new branch: %w", err), wtPath, branch, "")
		}
		if err := m.Git.BranchUnsetUpstream(branch); err != nil {
			return nil, nil, m.createFailure(fmt.Errorf("clearing stale upstream for new branch: %w", err), wtPath, branch, oid)
		}
		if err := add(false); err != nil {
			return nil, nil, m.createFailure(fmt.Errorf("creating worktree with new branch: %w", err), wtPath, branch, oid)
		}
	}
	if restricted {
		if err := m.Git.RestrictedCheckout(wtPath, m.Config.CheckoutExclude); err != nil {
			return nil, nil, m.createFailure(fmt.Errorf("restricted checkout failed (Git configuration, metadata and hooks require access): %w", err), wtPath, branch, "")
		}
	}

	m.materialize(wtPath, branch, worktreeIndex, hookExecOpts{
		Output:   opts.Output,
		TextMode: opts.TextMode,
	})

	info := &WorktreeInfo{Path: wtPath, Branch: branch, Created: true, Base: base}
	return info, nil, nil
}

// createFailure preserves the original error and conservatively recovers only
// refs owned by this invocation. Git usage checks and deletion are not atomic.
func (m *Manager) createFailure(cause error, wtPath, branch, ownedOID string) error {
	oid, symbolic, refErr := m.Git.BranchRef(branch)
	entries, listErr := m.Git.WorktreeList()
	_, pathErr := os.Lstat(wtPath)
	pathAbsent := errors.Is(pathErr, fs.ErrNotExist)
	var state []string
	unused := listErr == nil
	safe := true
	if refErr != nil {
		state = append(state, fmt.Sprintf("branch state unknown: %v", refErr))
		safe = false
	} else if oid == "" {
		state = append(state, "branch absent")
		safe = false
	} else {
		state = append(state, "branch remains at "+oid)
		if symbolic != "" {
			state = append(state, "symbolic ref preserved: "+symbolic)
			safe = false
		}
		if ownedOID == "" {
			state = append(state, "branch ownership unproven")
			safe = false
		} else if oid != ownedOID {
			state = append(state, "branch changed since creation")
			safe = false
		}
	}
	if listErr != nil {
		state = append(state, fmt.Sprintf("worktree state unknown: %v", listErr))
		safe = false
	} else {
		used := false
		for _, entry := range entries {
			if entry.Branch == branch || filepath.Clean(entry.Path) == filepath.Clean(wtPath) {
				state = append(state, "registered worktree remains: "+entry.Path)
				used = true
				unused = false
			}
		}
		if used {
			safe = false
		} else {
			state = append(state, "no associated registered worktree")
		}
	}
	if pathErr == nil {
		state = append(state, "target path remains (preserved)")
		safe = false
	} else if !pathAbsent {
		state = append(state, fmt.Sprintf("target path state unknown: %v", pathErr))
		safe = false
	} else {
		state = append(state, "target path absent")
	}
	if safe {
		// Repeat all safety observations as close to deletion as possible.
		currentOID, currentSymbolic, err := m.Git.BranchRef(branch)
		freshEntries, freshErr := m.Git.WorktreeList()
		_, freshPathErr := os.Lstat(wtPath)
		if err != nil || freshErr != nil || currentOID != ownedOID || currentSymbolic != "" || !errors.Is(freshPathErr, fs.ErrNotExist) {
			return m.createFailure(fmt.Errorf("%w\nrollback deferred: state changed or recheck failed (ref: %v; worktrees: %v; path: %v)", cause, err, freshErr, freshPathErr), wtPath, branch, "")

		}
		for _, entry := range freshEntries {
			if entry.Branch == branch || filepath.Clean(entry.Path) == filepath.Clean(wtPath) {
				return m.createFailure(fmt.Errorf("%w\nrollback deferred: registered worktree remains: %s", cause, entry.Path), wtPath, branch, "")
			}
		}
		if err := m.Git.BranchDeleteExpected(branch, ownedOID); err == nil {
			return fmt.Errorf("%w\nRolled back new branch %q at %s; target path absent; no associated registered worktree. Retry after fixing the original error.", cause, branch, ownedOID)
		} else {
			return m.createFailure(fmt.Errorf("%w\nrollback deletion failed: %v", cause, err), wtPath, branch, "")
		}
	}
	repo := shellQuotePOSIX(m.RepoDir)
	guidance := fmt.Sprintf("Inspect before recovery:\n  git -C %s worktree list --porcelain\n  git -C %s for-each-ref --format='%%(refname) %%(objectname) %%(symref)' %s\n  ls -ld -- %s\nPreserve any remaining worktree/path and repair the original failure before retrying.", repo, repo, shellQuotePOSIX("refs/heads/"+branch), shellQuotePOSIX(wtPath))
	if oid != "" && symbolic == "" && refErr == nil && unused && pathAbsent {
		guidance += fmt.Sprintf("\nOnly after confirming the branch is unused, unchanged, and safe to discard:\n  git -C %s update-ref --no-deref -d %s %s", repo, shellQuotePOSIX("refs/heads/"+branch), shellQuotePOSIX(oid))
	}
	return fmt.Errorf("%w\nCreate recovery: repo %s; branch %q; target %s\n%s\n%s", cause, m.RepoDir, branch, wtPath, strings.Join(state, "; "), guidance)
}

// Replay re-runs only the post-create materialization actions for a registered
// existing worktree. It never creates, removes, or checks out a worktree.
func (m *Manager) Replay(wtPath, branch string, opts ReplayOpts) (*ReplayResult, error) {
	wtPath, err := filepath.Abs(wtPath)
	if err != nil {
		return nil, fmt.Errorf("resolving replay worktree path: %w", err)
	}
	entries, err := m.Git.WorktreeList()
	if err != nil {
		return nil, fmt.Errorf("listing worktrees for replay: %w", err)
	}
	var target *git.WorktreeEntry
	worktreeIndex := 0
	for i := range entries {
		entry := &entries[i]
		entryPath, pathErr := filepath.Abs(entry.Path)
		if pathErr == nil && filepath.Clean(entryPath) == filepath.Clean(wtPath) {
			target = entry
			worktreeIndex = i + 1
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("replay target is not a registered worktree: %s; run from inside the target worktree or a descendant, or pass an existing branch", wtPath)
	}
	if target.Main {
		return nil, fmt.Errorf("cannot replay materialization for the main worktree: %s; run from a secondary worktree or pass a secondary worktree branch", wtPath)
	}
	if branch == "" {
		branch = target.Branch
	}
	if branch == "" {
		return nil, fmt.Errorf("replay target has no branch: %s", wtPath)
	}

	result := &ReplayResult{Path: wtPath, Branch: branch, DryRun: opts.DryRun}
	result.Actions = m.materializationActions()
	if opts.DryRun {
		return result, nil
	}
	m.materialize(wtPath, branch, worktreeIndex, hookExecOpts{
		Output:   opts.Output,
		TextMode: opts.TextMode,
	})
	return result, nil
}

func (m *Manager) materializationActions() []string {
	actions := make([]string, 0, len(m.Config.CopyFiles)+len(m.Config.SymlinkFiles)+1)
	for _, pattern := range m.Config.CopyFiles {
		actions = append(actions, fmt.Sprintf("copy: %s", pattern))
	}
	for _, pattern := range m.Config.SymlinkFiles {
		actions = append(actions, fmt.Sprintf("symlink: %s", pattern))
	}
	if m.Config.PostCreateHook != "" {
		actions = append(actions, fmt.Sprintf("run post_create_hook: %s", m.Config.PostCreateHook))
	}
	return actions
}

func (m *Manager) materialize(wtPath, branch string, worktreeIndex int, opts hookExecOpts) {
	m.copyFiles(wtPath)
	m.symlinkFiles(wtPath)
	m.runLifecycleHook(lifecycleHookPostCreate, wtPath, branch, worktreeIndex, opts)
}

func guessRemoteCreateError(err error, wtPath, branch string) error {
	if isGuessRemoteUnsupported(err) {
		return fmt.Errorf("git worktree add --guess-remote is unsupported by the installed Git. Upgrade Git and retry, or run manually:\n  git worktree add -b %s --track %s %s\nOriginal error: %w", shellQuotePOSIX(branch), shellQuotePOSIX(wtPath), shellQuotePOSIX("origin/"+branch), err)
	}
	return fmt.Errorf("cannot check out remote branch %q with --guess-remote after refreshing origin. Make sure a matching remote branch exists and can be resolved by Git.\nOriginal error: %w", branch, err)
}

func isGuessRemoteUnsupported(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "guess-remote") &&
		(strings.Contains(msg, "unknown option") ||
			strings.Contains(msg, "unknown switch") ||
			strings.Contains(msg, "unrecognized option") ||
			strings.Contains(msg, "unsupported option"))
}

// List returns all worktrees.
func (m *Manager) List() ([]WorktreeInfo, error) {
	snapshot := *m
	snapshot.snapshotTime = m.currentTime()
	return snapshot.listSnapshot()
}

func (m *Manager) currentTime() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) listSnapshot() ([]WorktreeInfo, error) {
	if m.isWorkspaceMode() {
		return m.listWorkspace()
	}
	return m.listRepoFor(filepath.Base(m.RepoDir), m.RepoDir)
}

// FindByName returns the worktree whose branch matches name.
// refs/heads/<branch> and <branch> are treated as equivalent.
// When withStatus is true the returned WorktreeInfo includes the computed
// Status field (requires merged-branch and remote-branch discovery).
// When withStatus is false only path, branch, head, and structural fields
// are populated, which is significantly faster.
func (m *Manager) FindByName(name string, withStatus bool) (*WorktreeInfo, error) {
	target := normalizeBranchName(name)
	listFn := m.listRepoFast
	if withStatus {
		listFn = m.listRepo
	}
	infos, err := listFn(filepath.Base(m.RepoDir), m.RepoDir)
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if normalizeBranchName(infos[i].Branch) != target {
			continue
		}
		info := infos[i]
		return &info, nil
	}
	return nil, fmt.Errorf("no worktree found for branch %q", target)
}

// MostRecent returns the most recently created secondary worktree.
// Recency is determined by the mtime of .git/worktrees/<name> admin dirs.
// When withStatus is true the returned WorktreeInfo includes the computed
// Status field (requires merged-branch and remote-branch discovery).
// When withStatus is false only the Path field is guaranteed to be populated,
// which avoids all additional git calls after the admin-dir scan.
func (m *Manager) MostRecent(withStatus bool) (*WorktreeInfo, error) {
	adminRoot := filepath.Join(m.RepoDir, ".git", "worktrees")
	entries, err := os.ReadDir(adminRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("no secondary worktrees found")
		}
		return nil, fmt.Errorf("reading worktree admin directory: %w", err)
	}

	var newestPath string
	var newestTime int64
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("reading worktree admin info for %s: %w", entry.Name(), err)
		}
		wtPath, err := worktreePathFromAdminDir(adminRoot, entry.Name())
		if err != nil {
			return nil, err
		}
		if newestPath == "" || info.ModTime().UnixNano() > newestTime {
			newestPath = wtPath
			newestTime = info.ModTime().UnixNano()
		}
	}
	if newestPath == "" {
		return nil, fmt.Errorf("no secondary worktrees found")
	}

	if !withStatus {
		return &WorktreeInfo{Path: newestPath}, nil
	}

	infos, err := m.listRepo(filepath.Base(m.RepoDir), m.RepoDir)
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if infos[i].Path != newestPath {
			continue
		}
		info := infos[i]
		return &info, nil
	}
	return nil, fmt.Errorf("no worktree found for path %q", newestPath)
}

func (m *Manager) listWorkspace() ([]WorktreeInfo, error) {
	return listWorkspaceRepos(m.Workspace.Repos, m.listRepoFor)
}

const workspaceListWorkers = 4

type repoListResult struct {
	infos []WorktreeInfo
	err   error
}

func listWorkspaceRepos(repos []workspace.Repo, listRepo func(string, string) ([]WorktreeInfo, error)) ([]WorktreeInfo, error) {
	if len(repos) == 0 {
		return nil, nil
	}

	results := make([]repoListResult, len(repos))
	jobs := make(chan int)
	workers := workspaceListWorkers
	if len(repos) < workers {
		workers = len(repos)
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for index := range jobs {
				repo := repos[index]
				infos, err := listRepo(repo.Name, repo.Path)
				results[index] = repoListResult{infos: infos, err: err}
			}
		}()
	}

	for index := range repos {
		jobs <- index
	}
	close(jobs)
	wg.Wait()

	var infos []WorktreeInfo
	for _, result := range results {
		if result.err != nil {
			return nil, result.err
		}
		infos = append(infos, result.infos...)
	}
	return infos, nil
}

func (m *Manager) listRepoFor(repoName, repoPath string) ([]WorktreeInfo, error) {
	if m.listRepoFn != nil {
		return m.listRepoFn(repoName, repoPath)
	}
	return m.listRepo(repoName, repoPath)
}

func (m *Manager) listRepo(repoName, repoPath string) ([]WorktreeInfo, error) {
	resolved := *m
	if m.ResolveConfig != nil {
		cfg, err := m.ResolveConfig(repoPath)
		if err != nil {
			return nil, fmt.Errorf("resolving config for %s: %w", repoName, err)
		}
		resolved.Config = cfg
	}
	return resolved.listRepoResolved(repoName, repoPath)
}

func (m *Manager) listRepoResolved(repoName, repoPath string) ([]WorktreeInfo, error) {
	days := m.Config.StaleDays
	if m.Config.StaleDaysOverride != nil {
		days = *m.Config.StaleDaysOverride
	}
	if days < 0 || days > int64(time.Duration(1<<63-1)/(24*time.Hour)) {
		return nil, fmt.Errorf("invalid stale_days: %d", days)
	}
	now := m.snapshotTime
	if now.IsZero() {
		now = m.currentTime()
	}
	runner := &git.Runner{Dir: repoPath}
	if m.Git != nil {
		runner.GitBin = m.Git.GitBin
	}
	entries, err := runner.WorktreeList()
	if err != nil {
		return nil, fmt.Errorf("listing worktrees for %s: %w", repoName, err)
	}

	baseInfo, baseErr := m.baseRef(runner)
	if baseErr != nil {
		// Base branch could not be determined; degrade to unknown status.
		return listRepoUnknown(entries, repoName, "base-detect-failed"), nil
	}

	merged, err := runner.MergedBranches(baseInfo.Ref)
	if err != nil {
		return nil, fmt.Errorf("listing merged branches for %s: %w", repoName, err)
	}
	mergedSet := make(map[string]struct{}, len(merged))
	for _, branch := range merged {
		mergedSet[branch] = struct{}{}
	}
	// The base branch itself is always active even though git reports it as merged.
	baseBranches := make(map[string]bool)
	for _, branch := range baseBranchNames(baseInfo.Ref) {
		baseBranches[branch] = true
		delete(mergedSet, branch)
	}

	patchCandidates := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Main || e.Branch == "" {
			continue
		}
		if _, ok := mergedSet[e.Branch]; ok {
			continue
		}
		patchCandidates = append(patchCandidates, e.Branch)
	}
	patchMerged, err := runner.PatchEquivalentBranches(baseInfo.Ref, patchCandidates)
	if err != nil {
		return nil, fmt.Errorf("listing patch-equivalent merged branches for %s: %w", repoName, err)
	}
	for _, branch := range patchMerged {
		mergedSet[branch] = struct{}{}
	}

	// Read branch→remote metadata once, then batch remote checks once per
	// configured remote. A positive cache can skip a complete ls-remote query
	// only when it covers every requested candidate branch.
	trackingCandidates := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Main || e.Branch == "" {
			continue
		}
		if _, ok := mergedSet[e.Branch]; !ok {
			trackingCandidates = append(trackingCandidates, e.Branch)
		}
	}
	branchRemote, err := runner.BranchRemotes(trackingCandidates)
	if err != nil {
		return nil, fmt.Errorf("getting branch tracking metadata for %s: %w", repoName, err)
	}

	remoteCandidates := make(map[string][]string)
	remoteNames := make([]string, 0)
	for _, branch := range trackingCandidates {
		remote := branchRemote[branch]
		if remote == "" {
			continue
		}
		if _, seen := remoteCandidates[remote]; !seen {
			remoteNames = append(remoteNames, remote)
		}
		remoteCandidates[remote] = append(remoteCandidates[remote], branch)
	}
	var commonDir string
	var commonDirErr error
	if m.Config.RemoteCache != nil && len(remoteNames) > 0 {
		commonDir, commonDirErr = runner.GitCommonDir()
	}

	remoteBranches := make(map[string]map[string]struct{})
	for _, remote := range remoteNames {
		candidates := remoteCandidates[remote]
		var urls []string
		cacheReady := false
		if m.Config.RemoteCache != nil && commonDirErr == nil {
			var urlsErr error
			urls, urlsErr = runner.RemoteURLs(remote)
			if urlsErr == nil {
				if branches, ok := m.Config.RemoteCache.LoadRemote(commonDir, remote, urls, candidates); ok {
					remoteBranches[remote] = branches
					continue
				}
				cacheReady = true
			}
		}

		branches, err := runner.ListRemoteBranches(remote)
		if err != nil {
			return nil, fmt.Errorf("listing remote branches for %s: %w", remote, err)
		}
		remoteBranches[remote] = branches
		if cacheReady {
			m.Config.RemoteCache.SaveRemote(commonDir, remote, urls, branches)
		}
	}

	var times map[string]time.Time
	if days > 0 {
		var commits []string
		for _, e := range entries {
			if !e.Main && !e.Bare && e.Branch != "" && !baseBranches[e.Branch] {
				if _, ok := mergedSet[e.Branch]; !ok {
					commits = append(commits, e.Commit)
				}
			}
		}
		times, err = runner.CommitterTimes(commits)
		if err != nil {
			return nil, fmt.Errorf("getting HEAD committer timestamps for %s: %w", repoName, err)
		}
	}
	infos := make([]WorktreeInfo, 0, len(entries))
	for entryIndex, e := range entries {
		status := resolveStatus(e, mergedSet, branchRemote, remoteBranches)
		reason := ""
		if status == StatusStale {
			reason = "remote"
		}
		if days > 0 && status != StatusMerged && !baseBranches[e.Branch] && !e.Main && !e.Bare && e.Branch != "" && elapsedStale(now, times[e.Commit], days) {
			status = StatusStale
			reason = "time"
		}
		removeDirty := reason == "time" && (m.Config.StaleRemoveDirty == nil || *m.Config.StaleRemoveDirty)
		infos = append(infos, WorktreeInfo{
			Path:          e.Path,
			Branch:        e.Branch,
			Repo:          repoName,
			Status:        status,
			StaleReason:   reason,
			RemoveDirty:   removeDirty,
			StatusDetail:  baseInfo.StatusDetail,
			Head:          e.Head,
			Bare:          e.Bare,
			Main:          e.Main,
			WorktreeIndex: entryIndex + 1,
		})
	}
	return infos, nil
}

// listRepoFast returns worktree entries without computing Status.
// It calls git worktree list --porcelain once and skips merged-branch and
// remote-branch discovery, making it safe for use when only path/branch/head
// fields are needed.
func (m *Manager) listRepoFast(repoName, repoPath string) ([]WorktreeInfo, error) {
	runner := &git.Runner{Dir: repoPath}
	entries, err := runner.WorktreeList()
	if err != nil {
		return nil, fmt.Errorf("listing worktrees for %s: %w", repoName, err)
	}
	infos := make([]WorktreeInfo, 0, len(entries))
	for entryIndex, e := range entries {
		infos = append(infos, WorktreeInfo{
			Path:          e.Path,
			Branch:        e.Branch,
			Repo:          repoName,
			Head:          e.Head,
			Bare:          e.Bare,
			Main:          e.Main,
			WorktreeIndex: entryIndex + 1,
		})
	}
	return infos, nil
}

type baseDetectionError struct {
	originHeadErr error
	heuristicErr  error
}

func (e baseDetectionError) Error() string {
	if e.heuristicErr != nil {
		return fmt.Sprintf("origin/HEAD could not be used and heuristic fallback failed: %v (origin/HEAD error: %v)", e.heuristicErr, e.originHeadErr)
	}
	return fmt.Sprintf("origin/HEAD could not be used and heuristic fallback found no usable origin/main or origin/master: %v", e.originHeadErr)
}

func (e baseDetectionError) Unwrap() []error {
	var errs []error
	if e.originHeadErr != nil {
		errs = append(errs, e.originHeadErr)
	}
	if e.heuristicErr != nil {
		errs = append(errs, e.heuristicErr)
	}
	return errs
}

func (m *Manager) baseRef(runner *git.Runner) (baseRefInfo, error) {
	if m.Config.DefaultBase != "" {
		return baseRefInfo{Ref: m.Config.DefaultBase}, nil
	}
	ref, err := runner.DefaultBranch()
	if err == nil {
		return baseRefInfo{Ref: ref}, nil
	}
	ref, ok, heuristicErr := runner.HeuristicDefaultBranch()
	if heuristicErr != nil {
		return baseRefInfo{}, baseDetectionError{originHeadErr: err, heuristicErr: heuristicErr}
	}
	if ok {
		return baseRefInfo{Ref: ref, StatusDetail: "heuristic-base"}, nil
	}
	return baseRefInfo{}, baseDetectionError{originHeadErr: err}
}

func unresolvedCreateBaseError(err error) error {
	var baseErr baseDetectionError
	heuristicDetail := "heuristic fallback could not find a usable origin/main or origin/master"
	if errors.As(err, &baseErr) && baseErr.heuristicErr != nil {
		heuristicDetail = "heuristic fallback failed before it could choose origin/main or origin/master"
	}
	return fmt.Errorf("cannot determine base branch: no default_base is configured, origin/HEAD could not be used, and %s.\nSet default_base in .ww.toml or run: git remote set-head origin --auto when origin exposes a default branch.\nOriginal error: %w", heuristicDetail, err)
}

// listRepoUnknown builds WorktreeInfo entries when the base branch cannot be
// determined. Main worktrees get "active" status; all others get "unknown"
// with the supplied detail string.
func listRepoUnknown(entries []git.WorktreeEntry, repoName, detail string) []WorktreeInfo {
	infos := make([]WorktreeInfo, 0, len(entries))
	for entryIndex, e := range entries {
		status := StatusUnknown
		statusDetail := detail
		if e.Main || e.Branch == "" {
			status = StatusActive
			statusDetail = ""
		}
		infos = append(infos, WorktreeInfo{
			Path:          e.Path,
			Branch:        e.Branch,
			Repo:          repoName,
			Status:        status,
			StatusDetail:  statusDetail,
			Head:          e.Head,
			Bare:          e.Bare,
			Main:          e.Main,
			WorktreeIndex: entryIndex + 1,
		})
	}
	return infos
}

func resolveStatus(entry git.WorktreeEntry, merged map[string]struct{}, branchRemote map[string]string, remoteBranches map[string]map[string]struct{}) string {
	if entry.Main || entry.Branch == "" {
		return StatusActive
	}
	if _, ok := merged[entry.Branch]; ok {
		return StatusMerged
	}
	remote := branchRemote[entry.Branch]
	if remote == "" {
		return StatusActive
	}
	if _, exists := remoteBranches[remote][entry.Branch]; !exists {
		return StatusStale
	}
	return StatusActive
}

func baseBranchNames(baseRef string) []string {
	names := []string{baseRef}
	if strings.HasPrefix(baseRef, "origin/") {
		names = append(names, strings.TrimPrefix(baseRef, "origin/"))
	}
	return names
}

func normalizeBranchName(name string) string {
	return strings.TrimPrefix(name, "refs/heads/")
}

func worktreePathFromAdminDir(adminRoot, name string) (string, error) {
	gitdirPath := filepath.Join(adminRoot, name, "gitdir")
	data, err := os.ReadFile(gitdirPath)
	if err != nil {
		return "", fmt.Errorf("reading worktree admin gitdir for %s: %w", name, err)
	}
	gitdir := strings.TrimSpace(string(data))
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Clean(filepath.Join(adminRoot, name, gitdir))
	}
	return filepath.Dir(gitdir), nil
}

// Remove removes a worktree and optionally its branch.
// It uses git worktree list as the source of truth (not os.Stat) and
// rejects attempts to remove the main worktree with a clear error.
func (m *Manager) Remove(branch string, opts RemoveOpts) (*RemoveResult, []string, error) {
	if err := validate.BranchName(branch); err != nil {
		return nil, nil, err
	}

	// Look up the branch in git worktree list output
	entries, err := m.Git.WorktreeList()
	if err != nil {
		return nil, nil, fmt.Errorf("listing worktrees: %w", err)
	}

	var found *git.WorktreeEntry
	worktreeIndex := 0
	for i := range entries {
		if entries[i].Branch == branch {
			found = &entries[i]
			worktreeIndex = i + 1
			break
		}
	}
	if found == nil {
		return nil, nil, fmt.Errorf("no worktree found for branch %q", branch)
	}

	if found.Main {
		return nil, nil, fmt.Errorf("cannot remove the main worktree")
	}

	if opts.DryRun {
		return m.PreviewRemove(WorktreeInfo{Path: found.Path, Branch: branch, WorktreeIndex: worktreeIndex}, opts)
	}

	result := &RemoveResult{Path: found.Path, Branch: branch}

	m.runLifecycleHook(lifecycleHookPreRemove, found.Path, branch, worktreeIndex, hookExecOpts{
		Output:   opts.Output,
		TextMode: opts.TextMode,
	})

	forced := opts.Force || opts.RemoveDirty
	if err := m.Git.WorktreeRemove(found.Path, forced); err != nil {
		if git.IsWorktreeRemoveSubmoduleError(err) {
			return nil, nil, m.submoduleWorktreeRemoveError(found.Path, branch, forced, err)
		}
		return nil, nil, fmt.Errorf("removing worktree: %w", err)
	}
	result.Removed = true

	if !opts.KeepBranch {
		if err := m.Git.BranchDelete(branch, opts.Force); err != nil {
			result.BranchError = err.Error()
		} else {
			result.BranchDeleted = true
		}
	}

	m.runLifecycleHook(lifecycleHookPostRemove, found.Path, branch, worktreeIndex, hookExecOpts{
		Output:   opts.Output,
		TextMode: opts.TextMode,
	})

	return result, nil, nil
}

// PreviewRemove renders a dry-run removal from an authoritative List snapshot.
// It intentionally performs no Git lookup and must only be used for previews;
// Remove retains a fresh lookup before every real mutation.
func (m *Manager) PreviewRemove(info WorktreeInfo, opts RemoveOpts) (*RemoveResult, []string, error) {
	if !opts.DryRun {
		return nil, nil, errors.New("snapshot preview requires dry-run mode")
	}
	if info.Main {
		return nil, nil, fmt.Errorf("cannot remove the main worktree")
	}
	if info.Branch == "" {
		return nil, nil, fmt.Errorf("cannot remove worktree without a branch")
	}
	if err := validate.BranchName(info.Branch); err != nil {
		return nil, nil, err
	}
	if info.Path == "" || info.WorktreeIndex < 1 {
		return nil, nil, fmt.Errorf("invalid worktree snapshot for branch %q", info.Branch)
	}

	result := &RemoveResult{Path: info.Path, Branch: info.Branch, Removed: true, BranchDeleted: !opts.KeepBranch}
	dryRunLog := make([]string, 0, 4)
	if m.Config.PreRemoveHook != "" {
		dryRunLog = append(dryRunLog, fmt.Sprintf("Would run pre_remove_hook: %s", m.Config.PreRemoveHook))
	}
	dryRunLog = append(dryRunLog, fmt.Sprintf("Would remove worktree at %s", info.Path))
	if opts.Force || opts.RemoveDirty {
		dryRunLog = append(dryRunLog, "Dirty worktree removal enabled (uncommitted tracked and untracked files will be deleted)")
	}
	if !opts.KeepBranch {
		dryRunLog = append(dryRunLog, fmt.Sprintf("Would delete branch %s", info.Branch))
	}
	if m.Config.PostRemoveHook != "" {
		dryRunLog = append(dryRunLog, fmt.Sprintf("Would run post_remove_hook: %s", m.Config.PostRemoveHook))
	}
	return result, dryRunLog, nil
}

func (m *Manager) submoduleWorktreeRemoveError(worktreePath, branch string, forced bool, err error) error {
	var retry string
	if !forced {
		command := "ww"
		if m.SandboxFlag {
			command += " --sandbox"
		}
		command += " remove"
		if m.isWorkspaceMode() {
			for _, repo := range m.Workspace.Repos {
				if repo.Path == m.RepoDir {
					command += " --repo " + shellQuotePOSIX(repo.Name)
					break
				}
			}
		}
		command += " --keep-branch --force " + shellQuotePOSIX(branch)
		retry = "Before retrying, check the parent worktree and its submodules for uncommitted changes and commits you have not saved elsewhere.\n" +
			"To retry while keeping the branch, run:\n  " + command + "\n"
	}
	return fmt.Errorf(`removing worktree: Git cannot remove worktrees containing submodules.
Target worktree: %s
%sManual cleanup permanently deletes uncommitted work in that directory.
To clean it up manually, run:
  rm -rf -- %s
  git -C %s worktree prune
Original error: %w`, worktreePath, retry, shellQuotePOSIX(worktreePath), shellQuotePOSIX(m.RepoDir), err)
}

func shellQuotePOSIX(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func (m *Manager) copyFiles(wtPath string) {
	for _, pattern := range m.Config.CopyFiles {
		src := filepath.Join(m.RepoDir, pattern)
		dst := filepath.Join(wtPath, pattern)
		if err := copyPath(src, dst); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "warning: could not copy %s: %v\n", pattern, err)
			}
		}
	}
}

func (m *Manager) symlinkFiles(wtPath string) {
	for _, pattern := range m.Config.SymlinkFiles {
		src := filepath.Join(m.RepoDir, pattern)
		dst := filepath.Join(wtPath, pattern)
		if _, err := os.Stat(src); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "warning: could not access %s: %v\n", pattern, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not create directory for %s: %v\n", pattern, err)
			continue
		}
		if err := os.Symlink(src, dst); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not symlink %s: %v\n", pattern, err)
		}
	}
}

type lifecycleHookPhase string

const (
	lifecycleHookPreCreate  lifecycleHookPhase = "pre_create_hook"
	lifecycleHookPostCreate lifecycleHookPhase = "post_create_hook"
	lifecycleHookPreRemove  lifecycleHookPhase = "pre_remove_hook"
	lifecycleHookPostRemove lifecycleHookPhase = "post_remove_hook"
)

type hookExecOpts struct {
	Output   io.Writer
	TextMode bool
}

func (m *Manager) nextCreateWorktreeIndex() int {
	entries, err := m.Git.WorktreeList()
	if err != nil {
		return 0
	}
	return len(entries) + 1
}

func (m *Manager) runLifecycleHook(phase lifecycleHookPhase, wtPath, branch string, worktreeIndex int, opts hookExecOpts) {
	command := m.lifecycleHookCommand(phase)
	if command == "" {
		return
	}

	var hookOut io.Writer = os.Stderr
	if opts.TextMode {
		hookOut = opts.Output
		if hookOut == nil {
			hookOut = os.Stdout
		}
		fmt.Fprintf(hookOut, "Running %s: %s\n", phase, command)
	}

	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = m.lifecycleHookDir(phase, wtPath)
	cmd.Env = append(os.Environ(),
		"WW_BRANCH="+branch,
		"WW_REPO_NAME="+filepath.Base(m.RepoDir),
		"WW_WORKTREE_PATH="+wtPath,
		"WW_WORKTREE_INDEX="+strconv.Itoa(worktreeIndex),
	)
	cmd.Stdout = hookOut
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		phaseName := strings.ReplaceAll(string(phase), "_hook", "")
		phaseName = strings.ReplaceAll(phaseName, "_", "-")
		fmt.Fprintf(os.Stderr, "warning: %s hook failed: %v\n", phaseName, err)
	}
}

func (m *Manager) lifecycleHookCommand(phase lifecycleHookPhase) string {
	switch phase {
	case lifecycleHookPreCreate:
		return m.Config.PreCreateHook
	case lifecycleHookPostCreate:
		return m.Config.PostCreateHook
	case lifecycleHookPreRemove:
		return m.Config.PreRemoveHook
	case lifecycleHookPostRemove:
		return m.Config.PostRemoveHook
	default:
		return ""
	}
}

func (m *Manager) lifecycleHookDir(phase lifecycleHookPhase, wtPath string) string {
	switch phase {
	case lifecycleHookPreCreate, lifecycleHookPostRemove:
		return m.RepoDir
	case lifecycleHookPostCreate, lifecycleHookPreRemove:
		return wtPath
	default:
		return wtPath
	}
}

func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst)
	}
	return copyFile(src, dst, info.Mode())
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)

		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}

	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func elapsedStale(now, committed time.Time, days int64) bool {
	return !committed.IsZero() && !committed.After(now) && now.Sub(committed) >= time.Duration(days)*24*time.Hour
}
