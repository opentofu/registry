package submission

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	regaddr "github.com/opentofu/registry-address"
	"github.com/opentofu/registry-stable/internal/backends/submission/generator"
	"github.com/opentofu/registry-stable/internal/gpg"
)

// RunProvider is the method that gets executed from cmd/add-module.
func (s *Submission) RunProvider() {
	providerDataDir := filepath.Join(s.registryDir, "providers")
	providerGenerator, err := generator.Provider(s.logger, s.ghClient)
	if err != nil {
		s.logger.With("error", err).Error("Failed to initialise the provider generator")
		os.Exit(1)
	}
	beforePRCheck := func(nser generator.Namespacer) {
		keysDataDir := filepath.Join(s.registryDir, "keys")
		warn, err := missingGpgKeysWarning(nser.Namespace(), nser.Name(), keysDataDir)
		if err != nil {
			s.logger.Error("failed to check if gpg keys exist for the provider", slog.Any("error", err))
		} else if warn != "" {
			s.addIssueComment(warn)
		}
	}
	s.run(providerGenerator, beforePRCheck, providerDataDir, extractProviderRepoFunc(s.issueBody))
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

func extractProviderRepoFunc(issueBody string) func() (string, error) {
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
