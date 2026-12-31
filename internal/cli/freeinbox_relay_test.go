package cli

import (
	"testing"

	"send.io/cli/internal/freeinbox"
)

// The default was the development relay, so inboxes made with it could not be
// attached to a workspace in production.
func TestFreeRelayDefaults(t *testing.T) {
	h := newHarness(t, "")
	const production, earlier = "https://relay.sendiomail.com", "https://relay.sendioinbox.com"
	recoverRelay := func(address string) *freeinbox.Inbox {
		return &freeinbox.Inbox{Relay: freeinbox.EarlierRelay(address)}
	}
	for name, c := range map[string]struct {
		flag, env string
		in        *freeinbox.Inbox
		want      string
	}{
		"a new inbox":                    {want: production},
		"an inbox made on the earlier":   {in: &freeinbox.Inbox{Relay: earlier}, want: earlier},
		"recover, an earlier address":    {in: recoverRelay("Bot@Acme.sendioinbox.com"), want: earlier},
		"recover, a production address":  {in: recoverRelay("bot@acme.sendiomail.com"), want: production},
		"recover, a look-alike address":  {in: recoverRelay("bot@notsendioinbox.com"), want: production},
		"SENDIO_FREE_RELAY wins":         {env: "http://127.0.0.1:1", in: recoverRelay("bot@acme.sendioinbox.com"), want: "http://127.0.0.1:1"},
		"--relay wins over the variable": {flag: earlier, env: "http://127.0.0.1:1", want: earlier},
	} {
		h.env["SENDIO_FREE_RELAY"] = c.env
		if got := h.newApp("").freeRelay(c.flag, c.in); got != c.want {
			t.Errorf("%s: relay %s, want %s", name, got, c.want)
		}
	}
}

// A workspace's own free mailboxes are on sendiomail.com: without a local key
// such an address is watched signed in, not refused as a missing free inbox.
func TestWorkspaceMailboxIsNotAFreeInbox(t *testing.T) {
	if isPoolAddress("hello@acme.sendiomail.com") {
		t.Fatal("a sendiomail.com address was taken for a key-owned inbox")
	}
	if !isPoolAddress("bot@acme.sendioinbox.com") {
		t.Fatal("a sendioinbox.com address was not taken for a key-owned inbox")
	}
}
