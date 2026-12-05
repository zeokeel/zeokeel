// Port of DSH packages/interaction/commands/src/types.ts.
//
// Durable command event vocabulary and the registry's event declaration.

package commands

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// EventChange is the DSH `commands/change` event: a command was registered or
// unregistered. Unfiltered; observer failures are contained and cannot veto
// the registry mutation. Mode emit, no arguments.
const EventChange = "commands/change"

// Session event types the executor appends (log-only, never model surface).
const (
	// EventCommandRun: a resolved slash command entered its handler.
	EventCommandRun = "command/run"
	// EventCommandDone: the paired command settled.
	EventCommandDone = "command/done"
)

// Result kinds.
const (
	KindSuccess = "success"
	KindError   = "error"
)

// CommandSubmitAttachment is one browser-submitted command attachment: an
// encoded image (Type "image": MediaType, Data, Name) or a staged file
// receipt (Type "file": ReceiptID).
type CommandSubmitAttachment struct {
	Type      string                    `json:"type"`
	MediaType attachment.ImageMediaType `json:"mediaType,omitempty"`
	Data      string                    `json:"data,omitempty"`
	Name      *string                   `json:"name,omitempty"`
	ReceiptID string                    `json:"receiptId,omitempty"`
}

// MarshalJSON writes the variant's own members only.
func (a CommandSubmitAttachment) MarshalJSON() ([]byte, error) {
	if a.Type == "file" {
		return json.Marshal(struct {
			Type      string `json:"type"`
			ReceiptID string `json:"receiptId"`
		}{a.Type, a.ReceiptID})
	}
	return json.Marshal(struct {
		Type      string                    `json:"type"`
		MediaType attachment.ImageMediaType `json:"mediaType"`
		Data      string                    `json:"data"`
		Name      *string                   `json:"name,omitempty"`
	}{a.Type, a.MediaType, a.Data, a.Name})
}

// UnmarshalJSON validates the wire union (DSH zod union of the image and
// file variants; extra members are tolerated as in the non-strict codec).
func (a *CommandSubmitAttachment) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var kind string
	if raw, ok := fields["type"]; !ok || json.Unmarshal(raw, &kind) != nil {
		return errors.New("command attachment: type must be \"image\" or \"file\"")
	}
	str := func(key string, out *string) error {
		raw, ok := fields[key]
		if !ok {
			return fmt.Errorf("command attachment: %s is required", key)
		}
		return json.Unmarshal(raw, out)
	}
	switch kind {
	case "image":
		var mediaType, encoded string
		if err := str("mediaType", &mediaType); err != nil {
			return err
		}
		switch attachment.ImageMediaType(mediaType) {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return fmt.Errorf("command attachment: unsupported mediaType %q", mediaType)
		}
		if err := str("data", &encoded); err != nil {
			return err
		}
		out := CommandSubmitAttachment{Type: kind, MediaType: attachment.ImageMediaType(mediaType), Data: encoded}
		if raw, ok := fields["name"]; ok {
			var name string
			if err := json.Unmarshal(raw, &name); err != nil {
				return err
			}
			out.Name = &name
		}
		*a = out
	case "file":
		var receipt string
		if err := str("receiptId", &receipt); err != nil {
			return err
		}
		*a = CommandSubmitAttachment{Type: kind, ReceiptID: receipt}
	default:
		return fmt.Errorf("command attachment: unknown type %q", kind)
	}
	return nil
}

// CommandInputDescriptor is the immutable metadata for a command's optional
// unstructured input.
type CommandInputDescriptor struct {
	// Hint is the placeholder shown before the user supplies free-form input.
	Hint string `json:"hint"`
	// Attachments says whether composer attachments may accompany an
	// invocation. False = the executor rejects an invocation carrying
	// attachments. A declaring command's handler receives the admitted
	// durable blocks and owns every further grammar decision.
	Attachments bool `json:"attachments,omitempty"`
}

// CommandResult is the expected command outcome rendered directly by the
// dispatching UI: Kind "success" (Text optional, SourceEventSeq optional) or
// "error" (Text required, non-blank).
type CommandResult struct {
	Kind string  `json:"kind"`
	Text *string `json:"text,omitempty"`
	// SourceEventSeq is an earlier authoritative domain event that owns a
	// richer presentation (success only).
	SourceEventSeq *session.SessionSeq `json:"sourceEventSeq,omitempty"`
}

// Success builds a success result with text.
func Success(text string) CommandResult { return CommandResult{Kind: KindSuccess, Text: &text} }

// SuccessSilent builds a success result without text.
func SuccessSilent() CommandResult { return CommandResult{Kind: KindSuccess} }

// Failure builds an expected error result.
func Failure(text string) CommandResult { return CommandResult{Kind: KindError, Text: &text} }

// CommandExecution is one settled command execution: the handler's
// normalized result plus the lifecycle pairing id minted for its
// `command/run`/`command/done` records.
type CommandExecution struct {
	CommandID CommandId     `json:"commandId"`
	Result    CommandResult `json:"result"`
}

// CommandDescriptor is the handler-free immutable command view returned to
// UI adapters.
type CommandDescriptor struct {
	// DefinitionID is absent ("") for definitions without identity-based client behavior.
	DefinitionID CommandDefinitionId `json:"definitionId,omitempty"`
	// Name is the lowercase command name without the leading slash.
	Name string `json:"name"`
	// Description is the human-readable summary used in discovery UI.
	Description string `json:"description"`
	// Input is the optional free-form input hint advertised to capable clients.
	Input *CommandInputDescriptor `json:"input,omitempty"`
}

// CommandSource is the producer record for one invocation (the
// `command/run` source slot); the sole variant is `{kind:'user'}`.
type CommandSource struct {
	Kind string `json:"kind"`
}

// CommandRunData is the `command/run` payload, in DSH field order. Args is
// absent when the definition sets RecordInput false.
type CommandRunData struct {
	CommandID CommandId     `json:"commandId"`
	Name      string        `json:"name"`
	Args      *string       `json:"args,omitempty"`
	Source    CommandSource `json:"source"`
}

// CommandDoneData is the `command/done` payload, in DSH field order.
type CommandDoneData struct {
	CommandID      CommandId           `json:"commandId"`
	Kind           string              `json:"kind"`
	Text           *string             `json:"text,omitempty"`
	SourceEventSeq *session.SessionSeq `json:"sourceEventSeq,omitempty"`
}
