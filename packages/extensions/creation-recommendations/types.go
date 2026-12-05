// Port of DSH packages/extensions/creation-recommendations/src/types.ts.
//
// Fields, recorded data and user actions of `create_personalized_page` cards.

package creationrecommendations

import (
	"encoding/json"
	"strings"
)

// CreationSlot is a page placement: `page` is a Session view tab;
// `sidebar-left` combines a global page and its left entry.
type CreationSlot = string

// Placements.
const (
	SlotSidebarRight = "sidebar-right"
	SlotPage         = "page"
	SlotSidebarLeft  = "sidebar-left"
)

// PageDetails are the card fields the skill asks the model to write.
type PageDetails struct {
	// Slot is the recommended location; the user can change it on the card.
	Slot CreationSlot `json:"slot"`
	// InitialContent is the existing content passed to the Creator, separate
	// from the short brief.
	InitialContent *string `json:"initialContent,omitempty"`
}

// PagePhase is a phase a page card records besides the shared `dismissed`.
type PagePhase = string

// Page card phases.
const (
	PhaseCreating    PagePhase = "creating"
	PhaseInstalling  PagePhase = "installing"
	PhaseCancelled   PagePhase = "cancelled"
	PhaseInstalled   PagePhase = "installed"
	PhaseKept        PagePhase = "kept"
	PhaseRemoved     PagePhase = "removed"
	PhaseFailed      PagePhase = "failed"
	PhaseInterrupted PagePhase = "interrupted"
	PhaseUnconfirmed PagePhase = "unconfirmed"
)

// PageData is the data each page decision records; profile files own the
// installed bundle.
type PageData struct {
	// Slot is the location chosen when the user created or dismissed the card.
	Slot CreationSlot `json:"slot"`
	// CustomLocation is a human-authored placement the Creator resolves
	// instead of the slot.
	CustomLocation *string `json:"customLocation,omitempty"`
	// BundleName is the Host-reserved name of the created bundle.
	BundleName *string `json:"bundleName,omitempty"`
	// Application is the outcome of the latest installation or removal.
	Application string `json:"application,omitempty"`
}

// PageVerb is a user action a page card offers besides `dismiss`.
type PageVerb = string

// Page card user actions.
const (
	VerbCreate  PageVerb = "create"
	VerbUndo    PageVerb = "undo"
	VerbCancel  PageVerb = "cancel"
	VerbRestore PageVerb = "restore"
)

// PageLocation is the location the card sends with Create and Not now.
type PageLocation struct {
	// Slot is the requested placement.
	Slot CreationSlot `json:"slot"`
	// CustomLocation is a human-written placement of at most 1,000 characters.
	CustomLocation *string `json:"customLocation,omitempty"`
}

// pageDataOf reads the recorded data of one card.
func pageDataOf(raw json.RawMessage) (PageData, bool) {
	if len(raw) == 0 {
		return PageData{}, false
	}
	var data PageData
	if err := json.Unmarshal(raw, &data); err != nil {
		return PageData{}, false
	}
	if !validSlot(data.Slot) || !validCustomLocation(data.CustomLocation) {
		return PageData{}, false
	}
	return data, true
}

// validSlot reports whether one placement is one of the three DSH slots.
func validSlot(slot CreationSlot) bool {
	switch slot {
	case SlotSidebarRight, SlotPage, SlotSidebarLeft:
		return true
	}
	return false
}

// validCustomLocation reports whether one human-authored placement is a short
// instruction.
func validCustomLocation(value *string) bool {
	if value == nil {
		return true
	}
	trimmed := trimSpace(*value)
	return len(trimmed) >= 1 && len([]rune(trimmed)) <= 1000
}

// trimSpace trims whitespace the way DSH's `String.prototype.trim` does for
// the placements a card carries.
func trimSpace(value string) string { return strings.TrimSpace(value) }
