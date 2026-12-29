package submission

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/opentofu/registry-stable/internal/backends/submission/generator"
	"github.com/opentofu/registry-stable/internal/git"
	"github.com/opentofu/registry-stable/internal/github"
)

const (
	gitUsername  = "OpenTofu Automation"
	gitUseremail = "no-reply@opentofu.org"
)

// beforePullRequestCheck is a simple function that can be passed into the generic Submission#run to be executed
// before creating the PR.
// At the time of writing, this is not intended to stop the execution, but is more of a mechanism to do additional
// actions before creating the PR.
type beforePullRequestCheck func(generator.Namespacer)

var noOpBeforePRCheck = beforePullRequestCheck(func(namespacer generator.Namespacer) {})

type Submission struct {
	logger *slog.Logger
	ctx    context.Context

	ghClient github.Client

	repoName    string
	repoOwner   string
	repoDir     string
	issueBody   string
	issueNumber int
	issueTitle  string
	runURL      string

	registryDir string
}

// Parse handles the parsing of the CLI flags and the initialisation of the required components.
// Since both, the module and provider submission, make use of the same flags, this is common for both commands.
func (s *Submission) Parse() {
	s.logger = slog.New(slog.NewJSONHandler(os.Stdout, nil))
	s.ctx = context.Background()

	repoName := flag.String("repo-name", "registry", "Repository name where this script will run into")
	repoOwner := flag.String("repo-owner", "opentofu", "The owner of the repository")
	repoDir := flag.String("repo-dir", "../", "Directory containing the registry data")
	issueBody := flag.String("issue-body", "", "The content of the submitted issue")
	issueNumber := flag.Int("issue-number", -1, "The number of the issue that triggered this script")
	issueTitle := flag.String("issue-title", "", "The title of the submitted issue")
	runURL := flag.String("run-url", "", "The URL of the run that triggered this script")

	flag.Parse()

	s.repoName = *repoName
	s.repoOwner = *repoOwner
	s.repoDir = *repoDir
	s.issueBody = *issueBody
	s.issueNumber = *issueNumber
	s.issueTitle = *issueTitle
	s.runURL = *runURL

	registryDir, err := filepath.Abs(*repoDir)
	if err != nil {
		s.logger.Error("Failed to figure out the registry data directory", slog.Any("err", err))
		os.Exit(1)
	}
	s.registryDir = registryDir

	token, err := github.EnvAuthToken()
	if err != nil {
		s.logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}
	ghClient := github.NewClient(s.ctx, s.logger, token)
	s.ghClient = ghClient
}

func (s *Submission) addIssueComment(msg string) {
	if gherr := s.ghClient.AddIssueComment(s.repoOwner, s.repoName, msg, s.issueNumber); gherr != nil {
		s.logger.Error("Adding issue comment failed", slog.Any("err", gherr))
	}
}

func (s *Submission) run(generator generator.DataGenerator, check beforePullRequestCheck, dataDir string, repoCb generator.SubmissionTargetRepositoryCb) {
	output, err := generator.Run(dataDir, repoCb)
	// if there is an issue with the metadata or with the submission, exit early
	if err != nil {
		if output != nil && output.Exists() {
			s.logger.Info(fmt.Sprintf("Adding %s skipped since it exists", generator.Name()))
			s.addIssueComment(err.Error())
			if gherr := s.ghClient.CloseIssue(s.repoOwner, s.repoName, s.issueNumber, github.CloseIssueReasonCompleted); gherr != nil {
				s.logger.Error("Closing issue failed", slog.Any("err", err), slog.Any("issue_number", s.issueNumber))
			}
			os.Exit(0)
		}
		s.logger.Error(fmt.Sprintf("Unable to add %s", generator.Name()), slog.Any("err", err))
		comment := fmt.Sprintf("%s<br/>After the issue is fixed, update the title or the description of the issue to retrigger the submission workflow.", err.Error())
		s.addIssueComment(comment)
		os.Exit(1)
	}
	check(output)
	branch := output.BranchName()
	{ // create branch, add changes and push
		gitRunner := git.NewRunner(s.ctx, s.registryDir)
		if err := gitRunner.CheckoutNewBranch(branch); err != nil {
			s.logger.Error("Creating new branch failed", slog.Any("err", err), slog.Any("branch", branch))
			s.addIssueComment(fmt.Sprintf("Failed validation: A branch already exists for this %s: %s", generator.Name(), branch))
			os.Exit(1)
		}
		s.logger.Info("Adding updated files", slog.Any("file", output.File()))
		if err := gitRunner.Add(output.File()); err != nil {
			s.logger.Error("Adding updated files failed", slog.Any("err", err), slog.Any("file", output.File()))
			os.Exit(1)
		}
		if err := gitRunner.Setup(gitUsername, gitUseremail); err != nil {
			s.logger.Error("Git repository setup failed", slog.Any("err", err))
			os.Exit(1)
		}
		commitMsg := output.CommitMessage()
		if err := gitRunner.Commit(commitMsg, true); err != nil {
			s.logger.Error("Failed commiting the changes", slog.Any("err", err), slog.Any("file", output.File()), slog.Any("branch", branch))
			os.Exit(1)
		}
		if err := gitRunner.Push("", branch, true); err != nil {
			s.logger.Error("Failed pushing the changes", slog.Any("err", err), slog.Any("file", output.File()), slog.Any("branch", branch))
			os.Exit(1)
		}
	}

	{ // PR creation
		prDescription := output.PullRequestDescription(dataDir, s.issueNumber, s.runURL)
		prNumber, err := s.ghClient.CreatePullRequest(s.repoOwner, s.repoName, "main", branch, s.issueTitle, prDescription, false)
		if err != nil {
			s.logger.Error("Failed to create PR", slog.Any("err", err), slog.Any("file", output.File()), slog.Any("branch", branch), slog.Any("issue_number", s.issueNumber))
			os.Exit(1)
		}
		s.addIssueComment(fmt.Sprintf("Your submission has been validated and has moved on to the pull request phase (#%d).  This issue has been locked.", prNumber))
		if err := s.ghClient.LockIssue(s.repoOwner, s.repoName, s.issueNumber); err != nil {
			s.logger.Error("Failed to lock issue", slog.Any("err", err), slog.Any("issue_number", s.issueNumber))
			os.Exit(1)
		}
	}
}
