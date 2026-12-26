package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/httpx"
)

func TestToolGuardExemptsProgressQueries(t *testing.T) {
	g := &toolGuard{limit: 100}
	for range 10 {
		if g.call("drive__task_status", json.RawMessage(`{"id":1}`)) || g.done() {
			t.Fatal("progress query refused")
		}
	}
	// Another call in between starts the count again.
	for _, name := range []string{"a", "a", "b", "a", "a"} {
		if g.call(name, nil) {
			t.Fatalf("refused %s", name)
		}
	}
	if !g.call("a", json.RawMessage(`{}`)) {
		t.Fatal("third in a row ran")
	}
}

func TestClipToolResultKeepsCharactersWhole(t *testing.T) {
	short := strings.Repeat("a", maxToolResult)
	if clipToolResult(short) != short {
		t.Fatal("short result changed")
	}
	for _, prefix := range []string{"", "a", "aa"} {
		long := prefix + strings.Repeat("中", maxToolResult)
		out := clipToolResult(long)
		if len(out) > maxToolResult || !utf8.ValidString(out) || out != clipToolResult(long) {
			t.Fatalf("clip %q: %d bytes, valid=%v", prefix, len(out), utf8.ValidString(out))
		}
	}
}

// API tokens can never turn "allow all" on, also while it is in force.
func TestRequireAllowAllRefusesTokens(t *testing.T) {
	ctx := auth.WithSession(context.Background(), &auth.Session{ViaToken: true, ElevationMode: auth.ModeOff})
	for _, inForce := range []bool{false, true} {
		if err := requireAllowAll(ctx, inForce); !errors.Is(err, httpx.ErrElevationRequired) {
			t.Fatalf("inForce=%v: %v", inForce, err)
		}
	}
}
