package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/opentofu/registry-stable/internal/blacklist"
	"github.com/opentofu/registry-stable/internal/git"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/module"

	regaddr "github.com/opentofu/registry-address"
)

const (
	gitUsername  = "OpenTofu Automation"
	gitUseremail = "no-reply@opentofu.org"
)

type Output struct {
	File      string
	Namespace string
	Name      string
	Target    string
	Exists    bool
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx := context.Background()

	repoName := flag.String("repo-name", "registry", "Repository name where this script will run into")
	repoOwner := flag.String("repo-owner", "opentofu", "The owner of the repository")
	repoDir := flag.String("repo-dir", "../", "Directory containing the registry data")
	issueBody := flag.String("issue-body", "", "The content of the submitted issue")
	issueNumber := flag.Int("issue-number", -1, "The number of the issue that triggered this script")
	issueTitle := flag.String("issue-title", "", "The title of the submitted issue")
	runURL := flag.String("run-url", "", "The URL of the run that triggered this script")

	flag.Parse()

	registryDir, err := filepath.Abs(*repoDir)
	if err != nil {
		logger.Error("Failed to figure out the registry data directory", slog.Any("err", err))
		os.Exit(1)
	}
	moduleDataDir := filepath.Join(registryDir, "modules")

	bl, err := blacklist.Load()
	if err != nil {
		logger.Error("Failed to load blacklist", slog.Any("err", err))
		os.Exit(1)
	}
	logger.Info("Loaded blacklist successfully")

	token, err := github.EnvAuthToken()
	if err != nil {
		logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}
	ghClient := github.NewClient(ctx, logger, token)

	output := Output{Exists: false}

	err = func() error {
		repository, err := extractRepository(*issueBody)
		if err != nil {
			return err
		}

		// Lower case input
		re := regexp.MustCompile("(?P<Namespace>[a-zA-Z0-9-]+)/terraform-(?P<Target>[a-zA-Z0-9]*)-(?P<Name>[a-zA-Z0-9-]*)")
		match := re.FindStringSubmatch(repository)
		if match == nil {
			return fmt.Errorf("Invalid repository name: %s", repository)
		}

		submitted := module.Module{
			Namespace:    match[re.SubexpIndex("Namespace")],
			Name:         match[re.SubexpIndex("Name")],
			TargetSystem: match[re.SubexpIndex("Target")],
			Directory:    moduleDataDir,
			Logger:       logger,
			Github:       ghClient,
			Blacklist:    bl,
		}

		_, err = regaddr.ParseModuleSource(fmt.Sprintf("%s/%s/%s", submitted.Namespace, submitted.Name, submitted.TargetSystem))
		if err != nil {
			return err
		}

		modules, err := module.ListModules(moduleDataDir, "", logger, ghClient, bl)
		if err != nil {
			return err
		}
		for _, p := range modules {
			if strings.EqualFold(p.RepositoryURL(), submitted.RepositoryURL()) {
				output.Exists = true
				return fmt.Errorf("Repository already exists in the registry: %s", p.RepositoryURL())
			}
		}

		err = submitted.WriteMetadata(module.Metadata{})
		if err != nil {
			return fmt.Errorf("an unexpected error occurred: %w", err)
		}

		err = submitted.UpdateMetadataFile()
		if err != nil {
			return fmt.Errorf("an unexpected error occurred: %w", err)
		}

		meta, err := submitted.ReadMetadata()
		if err != nil {
			return fmt.Errorf("an unexpected error occurred: %w", err)
		}
		if len(meta.Versions) == 0 {
			return fmt.Errorf("no versions detected for repository %s", submitted.RepositoryURL())
		}

		output.Namespace = submitted.Namespace
		output.Name = submitted.Name
		output.Target = submitted.TargetSystem
		output.File = submitted.MetadataPath()
		return nil
	}()

	addIssueComment := func(comment string) {
		if gherr := ghClient.AddIssueComment(*repoOwner, *repoName, comment, *issueNumber); gherr != nil {
			logger.Error("Adding issue comment failed", slog.Any("err", gherr))
		}
	}
	// if there is an issue with the module metadata or with the submission, exit early
	if err != nil {
		logger.Error("Unable to add module", slog.Any("err", err))
		if output.Exists {
			addIssueComment(err.Error())
			if gherr := ghClient.CloseIssue(*repoOwner, *repoName, *issueNumber, github.CloseIssueReasonCompleted); gherr != nil {
				logger.Error("Closing issue failed", slog.Any("err", err), slog.Any("issue_number", *issueNumber))
			}
			os.Exit(0)
		}
		comment := fmt.Sprintf("%s<br/>After the issue is fixed, update the title or the description of the issue to retrigger the submission workflow.", err.Error())
		addIssueComment(comment)
		os.Exit(1)
	}

	branch := fmt.Sprintf("module-submission_%s_%s_%s", output.Namespace, output.Name, output.Target)
	{ // create branch, add changes and push
		gitRunner := git.NewRunner(ctx, registryDir)
		if err := gitRunner.CheckoutNewBranch(branch); err != nil {
			logger.Error("Creating new branch failed", slog.Any("err", err), slog.Any("branch", branch))
			addIssueComment(fmt.Sprintf("Failed validation: A branch already exists for this module %s", branch))
			os.Exit(1)
		}
		logger.Info("Adding updated files", slog.Any("file", output.File))
		if err := gitRunner.Add(output.File); err != nil {
			logger.Error("Adding updated files failed", slog.Any("err", err), slog.Any("file", output.File))
			os.Exit(1)
		}
		if err := gitRunner.Setup(gitUsername, gitUseremail); err != nil {
			logger.Error("Git repository setup failed", slog.Any("err", err))
			os.Exit(1)
		}
		if err := gitRunner.Commit(fmt.Sprintf("Create module %s/%s/%s", output.Namespace, output.Name, output.Target), true); err != nil {
			logger.Error("Failed commiting the changes", slog.Any("err", err), slog.Any("file", output.File), slog.Any("branch", branch))
			os.Exit(1)
		}
		if err := gitRunner.Push("", branch, true); err != nil {
			logger.Error("Failed pushing the changes", slog.Any("err", err), slog.Any("file", output.File), slog.Any("branch", branch))
			os.Exit(1)
		}
	}

	{ // PR creation
		prDescription := fmt.Sprintf(`Created %s for module %s/%s/%s.

- **Source Issue:** #%d
- **Created by:** [GitHub Actions Run](%s)

Closes #%d.`, output.File, output.Namespace, output.Name, output.Target, *issueNumber, *runURL, *issueNumber)
		prNumber, err := ghClient.CreatePullRequest(*repoOwner, *repoName, "main", branch, *issueTitle, prDescription, false)
		if err != nil {
			logger.Error("Failed to create PR", slog.Any("err", err), slog.Any("file", output.File), slog.Any("branch", branch), slog.Any("issue_number", *issueNumber))
			os.Exit(1)
		}
		addIssueComment(fmt.Sprintf("Your submission has been validated and has moved on to the pull request phase (#%d).  This issue has been locked.", prNumber))
		if err := ghClient.LockIssue(*repoOwner, *repoName, *issueNumber); err != nil {
			logger.Error("Failed to lock issue", slog.Any("err", err), slog.Any("issue_number", *issueNumber))
			os.Exit(1)
		}
	}
}

func extractRepository(issueBody string) (string, error) {
	reg := regexp.MustCompile("^[a-zA-Z0-9-]+/terraform-[a-zA-Z0-9-]+$")
	cleaned := strings.TrimSpace(issueBody)
	if len(cleaned) == 0 {
		return "", fmt.Errorf("No valid information provided by the user")
	}
	_, after, ok := strings.Cut(issueBody, "### Module Repository")
	if !ok {
		return "", fmt.Errorf("No module information marker found")
	}
	repository := after
	repository = strings.TrimSpace(repository)
	repository = strings.ToLower(repository)
	repository = strings.Replace(repository, "https://github.com/", "", -1)
	repository = strings.Replace(repository, "github.com/", "", -1)
	if !reg.Match([]byte(repository)) {
		return "", fmt.Errorf("Failed validation: Invalid repository name: %q. Please edit your issue to state the name of the repository in the format of ORGANIZATION/terraform-NAME-TARGETSYSTEM.", repository)
	}

	return repository, nil
}
