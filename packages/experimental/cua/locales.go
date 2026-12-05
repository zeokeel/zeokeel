// Port of DSH packages/experimental/cua/src/locales.ts.
//
// Locale-owned application-access approval messages.

package cua

// accessMessages is one language's application-access messages.
type accessMessages struct {
	Question      string
	Detail        string
	SessionDetail string
	Approve       string
}

// applicationAccessMessages are the per-language dictionaries (DSH en, zh,
// ja, es, fr, de, ru, pt).
var applicationAccessMessages = map[string]accessMessages{
	"en": {Question: "Allow agent to control this application via computer use?", Detail: "Once allowed, the agent can view and operate this app. You can manage app permissions anytime in plugin settings.", SessionDetail: "Once allowed, the agent can view and operate this app for this session.", Approve: "Allow for this session"},
	"zh": {Question: "允许智能体自动操作此应用吗？", Detail: "允许后，智能体将能够查看并操作此应用。你可随时在插件设置中管理应用权限。", SessionDetail: "允许后，智能体将能在本会话内查看并操作此应用。", Approve: "本会话允许"},
	"ja": {Question: "エージェントが Computer Use でこのアプリを操作することを許可しますか？", Detail: "許可すると、エージェントはこのアプリの内容を確認して操作できます。アプリの権限はプラグイン設定からいつでも管理できます。", SessionDetail: "許可すると、エージェントはこのセッション中にこのアプリの内容を確認して操作できます。", Approve: "このセッションで許可"},
	"es": {Question: "¿Permitir que el agente controle esta aplicación mediante Computer Use?", Detail: "Si lo permites, el agente podrá ver y controlar esta aplicación. Puedes gestionar los permisos de las aplicaciones en cualquier momento en la configuración del complemento.", SessionDetail: "Si lo permites, el agente podrá ver y controlar esta aplicación durante esta sesión.", Approve: "Permitir durante esta sesión"},
	"fr": {Question: "Autoriser l’agent à contrôler cette application via Computer Use ?", Detail: "Une fois autorisé, l’agent peut consulter et utiliser cette application. Vous pouvez gérer les autorisations des applications à tout moment dans les paramètres du plugin.", SessionDetail: "Une fois autorisé, l’agent peut consulter et utiliser cette application pendant cette session.", Approve: "Autoriser pour cette session"},
	"de": {Question: "Darf der Agent diese Anwendung über Computer Use steuern?", Detail: "Nach der Freigabe kann der Agent diese App einsehen und bedienen. Sie können App-Berechtigungen jederzeit in den Plugin-Einstellungen verwalten.", SessionDetail: "Nach der Freigabe kann der Agent diese App für diese Sitzung einsehen und bedienen.", Approve: "Für diese Sitzung zulassen"},
	"ru": {Question: "Разрешить агенту управлять этим приложением через Computer Use?", Detail: "После разрешения агент сможет просматривать это приложение и управлять им. Управлять разрешениями приложений можно в любое время в настройках плагина.", SessionDetail: "После разрешения агент сможет просматривать это приложение и управлять им в этом сеансе.", Approve: "Разрешить для этого сеанса"},
	"pt": {Question: "Permitir que o agente controle este aplicativo via Computer Use?", Detail: "Depois de permitido, o agente poderá visualizar e operar este aplicativo. Você pode gerenciar as permissões de aplicativos a qualquer momento nas configurações do plugin.", SessionDetail: "Depois de permitido, o agente poderá visualizar e operar este aplicativo nesta sessão.", Approve: "Permitir nesta sessão"},
}

// displayLanguages is DSH's display key order.
var displayLanguages = []string{"en", "zh", "ja", "es", "fr", "de", "ru", "pt"}

func pick(field func(accessMessages) string) map[string]string {
	out := make(map[string]string, len(displayLanguages))
	for _, language := range displayLanguages {
		out[language] = field(applicationAccessMessages[language])
	}
	return out
}

// applicationAccessDisplay is the display translations resolved by the
// Client; wire choices stay unchanged.
var applicationAccessDisplay = accessDisplay{
	Question: pick(func(m accessMessages) string { return m.Question }),
	Detail:   pick(func(m accessMessages) string { return m.Detail }),
	Approve:  pick(func(m accessMessages) string { return m.Approve }),
}

// sessionApplicationAccessDisplay is the session-only display when
// persistent grants are unavailable.
var sessionApplicationAccessDisplay = accessDisplay{
	Question: applicationAccessDisplay.Question,
	Detail:   pick(func(m accessMessages) string { return m.SessionDetail }),
	Approve:  applicationAccessDisplay.Approve,
}

// accessDisplay is a localized question, detail and approval label.
type accessDisplay struct {
	Question map[string]string
	Detail   map[string]string
	Approve  map[string]string
}

// windowAccessQuestion: window consent never grants access to sibling
// windows or application launch.
var windowAccessQuestion = map[string]string{"en": "Allow computer use to read, capture and control this window?", "zh": "允许智能体读取、截图并操作此窗口吗？", "ja": "このウィンドウの読み取り、撮影、操作を許可しますか？", "es": "¿Permitir leer, capturar y controlar esta ventana?", "fr": "Autoriser la lecture, la capture et le contrôle de cette fenêtre ?", "de": "Lesen, Aufnehmen und Steuern dieses Fensters erlauben?", "ru": "Разрешить чтение, снимки и управление этим окном?", "pt": "Permitir ler, capturar e controlar esta janela?"}

// launchAccessQuestion: launch consent does not grant access to resulting
// windows.
var launchAccessQuestion = map[string]string{"en": "Allow computer use to launch this entry? Window access is requested separately.", "zh": "允许启动此项吗？窗口访问将单独请求授权。", "ja": "この項目の起動を許可しますか？ウィンドウへのアクセスは別途確認します。", "es": "¿Permitir iniciar esta entrada? El acceso a ventanas se solicita por separado.", "fr": "Autoriser le lancement de cette entrée ? L’accès aux fenêtres sera demandé séparément.", "de": "Diesen Eintrag starten? Fensterzugriff wird separat angefragt.", "ru": "Разрешить запуск? Доступ к окнам запрашивается отдельно.", "pt": "Permitir iniciar esta entrada? O acesso às janelas é solicitado separadamente."}
