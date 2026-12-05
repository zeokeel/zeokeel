// Port of DSH packages/experimental/forge-gitlab/src/description.ts.
//
// Merge request descriptions through GraphQL, with the uploads they name at
// the addresses GitLab serves them from.

package forgegitlab

import (
	"context"
	"regexp"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// descriptionLabels is the most labels one read lists, GitLab's connection page
// maximum.
const descriptionLabels = 100

// DescriptionQuery reads one merge request's description, creation time, and
// labels, with its project's id; variables `path` and `iid` are strings.
var DescriptionQuery = `query($path: ID!, $iid: String!) {
  project(fullPath: $path) { id mergeRequest(iid: $iid) { description createdAt labels(first: ` + jsInt(descriptionLabels) + `) { count nodes { title color } } } }
}`

// ProjectIDPattern matches the global id of a project, which ends in the number
// that names the project in upload addresses.
var ProjectIDPattern = regexp.MustCompile(`^gid://gitlab/Project/[0-9]+$`)

// uploadPattern is the start of an upload address as GitLab writes it in
// Markdown, `/uploads/<32 hex digits>/<file>` without host or project, where a
// Markdown link or image (`](`) or an HTML `src="` names it.
var uploadPattern = regexp.MustCompile(`(\]\(|\bsrc=")(/uploads/[0-9a-f]{32}/)`)

// labelColorPattern matches a label color as GitLab reports it, `#rrggbb`.
var labelColorPattern = regexp.MustCompile(`(?i)^#([0-9a-f]{6})$`)

// descriptionNode is one merge request's description as the query reads it.
type descriptionNode struct {
	projectID   string
	missing     bool
	description *string
	createdAt   string
	labelsCount int
	labels      []forge.ChangeRequestLabel
}

// WithUploadAddresses gives the uploads that a Markdown text names the
// addresses GitLab's own rendering gives them,
// `https://<host>/-/project/<project id>/uploads/…`. project is the project's
// global id, which ProjectIDPattern accepts.
func WithUploadAddresses(text, host, project string) string {
	uploads := "https://" + host + "/-/project/" + project[strings.LastIndex(project, "/")+1:]
	return uploadPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := uploadPattern.FindStringSubmatch(match)
		return parts[1] + uploads + parts[2]
	})
}

// parseDescriptionNode validates the answer to DescriptionQuery.
func parseDescriptionNode(body any) (descriptionNode, bool) {
	record, ok := asObject(body)
	if !ok {
		return descriptionNode{}, false
	}
	projectValue, present := record["project"]
	if !present {
		return descriptionNode{}, false
	}
	if projectValue == nil {
		return descriptionNode{missing: true}, true
	}
	project, ok := asObject(projectValue)
	if !ok {
		return descriptionNode{}, false
	}
	projectID, ok := project.requiredString("id")
	if !ok || !ProjectIDPattern.MatchString(projectID) {
		return descriptionNode{}, false
	}
	mergeValue, present := project["mergeRequest"]
	if !present {
		return descriptionNode{}, false
	}
	node := descriptionNode{projectID: projectID}
	if mergeValue == nil {
		node.missing = true
		return node, true
	}
	merge, ok := asObject(mergeValue)
	if !ok {
		return descriptionNode{}, false
	}
	description, ok := merge.nullableString("description")
	if !ok {
		return descriptionNode{}, false
	}
	createdAt, ok := merge.requiredString("createdAt")
	if !ok {
		return descriptionNode{}, false
	}
	labels, ok := merge.requiredObject("labels")
	if !ok {
		return descriptionNode{}, false
	}
	count, ok := labels.requiredInteger("count")
	if !ok || count < 0 {
		return descriptionNode{}, false
	}
	nodes, ok := labels.requiredArray("nodes")
	if !ok {
		return descriptionNode{}, false
	}
	converted := make([]forge.ChangeRequestLabel, 0, len(nodes))
	for _, entry := range nodes {
		label, ok := asObject(entry)
		if !ok {
			return descriptionNode{}, false
		}
		title, ok := label.requiredString("title")
		if !ok {
			return descriptionNode{}, false
		}
		color, ok := label.requiredString("color")
		if !ok {
			return descriptionNode{}, false
		}
		var parsedColor *string
		if match := labelColorPattern.FindStringSubmatch(color); match != nil {
			lowered := jsLower(match[1])
			parsedColor = &lowered
		}
		converted = append(converted, forge.ChangeRequestLabel{Name: title, Color: parsedColor})
	}
	node.description = description
	node.createdAt = createdAt
	node.labelsCount = count
	node.labels = converted
	return node, true
}

// ReadDescription reads a merge request's description and labels through one
// request. Upload addresses in the description become the ones
// WithUploadAddresses gives them, and `images` maps none.
func ReadDescription(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef) (forge.ChangeRequestDescription, *forge.ForgeFailure, error) {
	path, err := CheckedProject(ref)
	if err != nil {
		return forge.ChangeRequestDescription{}, nil, err
	}
	read := api.Graphql(ctx, ref.Repository.Host, DescriptionQuery, map[string]any{"path": path, "iid": jsInt(ref.Number)})
	if read.Err != nil {
		return forge.ChangeRequestDescription{}, nil, read.Err
	}
	if !read.OK {
		return forge.ChangeRequestDescription{}, read.Failure, nil
	}
	node, ok := parseDescriptionNode(read.Body)
	if !ok {
		return forge.ChangeRequestDescription{}, unavailable("unexpected GitLab response to the description read"), nil
	}
	if node.missing {
		return forge.ChangeRequestDescription{}, notFound("merge request " + jsInt(ref.Number) + " was not found"), nil
	}
	body := ""
	if node.description != nil {
		body = *node.description
	}
	return forge.ChangeRequestDescription{
		Body:            WithUploadAddresses(body, ref.Repository.Host, node.projectID),
		Labels:          node.labels,
		LabelsTruncated: node.labelsCount > len(node.labels),
		Images:          map[string]string{},
		ImagesExpireAt:  nil,
		CreatedAt:       node.createdAt,
	}, nil, nil
}

// unavailable is a read failure GitLab did not explain.
func unavailable(message string) *forge.ForgeFailure {
	return &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: message}
}

// notFound is a change request GitLab does not have.
func notFound(message string) *forge.ForgeFailure {
	return &forge.ForgeFailure{Code: forge.FailureNotFound, Message: message}
}
