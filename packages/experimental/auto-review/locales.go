// Port of DSH packages/experimental/auto-review/src/locales.ts.
//
// Locale-owned approval text; reviewer reasons remain verbatim in every
// language.

package autoreview

// messages is one language's approval messages (DSH `typeof en`).
type messages struct {
	denied           string
	deniedWithReason func(reason string) string
}

// en is the English approval messages.
var en = messages{
	denied:           "Auto review denied this call.",
	deniedWithReason: func(reason string) string { return "Auto review denied this call: " + reason },
}

// zh is the Chinese approval messages.
var zh = messages{
	denied:           "Auto review 拒绝了此调用。",
	deniedWithReason: func(reason string) string { return "Auto review 拒绝了此调用：" + reason },
}

// ja is the Japanese approval messages.
var ja = messages{
	denied: "自動認可レビューがこの呼び出しを拒否しました。",
	deniedWithReason: func(reason string) string {
		return "自動認可レビューがこの呼び出しを拒否しました：" + reason
	},
}

// es is the Spanish dictionary, checked against the English keys.
var es = messages{
	denied:           "Auto review ha denegado esta llamada.",
	deniedWithReason: func(reason string) string { return "Auto review ha denegado esta llamada: " + reason },
}

// fr is the French dictionary, checked against the English keys.
var fr = messages{
	denied:           "Auto review a refusé cet appel.",
	deniedWithReason: func(reason string) string { return "Auto review a refusé cet appel : " + reason },
}

// de is the German dictionary, checked against the English keys.
var de = messages{
	denied:           "Auto review hat diesen Aufruf abgelehnt.",
	deniedWithReason: func(reason string) string { return "Auto review hat diesen Aufruf abgelehnt: " + reason },
}

// ru is the Russian dictionary, checked against the English keys.
var ru = messages{
	denied:           "Auto review отклонила этот вызов.",
	deniedWithReason: func(reason string) string { return "Auto review отклонила этот вызов: " + reason },
}

// pt is the Portuguese dictionary, checked against the English keys.
var pt = messages{
	denied:           "Auto review negou esta chamada.",
	deniedWithReason: func(reason string) string { return "Auto review negou esta chamada: " + reason },
}

// languages is the display-reason key order of DSH deniedDisplayReason.
var languages = []struct {
	code     string
	messages messages
}{
	{"en", en}, {"zh", zh}, {"ja", ja}, {"es", es}, {"fr", fr}, {"de", de}, {"ru", ru}, {"pt", pt},
}

// DeniedDisplayReason builds all display translations without translating
// the reviewer's raw reason (nil = no reason) for the Client's
// localized-text resolver.
func DeniedDisplayReason(reason *string) map[string]string {
	out := make(map[string]string, len(languages))
	for _, language := range languages {
		if reason == nil {
			out[language.code] = language.messages.denied
		} else {
			out[language.code] = language.messages.deniedWithReason(*reason)
		}
	}
	return out
}
