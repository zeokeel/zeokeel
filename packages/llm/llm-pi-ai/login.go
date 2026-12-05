// Port of DSH packages/llm/llm-pi-ai/src/login.ts: one authorization flow per
// installed catalog provider, offering the methods pi-ai can actually run
// (subscription OAuth first, then the interactive api-key method), and
// translating between the harness's notice/prompt vocabulary and pi-ai's
// AuthEvent/AuthPrompt.

package llmpiai

import (
	"context"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// unservedOAuth is UNSERVED_OAUTH: pi-ai's Sign in with ChatGPT identifies the
// installation with a stable UUID the app supplies through LoginOptions, and
// the harness keeps no installation id meant for a third party, so the route
// signs in with an API key.
var unservedOAuth = map[string]bool{"openai": true}

// loginMethods is login.ts loginMethods: most preferred first.
func loginMethods(provider *catalogProviderData) []authorization.AuthorizationMethod {
	var methods []authorization.AuthorizationMethod
	if provider == nil {
		return methods
	}
	oauth := provider.auth().OAuth
	if oauth != nil && !unservedOAuth[provider.ID] {
		label := oauth.LoginLabel
		if label == "" {
			label = oauth.Name
		}
		methods = append(methods, authorization.AuthorizationMethod{ID: "oauth", Label: label})
	}
	if provider.Auth.APIKey != nil && provider.Auth.APIKey.Login {
		methods = append(methods, authorization.AuthorizationMethod{ID: "api-key", Label: provider.Auth.APIKey.Name})
	}
	return methods
}

// apiKeyLogin is pi-ai auth/helpers.js envApiKeyAuth login: prompt for the key
// and store it as an api_key credential.
func apiKeyLogin(provider *catalogProviderData, session authorization.AuthorizationSession) error {
	value, err := session.Prompt(authorization.AuthorizationPrompt{
		Signal: session.Signal(), Kind: authorization.PromptSecret, Message: "Enter " + provider.Auth.APIKey.Name,
	})
	if err != nil {
		return err
	}
	return session.Commit(credentials.CredentialRecord{Kind: "api-key", Key: strings.TrimSpace(value)})
}

// oauthLogin runs one provider's subscription sign-in through pi-ai's flow and
// commits the grant the flow produced.
func oauthLogin(provider *catalogProviderData, session authorization.AuthorizationSession) error {
	oauth := provider.auth().OAuth
	if oauth == nil {
		return fmt.Errorf("llm-pi-ai: provider %q offers no OAuth login", provider.ID)
	}
	interaction := &loginInteraction{session: session}
	grant, err := oauth.Login(interaction)
	if err != nil {
		return err
	}
	if grant == nil {
		return fmt.Errorf("llm-pi-ai: the %s sign-in produced no credential", provider.Name)
	}
	return session.Commit(credentials.CredentialRecord{Kind: "grant", Payload: grantPayload(grant)})
}

// loginInteraction is login.ts relay/restate over one attempt.
type loginInteraction struct {
	session authorization.AuthorizationSession
}

func (l *loginInteraction) Signal() context.Context { return l.session.Signal() }

func (l *loginInteraction) Notify(event piAuthEvent) {
	switch event.Type {
	case "info":
		notice := authorization.AuthorizationNotice{Message: event.Message}
		if len(event.Links) > 0 {
			notice.URL = event.Links[0].URL
		}
		l.session.Notify(notice)
	case "auth_url":
		instructions := event.Instructions
		if instructions == "" {
			instructions = "Open this page to continue signing in."
		}
		l.session.Notify(authorization.AuthorizationNotice{Message: instructions, URL: event.URL})
	case "device_code":
		l.session.Notify(authorization.AuthorizationNotice{
			Message: "Enter this code on the verification page to finish signing in.",
			URL:     event.VerificationURI,
			Code:    event.UserCode,
		})
	case "progress":
		l.session.Notify(authorization.AuthorizationNotice{Message: event.Message})
	default:
		l.session.Notify(authorization.AuthorizationNotice{Message: "Signing in…"})
	}
}

func (l *loginInteraction) Prompt(prompt piAuthPrompt) (string, error) {
	switch prompt.Kind {
	case "select":
		options := make([]authorization.AuthorizationPromptOption, len(prompt.Options))
		for i, option := range prompt.Options {
			options[i] = authorization.AuthorizationPromptOption{ID: option.ID, Label: option.Label, Description: option.Description}
		}
		return l.session.Prompt(authorization.AuthorizationPrompt{
			Signal: prompt.Signal, Kind: authorization.PromptSelect, Message: prompt.Message, Options: options,
		})
	case "secret":
		return l.session.Prompt(authorization.AuthorizationPrompt{
			Signal: prompt.Signal, Kind: authorization.PromptSecret, Message: prompt.Message, Placeholder: prompt.Placeholder,
		})
	default:
		// `manual_code` becomes a plain text question: a code copied from a
		// browser is still a value the human types.
		return l.session.Prompt(authorization.AuthorizationPrompt{
			Signal: prompt.Signal, Kind: authorization.PromptText, Message: prompt.Message, Placeholder: prompt.Placeholder,
		})
	}
}

// registerPiAiFlows is login.ts registerPiAiFlows.
func registerPiAiFlows(ctx cordis.Context, service *authorization.AuthorizationService) {
	for _, providerID := range catalogProviderIDs() {
		provider := catalogProvider(providerID)
		methods := loginMethods(provider)
		if provider == nil || len(methods) == 0 {
			continue
		}
		if !credentials.IsCredentialKeySegment(providerID) {
			ctx.Logger().Warn(fmt.Sprintf("llm-pi-ai: catalog provider %q cannot address a credential record; its sign-in is not offered", providerID), nil)
			continue
		}
		if _, err := service.RegisterFlow(ctx, authorization.AuthorizationFlow{
			Key: recordKeyFor(providerID), Label: provider.Name, Methods: methods,
			Run: func(session authorization.AuthorizationSession) error {
				if session.Method() == "oauth" {
					return oauthLogin(provider, session)
				}
				return apiKeyLogin(provider, session)
			},
		}); err != nil {
			ctx.Logger().Error(err.Error(), nil)
		}
	}
}
