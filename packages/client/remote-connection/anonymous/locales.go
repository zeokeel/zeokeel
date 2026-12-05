// Port of DSH packages/client/remote-connection/src/anonymous/locales.ts.
//
// Anonymous pairing copy available before the application locale service.
// Field order is DSH object insertion order: the anonymous script embeds
// `JSON.stringify` of these dictionaries.

package anonymous

// LocaleStrings is one language's anonymous pairing copy.
type LocaleStrings struct {
	PairTitle          string `json:"pairTitle"`
	PairHint           string `json:"pairHint"`
	PairCreating       string `json:"pairCreating"`
	PairWaiting        string `json:"pairWaiting"`
	PairCancelling     string `json:"pairCancelling"`
	PairReplacing      string `json:"pairReplacing"`
	PairChecking       string `json:"pairChecking"`
	PairRecovering     string `json:"pairRecovering"`
	PairRateLimited    string `json:"pairRateLimited"`
	PairRateLimitError string `json:"pairRateLimitError"`
	PairCheckError     string `json:"pairCheckError"`
	PairCode           string `json:"pairCode"`
	PairRemaining      string `json:"pairRemaining"`
	PairDenied         string `json:"pairDenied"`
	PairExpired        string `json:"pairExpired"`
	PairError          string `json:"pairError"`
	PairCreateError    string `json:"pairCreateError"`
	PairCancel         string `json:"pairCancel"`
	PairAgain          string `json:"pairAgain"`
}

// Locales are the dictionaries selected by browser language.
type Locales struct {
	En LocaleStrings `json:"en"`
	Zh LocaleStrings `json:"zh"`
}

// MethodLabels are the request labels selected by browser language.
type MethodLabels struct {
	En string `json:"en"`
	Zh string `json:"zh"`
	De string `json:"de"`
	Es string `json:"es"`
	Fr string `json:"fr"`
	Ja string `json:"ja"`
	Pt string `json:"pt"`
	Ru string `json:"ru"`
}

// PairingLocales is DSH's `pairingLocales`.
var PairingLocales = Locales{
	En: LocaleStrings{
		PairTitle:          "Pair this device",
		PairHint:           "After requesting, open Settings → Remote connection on another signed-in device. Match the pairing code and approve to sign in here automatically.",
		PairCreating:       "Requesting approval…",
		PairWaiting:        "Waiting for approval…",
		PairCancelling:     "Cancelling this request…",
		PairReplacing:      "Cancelling the previous request before requesting again…",
		PairChecking:       "Checking sign-in status…",
		PairRecovering:     "Reconnecting automatically…",
		PairRateLimited:    "Too many requests. Retrying shortly…",
		PairRateLimitError: "Too many requests. Wait a moment, then request again.",
		PairCheckError:     "Could not confirm sign-in. Check your connection, then request again.",
		PairCode:           "Pairing code",
		PairRemaining:      "Expires in {time}",
		PairDenied:         "The request was denied. You can request again.",
		PairExpired:        "The request expired. Request again.",
		PairError:          "Could not complete pairing. Check your connection, then request again.",
		PairCreateError:    "Could not request pairing. Check your connection, then request again.",
		PairCancel:         "Cancel request",
		PairAgain:          "Request again",
	},
	Zh: LocaleStrings{
		PairTitle:          "配对此设备",
		PairHint:           "申请后，在另一台已登录设备的“设置 → 远程连接”核对配对码并批准，此设备将自动登录。",
		PairCreating:       "正在申请配对…",
		PairWaiting:        "正在等待批准…",
		PairCancelling:     "正在取消申请…",
		PairReplacing:      "正在取消原申请，随后重新申请…",
		PairChecking:       "正在确认登录状态…",
		PairRecovering:     "正在自动重新连接…",
		PairRateLimited:    "请求过于频繁，稍后自动重试…",
		PairRateLimitError: "请求过于频繁，请稍后重新申请",
		PairCheckError:     "无法确认登录状态，请检查网络后重新申请",
		PairCode:           "配对码",
		PairRemaining:      "剩余时间：{time}",
		PairDenied:         "申请已被拒绝，可以重新申请",
		PairExpired:        "申请已过期，请重新申请",
		PairError:          "无法完成配对，请检查网络后重新申请",
		PairCreateError:    "无法申请配对，请检查网络后重新申请",
		PairCancel:         "取消申请",
		PairAgain:          "重新申请",
	},
}

// PairingMethodLabels is DSH's `pairingMethodLabels`: labels for the
// anonymous method and its initial request action.
var PairingMethodLabels = MethodLabels{
	En: "Request to pair",
	Zh: "申请配对",
	De: "Kopplung anfordern",
	Es: "Solicitar vinculación",
	Fr: "Demander l’association",
	Ja: "ペアリングを申請",
	Pt: "Solicitar pareamento",
	Ru: "Запросить сопряжение",
}
