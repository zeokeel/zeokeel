// Port of DSH packages/account/deepseek-account/src/index.ts.
//
// DeepSeek account service; browser approval never bypasses local
// cancellation.

package deepseekaccount

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.deepseekAccount`).
const ServiceName = "deepseekAccount"

// Namespace is the Remote namespace of the account service.
const Namespace = "account"

// Key resolves the account service.
var Key = cordis.NewServiceKey[*DeepSeekAccount](ServiceName)

var (
	// grantKey is the stored account grant.
	grantKey = credentials.MustCredentialKey("deepseek-account-platform", "default")
	// deviceKey is the stored device identity.
	deviceKey = credentials.MustCredentialKey("deepseek-account-platform", "device")
)

// GrantKey is the credential record holding the account grant.
func GrantKey() credentials.CredentialKey { return grantKey }

// DeviceKey is the credential record holding the device identity.
func DeviceKey() credentials.CredentialKey { return deviceKey }

// Config is the DSH deployment-specific platform and request deadlines schema.
var Config = schemastery.Object(
	schemastery.Field("platformOrigin", schemastery.String().Default("https://platform.deepseek.com")),
	schemastery.Field("harnessOrigin", schemastery.String().Default("https://harness.deepseek.com")),
	schemastery.Field("desktopPlatform", schemastery.Union(schemastery.Const("darwin"), schemastery.Const("win32"), schemastery.Const(nil)).Default(nil)),
	schemastery.Field("embeddedPageDist", schemastery.String().Default("")),
	schemastery.Field("inferenceOrigin", schemastery.String().Default("https://api.deepseek.com")),
	schemastery.Field("allowLoopbackHttp", schemastery.Boolean().Default(false)),
	schemastery.Field("rewriteBrowserOrigin", schemastery.Boolean().Default(false)),
	schemastery.Field("requestHeaders", schemastery.Dict(schemastery.String().Role("secret")).Default(map[string]any{})),
	schemastery.Field("accountRequestHeaders", schemastery.Dict(schemastery.String().Role("secret")).Default(map[string]any{})),
	schemastery.Field("requestTimeoutMs", schemastery.Number().Min(1).Max(120_000).Default(30_000)),
	schemastery.Field("balanceTimeoutMs", schemastery.Number().Min(1).Max(120_000).Default(30_000)),
	schemastery.Field("logoutMaxRetries", schemastery.Number().Min(0).Max(5).Step(1).Default(5)),
	schemastery.Field("logoutRetryDelayMs", schemastery.Number().Min(1).Max(60_000).Default(1_000)),
	schemastery.Field("attemptTimeoutMs", schemastery.Number().Min(1).Max(3_600_000).Default(600_000)),
)

// AccountConfig is the decoded Config.
type AccountConfig struct {
	// PlatformOrigin serves auth-api and browser pages.
	PlatformOrigin string `json:"platformOrigin"`
	// HarnessOrigin is the Harness API origin for account notifications.
	HarnessOrigin string `json:"harnessOrigin"`
	// DesktopPlatform is the native desktop identity ("darwin" / "win32");
	// nil identifies the client as web.
	DesktopPlatform *string `json:"desktopPlatform"`
	// EmbeddedPageDist is the optional frontend deployment selector.
	EmbeddedPageDist string `json:"embeddedPageDist"`
	// InferenceOrigin is the exact HTTP(S) origin allowed to receive account
	// tokens for inference and files.
	InferenceOrigin string `json:"inferenceOrigin"`
	// AllowLoopbackHTTP allows HTTP only on loopback for the development Mock.
	AllowLoopbackHTTP bool `json:"allowLoopbackHttp"`
	// RewriteBrowserOrigin maps authorization and completion pages to
	// PlatformOrigin for private development proxies.
	RewriteBrowserOrigin bool `json:"rewriteBrowserOrigin"`
	// RequestHeaders are Host-only headers for Platform and notification APIs.
	RequestHeaders map[string]string `json:"requestHeaders"`
	// AccountRequestHeaders override profile, balance, notification and
	// embedded Platform requests; Cookie pairs merge by name.
	AccountRequestHeaders map[string]string `json:"accountRequestHeaders"`
	RequestTimeoutMs      float64           `json:"requestTimeoutMs"`
	BalanceTimeoutMs      float64           `json:"balanceTimeoutMs"`
	LogoutMaxRetries      float64           `json:"logoutMaxRetries"`
	LogoutRetryDelayMs    float64           `json:"logoutRetryDelayMs"`
	AttemptTimeoutMs      float64           `json:"attemptTimeoutMs"`
}

// Plugin mounts the account service (DSH default export DeepSeekAccount).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject declares the required services (DSH `static inject`).
func (*Plugin) Inject() []string {
	return []string{credentials.ServiceName, authorization.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config AccountConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	account, err := New(ctx, config)
	if err != nil {
		return err
	}
	if err := account.init(); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, account); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, deepSeekAccountMethods...)
	return err
}

// lifetime is one AbortController.
type lifetime struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func newLifetime() *lifetime {
	ctx, cancel := context.WithCancel(context.Background())
	return &lifetime{ctx, cancel}
}

func (l *lifetime) aborted() bool { return l.ctx.Err() != nil }

// callbackSlot is the browser's held `/oauth/callback` response.
type callbackSlot struct {
	respond  chan func(http.ResponseWriter)
	finished chan struct{}
}

func (s *callbackSlot) write(respond func(http.ResponseWriter)) {
	select {
	case s.respond <- respond:
	default:
	}
}

type initialProfile struct {
	token string
	value ProfileOutcome
}

type attempt struct {
	locale        string
	clientHeaders map[string]string
	view          SignInAttemptView
	signal        context.Context
	abort         context.CancelFunc
	done          chan struct{}
	running       chan struct{}
	settled       bool
	origin        string
	loginSource   string

	disposeCallback *cordis.Disposer
	callback        *callbackSlot
	initialProfile  *initialProfile
	completionURL   string
}

type cachedProfile struct {
	token   string
	profile ProfileOutcome
}

type removal struct {
	done chan struct{}
	view AccountView
	err  error
}

type updateKind int

const (
	kindSnapshot updateKind = iota
	kindCredentialsChanged
	kindIdentity
)

type listener struct{ changed func(updateKind) }

// grant is the stored account grant payload `{version: 1, token, issuer}`.
type grant struct {
	Token  string
	Issuer string
}

// DeepSeekAccount is account login, credentials, and client-safe Remote
// operations (`ctx.deepseekAccount`, Remote namespace `account`).
type DeepSeekAccount struct {
	ctx                   cordis.Context
	origin                string
	harnessOrigin         string
	embeddedPageDist      string
	inferenceOrigin       string
	rewriteBrowserOrigin  bool
	platform              string
	requestHeaders        map[string]string
	accountRequestHeaders map[string]string
	requestTimeout        float64
	balanceTimeout        float64
	attemptTimeout        float64
	logoutPolicy          LogoutRetryPolicy
	logoutLifetime        *lifetime
	revocations           sync.WaitGroup

	mu                 sync.Mutex
	attempt            *attempt
	listeners          map[*listener]struct{}
	runningTaskReports map[*func() bool]struct{}
	lastProfile        *cachedProfile
	details            *lifetime
	signedOut          *lifetime
	closed             bool
	removing           *removal
}

// New builds the account service owned by ctx, registers its authorization
// flow and credential listener, and its disposal effect. Activation also
// runs init (DSH `Service.init`) before providing it.
func New(ctx cordis.Context, config AccountConfig) (*DeepSeekAccount, error) {
	a := &DeepSeekAccount{
		ctx:                ctx,
		embeddedPageDist:   config.EmbeddedPageDist,
		listeners:          map[*listener]struct{}{},
		runningTaskReports: map[*func() bool]struct{}{},
		logoutLifetime:     newLifetime(),
		details:            newLifetime(),
		signedOut:          newLifetime(),
	}
	var err error
	if a.origin, err = PlatformOrigin(config.PlatformOrigin, config.AllowLoopbackHTTP, "platformOrigin"); err != nil {
		return nil, err
	}
	if a.harnessOrigin, err = PlatformOrigin(config.HarnessOrigin, config.AllowLoopbackHTTP, "harnessOrigin"); err != nil {
		return nil, err
	}
	inference, err := parseURL(config.InferenceOrigin)
	if err != nil {
		return nil, err
	}
	if (inference.Scheme != "http" && inference.Scheme != "https") || urlHasCredentials(inference) ||
		urlPathname(inference) != "/" || inference.RawQuery != "" || urlHasHash(inference) {
		return nil, errors.New("account: inferenceOrigin must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	a.inferenceOrigin = urlOrigin(inference)
	a.rewriteBrowserOrigin = config.RewriteBrowserOrigin
	if config.DesktopPlatform != nil {
		a.platform = *config.DesktopPlatform
	}
	if a.requestHeaders, err = PlatformHeaders(config.RequestHeaders); err != nil {
		return nil, err
	}
	accountHeaders, err := PlatformHeaders(config.AccountRequestHeaders)
	if err != nil {
		return nil, err
	}
	a.accountRequestHeaders = cloneHeaders(a.requestHeaders)
	for name, value := range accountHeaders {
		a.accountRequestHeaders[name] = value
	}
	if cookie, ok := accountHeaders["cookie"]; ok {
		a.accountRequestHeaders["cookie"] = MergePlatformCookies(a.requestHeaders["cookie"], cookie)
	}
	a.requestTimeout = config.RequestTimeoutMs
	a.balanceTimeout = config.BalanceTimeoutMs
	a.attemptTimeout = config.AttemptTimeoutMs
	a.logoutPolicy = LogoutRetryPolicy{MaxRetries: int(config.LogoutMaxRetries), DelayMs: config.LogoutRetryDelayMs, RequestTimeoutMs: a.requestTimeout}

	authz, ok := cordis.Get(ctx, authorization.Key)
	if !ok {
		return nil, errors.New("account: the authorization service is not available")
	}
	if _, err := authz.RegisterFlow(ctx, authorization.AuthorizationFlow{
		Key: grantKey, Label: "DeepSeek", Methods: []authorization.AuthorizationMethod{{ID: "browser", Label: "DeepSeek"}},
		Run: a.runFlow,
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.On(credentials.EventRecordUpdated, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 || fmt.Sprint(args[0]) != string(grantKey) {
			return cordis.Continue()
		}
		a.invalidateDetails()
		a.changed(kindCredentialsChanged)
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("account: active attempt lifetime", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(a.close)}
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// close is the disposal of the active attempt lifetime.
func (a *DeepSeekAccount) close() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	a.logoutLifetime.cancel()
	a.invalidateDetails()
	a.mu.Lock()
	active := a.attempt
	if active != nil && active.view.Phase != PhaseCommitting {
		active.abort()
	}
	a.mu.Unlock()
	if active != nil {
		<-active.done
	}
	a.mu.Lock()
	removing := a.removing
	a.mu.Unlock()
	if removing != nil {
		<-removing.done
	}
	a.revocations.Wait()
	a.changed(kindSnapshot)
}

// init is DSH `[Service.init]`: a grant issued by another platform origin is
// discarded before the service becomes available.
func (a *DeepSeekAccount) init() error {
	store, err := a.store()
	if err != nil {
		return err
	}
	record, err := store.ReadRecord(grantKey)
	if err != nil {
		return err
	}
	if record == nil {
		return nil
	}
	if record.Kind != credentials.KindGrant {
		return NewPlatformAuthError(ErrorStorage)
	}
	parsed, ok := parseGrant(record.Payload)
	if !ok {
		return NewPlatformAuthError(ErrorStorage)
	}
	if parsed.Issuer == a.origin {
		return nil
	}
	return store.DeleteRecord(grantKey)
}

func (a *DeepSeekAccount) store() (credentials.CredentialProvider, error) {
	store, ok := cordis.Get(a.ctx, credentials.Key)
	if !ok || store == nil {
		return nil, NewPlatformAuthError(ErrorStorage)
	}
	return store, nil
}

func (a *DeepSeekAccount) readRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	store, err := a.store()
	if err != nil {
		return nil, err
	}
	return store.ReadRecord(key)
}

// plainJSON converts a record payload (including ordered objects) to JSON.
func plainJSON(value any) any {
	switch v := value.(type) {
	case *credentials.OrderedObject:
		if v == nil {
			return nil
		}
		return plainJSON(*v)
	case credentials.OrderedObject:
		out := map[string]any{}
		for _, field := range v.Fields {
			if _, seen := out[field.Key]; !seen {
				out[field.Key] = plainJSON(field.Value)
			}
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = plainJSON(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plainJSON(item)
		}
		return out
	}
	return value
}

func payloadFields(payload any) (map[string]json.RawMessage, bool) {
	encoded, err := json.Marshal(plainJSON(payload))
	if err != nil {
		return nil, false
	}
	return object(encoded)
}

// parseGrant is the zod `grant` schema `{version: 1, token: min(1), issuer: url}`.
func parseGrant(payload any) (grant, bool) {
	fields, ok := payloadFields(payload)
	if !ok {
		return grant{}, false
	}
	if version, ok := number(fields["version"]); !ok || version != 1 {
		return grant{}, false
	}
	token, ok := str(fields["token"])
	if !ok || token == "" {
		return grant{}, false
	}
	issuer, ok := str(fields["issuer"])
	if !ok || !isURL(issuer) {
		return grant{}, false
	}
	return grant{Token: token, Issuer: issuer}, true
}

// parseDevice is the zod `device` schema `{id: uuid}`.
func parseDevice(payload any) (string, bool) {
	fields, ok := payloadFields(payload)
	if !ok {
		return "", false
	}
	id, ok := str(fields["id"])
	if !ok || !uuidPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

func (a *DeepSeekAccount) links() AccountLinks {
	return AccountLinks{UsageURL: a.origin + "/usage", TopUpURL: a.origin + "/top_up"}
}

// GetState reads stored-account presence and the latest login attempt: a
// snapshot without credentials or PKCE secrets.
func (a *DeepSeekAccount) GetState() (AccountView, error) {
	record, err := a.readRecord(grantKey)
	if err != nil {
		return AccountView{}, err
	}
	if record != nil {
		if _, ok := parseGrant(record.Payload); record.Kind != credentials.KindGrant || !ok {
			return AccountView{}, NewPlatformAuthError(ErrorStorage)
		}
	}
	a.mu.Lock()
	var view *SignInAttemptView
	if a.attempt != nil {
		copied := a.attempt.view
		view = &copied
	}
	a.mu.Unlock()
	state := AccountView{Status: StatusSignedOut, Attempt: view, Links: a.links()}
	if record != nil {
		state.Status = StatusCredentialStored
	}
	// Credential removal can notify watchers before sign-out finishes
	// clearing the attempt.
	if record == nil && view != nil && view.Phase == PhaseSucceeded {
		state.Attempt = nil
	}
	return state, nil
}

func (a *DeepSeekAccount) currentDetails() *lifetime {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.details
}

// GetProfile queries the Platform profile independently of wallet balances.
// A ready result whose stable profile ID first becomes available or changes
// notifies identity-enabled watch consumers. Nil when signed out or the
// grant changed during the query.
func (a *DeepSeekAccount) GetProfile(client AccountClientMetadata) (*ProfileOutcome, error) {
	lifetime := a.currentDetails()
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil || lifetime.aborted() {
		return nil, err
	}
	result, err := a.getProfileDetail(a.detailHeaders(client), lifetime, stored)
	if err != nil {
		return nil, err
	}
	if a.currentDetails() != lifetime {
		return nil, nil
	}
	if result != nil {
		a.cacheProfile(stored.Token, *result)
	}
	if result == nil || result.Status != OutcomeFailed {
		return result, nil
	}
	// Only this same grant's last ready read may stand in for a failed refresh.
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastProfile != nil && a.lastProfile.token == stored.Token {
		cached := a.lastProfile.profile
		return &cached, nil
	}
	return result, nil
}

// GetBalance queries Platform recharge and bonus wallet balances
// independently of profile data. Nil when signed out or the grant changed
// during the query.
func (a *DeepSeekAccount) GetBalance(client AccountClientMetadata) (*BalanceOutcome, error) {
	lifetime := a.currentDetails()
	headers := a.detailHeaders(client)
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil || lifetime.aborted() {
		return nil, err
	}
	return getDetail(a, lifetime, stored, a.balanceTimeout, func(ctx context.Context) (BalanceOutcome, error) {
		return readBalanceDetail(ctx, a.origin, stored.Token, headers)
	})
}

func (a *DeepSeekAccount) getProfileDetail(headers map[string]string, lifetime *lifetime, stored *grant) (*ProfileOutcome, error) {
	a.mu.Lock()
	if at := a.attempt; at != nil && at.initialProfile != nil && at.initialProfile.token == stored.Token {
		initial := at.initialProfile.value
		at.initialProfile = nil
		a.mu.Unlock()
		return &initial, nil
	}
	a.mu.Unlock()
	return getDetail(a, lifetime, stored, a.requestTimeout, func(ctx context.Context) (ProfileOutcome, error) {
		return readProfileDetail(ctx, a.origin, stored.Token, headers)
	})
}

func getDetail[T any](a *DeepSeekAccount, lifetime *lifetime, stored *grant, timeoutMs float64, read func(context.Context) (T, error)) (*T, error) {
	ctx, cancel := withTimeout(lifetime.ctx, timeoutMs)
	details, err := read(ctx)
	cancel()
	if err == nil {
		if a.currentDetails() != lifetime {
			return nil, nil
		}
		return &details, nil
	}
	// readAccountDetail exposes only authenticated credential rejection failures.
	if a.currentDetails() == lifetime {
		if err := a.expireCredential(stored.Token, lifetime); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// GetNotifications queries unconsumed account notifications in server order
// without reading profile data. Nil when signed out or the grant changed.
func (a *DeepSeekAccount) GetNotifications(client AccountClientMetadata) (*AccountNotificationBatch, error) {
	lifetime := a.currentDetails()
	headers := a.detailHeaders(client)
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil {
		return nil, err
	}
	ctx, cancel := withTimeout(lifetime.ctx, a.requestTimeout)
	batch, err := readNotifications(ctx, a.harnessOrigin, stored.Token, headers)
	cancel()
	if err == nil {
		if a.currentDetails() != lifetime {
			return nil, nil
		}
		return &batch, nil
	}
	if a.currentDetails() != lifetime {
		return nil, nil
	}
	if IsAccountUnauthorized(err) {
		return nil, a.expireCredential(stored.Token, lifetime)
	}
	return nil, err
}

// GetNotificationContent queries localized content of a notification,
// including one already consumed, without changing consumption.
func (a *DeepSeekAccount) GetNotificationContent(id AccountNotificationID, client AccountClientMetadata) (*AccountNotification, error) {
	lifetime := a.currentDetails()
	headers := a.detailHeaders(client)
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil {
		return nil, err
	}
	ctx, cancel := withTimeout(lifetime.ctx, a.requestTimeout)
	content, err := readNotificationContent(ctx, a.harnessOrigin, stored.Token, id, headers)
	cancel()
	if err == nil {
		if a.currentDetails() != lifetime {
			return nil, nil
		}
		return &content, nil
	}
	if a.currentDetails() != lifetime {
		return nil, nil
	}
	if IsAccountUnauthorized(err) {
		return nil, a.expireCredential(stored.Token, lifetime)
	}
	return nil, err
}

// ReportNotificationEvent reports a notification interaction; the backend
// decides consumption. True once the server accepts the event; false if
// signed out or credentials changed during the call.
func (a *DeepSeekAccount) ReportNotificationEvent(id AccountNotificationID, event AccountNotificationEvent, client AccountClientMetadata) (bool, error) {
	lifetime := a.currentDetails()
	headers := a.detailHeaders(client)
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil {
		return false, err
	}
	ctx, cancel := withTimeout(lifetime.ctx, a.requestTimeout)
	err = sendNotificationEvent(ctx, a.harnessOrigin, stored.Token, id, event, headers)
	cancel()
	if err == nil {
		return a.currentDetails() == lifetime, nil
	}
	if a.currentDetails() != lifetime {
		return false, nil
	}
	if IsAccountUnauthorized(err) {
		return false, a.expireCredential(stored.Token, lifetime)
	}
	return false, err
}

// cacheProfile caches one ready profile against the grant token it was read
// with; a stable ID that first appears or changes notifies identity-enabled
// watch consumers.
func (a *DeepSeekAccount) cacheProfile(token string, profile ProfileOutcome) {
	if profile.Status != OutcomeReady || profile.Value == nil {
		return
	}
	idOf := func(p *ProfileOutcome) string {
		if p == nil || p.Value == nil || p.Value.ID == nil {
			return ""
		}
		return *p.Value.ID
	}
	a.mu.Lock()
	previous := ""
	if a.lastProfile != nil {
		previous = idOf(&a.lastProfile.profile)
	}
	a.lastProfile = &cachedProfile{token: token, profile: profile}
	a.mu.Unlock()
	if previous != idOf(&profile) {
		a.changed(kindIdentity)
	}
}

// detailHeaders: deployment account headers plus the client identity
// headers derived from one call's metadata.
func (a *DeepSeekAccount) detailHeaders(client AccountClientMetadata) map[string]string {
	headers := cloneHeaders(a.accountRequestHeaders)
	for name, value := range PlatformClientHeaders(a.platform, client) {
		headers[name] = value
	}
	return headers
}

// rejectToken removes an inference-rejected token only while it still
// matches the stored login.
func (a *DeepSeekAccount) rejectToken(token string) error {
	lifetime := a.currentDetails()
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil {
		return err
	}
	if stored == nil || stored.Token != token || a.currentDetails() != lifetime {
		return nil
	}
	return a.expireCredential(token, lifetime)
}

// removal runs body as the one shared removal (DSH `this.removing ??=`).
func (a *DeepSeekAccount) removal(body func() (AccountView, error)) (AccountView, error) {
	a.mu.Lock()
	if current := a.removing; current != nil {
		a.mu.Unlock()
		<-current.done
		return current.view, current.err
	}
	current := &removal{done: make(chan struct{})}
	a.removing = current
	a.mu.Unlock()
	current.view, current.err = body()
	a.mu.Lock()
	a.removing = nil
	a.mu.Unlock()
	close(current.done)
	return current.view, current.err
}

func (a *DeepSeekAccount) awaitRemoving() {
	a.mu.Lock()
	current := a.removing
	a.mu.Unlock()
	if current != nil {
		<-current.done
	}
}

func (a *DeepSeekAccount) expireCredential(token string, lifetime *lifetime) error {
	_, err := a.removal(func() (AccountView, error) {
		a.mu.Lock()
		at := a.attempt
		a.mu.Unlock()
		if at != nil {
			if _, err := a.CancelSignIn(at.view.ID); err != nil {
				return AccountView{}, err
			}
		}
		record, err := a.readRecord(grantKey)
		if err != nil {
			return AccountView{}, err
		}
		a.mu.Lock()
		stale := a.closed || a.details != lifetime
		a.mu.Unlock()
		if stale || record == nil || record.Kind != credentials.KindGrant {
			return a.GetState()
		}
		current, ok := parseGrant(record.Payload)
		if !ok {
			return AccountView{}, NewPlatformAuthError(ErrorStorage)
		}
		if current.Token != token || current.Issuer != a.origin {
			return a.GetState()
		}
		store, err := a.store()
		if err != nil {
			return AccountView{}, err
		}
		if err := store.DeleteRecord(grantKey); err != nil {
			return AccountView{}, err
		}
		a.ctx.Emit(EventSessionExpired)
		a.mu.Lock()
		a.attempt = nil
		a.mu.Unlock()
		a.publishSignedOut()
		a.changed(kindSnapshot)
		return a.GetState()
	})
	return err
}

// DeviceIdentity is the existing login identity without credentials.
type DeviceIdentity struct {
	DeviceID  string
	UserID    *AccountUserID
	OsVersion string
}

// GetDeviceIdentity reads the existing login identity without creating a
// device or returning credentials.
func (a *DeepSeekAccount) GetDeviceIdentity() (DeviceIdentity, error) {
	record, err := a.readRecord(deviceKey)
	if err != nil {
		return DeviceIdentity{}, err
	}
	session, err := a.GetPlatformSession()
	if err != nil {
		return DeviceIdentity{}, err
	}
	identity := DeviceIdentity{OsVersion: deviceOsVersion()}
	if record != nil && record.Kind == credentials.KindGrant {
		if id, ok := parseDevice(record.Payload); ok {
			identity.DeviceID = id
		}
	}
	if session != nil && session.UserID != nil {
		identity.UserID = session.UserID
	}
	return identity, nil
}

// GetPlatformSession reads credentials for the configured embedded-page
// origin, paired with the account ID from the last successful profile read;
// no profile request is made. Nil while signed out or when the credential
// changed during the read.
func (a *DeepSeekAccount) GetPlatformSession() (*PlatformSession, error) {
	lifetime := a.currentDetails()
	stored, err := a.readCurrentGrant(lifetime)
	if err != nil || stored == nil || lifetime.aborted() {
		return nil, err
	}
	session := &PlatformSession{Origin: a.origin, Token: stored.Token, EmbeddedPageDist: a.embeddedPageDist,
		RequestHeaders: cloneHeaders(a.accountRequestHeaders)}
	a.mu.Lock()
	if a.lastProfile != nil && a.lastProfile.token == stored.Token && a.lastProfile.profile.Value != nil {
		if id := a.lastProfile.profile.Value.ID; id != nil && *id != "" {
			value := *id
			session.UserID = &value
		}
	}
	a.mu.Unlock()
	return session, nil
}

func (a *DeepSeekAccount) readCurrentGrant(lifetime *lifetime) (*grant, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, nil
	}
	record, err := a.readRecord(grantKey)
	if err != nil {
		return nil, err
	}
	if record == nil || lifetime.aborted() {
		return nil, nil
	}
	if record.Kind != credentials.KindGrant {
		return nil, NewPlatformAuthError(ErrorStorage)
	}
	parsed, ok := parseGrant(record.Payload)
	if !ok {
		return nil, NewPlatformAuthError(ErrorStorage)
	}
	// A private origin override must never forward a grant issued by another
	// environment.
	if parsed.Issuer != a.origin {
		return nil, NewPlatformAuthError(ErrorProtocol)
	}
	return &parsed, nil
}

// resolveToken resolves a credential only for the inference origin allowed
// by the provider; "" for other origins or a signed-out account.
func (a *DeepSeekAccount) resolveToken(target string) (string, error) {
	a.mu.Lock()
	unavailable := a.closed || a.removing != nil
	a.mu.Unlock()
	if unavailable {
		return "", nil
	}
	destination, err := parseURL(target)
	if err != nil {
		return "", err
	}
	if urlOrigin(destination) != a.inferenceOrigin || urlHasCredentials(destination) {
		return "", nil
	}
	record, err := a.readRecord(grantKey)
	if err != nil || record == nil {
		return "", err
	}
	if record.Kind != credentials.KindGrant {
		return "", NewPlatformAuthError(ErrorStorage)
	}
	result, ok := parseGrant(record.Payload)
	if !ok {
		return "", NewPlatformAuthError(ErrorStorage)
	}
	// Development grants cannot authenticate production model or file requests.
	issuer, err := parseURL(result.Issuer)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(result.Token, "dsh_mock_") {
		return "", nil
	}
	if a.inferenceOrigin == "https://api.deepseek.com" {
		if isLoopbackName(urlHostname(issuer)) {
			return "", nil
		}
	} else if urlOrigin(issuer) != a.origin {
		return "", nil
	}
	return result.Token, nil
}

// ResolveRequestCredential releases the account credential for one request
// to target as the request carries it, together with its invalidation and
// the signal this service aborts when it signs out of that credential.
// Host-only. Nil for other origins or a signed-out account.
func (a *DeepSeekAccount) ResolveRequestCredential(target string) (*AccountRequestCredential, error) {
	// Captured before the token is read, so a sign-out that completes during
	// the read aborts this credential's signal.
	a.mu.Lock()
	revoked := a.signedOut.ctx
	a.mu.Unlock()
	token, err := a.resolveToken(target)
	if err != nil || token == "" {
		return nil, err
	}
	// The destination answers after a reload may have replaced this
	// instance, so the rejection runs on the account service mounted at that
	// time; without one, the grant stays for the next mounted service.
	ctx := a.ctx
	return &AccountRequestCredential{
		Headers: map[string]string{AccountTokenHeader: token},
		Revoked: revoked,
		Reject: func() {
			if live, ok := cordis.Get(ctx, Key); ok && live != nil {
				// The destination's rejection is the failure to report; the
				// next rejection retries.
				_ = live.rejectToken(token)
			}
		},
	}, nil
}

func isActivePhase(phase string) bool {
	switch phase {
	case PhaseInitializing, PhaseWaitingBrowser, PhaseExchanging, PhaseCommitting:
		return true
	}
	return false
}

// rejectingInteraction is the sign-in attempt's interaction surface: notices
// are dropped and prompts are refused.
type rejectingInteraction struct{}

func (rejectingInteraction) Notify(authorization.AuthorizationNotice) {}

func (rejectingInteraction) Prompt(authorization.AuthorizationPrompt) (string, error) {
	return "", NewPlatformAuthError(ErrorProtocol)
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randomBase64URL(size int) string {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// StartSignIn joins an active attempt or starts browser authorization. A new
// attempt captures client; joining retains the original attempt's identity.
// callbackOrigin is the browser-accessible loopback HTTP origin, including
// any SSH local port; loginSource is the initiating UI ("web" | "desktop").
// It returns the initial snapshot without waiting for browser approval.
func (a *DeepSeekAccount) StartSignIn(client AccountClientMetadata, callbackOrigin, loginSource string) (AccountView, error) {
	a.awaitRemoving()
	origin, err := LoginOrigin(callbackOrigin)
	if err != nil {
		return AccountView{}, err
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return AccountView{}, NewPlatformAuthError(ErrorProtocol)
	}
	previous := a.attempt
	a.mu.Unlock()
	if previous != nil && isActivePhaseLocked(a, previous) {
		return a.GetState()
	}
	if previous != nil {
		<-previous.done
	}
	signal, abort := context.WithCancel(context.Background())
	running := make(chan struct{})
	close(running)
	at := &attempt{
		origin: origin, loginSource: loginSource,
		locale:        PlatformWireLocale(client.Locale),
		clientHeaders: PlatformClientHeaders(a.platform, client),
		view:          SignInAttemptView{ID: randomUUID(), Phase: PhaseInitializing},
		signal:        signal, abort: abort, done: make(chan struct{}), running: running,
	}
	a.mu.Lock()
	// Disposal can close the provider while the previous attempt settles.
	if a.closed {
		a.mu.Unlock()
		abort()
		return AccountView{}, NewPlatformAuthError(ErrorProtocol)
	}
	if a.attempt != previous {
		a.mu.Unlock()
		abort()
		return a.GetState()
	}
	a.attempt = at
	a.mu.Unlock()
	authz, ok := cordis.Get(a.ctx, authorization.Key)
	go a.begin(at, authz, ok)
	a.changed(kindSnapshot)
	return a.GetState()
}

func isActivePhaseLocked(a *DeepSeekAccount, at *attempt) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return isActivePhase(at.view.Phase)
}

// begin runs the attempt through the authorization seam and settles the
// browser callback (DSH `attempt.done`).
func (a *DeepSeekAccount) begin(at *attempt, authz *authorization.AuthorizationService, available bool) {
	defer close(at.done)
	var outcome authorization.AuthorizationOutcome
	err := errors.New("account: the authorization service is not available")
	if available {
		outcome, err = authz.Begin(authorization.AuthorizationRequest{Key: grantKey, Signal: at.signal, Interaction: rejectingInteraction{}})
	}
	if err == nil {
		authorized := outcome.Status == authorization.StatusAuthorized
		phase := PhaseCancelled
		if authorized {
			phase = PhaseSucceeded
		}
		a.update(at, func(view *SignInAttemptView) { view.Phase = phase })
		a.mu.Lock()
		callback, completion := at.callback, at.completionURL
		a.mu.Unlock()
		if callback != nil {
			if authorized && completion != "" {
				callback.write(func(w http.ResponseWriter) {
					w.Header().Set("location", completion)
					w.Header().Set("cache-control", "no-store")
					w.WriteHeader(http.StatusFound)
				})
			} else {
				callback.write(func(w http.ResponseWriter) {
					w.Header().Set("cache-control", "no-store")
					w.WriteHeader(http.StatusNoContent)
				})
			}
		}
	} else {
		code, ok := platformAuthCode(err)
		if !ok {
			code = ErrorProtocol
		}
		reportError("[deepseek-account] sign-in failed", map[string]any{"errorCode": code})
		phase := PhaseFailed
		if code == ErrorExpired {
			phase = PhaseExpired
		}
		a.update(at, func(view *SignInAttemptView) { view.Phase, view.ErrorCode = phase, code })
		a.finishFailedCallback(at)
	}
	// begin() may report cancellation before the HTTP work observes its signal.
	a.mu.Lock()
	at.settled = true
	running := at.running
	a.mu.Unlock()
	<-running
	a.mu.Lock()
	callback, dispose := at.callback, at.disposeCallback
	a.mu.Unlock()
	if callback != nil {
		<-callback.finished
	}
	if dispose != nil {
		dispose.Dispose()
	}
}

// CancelSignIn cancels only the named attempt; committing attempts settle
// before returning.
func (a *DeepSeekAccount) CancelSignIn(attemptID SignInAttemptID) (AccountView, error) {
	a.mu.Lock()
	at := a.attempt
	if at == nil || at.view.ID != attemptID {
		a.mu.Unlock()
		return a.GetState()
	}
	committing := at.view.Phase == PhaseCommitting
	if !committing {
		at.abort()
	}
	a.mu.Unlock()
	if !committing {
		if authz, ok := cordis.Get(a.ctx, authorization.Key); ok {
			authz.Cancel(grantKey)
		}
	}
	<-at.done
	return a.GetState()
}

// SignOut removes the local grant while retaining API keys; the provider
// revokes it in the background with the client identity captured here.
// Remote failures never restore the grant.
func (a *DeepSeekAccount) SignOut(client AccountClientMetadata) (AccountView, error) {
	return a.removal(func() (AccountView, error) {
		a.mu.Lock()
		closed, at := a.closed, a.attempt
		a.mu.Unlock()
		if closed {
			return AccountView{}, NewPlatformAuthError(ErrorProtocol)
		}
		if at != nil {
			if _, err := a.CancelSignIn(at.view.ID); err != nil {
				return AccountView{}, err
			}
		}
		record, err := a.readRecord(grantKey)
		if err != nil {
			return AccountView{}, err
		}
		if record != nil {
			if record.Kind != credentials.KindGrant {
				return AccountView{}, NewPlatformAuthError(ErrorStorage)
			}
			parsed, ok := parseGrant(record.Payload)
			if !ok {
				return AccountView{}, NewPlatformAuthError(ErrorStorage)
			}
			if parsed.Issuer != a.origin {
				return AccountView{}, NewPlatformAuthError(ErrorProtocol)
			}
			store, err := a.store()
			if err != nil {
				return AccountView{}, err
			}
			if err := store.DeleteRecord(grantKey); err != nil {
				return AccountView{}, err
			}
			a.revoke(parsed.Token, PlatformClientHeaders(a.platform, client))
		}
		a.mu.Lock()
		a.attempt = nil
		a.mu.Unlock()
		a.publishSignedOut()
		a.changed(kindSnapshot)
		return a.GetState()
	})
}

// RegisterRunningTaskReport registers a report of running work that signing
// out would interrupt; it returns the disposer removing the report.
func (a *DeepSeekAccount) RegisterRunningTaskReport(report func() bool) func() {
	key := &report
	a.mu.Lock()
	a.runningTaskReports[key] = struct{}{}
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		delete(a.runningTaskReports, key)
		a.mu.Unlock()
	}
}

// HasRunningAccountTasks reports whether a registered report says a running
// task uses the account; false without reports.
func (a *DeepSeekAccount) HasRunningAccountTasks() bool {
	a.mu.Lock()
	reports := make([]func() bool, 0, len(a.runningTaskReports))
	for report := range a.runningTaskReports {
		reports = append(reports, *report)
	}
	a.mu.Unlock()
	for _, report := range reports {
		if report() {
			return true
		}
	}
	return false
}

// WatchExpiry yields live credential expiry notifications without replay
// until ctx ends or the provider is disposed.
func (a *DeepSeekAccount) WatchExpiry(ctx context.Context, yield func(string) error) error {
	var mu sync.Mutex
	pending := 0
	wake := make(chan struct{}, 1)
	stop, err := a.ctx.On(EventSessionExpired, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		pending++
		mu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
		return cordis.Continue()
	})
	if err != nil {
		return err
	}
	defer stop.Dispose()
	for ctx.Err() == nil && !a.logoutLifetime.aborted() {
		mu.Lock()
		ready := pending > 0
		if ready {
			pending--
		}
		mu.Unlock()
		if ready {
			if err := yield("session-expired"); err != nil {
				return nil
			}
			continue
		}
		select {
		case <-wake:
		case <-ctx.Done():
		case <-a.logoutLifetime.ctx.Done():
		}
	}
	return nil
}

// Watch yields ordered updates including a complete initial snapshot until
// ctx ends or the provider is disposed; ending it never cancels login.
// includeIdentityChanges also notifies when the cached Platform identity
// changes. Credential changes take priority when updates coalesce.
func (a *DeepSeekAccount) Watch(ctx context.Context, includeIdentityChanges bool, yield func(AccountUpdate) error) error {
	var mu sync.Mutex
	pending, hasPending := UpdateSnapshot, true
	wake := make(chan struct{}, 1)
	entry := &listener{changed: func(kind updateKind) {
		if kind == kindIdentity && !includeIdentityChanges {
			return
		}
		mu.Lock()
		if kind == kindCredentialsChanged || !hasPending {
			pending, hasPending = UpdateSnapshot, true
			if kind == kindCredentialsChanged {
				pending = UpdateCredentialsChanged
			}
		}
		mu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
	}}
	a.mu.Lock()
	a.listeners[entry] = struct{}{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.listeners, entry)
		a.mu.Unlock()
	}()
	isClosed := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.closed
	}
	for !isClosed() && ctx.Err() == nil {
		mu.Lock()
		kind, ready := pending, hasPending
		hasPending = false
		mu.Unlock()
		if ready {
			lifetime := a.currentDetails()
			state, err := a.GetState()
			if err != nil {
				return err
			}
			// A credential write during the read owns the next event and its
			// replacement state.
			if lifetime != a.currentDetails() || ctx.Err() != nil || isClosed() {
				continue
			}
			if err := yield(AccountUpdate{Type: kind, State: state}); err != nil {
				return nil
			}
			continue
		}
		select {
		case <-wake:
		case <-ctx.Done():
		}
	}
	return nil
}

func (a *DeepSeekAccount) revoke(token string, headers map[string]string) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return
	}
	all := cloneHeaders(a.requestHeaders)
	for name, value := range headers {
		all[name] = value
	}
	a.revocations.Add(1)
	go func() {
		defer a.revocations.Done()
		revokeAccount(a.logoutLifetime.ctx, a.origin, token, a.logoutPolicy, all)
	}()
}

// publishSignedOut announces a completed sign-out. Listeners run first, so a
// turn they cancel records that cause before the requests still carrying the
// signed-out token end.
func (a *DeepSeekAccount) publishSignedOut() {
	a.mu.Lock()
	signedOut := a.signedOut
	a.signedOut = newLifetime()
	a.mu.Unlock()
	defer signedOut.cancel()
	a.ctx.Emit(EventSignedOut)
}

func (a *DeepSeekAccount) invalidateDetails() {
	a.mu.Lock()
	a.lastProfile = nil
	previous := a.details
	a.details = newLifetime()
	a.mu.Unlock()
	previous.cancel()
}

func (a *DeepSeekAccount) changed(kind updateKind) {
	a.mu.Lock()
	listeners := make([]*listener, 0, len(a.listeners))
	for entry := range a.listeners {
		listeners = append(listeners, entry)
	}
	a.mu.Unlock()
	for _, entry := range listeners {
		entry.changed(kind)
	}
}

func (a *DeepSeekAccount) update(at *attempt, change func(view *SignInAttemptView)) {
	a.mu.Lock()
	at.view.AuthorizeURL = ""
	change(&at.view)
	a.mu.Unlock()
	a.changed(kindSnapshot)
}

// runFlow is the registered authorization flow's run.
func (a *DeepSeekAccount) runFlow(session authorization.AuthorizationSession) error {
	a.mu.Lock()
	at := a.attempt
	if at == nil || at.settled {
		a.mu.Unlock()
		return NewPlatformAuthError(ErrorProtocol)
	}
	running := make(chan struct{})
	at.running = running
	a.mu.Unlock()
	defer close(running)
	return a.run(session, at)
}

type initialization struct {
	AuthorizeURL string
	AuthorizeID  string
	ExpiresIn    float64
}

type exchangeResult struct {
	Token         string
	AuthorizedURL string
	User          json.RawMessage
}

var tokenPattern = func(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] < 0x21 || token[i] > 0x7e {
			return false
		}
	}
	return true
}

func receivedType(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	switch {
	case trimmed == "":
		return "undefined"
	case trimmed == "null":
		return "null"
	case trimmed[0] == '[':
		return "array"
	case trimmed[0] == '{':
		return "object"
	case trimmed[0] == '"':
		return "string"
	case trimmed == "true" || trimmed == "false":
		return "boolean"
	}
	return "number"
}

type payloadIssue struct {
	Path         []any  `json:"path"`
	Code         string `json:"code"`
	ReceivedType string `json:"receivedType"`
}

func parseInitialization(raw json.RawMessage) (initialization, []payloadIssue) {
	fields, ok := object(raw)
	if !ok {
		return initialization{}, []payloadIssue{{Path: []any{}, Code: "invalid_type", ReceivedType: receivedType(raw)}}
	}
	var out initialization
	var issues []payloadIssue
	if out.AuthorizeURL, ok = str(fields["authorize_url"]); !ok || !isURL(out.AuthorizeURL) {
		code := "invalid_type"
		if ok {
			code = "invalid_format"
		}
		issues = append(issues, payloadIssue{Path: []any{"authorize_url"}, Code: code, ReceivedType: receivedType(fields["authorize_url"])})
	}
	if out.AuthorizeID, ok = str(fields["authorize_id"]); !ok || out.AuthorizeID == "" {
		code := "invalid_type"
		if ok {
			code = "too_small"
		}
		issues = append(issues, payloadIssue{Path: []any{"authorize_id"}, Code: code, ReceivedType: receivedType(fields["authorize_id"])})
	}
	if out.ExpiresIn, ok = number(fields["expires_in"]); !ok || out.ExpiresIn <= 0 {
		code := "invalid_type"
		if ok {
			code = "too_small"
		}
		issues = append(issues, payloadIssue{Path: []any{"expires_in"}, Code: code, ReceivedType: receivedType(fields["expires_in"])})
	}
	return out, issues
}

func parseExchange(raw json.RawMessage) (exchangeResult, []payloadIssue) {
	fields, ok := object(raw)
	if !ok {
		return exchangeResult{}, []payloadIssue{{Path: []any{}, Code: "invalid_type", ReceivedType: receivedType(raw)}}
	}
	var out exchangeResult
	var issues []payloadIssue
	if out.Token, ok = str(fields["token"]); !ok || !tokenPattern(out.Token) {
		code := "invalid_type"
		if ok {
			code = "invalid_format"
		}
		issues = append(issues, payloadIssue{Path: []any{"token"}, Code: code, ReceivedType: receivedType(fields["token"])})
	}
	if out.AuthorizedURL, ok = str(fields["authorized_url"]); !ok || !isURL(out.AuthorizedURL) {
		code := "invalid_type"
		if ok {
			code = "invalid_format"
		}
		issues = append(issues, payloadIssue{Path: []any{"authorized_url"}, Code: code, ReceivedType: receivedType(fields["authorized_url"])})
	}
	out.User = fields["user"]
	return out, issues
}

func rejectPayload(stage string, issues []payloadIssue) error {
	reportError("[deepseek-account] payload rejected", map[string]any{"stage": stage, "issues": issues})
	return NewPlatformAuthError(ErrorProtocol)
}

// run is one authorization attempt: PKCE initialization, the browser
// callback, the code exchange and the grant commit.
func (a *DeepSeekAccount) run(session authorization.AuthorizationSession, at *attempt) (failure error) {
	if _, ok := cordis.Get(a.ctx, webserver.Key); !ok {
		return NewPlatformAuthError(ErrorProtocol)
	}
	callbackOrigin, err := parseURL(at.origin)
	if err != nil {
		return NewPlatformAuthError(ErrorProtocol)
	}
	verifier := randomBase64URL(32)
	state := randomBase64URL(32)
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	authorizeID := ""
	codes := make(chan string, 1)
	expired := errors.New("account: expired")
	signal, abortSignal := context.WithCancelCause(session.Signal())
	defer abortSignal(nil)
	var deadlineMu sync.Mutex
	deadlineAborted := false
	abortDeadline := func() {
		deadlineMu.Lock()
		deadlineAborted = true
		deadlineMu.Unlock()
		abortSignal(expired)
	}
	isDeadline := func() bool {
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		return deadlineAborted
	}
	expiresAt := time.Now().Add(msDuration(a.attemptTimeout))
	timer := time.AfterFunc(msDuration(a.attemptTimeout), abortDeadline)
	timerMu := sync.Mutex{}
	stopTimer := func() {
		timerMu.Lock()
		timer.Stop()
		timerMu.Unlock()
	}
	defer func() {
		if failure != nil && isDeadline() {
			failure = NewPlatformAuthError(ErrorExpired)
		}
		if signal.Err() != nil && authorizeID != "" {
			a.cancelRequest(authorizeID, verifier, at.clientHeaders)
		}
		stopTimer()
	}()
	disposer, err := webserver.OnRequest(a.ctx, func(w http.ResponseWriter, r *http.Request, next func() error) error {
		received, err := parseURL("http://" + r.Host)
		if err != nil || urlHref(received) != urlHref(callbackOrigin) {
			return next()
		}
		target, err := callbackOrigin.Parse(r.RequestURI)
		if err != nil {
			w.Header().Set("cache-control", "no-store")
			w.WriteHeader(http.StatusBadRequest)
			return nil
		}
		if urlOrigin(target) != urlOrigin(callbackOrigin) || urlPathname(target) != "/oauth/callback" {
			return next()
		}
		query := parseSearchParams(target.RawQuery)
		receivedCode, _ := query.get("code")
		receivedState, _ := query.get("state")
		validState := len(receivedState) == len(state) && subtle.ConstantTimeCompare([]byte(receivedState), []byte(state)) == 1
		if r.Method != http.MethodGet || !validState || receivedCode == "" || query.count("state") != 1 || query.count("code") != 1 {
			w.Header().Set("cache-control", "no-store")
			w.WriteHeader(http.StatusBadRequest)
			return nil
		}
		a.mu.Lock()
		if signal.Err() != nil || at.callback != nil || at.view.Phase != PhaseWaitingBrowser {
			a.mu.Unlock()
			w.Header().Set("cache-control", "no-store")
			w.WriteHeader(http.StatusGone)
			return nil
		}
		slot := &callbackSlot{respond: make(chan func(http.ResponseWriter), 1), finished: make(chan struct{})}
		at.callback = slot
		a.mu.Unlock()
		codes <- receivedCode
		defer close(slot.finished)
		select {
		case respond := <-slot.respond:
			respond(w)
		case <-r.Context().Done():
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.mu.Lock()
	at.disposeCallback = disposer
	a.mu.Unlock()
	if signal.Err() != nil {
		return NewPlatformAuthError(ErrorExpired)
	}
	redirectURI := at.origin + "/oauth/callback"
	raw, err := a.request(signal, "auth_init", struct {
		CodeChallenge       string `json:"code_challenge"`
		CodeChallengeMethod string `json:"code_challenge_method"`
		State               string `json:"state"`
		RedirectURI         string `json:"redirect_uri"`
		Locale              string `json:"locale"`
		LoginSource         string `json:"login_source"`
	}{challenge, "S256", state, redirectURI, at.locale, at.loginSource}, at.clientHeaders)
	if err != nil {
		return err
	}
	init, issues := parseInitialization(raw)
	if issues != nil {
		return rejectPayload("auth_init", issues)
	}
	authorizeURL, err := BrowserURL(init.AuthorizeURL, a.origin, "/dsh/authorize", a.rewriteBrowserOrigin)
	if err != nil {
		return err
	}
	authorizeID = init.AuthorizeID
	if signal.Err() != nil {
		return NewPlatformAuthError(ErrorExpired)
	}
	now := time.Now()
	if serverExpiry := now.Add(msDuration(init.ExpiresIn * 1000)); serverExpiry.Before(expiresAt) {
		expiresAt = serverExpiry
	}
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		abortDeadline()
		return NewPlatformAuthError(ErrorExpired)
	}
	timerMu.Lock()
	timer.Stop()
	timer = time.AfterFunc(remaining, abortDeadline)
	timerMu.Unlock()
	expiresAtMs := expiresAt.UnixMilli()
	a.update(at, func(view *SignInAttemptView) {
		view.Phase, view.AuthorizeURL, view.ExpiresAt = PhaseWaitingBrowser, authorizeURL, &expiresAtMs
	})
	var receivedCode string
	select {
	case receivedCode = <-codes:
	case <-signal.Done():
		return NewPlatformAuthError(ErrorExpired)
	}
	if signal.Err() != nil {
		return NewPlatformAuthError(ErrorExpired)
	}
	a.update(at, func(view *SignInAttemptView) { view.Phase = PhaseExchanging })
	store, err := a.store()
	if err != nil {
		return err
	}
	deviceRecord, err := store.ModifyRecord(deviceKey, func(current *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		if current != nil {
			return nil, nil
		}
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: &credentials.OrderedObject{Fields: []credentials.OrderedField{{Key: "id", Value: randomUUID()}}}}, nil
	})
	if err != nil {
		return err
	}
	if deviceRecord == nil || deviceRecord.Kind != credentials.KindGrant {
		return NewPlatformAuthError(ErrorStorage)
	}
	deviceID, ok := parseDevice(deviceRecord.Payload)
	if !ok {
		return errors.New("account: invalid device record")
	}
	raw, err = a.request(signal, "auth_exchange", struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		RedirectURI  string `json:"redirect_uri"`
		DeviceID     string `json:"device_id"`
		DeviceModel  string `json:"device_model"`
		OsVersion    string `json:"os_version"`
	}{receivedCode, verifier, redirectURI, deviceID, nodePlatform() + "-" + nodeArch(), deviceOsVersion()}, at.clientHeaders)
	if err != nil {
		return err
	}
	result, issues := parseExchange(raw)
	if issues != nil {
		return rejectPayload("auth_exchange", issues)
	}
	completion, err := BrowserURL(result.AuthorizedURL, a.origin, "/dsh/authorized", a.rewriteBrowserOrigin)
	if err != nil {
		return err
	}
	completionURL, err := parseURL(completion)
	if err != nil {
		return NewPlatformAuthError(ErrorProtocol)
	}
	params := parseSearchParams(completionURL.RawQuery)
	params.set("login_source", at.loginSource)
	completionURL.RawQuery = params.encode()
	a.mu.Lock()
	at.completionURL = urlHref(completionURL)
	a.mu.Unlock()
	if !time.Now().Before(expiresAt) {
		abortDeadline()
	}
	if signal.Err() != nil {
		return NewPlatformAuthError(ErrorExpired)
	}
	if present(result.User) && !isNull(result.User) {
		// Invalid optional user data falls back to current without
		// discarding a valid authorization.
		if value, err := profile(result.User); err == nil {
			a.mu.Lock()
			at.initialProfile = &initialProfile{token: result.Token, value: ProfileOutcome{Status: OutcomeReady, Value: &value}}
			a.mu.Unlock()
		}
	}
	a.update(at, func(view *SignInAttemptView) { view.Phase = PhaseCommitting })
	stopTimer()
	if err := session.Commit(credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: &credentials.OrderedObject{Fields: []credentials.OrderedField{
		{Key: "version", Value: 1}, {Key: "token", Value: result.Token}, {Key: "issuer", Value: a.origin},
	}}}); err != nil {
		return NewPlatformAuthError(ErrorStorage)
	}
	return nil
}

func (a *DeepSeekAccount) cancelRequest(authorizeID, verifier string, headers map[string]string) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return
	}
	a.revocations.Add(1)
	go func() {
		defer a.revocations.Done()
		// Remote cancellation failures never reverse local cancellation or
		// expose verifier diagnostics.
		_, _ = a.request(a.logoutLifetime.ctx, "auth_cancel", struct {
			AuthorizeID  string `json:"authorize_id"`
			CodeVerifier string `json:"code_verifier"`
		}{authorizeID, verifier}, headers)
	}()
}

func (a *DeepSeekAccount) request(signal context.Context, method string, body any, headers map[string]string) (json.RawMessage, error) {
	ctx, cancel := withTimeout(signal, a.requestTimeout)
	defer cancel()
	all := cloneHeaders(a.requestHeaders)
	for name, value := range headers {
		all[name] = value
	}
	return requestPlatform(ctx, a.origin, method, body, all)
}

func (a *DeepSeekAccount) finishFailedCallback(at *attempt) {
	a.mu.Lock()
	callback := at.callback
	a.mu.Unlock()
	if callback == nil {
		return
	}
	if at.loginSource == "web" {
		nonce := randomBase64URL(16)
		message, lang := "Sign-in failed. Close this tab and try again in the original tab.", "en"
		if at.locale == "zh_CN" {
			message, lang = "登录失败，请关闭此标签页并在原页面重试。", "zh-CN"
		}
		callback.write(func(w http.ResponseWriter) {
			w.Header().Set("content-type", "text/html; charset=utf-8")
			w.Header().Set("cache-control", "no-store")
			w.Header().Set("content-security-policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; frame-ancestors 'none'")
			w.Header().Set("referrer-policy", "no-referrer")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<!doctype html><html lang="` + lang + `"><meta charset="utf-8"><title>` + message + `</title>` +
				`<body><p>` + message + `</p><script nonce="` + nonce + `">window.close()</script></body></html>`))
		})
		return
	}
	// Native account subscribers focus the login window; retain the
	// browser's Platform document.
	callback.write(func(w http.ResponseWriter) {
		w.Header().Set("cache-control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})
}
