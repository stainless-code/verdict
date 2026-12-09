package readcommon

import (
	"errors"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

// GraphQL queries, byte-identical to the pinned -f query= arguments
// (indentation included: the eval stub logs argv verbatim, so the
// harness compares these bytes between implementations). One constant per
// payload shape, never per verb.
const (
	// QueryThreadsFull is the authoritative threads.json read: the whole
	// thread (resolution, outdated, anchor, comment authors, bodies, ids).
	// It carries pageInfo so a cursor walk can page every thread instead of
	// trusting one page; comments carry totalCount so a capped comment list
	// marks the feed truncated instead of silently dropping replies.
	QueryThreadsFull = `
      query($owner:String!, $name:String!, $pr:Int!, $endCursor:String) {
        repository(owner:$owner, name:$name) {
          pullRequest(number:$pr) {
            reviewThreads(first:100, after:$endCursor) {
              pageInfo { hasNextPage endCursor }
              nodes {
                id
                isResolved
                isOutdated
                path
                line
                startLine
                diffSide
                comments(first:100) {
                  totalCount
                  nodes { id databaseId author { __typename login } body createdAt url viewerDidAuthor }
                }
              }
            }
          }
        }
      }`
	// QueryClosingIssues is the PR's linked-issue read. Its connection is an
	// IssueConnection, so the nodes are Issue objects themselves — not the
	// `{issue{…}}` wrapper a reference connection would carry.
	QueryClosingIssues = `
      query($owner:String!, $name:String!, $pr:Int!) {
        repository(owner:$owner, name:$name) {
          pullRequest(number:$pr) {
            closingIssuesReferences(first:20) {
              totalCount
              pageInfo { hasNextPage endCursor }
              nodes { number title body url state repository { nameWithOwner } }
            }
          }
        }
      }`
)

// ghCmdAPI and ghSubGraphQL are the gh subcommand pair every graphql read
// spells.
const (
	ghCmdAPI     = "api"
	ghSubGraphQL = "graphql"
)

// flagF is gh's typed field flag.
const flagF = "-F"

// SplitOwner splits owner/repo into its two halves.
func SplitOwner(repo string) (owner, name string) {
	if before, after, ok := strings.Cut(repo, "/"); ok {
		return before, after
	}
	return repo, ""
}

// ReviewThreadsArgv builds one GraphQL page read for the authoritative
// threads.json feed. cursor "" omits the endCursor variable (GraphQL's
// nullable String), so the walk needs no sentinel cursor.
func ReviewThreadsArgv(owner, name, pr, cursor string) []string {
	args := []string{
		ghCmdAPI, ghSubGraphQL,
		flagF, "owner=" + owner, flagF, "name=" + name, flagF, "pr=" + pr,
	}
	if cursor != "" {
		args = append(args, flagF, "endCursor="+cursor)
	}
	return append(args, "-f", "query="+QueryThreadsFull)
}

// opSlurpThreads and opSlurpClosing name the two paged reads in their errors.
const (
	opSlurpThreads = "slurp threads"
	opSlurpClosing = "slurp closing issues"
)

var (
	errNoThreadData  = errors.New("payload carries no reviewThreads data")
	errNoThreadList  = errors.New("payload carries no thread list")
	errNoClosingData = errors.New("payload carries no closingIssuesReferences data")
	errNoClosingList = errors.New("payload carries no linked-issue list")
	errNoPageSignal  = errors.New("payload does not say whether more pages follow")
	errNoPageCursor  = errors.New("payload names no cursor for the next page")
)

// ThreadsPage decodes one authoritative thread page: its reviewThreads
// nodes, the next cursor ("" when the host says the list ended), and whether
// more pages exist. A GraphQL errors payload is an error, never an empty
// page: writing an empty feed over a failed read would read as "no prior
// threads" on a re-review.
func ThreadsPage(stdout string) (nodes []any, next string, more bool, err error) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, "", false, jq.Sealed(opSlurpThreads, err)
	}
	threads := reviewThreadsNode(doc)
	if threads == nil {
		return nil, "", false, jq.Sealed(opSlurpThreads, errNoThreadData)
	}
	next, more, err = pageEnd(opSlurpThreads, threads["pageInfo"])
	if err != nil {
		return nil, "", false, err
	}
	nodes, listed := threads["nodes"].([]any)
	if !listed {
		return nil, "", false, jq.Sealed(opSlurpThreads, errNoThreadList)
	}
	return nodes, next, more, nil
}

// ClosingIssuesArgv builds the linked-issue read's argv for owner/name/pr.
func ClosingIssuesArgv(owner, name, pr string) []string {
	return []string{
		ghCmdAPI, ghSubGraphQL,
		flagF, "owner=" + owner, flagF, "name=" + name, flagF, "pr=" + pr,
		"-f", "query=" + QueryClosingIssues,
	}
}

// ClosingIssuesPage decodes the linked-issue payload into its node list and
// whether the host held more than one page. A payload without the connection,
// its list, or a paging signal is an error, never an empty complete list:
// reading a failed call as "this PR links nothing" would drop the issue the
// review was asked to check against. Like [ThreadsPage], a page that says more
// follow must name where.
func ClosingIssuesPage(stdout string) (nodes []any, more bool, err error) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, false, jq.Sealed(opSlurpClosing, err)
	}
	connection := closingIssuesNode(doc)
	if connection == nil {
		return nil, false, jq.Sealed(opSlurpClosing, errNoClosingData)
	}
	_, more, err = pageEnd(opSlurpClosing, connection["pageInfo"])
	if err != nil {
		return nil, false, err
	}
	nodes, listed := connection["nodes"].([]any)
	if !listed {
		return nil, false, jq.Sealed(opSlurpClosing, errNoClosingList)
	}
	return nodes, more, nil
}

func closingIssuesNode(doc any) map[string]any {
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil
	}
	data, ok := jq.AsMap(m["data"])
	if !ok {
		return nil
	}
	repository, ok := jq.AsMap(data["repository"])
	if !ok {
		return nil
	}
	pull, ok := jq.AsMap(repository["pullRequest"])
	if !ok {
		return nil
	}
	issues, ok := jq.AsMap(pull["closingIssuesReferences"])
	if !ok {
		return nil
	}
	return issues
}

// pageEnd reads whether another page follows and where it starts. A page that
// does not say is never taken for the last one.
func pageEnd(op string, pageInfo any) (next string, more bool, err error) {
	info, _ := jq.AsMap(pageInfo)
	more, said := info["hasNextPage"].(bool)
	switch {
	case !said:
		return "", false, jq.Sealed(op, errNoPageSignal)
	case !more:
		return "", false, nil
	}
	cursor, named := info["endCursor"].(string)
	if !named || cursor == "" {
		return "", false, jq.Sealed(op, errNoPageCursor)
	}
	return cursor, true, nil
}

func reviewThreadsNode(doc any) map[string]any {
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil
	}
	data, ok := m["data"].(map[string]any)
	if !ok {
		return nil
	}
	repository, ok := data["repository"].(map[string]any)
	if !ok {
		return nil
	}
	pull, ok := repository["pullRequest"].(map[string]any)
	if !ok {
		return nil
	}
	threads, ok := pull["reviewThreads"].(map[string]any)
	if !ok {
		return nil
	}
	return threads
}
