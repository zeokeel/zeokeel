// Part of the port of DSH packages/account/deepseek-account/src/index.ts: the
// `@Remote` methods of DeepSeekAccount (namespace `account`), declared through
// packages/api/gateway since Go has no decorators. Parameter names, wire
// fields and strict codecs follow lib/typert.remote-client.js.

package deepseekaccount

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// notificationEventArg is the strict `'displayed' | 'cta_clicked' | 'dismissed'` codec.
type notificationEventArg string

func (e *notificationEventArg) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case "displayed", "cta_clicked", "dismissed":
		*e = notificationEventArg(value)
		return nil
	}
	return fmt.Errorf("event: invalid value %q", value)
}

// loginSourceArg is the strict `'web' | 'desktop'` codec.
type loginSourceArg string

func (s *loginSourceArg) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case "web", "desktop":
		*s = loginSourceArg(value)
		return nil
	}
	return fmt.Errorf("loginSource: invalid value %q", value)
}

type clientArgs struct {
	Client AccountClientMetadata `remote:"client"`
}

type notificationContentArgs struct {
	ID     string                `remote:"id"`
	Client AccountClientMetadata `remote:"client"`
}

type notificationEventArgs struct {
	ID     string                `remote:"id"`
	Event  notificationEventArg  `remote:"event"`
	Client AccountClientMetadata `remote:"client"`
}

type startSignInArgs struct {
	Client         AccountClientMetadata `remote:"client"`
	CallbackOrigin string                `remote:"callbackOrigin"`
	LoginSource    loginSourceArg        `remote:"loginSource"`
}

type cancelSignInArgs struct {
	AttemptID string `remote:"attemptId"`
}

// deepSeekAccountOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func deepSeekAccountOf(inv *gateway.Invocation) *DeepSeekAccount {
	return gateway.MustReceiver[*DeepSeekAccount](inv)
}

// service is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// deepSeekAccountMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var deepSeekAccountMethods = []gateway.Method{
	gateway.Unary(Namespace, "getState", func(inv *gateway.Invocation, _ struct{}) (AccountView, error) {
		return deepSeekAccountOf(inv).GetState()
	}, service),
	gateway.Unary(Namespace, "getProfile", func(inv *gateway.Invocation, args clientArgs) (*ProfileOutcome, error) {
		return deepSeekAccountOf(inv).GetProfile(args.Client)
	}, service),
	gateway.Unary(Namespace, "getBalance", func(inv *gateway.Invocation, args clientArgs) (*BalanceOutcome, error) {
		return deepSeekAccountOf(inv).GetBalance(args.Client)
	}, service),
	gateway.Unary(Namespace, "getNotifications", func(inv *gateway.Invocation, args clientArgs) (*AccountNotificationBatch, error) {
		return deepSeekAccountOf(inv).GetNotifications(args.Client)
	}, service),
	gateway.Unary(Namespace, "getNotificationContent", func(inv *gateway.Invocation, args notificationContentArgs) (*AccountNotification, error) {
		return deepSeekAccountOf(inv).GetNotificationContent(args.ID, args.Client)
	}, service),
	gateway.Unary(Namespace, "reportNotificationEvent", func(inv *gateway.Invocation, args notificationEventArgs) (bool, error) {
		return deepSeekAccountOf(inv).ReportNotificationEvent(args.ID, string(args.Event), args.Client)
	}, service),
	gateway.Unary(Namespace, "startSignIn", func(inv *gateway.Invocation, args startSignInArgs) (AccountView, error) {
		return deepSeekAccountOf(inv).StartSignIn(args.Client, args.CallbackOrigin, string(args.LoginSource))
	}, service),
	gateway.Unary(Namespace, "cancelSignIn", func(inv *gateway.Invocation, args cancelSignInArgs) (AccountView, error) {
		return deepSeekAccountOf(inv).CancelSignIn(args.AttemptID)
	}, service),
	gateway.Unary(Namespace, "signOut", func(inv *gateway.Invocation, args clientArgs) (AccountView, error) {
		return deepSeekAccountOf(inv).SignOut(args.Client)
	}, service),
	gateway.Unary(Namespace, "hasRunningAccountTasks", func(inv *gateway.Invocation, _ struct{}) (bool, error) {
		return deepSeekAccountOf(inv).HasRunningAccountTasks(), nil
	}, service),
	gateway.Stream(Namespace, "watchExpiry", func(inv *gateway.Invocation, _ struct{}, yield func(string) error) error {
		return deepSeekAccountOf(inv).WatchExpiry(inv.Signal, yield)
	}, service, gateway.WithCancellation()),
	// `@Remote({ name: 'watch', mode: 'stream' }) watchState`: the Remote
	// form never includes identity changes.
	gateway.Stream(Namespace, "watch", func(inv *gateway.Invocation, _ struct{}, yield func(AccountUpdate) error) error {
		return deepSeekAccountOf(inv).Watch(inv.Signal, false, yield)
	}, service, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, deepSeekAccountMethods...) }
