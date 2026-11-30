package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/yoskeoka/ww/workspace"
	"github.com/yoskeoka/ww/worktree"
)

const (
	cdNamedLookupRetryCount    = 5
	cdNamedLookupRetryInterval = 100 * time.Millisecond

	cdTestRetryCountEnv    = "WW_TEST_CD_NAMED_LOOKUP_RETRY_COUNT"
	cdTestRetryIntervalEnv = "WW_TEST_CD_NAMED_LOOKUP_RETRY_INTERVAL_MS"
	cdTestMissMarkerEnv    = "WW_TEST_CD_NAMED_LOOKUP_MISS_MARKER"
	cdTestRetryReleaseEnv  = "WW_TEST_CD_NAMED_LOOKUP_RETRY_RELEASE"
	cdTestWaitPollInterval = 10 * time.Millisecond
)

var cdSleep = time.Sleep

func cdCmd() command {
	fset := pflag.NewFlagSet(mainCmdName+" cd", pflag.ContinueOnError)
	jsonFlag := fset.Bool("json", false, "Output JSON")
	repo := fset.String("repo", "", "Target a detected workspace repository by name")
	fset.Usage = func() {
		out := fset.Output()
		fmt.Fprintln(out, "Print a worktree path for shell navigation")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Usage:")
		fmt.Fprintln(out, "  ww cd [flags] [branch]")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Examples:")
		fmt.Fprintln(out, "  ww cd")
		fmt.Fprintln(out, "  ww cd feat/my-feature")
		fmt.Fprintln(out, "  ww cd --repo backend feat/my-feature")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Notes:")
		fmt.Fprintln(out, "  - ww cd prints the path of an existing worktree")
		fmt.Fprintln(out, "  - to create and enter in one step, use cd \"$(ww create -q feat/my-feature)\"")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Flags:")
		fset.PrintDefaults()
	}

	return command{
		name:        "cd",
		description: "Print a worktree path for shell navigation",
		fset:        fset,
		fn: func(args []string, glOpts *globalOpts) error {
			if err := parseFlags(fset, args); err != nil {
				return err
			}
			glOpts.json = glOpts.json || *jsonFlag

			remaining := fset.Args()
			if len(remaining) > 1 {
				return fmt.Errorf("usage: ww cd [flags] [branch]")
			}

			requireRepo := len(remaining) == 0 && *repo == ""
			mgr, err := managerForSelectedRepo(*repo, requireRepo, glOpts.sandbox)
			if err != nil {
				return err
			}

			var info *worktree.WorktreeInfo
			if len(remaining) == 0 {
				info, err = mgr.MostRecent(glOpts.json)
			} else if *repo == "" && mgr.Workspace != nil && mgr.Workspace.Mode == workspace.ModeWorkspace {
				info, err = findNamedWorktreeAcrossWorkspaceForOutput(mgr, remaining[0], glOpts.json)
			} else {
				info, err = findNamedWorktreeForOutput(mgr, remaining[0], glOpts.json)
			}
			if err != nil {
				return err
			}

			if glOpts.json {
				return outputJSON(glOpts.output, info)
			}
			fmt.Fprintln(glOpts.output, info.Path)
			return nil
		},
	}
}

func findNamedWorktreeForOutput(mgr *worktree.Manager, branch string, withStatus bool) (*worktree.WorktreeInfo, error) {
	info, err := findNamedWorktreeWithRetry(func() (*worktree.WorktreeInfo, error) {
		return mgr.FindByName(branch, false)
	})
	if err != nil || !withStatus {
		return info, err
	}
	return mgr.FindByName(branch, true)
}

type cdWorkspaceRepo struct {
	name    string
	manager *worktree.Manager
}

type cdWorkspaceMatch struct {
	repo cdWorkspaceRepo
	info *worktree.WorktreeInfo
}

func findNamedWorktreeAcrossWorkspaceForOutput(mgr *worktree.Manager, branch string, withStatus bool) (*worktree.WorktreeInfo, error) {
	repos := make([]cdWorkspaceRepo, 0, len(mgr.Workspace.Repos))
	for _, repo := range mgr.Workspace.Repos {
		repoManager, err := managerForRepo(mgr, repo.Name)
		if err != nil {
			return nil, fmt.Errorf("repository %q: %w", repo.Name, err)
		}
		repos = append(repos, cdWorkspaceRepo{name: repo.Name, manager: repoManager})
	}

	var selectedRepo cdWorkspaceRepo
	info, err := findNamedWorktreeWithRetry(func() (*worktree.WorktreeInfo, error) {
		matches := make([]cdWorkspaceMatch, 0, 1)
		var missErr error
		for _, repo := range repos {
			candidate, err := repo.manager.FindByName(branch, false)
			if err != nil {
				if isNamedWorktreeMiss(err) {
					missErr = err
					continue
				}
				return nil, fmt.Errorf("repository %q: %w", repo.name, err)
			}
			matches = append(matches, cdWorkspaceMatch{repo: repo, info: candidate})
		}

		if len(matches) == 0 {
			if missErr != nil {
				return nil, missErr
			}
			return nil, fmt.Errorf("no worktree found for branch %q", strings.TrimPrefix(branch, "refs/heads/"))
		}
		if len(matches) > 1 {
			repoNames := make([]string, 0, len(matches))
			for _, match := range matches {
				repoNames = append(repoNames, match.repo.name)
			}
			sort.Strings(repoNames)
			normalizedBranch := strings.TrimPrefix(branch, "refs/heads/")
			return nil, fmt.Errorf("branch %q is ambiguous across workspace repositories %s; disambiguate with `ww cd --repo <repo> %s`", normalizedBranch, strings.Join(repoNames, ", "), normalizedBranch)
		}

		selectedRepo = matches[0].repo
		return matches[0].info, nil
	})
	if err != nil || !withStatus {
		return info, err
	}

	info, err = selectedRepo.manager.FindByName(branch, true)
	if err != nil {
		return nil, fmt.Errorf("repository %q: %w", selectedRepo.name, err)
	}
	return info, nil
}

func findNamedWorktreeWithRetry(find func() (*worktree.WorktreeInfo, error)) (*worktree.WorktreeInfo, error) {
	cfg := cdNamedLookupRetryConfigFromEnv()
	info, err := find()
	if err == nil || !isNamedWorktreeMiss(err) {
		return info, err
	}
	maybeSignalCDRetryTestHook()

	for i := 0; i < cfg.retryCount; i++ {
		cdSleep(cfg.retryInterval)
		info, err = find()
		if err == nil || !isNamedWorktreeMiss(err) {
			return info, err
		}
	}
	return nil, err
}

func isNamedWorktreeMiss(err error) bool {
	return strings.Contains(err.Error(), "no worktree found for branch ")
}

type cdNamedLookupRetryConfig struct {
	retryCount    int
	retryInterval time.Duration
}

func cdNamedLookupRetryConfigFromEnv() cdNamedLookupRetryConfig {
	cfg := cdNamedLookupRetryConfig{
		retryCount:    cdNamedLookupRetryCount,
		retryInterval: cdNamedLookupRetryInterval,
	}

	if count, ok := parsePositiveIntEnv(cdTestRetryCountEnv); ok {
		cfg.retryCount = count
	}
	if intervalMS, ok := parsePositiveIntEnv(cdTestRetryIntervalEnv); ok {
		cfg.retryInterval = time.Duration(intervalMS) * time.Millisecond
	}
	return cfg
}

func parsePositiveIntEnv(name string) (int, bool) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func maybeSignalCDRetryTestHook() {
	markerPath := strings.TrimSpace(os.Getenv(cdTestMissMarkerEnv))
	releasePath := strings.TrimSpace(os.Getenv(cdTestRetryReleaseEnv))
	if markerPath == "" && releasePath == "" {
		return
	}

	if markerPath != "" {
		_ = os.WriteFile(markerPath, []byte("miss\n"), 0644)
	}
	if releasePath == "" {
		return
	}

	for {
		if _, err := os.Stat(releasePath); err == nil {
			return
		}
		cdSleep(cdTestWaitPollInterval)
	}
}
