package cli

import (
	"strings"
	"testing"

	"send.io/cli/internal/spec"
)

// The stdio server checks arguments like the hosted one (SENDIO-1125,
// SENDIO-1101, SENDIO-1281) and offers its hints (SENDIO-1044).
func TestMCPServeChecksArgs(t *testing.T) {
	tool := func(name string) spec.Tool {
		tl, ok := spec.Lookup(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		return tl
	}
	send := tool("send-email")
	cases := []struct {
		tool spec.Tool
		args map[string]any
		want string // "" = accepted
	}{
		{send, map[string]any{"to": "a@b.test", "from": "x@y.test", "text": "hi"}, "Invalid arguments"},
		{send, map[string]any{"to": []any{"a@b.test"}, "bogus": 1}, "Invalid arguments"},
		{send, map[string]any{"to": []any{"a@b.test"}, "scheduledAt": "in 1 hour", "replyTo": []any{"r@b.test"}}, ""},
		{send, map[string]any{"to": []any{"a@b.test"}, "scheduledAt": "in 1 hour", "scheduled_at": "in 2 hours"}, "only once"},
		{tool("get-email"), map[string]any{}, "The `id` argument is required."},
		{tool("get-email"), map[string]any{"id": ""}, "The `id` argument is required."},
		{tool("create-automation"), map[string]any{"name": "x"}, "Invalid arguments"},
		{tool("create-template"), map[string]any{"name": 123, "html": "<p>x</p>"}, "Invalid arguments"},
	}
	for i, c := range cases {
		got := checkToolArgs(c.tool, resolveSchema(c.tool), c.args)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("case %d (%s %v): got %q, want %q", i, c.tool.Name, c.args, got, c.want)
		}
	}
	args := map[string]any{"to": []any{"a@b.test"}, "replyTo": []any{"r@b.test"}, "idempotencyKey": "k1"}
	if msg := checkToolArgs(send, resolveSchema(send), args); msg != "" || args["reply_to"] == nil || args["idempotency_key"] != "k1" {
		t.Fatalf("aliases: %q %v", msg, args)
	}
	req, err := toolRequest(send, args)
	if err != nil || req.Header["Idempotency-Key"][0] != "k1" || strings.Contains(string(req.Raw), "idempotency") {
		t.Fatalf("request: %v %v %s", err, req.Header, req.Raw)
	}

	if a := toolAnnotations(tool("remove-domain")); a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Fatalf("remove-domain: %+v", a)
	}
	if a := toolAnnotations(tool("list-domains")); !a.ReadOnlyHint {
		t.Fatalf("list-domains: %+v", a)
	}
	if a := toolAnnotations(send); a.DestructiveHint == nil || !*a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
		t.Fatalf("send-email: %+v", a)
	}
}
