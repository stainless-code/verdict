package threadscore

import (
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
)

// Live is one thread as a gate reads it off the host. Unlike the stored feed
// it drops no row and caps no body: a gate must see what it cannot read.
type Live struct {
	// Raw is the host's own row, which a change signature is taken over.
	Raw  any
	Path string
	// Body is the opening comment, which carries the finding marker last.
	Body     string
	Login    string
	AuthorID string
	// Resolvable marks a review thread: one the host keeps a resolution for.
	Resolvable bool
	// Resolved is set only when the host positively says so.
	Resolved   bool
	Unreadable bool
	// Own marks a root the signed-in account wrote.
	Own bool
	// Capped marks a reply list the host cut short.
	Capped bool
	// Notes counts the thread's comments, replies included, on a host whose
	// roots do not carry them. Zero where the raw row does.
	Notes int
}

// OpenCount is the one open-thread rule every gate counts by. unreadable is
// how many of the open ones are open only because their state cannot be read.
func OpenCount(threads []Live) (open, unreadable int) {
	for i := range threads {
		if threads[i].Resolvable && !threads[i].Resolved {
			open++
		}
		if threads[i].Unreadable {
			unreadable++
		}
	}
	return open, unreadable
}

// Identity is the signed-in account as its host tells accounts apart.
type Identity struct {
	Login string
	ID    string
	// ByID marks a host whose names are not unique, so only ids may match.
	ByID bool
}

// Is reports whether an author is this account. An empty key never matches.
func (i Identity) Is(login, id string) bool {
	if i.ByID {
		return id != "" && id == i.ID
	}
	return login != "" && login == i.Login
}

// LiveGitHub reads GraphQL reviewThreads nodes.
func LiveGitHub(nodes []any) []Live {
	out := make([]Live, 0, len(nodes))
	for _, node := range nodes {
		m := obj(node)
		resolved, known := m["isResolved"].(bool)
		comments := obj(m[keyComments])
		rows, listed := comments["nodes"].([]any)
		live := Live{
			Raw: node, Path: str(m, keyPath), Resolvable: true, Resolved: resolved, Unreadable: !known,
			Capped: !listed || jq.R(comments["totalCount"]) != strconv.Itoa(len(rows)),
		}
		if len(rows) > 0 {
			root := obj(rows[0])
			live.Body = str(root, keyBody)
			live.Login = str(obj(root[keyAuthor]), keyLogin)
			live.Own = root["viewerDidAuthor"] == true
		}
		out = append(out, live)
	}
	return out
}

// LiveGitLab reads MR discussions, resolved or not as [GitLabState] says. A
// resolvable discussion is a review thread with or without a diff position.
func LiveGitLab(discussions []any) []Live {
	out := make([]Live, 0, len(discussions))
	for _, d := range discussions {
		open, unreadable := GitLabState(d)
		live := Live{Raw: d, Resolvable: open, Unreadable: unreadable}
		if notes := gitLabNotes(obj(d)); len(notes) > 0 {
			root := notes[0]
			author, position := obj(root[keyAuthor]), obj(root["position"])
			live.Path = str(position, "new_path", "old_path")
			live.Body = str(root, keyBody)
			live.Login = str(author, "username")
			live.Resolvable = open || root["resolvable"] != false
			live.Resolved = !open && root["resolved"] == true
		}
		out = append(out, live)
	}
	return out
}

// LiveForgejo reads the comments of submitted reviews. Only a conversation's
// first comment carries the resolver.
func LiveForgejo(comments []map[string]any) []Live {
	conversations := forgejo.Conversations(comments)
	out := make([]Live, 0, len(conversations))
	for _, conversation := range conversations {
		root := conversation[0]
		resolved, unreadable := forgejo.Resolution(root)
		out = append(out, Live{
			Raw: conversation, Path: str(root, keyPath), Body: str(root, keyBody),
			Login: str(obj(root["user"]), keyLogin), Resolvable: true, Resolved: resolved, Unreadable: unreadable,
			Notes: len(conversation),
		})
	}
	return out
}

// LiveBitbucket reads the comment list. Only an inline root is a review
// thread: a general comment, verdict's summary included, never blocks.
func LiveBitbucket(comments []map[string]any) []Live {
	rows := make([]any, 0, len(comments))
	for _, comment := range comments {
		rows = append(rows, comment)
	}
	kept, byID := bitbucketKept(rows)
	groups, _ := bitbucketGroups(kept, byID)
	var out []Live
	for _, m := range kept {
		if idStr(bitbucketRoot(m, byID)[keyID]) != idStr(m[keyID]) {
			continue
		}
		resolved, unreadable := bitbucket.Resolution(m)
		out = append(out, Live{
			Raw: m, Path: str(obj(m["inline"]), keyPath), Body: bitbucket.CommentBody(m),
			AuthorID: str(obj(m["user"]), "uuid"), Resolvable: bitbucket.IsInline(m),
			Resolved: resolved, Unreadable: unreadable && bitbucket.IsInline(m),
			Notes: len(groups[idStr(m[keyID])]),
		})
	}
	return out
}

// LiveAzure reads the thread list. A general, system, or deleted thread is
// never a review thread.
func LiveAzure(threads []map[string]any) []Live {
	out := make([]Live, 0, len(threads))
	for _, m := range threads {
		root, _ := azure.Root(m)
		resolvable := azure.Inline(m) && !azure.Deleted(m) && !azure.System(m)
		out = append(out, Live{
			Raw: m, Path: strings.TrimPrefix(str(obj(m["threadContext"]), "filePath"), "/"),
			Body: azure.Body(m), AuthorID: str(obj(root[keyAuthor]), keyID),
			Resolvable: resolvable, Resolved: !azure.Open(m),
			Unreadable: resolvable && !azure.StatusKnown(m),
		})
	}
	return out
}
