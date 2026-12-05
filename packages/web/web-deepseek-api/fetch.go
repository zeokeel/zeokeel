// Port of DSH packages/web/web-deepseek-api/src/fetch.ts.
//
// DeepSeek Fetch API provider: page Markdown through one direct request,
// without a model request.

package webdeepseekapi

import (
	"context"

	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

// DeepSeekFetchAPIProviderID is the stable id the Fetch API provider
// registers under in the fetch registry.
const DeepSeekFetchAPIProviderID = "deepseek-fetch-api"

// DeepSeekFetchAPIOptions are the authentication and endpoint settings
// snapshotted for one fetch.
type DeepSeekFetchAPIOptions struct {
	// Auth is the ordered authentication sources of the fetch.
	Auth DeepSeekWebAuth
	// Guidance is the settings that endpoint failures of the fetch name.
	Guidance DeepSeekWebGuidance
}

// fetchRequestBody is the Fetch API request body.
type fetchRequestBody struct {
	URL string `json:"url"`
}

// DeepSeekFetchAPIProvider fetches page Markdown through the DeepSeek Fetch
// API. The API reports neither the target's status nor a final URL, and it
// fails when the target yields no usable content, so a success is the
// requested page retrieved with HTTP 200.
type DeepSeekFetchAPIProvider struct {
	resolveOptions func(signal context.Context) DeepSeekFetchAPIOptions
}

var _ web.WebFetchProvider = (*DeepSeekFetchAPIProvider)(nil)
var _ web.Described = (*DeepSeekFetchAPIProvider)(nil)

// NewDeepSeekFetchAPIProvider builds the provider; resolveOptions yields the
// options for the NEXT fetch, read once at each fetch's entry.
func NewDeepSeekFetchAPIProvider(resolveOptions func(signal context.Context) DeepSeekFetchAPIOptions) *DeepSeekFetchAPIProvider {
	return &DeepSeekFetchAPIProvider{resolveOptions: resolveOptions}
}

// ID implements web.WebFetchProvider.
func (*DeepSeekFetchAPIProvider) ID() string { return DeepSeekFetchAPIProviderID }

// Description is the picker description.
func (*DeepSeekFetchAPIProvider) Description() web.LocalizedText {
	return packagemanifest.Translations(
		"en", "Can't reach intranet or local addresses. Incurs charges, paid by the account or API key chosen under Billing.",
		"zh", "无法访问内网和本机。会产生费用，由「计费方式」选定的账号或 API Key 支付。",
		"ja", "イントラネットやローカルのアドレスにはアクセスできません。料金が発生し、「課金方法」で選んだアカウントまたは API キーに請求されます。",
		"es", "No puede acceder a direcciones de la intranet ni locales. Genera cargos, que paga la cuenta o la clave de API elegida en Facturación.",
		"fr", "N'accède pas aux adresses intranet ou locales. Entraîne des frais, payés par le compte ou la clé API choisi dans Facturation.",
		"de", "Erreicht keine Intranet- oder lokalen Adressen. Verursacht Kosten, die das unter Abrechnung gewählte Konto oder der API-Schlüssel trägt.",
		"ru", "Адреса интрасети и локальные адреса недоступны. Услуга платная: оплата идёт с аккаунта или ключа API, выбранного в разделе «Оплата».",
		"pt", "Não acessa endereços da intranet nem locais. Gera cobranças, pagas pela conta ou chave de API escolhida em Cobrança.",
	)
}

// Available implements web.WebFetchProvider.
func (p *DeepSeekFetchAPIProvider) Available() bool {
	return HasDeepSeekWebCredential(p.resolveOptions(nil).Auth)
}

// Fetch implements web.WebFetchProvider.
func (p *DeepSeekFetchAPIProvider) Fetch(signal context.Context, request web.WebFetchRequest) (web.WebFetchResult, error) {
	if signal == nil {
		signal = context.Background()
	}
	options := p.resolveOptions(signal)
	return dispatchDeepSeekWeb(signal, options.Auth, deepSeekWebRequest[web.WebFetchResult]{
		body: fetchRequestBody{URL: request.URL},
		decode: func(payload any) (web.WebFetchResult, error) {
			record, ok := isRecord(payload)
			content, isString := record["content"].(string)
			if !ok || !isString {
				return web.WebFetchResult{}, invalidResponse()
			}
			return web.WebFetchResult{URL: request.URL, StatusCode: 200, Body: web.WebFetchBody{Kind: "text", Content: content}, Truncated: false}, nil
		},
		guidance: options.Guidance,
	})
}
