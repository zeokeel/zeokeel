// Port of DSH packages/llm/llm-deepseek/src/adapter.ts.
//
// Direct Messages transport with one cancellable lifecycle per model request.

package llmdeepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const messagesIdle = "MESSAGES_IDLE"

// DeepSeekAdapter is the DeepSeek provider using Messages content and native
// thinking replay.
type DeepSeekAdapter[C Connection] struct {
	dependencies DeepSeekAdapterOptions[C]
	files        *DeepSeekFileStore
	client       HTTPDoer
}

// NewDeepSeekAdapter builds an adapter around the plugin-owned hooks.
func NewDeepSeekAdapter[C Connection](dependencies DeepSeekAdapterOptions[C]) *DeepSeekAdapter[C] {
	adapter := &DeepSeekAdapter[C]{dependencies: dependencies, client: httpClient(dependencies.HTTPClient)}
	if dependencies.ResolveFiles != nil {
		adapter.files = dependencies.ResolveFiles()
	}
	if adapter.files == nil {
		adapter.files = NewDeepSeekFileStore(FileStoreOptions{HTTPClient: dependencies.HTTPClient})
	}
	return adapter
}

var (
	_ llm.LlmAdapter           = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.ProviderInfoAdapter  = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.RetryPolicyAdapter   = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.ModelCatalogAdapter  = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.ModelResolverAdapter = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.ImagePricingAdapter  = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.ImageTargetAdapter   = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
	_ llm.CallPreparerAdapter  = (*DeepSeekAdapter[*DeepSeekConnectionOptions])(nil)
)

func (a *DeepSeekAdapter[C]) imageAccess(ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
	if a.dependencies.ResolveAttachments == nil || a.dependencies.ResolveImageAccess == nil {
		return nil
	}
	attachments := a.dependencies.ResolveAttachments()
	if attachments == nil {
		return nil
	}
	return a.dependencies.ResolveImageAccess(attachments, ref)
}

// ProviderInfo implements llm.ProviderInfoAdapter.
func (a *DeepSeekAdapter[C]) ProviderInfo(provider string) llm.LlmProviderInfo {
	name := a.dependencies.ProviderName
	if name == "" {
		name = "DeepSeek"
	}
	return llm.LlmProviderInfo{ID: provider, Name: name}
}

// ProviderRetryPolicy implements llm.RetryPolicyAdapter. A configuration the
// resolver rejects yields nil (normal defaults); the provider plugin reports
// it.
func (a *DeepSeekAdapter[C]) ProviderRetryPolicy(string) *llm.ResolvedRetryPolicy {
	connection, err := a.dependencies.Options()
	if err != nil {
		return nil
	}
	policy := connection.DeepSeek().RetryPolicy.Clone()
	return &policy
}

// ListModels implements llm.ModelCatalogAdapter.
func (a *DeepSeekAdapter[C]) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	if a.dependencies.DiscoverModels == nil {
		return []llm.LlmModelInfo{}, nil
	}
	return a.dependencies.DiscoverModels(provider)
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *DeepSeekAdapter[C]) ResolveModel(signal context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	connection, err := a.connection(signal)
	if err != nil {
		return llm.LlmResolvedModelInfo{}, err
	}
	return ModelInfo(connection.DeepSeek(), provider, model), nil
}

// ImageRequestPricing implements llm.ImagePricingAdapter.
func (a *DeepSeekAdapter[C]) ImageRequestPricing(_ string, model string) llm.LlmImageRequestPricing {
	connection, err := a.dependencies.Options()
	if err != nil {
		return nil
	}
	return DeepSeekImageRequestPricing(connection.DeepSeek(), model, a.imageAccess)
}

// ImageRequestTarget implements llm.ImageTargetAdapter: DSH's
// imageRequestTarget, failing with UNKNOWN_MODEL for a model without a
// declared image projection.
func (a *DeepSeekAdapter[C]) ImageRequestTarget(_ string, model string, image llm.ImageAttachmentRef) (llm.ImageRequestTarget, error) {
	connection, err := a.dependencies.Options()
	if err != nil {
		return llm.ImageRequestTarget{}, err
	}
	entry := connection.DeepSeek().model(model)
	if entry == nil {
		return llm.ImageRequestTarget{}, llm.NewLlmError(fmt.Sprintf("DeepSeek model %q has no declared image projection", model), "UNKNOWN_MODEL", nil)
	}
	return ResolveRequestImageTarget(*entry, image.Width, image.Height), nil
}

// PrepareCall implements llm.CallPreparerAdapter.
func (a *DeepSeekAdapter[C]) PrepareCall(signal context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	connection, err := a.connection(signal)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	if a.dependencies.Admit != nil {
		if err := a.dependencies.Admit(connection, model); err != nil {
			return llm.PreparedAdapterCall{}, err
		}
	}
	return llm.PreparedAdapterCall{
		Model:  ModelInfo(connection.DeepSeek(), provider, model),
		Stream: func(options *llm.GenerateOptions) llm.ChunkStream { return a.generate(options, connection) },
	}, nil
}

// Stream implements llm.LlmAdapter.
func (a *DeepSeekAdapter[C]) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	connection, err := a.dependencies.Options()
	if err != nil {
		return llm.FailedStream(err)
	}
	if a.dependencies.Admit != nil {
		if err := a.dependencies.Admit(connection, options.Model); err != nil {
			return llm.FailedStream(err)
		}
	}
	return a.generate(options, connection)
}

func (a *DeepSeekAdapter[C]) connection(signal context.Context) (C, error) {
	if a.dependencies.Connect != nil {
		return a.dependencies.Connect(signal)
	}
	return a.dependencies.Options()
}

func (a *DeepSeekAdapter[C]) missingCredential(connection C, provider string) error {
	if a.dependencies.MissingCredential != nil {
		if err := a.dependencies.MissingCredential(connection, provider); err != nil {
			return err
		}
	}
	return llm.NewLlmError(fmt.Sprintf("llm-deepseek: no credential for provider route %q", provider), "MISSING_CREDENTIAL", nil)
}

type streamItem struct {
	chunk llm.StreamChunk
	err   error
	ok    bool
}

// generate owns one request lifecycle: the idle watchdog around every
// outstanding read and the classification of the terminal failure.
func (a *DeepSeekAdapter[C]) generate(options *llm.GenerateOptions, connection C) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		upstream := options.Signal
		if upstream == nil {
			upstream = context.Background()
		}
		consumer, cancelConsumer := context.WithCancel(upstream)
		defer cancelConsumer()
		watchdog, err := timeout.NewIdleWatchdog(consumer, connection.DeepSeek().StreamIdleTimeoutMs, messagesIdle)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		defer watchdog.Dispose()
		items := make(chan streamItem)
		stop := make(chan struct{})
		// The cancellation above owns the socket teardown; the producer exits once
		// it observes it, so an abandoned demand never re-hangs the outcome.
		defer close(stop)
		go func() {
			defer close(items)
			for chunk, err := range a.request(options, connection, watchdog.Signal, watchdog.Pulse) {
				select {
				case items <- streamItem{chunk: chunk, err: err, ok: true}:
				case <-stop:
					return
				}
				if err != nil {
					return
				}
			}
		}()
		classify := func(cause error) error {
			if timeout.TimeoutOf(watchdog.Signal, messagesIdle) != nil {
				return llm.NewLlmError("DeepSeek Messages stream idle timeout", "TIMEOUT", &llm.LlmErrorOptions{Cause: cause})
			}
			if options.Signal != nil && options.Signal.Err() != nil {
				return llm.NewLlmError("DeepSeek Messages request aborted", "ABORTED", &llm.LlmErrorOptions{Cause: cause})
			}
			if _, ok := cause.(llm.LlmFailureCarrier); ok {
				return cause
			}
			return llm.NewLlmError("DeepSeek Messages transport failed", "TRANSPORT", &llm.LlmErrorOptions{Cause: cause})
		}
		for {
			item, err := watchdog.Next(func() (streamItem, error) {
				select {
				case item, ok := <-items:
					if !ok {
						return streamItem{}, nil
					}
					return item, nil
				case <-stop:
					return streamItem{}, nil
				}
			})
			if err == nil && item.err != nil {
				err = item.err
			}
			if err != nil {
				yield(llm.StreamChunk{}, classify(err))
				return
			}
			if !item.ok {
				return
			}
			if !yield(item.chunk, nil) {
				return
			}
		}
	}
}

// mergeSignals is AbortSignal.any([signal, revoked]).
func mergeSignals(signal, revoked context.Context) (context.Context, func()) {
	if revoked == nil {
		return signal, func() {}
	}
	merged, cancel := context.WithCancelCause(signal)
	stop := context.AfterFunc(revoked, func() { cancel(context.Cause(revoked)) })
	return merged, func() { stop(); cancel(nil) }
}

func (a *DeepSeekAdapter[C]) request(options *llm.GenerateOptions, connection C, signal context.Context, activity func()) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		fail := func(err error) { yield(llm.StreamChunk{}, err) }
		if signal.Err() != nil {
			fail(context.Cause(signal))
			return
		}
		facts := connection.DeepSeek()
		var attachments attachment.AttachmentStore
		if a.dependencies.ResolveAttachments != nil {
			attachments = a.dependencies.ResolveAttachments()
		}
		messages, images, err := prepareImages(signal, options.Messages, facts, options.Model, attachments, a.imageAccess)
		if err != nil {
			fail(err)
			return
		}
		auth, err := a.dependencies.ResolveAuth(signal, connection, facts.BaseURL)
		if err != nil {
			fail(err)
			return
		}
		if auth == nil {
			fail(a.missingCredential(connection, options.Provider))
			return
		}
		// The request ends with its credential: a withdrawal closes the upstream response as the caller's cancellation does.
		live, release := mergeSignals(signal, auth.Revoked)
		defer release()
		mapped := func(chunk llm.StreamChunk, err error) bool {
			if err == nil {
				return yield(chunk, nil)
			}
			if auth.OnRequestError != nil {
				if replaced, callbackErr := auth.OnRequestError(err); callbackErr == nil && replaced != nil {
					err = replaced
				}
			}
			yield(llm.StreamChunk{}, err)
			return false
		}
		a.attempts(options, facts, messages, images, auth, live, activity, mapped)
	}
}

// attempts runs the Files-reference request and its bounded fallbacks; every
// outcome reaches out (an error ends the stream).
func (a *DeepSeekAdapter[C]) attempts(
	options *llm.GenerateOptions, facts *DeepSeekConnectionOptions, messages []llm.Message, images *requestImages,
	auth *DeepSeekRequestAuth, live context.Context, activity func(), out func(llm.StreamChunk, error) bool,
) {
	fail := func(err error) { out(llm.StreamChunk{}, err) }
	files := NewRequestFiles(a.files, DeepSeekFileConnection{BaseURL: facts.BaseURL, Headers: auth.Headers}, facts.FilePolicy, live, activity)
	inline := false
	for {
		if live.Err() != nil {
			fail(context.Cause(live))
			return
		}
		files.BeginAttempt()
		var fileIDs map[llm.AttachmentID]DeepSeekFileID
		if !inline {
			ids, err := prepareFileIDs(messages, images, files)
			if err != nil {
				var resolution *FileResolutionFailure
				if errors.As(err, &resolution) && live.Err() == nil {
					inline = true
					continue
				}
				fail(err)
				return
			}
			fileIDs = ids
		}
		history := messages
		if inline {
			var err error
			if history, err = inlineImages(messages, images, facts); err != nil {
				fail(err)
				return
			}
		}
		body, err := Serialize(options, facts, history, images.versions, a.imageAccess, func(reason string) {
			if a.dependencies.OnReplayDegrade != nil {
				a.dependencies.OnReplayDegrade(ReplayDegrade{Provider: options.Provider, Model: options.Model, Reason: reason})
			}
		}, fileIDs)
		if err != nil {
			fail(err)
			return
		}
		identity := ext.DeepSeekLlmApiExtensionRequest{
			DeepSeekLlmApiHeaderRequest: ext.DeepSeekLlmApiHeaderRequest{SessionID: options.SessionID, Purpose: options.Purpose},
			Signal:                      live,
		}
		prepared, err := prepareRequestExtensions(body, identity, a.dependencies.PrepareExtensions, func(fields []string, err error) {
			if a.dependencies.OnExtensionsOmitted != nil {
				a.dependencies.OnExtensionsOmitted(ExtensionsOmitted{Provider: options.Provider, Model: options.Model, Fields: fields, Error: err})
			}
		}, func(err error) {
			if a.dependencies.OnExtensionsUnaccepted != nil {
				a.dependencies.OnExtensionsUnaccepted(ExtensionsUnaccepted{Provider: options.Provider, Model: options.Model, Error: err})
			}
		})
		if err != nil {
			fail(err)
			return
		}
		if live.Err() != nil {
			fail(context.Cause(live))
			return
		}
		betas := []string{}
		if len(fileIDs) > 0 {
			betas = append(betas, MessagesFilesBeta)
		}
		if body.usesToolChanges() {
			betas = append(betas, MessagesToolChangesBeta)
		}
		request, err := http.NewRequestWithContext(live, http.MethodPost, MessagesAPIRoot(facts.BaseURL)+"/messages", bytes.NewReader(prepared.payload))
		if err != nil {
			fail(err)
			return
		}
		attribution, err := llm.AttributionHeaders(nil)
		if err != nil {
			fail(err)
			return
		}
		for name, value := range attribution {
			request.Header.Set(name, value)
		}
		request.Header.Set("content-type", "application/json")
		request.Header.Set("accept", "text/event-stream")
		request.Header.Set("anthropic-version", "2023-06-01")
		if len(betas) > 0 {
			request.Header.Set("anthropic-beta", strings.Join(betas, ","))
		}
		userID := ""
		if a.dependencies.ResolveUserID != nil {
			userID = a.dependencies.ResolveUserID()
		}
		request.Header.Set("x-deepseek-harness-user-id", userID)
		if options.SessionID != "" {
			request.Header.Set("x-deepseek-harness-session-id", options.SessionID)
		}
		if a.dependencies.ResolveHeaders != nil {
			for name, value := range a.dependencies.ResolveHeaders(identity.DeepSeekLlmApiHeaderRequest) {
				request.Header.Set(name, value)
			}
		}
		for name, value := range auth.Headers {
			request.Header.Set(name, value)
		}
		if options.Purpose == "compaction" {
			request.Header.Set("x-deepseek-harness-compact", "1")
		}
		response, err := a.client.Do(request)
		if err != nil {
			if live.Err() != nil {
				err = context.Cause(live)
			}
			fail(err)
			return
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			text, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			if readErr != nil {
				fail(readErr)
				return
			}
			var raw any
			if err := json.Unmarshal(text, &raw); err != nil {
				// HTTP status is authoritative when a gateway does not return JSON.
				raw = nil
			}
			detail := ProviderErrorDetail(raw)
			retry, err := files.retry(detail)
			if err != nil {
				fail(err)
				return
			}
			if retry {
				continue
			}
			failure := ProviderError(raw, ptr(response.StatusCode), response.Header)
			observed := failure.Failure
			observed.Message = files.errorMessage(response.StatusCode, failure.Failure.Message, detail)
			fail(llm.LlmErrorFromFailure(observed, errors.New(string(text))))
			return
		}
		prepared.accept()
		if response.Body == nil || response.Body == http.NoBody {
			// fetch `response.body === null` (the Go client reports a
			// zero-length body as http.NoBody).
			fail(llm.NewLlmError("DeepSeek Messages returned no response body", "EMPTY_RESPONSE", nil))
			return
		}
		defer response.Body.Close()
		for chunk, err := range translate(parseSSE(response.Body, activity), options.Model) {
			if err != nil && live.Err() != nil && !isLlmError(err) {
				err = context.Cause(live)
			}
			if !out(chunk, err) || err != nil {
				return
			}
		}
		return
	}
}

func isLlmError(err error) bool {
	_, ok := err.(llm.LlmFailureCarrier)
	return ok
}
