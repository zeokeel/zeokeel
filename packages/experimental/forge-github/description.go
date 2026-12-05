// Port of DSH packages/experimental/forge-github/src/description.ts.
//
// Pull request descriptions through GraphQL, with the image addresses a browser
// can load without a GitHub session.

package forgegithub

import (
	"context"
	"encoding/base64"
	"regexp"
	"strings"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// descriptionLabels is the most labels one read lists, GitHub's connection
// maximum.
const descriptionLabels = 100

// descriptionQuery reads one pull request's description, its rendered form, and
// its labels.
const descriptionQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { body bodyHTML createdAt labels(first: ` + "100" + `) { totalCount nodes { name color } } }
  }
}`

// attachmentUUID is a UUID, as GitHub names an uploaded attachment.
const attachmentUUID = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

// attachmentPattern matches an attachment address in Markdown:
// `https://<host>/user-attachments/assets/<uuid>`.
var attachmentPattern = regexp.MustCompile(`(?i)https://[^\s"'()<>]+/user-attachments/assets/(` + attachmentUUID + `)`)

// signedPattern matches a rendered image source signed for loading without a
// session, ending in `-<uuid>.<ext>?jwt=<token>`.
var signedPattern = regexp.MustCompile(`(?i)<img\b[^>]*\bsrc="(https://[^"]+-(` + attachmentUUID + `)\.[a-z0-9]+\?[^"]*\bjwt=([^"&]+)[^"]*)"`)

// hexColor matches a six-digit hexadecimal color.
var hexColor = regexp.MustCompile(`(?i)^[0-9a-f]{6}$`)

// readDescription reads a pull request's description.
func readDescription(read GraphqlReader, ref forge.ChangeRequestRef, signal context.Context) (forge.ChangeRequestDescription, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ChangeRequestDescription{}, nil, err
	}
	body, failure, readErr := read(signal, []string{
		"api", "graphql", "--hostname", repository.Host, "-f", "query=" + descriptionQuery,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number),
	})
	if readErr != nil {
		return forge.ChangeRequestDescription{}, nil, readErr
	}
	if failure != nil {
		return forge.ChangeRequestDescription{}, failure, nil
	}
	pull, ok := decodeDescription(body)
	if !ok {
		return forge.ChangeRequestDescription{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the description read"}, nil
	}
	if pull == nil {
		return forge.ChangeRequestDescription{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
			Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
	}
	images, expiresAt := signedImages(pull.Body, pull.BodyHTML)
	labels := make([]forge.ChangeRequestLabel, 0, len(pull.Labels.Nodes))
	for _, label := range pull.Labels.Nodes {
		var color *string
		if hexColor.MatchString(label.Color) {
			lower := strings.ToLower(label.Color)
			color = &lower
		}
		labels = append(labels, forge.ChangeRequestLabel{Name: label.Name, Color: color})
	}
	return forge.ChangeRequestDescription{
		Body: pull.Body, Labels: labels, LabelsTruncated: pull.Labels.TotalCount > len(pull.Labels.Nodes),
		Images: images, ImagesExpireAt: expiresAt, CreatedAt: pull.CreatedAt,
	}, nil, nil
}

// descriptionPull is one validated description answer.
type descriptionPull struct {
	Body      string
	BodyHTML  string
	CreatedAt string
	Labels    connection[struct {
		Name  string
		Color string
	}]
}

// decodeDescription validates descriptionQuery's answer; a nil result with ok
// reports a missing repository or pull request.
func decodeDescription(body any) (*descriptionPull, bool) {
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
	text, ok := asString(pull["body"])
	if !ok {
		return nil, false
	}
	html, ok := asString(pull["bodyHTML"])
	if !ok {
		return nil, false
	}
	createdAt, ok := asString(pull["createdAt"])
	if !ok {
		return nil, false
	}
	labels, ok := asObject(pull["labels"])
	if !ok {
		return nil, false
	}
	total, ok := asNonNegativeInt(labels["totalCount"])
	if !ok {
		return nil, false
	}
	rawNodes, ok := asArray(labels["nodes"])
	if !ok {
		return nil, false
	}
	result := &descriptionPull{Body: text, BodyHTML: html, CreatedAt: createdAt}
	result.Labels.TotalCount = total
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return nil, false
		}
		name, ok := asString(node["name"])
		if !ok {
			return nil, false
		}
		color, ok := asString(node["color"])
		if !ok {
			return nil, false
		}
		result.Labels.Nodes = append(result.Labels.Nodes, struct {
			Name  string
			Color string
		}{Name: name, Color: color})
	}
	return result, true
}

// signedImages pairs each attachment address in the Markdown with the signed
// address the rendered description gives its upload.
func signedImages(body, html string) (map[string]string, *string) {
	type signed struct {
		url     string
		expires *int64
	}
	signedByUUID := map[string]signed{}
	for _, match := range signedPattern.FindAllStringSubmatch(html, -1) {
		url := strings.ReplaceAll(match[1], "&amp;", "&")
		expiry := expiryOf(match[3])
		signedByUUID[strings.ToLower(match[2])] = signed{url: url, expires: expiry}
	}
	images := map[string]string{}
	var earliest *int64
	for _, match := range attachmentPattern.FindAllStringSubmatch(body, -1) {
		address := match[0]
		entry, ok := signedByUUID[strings.ToLower(match[1])]
		if !ok {
			continue
		}
		images[address] = entry.url
		if entry.expires != nil && (earliest == nil || *entry.expires < *earliest) {
			value := *entry.expires
			earliest = &value
		}
	}
	if earliest == nil {
		return images, nil
	}
	rendered := time.Unix(*earliest, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	return images, &rendered
}

// expiryOf reads the expiry of a signed address from its JSON Web Token.
func expiryOf(token string) *int64 {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	claims, ok := parseJSON(string(decoded))
	if !ok {
		return nil
	}
	object, ok := asObject(claims)
	if !ok {
		return nil
	}
	expiry, ok := asNumber(object["exp"])
	if !ok {
		return nil
	}
	value := int64(expiry)
	return &value
}
