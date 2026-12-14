package main

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

// hexKey is the shape an operator who reached for `openssl rand -hex 32` sets:
// 32 bytes written as 64 hex characters. Every hex character is also a base64
// character, so this decodes and then misses the length.
const hexKey = "3f786850e387550fdab836ed7e6dc881de23001b21a7e9b1c0f7ad0b8d3b6f45"

func TestKeyThatCannotWorkIsRefused(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"hex", hexKey, "decodes to 48 bytes, want 32"},
		{"too short", base64.StdEncoding.EncodeToString(make([]byte, 16)), "decodes to 16 bytes, want 32"},
		{"not base64", "short", "is not base64 of 32 bytes"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := requireUsableKey(c.value)
			if err == nil {
				t.Fatalf("a %s key was accepted", c.name)
			}
			msg := err.Error()
			if !strings.Contains(msg, "APP_ENCRYPTION_KEY") {
				t.Errorf("the message does not name the variable: %s", msg)
			}
			if !strings.Contains(msg, c.want) {
				t.Errorf("the message does not say %q: %s", c.want, msg)
			}
			if !strings.Contains(msg, "openssl rand -base64 32") {
				t.Errorf("the message does not name the accepted format: %s", msg)
			}
			// The secret never reaches the log: not the value, not a slice of it.
			if strings.Contains(msg, c.value) {
				t.Errorf("the message prints the key it refuses: %s", msg)
			}
		})
	}
}

// An unset key is the documented state internal/auth supports: sessions in this
// process only, and one warning. compose.go-port.yaml passes an unset variable
// through as an empty string, which os.Getenv cannot tell apart from absent, so
// both keep that behaviour.
func TestEmptyKeyIsTheSupportedAbsentState(t *testing.T) {
	for _, value := range []string{"", "   "} {
		if err := requireUsableKey(value); err != nil {
			t.Errorf("an empty key was refused: %v", err)
		}
	}
}

func TestKeyOfTheRightShapeIsAccepted(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	if err := requireUsableKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("a base64 key of 32 bytes was refused: %v", err)
	}
}

// The refusal comes from the top of buildMux, so a bad key stops the process
// before anything opens: no database, no listener.
func TestBuildMuxRefusesABadKeyBeforeItOpensTheDatabase(t *testing.T) {
	t.Setenv("APP_ENCRYPTION_KEY", "short")
	t.Setenv("DATABASE_URL", "")

	mux, err := buildMux(context.Background(), "127.0.0.1:0", nil)
	if err == nil {
		t.Fatal("buildMux built a mux with a key that cannot work")
	}
	if mux != nil {
		t.Error("buildMux returned a mux beside the error")
	}
	if !strings.Contains(err.Error(), "APP_ENCRYPTION_KEY is not base64") {
		t.Errorf("the error does not explain the key: %v", err)
	}
}
