// Port of DSH apps/desktop-host/src/platform-session.ts.
//
// Keeps the shell's private Platform credentials bound to the active account
// provider: publish the session for each provider lifetime, clear it on
// removal or stream termination. Credentials never reach the renderer.

package desktophost

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
)

// PlatformAccount is the account service as the publisher uses it, narrowed so
// the loop is testable without a booted account provider.
type PlatformAccount interface {
	Watch(ctx context.Context, includeIdentityChanges bool, yield func(deepseekaccount.AccountUpdate) error) error
	GetPlatformSession() (*deepseekaccount.PlatformSession, error)
}

// PublishPlatformSessions runs one provider lifetime: every account update
// republishes the current Platform session, and the lifetime ends by clearing
// it. warn receives subscription failures.
//
// It returns a stop function that ends the lifetime and waits for the
// subscription to finish.
func PublishPlatformSessions(account PlatformAccount, publish func(*deepseekaccount.PlatformSession), warn func(error)) (stop func()) {
	lifetime, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := account.Watch(lifetime, true, func(deepseekaccount.AccountUpdate) error {
			if lifetime.Err() != nil {
				return lifetime.Err()
			}
			session, readErr := account.GetPlatformSession()
			// Disposal can abort during the credential read.
			if lifetime.Err() != nil {
				return lifetime.Err()
			}
			if readErr != nil {
				return nil
			}
			publish(session)
			return nil
		})
		if err != nil && lifetime.Err() == nil {
			if warn != nil {
				warn(err)
			}
		}
		if lifetime.Err() == nil {
			publish(nil)
		}
	}()
	return func() {
		cancel()
		publish(nil)
		<-done
	}
}

// InstallPlatformSessionPublisher publishes account sessions for each provider
// lifetime, clearing them on removal or stream termination.
//
// publish is a synchronous private delivery; it must never forward credentials
// to the renderer.
func InstallPlatformSessionPublisher(ctx cordis.Context, publish func(*deepseekaccount.PlatformSession)) error {
	_, err := ctx.Inject([]string{deepseekaccount.ServiceName}, func(accountCtx cordis.Context) error {
		account, ok := accountCtx.Get(deepseekaccount.Key)
		if !ok || account == nil {
			return nil
		}
		_, err := accountCtx.EffectAsync(func() cordis.AsyncEffect {
			stop := PublishPlatformSessions(account, publish, func(error) {
				accountCtx.LoggerNamed("desktop-platform").Warn("Account session subscription failed", nil)
			})
			return cordis.AsyncEffect{func(context.Context) error {
				stop()
				return nil
			}}
		})
		return err
	})
	return err
}
