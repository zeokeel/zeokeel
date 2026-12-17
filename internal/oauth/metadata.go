package oauth

import (
	"github.com/zeokeel/zeokeel/internal/httpx"
	"net/http"
	"strings"
)

// asMetadata 是 AS 元数据（RFC 8414）与 OIDC Discovery 共用的文档（第 9.3.1 节）。
type asMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	JWKSURI                           string   `json:"jwks_uri"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	ResponseModesSupported            []string `json:"response_modes_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	RegistrationEndpoint              string   `json:"registration_endpoint,omitempty"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	TokenEndpointAuthSigningAlgs      []string `json:"token_endpoint_auth_signing_alg_values_supported"`
	RevocationAuthMethodsSupported    []string `json:"revocation_endpoint_auth_methods_supported"`
	RevocationAuthSigningAlgs         []string `json:"revocation_endpoint_auth_signing_alg_values_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	SubjectTypesSupported             []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported  []string `json:"id_token_signing_alg_values_supported"`
	CIMDSupported                     bool     `json:"client_id_metadata_document_supported"`
	IssParameterSupported             bool     `json:"authorization_response_iss_parameter_supported"`
}

func (s *Server) metadata(dcr bool) asMetadata {
	auth := []string{AuthNone, AuthClientSecretBasic, AuthClientSecretPost, AuthPrivateKeyJWT}
	m := asMetadata{
		Issuer:                            s.issuer,
		AuthorizationEndpoint:             s.issuer + "/oauth/authorize",
		TokenEndpoint:                     s.issuer + "/oauth/token",
		RevocationEndpoint:                s.issuer + "/oauth/revoke",
		JWKSURI:                           s.issuer + "/oauth/jwks",
		ResponseTypesSupported:            []string{"code"},
		ResponseModesSupported:            []string{"query"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token", "client_credentials"},
		TokenEndpointAuthMethodsSupported: auth,
		TokenEndpointAuthSigningAlgs:      algNames(),
		RevocationAuthMethodsSupported:    auth,
		RevocationAuthSigningAlgs:         algNames(),
		CodeChallengeMethodsSupported:     []string{"S256"},
		ScopesSupported:                   []string{"platform:read", "platform:write", "platform:admin", "offline_access"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{algES256},
		CIMDSupported:                     true,
		IssParameterSupported:             true,
	}
	if dcr {
		m.RegistrationEndpoint = s.issuer + "/oauth/register"
	}
	return m
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpx.WriteJSON(w, status, v, httpx.JSONOptions{CacheControl: "max-age=300"})
}

// handleASMetadata 提供 /.well-known/oauth-authorization-server 与 /.well-known/openid-configuration。
// 开启 DCR（oauth.dcr_enabled）时声明 registration_endpoint。
func (s *Server) handleASMetadata(w http.ResponseWriter, r *http.Request) {
	dcr, err := s.dcrEnabled(r.Context())
	if err != nil {
		s.o.Logger.ErrorContext(r.Context(), "读取 DCR 开关失败", "err", err)
		http.Error(w, "内部错误", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.metadata(dcr))
}

// prm 是 Protected Resource Metadata（RFC 9728）。
type prm struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
}

// handlePRM 提供 /.well-known/oauth-protected-resource/mcp、…/mcp/platform 与 …/mcp/apps/{app}（第 9.3.4 节）。
func (s *Server) handlePRM(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/.well-known/oauth-protected-resource")
	if app := r.PathValue("app"); app != "" {
		path = "/mcp/apps/" + app
		if strings.HasSuffix(r.URL.Path, "/test") {
			path += "/test"
		}
	}
	ep, ok := s.res.Parse(s.issuer + path)
	if ok && ep.App != "" {
		exists, err := s.appActive(r.Context(), ep.App, ep.Env)
		if err != nil {
			s.o.Logger.ErrorContext(r.Context(), "读取应用状态失败", "err", err)
			http.Error(w, "内部错误", http.StatusInternalServerError)
			return
		}
		ok = exists
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, prm{
		Resource:               ep.URL,
		AuthorizationServers:   []string{s.issuer},
		ScopesSupported:        ep.ScopesSupported(),
		BearerMethodsSupported: []string{"header"},
	})
}
