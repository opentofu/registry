package add_module

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	regaddr "github.com/opentofu/registry-address"
	"github.com/opentofu/registry-stable/internal/blacklist"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/module"
)

type Output struct {
	Repository string
	File       string
	Namespace  string
	Name       string
	Target     string
	Validation string
	Exists     bool
}

// ModuleFileGenerator generates a metadata file for a given module repository in a given directory.
// It returns an error if the module file already exists, otherwise it generates the metadata by
// collecting the informmation from all of the releases from the given repository.
type ModuleFileGenerator struct {
	bl       *blacklist.Blacklist
	logger   *slog.Logger
	ghClient github.Client
}

func New(logger *slog.Logger, ghClient github.Client) (*ModuleFileGenerator, error) {
	bl, err := blacklist.Load()
	if err != nil {
		logger.Error("Failed to load blacklist", slog.Any("err", err))
		return nil, err
	}
	logger.Info("Loaded blacklist successfully")
	return &ModuleFileGenerator{
		bl:       bl,
		logger:   logger,
		ghClient: ghClient,
	}, nil
}

// Run returns the Output and an error. Output is guaranteed to be valid even when is returned together with an error.
func (mfg *ModuleFileGenerator) Run(repositoryCb func() (string, error), moduleDataDir string) (Output, error) {
	res := Output{Exists: false}

	err := func() error {
		repository, err := repositoryCb()
		if err != nil {
			return err
		}
		res.Repository = repository

		// Lower case input
		re := regexp.MustCompile("(?P<Namespace>[a-zA-Z0-9-]+)/terraform-(?P<Target>[a-zA-Z0-9]*)-(?P<Name>[a-zA-Z0-9-]*)")
		match := re.FindStringSubmatch(repository)
		if match == nil {
			return fmt.Errorf("Invalid repository name: %s", repository) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
		}

		submitted := module.Module{
			Namespace:    match[re.SubexpIndex("Namespace")],
			Name:         match[re.SubexpIndex("Name")],
			TargetSystem: match[re.SubexpIndex("Target")],
			Directory:    moduleDataDir,
			Logger:       mfg.logger,
			Github:       mfg.ghClient,
			Blacklist:    mfg.bl,
		}

		_, err = regaddr.ParseModuleSource(fmt.Sprintf("%s/%s/%s", submitted.Namespace, submitted.Name, submitted.TargetSystem))
		if err != nil {
			return err
		}

		modules, err := module.ListModules(moduleDataDir, "", mfg.logger, mfg.ghClient, mfg.bl)
		if err != nil {
			return err
		}
		for _, p := range modules {
			if strings.EqualFold(p.RepositoryURL(), submitted.RepositoryURL()) {
				res.Exists = true
				return fmt.Errorf("Repository already exists in the registry: %s", p.RepositoryURL()) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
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

		res.Namespace = submitted.Namespace
		res.Name = submitted.Name
		res.Target = submitted.TargetSystem
		res.File = submitted.MetadataPath()
		return nil
	}()

	if err != nil {
		mfg.logger.Error("Unable to add module", slog.Any("err", err))
		res.Validation = err.Error()
		return res, err
	}

	return res, nil
}
