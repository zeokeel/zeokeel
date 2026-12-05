// Port of DSH packages/experimental/forge-github/src/pull-request-node.ts.
//
// The node id of a pull request that a GraphQL mutation names, read together
// with the head the write must still find.

package forgegithub

import (
	"context"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// pullRequestNodeQuery reads the node id and head commit of one pull request.
const pullRequestNodeQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { id headRefOid } }
}`

// pullRequestNode reads a pull request's node id before a write, refusing once
// its head is not headSha. A nil headSha accepts any head.
func pullRequestNode(read GraphqlReader, ref forge.ChangeRequestRef, headSha *string, signal context.Context) (string, *forge.ForgeActionFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return "", nil, err
	}
	body, failure, readErr := read(signal, []string{
		"api", "graphql", "--hostname", repository.Host, "-f", "query=" + pullRequestNodeQuery,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number),
	})
	if readErr != nil {
		return "", nil, readErr
	}
	if failure != nil {
		code := forge.ActionFailed
		if failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return "", &forge.ForgeActionFailure{Code: code, Message: failure.Message}, nil
	}
	node, ok := decodePullRequestNodeRead(body)
	if !ok {
		return "", &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitHub response to the pull request read"}, nil
	}
	if node == nil {
		return "", &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
	}
	if headSha != nil && !strings.EqualFold(node.HeadRefOid, *headSha) {
		return "", &forge.ForgeActionFailure{Code: forge.ActionStale,
			Message: "the pull request head moved from " + *headSha + " to " + node.HeadRefOid}, nil
	}
	return node.ID, nil, nil
}

// pullRequestNodeRead is the id and head of one pull request.
type pullRequestNodeRead struct {
	ID         string
	HeadRefOid string
}

// decodePullRequestNodeRead validates pullRequestNodeQuery's answer; a nil
// result with ok reports a missing repository or pull request.
func decodePullRequestNodeRead(body any) (*pullRequestNodeRead, bool) {
	object, ok := asObject(body)
	if !ok {
		return nil, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return nil, false
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return nil, false
	}
	if rawRepository == nil {
		return nil, true
	}
	repository, ok := asObject(rawRepository)
	if !ok {
		return nil, false
	}
	rawPull, exists := repository["pullRequest"]
	if !exists {
		return nil, false
	}
	if rawPull == nil {
		return nil, true
	}
	pull, ok := asObject(rawPull)
	if !ok {
		return nil, false
	}
	id, ok := asString(pull["id"])
	if !ok {
		return nil, false
	}
	head, ok := asString(pull["headRefOid"])
	if !ok {
		return nil, false
	}
	return &pullRequestNodeRead{ID: id, HeadRefOid: head}, true
}
