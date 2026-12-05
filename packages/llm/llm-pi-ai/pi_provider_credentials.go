// Go-only: pi-ai provider auth resolvers for the provider-specific protocols
// (providers/{amazon-bedrock,google-vertex,openai-codex}.js `resolve`). They
// decide whether a provider is configured and hand the protocol its
// credential: a bearer token / API key, or a local ambient source (AWS
// profile, Google ADC file, ChatGPT OAuth grant file).

package llmpiai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// bedrockAuth is providers/amazon-bedrock.js bedrockAuth.resolve.
func bedrockAuth() *piAPIKeyAuth {
	return &piAPIKeyAuth{Name: "AWS credentials or bearer token", Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		if credential != nil && credential.Key != "" {
			return &piAuthResult{APIKey: credential.Key, Env: credential.Env}, nil
		}
		if token := env(ctx, "AWS_BEARER_TOKEN_BEDROCK"); token != "" {
			return &piAuthResult{Env: credentialEnv(credential)}, nil
		}
		if profile := env(ctx, "AWS_PROFILE"); profile != "" {
			return &piAuthResult{Env: credentialEnv(credential)}, nil
		}
		if env(ctx, "AWS_ACCESS_KEY_ID") != "" && env(ctx, "AWS_SECRET_ACCESS_KEY") != "" {
			return &piAuthResult{Env: credentialEnv(credential)}, nil
		}
		if env(ctx, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI") != "" || env(ctx, "AWS_CONTAINER_CREDENTIALS_FULL_URI") != "" ||
			env(ctx, "AWS_WEB_IDENTITY_TOKEN_FILE") != "" {
			return &piAuthResult{Env: credentialEnv(credential)}, nil
		}
		return nil, nil
	}}
}

// vertexAuth is providers/google-vertex.js vertexAuth.resolve: an API key, or
// Application Default Credentials with a project and location.
func vertexAuth() *piAPIKeyAuth {
	return &piAPIKeyAuth{Name: "Google Cloud credentials", Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		key := ""
		if credential != nil {
			key = credential.Key
		}
		if key == "" {
			key = env(ctx, "GOOGLE_CLOUD_API_KEY")
		}
		if key != "" {
			envs := credentialEnv(credential)
			return &piAuthResult{APIKey: key, Env: envs}, nil
		}
		adcPath := ""
		if credential != nil && credential.Env != nil {
			adcPath = credential.Env["GOOGLE_APPLICATION_CREDENTIALS"]
		}
		if adcPath == "" {
			adcPath = env(ctx, "GOOGLE_APPLICATION_CREDENTIALS")
		}
		hasCredentials := googleCredentialsFileExists(adcPath)
		project := ""
		if credential != nil && credential.Env != nil {
			project = credential.Env["GOOGLE_CLOUD_PROJECT"]
		}
		if project == "" {
			project = env(ctx, "GOOGLE_CLOUD_PROJECT")
		}
		if project == "" {
			project = env(ctx, "GCLOUD_PROJECT")
		}
		location := ""
		if credential != nil && credential.Env != nil {
			location = credential.Env["GOOGLE_CLOUD_LOCATION"]
		}
		if location == "" {
			location = env(ctx, "GOOGLE_CLOUD_LOCATION")
		}
		// GOOGLE_OAUTH_ACCESS_TOKEN is this build's local stand-in credential
		// source (no token exchange needed).
		hasAmbientToken := env(ctx, "GOOGLE_OAUTH_ACCESS_TOKEN") != ""
		if (hasCredentials || hasAmbientToken) && project != "" && location != "" {
			return &piAuthResult{Env: credentialEnv(credential)}, nil
		}
		return nil, nil
	}}
}

// codexAuth is providers/openai-codex.js's OAuth method as a local grant
// source: a stored key wins, then OPENAI_CODEX_ACCESS_TOKEN, then the Codex
// CLI's ~/.codex/auth.json tokens.access_token.
func codexAuth(name string) *piAPIKeyAuth {
	display := name
	if display == "" {
		display = "OpenAI (ChatGPT Plus/Pro)"
	}
	return &piAPIKeyAuth{Name: display, Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		if credential != nil && credential.Key != "" {
			return &piAuthResult{APIKey: credential.Key, Env: credential.Env}, nil
		}
		if token := env(ctx, "OPENAI_CODEX_ACCESS_TOKEN"); token != "" {
			return &piAuthResult{APIKey: token}, nil
		}
		if token := readCodexAccessToken(); token != "" {
			return &piAuthResult{APIKey: token}, nil
		}
		return nil, nil
	}}
}

func credentialEnv(credential *piCredential) map[string]string {
	if credential == nil {
		return nil
	}
	return credential.Env
}

func env(ctx piAuthContext, name string) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.env(name)
	return value
}

// googleCredentialsFileExists is ctx.fileExists for the ADC file (explicit
// path or the gcloud well-known location).
func googleCredentialsFileExists(path string) bool {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		path = filepath.Join(home, strings.TrimPrefix(vertexADCFile, "~/"))
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// readCodexAccessToken reads the Codex CLI credential file (a local OAuth
// grant source; no network refresh).
func readCodexAccessToken() string {
	path := os.Getenv("CODEX_AUTH_FILE")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, ".codex", "auth.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var data struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
		} `json:"tokens"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return ""
	}
	if data.Tokens.AccessToken != "" {
		return data.Tokens.AccessToken
	}
	return data.AccessToken
}
