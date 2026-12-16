package auth

import (
	"context"
	"strings"
	"testing"
)

type fakeProvider struct{ name string }

func (f fakeProvider) Name() string        { return f.name }
func (f fakeProvider) Description() string { return "fake " + f.name }
func (f fakeProvider) Run(ctx context.Context, cfg Config, sink Sink) error {
	return nil
}

func TestRegisterGetNames(t *testing.T) {
	// Registry is package-global; only assert this fake is registered and listed.
	Register(fakeProvider{name: "zzz-test"})
	defer func() { delete(registry, "zzz-test") }()

	if _, ok := Get("zzz-test"); !ok {
		t.Fatal("Get(zzz-test) not found after Register")
	}
	found := false
	for _, n := range Names() {
		if n == "zzz-test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Names() missing zzz-test: %v", Names())
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on duplicate register")
		}
	}()
	Register(fakeProvider{name: "dup-test"})
	Register(fakeProvider{name: "dup-test"}) // panics
}

func TestResolveDefaultAndUnknown(t *testing.T) {
	// Default resolves to "esurfing"; register a fake under that name for this
	// test because the auth package's test binary does not link the real plugin.
	Register(fakeProvider{name: "esurfing"})
	defer func() { delete(registry, "esurfing") }()

	if _, err := Resolve(Config{}); err != nil {
		t.Fatalf("default resolve failed: %v", err)
	}
	_, err := Resolve(Config{Provider: "no-such-provider-xyz"})
	if err == nil || !strings.Contains(err.Error(), "no-such-provider-xyz") {
		t.Fatalf("expected unknown-provider error, got %v", err)
	}
}

func TestWorkerUnknownProvider(t *testing.T) {
	w := NewWorker(Config{Provider: "no-such-provider-xyz"}, nil)
	if err := w.Run(context.Background()); err == nil {
		t.Fatal("expected error for unknown provider")
	}
}
