// Port of DSH packages/experimental/liveshare/tests/owner-persistence.spec.ts
// and the disk-format assertions of tests/host-restore.spec.ts.
//
// The owner state file is shared with DSH, so these tests pin the exact bytes a
// write produces (two-space indent, object-literal member order, no HTML
// escaping) and the legacy records a restore must still read.

package liveshare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shareFixture() OwnerShare {
	expires := "2026-10-03T00:00:00.000Z"
	return OwnerShare{
		ShareID:           "share-one",
		SessionIDs:        []string{"session-one", "session-two"},
		SessionTitle:      "Review the migration",
		AccessMode:        "selected",
		Link:              "https://relay.example/?shareId=share-one",
		Relay:             "https://relay.example",
		GatewayToken:      "token-one",
		AllowedSubjectIDs: []string{"user_viewer"},
		Access: &ShareAccessSummary{Mode: "selected", Selected: []ShareAccessSelection{},
			DeploymentAllowedSubjectIDs: []string{}, ShareAllowedSubjectIDs: []string{"user_viewer"},
			BroadenedByDeploymentSubjects: false, IdentityKeyACL: true},
		Revision:    1,
		CreatedAt:   "2026-10-01T00:00:00.000Z",
		ExpiresAt:   &expires,
		AllowsFork:  true,
		SessionMode: SessionModeWrite,
		ViewerPlugins: []ViewerPluginPolicy{{Plugin: "session", Mode: "selected",
			Endpoints: func() *[]string { names := []string{"list"}; return &names }()}},
		Online: true,
	}
}

func TestOwnerStateWritesTheDocumentDSHReads(t *testing.T) {
	file := filepath.Join(t.TempDir(), "owner-shares.json")
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-one", shareFixture())
	pending := NewOrderedMap[PendingRelayRemoval]()
	pending.Set("share-gone", PendingRelayRemoval{Relay: "https://relay.example", ShareID: "share-gone", GatewayToken: "token-two"})
	relay := "https://relay.example"
	if err := WriteOwnerState(file, &relay, "instance-one", shares, pending); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{
  "instanceId": "instance-one",
  "relayUrl": "https://relay.example",
  "shares": [
    {
      "shareId": "share-one",
      "sessionIds": [
        "session-one",
        "session-two"
      ],
      "sessionTitle": "Review the migration",
      "accessMode": "selected",
      "relay": "https://relay.example",
      "gatewayToken": "token-one",
      "allowedSubjectIds": [
        "user_viewer"
      ],
      "access": {
        "mode": "selected",
        "selected": [],
        "deploymentAllowedSubjectIds": [],
        "shareAllowedSubjectIds": [
          "user_viewer"
        ],
        "broadenedByDeploymentSubjects": false,
        "identityKeyAcl": true
      },
      "createdAt": "2026-10-01T00:00:00.000Z",
      "expiresAt": "2026-10-03T00:00:00.000Z",
      "allowsFork": true,
      "sessionMode": "write",
      "viewerPlugins": [
        {
          "plugin": "session",
          "mode": "selected",
          "endpoints": [
            "list"
          ]
        }
      ]
    }
  ],
  "pendingRemovals": [
    {
      "relay": "https://relay.example",
      "shareId": "share-gone",
      "gatewayToken": "token-two"
    }
  ]
}`
	if string(content) != want {
		t.Fatalf("state file = %s", content)
	}
	// Mode 0600: the file holds the gateway tokens.
	if info, err := os.Stat(file); err == nil && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}

	loaded, err := LoadOwnerState(file)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.InstanceID != "instance-one" || loaded.RelayURL == nil || *loaded.RelayURL != relay {
		t.Fatalf("loaded = %+v", loaded)
	}
	share, ok := loaded.Shares.Get("share-one")
	if !ok || share.ShareID != "share-one" || len(share.SessionIDs) != 2 || share.SessionMode != SessionModeWrite ||
		!share.AllowsFork || share.Online || share.Access == nil || !share.Access.IdentityKeyACL {
		t.Fatalf("share = %+v", share)
	}
	if !strings.HasSuffix(share.Link, "/?shareId=share-one") {
		t.Fatalf("link = %q", share.Link)
	}
	if _, ok := loaded.PendingRemovals.Get("share-gone"); !ok {
		t.Fatal("pending removal lost")
	}
}

func TestOwnerStateReadsLegacyRecords(t *testing.T) {
	file := filepath.Join(t.TempDir(), "owner-shares.json")
	const legacy = `{
  "shares": [
    {
      "shareId": "legacy",
      "sessionId": "session-legacy",
      "sessionTitle": "Legacy",
      "accessMode": "approval",
      "relay": "https://relay.example/",
      "gatewayToken": "token",
      "allowedSubjectIds": [],
      "createdAt": "2026-09-01T00:00:00.000Z"
    }
  ]
}`
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := LoadOwnerState(file)
	if err != nil {
		t.Fatal(err)
	}
	share, ok := state.Shares.Get("legacy")
	if !ok {
		t.Fatal("legacy share not restored")
	}
	// The retired allowlist spelling reads back as `selected`, the record has no
	// tier and reads as `view`, and an absent instance id is minted.
	if share.AccessMode != "selected" || share.SessionMode != SessionModeView || share.AllowsFork {
		t.Fatalf("share = %+v", share)
	}
	if len(share.SessionIDs) != 1 || share.SessionIDs[0] != "session-legacy" {
		t.Fatalf("sessionIds = %v", share.SessionIDs)
	}
	if share.Relay != "https://relay.example" {
		t.Fatalf("relay = %q", share.Relay)
	}
	if state.InstanceID == "" || state.ViewerPluginAccessOf(share) != ViewerPluginAccessNone {
		t.Fatalf("state = %+v", state)
	}
}

// ViewerPluginAccessOf is the global plugin switch one restored share reads.
func (state *LoadedOwnerState) ViewerPluginAccessOf(share OwnerShare) ViewerPluginAccess {
	if share.ViewerPluginAccess == nil {
		return ViewerPluginAccessNone
	}
	return *share.ViewerPluginAccess
}

func TestOwnerStateRefusesUnreadableFiles(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnerState(broken); err == nil ||
		err.Error() != "liveshare-share-host: invalid owner state file "+broken {
		t.Fatalf("error = %v", err)
	}
	noShares := filepath.Join(dir, "no-shares.json")
	if err := os.WriteFile(noShares, []byte(`{"instanceId":"i"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnerState(noShares); err == nil {
		t.Fatal("document without shares accepted")
	}
	badMode := filepath.Join(dir, "bad-mode.json")
	document := `{"shares":[{"shareId":"s","sessionId":"x","sessionTitle":"t","accessMode":"future","relay":"https://relay.example","gatewayToken":"token","allowedSubjectIds":[]}]}`
	if err := os.WriteFile(badMode, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOwnerState(badMode); err == nil {
		t.Fatal("unknown access mode accepted")
	}
	missing := filepath.Join(dir, "absent.json")
	state, err := LoadOwnerState(missing)
	if err != nil || state.InstanceID == "" || state.Shares.Len() != 0 {
		t.Fatalf("absent state = %+v %v", state, err)
	}
}

func TestOwnerStateKeepsWriteOrder(t *testing.T) {
	file := filepath.Join(t.TempDir(), "owner-shares.json")
	shares := NewOrderedMap[OwnerShare]()
	for _, id := range []string{"third", "first", "second"} {
		share := shareFixture()
		share.ShareID = id
		shares.Set(id, share)
	}
	if err := WriteOwnerState(file, nil, "instance", shares, NewOrderedMap[PendingRelayRemoval]()); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	third, first, second := strings.Index(text, `"shareId": "third"`), strings.Index(text, `"shareId": "first"`), strings.Index(text, `"shareId": "second"`)
	if third < 0 || first < 0 || second < 0 || !(third < first && first < second) {
		t.Fatalf("share order = %d %d %d", third, first, second)
	}
	if strings.Contains(text, "relayUrl") {
		t.Fatal("an absent relay override was written")
	}
}
