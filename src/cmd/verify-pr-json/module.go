package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	addmodule "github.com/opentofu/registry-stable/internal/backends/add-module"
	"github.com/opentofu/registry-stable/internal/github"
)

func processModules(ctx context.Context, logger *slog.Logger, ghClient github.Client, modulesFiles []string, outputCollector *bytes.Buffer) {
	if len(modulesFiles) == 0 {
		return
	}
	logger.With("modules", modulesFiles).Info("Module changes detected")
	modulesGenerator, err := addmodule.New(logger, ghClient)
	if err != nil {
		logger.With("error", err).Error("failed to initialise the module generator")
		return
	}
	for _, moduleFile := range modulesFiles {
		func() {
			fmt.Printf("::group::Verifying module %s\n", moduleFile) // github logs grouping
			defer func() {
				fmt.Println("::endgroup::")
			}()
			logger := logger.With("module_file", moduleFile)
			logger.Info("Verifying provider")
			tmp, err := os.MkdirTemp("", "module*")
			if err != nil {
				logger.With("error", err).Error("Failed to create temporary dir for module")
				return
			}
			logger.Info("Regenerating module metadata")
			output, err := modulesGenerator.Run(moduleFileToRepositoryFunc(moduleFile), tmp)
			if err != nil {
				logger.With("error", err).Error("Failed to regenerate module")
				_, _ = fmt.Fprintf(outputCollector, "### Module `%s`\nFailed to regenerate JSON from source repository.\n", output.Repository)
				return
			}
			logger = logger.With("repository", output.Repository)
			generatedFile := filepath.Join(tmp, strings.ToLower(output.Namespace[0:1]), output.Namespace, output.Name, output.Target+".json")
			if _, err := os.Stat(generatedFile); err != nil {
				if os.IsNotExist(err) {
					logger.With("error", err).Error("Regeneration produced no output file")
					_, _ = fmt.Fprintf(outputCollector, "### Module `%s`\nRegeneration produced no output file.\n", output.Repository)
					return
				}
				logger.With("error", err).Error("Error checking the generated file existence")
				_, _ = fmt.Fprintf(outputCollector, "### Module `%s`\nError checking the generated file existence.\n", output.Repository)
				return
			}
			diffOutput, err := diff(ctx, filepath.Join("../", moduleFile), generatedFile)
			if err != nil {
				logger.With("error", err).With("original_file", moduleFile).With("generated_file", generatedFile).Error("Failed to diff files")
				_, _ = fmt.Fprintf(outputCollector, "### Module `%s`\nFailed to diff module files", output.Repository)
				return
			}
			if diffOutput := strings.TrimSpace(diffOutput); diffOutput != "" {
				logger.With("error", err).With("original_file", moduleFile).With("generated_file", generatedFile).Error("JSON does not match regenerated output. PR may contain tampered data.")
				_, _ = fmt.Fprintf(outputCollector, "### Module `%s`\nJSON does not match regenerated output:\n```diff\n%s\n```\n", output.Repository, diffOutput)
				return
			}
			logger.Info("PASS: Module JSON matches regenerated output.")
		}()
	}
}

// Path format: modules/{first_char}/{namespace}/{name}/{target}.json
func moduleFileToRepositoryFunc(moduleFile string) func() (string, error) {
	return func() (string, error) {
		parts := strings.Split(moduleFile, "/")
		if len(parts) < 3 {
			return "", fmt.Errorf("The given file %q cannot be used to extract module repository information", moduleFile) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		target := strings.ToLower(strings.ReplaceAll(parts[len(parts)-1], ".json", ""))
		name := strings.ToLower(parts[len(parts)-2])
		namespace := strings.ToLower(parts[len(parts)-3])
		return fmt.Sprintf("%s/terraform-%s-%s", namespace, target, name), nil
	}
}
