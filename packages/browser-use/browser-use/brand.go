// Port of DSH packages/browser-use/browser-use/src/brand.ts and src/types.ts.

package browseruse

// BrowserUseProviderName is the provider-owned name identifying a
// browser-use registration.
type BrowserUseProviderName string

// NewBrowserUseProviderName brands a provider-owned name without changing or
// validating it (DSH `BrowserUseProviderName(name)`).
func NewBrowserUseProviderName(name string) BrowserUseProviderName {
	return BrowserUseProviderName(name)
}
