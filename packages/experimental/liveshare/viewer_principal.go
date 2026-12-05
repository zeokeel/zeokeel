// Port of DSH packages/experimental/liveshare/src/host/viewer-principal.ts.
//
// Caller identity of one share reader on this owner Host. Every Remote call a
// reader makes through a share speaks for a Peer whose principal is this value,
// so the Gateway, the `share-viewer` remote access policy, and the durable
// `user-rpc` message source all name the reader the same way.

package liveshare

import "github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"

// ShareViewerKind is the principal kind one share reader speaks for.
const ShareViewerKind = "share-viewer"

// ShareViewerPrincipal is one reader of one LiveShare share, as the Relay
// asserted it.
type ShareViewerPrincipal struct {
	Kind    string           `json:"kind"`
	ShareID string           `json:"shareId"`
	Actor   ShareViewerActor `json:"actor"`
}

// ShareViewerActor is the Relay-asserted reader identity; the display name is
// attribution data, not authority.
type ShareViewerActor struct {
	ProviderID  string  `json:"providerId"`
	TenantID    string  `json:"tenantId"`
	SubjectID   string  `json:"subjectId"`
	DisplayName *string `json:"displayName,omitempty"`
}

// ShareViewerPrincipalOf builds the principal one reader's calls speak for.
func ShareViewerPrincipalOf(shareID string, actor liveshareprotocol.ShareRpcActor) ShareViewerPrincipal {
	return ShareViewerPrincipal{Kind: ShareViewerKind, ShareID: shareID, Actor: ShareViewerActor{
		ProviderID: actor.ProviderID, TenantID: actor.TenantID, SubjectID: actor.SubjectID, DisplayName: actor.DisplayName}}
}

// ShareViewerOf reads the share reader one principal names, when it names one.
func ShareViewerOf(principalPrincipal map[string]any) (ShareViewerPrincipal, bool) {
	kind, _ := principalPrincipal["kind"].(string)
	if kind != ShareViewerKind {
		return ShareViewerPrincipal{}, false
	}
	shareID, _ := principalPrincipal["shareId"].(string)
	actorRecord, _ := asRecordValue(principalPrincipal["actor"])
	actor := ShareViewerActor{}
	actor.ProviderID, _ = actorRecord["providerId"].(string)
	actor.TenantID, _ = actorRecord["tenantId"].(string)
	actor.SubjectID, _ = actorRecord["subjectId"].(string)
	if displayName, ok := actorRecord["displayName"].(string); ok && displayName != "" {
		actor.DisplayName = &displayName
	}
	return ShareViewerPrincipal{Kind: kind, ShareID: shareID, Actor: actor}, true
}

// IsShareViewer reports whether one principal is the given reader of the given
// share.
func IsShareViewer(principal ShareViewerPrincipal, shareID string, actor liveshareprotocol.ShareRpcActor) bool {
	left := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: principal.Actor.ProviderID,
		TenantID: principal.Actor.TenantID, SubjectID: principal.Actor.SubjectID})
	right := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: actor.ProviderID,
		TenantID: actor.TenantID, SubjectID: actor.SubjectID})
	return principal.ShareID == shareID && left == right
}
