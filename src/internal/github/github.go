// Package github provides a client for interacting with the GitHub API.
package github

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/shurcooL/githubv4"
)

type CloseIssueReason string

const (
	CloseIssueReasonCompleted  CloseIssueReason = "completed"
	CloseIssueReasonNotPlanned CloseIssueReason = "not_planned"
)

// FetchPublishedReleases fetches all published releases for the given repository.
// This will fetch all releases, ignoring those that are marked as draft or prerelease, across all pages.
func (c Client) FetchPublishedReleases(owner string, repoName string) (releases []GHRelease, err error) {
	variables := map[string]interface{}{
		"owner":     githubv4.String(owner),
		"name":      githubv4.String(repoName),
		"perPage":   githubv4.Int(100),
		"endCursor": (*githubv4.String)(nil),
	}
	done := c.apiThrottle()
	defer done()

	logger := c.log.With(slog.String("owner", owner), slog.String("repo", repoName))

	for {
		var query GHRepository
		if err := c.ghClient.Query(c.ctx, &query, variables); err != nil {
			return nil, fmt.Errorf("failed to fetch releases for %s/%s: %w", owner, repoName, err)
		}

		logger.Info("Checking for possible new releases", slog.Int("releases", len(query.Repository.Releases.Nodes)))

		for _, r := range query.Repository.Releases.Nodes {
			if r.IsDraft || r.IsPrerelease {
				continue
			}

			logger.Info("Release fetched", slog.String("release", r.TagName), slog.String("created", r.CreatedAt.String()))
			releases = append(releases, r)
		}

		if !query.Repository.Releases.PageInfo.HasNextPage {
			logger.Info("No more releases to fetch")
			break
		}

		variables["endCursor"] = githubv4.String(query.Repository.Releases.PageInfo.EndCursor)
	}

	logger.Info("Releases fetched", slog.Int("releases", len(releases)))
	return releases, nil
}

func (c Client) AddIssueComment(owner, repo, comment string, issueNumber int) error {
	issueID, err := c.fetchIssueID(owner, repo, issueNumber)
	if err != nil {
		return err
	}
	var m GHIssueComment
	input := githubv4.AddCommentInput{
		SubjectID: issueID,
		Body:      githubv4.String(comment),
	}

	return c.ghClient.Mutate(c.ctx, &m, input, nil)
}

func (c Client) AddPullRequestComment(owner, repo, comment string, prNumber int) error {
	prID, err := c.fetchPullRequestID(owner, repo, prNumber)
	if err != nil {
		return err
	}
	var m GHIssueComment
	input := githubv4.AddCommentInput{
		SubjectID: prID,
		Body:      githubv4.String(comment),
	}

	return c.ghClient.Mutate(c.ctx, &m, input, nil)
}

func (c Client) CloseIssue(owner, repo string, issueNumber int, closingReason CloseIssueReason) error {
	reason, err := convertReason(closingReason)
	if err != nil {
		return err
	}
	issueID, err := c.fetchIssueID(owner, repo, issueNumber)
	if err != nil {
		return err
	}
	var m GHCloseIssue
	input := githubv4.CloseIssueInput{
		IssueID:     issueID,
		StateReason: &reason,
	}

	return c.ghClient.Mutate(c.ctx, &m, input, nil)
}

func (c Client) getRepositoryID(owner, repo string) (githubv4.ID, error) {
	var q GHRepositoryID
	variables := map[string]any{
		"owner": githubv4.String(owner),
		"repo":  githubv4.String(repo),
	}

	if err := c.ghClient.Query(c.ctx, &q, variables); err != nil {
		return nil, err
	}

	return q.Repository.ID, nil
}

func (c Client) CreatePullRequest(
	owner, repo string,
	baseBranch string,
	headBranch string,
	title string,
	body string,
	draft bool,
) (int32, error) {
	repoID, err := c.getRepositoryID(owner, repo)
	if err != nil {
		return 0, err
	}
	var m GHCreatePullRequest
	input := githubv4.CreatePullRequestInput{
		RepositoryID: repoID,
		BaseRefName:  githubv4.String(baseBranch),
		HeadRefName:  githubv4.String(headBranch),
		Title:        githubv4.String(title),
		Body:         githubv4.NewString(githubv4.String(body)),
		Draft:        githubv4.NewBoolean(githubv4.Boolean(draft)),
	}

	if err := c.ghClient.Mutate(c.ctx, &m, input, nil); err != nil {
		return 0, err
	}

	return int32(m.CreatePullRequest.PullRequest.Number), nil
}

func (c Client) LockIssue(owner, repo string, issueNumber int) error {
	issueID, err := c.fetchIssueID(owner, repo, issueNumber)
	if err != nil {
		return err
	}
	var m GHLockIssue
	input := githubv4.LockLockableInput{
		LockableID: issueID,
	}

	return c.ghClient.Mutate(c.ctx, &m, input, nil)
}

func (c Client) PRChangedFiles(owner, repo string, prNumber int) ([]string, error) {
	var files []string
	var cursor *githubv4.String
	for {
		var q GHPullRequestFiles
		variables := map[string]any{
			"owner":    githubv4.String(owner),
			"repo":     githubv4.String(repo),
			"prNumber": githubv4.Int(prNumber),
			"after":    cursor,
		}
		if err := c.ghClient.Query(c.ctx, &q, variables); err != nil {
			return nil, err
		}
		for _, n := range q.Repository.PullRequest.Files.Nodes {
			files = append(files, string(n.Path))
		}
		if !q.Repository.PullRequest.Files.PageInfo.HasNextPage {
			break
		}
		cursor = &q.Repository.PullRequest.Files.PageInfo.EndCursor
	}

	return files, nil
}

func (c Client) fetchIssueID(owner, repo string, number int) (githubv4.ID, error) {
	var q GHIssue
	variables := map[string]any{
		"owner":       githubv4.String(owner),
		"repo":        githubv4.String(repo),
		"issueNumber": githubv4.Int(number),
	}

	if err := c.ghClient.Query(c.ctx, &q, variables); err != nil {
		return nil, err
	}

	return q.Repository.Issue.ID, nil
}

func (c Client) fetchPullRequestID(owner, repo string, prNumber int) (githubv4.ID, error) {
	var q GHPullRequest
	variables := map[string]any{
		"owner":    githubv4.String(owner),
		"repo":     githubv4.String(repo),
		"prNumber": githubv4.Int(prNumber),
	}

	if err := c.ghClient.Query(c.ctx, &q, variables); err != nil {
		return nil, err
	}

	return q.Repository.PullRequest.ID, nil
}

func convertReason(reason CloseIssueReason) (githubv4.IssueClosedStateReason, error) {
	switch reason {
	case CloseIssueReasonCompleted:
		return githubv4.IssueClosedStateReasonCompleted, nil
	case CloseIssueReasonNotPlanned:
		return githubv4.IssueClosedStateReasonNotPlanned, nil
	}
	return "", fmt.Errorf("invalid issue closing reason: %s", reason)
}

// GHRelease represents a release on GitHub.
// This provides details about the release, including its tag name, release assets, and its release status (draft, prerelease, etc.).
type GHRelease struct {
	ID            string // The ID of the release.
	TagName       string // The tag name associated with the release.
	ReleaseAssets struct {
		Nodes []ReleaseAsset // A list of assets for the release.
	} `graphql:"releaseAssets(first:100)"`
	IsDraft      bool     // Indicates if the release is a draft.
	IsLatest     bool     // Indicates if the release is the latest.
	IsPrerelease bool     // Indicates if the release is a prerelease.
	TagCommit    struct { // The commit associated with the release tag.
		TarballUrl string //nolint:revive,staticcheck // This is a struct provided by the GitHub GraphQL API.
	}
	CreatedAt time.Time // The time the release was created.
}

// ReleaseAsset represents a single asset within a GitHub release.
// This includes details such as the download URL and the name of the asset.
type ReleaseAsset struct {
	ID          string // The ID of the asset.
	DownloadURL string // The URL to download the asset.
	Name        string // The name of the asset.
}

// GHRepository encapsulates GitHub repository details with a focus on its releases.
// This is structured to align with the expected response format from GitHub's GraphQL API.
type GHRepository struct {
	Repository struct {
		Releases struct {
			PageInfo struct {
				HasNextPage bool   // Indicates if there are more pages of releases.
				EndCursor   string // The cursor for pagination.
			}
			Nodes []GHRelease // A list of GitHub releases.
		} `graphql:"releases(first: $perPage, orderBy: {field: CREATED_AT, direction: DESC}, after: $endCursor)"`
	} `graphql:"repository(owner: $owner, name: $name)"`
}

type GHRepositoryID struct {
	Repository struct {
		ID githubv4.ID
	} `graphql:"repository(owner: $owner, name: $repo)"`
}

type GHIssue struct {
	Repository struct {
		Issue struct {
			ID githubv4.ID
		} `graphql:"issue(number: $issueNumber)"`
	} `graphql:"repository(owner: $owner, name: $repo)"`
}

type GHIssueComment struct {
	AddComment struct {
		CommentEdge struct {
			Node struct {
				ID   githubv4.ID
				URL  githubv4.URI
				Body githubv4.String
			}
		}
	} `graphql:"addComment(input: $input)"`
}

type GHCloseIssue struct {
	CloseIssue struct {
		Issue struct {
			ID     githubv4.ID
			Number githubv4.Int
			Closed githubv4.Boolean
			URL    githubv4.URI
		}
	} `graphql:"closeIssue(input: $input)"`
}

type GHCreatePullRequest struct {
	CreatePullRequest struct {
		PullRequest struct {
			ID     githubv4.ID
			Number githubv4.Int
			URL    githubv4.URI
			Title  githubv4.String
			Body   githubv4.String
		}
	} `graphql:"createPullRequest(input: $input)"`
}

type GHLockIssue struct {
	LockLockable struct {
		LockedRecord struct {
			Locked githubv4.Boolean
		}
	} `graphql:"lockLockable(input: $input)"`
}

type GHPullRequestFiles struct {
	Repository struct {
		PullRequest struct {
			Files struct {
				PageInfo struct {
					EndCursor   githubv4.String
					HasNextPage githubv4.Boolean
				}
				Nodes []struct {
					Path      githubv4.String
					Additions githubv4.Int
					Deletions githubv4.Int
				}
			} `graphql:"files(first: 100, after: $after)"`
		} `graphql:"pullRequest(number: $prNumber)"`
	} `graphql:"repository(owner: $owner, name: $repo)"`
}

type GHPullRequest struct {
	Repository struct {
		PullRequest struct {
			ID githubv4.ID
		} `graphql:"pullRequest(number: $prNumber)"`
	} `graphql:"repository(owner: $owner, name: $repo)"`
}
