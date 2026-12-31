package cli

import (
	"strings"
	"testing"
)

func doctorFake(t *testing.T, mailboxes string) *fakeAPI {
	f := newFake(t)
	f.json("GET /v0/cli/whoami", 200, `{"team":{"name":"Acme"},"permission":"full_access"}`)
	f.json("GET /domains", 200, `{"object":"list","data":[{"id":"d1","name":"acme.dev","status":"verified"}],"has_more":false}`)
	f.json("GET /domains/d1", 200, `{"id":"d1","name":"acme.dev","status":"verified","records":[]}`)
	f.json("GET /webhooks", 200, `{"object":"list","data":[],"has_more":false}`)
	f.json("GET /mailboxes", 200, mailboxes)
	return f
}

// SENDIO-1098: a paused mailbox fails doctor (exit 1, ok false) and says why.
func TestDoctorPausedMailboxFails(t *testing.T) {
	f := doctorFake(t, `{"object":"list","data":[
		{"address":"name@team-a.inbox.send.io","can_send":false,"send_code":"sending_paused","send_reason":"Sending from this mailbox is paused.",
		 "sending":{"status":"paused","sent_today":3,"daily_limit":50}},
		{"address":"hi@acme.dev","can_send":true,"send_code":null,"send_reason":null}],"has_more":false}`)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("doctor"); code != 1 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	m := h.outJSON()
	if m["ok"] != false {
		t.Fatalf("ok = %v", m["ok"])
	}
	var mc map[string]any
	for _, c := range m["checks"].([]any) {
		if c.(map[string]any)["name"] == "mailboxes" {
			mc = c.(map[string]any)
		}
	}
	if mc["status"] != "fail" || !strings.Contains(mc["detail"].(string), "name@team-a.inbox.send.io cannot send: Sending from this mailbox is paused") {
		t.Fatalf("mailboxes check %v", mc)
	}
	if e := h.errJSON(); e["code"] != "doctor_failed" {
		t.Fatalf("error %v", e)
	}
	// Human mode: the problem shows once, not again as an error line.
	if code := h.run("doctor", "--agent", "no"); code != 1 {
		t.Fatalf("human exit %d", code)
	}
	if strings.Contains(h.errOut(), "Error:") {
		t.Fatalf("error repeated: %s", h.errOut())
	}
}

// SENDIO-1254: doctor shows what a free mailbox has left today; --strict
// turns a warning into exit 1.
func TestDoctorDailyCap(t *testing.T) {
	f := doctorFake(t, `{"object":"list","data":[
		{"address":"name@team-c.inbox.send.io","can_send":false,"send_code":"daily_limit","send_reason":"Daily sending limit reached.",
		 "sending":{"status":"enabled","sent_today":50,"daily_limit":50}}],"has_more":false}`)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("doctor"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	m := h.outJSON()
	mb := m["mailboxes"].([]any)[0].(map[string]any)
	if mb["left_today"] != float64(0) || mb["daily_limit"] != float64(50) {
		t.Fatalf("mailbox %v", mb)
	}
	if !strings.Contains(h.out(), "0 of 50 recipients left today (UTC)") {
		t.Fatalf("no remaining count: %s", h.out())
	}
	if code := h.run("doctor", "--strict"); code != 1 {
		t.Fatalf("--strict exit %d", code)
	}
}

// SENDIO-1098, SENDIO-1254: a send refused because the mailbox is paused or
// its daily cap is used exits 8 with a hint about the mailbox, not 3 or 6.
func TestSendBlockedExitCode(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f.URL)
	withKey(h)
	for code, status := range map[string]int{"sending_paused": 403, "daily_limit": 429} {
		f.json("POST /emails", status, `{"statusCode":`+map[int]string{403: "403", 429: "429"}[status]+`,"name":"`+code+`","message":"refused"}`)
		if got := h.run("emails", "send", "--from", "a@x.dev", "--to", "b@x.dev", "--subject", "s", "--text", "t"); got != 8 {
			t.Fatalf("%s: exit %d", code, got)
		}
		if e := h.errJSON(); strings.Contains(e["hint"].(string), "sendio login") || strings.Contains(e["hint"].(string), "key may not") {
			t.Fatalf("%s: auth hint %v", code, e["hint"])
		}
		if got := h.run("emails", "send", "--from", "a@x.dev", "--to", "b@x.dev", "--subject", "s", "--text", "t", "--agent", "no"); got != 8 || strings.Contains(h.errOut(), "Slow down") {
			t.Fatalf("%s human: exit %d %s", code, got, h.errOut())
		}
	}
}
