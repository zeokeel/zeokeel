// Port of DSH packages/client/remote-connection/src/login-locales.ts.
//
// Copy for Remote's anonymous pages, before Client plugins load. Field order
// is DSH object insertion order because the page embeds `JSON.stringify` of
// these dictionaries.

package remoteconnection

// LoginLocaleStrings is one language's anonymous-page copy.
type LoginLocaleStrings struct {
	Pending                     string `json:"pending"`
	Invalid                     string `json:"invalid"`
	Forbidden                   string `json:"forbidden"`
	Unavailable                 string `json:"unavailable"`
	Failed                      string `json:"failed"`
	NetworkFailed               string `json:"networkFailed"`
	Open                        string `json:"open"`
	AuthenticationTitle         string `json:"authenticationTitle"`
	AuthenticationDescription   string `json:"authenticationDescription"`
	AuthenticationUnavailable   string `json:"authenticationUnavailable"`
	PairingScriptRequired       string `json:"pairingScriptRequired"`
	TokenLabel                  string `json:"tokenLabel"`
	TokenPlaceholder            string `json:"tokenPlaceholder"`
	TokenPlaceholderFallbackURL string `json:"tokenPlaceholderFallbackUrl"`
	TokenHint                   string `json:"tokenHint"`
	TokenInvalid                string `json:"tokenInvalid"`
	TokenFailed                 string `json:"tokenFailed"`
	TokenSubmit                 string `json:"tokenSubmit"`
	TokenPending                string `json:"tokenPending"`
}

// LoginLocales is DSH's `loginLocales` export.
type LoginLocales struct {
	En LoginLocaleStrings `json:"en"`
	Zh LoginLocaleStrings `json:"zh"`
}

// LoginLocalesValue is the shared anonymous-page dictionary.
var LoginLocalesValue = LoginLocales{
	En: LoginLocaleStrings{
		Pending:                     "Signing in…",
		Invalid:                     "This QR code is invalid, expired, or already used. Generate a new code on a signed-in device, or use another sign-in method.",
		Forbidden:                   "QR sign-in is blocked for this address. Use another sign-in method, or ask the Host operator to check access settings.",
		Unavailable:                 "QR sign-in is unavailable. Use another sign-in method, or contact the Host operator.",
		Failed:                      "QR sign-in failed. Use another sign-in method, or generate a new QR code on a signed-in device.",
		NetworkFailed:               "Could not confirm QR sign-in. Check your connection and open the app to check, or use another sign-in method.",
		Open:                        "Open the app",
		AuthenticationTitle:         "Connect to this Host",
		AuthenticationDescription:   "Use one of the methods below to sign in.",
		AuthenticationUnavailable:   "No sign-in method is available. Contact the Host operator.",
		PairingScriptRequired:       "JavaScript is required to request device pairing.",
		TokenLabel:                  "Enter a login token or link",
		TokenPlaceholder:            "{url}?token=xxx",
		TokenPlaceholderFallbackURL: "http://<ip>:<port>/",
		TokenHint:                   "On a signed-in device, copy the link from Settings → Remote connection and paste it here.",
		TokenInvalid:                "This login token is invalid or expired. Paste a current token and try again.",
		TokenFailed:                 "Sign-in could not be confirmed. Try again or contact the Host operator.",
		TokenSubmit:                 "Continue",
		TokenPending:                "Signing in…",
	},
	Zh: LoginLocaleStrings{
		Pending:                     "正在登录…",
		Invalid:                     "此二维码无效、已过期或已使用，请在已登录的设备上生成新的二维码，或使用其他登录方式",
		Forbidden:                   "此地址不允许扫码登录，请使用其他登录方式，或联系 Host 管理者检查访问设置",
		Unavailable:                 "扫码登录暂不可用，请使用其他登录方式，或联系 Host 管理者",
		Failed:                      "扫码登录失败，请使用其他登录方式，或在已登录的设备上生成新的二维码",
		NetworkFailed:               "无法确认扫码登录结果，请检查网络并打开应用确认，或使用其他登录方式",
		Open:                        "打开应用",
		AuthenticationTitle:         "连接到此 Host",
		AuthenticationDescription:   "请用以下任意方式验证登录",
		AuthenticationUnavailable:   "没有可用的登录方式，请联系 Host 管理者",
		PairingScriptRequired:       "申请设备配对需要启用 JavaScript",
		TokenLabel:                  "输入登录令牌或链接",
		TokenPlaceholder:            "{url}?token=xxx",
		TokenPlaceholderFallbackURL: "http://<ip>:<port>/",
		TokenHint:                   "在已登录设备的「设置 → 远程连接」中复制链接，粘贴到此处",
		TokenInvalid:                "此登录令牌无效或已过期，请粘贴新的令牌后重试",
		TokenFailed:                 "无法确认登录结果，请重试或联系 Host 管理者",
		TokenSubmit:                 "继续",
		TokenPending:                "正在登录…",
	},
}
