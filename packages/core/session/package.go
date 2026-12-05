// Package session is the Go port of DSH packages/core/session
// (@deepseek-ai/dsh-session): the event-sourced Session model. A Session is an
// append-only log of SessionEvents from which the model-visible message
// history (the surface) is derived; SessionStore is the in-memory `sessions`
// service that owns live Sessions and publishes their lifecycle events.
// Persistence is a plugin concern: backends subscribe to `session/event` and
// drain on `session/flush`.
//
// Event payloads are lossless JSON values in the order-preserving model of
// packages/session/session-format (sf.Value: *sf.Object, []any, string,
// float64, bool, nil), exactly as DSH keeps them as plain JS values. Typed
// payloads for the core event types are provided (TurnStartData,
// AssistantMessageData, ...) and any Go value that marshals to JSON can be
// appended; DecodeData reads a payload back into a Go type.
package session

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
