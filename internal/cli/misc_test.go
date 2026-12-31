package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SENDIO-1100: open builds links on the app origin (app.send.io), on paths
// the console serves, never on send.io (the marketing site, 404).
func TestOpenUsesAppOrigin(t *testing.T) {
	h := newHarness(t, "https://api.send.io")
	for target, want := range map[string]string{
		"dashboard": "https://app.send.io/dashboard", "api-keys": "https://app.send.io/integrations/api-keys",
		"mcp": "https://app.send.io/docs/mcp", "settings": "https://app.send.io/settings/account", "webhooks": "https://app.send.io/integrations/webhooks",
	} {
		if code := h.run("open", target, "--agent", "yes"); code != 0 {
			t.Fatal(h.errOut())
		}
		if got := h.outJSON()["url"]; got != want {
			t.Fatalf("%s: %v, want %s", target, got, want)
		}
	}
	h.env["SENDIO_APP_URL"] = "console.example.com/"
	h.run("open", "logs", "--agent", "yes")
	if got := h.outJSON()["url"]; got != "https://console.example.com/logs" {
		t.Fatalf("SENDIO_APP_URL: %v", got)
	}
	for _, path := range openTargets {
		if strings.HasPrefix(path, "/api-keys") || path == "/" || path == "/settings" {
			t.Fatalf("redirecting path %s", path)
		}
	}
}

func TestRequestTimeoutFlag(t *testing.T) {
	f := newFake(t)
	f.on("GET /emails", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("emails", "list", "--request-timeout", "150ms"); code != 4 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	if e := h.errJSON(); e["code"] != "request_timeout" {
		t.Fatalf("error %v", e)
	}
	h.env["SENDIO_REQUEST_TIMEOUT"] = "soon"
	if code := h.run("emails", "list"); code != 2 || !strings.Contains(h.errOut(), "SENDIO_REQUEST_TIMEOUT") {
		t.Fatalf("bad env: exit %d %s", code, h.errOut())
	}
}

// The network hint names the host in use, not always send.io.
func TestNetworkHintNamesHost(t *testing.T) {
	h := newHarness(t, "http://127.0.0.1:1")
	withKey(h)
	if code := h.run("emails", "list", "--agent", "no"); code != 4 || !strings.Contains(h.errOut(), "Could not reach 127.0.0.1:1") {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
}

// SENDIO-1275: an unknown flag or command in human mode is a human error.
func TestUnknownFlagHonoursAgentNo(t *testing.T) {
	h := newHarness(t, "")
	for _, args := range [][]string{{"emails", "list", "--nope", "--agent", "no"}, {"emails", "list", "--nope", "--agent=no"}, {"nosuchcommand", "--agent", "no"}} {
		if code := h.run(args...); code != 2 {
			t.Fatalf("%v: exit %d", args, code)
		}
		if strings.Contains(h.errOut(), `{"error"`) || !strings.Contains(h.errOut(), "Error: ") {
			t.Fatalf("%v: %q", args, h.errOut())
		}
	}
	// Agent mode keeps the JSON envelope.
	if code := h.run("emails", "list", "--nope", "--agent", "yes"); code != 2 || h.errJSON()["code"] != "usage_error" {
		t.Fatalf("agent mode: %s", h.errOut())
	}
}

// SENDIO-1290: a detected Cursor is not written into the current folder
// unasked; --target cursor writes the project rule and says it is one.
func TestAgentSetupCursorIsProjectOnly(t *testing.T) {
	h := newHarness(t, "")
	h.env["CURSOR_AGENT"] = "1"
	work := t.TempDir()
	if code := h.run("agent", "setup"); code != 0 {
		t.Fatal(h.errOut())
	}
	if _, err := os.Stat(filepath.Join(h.home, ".cursor", "rules", "sendio-cli.mdc")); err == nil {
		t.Fatal("cursor rule written without --target")
	}
	m := h.outJSON()
	if sk := m["skipped"].([]any); len(sk) != 1 || sk[0].(map[string]any)["agent"] != "cursor" {
		t.Fatalf("skipped %v", m["skipped"])
	}
	if code := h.run("agent", "setup", "--target", "cursor", "--project-dir", work, "--agent", "no"); code != 0 {
		t.Fatal(h.errOut())
	}
	if _, err := os.Stat(filepath.Join(work, ".cursor", "rules", "sendio-cli.mdc")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.out(), "for this project only") {
		t.Fatalf("output %q", h.out())
	}
	if code := h.run("agent", "setup", "--target", "cursor", "--project-dir", filepath.Join(work, "nope")); code != 2 {
		t.Fatalf("missing dir exit %d", code)
	}
}

// An unknown --target is a usage error with --print too.
func TestAgentSetupUnknownTarget(t *testing.T) {
	h := newHarness(t, "")
	for _, args := range [][]string{{"agent", "setup", "--target", "bogus-agent"}, {"agent", "setup", "--target", "bogus-agent", "--print"}} {
		if code := h.run(args...); code != 2 || !strings.Contains(h.errOut(), "unknown --target") {
			t.Fatalf("%v: exit %d %s", args, code, h.errOut())
		}
	}
	if code := h.run("agent", "setup", "--target", "codex", "--print"); code != 0 {
		t.Fatalf("--print: %d %s", code, h.errOut())
	}
}

// SENDIO-1271: group descriptions, required flags and values in
// commands --json, value completion, and api -X.
func TestHelpCompletionAndAPIMethod(t *testing.T) {
	f := newFake(t)
	f.json("GET /domains", 200, `{"object":"list","data":[{"id":"d1","name":"acme.dev"},{"id":"d2","name":"b.dev"}],"has_more":false}`)
	f.json("DELETE /webhooks/wh1", 200, `{"deleted":true}`)
	h := newHarness(t, f.URL)
	withKey(h)
	var walk func(c map[string]any)
	sawRequired, sawValues := false, false
	walk = func(c map[string]any) {
		subs, _ := c["commands"].([]any)
		if len(subs) > 0 && c["description"] == "" && c["path"] != "sendio" {
			t.Errorf("group %v has no description", c["path"])
		}
		fls, _ := c["flags"].([]any)
		for _, fl := range fls {
			m := fl.(map[string]any)
			if m["required"] == true {
				sawRequired = true
			}
			if c["path"] == "sendio emails send" && m["name"] == "wait" && m["values"] != nil {
				sawValues = true
			}
		}
		for _, s := range subs {
			walk(s.(map[string]any))
		}
	}
	if code := h.run("commands", "--json"); code != 0 {
		t.Fatal(h.errOut())
	}
	walk(h.outJSON())
	if !sawRequired || !sawValues {
		t.Fatalf("required %v values %v", sawRequired, sawValues)
	}
	if code := h.run("__complete", "emails", "send", "--wait", ""); code != 0 || !strings.Contains(h.out(), "delivered") || !strings.Contains(h.out(), "bounced") {
		t.Fatalf("--wait completion %q", h.out())
	}
	if code := h.run("__complete", "domains", "get", ""); code != 0 || !strings.Contains(h.out(), "d1\tacme.dev") {
		t.Fatalf("id completion %q", h.out())
	}
	if code := h.run("api", "-X", "DELETE", "/webhooks/wh1"); code != 0 || f.last(t).Method != "DELETE" {
		t.Fatalf("api -X: %d %s", code, h.errOut())
	}
	if code := h.run("api", "-X", "GET", "POST", "/x"); code != 2 {
		t.Fatalf("method twice: %d", code)
	}
}

// SENDIO-1252: a tag the API would refuse, and an unknown --method, are
// refused with the allowed values.
func TestTagAndMethodChecks(t *testing.T) {
	f := newFake(t)
	f.json("POST /emails", 200, `{"id":"e1"}`)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("emails", "send", "--from", "a@x.dev", "--to", "b@x.dev", "--subject", "s", "--text", "t", "--tag", "k=välue"); code != 2 || !strings.Contains(h.errOut(), "A-Z and a-z, digits, _ and -") {
		t.Fatalf("tag: %d %s", code, h.errOut())
	}
	if code := h.run("logs", "tail", "--method", "FOO"); code != 2 || !strings.Contains(h.errOut(), "GET, POST") {
		t.Fatalf("method: %d %s", code, h.errOut())
	}
	if len(f.requests()) != 0 {
		t.Fatal("a request was sent")
	}
}

// SENDIO-1259: a missing version is told apart from a missing template,
// and an update with nothing to change is refused.
func TestTemplateVersionErrors(t *testing.T) {
	f := newFake(t)
	f.json("GET /templates/t1/versions/00000000-0000-0000-0000-000000000000", 404, `{"statusCode":404,"name":"not_found","message":"The requested resource does not exist."}`)
	f.json("GET /templates/t1", 200, `{"id":"t1"}`)
	f.json("GET /templates/nope/versions/2", 404, `{"statusCode":404,"name":"not_found","message":"The requested resource does not exist."}`)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("templates", "versions", "get", "t1", "00000000-0000-0000-0000-000000000000"); code != 5 || h.errJSON()["code"] != "template_version_not_found" {
		t.Fatalf("missing version: %d %s", code, h.errOut())
	}
	if code := h.run("templates", "versions", "get", "nope", "2"); code != 5 || h.errJSON()["code"] != "template_not_found" {
		t.Fatalf("missing template: %d %s", code, h.errOut())
	}
	n := len(f.requests())
	for _, args := range [][]string{{"templates", "versions", "update", "t1", "2"}, {"broadcasts", "versions", "update", "b1", "2"}} {
		if code := h.run(args...); code != 2 || !strings.Contains(h.errOut(), "nothing to update") {
			t.Fatalf("%v: %d %s", args, code, h.errOut())
		}
	}
	if len(f.requests()) != n {
		t.Fatal("an empty update was sent")
	}
}

// SENDIO-1283, SENDIO-1257: human tables show what people need.
func TestHumanOutputGaps(t *testing.T) {
	f := newFake(t)
	f.json("GET /billing/pricing", 200, `{"object":"pricing","currency":"usd","services":[{"code":"email","name":"Email","unit":"email","credits_per_unit":1}],
		"packs":[{"id":"p1","name":"Starter","credits":10000,"price_cents":1250,"currency":"usd","price_per_1000_cents":125}],
		"monthly":{"revision":3,"checkout_enabled":true,"catalog":{"currency":"usd","plans":[
			{"code":"pro","name":"Pro","price_cents":2000,"credits":100000,"active":true,"contact_sales":false},
			{"code":"growth","name":"Growth","price_cents":1700,"credits":50000,"active":false,"contact_sales":false},
			{"code":"enterprise","name":"Enterprise","price_cents":0,"credits":0,"active":true,"contact_sales":true}]}}}`)
	f.json("GET /billing/balance", 200, `{"balance":10,"daily_limit":{"reason":"unpaid","limit":100,"used":4,"remaining":96,"resets_at":"2026-11-20T00:00:00Z"}}`)
	f.json("POST /broadcasts/b1/pause", 200, `{"id":"b1","status":"paused","paused_at":"2026-11-19T10:00:00Z","html":"<p>long</p>"}`)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("billing", "pricing", "--agent", "no"); code != 0 || !strings.Contains(h.out(), "12.50 USD") || !strings.Contains(h.out(), "10000") {
		t.Fatalf("pricing %d %q", code, h.out())
	}
	// The monthly plans on sale; a withdrawn plan and contact-sales are not priced.
	if o := h.out(); !strings.Contains(o, "Monthly plans") || !strings.Contains(o, "20.00 USD") || !strings.Contains(o, "100000") || strings.Contains(o, "Growth") || strings.Contains(o, "Enterprise") {
		t.Fatalf("pricing plans %q", o)
	}
	if code := h.run("billing", "balance", "--agent", "no"); code != 0 || !strings.Contains(h.out(), "daily_limit.remaining") || strings.Contains(h.out(), `{"`) {
		t.Fatalf("balance %d %q", code, h.out())
	}
	if code := h.run("broadcasts", "pause", "b1", "--agent", "no"); code != 0 || strings.Contains(h.out(), "<p>") || !strings.Contains(h.out(), "Paused broadcast b1 (status paused") {
		t.Fatalf("pause %d %q", code, h.out())
	}
	// Agent mode keeps the full object.
	if code := h.run("broadcasts", "pause", "b1"); code != 0 || h.outJSON()["html"] == nil {
		t.Fatalf("pause json %d %q", code, h.out())
	}
}

// SENDIO-1265: commands --json lists group flags (inbox --relay), the
// environment variables and an exit code table that covers validation.
func TestCommandsJSONEnvAndRelay(t *testing.T) {
	h := newHarness(t, "")
	if code := h.run("commands", "--json"); code != 0 {
		t.Fatal(h.errOut())
	}
	out := h.out()
	for _, want := range []string{`"name": "relay"`, `"SENDIO_FREE_RELAY"`, `"SENDIO_HOME"`, `"SENDIO_REQUEST_TIMEOUT"`, "validation errors (HTTP 400, 409, 422", `"8"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("commands --json lacks %s", want)
		}
	}
}
