package main

import (
	"context"
	"testing"
)

type fakeTokenNotifier struct{ n int }

func (f *fakeTokenNotifier) NotifyExpiringAPITokens(context.Context) error { f.n++; return nil }

func TestAPITokenExpiryHook(t *testing.T) {
	f := &fakeTokenNotifier{}
	if err := apiTokenExpiryHook(f)(context.Background()); err != nil || f.n != 1 {
		t.Fatalf("应调用一次: %v %d", err, f.n)
	}
	if err := apiTokenExpiryHook(nil)(context.Background()); err != nil {
		t.Fatal(err)
	}
}
