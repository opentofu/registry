package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	generators "github.com/opentofu/registry-stable/internal/backends/submission/generator"
	"github.com/opentofu/registry-stable/internal/github"
)

func processProviders(ctx context.Context, logger *slog.Logger, ghClient github.Client, providerFiles []string, outputCollector *bytes.Buffer) {
	if len(providerFiles) == 0 {
		return
	}
	logger.With("providers", providerFiles).Info("Provider changes detected")
	providerGenerator, err := generators.Provider(logger, ghClient)
	if err != nil {
		logger.With("error", err).Error("failed to initialise the provider generator")
		return
	}
	for _, providerFile := range providerFiles {
		func() {
			fmt.Printf("::group::Verifying provider %s\n", providerFile) // github logs grouping
			defer func() {
				fmt.Println("::endgroup::")
			}()
			logger := logger.With("provider_file", providerFile)
			logger.Info("Verifying provider")
			tmp, err := os.MkdirTemp("", "provider*")
			if err != nil {
				logger.With("error", err).Error("Failed to create temporary dir for provider")
				return
			}
			logger.Info("Regenerating provider metadata")
			output, err := providerGenerator.Run(tmp, providerFileToRepositoryFunc(providerFile))
			if err != nil {
				logger.With("error", err).Error("Failed to generate provider JSON metadata")
				_, _ = fmt.Fprintf(outputCollector, "### Provider `%s`\nFailed to regenerate JSON from source repository.\n", output.Repository())
				return
			}
			logger = logger.With("repository", output.Repository())
			generatedFile := filepath.Join(append([]string{tmp}, output.InDataPath()...)...)
			if _, err := os.Stat(generatedFile); err != nil {
				if os.IsNotExist(err) {
					logger.With("error", err).Error("Regeneration produced no output file")
					_, _ = fmt.Fprintf(outputCollector, "### Provider `%s`\nRegeneration produced no output file.\n", output.Repository())
					return
				}
				logger.With("error", err).Error("Error checking the generated file existence")
				_, _ = fmt.Fprintf(outputCollector, "### Provider `%s`\nError checking the generated file existence.\n", output.Repository())
				return
			}
			diffOutput, err := diff(ctx, filepath.Join("../", providerFile), generatedFile)
			if err != nil {
				logger.With("error", err).With("original_file", providerFile).With("generated_file", generatedFile).Error("Failed to diff files")
				_, _ = fmt.Fprintf(outputCollector, "### Provider `%s`\nFailed to diff provider files", output.Repository())
				return
			}
			if diffOutput := strings.TrimSpace(diffOutput); diffOutput != "" {
				logger.With("error", err).With("original_file", providerFile).With("generated_file", generatedFile).Error("JSON does not match regenerated output. PR may contain tampered data.")
				_, _ = fmt.Fprintf(outputCollector, "### Provider `%s`\nJSON does not match regenerated output:\n```diff\n%s\n```\n", output.Repository(), diffOutput)
				return
			}
			logger.Info("PASS: Provider JSON matches regenerated output.")
		}()
	}
}

// Path format: providers/{first_char}/{namespace}/{name}.json
func providerFileToRepositoryFunc(providerFile string) generators.SubmissionTargetRepositoryCb {
	return func() (string, error) {
		parts := strings.Split(providerFile, "/")
		if len(parts) < 2 {
			return "", fmt.Errorf("The given file %q cannot be used to extract provider repository information", providerFile) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		name := strings.ToLower(strings.ReplaceAll(parts[len(parts)-1], ".json", ""))
		namespace := strings.ToLower(parts[len(parts)-2])
		return fmt.Sprintf("%s/terraform-provider-%s", namespace, name), nil
	}
}
