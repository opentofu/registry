package add_provider

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	regaddr "github.com/opentofu/registry-address"
	"github.com/opentofu/registry-stable/internal/blacklist"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/provider"
)

type Output struct {
	Repository string
	File       string
	Namespace  string
	Name       string
	Validation string
	Exists     bool
}

// ProviderFileGenerator generates a metadata file for a given provider repository in a given directory.
// It returns an error if the provider file already exists, otherwise it generates the metadata by
// collecting the informmation from all of the releases from the given repository.
type ProviderFileGenerator struct {
	bl       *blacklist.Blacklist
	logger   *slog.Logger
	ghClient github.Client
}

func New(logger *slog.Logger, ghClient github.Client) (*ProviderFileGenerator, error) {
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
func (pfg *ProviderFileGenerator) Run(repositoryCb func() (string, error), providerDataDir string) (Output, error) {
	res := Output{Exists: false}
	err := func() error {
		repository, err := repositoryCb()
		if err != nil {
			return err
		}
		res.Repository = repository
		// Lower case input
		re := regexp.MustCompile("(?P<Namespace>[a-zA-Z0-9-]+)/terraform-provider-(?P<Name>[a-zA-Z0-9-]*)")
		match := re.FindStringSubmatch(strings.ToLower(repository))
		if match == nil {
			return fmt.Errorf("Invalid repository name: %s", repository) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		submitted := provider.Provider{
			Namespace:    match[re.SubexpIndex("Namespace")],
			ProviderName: match[re.SubexpIndex("Name")],
			Directory:    providerDataDir,
			Logger:       pfg.logger,
			Github:       pfg.ghClient,
			Blacklist:    pfg.bl,
		}

		_, err = regaddr.ParseProviderSource(fmt.Sprintf("%s/%s", submitted.Namespace, submitted.ProviderName))
		if err != nil {
			return err
		}

		providers, err := provider.ListProviders(providerDataDir, "", pfg.logger, pfg.ghClient, pfg.bl)
		if err != nil {
			return err
		}
		for _, p := range providers {
			if strings.EqualFold(p.RepositoryURL(), submitted.RepositoryURL()) {
				res.Exists = true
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

		res.Namespace = submitted.Namespace
		res.Name = submitted.ProviderName
		res.File = submitted.MetadataPath()
		return nil
	}()

	if err != nil {
		pfg.logger.Error("Unable to add provider", slog.Any("err", err))
		res.Validation = err.Error()
		return res, err
	}

	return res, nil
}
