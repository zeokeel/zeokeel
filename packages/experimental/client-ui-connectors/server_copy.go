// Port of DSH packages/experimental/client-ui-connectors/src/server-copy.ts: the
// account copy of a custom MCP server, which names the server where a connector
// names its service.

package clientuiconnectors

import (
	"strings"

	mcpaccount "github.com/zeokeel/zeokeel/packages/mcp/mcp-account"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// copyLanguages are the languages this file carries, English first as DSH
// spreads it (`{ en, ...others }`).
var copyLanguages = []string{"en", "zh", "ja", "es", "fr", "de", "ru", "pt"}

// copyTemplates are each field's templates by language; `{name}` stands for the server name.
var copyTemplates = map[string]map[string]string{
	"Title": {
		"en": "Account",
		"zh": "账号",
		"ja": "アカウント",
		"es": "Cuenta",
		"fr": "Compte",
		"de": "Konto",
		"ru": "Аккаунт",
		"pt": "Conta",
	},
	"Connect": {
		"en": "Connect",
		"zh": "连接",
		"ja": "接続",
		"es": "Conectar",
		"fr": "Connecter",
		"de": "Verbinden",
		"ru": "Подключить",
		"pt": "Conectar",
	},
	"Activation.Title": {
		"en": "Connect {name}",
		"zh": "连接 {name}",
		"ja": "{name} を接続",
		"es": "Conectar {name}",
		"fr": "Connecter {name}",
		"de": "{name} verbinden",
		"ru": "Подключить {name}",
		"pt": "Conectar {name}",
	},
	"Activation.Body": {
		"en": "Connect an account to use the tools of {name} in conversations.",
		"zh": "连接账号后，就可以在对话中使用 {name} 的工具。",
		"ja": "アカウントを接続すると、会話の中で {name} のツールを使用できます。",
		"es": "Conecte una cuenta para usar las herramientas de {name} en las conversaciones.",
		"fr": "Connectez un compte pour utiliser les outils de {name} dans les conversations.",
		"de": "Verbinden Sie ein Konto, um die Werkzeuge von {name} in Unterhaltungen zu verwenden.",
		"ru": "Подключите аккаунт, чтобы использовать инструменты {name} в беседах.",
		"pt": "Conecte uma conta para usar as ferramentas de {name} nas conversas.",
	},
	"Detail.Disconnected": {
		"en": "Connect an account to use the tools of {name} in conversations.",
		"zh": "连接账号后，可以在对话中使用 {name} 的工具。",
		"ja": "アカウントを接続すると、会話の中で {name} のツールを使用できます。",
		"es": "Conecte una cuenta para usar las herramientas de {name} en las conversaciones.",
		"fr": "Connectez un compte pour utiliser les outils de {name} dans les conversations.",
		"de": "Verbinden Sie ein Konto, um die Werkzeuge von {name} in Unterhaltungen zu verwenden.",
		"ru": "Подключите аккаунт, чтобы использовать инструменты {name} в беседах.",
		"pt": "Conecte uma conta para usar as ferramentas de {name} nas conversas.",
	},
	"Detail.WaitingBrowser": {
		"en": "The authorization page of {name} is open. Confirm there, then come back here to see the result.",
		"zh": "已打开 {name} 的授权页面。确认授权后，回到这里查看结果。",
		"ja": "{name} の認可ページを開きました。そのページで確定したら、ここに戻って結果を確認してください。",
		"es": "La página de autorización de {name} está abierta. Confirme allí y luego vuelva aquí para ver el resultado.",
		"fr": "La page d’autorisation de {name} est ouverte. Confirmez sur cette page, puis revenez ici pour voir le résultat.",
		"de": "Die Autorisierungsseite von {name} ist geöffnet. Bestätigen Sie dort und kehren Sie dann hierher zurück, um das Ergebnis zu sehen.",
		"ru": "Страница авторизации {name} открыта. Подтвердите там, затем вернитесь сюда, чтобы увидеть результат.",
		"pt": "A página de autorização de {name} está aberta. Confirme lá e depois volte aqui para ver o resultado.",
	},
	"Detail.Authorizing": {
		"en": "Finishing authorization with {name}.",
		"zh": "正在与 {name} 完成授权。",
		"ja": "{name} での認可を完了しています。",
		"es": "Completando la autorización con {name}.",
		"fr": "Finalisation de l’autorisation avec {name}.",
		"de": "Die Autorisierung mit {name} wird abgeschlossen.",
		"ru": "Завершение авторизации в {name}.",
		"pt": "Concluindo a autorização com {name}.",
	},
	"Detail.Connecting": {
		"en": "Connecting to {name}.",
		"zh": "正在连接 {name}。",
		"ja": "{name} に接続しています。",
		"es": "Conectando con {name}.",
		"fr": "Connexion à {name} en cours.",
		"de": "Verbindung mit {name} wird hergestellt.",
		"ru": "Подключение к {name}.",
		"pt": "Conectando a {name}.",
	},
	"Detail.Connected": {
		"en": "Ask the agent to use the tools of {name} in a conversation.",
		"zh": "可以在对话中请 Agent 使用 {name} 的工具。",
		"ja": "会話の中でエージェントに {name} のツールの使用を依頼できます。",
		"es": "Pida al agente que use las herramientas de {name} en una conversación.",
		"fr": "Demandez à l’agent d’utiliser les outils de {name} dans une conversation.",
		"de": "Bitten Sie den Agenten, die Werkzeuge von {name} in einer Unterhaltung zu verwenden.",
		"ru": "Попросите агента использовать инструменты {name} в беседе.",
		"pt": "Peça ao agente que use as ferramentas de {name} em uma conversa.",
	},
	"Detail.Rejected": {
		"en": "{name} no longer accepts the current authorization. Connect again.",
		"zh": "{name} 不再接受当前授权，请重新连接。",
		"ja": "{name} は現在の認可を受け付けなくなりました。再度接続してください。",
		"es": "{name} ya no acepta la autorización actual. Vuelva a conectar.",
		"fr": "{name} n’accepte plus l’autorisation actuelle. Reconnectez-vous.",
		"de": "{name} akzeptiert die aktuelle Autorisierung nicht mehr. Verbinden Sie erneut.",
		"ru": "{name} больше не принимает текущую авторизацию. Подключитесь снова.",
		"pt": "{name} não aceita mais a autorização atual. Conecte novamente.",
	},
	"Detail.Scope": {
		"en": "The current authorization lacks permissions {name} requires. Confirm them when you connect again.",
		"zh": "当前授权缺少 {name} 要求的权限。重新连接时，请确认所需权限。",
		"ja": "現在の認可には、{name} が必要とする権限が不足しています。再度接続するときに、権限を確認してください。",
		"es": "A la autorización actual le faltan permisos que {name} requiere. Confírmelos cuando vuelva a conectar.",
		"fr": "L’autorisation actuelle ne dispose pas des permissions requises par {name}. Confirmez-les lors de la reconnexion.",
		"de": "Der aktuellen Autorisierung fehlen Berechtigungen, die {name} erfordert. Bestätigen Sie diese, wenn Sie erneut verbinden.",
		"ru": "Текущей авторизации не хватает разрешений, которые требует {name}. Подтвердите их при повторном подключении.",
		"pt": "A autorização atual não tem as permissões que {name} exige. Confirme-as ao conectar novamente.",
	},
	"SignOut.Title": {
		"en": "Sign out of {name}?",
		"zh": "退出 {name} 登录？",
		"ja": "{name} からサインアウトしますか？",
		"es": "¿Cerrar sesión en {name}?",
		"fr": "Se déconnecter de {name} ?",
		"de": "Von {name} abmelden?",
		"ru": "Выйти из {name}?",
		"pt": "Sair de {name}?",
	},
	"SignOut.Body": {
		"en": "This deletes the authorization of {name} that DSH saved, so conversations can no longer use its tools.",
		"zh": "将删除 DSH 保存的 {name} 授权，之后对话中无法使用它的工具。",
		"ja": "DSH が保存した {name} の認可を削除します。以後、会話の中でそのツールは使用できなくなります。",
		"es": "Se eliminará la autorización de {name} que guardó DSH, por lo que las conversaciones ya no podrán usar las herramientas de ese servidor.",
		"fr": "Cela supprime l’autorisation de {name} enregistrée par DSH : les conversations ne pourront plus utiliser ses outils.",
		"de": "Dadurch wird die von DSH gespeicherte Autorisierung für {name} gelöscht, sodass Unterhaltungen die Werkzeuge dieses Servers nicht mehr verwenden können.",
		"ru": "Сохранённая DSH авторизация {name} будет удалена, и беседы больше не смогут использовать инструменты этого сервера.",
		"pt": "Isso exclui a autorização de {name} salva pelo DSH, e as conversas não poderão mais usar as ferramentas desse servidor.",
	},
	"Notice.Connected": {
		"en": "{name} connected",
		"zh": "{name} 已连接",
		"ja": "{name} を接続しました",
		"es": "{name} conectado",
		"fr": "{name} connecté",
		"de": "{name} verbunden",
		"ru": "{name} подключён",
		"pt": "{name} conectado",
	},
	"Notice.SignedOut": {
		"en": "Signed out of {name}",
		"zh": "已退出 {name} 登录",
		"ja": "{name} からサインアウトしました",
		"es": "Sesión de {name} cerrada",
		"fr": "Déconnecté de {name}",
		"de": "Von {name} abgemeldet",
		"ru": "Выполнен выход из {name}",
		"pt": "Você saiu de {name}",
	},
}

// ServerCopy builds the copy of one configured server's account in every
// language this file carries; the Plugins page resolves it to the active language.
func ServerCopy(name string) mcpaccount.McpAccountCopy {
	text := func(field string) packagemanifest.LocalizedText {
		pairs := make([]string, 0, 2*len(copyLanguages))
		for _, language := range copyLanguages {
			pairs = append(pairs, language, strings.ReplaceAll(copyTemplates[field][language], "{name}", name))
		}
		return packagemanifest.Translations(pairs...)
	}
	var copy mcpaccount.McpAccountCopy
	copy.Title = text("Title")
	copy.Connect = text("Connect")
	copy.Activation.Title = text("Activation.Title")
	copy.Activation.Body = text("Activation.Body")
	copy.Detail.Disconnected = text("Detail.Disconnected")
	copy.Detail.WaitingBrowser = text("Detail.WaitingBrowser")
	copy.Detail.Authorizing = text("Detail.Authorizing")
	copy.Detail.Connecting = text("Detail.Connecting")
	copy.Detail.Connected = text("Detail.Connected")
	copy.Detail.Rejected = text("Detail.Rejected")
	copy.Detail.Scope = text("Detail.Scope")
	copy.SignOut.Title = text("SignOut.Title")
	copy.SignOut.Body = text("SignOut.Body")
	copy.Notice.Connected = text("Notice.Connected")
	copy.Notice.SignedOut = text("Notice.SignedOut")
	return copy
}
