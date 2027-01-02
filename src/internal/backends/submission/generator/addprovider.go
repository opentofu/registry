package generator

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"

	regaddr "github.com/opentofu/registry-address"
	"github.com/opentofu/registry-stable/internal/blacklist"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/provider"
)

type providerOutput struct {
	repository string
	file       string
	namespace  string
	name       string
	validation string
	exists     bool
}

func (po *providerOutput) CommitMessage() string {
	return fmt.Sprintf("Create provider %s/%s", po.namespace, po.name)
}

func (po *providerOutput) BranchName() string {
	return fmt.Sprintf("provider-submission_%s_%s", po.namespace, po.name)
}

func (po *providerOutput) PullRequestDescription(dataDir string, issueNumber int, runURL string) string {
	createdFile := func() string {
		fPath, err := filepath.Rel(dataDir, po.file)
		if err == nil {
			return filepath.Join(filepath.Base(dataDir), fPath)
		}
		return po.file
	}
	return fmt.Sprintf(`Created %s for provider %s/%s.

- **Source Issue:** #%d
- **Created by:** [GitHub Actions Run](%s)

Closes #%d.`, createdFile(), po.namespace, po.name, issueNumber, runURL, issueNumber)
}

func (po *providerOutput) File() string {
	return po.file
}

func (po *providerOutput) Exists() bool {
	return po.exists
}

func (po *providerOutput) Namespace() string {
	return po.namespace
}

func (po *providerOutput) Name() string {
	return po.name
}

func (po *providerOutput) Repository() string {
	return po.repository
}

func (po *providerOutput) InDataPath() []string {
	return []string{strings.ToLower(po.namespace[0:1]), po.namespace, po.name + ".json"}
}

// ProviderFileGenerator generates a metadata file for a given provider repository in a given directory.
// It returns an error if the provider file already exists, otherwise it generates the metadata by
// collecting the informmation from all of the releases from the given repository.
type ProviderFileGenerator struct {
	bl       *blacklist.Blacklist
	logger   *slog.Logger
	ghClient github.Client
}

func Provider(logger *slog.Logger, ghClient github.Client) (*ProviderFileGenerator, error) {
	bl, err := blacklist.Load()
	if err != nil {
		logger.Error("Failed to load blacklist", slog.Any("err", err))
		return nil, err
	}
	logger.Info("Loaded blacklist successfully")
	return &ProviderFileGenerator{
		bl:       bl,
		logger:   logger,
		ghClient: ghClient,
	}, nil
}

// Run returns the Output and an error. Output is guaranteed to be valid even when is returned together with an error.
func (pfg *ProviderFileGenerator) Run(dataDir string, repoCb SubmissionTargetRepositoryCb) (Output, error) {
	res := &providerOutput{exists: false}
	err := func() error {
		repository, err := repoCb()
		if err != nil {
			return err
		}
		res.repository = repository
		// Lower case input
		re := regexp.MustCompile("(?P<Namespace>[a-zA-Z0-9-]+)/terraform-provider-(?P<Name>[a-zA-Z0-9-]*)")
		match := re.FindStringSubmatch(strings.ToLower(repository))
		if match == nil {
			return fmt.Errorf("Invalid repository name: %s", repository) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		submitted := provider.Provider{
			Namespace:    match[re.SubexpIndex("Namespace")],
			ProviderName: match[re.SubexpIndex("Name")],
			Directory:    dataDir,
			Logger:       pfg.logger,
			Github:       pfg.ghClient,
			Blacklist:    pfg.bl,
		}

		_, err = regaddr.ParseProviderSource(fmt.Sprintf("%s/%s", submitted.Namespace, submitted.ProviderName))
		if err != nil {
			return err
		}

		providers, err := provider.ListProviders(dataDir, "", pfg.logger, pfg.ghClient, pfg.bl)
		if err != nil {
			return err
		}
		for _, p := range providers {
			if strings.EqualFold(p.RepositoryURL(), submitted.RepositoryURL()) {
				res.exists = true
				return fmt.Errorf("Repository already exists in the registry, %s", p.RepositoryURL()) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
			}
		}

		err = submitted.WriteMetadata(provider.Metadata{})
		if err != nil {
			return fmt.Errorf("An unexpected error occured: %w", err) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		err = submitted.UpdateMetadataFile()
		if err != nil {
			return fmt.Errorf("An unexpected error occured: %w", err) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		meta, err := submitted.ReadMetadata()
		if err != nil {
			return fmt.Errorf("An unexpected error occured: %w", err) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}
		if len(meta.Versions) == 0 {
			return fmt.Errorf("No valid versions are detected for repository %s. Please check the releases and their checksum files.", submitted.RepositoryURL()) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		res.namespace = submitted.Namespace
		res.name = submitted.ProviderName
		res.file = submitted.MetadataPath()
		return nil
	}()

	if err != nil {
		pfg.logger.Error("Unable to add provider", slog.Any("err", err))
		res.validation = err.Error()
		return res, err
	}

	return res, nil
}

func (pfg *ProviderFileGenerator) Name() string {
	return "provider"
}
