package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/shell"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx := context.Background()

	repoName := flag.String("repo-name", "registry", "Repository name where this script will run into")
	repoOwner := flag.String("repo-owner", "opentofu", "The owner of the repository")
	prNumber := flag.Int("pr-number", -1, "The number of the pull request to run this script against")
	flag.Parse()

	logger = logger.With("pr_number", *prNumber)

	token, err := github.EnvAuthToken()
	if err != nil {
		logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}
	ghClient := github.NewClient(ctx, logger, token)

	files, err := ghClient.PRChangedFiles(*repoOwner, *repoName, *prNumber)
	if err != nil {
		logger.With("error", err).Error("Failed querying the changed files")
		os.Exit(1)
	}
	moduleFiles, providerFiles := groupFiles(logger, files)

	if len(moduleFiles) == 0 && len(providerFiles) == 0 {
		logger.Info("No provider or module JSON changes detected.")
		os.Exit(0)
	}
	var outputCollector bytes.Buffer
	processProviders(ctx, logger, ghClient, providerFiles, &outputCollector)
	processModules(ctx, logger, ghClient, moduleFiles, &outputCollector)
	if out := strings.TrimSpace(outputCollector.String()); out != "" {
		if err := ghClient.AddPullRequestComment(*repoOwner, *repoName, out, *prNumber); err != nil {
			logger.With("error", err).Error("Failed to add pull request comment")
		}
		os.Exit(1)
	}
	logger.Info("All provider and module JSON files verified successfully.")
	os.Exit(0)
}

func groupFiles(logger *slog.Logger, files []string) ([]string, []string) {
	var moduleFiles, providerFiles []string
	for _, file := range files {
		switch {
		case strings.HasPrefix(file, "modules/") && strings.HasSuffix(file, ".json"):
			moduleFiles = append(moduleFiles, file)
		case strings.HasPrefix(file, "providers/") && strings.HasSuffix(file, ".json"):
			providerFiles = append(providerFiles, file)
		default:
			logger.With("file", file).Warn("found unexpected file in a submission PR")
		}
	}
	return moduleFiles, providerFiles
}

// diff uses `diff` and `jq` system tools to avoid adding more dependencies to the golang project.
func diff(ctx context.Context, original, generated string) (string, error) {
	originalJson, err := jq(ctx, original)
	if err != nil {
		return "", fmt.Errorf("jq on %q failed: %w", original, err)
	}
	generatedJson, err := jq(ctx, generated)
	if err != nil {
		return "", fmt.Errorf("jq on %q failed: %w", generated, err)
	}
	tempDir, err := os.MkdirTemp("", "")
	if err != nil {
		return "", fmt.Errorf("failed to create temp dir: %w", err)
	}
	originalPath := filepath.Join(tempDir, "original")
	generatedPath := filepath.Join(tempDir, "generated")
	if err := os.WriteFile(originalPath, []byte(originalJson), 0644); err != nil {
		return "", fmt.Errorf("failed writing the file with the formatted original data: %w", err)
	}
	if err := os.WriteFile(generatedPath, []byte(generatedJson), 0644); err != nil {
		return "", fmt.Errorf("failed writing the file with the formatted generated data: %w", err)
	}
	out, err := shell.Run(ctx, "diff", "-u", originalPath, generatedPath)
	if code, ok := shell.ExitCode(err); ok && code < 2 { // diff returns 0 when no diff is detected and returns 1 when changes detected
		return out, nil
	}
	return out, err
}

func jq(ctx context.Context, inputFile string) (string, error) {
	args := []string{"--sort-keys", ". | del(.versions_errors[]?.utc_time) | del(.versions[]?.discovered)", inputFile}
	return shell.Run(ctx, "jq", args...)
}
