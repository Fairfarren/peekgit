package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	"github.com/Fairfarren/peekgit/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
)

var (
	scheduleTick         = tea.Tick
	currentTime          = time.Now
	statFile             = os.Stat
	scanWorkspaceReposFn = func(cfg config.Config, paths []string) ([]workspace.RepoDir, error) {
		if cfg.WorkspaceMode {
			return workspace.ScanReposWithDepth(cfg.WorkspaceRoot, cfg.WorkspaceDepth)
		}
		return workspace.ScanRepos(paths)
	}
	runBrowserCommand = (*exec.Cmd).Run
	openBrowser       = func(url string) error {
		return runBrowserCommand(browserOpenCmd(url))
	}
	lookPath    = exec.LookPath
	execCommand = exec.Command
)

func tickMsgFunc(t time.Time) tea.Msg {
	return tickMsg(t)
}

func tickCmd(intervalSec int) tea.Cmd {
	return scheduleTick(time.Duration(intervalSec)*time.Second, tickMsgFunc)
}

func configWatchTickMsgFunc(t time.Time) tea.Msg {
	return configWatchTickMsg(t)
}

func configWatchTickCmd() tea.Cmd {
	return scheduleTick(time.Duration(configWatchIntervalSec)*time.Second, configWatchTickMsgFunc)
}

func (a *App) loadAccountRemoteCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		prs, errPR := a.gh.ListMyPullRequests(ctx)
		issues, errIssue := a.gh.ListMyIssues(ctx)
		prErrText := ""
		issueErrText := ""
		if errPR == ghprovider.ErrUnauthenticated || errIssue == ghprovider.ErrUnauthenticated {
			prErrText = "unauth"
			issueErrText = "unauth"
			prs = []model.AccountPullRequestItem{}
			issues = []model.AccountIssueItem{}
		} else {
			if errPR != nil {
				prErrText = errPR.Error()
			}
			if errIssue != nil {
				issueErrText = errIssue.Error()
			}
		}
		return accountRemoteLoadedMsg{prs: prs, items: issues, prErr: prErrText, issueErr: issueErrText}
	}
}

func (a *App) openWorkspaceTabCurrentURLCmd() tea.Cmd {
	url := ""
	if a.startTab == startTabPR && len(a.startPRs) > 0 {
		url = a.startPRs[a.startPRIdx].HTMLURL
	}
	if a.startTab == startTabIssue && len(a.startIssues) > 0 {
		url = a.startIssues[a.startIssueIdx].HTMLURL
	}
	return openURLCmd(url)
}

func (a *App) refreshAllCmd() tea.Cmd {
	a.refreshSeq++
	seq := a.refreshSeq
	a.loading = true
	a.repoRefreshing = make(map[string]bool)
	a.repoRefreshSeq = make(map[string]int)
	a.repoRefreshPending = 0

	if len(a.workspaces) == 0 || a.selectedWsIndex >= len(a.workspaces) {
		a.repos = []model.RepoStatus{}
		a.reposWorkspace = ""
		a.loading = false
		return nil
	}

	wsName := a.workspaces[a.selectedWsIndex]
	if wsName != a.reposWorkspace {
		a.repos = []model.RepoStatus{}
		a.selectedIndex = 0
	}
	a.reposWorkspace = wsName
	cfg := a.cfg
	paths := append([]string(nil), a.cfg.Global.Workspaces[wsName]...)

	return func() tea.Msg {
		repos, err := a.scanWorkspaceRepos(cfg, paths)
		if err != nil {
			return refreshDoneMsg{seq: seq, err: err}
		}
		return refreshDoneMsg{seq: seq, repos: repos}
	}
}

func (a *App) scanWorkspaceRepos(cfg config.Config, paths []string) ([]workspace.RepoDir, error) {
	return scanWorkspaceReposFn(cfg, paths)
}

func (a *App) refreshRepoCmd(req repoRefreshReq) tea.Cmd {
	return func() tea.Msg {
		a.refreshLimiter <- struct{}{}
		defer func() { <-a.refreshLimiter }()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		status := a.git.RefreshRepo(ctx, req.name, req.path)
		if a.gh.Authenticated() && status.Error != model.RepoErrNoRemote && status.Error != model.RepoErrNotARepo {
			owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, req.path)
			if err == nil {
				prs, errPR := a.gh.ListPRs(ctx, owner, rname)
				issues, errIssue := a.gh.ListIssues(ctx, owner, rname)
				if errPR == nil && errIssue == nil {
					prValue := len(prs)
					issueValue := len(issues)
					status.PROpen = &prValue
					status.IssueOpen = &issueValue
				}
			}
		}

		return repoRefreshDoneMsg{seq: req.seq, repoSeq: req.repoSeq, status: status}
	}
}

func dedupeRepoDirsByPath(repos []workspace.RepoDir) []workspace.RepoDir {
	seen := make(map[string]struct{}, len(repos))
	out := make([]workspace.RepoDir, 0, len(repos))
	for _, repo := range repos {
		if _, ok := seen[repo.Path]; ok {
			continue
		}
		seen[repo.Path] = struct{}{}
		out = append(out, repo)
	}
	return out
}

func (a *App) loadRemoteCmd(repo model.RepoStatus, forceRefresh bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, repo.Path)
		if err != nil {
			return remoteLoadedMsg{repoPath: repo.Path, remoteErr: "no-remote"}
		}
		if forceRefresh {
			a.gh.InvalidateRepo(owner, rname)
		}
		prs, errPR := a.gh.ListPRs(ctx, owner, rname)
		issues, errIssue := a.gh.ListIssues(ctx, owner, rname)
		remoteErr := ""
		var prOpen *int
		var issueOpen *int
		if errPR == ghprovider.ErrUnauthenticated || errIssue == ghprovider.ErrUnauthenticated {
			remoteErr = "unauth"
			prs = []model.PullRequestItem{}
			issues = []model.IssueItem{}
		} else if errPR != nil || errIssue != nil {
			remoteErr = "fetch"
		} else {
			prValue := len(prs)
			issueValue := len(issues)
			prOpen = &prValue
			issueOpen = &issueValue
		}
		return remoteLoadedMsg{
			repoPath:  repo.Path,
			prs:       prs,
			issues:    issues,
			remoteErr: remoteErr,
			prOpen:    prOpen,
			issueOpen: issueOpen,
		}
	}
}

func (a *App) loadPRDiffCmd(repo model.RepoStatus, number int, seq int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, repo.Path)
		if err != nil {
			return diffLoadedMsg{seq: seq, err: err}
		}
		return a.fetchDiffOrFiles(ctx, owner, rname, number, seq)
	}
}

func (a *App) loadAccountPRDiffCmd(repoFull string, number int, seq int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		parts := strings.Split(repoFull, "/")
		if len(parts) != 2 {
			return diffLoadedMsg{seq: seq, err: fmt.Errorf("invalid repo name: %s", repoFull)}
		}
		return a.fetchDiffOrFiles(ctx, parts[0], parts[1], number, seq)
	}
}

func (a *App) fetchDiffOrFiles(ctx context.Context, owner, repo string, number int, seq int) tea.Msg {
	diff, err := a.gh.PullRequestDiff(ctx, owner, repo, number)
	if err != nil && errors.Is(err, ghprovider.ErrDiffTooLarge) {
		ghFiles, err := a.gh.ListPRFiles(ctx, owner, repo, number)
		if err != nil {
			return diffLoadedMsg{seq: seq, err: err}
		}
		files := make([]FileDiff, 0, len(ghFiles))
		for _, f := range ghFiles {
			fd := FileDiff{
				Path:     f.GetFilename(),
				Content:  f.GetPatch(),
				AddLines: f.GetAdditions(),
				DelLines: f.GetDeletions(),
			}
			switch f.GetStatus() {
			case "added":
				fd.IsNew = true
			case "removed":
				fd.IsDelete = true
			}
			files = append(files, fd)
		}
		return diffLoadedMsg{seq: seq, files: files}
	}
	if err != nil {
		return diffLoadedMsg{seq: seq, err: err}
	}
	return diffLoadedMsg{seq: seq, content: diff}
}

func openURLCmd(url string) tea.Cmd {
	if strings.TrimSpace(url) == "" {
		return nil
	}
	return func() tea.Msg {
		if err := openBrowser(url); err != nil {
			return browserErrMsg{err: err}
		}
		return nil
	}
}

func (a *App) openCurrentURLCmd() tea.Cmd {
	url := ""
	if a.detailTab == tabPR && len(a.prList) > 0 {
		url = a.prList[a.detailPRIdx].HTMLURL
	}
	if a.detailTab == tabIssue && len(a.issues) > 0 {
		url = a.issues[a.detailISIdx].HTMLURL
	}
	return openURLCmd(url)
}

func browserOpenCmd(url string) *exec.Cmd {
	return browserOpenCmdForOS(runtime.GOOS, url)
}

func browserOpenCmdForOS(goos, url string) *exec.Cmd {
	if goos == "darwin" {
		return exec.Command("open", url)
	}
	if goos == "linux" {
		return exec.Command("xdg-open", url)
	}
	return exec.Command("cmd", "/c", "start", url)
}

func (a *App) workspaceCheckCmd() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(a.workspaces))
	for _, wsName := range a.workspaces {
		if a.workspaceChecking[wsName] {
			continue
		}
		a.workspaceChecking[wsName] = true
		paths := append([]string(nil), a.cfg.Global.Workspaces[wsName]...)
		cmds = append(cmds, a.workspaceCheckOneCmd(wsName, paths))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (a *App) workspaceCheckOneCmd(wsName string, paths []string) tea.Cmd {
	cfg := a.cfg
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		repos, err := a.scanWorkspaceRepos(cfg, paths)
		if err != nil || len(repos) == 0 {
			return workspaceCheckDoneMsg{workspace: wsName, hasUpdate: false}
		}

		// For performance, only sample up to 3 repos per workspace.
		maxCheck := min(3, len(repos))

		updateFound := false
		for _, repo := range repos[:maxCheck] {
			if a.git.HasRemoteUpdate(ctx, repo.Path) {
				updateFound = true
				break
			}
		}

		return workspaceCheckDoneMsg{workspace: wsName, hasUpdate: updateFound}
	}
}

func readConfigFileState(path string) (configFileState, error) {
	info, err := statFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return configFileState{exists: false}, nil
		}
		return configFileState{}, err
	}
	return configFileState{exists: true, modTime: info.ModTime(), size: info.Size()}, nil
}

func (a *App) reloadGlobalConfigCmd() tea.Cmd {
	path := a.configPath
	prev := a.configState
	return func() tea.Msg {
		if path == "" {
			resolved, err := config.ResolveConfigPath("")
			if err != nil {
				return configReloadedMsg{err: err}
			}
			path = resolved
		}
		state, err := readConfigFileState(path)
		if err != nil {
			return configReloadedMsg{err: err}
		}
		if state == prev {
			return configReloadedMsg{unchanged: true}
		}
		global, err := config.LoadGlobalConfigFromPath(path)
		return configReloadedMsg{state: state, global: global, err: err}
	}
}

func (a *App) pullCurrentCmd(repoPath string) tea.Cmd {
	return func() tea.Msg {
		if repoPath == "" {
			return pullDoneMsg{err: errors.New("no repo selected")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := a.git.Pull(ctx, repoPath)
		return pullDoneMsg{repoPath: repoPath, err: err}
	}
}

func (a *App) pullAllCmd(paths []string) tea.Cmd {
	copied := append([]string(nil), paths...)
	limit := max(1, a.cfg.Concurrency)
	return func() tea.Msg {
		errs := make([]error, len(copied))
		sem := make(chan struct{}, limit)
		var wg sync.WaitGroup
		for i, p := range copied {
			wg.Add(1)
			go func(idx int, repoPath string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				errs[idx] = a.git.Pull(ctx, repoPath)
			}(i, p)
		}
		wg.Wait()

		completed := 0
		failed := 0
		var lastErr error
		for _, err := range errs {
			if err != nil {
				failed++
				lastErr = err
			} else {
				completed++
			}
		}
		return pullAllDoneMsg{completed: completed, failed: failed, lastErr: lastErr}
	}
}

func (a *App) runLazygitCmd(repoPath string) tea.Cmd {
	if _, err := lookPath("lazygit"); err != nil {
		return func() tea.Msg {
			return lazygitDoneMsg{err: fmt.Errorf("lazygit 未安装，请先安装 lazygit: https://github.com/jesseduffield/lazygit")}
		}
	}

	c := execCommand("lazygit")
	c.Dir = repoPath
	return tea.ExecProcess(c, lazygitDoneFunc)
}

func lazygitDoneFunc(err error) tea.Msg {
	return lazygitDoneMsg{err: err}
}

type lazygitDoneMsg struct {
	err error
}
