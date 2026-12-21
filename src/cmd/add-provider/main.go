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

	regaddr "github.com/opentofu/registry-address"
	addprovider "github.com/opentofu/registry-stable/internal/backends/add-provider"
	"github.com/opentofu/registry-stable/internal/git"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/gpg"
)

const (
	gitUsername  = "OpenTofu Automation"
	gitUseremail = "no-reply@opentofu.org"
)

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
	providerDataDir := filepath.Join(registryDir, "providers")
	keysDataDir := filepath.Join(registryDir, "keys")

	token, err := github.EnvAuthToken()
	if err != nil {
		logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}
	ghClient := github.NewClient(ctx, logger, token)

	providerGenerator, err := addprovider.New(logger, ghClient)
	if err != nil {
		logger.With("error", err).Error("Failed to initialise the provider generator")
		os.Exit(1)
	}
	addIssueComment := func(comment string) {
		if gherr := ghClient.AddIssueComment(*repoOwner, *repoName, comment, *issueNumber); gherr != nil {
			logger.Error("Adding issue comment failed", slog.Any("err", gherr))
		}
	}
	output, err := providerGenerator.Run(extractRepositoryFunc(*issueBody), providerDataDir)
	// if there is an issue with the provider metadata or with the submission, exit early
	if err != nil {
		logger.Error("Unable to add provider", slog.Any("err", err))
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

	warn, err := missingGpgKeysWarning(output.Namespace, output.Name, keysDataDir)
	if err != nil {
		logger.Error("failed to check if gpg keys exist for the provider", slog.Any("error", err))
	} else if warn != "" {
		addIssueComment(warn)
	}
	branch := fmt.Sprintf("provider-submission_%s_%s", output.Namespace, output.Name)
	{ // create branch, add changes and push
		gitRunner := git.NewRunner(ctx, registryDir)
		if err := gitRunner.CheckoutNewBranch(branch); err != nil {
			logger.Error("Creating new branch failed", slog.Any("err", err), slog.Any("branch", branch))
			addIssueComment(fmt.Sprintf("Failed validation: A branch already exists for this provider %s", branch))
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
		if err := gitRunner.Commit(fmt.Sprintf("Create provider %s/%s", output.Namespace, output.Name), true); err != nil {
			logger.Error("Failed commiting the changes", slog.Any("err", err), slog.Any("file", output.File), slog.Any("branch", branch))
			os.Exit(1)
		}
		if err := gitRunner.Push("", branch, true); err != nil {
			logger.Error("Failed pushing the changes", slog.Any("err", err), slog.Any("file", output.File), slog.Any("branch", branch))
			os.Exit(1)
		}
	}

	{ // PR creation
		prDescription := fmt.Sprintf(`Created %s for provider %s/%s.

- **Source Issue:** #%d
- **Created by:** [GitHub Actions Run](%s)

Closes #%d.`, output.File, output.Namespace, output.Name, *issueNumber, *runURL, *issueNumber)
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

func missingGpgKeysWarning(namespace, name, gpgDataDir string) (string, error) {
	collection := gpg.KeyCollection{
		Namespace:    namespace,
		ProviderName: name,
		Directory:    gpgDataDir,
	}

	keys, err := collection.ListKeys()
	if err != nil {
		return "", fmt.Errorf("failed to list GPG keys: %w", err)
	}

	if len(keys) == 0 {
		provAddr, providerErr := regaddr.ParseProviderSource(fmt.Sprintf("%s/%s", namespace, name))
		if providerErr != nil {
			return "", fmt.Errorf("failed to parse provider source: %w", err)
		}
		return fmt.Sprintf(
			"No GPG key found for the \"%s\" provider nor for the \"%s\" namespace. "+
				"You can submit one by using this [template](https://github.com/opentofu/registry/issues/new?template=provider_key.yml). "+
				"For more details on how to do it, follow the [official guide](https://search.opentofu.org/docs/providers/adding#adding-the-gpg-key).",
			provAddr.String(), namespace,
		), nil
	}
	return "", nil
}

func extractRepositoryFunc(issueBody string) func() (string, error) {
	return func() (string, error) {
		reg := regexp.MustCompile("^[a-zA-Z0-9-]+/terraform-provider-[a-zA-Z0-9-]+$")
		cleaned := strings.TrimSpace(issueBody)
		if len(cleaned) == 0 {
			return "", fmt.Errorf("No valid information provided by the user") //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		_, after, ok := strings.Cut(issueBody, "### Provider Repository")
		if !ok {
			return "", fmt.Errorf("No provider information marker found") //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		repository := after
		repository = strings.TrimSpace(repository)
		repository = strings.ToLower(repository)
		repository = strings.ReplaceAll(repository, "https://github.com/", "")
		repository = strings.ReplaceAll(repository, "github.com/", "")
		if !reg.Match([]byte(repository)) {
			return "", fmt.Errorf("Failed validation: Invalid repository name: %q. Please edit your issue to state the name of the repository in the format of ORGANIZATION/terraform-provider-NAME.", repository) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		return repository, nil
	}
}
