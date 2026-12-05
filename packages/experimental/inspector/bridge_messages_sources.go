// Port of DSH packages/experimental/inspector/src/shared/bridge/messages/sources/
// {commands,codec,frames}.ts.
//
// Operations and values exchanged with a Client realm's read-only source
// catalog, plus their versioned envelopes.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ClientSourceErrorCodes are the stable Client source catalog failure codes.
var ClientSourceErrorCodes = map[string]struct{}{
	"invalid-request": {}, "script-not-found": {}, "load-failed": {},
	"result-too-large": {}, "internal-error": {},
}

// ClientSourceError is a deliberate source catalog failure.
type ClientSourceError struct {
	// Code is one of the ClientSourceErrorCodes.
	Code string
	// Message is the human-readable reason.
	Message string
}

// Error renders the message like the DSH Error subclass.
func (e *ClientSourceError) Error() string { return e.Message }

// ClientSourceCommand is one validated read-only catalog operation.
type ClientSourceCommand struct {
	// Op is "list-scripts" or "get-content-chunk".
	Op string
	// ScriptKey is the requested script.
	ScriptKey string
	// Content is "source" or "source-map".
	Content string
	// Offset is the requested chunk offset in bytes.
	Offset int64
	// MaxBytes bounds the chunk.
	MaxBytes int64
}

// Object renders the command in DSH field order.
func (c ClientSourceCommand) Object() *sessionformat.Object {
	if c.Op == "list-scripts" {
		return sessionformat.NewObject("op", "list-scripts")
	}
	return sessionformat.NewObject(
		"op", "get-content-chunk",
		"scriptKey", c.ScriptKey,
		"content", c.Content,
		"offset", float64(c.Offset),
		"maxBytes", float64(c.MaxBytes),
	)
}

// ClientSourceResult is one validated successful catalog result.
type ClientSourceResult struct {
	// Op mirrors the command discriminant.
	Op string
	// Scripts is set for list-scripts.
	Scripts []RuntimeScript
	// ScriptKey is the requested script.
	ScriptKey string
	// Content is "source" or "source-map".
	Content string
	// Available reports whether the content exists.
	Available bool
	// Offset is the chunk offset.
	Offset int64
	// NextOffset is the next chunk offset.
	NextOffset int64
	// Data is canonical base64 chunk data.
	Data string
	// EOF reports the final chunk.
	EOF bool
}

// ClientSourceOutcome is the ok/error discriminant of one response.
type ClientSourceOutcome struct {
	// OK reports success.
	OK bool
	// Result is set when OK.
	Result *ClientSourceResult
	// Error is set when not OK.
	Error *ClientSourceError
}

// ClientSourceRequestFrame is one Worker request for a catalog operation.
type ClientSourceRequestFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools source session.
	SessionID string
	// RequestID correlates the response.
	RequestID string
	// Command is the validated operation.
	Command ClientSourceCommand
}

// Object renders the request in DSH field order.
func (f ClientSourceRequestFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-sources/request",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
		"requestId", f.RequestID,
		"command", f.Command.Object(),
	)
}

// ClientSourceResponseFrame is one Client response to a catalog request.
type ClientSourceResponseFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools source session.
	SessionID string
	// RequestID correlates the request.
	RequestID string
	// Outcome is the ok/error discriminant.
	Outcome ClientSourceOutcome
	// Raw is the original decoded frame, used for byte accounting.
	Raw sessionformat.Value
}

// Object returns the original decoded frame.
func (f ClientSourceResponseFrame) Object() sessionformat.Value { return f.Raw }

// ClientSourceSessionClosedFrame cleans up one closed DevTools source session.
type ClientSourceSessionClosedFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the closed DevTools source session.
	SessionID string
}

// Object renders the cleanup frame in DSH field order.
func (f ClientSourceSessionClosedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-sources/session-closed",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
	)
}

// ParseClientSourceCommand parses one Worker-to-Client source command.
func ParseClientSourceCommand(value sessionformat.Value) (ClientSourceCommand, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientSourceCommand{}, protocolError("inspector protocol: Client source command must have an op")
	}
	op, _ := record.Get("op")
	opText, opOK := op.(string)
	if !opOK {
		return ClientSourceCommand{}, protocolError("inspector protocol: Client source command must have an op")
	}
	if opText == "list-scripts" {
		if err := ExactKeys(record, []string{"op"}, "Client source list command"); err != nil {
			return ClientSourceCommand{}, err
		}
		return ClientSourceCommand{Op: opText}, nil
	}
	if opText != "get-content-chunk" {
		return ClientSourceCommand{}, protocolError(
			fmt.Sprintf("inspector protocol: unknown Client source command %s", quoteJSONString(opText)))
	}
	if err := ExactKeys(record, []string{"op", "scriptKey", "content", "offset", "maxBytes"},
		"Client source chunk command"); err != nil {
		return ClientSourceCommand{}, err
	}
	scriptKey, err := WireID[struct{ ScriptKey string }](record.At("scriptKey"), "scriptKey")
	if err != nil {
		return ClientSourceCommand{}, err
	}
	content, err := parseClientSourceContentKind(record.At("content"))
	if err != nil {
		return ClientSourceCommand{}, err
	}
	offset, err := naturalProtocol(record.At("offset"), "offset", true)
	if err != nil {
		return ClientSourceCommand{}, err
	}
	maxBytes, err := naturalProtocol(record.At("maxBytes"), "maxBytes", false)
	if err != nil {
		return ClientSourceCommand{}, err
	}
	return ClientSourceCommand{
		Op: opText, ScriptKey: scriptKey, Content: content, Offset: offset, MaxBytes: maxBytes,
	}, nil
}

// ParseClientSourceResult parses one successful Client source catalog result.
func ParseClientSourceResult(value sessionformat.Value) (ClientSourceResult, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientSourceResult{}, protocolError("inspector protocol: Client source result must have an op")
	}
	op, _ := record.Get("op")
	opText, opOK := op.(string)
	if !opOK {
		return ClientSourceResult{}, protocolError("inspector protocol: Client source result must have an op")
	}
	if opText == "list-scripts" {
		if err := ExactKeys(record, []string{"op", "scripts"}, "Client source list result"); err != nil {
			return ClientSourceResult{}, err
		}
		scripts, ok := record.At("scripts").([]any)
		if !ok {
			return ClientSourceResult{}, protocolError("inspector protocol: Client source scripts must be an array")
		}
		result := ClientSourceResult{Op: opText, Scripts: make([]RuntimeScript, len(scripts))}
		for index, script := range scripts {
			parsed, err := parseClientScriptDescriptor(script)
			if err != nil {
				return ClientSourceResult{}, err
			}
			result.Scripts[index] = parsed
		}
		return result, nil
	}
	if opText != "get-content-chunk" {
		return ClientSourceResult{}, protocolError(
			fmt.Sprintf("inspector protocol: unknown Client source result %s", quoteJSONString(opText)))
	}
	available, hasAvailable := record.Get("available")
	if hasAvailable && available == false {
		if err := ExactKeys(record, []string{"op", "scriptKey", "content", "available"},
			"unavailable Client source chunk"); err != nil {
			return ClientSourceResult{}, err
		}
		scriptKey, err := WireID[struct{ ScriptKey string }](record.At("scriptKey"), "scriptKey")
		if err != nil {
			return ClientSourceResult{}, err
		}
		content, err := parseClientSourceContentKind(record.At("content"))
		if err != nil {
			return ClientSourceResult{}, err
		}
		return ClientSourceResult{Op: opText, ScriptKey: scriptKey, Content: content, Available: false}, nil
	}
	if err := ExactKeys(record,
		[]string{"op", "scriptKey", "content", "available", "offset", "nextOffset", "data", "eof"},
		"Client source chunk result"); err != nil {
		return ClientSourceResult{}, err
	}
	data, _ := record.Get("data")
	dataText, dataOK := data.(string)
	eof, _ := record.Get("eof")
	eofValue, eofOK := eof.(bool)
	if available != true || !dataOK || !eofOK {
		return ClientSourceResult{}, protocolError("inspector protocol: invalid Client source chunk result")
	}
	scriptKey, err := WireID[struct{ ScriptKey string }](record.At("scriptKey"), "scriptKey")
	if err != nil {
		return ClientSourceResult{}, err
	}
	content, err := parseClientSourceContentKind(record.At("content"))
	if err != nil {
		return ClientSourceResult{}, err
	}
	offset, err := naturalProtocol(record.At("offset"), "offset", true)
	if err != nil {
		return ClientSourceResult{}, err
	}
	nextOffset, err := naturalProtocol(record.At("nextOffset"), "nextOffset", true)
	if err != nil {
		return ClientSourceResult{}, err
	}
	if nextOffset < offset || !isCanonicalBase64Text(dataText) {
		return ClientSourceResult{}, protocolError("inspector protocol: invalid Client source chunk data")
	}
	return ClientSourceResult{
		Op: opText, ScriptKey: scriptKey, Content: content, Available: true,
		Offset: offset, NextOffset: nextOffset, Data: dataText, EOF: eofValue,
	}, nil
}

func parseClientScriptDescriptor(value sessionformat.Value) (RuntimeScript, error) {
	record, err := ExactObject(value, []string{
		"scriptKey", "url", "hash", "buildId", "sourceMapUrl", "startLine", "startColumn", "endLine", "endColumn",
		"isModule", "length",
	}, "Client script descriptor")
	if err != nil {
		return RuntimeScript{}, err
	}
	url, _ := record.Get("url")
	urlText, urlOK := url.(string)
	hash, _ := record.Get("hash")
	hashText, hashOK := hash.(string)
	if !urlOK || UTF16Length(urlText) > 8_192 || !hashOK {
		return RuntimeScript{}, protocolError("inspector protocol: invalid Client script identity")
	}
	scriptKey, err := WireID[struct{ ScriptKey string }](record.At("scriptKey"), "scriptKey")
	if err != nil {
		return RuntimeScript{}, err
	}
	script := RuntimeScript{ScriptKey: scriptKey, URL: urlText, Hash: hashText}
	if script.BuildID, err = optionalStringPtr(record, "buildId"); err != nil {
		return RuntimeScript{}, err
	}
	if script.SourceMapURL, err = optionalStringPtr(record, "sourceMapUrl"); err != nil {
		return RuntimeScript{}, err
	}
	if script.StartLine, err = naturalProtocol(record.At("startLine"), "startLine", true); err != nil {
		return RuntimeScript{}, err
	}
	if script.StartColumn, err = naturalProtocol(record.At("startColumn"), "startColumn", true); err != nil {
		return RuntimeScript{}, err
	}
	if script.EndLine, err = naturalProtocol(record.At("endLine"), "endLine", true); err != nil {
		return RuntimeScript{}, err
	}
	if script.EndColumn, err = naturalProtocol(record.At("endColumn"), "endColumn", true); err != nil {
		return RuntimeScript{}, err
	}
	if script.IsModule, err = optionalBool(record, "isModule"); err != nil {
		return RuntimeScript{}, err
	}
	if length, has := record.Get("length"); has {
		parsed, err := naturalProtocol(length, "length", true)
		if err != nil {
			return RuntimeScript{}, err
		}
		script.Length = &parsed
	}
	return script, nil
}

// ParseClientSourceResponseFrame parses one Client-to-Worker catalog response.
func ParseClientSourceResponseFrame(value sessionformat.Value) (ClientSourceResponseFrame, error) {
	record, err := ExactObject(value,
		[]string{"v", "t", "sourceId", "generation", "sessionId", "requestId", "outcome"},
		"Client source response")
	if err != nil {
		return ClientSourceResponseFrame{}, err
	}
	if version, _ := record.Get("v"); version != float64(InspectorProtocolVersion) {
		return ClientSourceResponseFrame{}, protocolError("inspector protocol: invalid Client source response envelope")
	}
	if discriminant, _ := record.Get("t"); discriminant != "client-sources/response" {
		return ClientSourceResponseFrame{}, protocolError("inspector protocol: invalid Client source response envelope")
	}
	frame := ClientSourceResponseFrame{}
	if frame.SourceID, err = wireIDString(record.At("sourceId"), "sourceId"); err != nil {
		return ClientSourceResponseFrame{}, err
	}
	if frame.Generation, err = wireIDString(record.At("generation"), "generation"); err != nil {
		return ClientSourceResponseFrame{}, err
	}
	if frame.SessionID, err = wireIDString(record.At("sessionId"), "sessionId"); err != nil {
		return ClientSourceResponseFrame{}, err
	}
	if frame.RequestID, err = wireIDString(record.At("requestId"), "requestId"); err != nil {
		return ClientSourceResponseFrame{}, err
	}
	frame.Outcome, err = parseClientSourceOutcome(record.At("outcome"))
	if err != nil {
		return ClientSourceResponseFrame{}, err
	}
	frame.Raw = value
	return frame, nil
}

func parseClientSourceOutcome(value sessionformat.Value) (ClientSourceOutcome, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientSourceOutcome{}, protocolError("inspector protocol: invalid Client source outcome")
	}
	okValue, _ := record.Get("ok")
	success, isBoolean := okValue.(bool)
	if !isBoolean {
		return ClientSourceOutcome{}, protocolError("inspector protocol: invalid Client source outcome")
	}
	if success {
		if err := ExactKeys(record, []string{"ok", "result"}, "successful Client source outcome"); err != nil {
			return ClientSourceOutcome{}, err
		}
		result, err := ParseClientSourceResult(record.At("result"))
		if err != nil {
			return ClientSourceOutcome{}, err
		}
		return ClientSourceOutcome{OK: true, Result: &result}, nil
	}
	if err := ExactKeys(record, []string{"ok", "error"}, "failed Client source outcome"); err != nil {
		return ClientSourceOutcome{}, err
	}
	errorRecord, err := ExactObject(record.At("error"), []string{"code", "message"}, "Client source error")
	if err != nil {
		return ClientSourceOutcome{}, err
	}
	code, _ := errorRecord.Get("code")
	codeText, codeOK := code.(string)
	message, _ := errorRecord.Get("message")
	messageText, messageOK := message.(string)
	if _, known := ClientSourceErrorCodes[codeText]; !known || !codeOK || !messageOK {
		return ClientSourceOutcome{}, protocolError("inspector protocol: invalid Client source error")
	}
	return ClientSourceOutcome{OK: false, Error: &ClientSourceError{Code: codeText, Message: messageText}}, nil
}

func parseClientSourceContentKind(value sessionformat.Value) (string, error) {
	text, ok := value.(string)
	if !ok || (text != "source" && text != "source-map") {
		return "", protocolError("inspector protocol: invalid Client source content kind")
	}
	return text, nil
}

// isCanonicalBase64Text reports whether text is canonical base64 (the Client
// chunk decoder's `BASE64` test).
func isCanonicalBase64Text(value string) bool {
	if len(value)%4 != 0 {
		return false
	}
	padding := 0
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character == '=' {
			if index < len(value)-2 {
				return false
			}
			padding++
			continue
		}
		if padding > 0 {
			return false
		}
		isLetter := (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z')
		isDigit := character >= '0' && character <= '9'
		if !isLetter && !isDigit && character != '+' && character != '/' {
			return false
		}
	}
	return padding <= 2
}
