// Port of DSH packages/client/ui-settings-account/src/onboarding-settings.ts.
//
// Device-local onboarding progress stored in the Host settings document.

package uisettingsaccount

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// DesktopOnboardingNamespace is the account feature's durable onboarding namespace.
const DesktopOnboardingNamespace = "ui-settings-account"

// onboardingSettingsFields are DSH `OnboardingSettingsFields`, in key order.
var onboardingSettingsOrder = []string{"version", "step", "purpose", "process", "completion", "usage", "developerTools"}

// OnboardingSettingsFields builds the validated defaults for a fresh installation.
func OnboardingSettingsFields() map[string]*schemastery.Schema {
	return map[string]*schemastery.Schema{
		"version":        schemastery.Const(1.0).Default(1.0),
		"step":           schemastery.Union("welcome", "credit", "purpose", "process", "done").Default("welcome"),
		"purpose":        schemastery.Union("office", "development", "both", schemastery.Const(nil)),
		"process":        schemastery.Union("compact", "standard", "detailed", schemastery.Const(nil)),
		"completion":     schemastery.Union("completed", "skipped", "api-key", schemastery.Const(nil)),
		"usage":          schemastery.Union("compact", "detailed").Default("compact"),
		"developerTools": schemastery.Boolean().Default(false),
	}
}

// OnboardingSettingsSchema is the validated defaults for a fresh installation.
var OnboardingSettingsSchema = func() *schemastery.Schema {
	fields := OnboardingSettingsFields()
	props := make([]schemastery.Prop, 0, len(onboardingSettingsOrder))
	for _, key := range onboardingSettingsOrder {
		props = append(props, schemastery.Field(key, fields[key]))
	}
	return schemastery.Object(props...)
}()
