package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fairfarren/peekgit/internal/cache"
	"github.com/Fairfarren/peekgit/internal/model"
	gh "github.com/google/go-github/v57/github"
	"golang.org/x/oauth2"
)

var ErrUnauthenticated = errors.New("unauthenticated")
var ErrDiffTooLarge = errors.New("diff-too-large")

var authCommandOutput = (*exec.Cmd).Output

var runGhAuthToken = func(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	out, err := authCommandOutput(cmd)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

type Client struct {
	client       *gh.Client
	auth         bool
	prCache      *cache.TTLCache[[]model.PullRequestItem]
	issueCache   *cache.TTLCache[[]model.IssueItem]
	diffCache    *cache.TTLCache[string]
	myPRCache    *cache.TTLCache[[]model.AccountPullRequestItem]
	myIssueCache *cache.TTLCache[[]model.AccountIssueItem]
	viewerCache  *cache.TTLCache[string]
}

func New(ctx context.Context, noGitHub bool) *Client {
	if noGitHub {
		return &Client{auth: false}
	}
	token := ResolveToken(ctx)
	if token == "" {
		return &Client{auth: false}
	}
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	tc := oauth2.NewClient(ctx, ts)
	return NewWithClient(gh.NewClient(tc))
}

func NewWithClient(ghc *gh.Client) *Client {
	if ghc == nil {
		return &Client{auth: false}
	}
	return &Client{
		client:       ghc,
		auth:         true,
		prCache:      cache.NewTTLCache[[]model.PullRequestItem](time.Minute),
		issueCache:   cache.NewTTLCache[[]model.IssueItem](time.Minute),
		diffCache:    cache.NewTTLCache[string](time.Minute),
		myPRCache:    cache.NewTTLCache[[]model.AccountPullRequestItem](time.Minute),
		myIssueCache: cache.NewTTLCache[[]model.AccountIssueItem](time.Minute),
		viewerCache:  cache.NewTTLCache[string](time.Minute),
	}
}

func ResolveToken(ctx context.Context) string {
	if token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); token != "" {
		return token
	}
	if token := strings.TrimSpace(os.Getenv("GH_TOKEN")); token != "" {
		return token
	}
	ghCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	token, err := runGhAuthToken(ghCtx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(token)
}

func (c *Client) Authenticated() bool { return c.auth && c.client != nil }

func (c *Client) InvalidateRepo(owner string, repo string) {
	cacheKey := owner + "/" + repo
	if c.prCache != nil {
		c.prCache.Delete(cacheKey)
	}
	if c.issueCache != nil {
		c.issueCache.Delete(cacheKey)
	}
}

func (c *Client) InvalidateAccount() {
	if c.myPRCache != nil {
		c.myPRCache.Clear()
	}
	if c.myIssueCache != nil {
		c.myIssueCache.Clear()
	}
}

func (c *Client) ListPRs(ctx context.Context, owner string, repo string) ([]model.PullRequestItem, error) {
	if !c.Authenticated() {
		return nil, ErrUnauthenticated
	}
	cacheKey := owner + "/" + repo
	if v, ok := c.prCache.Get(cacheKey, time.Now()); ok {
		return v, nil
	}
	opt := &gh.PullRequestListOptions{State: "open", ListOptions: gh.ListOptions{PerPage: 50}}
	prs, _, err := c.client.PullRequests.List(ctx, owner, repo, opt)
	if err != nil {
		return nil, err
	}
	out := make([]model.PullRequestItem, 0, len(prs))
	for _, pr := range prs {
		out = append(out, model.PullRequestItem{
			Number:     pr.GetNumber(),
			Title:      pr.GetTitle(),
			Author:     pr.GetUser().GetLogin(),
			UpdatedAt:  pr.GetUpdatedAt().Time,
			Draft:      pr.GetDraft(),
			HTMLURL:    pr.GetHTMLURL(),
			HeadBranch: pr.GetHead().GetRef(),
			BaseBranch: pr.GetBase().GetRef(),
		})
	}
	c.prCache.Set(cacheKey, out, time.Now())
	return out, nil
}

func (c *Client) ListIssues(ctx context.Context, owner string, repo string) ([]model.IssueItem, error) {
	if !c.Authenticated() {
		return nil, ErrUnauthenticated
	}
	cacheKey := owner + "/" + repo
	if v, ok := c.issueCache.Get(cacheKey, time.Now()); ok {
		return v, nil
	}
	const targetCount = 50
	const maxPages = 5
	opt := &gh.IssueListByRepoOptions{State: "open", ListOptions: gh.ListOptions{PerPage: targetCount}}
	out := make([]model.IssueItem, 0, targetCount)
	for page := 0; page < maxPages; page++ {
		items, resp, err := c.client.Issues.ListByRepo(ctx, owner, repo, opt)
		if err != nil {
			return nil, err
		}
		out = appendIssuesPage(out, items, targetCount)
		if len(out) >= targetCount || resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	c.issueCache.Set(cacheKey, out, time.Now())
	return out, nil
}

func appendIssuesPage(dst []model.IssueItem, items []*gh.Issue, limit int) []model.IssueItem {
	for _, it := range items {
		if it.IsPullRequest() {
			continue
		}
		labels := make([]string, 0, len(it.Labels))
		for _, l := range it.Labels {
			labels = append(labels, l.GetName())
		}
		dst = append(dst, model.IssueItem{
			Number:    it.GetNumber(),
			Title:     it.GetTitle(),
			Labels:    labels,
			UpdatedAt: it.GetUpdatedAt().Time,
			HTMLURL:   it.GetHTMLURL(),
			Body:      it.GetBody(),
		})
		if len(dst) >= limit {
			break
		}
	}
	return dst
}

func (c *Client) PullRequestDiff(ctx context.Context, owner string, repo string, number int) (string, error) {
	if !c.Authenticated() {
		return "", ErrUnauthenticated
	}
	cacheKey := owner + "/" + repo + "/" + strconv.Itoa(number)
	if v, ok := c.diffCache.Get(cacheKey, time.Now()); ok {
		return v, nil
	}
	raw, resp, err := c.client.PullRequests.GetRaw(ctx, owner, repo, number, gh.RawOptions{Type: gh.Diff})
	if err != nil {
		if resp != nil && resp.StatusCode == 406 {
			return "", ErrDiffTooLarge
		}
		return "", err
	}
	c.diffCache.Set(cacheKey, raw, time.Now())
	return raw, nil
}

func (c *Client) ListPRFiles(ctx context.Context, owner string, repo string, number int) ([]*gh.CommitFile, error) {
	if !c.Authenticated() {
		return nil, ErrUnauthenticated
	}
	opt := &gh.ListOptions{PerPage: 100}
	var allFiles []*gh.CommitFile
	for {
		files, resp, err := c.client.PullRequests.ListFiles(ctx, owner, repo, number, opt)
		if err != nil {
			return nil, fmt.Errorf("list PR files: %w", err)
		}
		allFiles = append(allFiles, files...)
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	return allFiles, nil
}

func (c *Client) ListMyPullRequests(ctx context.Context) ([]model.AccountPullRequestItem, error) {
	if !c.Authenticated() {
		return nil, ErrUnauthenticated
	}
	login, err := c.currentViewerLogin(ctx)
	if err != nil {
		return nil, err
	}
	cacheKey := "my-prs:" + login
	if v, ok := c.myPRCache.Get(cacheKey, time.Now()); ok {
		return v, nil
	}

	query := "is:pr is:open author:" + login
	opt := &gh.SearchOptions{Sort: "updated", Order: "desc", ListOptions: gh.ListOptions{PerPage: 50}}
	result, _, err := c.client.Search.Issues(ctx, query, opt)
	if err != nil {
		return nil, err
	}

	const maxConcurrency = 5
	items := make([]model.AccountPullRequestItem, len(result.Issues))
	keep := make([]bool, len(result.Issues))
	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	for i, it := range result.Issues {
		wg.Add(1)
		go func(idx int, issue *gh.Issue) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			items[idx], keep[idx] = c.parseAccountPRItem(ctx, issue)
		}(i, it)
	}
	wg.Wait()

	out := make([]model.AccountPullRequestItem, 0, len(result.Issues))
	for i, ok := range keep {
		if ok {
			out = append(out, items[i])
		}
	}

	c.myPRCache.Set(cacheKey, out, time.Now())
	return out, nil
}

func (c *Client) parseAccountPRItem(ctx context.Context, it *gh.Issue) (model.AccountPullRequestItem, bool) {
	if it.GetPullRequestLinks() == nil || !strings.EqualFold(it.GetState(), "open") {
		return model.AccountPullRequestItem{}, false
	}
	repoFull := repositoryFullNameFromURL(it.GetRepositoryURL())
	ciStatus := c.pullRequestCIState(ctx, repoFull, it.GetNumber())
	return model.AccountPullRequestItem{
		Number:     it.GetNumber(),
		Title:      it.GetTitle(),
		RepoFull:   repoFull,
		UpdatedAt:  it.GetUpdatedAt().Time,
		HTMLURL:    it.GetHTMLURL(),
		StateLabel: strings.ToUpper(it.GetState()),
		CIStatus:   ciStatus,
	}, true
}

func (c *Client) ListMyIssues(ctx context.Context) ([]model.AccountIssueItem, error) {
	if !c.Authenticated() {
		return nil, ErrUnauthenticated
	}
	login, err := c.currentViewerLogin(ctx)
	if err != nil {
		return nil, err
	}
	cacheKey := "my-issues:" + login
	if v, ok := c.myIssueCache.Get(cacheKey, time.Now()); ok {
		return v, nil
	}

	authorIssues, assigneeIssues, err := c.searchAuthorAndAssignee(ctx, login)
	if err != nil {
		return nil, err
	}

	merged := make(map[string]model.AccountIssueItem)
	for _, it := range authorIssues {
		collectIssue(merged, it, login)
	}
	for _, it := range assigneeIssues {
		collectIssue(merged, it, login)
	}

	out := sortAccountIssues(merged)
	c.myIssueCache.Set(cacheKey, out, time.Now())
	return out, nil
}

func sortAccountIssues(merged map[string]model.AccountIssueItem) []model.AccountIssueItem {
	out := make([]model.AccountIssueItem, 0, len(merged))
	for _, it := range merged {
		out = append(out, it)
	}
	sort.Slice(out, func(i int, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func (c *Client) searchAuthorAndAssignee(ctx context.Context, login string) ([]*gh.Issue, []*gh.Issue, error) {
	queryAuthor := "is:issue is:open author:" + login
	queryAssignee := "is:issue is:open assignee:" + login
	opt := &gh.SearchOptions{Sort: "updated", Order: "desc", ListOptions: gh.ListOptions{PerPage: 50}}
	authorResult, _, err := c.client.Search.Issues(ctx, queryAuthor, opt)
	if err != nil {
		return nil, nil, err
	}
	assigneeResult, _, err := c.client.Search.Issues(ctx, queryAssignee, opt)
	if err != nil {
		return nil, nil, err
	}
	return authorResult.Issues, assigneeResult.Issues, nil
}

func isAssignedTo(it *gh.Issue, login string) bool {
	for _, assignee := range it.Assignees {
		if strings.EqualFold(assignee.GetLogin(), login) {
			return true
		}
	}
	return false
}

func collectIssue(merged map[string]model.AccountIssueItem, it *gh.Issue, login string) {
	if it.GetPullRequestLinks() != nil || !strings.EqualFold(it.GetState(), "open") {
		return
	}

	repoFull := repositoryFullNameFromURL(it.GetRepositoryURL())
	key := repoFull + "#" + strconv.Itoa(it.GetNumber())

	assignedToMe := isAssignedTo(it, login)
	createdByMe := strings.EqualFold(it.GetUser().GetLogin(), login)
	state := strings.ToUpper(it.GetState())
	labels := issueLabelNames(it)

	if existing, ok := merged[key]; ok {
		existing.CreatedByMe = existing.CreatedByMe || createdByMe
		existing.AssignedToMe = existing.AssignedToMe || assignedToMe
		if it.GetUpdatedAt().After(existing.UpdatedAt) {
			existing.UpdatedAt = it.GetUpdatedAt().Time
			existing.Title = it.GetTitle()
			existing.Labels = labels
			existing.HTMLURL = it.GetHTMLURL()
			existing.StateLabel = state
		}
		existing.StateLabel = buildIssueStateLabel(state, existing.CreatedByMe, existing.AssignedToMe)
		merged[key] = existing
		return
	}

	merged[key] = model.AccountIssueItem{
		Number:       it.GetNumber(),
		Title:        it.GetTitle(),
		Labels:       labels,
		RepoFull:     repoFull,
		UpdatedAt:    it.GetUpdatedAt().Time,
		HTMLURL:      it.GetHTMLURL(),
		StateLabel:   buildIssueStateLabel(state, createdByMe, assignedToMe),
		CreatedByMe:  createdByMe,
		AssignedToMe: assignedToMe,
	}
}

func buildIssueStateLabel(state string, createdByMe bool, assignedToMe bool) string {
	stateLabel := strings.TrimSpace(state)
	if stateLabel == "" {
		stateLabel = "OPEN"
	}
	switch {
	case createdByMe && assignedToMe:
		return stateLabel + " | 我创建+指派我"
	case createdByMe:
		return stateLabel + " | 我创建"
	case assignedToMe:
		return stateLabel + " | 指派我"
	default:
		return stateLabel
	}
}

func issueLabelNames(it *gh.Issue) []string {
	out := make([]string, 0, len(it.Labels))
	for _, l := range it.Labels {
		name := strings.TrimSpace(l.GetName())
		if name == "" {
			continue
		}
		out = append(out, name)
	}
	return out
}

func (c *Client) pullRequestCIState(ctx context.Context, repoFull string, number int) string {
	owner, repo, ok := splitRepoFull(repoFull)
	if !ok {
		return "UNKNOWN"
	}
	pr, _, err := c.client.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return "UNKNOWN"
	}
	sha := strings.TrimSpace(pr.GetHead().GetSHA())
	if sha == "" {
		return "UNKNOWN"
	}
	var checkRuns []*gh.CheckRun
	if cr, _, crErr := c.client.Checks.ListCheckRunsForRef(ctx, owner, repo, sha, nil); crErr == nil {
		checkRuns = cr.CheckRuns
	}
	var combined *gh.CombinedStatus
	if st, _, stErr := c.client.Repositories.GetCombinedStatus(ctx, owner, repo, sha, nil); stErr == nil {
		combined = st
	}
	return summarizeCIState(checkRuns, combined)
}

func summarizeCIState(checkRuns []*gh.CheckRun, combined *gh.CombinedStatus) string {
	return mergeCIState(summarizeCheckRuns(checkRuns), classifyCombinedStatus(combined))
}

func summarizeCheckRuns(checkRuns []*gh.CheckRun) string {
	best := "UNKNOWN"
	for _, cr := range checkRuns {
		best = mergeCIState(best, classifyCheckRun(cr))
	}
	return best
}

func classifyCheckRun(cr *gh.CheckRun) string {
	status := strings.ToLower(strings.TrimSpace(cr.GetStatus()))
	if status != "completed" {
		return "PENDING"
	}
	switch strings.ToLower(strings.TrimSpace(cr.GetConclusion())) {
	case "failure", "timed_out", "cancelled", "action_required":
		return "FAILURE"
	case "success", "neutral", "skipped":
		return "SUCCESS"
	default:
		return "UNKNOWN"
	}
}

func classifyCombinedStatus(combined *gh.CombinedStatus) string {
	if combined == nil {
		return "UNKNOWN"
	}
	switch strings.ToLower(strings.TrimSpace(combined.GetState())) {
	case "failure", "error":
		return "FAILURE"
	case "pending":
		if len(combined.Statuses) > 0 {
			return "PENDING"
		}
		return "UNKNOWN"
	case "success":
		return "SUCCESS"
	default:
		return "UNKNOWN"
	}
}

func mergeCIState(a, b string) string {
	for _, target := range []string{"FAILURE", "PENDING", "SUCCESS"} {
		if a == target || b == target {
			return target
		}
	}
	return "UNKNOWN"
}

func (c *Client) currentViewerLogin(ctx context.Context) (string, error) {
	if v, ok := c.viewerCache.Get("viewer", time.Now()); ok && strings.TrimSpace(v) != "" {
		return v, nil
	}
	user, _, err := c.client.Users.Get(ctx, "")
	if err != nil {
		return "", err
	}
	login := strings.TrimSpace(user.GetLogin())
	if login == "" {
		return "", errors.New("empty viewer login")
	}
	c.viewerCache.Set("viewer", login, time.Now())
	return login, nil
}

func repositoryFullNameFromURL(repoURL string) string {
	trimmed := strings.TrimSpace(repoURL)
	if trimmed == "" {
		return "-"
	}
	idx := strings.Index(trimmed, "/repos/")
	if idx < 0 {
		return "-"
	}
	tail := strings.Trim(trimmed[idx+len("/repos/"):], "/")
	parts := strings.Split(tail, "/")
	if len(parts) < 2 {
		return "-"
	}
	return parts[0] + "/" + parts[1]
}

func splitRepoFull(repoFull string) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(repoFull), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
