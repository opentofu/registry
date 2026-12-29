package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/mail"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	openpgpErrors "github.com/ProtonMail/go-crypto/openpgp/errors"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/opentofu/registry-stable/internal/blacklist"
	"github.com/opentofu/registry-stable/internal/git"
	"github.com/opentofu/registry-stable/internal/github"
	"github.com/opentofu/registry-stable/internal/gpg"
	"github.com/opentofu/registry-stable/internal/parallel"
	"github.com/opentofu/registry-stable/internal/provider"
	"github.com/opentofu/registry-stable/pkg/verification"
)

const (
	gitUsername  = "OpenTofu Automation"
	gitUseremail = "no-reply@opentofu.org"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	repoName := flag.String("repo-name", "registry", "Repository name where this script will run into")
	repoOwner := flag.String("repo-owner", "opentofu", "The owner of the repository")
	repoDir := flag.String("repo-dir", "../", "Directory containing the registry data")
	issueUser := flag.String("issue-user", "", "The user who submitted the issue")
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

	logger = logger.With(slog.String("github", *issueUser), slog.String("issue", fmt.Sprintf("%d", *issueNumber)))
	slog.SetDefault(logger)

	token, err := github.EnvAuthToken()
	if err != nil {
		logger.Error("Initialization Error", slog.Any("err", err))
		os.Exit(1)
	}

	ctx := context.Background()
	ghClient := github.NewClient(ctx, logger, token)
	ctxVerifier, cancelVerifierFn := context.WithCancel(context.Background())
	ghVerifierClient := github.NewClient(ctxVerifier, logger, token)
	bl, err := blacklist.Load()
	if err != nil {
		logger.Error("Failed to load blacklist", slog.Any("err", err))
		os.Exit(1)
	} else {
		logger.Info("Loaded blacklist successfully")
	}

	username := *issueUser
	var orgName string
	var providerName string
	var keyData string

	result, err := func() (*verification.Result, error) {
		issueInfo, err := extractIssueData(*issueBody)
		if err != nil {
			return nil, err
		}

		orgName = issueInfo.namespace
		providerName = issueInfo.providerName
		keyData = issueInfo.keyData

		logger.Debug("Verifying GPG key", slog.String("orgName", orgName), slog.String("providername", providerName))

		providers, err := provider.ListProviders(providerDataDir, orgName, logger, ghVerifierClient, bl)
		if err != nil {
			logger.Error("Failed to list providers", slog.Any("err", err))
			return nil, err
		}
		var filteredProviders provider.List
		if providerName == "" {
			filteredProviders = providers
		} else {
			for _, provider := range providers {
				if strings.EqualFold(provider.ProviderName, providerName) {
					filteredProviders = append(filteredProviders, provider)
				}
			}
		}

		result := &verification.Result{}

		s := VerifyKey(keyData, filteredProviders, cancelVerifierFn)
		result.Steps = append(result.Steps, s)

		s = VerifyGithubUser(ghClient, username, orgName)
		result.Steps = append(result.Steps, s)

		fmt.Println(result.RenderMarkdown())

		return result, nil
	}()

	addIssueComment := func(comment string) {
		if gherr := ghClient.AddIssueComment(*repoOwner, *repoName, comment, *issueNumber); gherr != nil {
			logger.Error("Adding issue comment failed", slog.Any("err", err))
		}
	}
	// if there is an issue with the provider metadata or with the submission, exit early
	if err != nil {
		logger.Error("Unable to add provider", slog.Any("err", err))
		comment := fmt.Sprintf("%s<br/>After the issue is fixed, update the title or the description of the issue to retrigger the submission workflow.", err.Error())
		addIssueComment(comment)
		os.Exit(1)
	}

	addIssueComment(result.RenderMarkdown())
	if result.DidFail() {
		os.Exit(0)
	}

	nowUnix := time.Now().Unix()
	branch := fmt.Sprintf("provider-key-submission_%s_%d", orgName, nowUnix)
	var keyfile string

	if providerName == "" {
		keyfile = filepath.Join(string(orgName[0]), orgName, fmt.Sprintf("provider-%d.asc", nowUnix))
	} else {
		keyfile = filepath.Join(string(orgName[0]), orgName, providerName, fmt.Sprintf("provider-%d.asc", nowUnix))
	}

	keyfileAbs := filepath.Join(keysDataDir, keyfile)
	err = os.MkdirAll(path.Dir(keyfileAbs), 0755)
	if err != nil {
		panic(fmt.Sprintf("failed to create directory for %s: %s", keyfileAbs, err.Error()))
	}

	err = os.WriteFile(keyfileAbs, []byte(keyData), 0600)
	if err != nil {
		// Error already contains filePath so we don't need to add it again
		panic(fmt.Sprintf("failed to write to file: %s", err.Error()))
	}

	{ // create branch, add changes and push
		gitRunner := git.NewRunner(ctx, registryDir)
		if err := gitRunner.CheckoutNewBranch(branch); err != nil {
			logger.Error("Creating new branch failed", slog.Any("err", err), slog.Any("branch", branch))
			addIssueComment(fmt.Sprintf("Failed validation: A branch already exists for this provider key %s", branch))
			os.Exit(1)
		}
		logger.Info("Adding updated files", slog.Any("file", keyfileAbs))
		if err := gitRunner.Add(keyfileAbs); err != nil {
			logger.Error("Adding updated files failed", slog.Any("err", err), slog.Any("file", keyfileAbs))
			os.Exit(1)
		}
		if err := gitRunner.Setup(gitUsername, gitUseremail); err != nil {
			logger.Error("Git repository setup failed", slog.Any("err", err))
			os.Exit(1)
		}
		if err := gitRunner.Commit(fmt.Sprintf("Create provider key %s", keyfileAbs), true); err != nil {
			logger.Error("Failed commiting the changes", slog.Any("err", err), slog.Any("file", keyfileAbs), slog.Any("branch", branch))
			os.Exit(1)
		}
		if err := gitRunner.Push("", branch, true); err != nil {
			logger.Error("Failed pushing the changes", slog.Any("err", err), slog.Any("file", keyfileAbs), slog.Any("branch", branch))
			os.Exit(1)
		}
	}

	{ // PR creation
		prDescription := fmt.Sprintf(`Created %s for provider %s/%s.

- **Source Issue:** #%d
- **Created by:** [GitHub Actions Run](%s)

Closes #%d.`, keyfile, orgName, providerName, *issueNumber, *runURL, *issueNumber)
		prNumber, err := ghClient.CreatePullRequest(*repoOwner, *repoName, "main", branch, *issueTitle, prDescription, false)
		if err != nil {
			logger.Error("Failed to create PR", slog.Any("err", err), slog.Any("file", keyfileAbs), slog.Any("branch", branch), slog.Any("issue_number", *issueNumber))
			os.Exit(1)
		}
		addIssueComment(fmt.Sprintf("Your submission has been validated and has moved on to the pull request phase (#%d).  This issue has been locked.", prNumber))
		if err := ghClient.LockIssue(*repoOwner, *repoName, *issueNumber); err != nil {
			logger.Error("Failed to lock issue", slog.Any("err", err), slog.Any("issue_number", *issueNumber))
			os.Exit(1)
		}
	}
}

func VerifyGithubUser(client github.Client, username string, orgName string) *verification.Step {
	verifyStep := &verification.Step{
		Name: "Validate Github user",
	}

	s := verifyStep.RunStep(fmt.Sprintf("User is a member of the organization %s", orgName), func() error {
		member, err := client.IsUserInOrganization(username, orgName)
		if err != nil {
			return fmt.Errorf("failed to get user: %w", err)
		}
		if member {
			return nil
		} else {
			return fmt.Errorf("user is not a member of the organization")
		}
	})
	s.Remarks = []string{"If this is incorrect, please ensure that your organization membership is public. For more information, see [Github Docs - Publicizing or hiding organization membership](https://docs.github.com/en/account-and-profile/setting-up-and-managing-your-personal-account-on-github/managing-your-membership-in-organizations/publicizing-or-hiding-organization-membership)"}

	return verifyStep
}

var gpgNameEmailRegex = regexp.MustCompile(`.*\<(.*)\>`)

func VerifyKey(keyData string, providers provider.List, cancelVerifierFn context.CancelFunc) *verification.Step {
	verifyStep := &verification.Step{
		Name: "Validate GPG key",
	}

	var key *crypto.Key
	verifyStep.RunStep("Key is a valid PGP key", func() error {
		// From internal/gpg/key.go
		k, err := crypto.NewKeyFromArmored(string(keyData))
		if err != nil {
			return fmt.Errorf("could not parse key: %w", err)
		}
		key = k
		return nil
	})

	if key == nil {
		// The previous step failed.
		return verifyStep
	}

	expiredStep := verifyStep.RunStep("Key is not expired", func() error {
		if key.IsExpired() {
			return fmt.Errorf("key has expired, whilst this is accepted by the registry, please ensure a renewed key is used for signing new versions of providers")
		}
		return nil
	})

	// Expired keys are still accepted. They remain valid for verifying
	// signatures they produced while valid. This should be a warning and not an error
	expiredStep.FailureToWarning()

	verifyStep.RunStep("Key is not revoked", func() error {
		if key.IsRevoked() {
			return fmt.Errorf("key is revoked")
		}
		return nil
	})

	verifyStep.RunStep("Key can be used for signing", func() error {
		// Use gpg.CanSign rather than key.CanVerify so that an expired key,
		// is not rejected here purely for being expired.
		if !gpg.CanSign(key) && !key.CanVerify() {
			return fmt.Errorf("key cannot be used for signing")
		}
		return nil
	})

	emailStep := verifyStep.RunStep("Key has a valid identity and email. (Email is preferable but optional)", func() error {
		if key.GetFingerprint() == "" {
			return fmt.Errorf("key has no fingerprint")
		}

		entity := key.GetEntity()
		if entity == nil {
			return fmt.Errorf("key has no entity")
		}

		identities := entity.Identities
		if len(identities) == 0 {
			return fmt.Errorf("key has no identities")
		}

		for idName, identity := range identities {
			if identity.Name == "" {
				return fmt.Errorf("key identity %s has no name", idName)
			}

			email := gpgNameEmailRegex.FindStringSubmatch(identity.Name)
			if len(email) != 2 {
				return fmt.Errorf("key identity %s has no email", idName)
			}

			_, err := mail.ParseAddress(email[1])
			if err != nil {
				return fmt.Errorf("key identity %s has an invalid email: %w", idName, err)
			}
		}

		return nil
	})

	emailStep.FailureToWarning()

	if !verifyStep.DidFail() {
		gpgStep := verifyStep.RunStep("Key is used to sign at least one provider", func() error {
			// Inspired by OpenTofu's getproviders
			keyring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(string(keyData)))
			if err != nil {
				return fmt.Errorf("error decoding signing key: %w", err)
			}

			foundProviderForKey := false

			err = providers.Parallel(20, func(p provider.Provider) error {
				meta, err := p.ReadMetadata()
				if err != nil {
					return err
				}
				meta.Logger.Info("Starting key signature checks")

				var versionChecks []parallel.Action
				for _, version := range meta.Versions {
					version := version
					versionChecks = append(versionChecks, func() error {
						logger := meta.Logger.With(slog.String("version", version.Version))
						logger.Info("Begin version check")

						// Inspired by OpenTofu's getproviders
						shasumResp, err := p.Github.DownloadAssetContents(version.SHASumsURL)
						if err != nil {
							return err
						}

						sigResp, err := p.Github.DownloadAssetContents(version.SHASumsSignatureURL)
						if err != nil {
							return err
						}

						_, err = openpgp.CheckDetachedSignature(keyring, bytes.NewReader(shasumResp), bytes.NewReader(sigResp), nil)
						if errors.Is(err, openpgpErrors.ErrUnknownIssuer) {
							return nil
						}

						if err != nil {
							// If in enforcing mode (or if the error isn’t related to expiry) return immediately.
							if !errors.Is(err, openpgpErrors.ErrKeyExpired) && !errors.Is(err, openpgpErrors.ErrSignatureExpired) {
								return fmt.Errorf("error checking signature: %w", err)
							}
						}

						// Key might be expired, but that's allowed
						logger.Info("Key is valid for provider version")
						foundProviderForKey = true
						// Key was verified successfully, we can cancel all the parallelized requests
						cancelVerifierFn()
						return nil
					})
				}
				err = errors.Join(parallel.ForEach(versionChecks, 10)...)

				// TODO: Remove this check, I just used to test if we were skipping the errors correctly
				if errors.Is(err, context.Canceled) {
					meta.Logger.Info("Context cancel")
				}

				if err != nil && !errors.Is(err, context.Canceled) {
					meta.Logger.Error(err.Error())
				}
				return nil
			})
			if err != nil {
				return err
			}
			if !foundProviderForKey {
				return fmt.Errorf("key is not used to sign any known provider")
			}
			return nil
		})

		gpgStep.FailureToWarning()
	}

	return verifyStep
}

type issueData struct {
	namespace    string
	providerName string
	keyData      string
}

func extractIssueData(issueBody string) (issueData, error) {
	var data issueData

	inNamespace := false
	inProviderName := false
	inKeyData := false

	for line := range strings.Lines(issueBody) {
		if strings.Contains(line, "### Provider Namespace") {
			inNamespace = true
			inProviderName = false
			inKeyData = false
			continue
		}
		if strings.Contains(line, "### Provider Name") {
			inNamespace = false
			inProviderName = true
			inKeyData = false
			continue
		}
		if strings.Contains(line, "### Public Membership") {
			inNamespace = false
			inProviderName = false
			inKeyData = false
		}
		if strings.Contains(line, "### Provider GPG Key") {
			inNamespace = false
			inProviderName = false
			inKeyData = true
			continue
		}

		if inNamespace {
			data.namespace += line
		}
		if inProviderName {
			data.providerName += line
		}
		if inKeyData {
			data.keyData += line
			if strings.Contains(line, "END PGP PUBLIC KEY BLOCK") {
				inKeyData = false
			}
		}
	}

	data.namespace = strings.TrimSpace(data.namespace)
	data.namespace = strings.ToLower(data.namespace)

	data.providerName = strings.TrimSpace(data.providerName)
	data.providerName = strings.ToLower(data.providerName)

	data.keyData = strings.TrimSpace(data.keyData)

	reg := regexp.MustCompile("^[a-zA-Z0-9-]*$")

	if !reg.Match([]byte(data.namespace)) || len(data.namespace) == 0 {
		return data, fmt.Errorf("Failed validation: Invalid namespace name: %q", data.namespace) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
	}

	if data.providerName == "_no response_" {
		data.providerName = ""
	}
	if !reg.Match([]byte(data.providerName)) {
		return data, fmt.Errorf("Failed validation: Invalid provider name: %q", data.providerName) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
	}
	if strings.HasPrefix(data.providerName, "terraform-provider-") {
		return data, fmt.Errorf("Failed validation: It seems like you accidentally added the 'terraform-provider-' prefix: %q", data.providerName) //nolint:staticcheck // ST1005: keeping capitalized for user-facing output
	}

	return data, nil
}
