// Port of DSH packages/experimental/cua-macos/src/permission-guide.ts: native
// permission guide copy and private native request parameters.

package cuamacos

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

// PermissionGuideText is one language's guide copy.
type PermissionGuideText struct {
	Instruction        string
	BackLabel          string
	FinderLabel        string
	UnavailableMessage string
	SettingsMessage    string
	Accessibility      string
	ScreenRecording    string
}

var dictionaries = map[string]PermissionGuideText{
	"en": {
		Instruction: "Drag {application} to the list above to allow {permission}", BackLabel: "Back",
		FinderLabel: "Show in Finder", UnavailableMessage: "Application unavailable. Enable Computer Use again and retry.",
		SettingsMessage: "Open System Settings > Privacy & Security > {permission} manually.",
		Accessibility:   "Accessibility", ScreenRecording: "Screen Recording",
	},
	"zh": {
		Instruction: "将 {application} 拖入上方列表以允许{permission}", BackLabel: "返回",
		FinderLabel: "在 Finder 中显示", UnavailableMessage: "找不到此应用。请重新启用“自动电脑操作”插件后重试",
		SettingsMessage: "请手动打开系统设置 > 隐私与安全性 > {permission}",
		Accessibility:   "辅助功能", ScreenRecording: "屏幕录制",
	},
	"ja": {
		Instruction: "{permission}を許可するには、{application}を上の一覧にドラッグしてください", BackLabel: "戻る",
		FinderLabel: "Finder で表示", UnavailableMessage: "アプリが見つかりません。Computer Use を再度有効にしてください。",
		SettingsMessage: "システム設定 > プライバシーとセキュリティ > {permission} を開いてください。",
		Accessibility:   "アクセシビリティ", ScreenRecording: "画面収録",
	},
	"es": {
		Instruction: "Arrastra {application} a la lista de arriba para permitir {permission}", BackLabel: "Volver",
		FinderLabel: "Mostrar en Finder", UnavailableMessage: "Aplicación no disponible. Vuelve a activar Computer Use e inténtalo de nuevo.",
		SettingsMessage: "Abre Configuración del sistema > Privacidad y seguridad > {permission}.",
		Accessibility:   "Accesibilidad", ScreenRecording: "Grabación de pantalla",
	},
	"fr": {
		Instruction: "Glissez {application} dans la liste ci-dessus pour autoriser {permission}", BackLabel: "Retour",
		FinderLabel: "Afficher dans le Finder", UnavailableMessage: "Application introuvable. Réactivez Computer Use et réessayez.",
		SettingsMessage: "Ouvrez Réglages Système > Confidentialité et sécurité > {permission}.",
		Accessibility:   "Accessibilité", ScreenRecording: "Enregistrement d'écran",
	},
	"de": {
		Instruction: "Ziehe {application} in die Liste oben, um {permission} zu erlauben", BackLabel: "Zurück",
		FinderLabel: "Im Finder anzeigen", UnavailableMessage: "Anwendung nicht verfügbar. Aktiviere Computer Use erneut.",
		SettingsMessage: "Öffne Systemeinstellungen > Datenschutz & Sicherheit > {permission}.",
		Accessibility:   "Barrierefreiheit", ScreenRecording: "Bildschirmaufzeichnung",
	},
	"ru": {
		Instruction: "Перетащите {application} в список выше, чтобы разрешить {permission}", BackLabel: "Назад",
		FinderLabel: "Показать в Finder", UnavailableMessage: "Приложение недоступно. Снова включите Computer Use и повторите попытку.",
		SettingsMessage: "Откройте Системные настройки > Конфиденциальность и безопасность > {permission}.",
		Accessibility:   "Доступность", ScreenRecording: "Запись экрана",
	},
	"pt": {
		Instruction: "Arraste {application} para a lista acima para permitir {permission}", BackLabel: "Voltar",
		FinderLabel: "Mostrar no Finder", UnavailableMessage: "Aplicativo indisponível. Ative Computer Use novamente e tente de novo.",
		SettingsMessage: "Abra Ajustes do Sistema > Privacidade e Segurança > {permission}.",
		Accessibility:   "Acessibilidade", ScreenRecording: "Gravação de tela",
	},
}

// permissionName maps a system permission to its localized name.
func permissionName(text PermissionGuideText, permission cua.CuaSystemPermission) string {
	if permission == "screenRecording" {
		return text.ScreenRecording
	}
	return text.Accessibility
}

// CreatePermissionParameters builds the macOS permission action parameters.
func CreatePermissionParameters(pollIntervalMs float64) cua.PermissionParameters {
	return func(method string, permission cua.CuaSystemPermission, locale string) map[string]any {
		language := locale
		if lower := strings.ToLower(locale); lower != "" {
			language = strings.SplitN(lower, "-", 2)[0]
		}
		text, ok := dictionaries[language]
		if !ok {
			text = dictionaries["en"]
		}
		name := permissionName(text, permission)
		settingsMessage := strings.ReplaceAll(text.SettingsMessage, "{permission}", name)
		if method == "openPermissionSettings" {
			return map[string]any{"permission": string(permission), "settingsMessage": settingsMessage}
		}
		return map[string]any{
			"permission": string(permission), "settingsMessage": settingsMessage, "pollIntervalMs": pollIntervalMs,
			"instruction":        strings.ReplaceAll(text.Instruction, "{permission}", name),
			"backLabel":          text.BackLabel,
			"finderLabel":        text.FinderLabel,
			"unavailableMessage": text.UnavailableMessage,
		}
	}
}
