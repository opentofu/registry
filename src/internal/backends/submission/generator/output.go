package generator

// SubmissionTargetRepositoryCb defines the signature of a function that is able to provide a path for the
// target (module or provider) repository. This is used later to identify a target to generate the registry metadata
// for.
type SubmissionTargetRepositoryCb func() (string, error)

// DataGenerator generates the metadata for a specific target (module or provider).
// The Run method receives the data directory (the path where the file needs to be generated) and the
// SubmissionTargetRepositoryCb because a single instance of such a generator can be used to process multiple
// resources of the same type.
type DataGenerator interface {
	Run(dataDir string, cb SubmissionTargetRepositoryCb) (Output, error)
	Name() string
}

type Namespacer interface {
	Namespace() string
	Name() string
}

// Output is what a DataGenerator#Run returns. This is an interface because, especially for the Git related methods,
// different targets have different formats and different file paths.
type Output interface {
	Namespacer
	CommitMessage() string
	BranchName() string
	PullRequestDescription(dataDir string, issueNumber int, runURL string) string

	File() string
	Exists() bool

	Repository() string
	InDataPath() []string
}
