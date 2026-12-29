package submission

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/opentofu/registry-stable/internal/backends/submission/generator"
)

// RunModule is the method that gets executed from cmd/add-module.
func (s *Submission) RunModule() {
	providerDataDir := filepath.Join(s.registryDir, "modules")
	providerGenerator, err := generator.Provider(s.logger, s.ghClient)
	if err != nil {
		s.logger.With("error", err).Error("Failed to initialise the module generator")
		os.Exit(1)
	}
	s.run(providerGenerator, noOpBeforePRCheck, providerDataDir, extractModuleRepoFunc(s.issueBody))
}

func extractModuleRepoFunc(issueBody string) func() (string, error) {
	return func() (string, error) {
		reg := regexp.MustCompile("^[a-zA-Z0-9-]+/terraform-[a-zA-Z0-9-]+$")
		cleaned := strings.TrimSpace(issueBody)
		if len(cleaned) == 0 {
			return "", fmt.Errorf("No valid information provided by the user") //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		_, after, ok := strings.Cut(issueBody, "### Module Repository")
		if !ok {
			return "", fmt.Errorf("No module information marker found") //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		repository := after
		repository = strings.TrimSpace(repository)
		repository = strings.ToLower(repository)
		repository = strings.ReplaceAll(repository, "https://github.com/", "")
		repository = strings.ReplaceAll(repository, "github.com/", "")
		if !reg.Match([]byte(repository)) {
			return "", fmt.Errorf("Failed validation: Invalid repository name: %q. Please edit your issue to state the name of the repository in the format of ORGANIZATION/terraform-NAME-TARGETSYSTEM.", repository) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		return repository, nil
	}
}
