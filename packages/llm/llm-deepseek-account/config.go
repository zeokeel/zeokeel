// Port of DSH packages/llm/llm-deepseek-account/src/config.ts.
//
// Account route configuration: Messages settings, the model-listing
// endpoint, and per-model overrides.

package llmdeepseekaccount

import (
	"errors"
	"fmt"
	"sort"

	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	schema "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// modelOverrideSchema is one override: the catalog fields with no
// `inputModalities` default (an absent list materializes as [], which reads
// as inherited).
func modelOverrideSchema() *schema.Schema {
	props := append(llmdeepseek.CatalogModelFields(), schema.Field("inputModalities", schema.Array(schema.Union("text", "image"))))
	return schema.Object(props...)
}

// protocolFields are DeepSeekConfigFields without the retired `models`.
func protocolFields() []schema.Prop {
	fields := []schema.Prop{}
	for _, field := range llmdeepseek.DeepSeekConfigFields() {
		if field.Key != "models" {
			fields = append(fields, field)
		}
	}
	return fields
}

// Config is the account route configuration; authentication comes
// exclusively from the account service.
var Config = schema.Object(append(append(protocolFields(), llmdeepseek.ModelListingConfigFields()...),
	schema.Field("modelOverrides", schema.Dict(modelOverrideSchema()).Default(map[string]any{}).Volatile()))...)

// AccountOptions are the plain account options accepted by
// ResolveAccountOptions (protocol options plus modelsTimeoutMs,
// modelsMaxAgeMs, modelOverrides).
type AccountOptions = llmdeepseek.Options

// ResolvedAccountOptions is one validated configuration generation of the
// account route.
type ResolvedAccountOptions struct {
	// Protocol is the Messages settings; request resolution replaces Models
	// with the resolved account catalog.
	Protocol *llmdeepseek.ResolvedDeepSeekOptions
	// Catalog is the listing endpoint and cache timing.
	Catalog llmdeepseek.ListingSettings
	// ModelOverrides are the overrides by model id, holding only the fields
	// each one declares.
	ModelOverrides map[string]llmdeepseek.ModelOverride
}

// PlainAccountOptions reads the current value behind every reference of a
// validated Config.
func PlainAccountOptions(config map[string]any) AccountOptions {
	return llmdeepseek.PlainOptions(config)
}

// resolveOverride keeps an override's declared fields: parsed configuration
// carries unset fields as undefined and unset arrays as [].
func resolveOverride(id string, override any) (llmdeepseek.ModelOverride, error) {
	if id == "" {
		return llmdeepseek.ModelOverride{}, errors.New("llm-deepseek-account: modelOverrides keys must be non-empty model ids")
	}
	fields, _ := override.(map[string]any)
	if _, ok := fields["id"]; ok {
		return llmdeepseek.ModelOverride{}, fmt.Errorf("llm-deepseek-account: modelOverrides.%s sets \"id\", which is its key", id)
	}
	declared := map[string]any{}
	for key, value := range fields {
		if value == nil {
			continue
		}
		if list, ok := value.([]any); ok && len(list) == 0 {
			continue
		}
		declared[key] = value
	}
	// Cross-field rules also involve the entry an override meets once a listing loads,
	// so an image-capable stand-in checks each declared field here.
	standIn := map[string]any{"inputModalities": []any{"text", "image"}}
	for key, value := range declared {
		standIn[key] = value
	}
	standIn["id"] = id
	invalid := func(err error) error {
		return fmt.Errorf("llm-deepseek-account: modelOverrides.%s is invalid: Error: %s: %w", id, err.Error(), errUnwrapOnly{err})
	}
	if _, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{"models": []any{standIn}}, nil); err != nil {
		return llmdeepseek.ModelOverride{}, invalid(err)
	}
	declared["id"] = id
	model, err := llmdeepseek.CatalogModelFromValue(declared)
	if err != nil {
		return llmdeepseek.ModelOverride{}, invalid(err)
	}
	model.ID = ""
	return model, nil
}

// errUnwrapOnly carries an error cause without adding text (DSH `{ cause }`).
type errUnwrapOnly struct{ err error }

func (errUnwrapOnly) Error() string   { return "" }
func (e errUnwrapOnly) Unwrap() error { return e.err }

// ResolveAccountOptions is the one explicit resolve step from raw account
// settings to validated facts. Settings updates can reach it without schema
// validation, so every bound is judged here. environment is this run's
// environment layers (nil outside the product CLI).
func ResolveAccountOptions(options AccountOptions, environment launchenvironment.LaunchEnvironmentSnapshot) (*ResolvedAccountOptions, error) {
	if _, ok := options["models"]; ok {
		return nil, errors.New("llm-deepseek-account: models is no longer configurable; the account /models listing supplies the catalog. " +
			"Remove models from this entry and adjust single models with modelOverrides.<model id>")
	}
	protocolOptions := llmdeepseek.Options{}
	for key, value := range options {
		switch key {
		case "modelsTimeoutMs", "modelsMaxAgeMs", "modelOverrides":
		default:
			protocolOptions[key] = value
		}
	}
	timing, err := llmdeepseek.ResolveListingTiming(options, Name)
	if err != nil {
		return nil, err
	}
	protocol, err := llmdeepseek.ResolveAdapterOptions(protocolOptions, environment)
	if err != nil {
		return nil, err
	}
	listingURL, err := llmdeepseek.ModelListingURL(protocol.BaseURL)
	if err != nil {
		return nil, err
	}
	overrides := map[string]llmdeepseek.ModelOverride{}
	raw, _ := options["modelOverrides"].(map[string]any)
	ids := make([]string, 0, len(raw))
	for id := range raw {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		override, err := resolveOverride(id, raw[id])
		if err != nil {
			return nil, err
		}
		overrides[id] = override
	}
	return &ResolvedAccountOptions{
		Protocol:       protocol,
		Catalog:        llmdeepseek.ListingSettings{ListingTiming: timing, URL: listingURL},
		ModelOverrides: overrides,
	}, nil
}
