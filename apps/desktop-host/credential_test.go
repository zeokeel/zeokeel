// The Desktop credential (HANDOFF D15): the shell generates it, holds it in
// memory, and delivers it once over the private channel; the Host's receipt
// (authentication_test.go) accepts exactly one well-formed credential.

package desktophost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// deliveredSecret delivers a fresh credential and returns it with the receipt
// the Host would install.
func deliveredSecret(t *testing.T) (*DesktopCredential, *SecretReceipt, string) {
	t.Helper()
	credential, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	receipt := ReceiveSecret(credential.Channel())
	if err := credential.Deliver(); err != nil {
		t.Fatal(err)
	}
	secret, err := receipt.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return credential, receipt, secret
}

func TestDesktopCredentialDeliversTheVerifiableCookie(t *testing.T) {
	credential, receipt, secret := deliveredSecret(t)
	defer credential.Clear()
	defer receipt.Dispose()

	if !secretPattern.MatchString(secret) {
		t.Fatalf("secret = %q; want 32 bytes in unpadded base64url", secret)
	}
	if credential.Secret() != secret {
		t.Fatalf("Secret() = %q; want the delivered credential", credential.Secret())
	}
	if got, want := credential.Cookie(), DesktopSessionCookie+"="+secret; got != want {
		t.Fatalf("Cookie() = %q; want %q", got, want)
	}
	if DesktopSessionCookie != "dsh-desktop-session" {
		t.Fatalf("cookie name = %q; the Desktop verifier accepts dsh-desktop-session", DesktopSessionCookie)
	}
}

func TestDesktopCredentialDeliversExactlyOnce(t *testing.T) {
	credential, receipt, _ := deliveredSecret(t)
	defer credential.Clear()
	defer receipt.Dispose()
	if err := credential.Deliver(); err == nil || !strings.Contains(err.Error(), "already delivered") {
		t.Fatalf("second Deliver error = %v; want the duplicate failure", err)
	}
}

func TestDesktopCredentialBuffersEarlyDelivery(t *testing.T) {
	credential, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	defer credential.Clear()
	// The shell may deliver before the Host subscribes; the channel keeps the
	// message until the receipt installs (a real IPC channel would buffer it).
	if err := credential.Deliver(); err != nil {
		t.Fatal(err)
	}
	receipt := ReceiveSecret(credential.Channel())
	defer receipt.Dispose()
	secret, err := receipt.Wait(context.Background())
	if err != nil || secret != credential.Secret() {
		t.Fatalf("Wait = %q, %v; want the buffered credential", secret, err)
	}
}

func TestDesktopCredentialClearsOnShutdown(t *testing.T) {
	credential, receipt, secret := deliveredSecret(t)
	credential.Clear()
	if credential.Cookie() != "" || credential.Secret() != "" {
		t.Fatalf("cleared credential still answers %q / %q", credential.Cookie(), credential.Secret())
	}
	// An undelivered credential cannot be delivered after clearing.
	if err := credential.Deliver(); err == nil {
		t.Fatal("a cleared credential was delivered")
	}
	// The receipt keeps the value it accepted (DSH's resolved promise does),
	// but the channel is gone: nothing new can arrive.
	if got, err := receipt.Wait(context.Background()); err != nil || got != secret {
		t.Fatalf("Wait = %q, %v; want the accepted credential retained", got, err)
	}
	if credential.Channel().Connected() {
		t.Fatal("the private channel must be closed after Clear")
	}
	// Clear is idempotent.
	credential.Clear()
}

func TestDesktopCredentialNeverPrintsItsSecret(t *testing.T) {
	credential, receipt, secret := deliveredSecret(t)
	defer credential.Clear()
	defer receipt.Dispose()
	for _, rendered := range []string{
		fmt.Sprintf("%v", credential),
		fmt.Sprintf("%+v", credential),
		fmt.Sprintf("%#v", credential),
		fmt.Sprintf("%s", credential),
	} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("formatting the credential printed it: %q", rendered)
		}
	}
	if err := credential.Deliver(); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("duplicate failure = %v; must not echo the credential", err)
	}
}

func TestDesktopCredentialChannelDisconnectEndsAPendingReceipt(t *testing.T) {
	credential, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	defer credential.Clear()
	receipt := ReceiveSecret(credential.Channel())
	credential.Channel().(*credentialChannel).Close()
	_, waitErr := receipt.Wait(context.Background())
	var end *DesktopAuthenticationEnd
	if !errors.As(waitErr, &end) || end.Kind != EndDisconnected {
		t.Fatalf("Wait error = %v; want DesktopAuthenticationEnd{disconnected}", waitErr)
	}
	// Delivery after the channel closed is dropped, not buffered.
	if err := credential.Deliver(); err != nil {
		t.Fatalf("Deliver after disconnect = %v; want it accepted and dropped", err)
	}
	if receipt.Delivered() {
		t.Fatal("a credential delivered after disconnect reached the receipt")
	}
}

func TestHostWithoutCredentialHasNoDesktopCookie(t *testing.T) {
	var host *Host
	if host.DesktopCookie() != "" {
		t.Fatal("a nil Host answered a Desktop cookie")
	}
	if host.URL() != "" || host.Origin() != "" {
		t.Fatal("a nil Host answered URLs")
	}
}
