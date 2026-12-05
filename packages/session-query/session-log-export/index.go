// Port of DSH packages/session-query/session-log-export/src/index.ts:
// Session export command and Host-owned ZIP download and Markdown copy
// routes.

package sessionlogexport

import (
	"context"
	"io"
	"net/http"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the DSH plugin name.
const Name = "session-log-download"

// Inject is DSH `['commands', 'connection']`. Injecting `commands` is not
// cosmetic: activation without it races the commands service, and a miss at
// that moment silently drops the `/export` registration (the route half still
// activates), which is exactly how the command went missing from
// `commands/list` while DSH listed it.
var Inject = []string{commands.ServiceName, connection.ServiceName}

// Config is the Session-log archive policy.
type Config struct {
	// CompressionLevel is the DEFLATE level for each ZIP entry (default 6).
	CompressionLevel float64 `json:"compressionLevel"`
}

// ConfigSchema validates Session-log archive configuration.
var ConfigSchema = schemastery.Object(
	schemastery.Field("compressionLevel", schemastery.Number().Step(1).Min(0).Max(9).Default(float64(DefaultSessionLogCompressionLevel))),
)

var requested = commands.Success("Session log download requested.")

// ExportCommand is the `/export` command definition.
func ExportCommand() commands.CommandDefinition {
	return commands.CommandDefinition{
		DefinitionID: commands.CommandDefinitionId(PackageName),
		Name:         "export",
		Description:  "Download this Session log as a ZIP archive",
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			if trimJS(invocation.RawInput) == "" {
				return requested, nil
			}
			return commands.Failure("The Web /export command does not accept a path."), nil
		},
	}
}

// Plugin is the DSH `apply` plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the Cordis inject declaration.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the `/export` command and the authenticated ZIP
// download and Markdown copy routes.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config := Config{CompressionLevel: float64(DefaultSessionLogCompressionLevel)}
	if value != nil {
		if err := schemastery.Decode(value, &config); err != nil {
			return err
		}
	}
	level := int(config.CompressionLevel)
	// The command goes through the real `commands` runtime (commands.Key), the
	// same way every other command plugin registers: a local shim interface can
	// never match the service's Register signature, and a miss here used to drop
	// `/export` from `commands/list` without any error.
	runtime, ok := ctx.Get(commands.Key)
	if !ok || runtime == nil {
		// The inject declaration above guarantees this in a real profile; a
		// fixture that mounts the plugin without the commands service still gets
		// the routes, and the miss is loud instead of silent.
		ctx.Logger().Warn("session-log-export: the commands service is unavailable; /export is not registered", nil)
	} else if _, err := runtime.Register(ctx, ExportCommand()); err != nil {
		return err
	}
	conn, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	if _, err := conn.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path:        SessionLogExportPath,
		Methods:     []string{"GET", "HEAD"},
		RequestBody: connection.BodyBuffered,
		Fetch: func(request *http.Request) (*connection.Response, error) {
			response, err := sessionLogExportResponse(ctx, request, level)
			return headless(request, response, err)
		},
	}); err != nil {
		return err
	}
	_, err = conn.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path:        SessionMarkdownExportPath,
		Methods:     []string{"GET", "HEAD"},
		RequestBody: connection.BodyBuffered,
		Fetch: func(request *http.Request) (*connection.Response, error) {
			response, err := sessionMarkdownResponse(ctx, request)
			return headless(request, response, err)
		},
	})
	return err
}

// headless drops a HEAD response's body (cancelling a streaming one).
func headless(request *http.Request, response *connection.Response, err error) (*connection.Response, error) {
	if err != nil || request.Method == http.MethodGet {
		return response, err
	}
	if closer, ok := response.Body.(io.Closer); ok {
		_ = closer.Close()
	}
	return &connection.Response{Status: response.Status, Header: response.Header}, nil
}

func textResponse(status int, text string) (*connection.Response, error) {
	return &connection.Response{
		Status: status,
		Header: http.Header{"Content-Type": {"text/plain;charset=UTF-8"}},
		Body:   strings.NewReader(text),
	}, nil
}

// requestAborted is DSH `request.signal.throwIfAborted()`.
func requestAborted(request *http.Request) error {
	if err := request.Context().Err(); err != nil {
		return context.Cause(request.Context())
	}
	return nil
}

// sessionMarkdownResponse produces one complete Session transcript as
// Markdown from one Session observation through session-query. Abort is
// observed before and after the read.
func sessionMarkdownResponse(ctx cordis.Context, request *http.Request) (*connection.Response, error) {
	query := request.URL.Query()
	sessionID := query.Get("sessionId")
	if !query.Has("sessionId") || sessionID == "" {
		return textResponse(400, "missing or invalid sessionId query parameter")
	}
	sessionQuery, ok := sessionQueryOf(ctx)
	if !ok || sessionQuery == nil {
		return textResponse(500, "session markdown export is unavailable: missing session-query service")
	}
	signal := request.Context()
	fail := func(err error) (*connection.Response, error) {
		if abort := requestAborted(request); abort != nil {
			return nil, abort
		}
		// Absence is session-query's decision: match its stable error code.
		if code, ok := harnesserror.CodeOf(err); ok && code == "SESSION_QUERY_SESSION_NOT_FOUND" {
			return textResponse(404, "session not found")
		}
		// Every other failure stays opaque: the message may carry absolute
		// host paths into the browser toast.
		return textResponse(500, "session markdown export failed to read the stored log")
	}
	if err := requestAborted(request); err != nil {
		return fail(err)
	}
	events, err := sessionQuery.ReadSessionEvents(session.SessionID(sessionID))
	if err != nil {
		return fail(err)
	}
	if err := requestAborted(request); err != nil {
		return fail(err)
	}
	sourcePath := ""
	if store, ok := ctx.Get(persistence.Key); ok && store != nil {
		metadata, err := store.Stat(signal, session.SessionID(sessionID))
		if err != nil {
			return fail(err)
		}
		if metadata != nil && metadata.Location != nil {
			sourcePath = metadata.Location.Path
		}
	}
	if err := requestAborted(request); err != nil {
		return fail(err)
	}
	return &connection.Response{
		Status: 200,
		Header: http.Header{"Content-Type": {"text/markdown; charset=utf-8"}},
		Body:   strings.NewReader(FormatSessionMarkdown(events, sourcePath)),
	}, nil
}

func sessionLogExportResponse(ctx cordis.Context, request *http.Request, compressionLevel SessionLogCompressionLevel) (*connection.Response, error) {
	query := request.URL.Query()
	sessionID := query.Get("sessionId")
	descendants := query.Get("includeDescendants")
	if sessionID == "" || (query.Has("includeDescendants") && descendants != "true" && descendants != "false") {
		return textResponse(400, "missing or invalid sessionId query parameter")
	}
	deps := SessionLogExportDepsOf(ctx)
	if deps.SessionQuery == nil || deps.SessionPersistence == nil || deps.Attachments == nil {
		return textResponse(500, "session log export is unavailable: missing session-query, session-persistence, or attachments service")
	}
	signal := request.Context()
	id := session.SessionID(sessionID)
	rootContent, found, err := func() (string, bool, error) {
		if err := FlushLiveSessionLog(signal, deps.Sessions, id); err != nil {
			return "", false, err
		}
		text, found, err := ReadSessionLogText(signal, deps.SessionPersistence, id)
		if err != nil {
			return "", false, err
		}
		return text, found, requestAborted(request)
	}()
	if err != nil {
		if abort := requestAborted(request); abort != nil {
			return nil, abort
		}
		// Root preparation failure: answer 500 without echoing the error,
		// which may carry absolute host paths into the browser error bar.
		return textResponse(500, "session log export failed to read the stored log")
	}
	if !found {
		return textResponse(404, "session not found")
	}
	header := http.Header{
		"Content-Type":        {"application/zip"},
		"Content-Disposition": {`attachment; filename="` + SessionLogZipFilename(sessionID) + `"`},
	}
	if request.Method != http.MethodGet {
		return &connection.Response{Status: 200, Header: header}, nil
	}
	return &connection.Response{
		Status: 200,
		Header: header,
		Body:   StreamSessionLogZip(signal, deps, rootContent, id, descendants == "true", compressionLevel),
	}, nil
}
