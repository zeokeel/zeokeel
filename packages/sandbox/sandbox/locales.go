// Port of DSH packages/sandbox/sandbox/src/locales.ts.
//
// Locale-owned sandbox approval text; audit inputs remain verbatim.

package sandbox

// EscalationDisplayReason builds the translations for the Client
// localized-text resolver; the raw justification is preserved in every
// translation.
func EscalationDisplayReason(mode, justification string) map[string]string {
	return map[string]string{
		"en": "Allow this operation with " + mode + " permissions: " + justification,
		"zh": "允许本次操作使用 " + mode + " 权限：" + justification,
		"ja": mode + " 権限でこの操作を許可します：" + justification,
		"es": "Permitir esta operación con permisos " + mode + ": " + justification,
		"fr": "Autoriser cette opération avec les permissions " + mode + " : " + justification,
		"de": "Diesen Vorgang mit " + mode + "-Berechtigungen zulassen: " + justification,
		"ru": "Разрешить эту операцию с правами " + mode + ": " + justification,
		"pt": "Permitir esta operação com permissões " + mode + ": " + justification,
	}
}
