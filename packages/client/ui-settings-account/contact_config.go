// Port of DSH packages/client/ui-settings-account/src/contact-config.ts.
//
// Public contact options shared by Host and Client.

package uisettingsaccount

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// ContactConfig is the questionnaire destination shared by Host and Client.
type ContactConfig struct {
	// ContactFormURL is the HTTPS questionnaire URL; override for a test form.
	ContactFormURL string `json:"contactFormUrl"`
	// ContactSource is the questionnaire source option; empty until Harness is supported by the form.
	ContactSource string `json:"contactSource"`
}

// contactFormURLSchema and contactSourceSchema are DSH `ContactConfigFields`.
func contactFormURLSchema() *schemastery.Schema {
	return schemastery.String().Pattern(`^https:\/\/[^/\s]+\/`).Default("https://trtgsjkv6r.feishu.cn/share/base/form/shrcnlCoGElW7MQznGy9r3YYXcg?hide_uid=1&hide_device_info=1&hide_harness_version=1")
}

func contactSourceSchema() *schemastery.Schema { return schemastery.String().Default("") }

// ContactConfigSchema validates public questionnaire options.
var ContactConfigSchema = schemastery.Object(
	schemastery.Field("contactFormUrl", contactFormURLSchema()),
	schemastery.Field("contactSource", contactSourceSchema()),
)

// ContactConfigGlobal is the bootstrap key containing no account credentials.
const ContactConfigGlobal = "__DSH_CONTACT_CONFIG__"
