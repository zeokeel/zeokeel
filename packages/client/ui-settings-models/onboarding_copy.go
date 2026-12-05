// Port of DSH packages/client/ui-settings-models/src/onboarding-copy.ts.

package uisettingsmodels

// WelcomeNoticeSettingsNamespace is the durable settings namespace for
// product-wide GUI onboarding facts.
const WelcomeNoticeSettingsNamespace = "ui-settings-general"

// WelcomeNoticeAckField stores the last welcome notice version the user acknowledged.
const WelcomeNoticeAckField = "welcomeNoticeVersion"

// WelcomeNoticeVersion is bumped only when the notice changes materially and
// every user should see it again. The acknowledgement is compared for exact equality.
const WelcomeNoticeVersion = "2026-09-28.1"
