// Port of DSH packages/computer-use/computer-use/src/brand.ts and src/types.ts.

package computeruse

// ComputerUseProviderName is the provider-owned name identifying a
// computer-use registration.
type ComputerUseProviderName string

// NewComputerUseProviderName brands a provider-owned name without changing or
// validating it (DSH `ComputerUseProviderName(name)`).
func NewComputerUseProviderName(name string) ComputerUseProviderName {
	return ComputerUseProviderName(name)
}
