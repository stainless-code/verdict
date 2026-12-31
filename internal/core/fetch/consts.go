package fetchcore

const (
	keyAdds        = "adds"
	keyAdditions   = "additions"
	keyAuthor      = "author"
	keyBaseRef     = "base_ref"
	keyBaseSHA     = "base_sha"
	keyBody        = "body"
	keyCommitID    = "commitId"
	keyData        = "data"
	keyDels        = "dels"
	keyDeletions   = "deletions"
	keyDescription = "description"
	keyDraft       = "draft"
	keyEstimated   = "estimated_bytes"
	keyFiles       = "files"
	keyFilename    = "filename"
	keyHeadRef     = "head_ref"
	keyHeadSHA     = "head_sha"
	keyID          = "id"
	keyIndex       = "index"
	keyIssue       = "issue"
	keyItems       = "items"
	keyJSON        = "json"
	keyKind        = "kind"
	keyLabels      = "labels"
	keyLogin       = "login"
	keyName        = "name"
	keyNumber      = "number"
	keyPath        = "path"
	keyPR          = "pr"
	keyProvider    = "provider"
	keySchema      = "schema_version"
	keySource      = "source"
	keyState       = "state"
	keyStatus      = "status"
	keySuggestion  = "suggestion"
	keyTitle       = "title"
	keyURL         = "url"

	fullDiffFile = "full.diff"

	planFile = "plan.txt"

	suffixChunks          = "/chunks/"
	suffixChunkManifest   = "/chunks/manifest.json"
	suffixDiffErr         = "/.diff.err"
	suffixFullDiff        = "/full.diff"
	suffixIncremental     = "/incremental.diff"
	suffixIncrementalNote = "/incremental.diff.note"
	suffixRawDiff         = "/full.raw.diff"
	suffixIdentity        = "/identity.json"
	suffixInlineJSON      = "/inline.json"
	suffixKBRecall        = "/kb-recall.json"
	suffixKBTxt           = "/kb.txt"
	suffixLensesTxt       = "/lenses.txt"
	suffixRevertsTxt      = "/reverts.txt"
	suffixMetaErr         = "/.meta.err"
	suffixProcedureMD     = "/procedure.md"
	suffixPRJSON          = "/PR.json"
	suffixReviewsJSON     = "/reviews.json"
	suffixThreadsJSON     = "/threads.json"

	binAz              = "az"
	binCurl            = "curl"
	binGlab            = "glab"
	ghCmdPR            = "pr"
	flagH              = "-H"
	flagOut            = "-o"
	flagQuery          = "--query"
	flagChunk          = "--chunk"
	flagCurlDisable    = "--disable"
	flagCurlFail       = "-sf"
	flagCurlInclude    = "-i"
	flagCurlFollowFail = "-sfL"
	// flagCurlPublicFail is the anonymous read's flag set: -S keeps curl's own
	// error line on stderr, which is the only text a 403, 404, or 429 leaves
	// behind (a silent -s turns every one of them into an empty failure).
	flagCurlPublicFail = "-sSfL"
	flagDetach         = "--detach"
	flagForce          = "--force"
	flagJSON           = "--json"
	flagPaginate       = "--paginate"
	flagRepo           = "-R"
	flagResource       = "--resource"
	flagVerify         = "--verify"
	flagQuiet          = "-q"
	commitSuffix       = "^{commit}"

	gitCmdDiff        = "diff"
	gitCmdRevParse    = "rev-parse"
	gitCmdWorktree    = "worktree"
	gitCmdCommitTree  = "commit-tree"
	gitCmdStash       = "stash"
	gitCmdStatus      = "status"
	gitWorktreeAdd    = "add"
	gitWorktreeRemove = "remove"
	gitStashCreate    = "create"
	gitHeadRef        = "HEAD"
	gitRange3         = "..."
	modeBranch        = "branch"
	modeRange         = "range"
	modeStash         = "stash"
	modeStaged        = "staged"

	providerAzure     = "azure"
	providerBitbucket = "bitbucket"
	providerCafe      = "cafe"
	providerForgejo   = "forgejo"
	providerGitCafe   = "gitcafe"
	providerGitHub    = "github"
	providerGitLab    = "gitlab"
	gitlabProjects    = "projects/"
	stateActive       = "active"
	stateClosed       = "closed"
	stateMerged       = "merged"
	stateOpen         = "open"
	stateUnknown      = "unknown"
	statusModified    = "modified"
	noteKindDiff      = "DiffNote"

	keyLine        = "line"
	keySide        = "side"
	sideLeft       = "LEFT"
	sideRight      = "RIGHT"
	tierStandard   = "standard"
	nullStr        = "null"
	strTrue        = "true"
	devNullPath    = "/dev/null"
	emptyJSONArray = "[]\n"
	newline        = "\n"
	dblQuote       = "\""
	pathSep        = "/"

	codeAuthMissing    = "auth-missing"
	codeBadProvider    = "bad-provider"
	codeThreadsFailed  = "threads-failed"
	codeBadRange       = "bad-range"
	codeConflictedTree = "conflicted-tree"
	codeBadSlug        = "bad-slug"
	codeWorktreeFailed = "worktree-failed"

	msgUnreadablePR   = "unreadable %s/PR.json (re-fetch the PR)"
	msgWorktreeCommit = "verdict fetch-local --worktree target"
	msgWriteFullDiff  = "could not write %s/full.diff: %v"
	msgWriteInline    = "could not write %s/inline.json: %v"
	msgWriteReviews   = "could not write %s/reviews.json: %v"
	noChunkRef        = "(no readable chunk diff ref)"

	numBase10           = 10
	numBitSize          = 64
	numExcerpt          = 200
	numExcerptShort     = 120
	threadBodyExcerpt   = 400
	numShownHits        = 5
	numShownPaths       = 10
	numSlugMax          = 48
	numStatFields       = 3
	numTopRules         = 3
	numWorktreeSuffixes = 99
	repoParts           = 3
	cafeMaxPages        = 20
	recallBaseScore     = 0.5
	dirPerm             = 0o755
	gitConfigMode       = 0o644
)

const (
	ghCmdAPI       = "api"
	apiReposPrefix = "repos/"
	stashRefPrefix = "stash@{"
	spaceSep       = " "
	schemaV1       = "1"
	diffSuffix     = ".diff"
)

const (
	publicAPIHost        = "https://api.github.com/"
	publicDiffAccept     = "Accept:application/vnd.github.v3.diff"
	publicFilesPath      = "/files"
	publicReviewsPath    = "/reviews"
	publicCommentsPath   = "/comments"
	publicFilesSource    = "api"
	publicFilesourceFile = "/filesource.json"
	msgPublicThreads     = "thread resolution needs 'gh auth login'; this public bundle records none"
)

const (
	publicPerPage   = 100
	publicRateLimit = 60
)

const (
	issueMaxLinked  = 5
	issueMaxBytes   = 64 << 10
	issueMaxGraphQL = 20
	issueExt        = ".md"
)

const (
	issueKindBare   = "bare"
	issueKindGitHub = "github"
)

const (
	reasonHostError      = "host-error"
	reasonMissingTool    = "missing-tool"
	reasonNotFound       = "not-found"
	reasonOverBytes      = "bytes"
	reasonOverFiles      = "files"
	reasonOverItems      = "items"
	reasonOverIssues     = "issues"
	reasonTruncatedBytes = "bytes"
	reasonTruncatedList  = "list"
	reasonUnauthorized   = "unauthorized"
	reasonUnsupported    = "unsupported"
	reasonRateLimited    = "rate-limited"
)

const (
	msgIssueWhitespace      = "--issue %s: whitespace is not an issue reference"
	msgIssueUnrecognized    = "--issue %s: unrecognized issue reference (want owner/repo#12, #12, or a GitHub issue URL)"
	msgIssueNeedsNumber     = "--issue %s: an issue reference needs a number"
	msgIssueBareProvider    = "--issue %s: a bare #N needs --provider github (name the repo as owner/repo#N)"
	msgIssueUnavailable     = "issue-unavailable (%s): %s"
	msgIssueTruncated       = "issue-truncated (%s): %s"
	msgIssueOverCap         = "issue-over-cap (%s): %s"
	msgIssueOverIssues      = "issue-over-cap (%s): kept %d of %d linked issues"
	msgIssueUnsupported     = "issue-unavailable (%s): %s has no linked-issue read in this build (link the issue with --issue)"
	msgIssueLinkedReadError = "%s#%s linked issues"
)
