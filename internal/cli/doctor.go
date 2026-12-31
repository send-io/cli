package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	sendio "github.com/send-io/sendio-go"
	"github.com/spf13/cobra"

	"send.io/cli/internal/api"
	"send.io/cli/internal/build"
)

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, warn, fail, skip
	Detail string `json:"detail"`
}

func (a *App) addDoctorCommand(root *cobra.Command) {
	var strict bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the CLI setup: auth, API reachability, domains (SPF/DKIM/DMARC), mailboxes that cannot send, webhooks, agents, updates",
		Long: `Check the CLI setup: credentials, API reachability, domains (SPF/DKIM/DMARC),
whether each mailbox can send now (paused, daily cap of a free mailbox),
webhooks, coding agents and updates.

Exit code 0 when no check failed, 1 when one did (for example a paused
mailbox), or the code of the error that stopped it (3 auth, 4 network).
With --strict a warning (an unverified domain, a free mailbox with no
sends left today) also exits 1.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return a.doctor(cmd.Context(), strict) },
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "exit 1 on warnings too, not only on failures")
	root.AddCommand(cmd)
}

// mailboxCheck reads GET /mailboxes and reports the mailboxes that cannot
// send now (can_send, send_reason: the same checks POST /emails runs) and
// what a free mailbox has left of its daily cap. A paused mailbox is a
// failure: doctor is the "can I send" check (SENDIO-1098, SENDIO-1254).
func (a *App) mailboxCheck(ctx context.Context, c *api.Client) (check, []any) {
	resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/mailboxes", Query: map[string][]string{"limit": {"100"}}})
	if err != nil {
		return check{"mailboxes", "skip", api.AsError(err).Message}, nil
	}
	var page struct {
		Data []map[string]any `json:"data"`
	}
	_ = resp.Decode(&page)
	if len(page.Data) == 0 {
		return check{"mailboxes", "ok", "no mailboxes"}, []any{}
	}
	entries := []any{}
	var blocked, notes []string
	status := "ok"
	canSend := 0
	for _, m := range page.Data {
		addr := str(m, "address")
		e := map[string]any{"address": addr, "can_send": m["can_send"], "send_code": m["send_code"], "send_reason": m["send_reason"]}
		ok, _ := m["can_send"].(bool)
		code := str(m, "send_code")
		if ok {
			canSend++
		}
		if sd, isMap := m["sending"].(map[string]any); isMap {
			limit, hasLimit := num(sd["daily_limit"])
			sent, _ := num(sd["sent_today"])
			if hasLimit {
				left := max(limit-sent, 0)
				e["sent_today"], e["daily_limit"], e["left_today"] = sent, limit, left
				if ok || code == "daily_limit" {
					notes = append(notes, fmt.Sprintf("%s: %d of %d recipients left today (UTC)", addr, left, limit))
				}
				if left == 0 && status == "ok" {
					status = "warn"
				}
			}
		}
		entries = append(entries, e)
		switch {
		case ok:
		case api.SendBlocked(code) && code != "daily_limit":
			status = "fail"
			blocked = append(blocked, fmt.Sprintf("%s cannot send: %s", addr, strings.TrimSuffix(dash(str(m, "send_reason")), ".")))
		case m["can_send"] != nil && code != "daily_limit" && code != "receive_only":
			if status == "ok" {
				status = "warn"
			}
			blocked = append(blocked, fmt.Sprintf("%s cannot send: %s", addr, strings.TrimSuffix(dash(str(m, "send_reason")), ".")))
		}
	}
	detail := fmt.Sprintf("%d mailbox(es), %d can send now", len(page.Data), canSend)
	if len(blocked) > 0 {
		detail += "; " + strings.Join(blocked, "; ")
	}
	if len(notes) > 0 {
		detail += "; " + strings.Join(notes, "; ")
	}
	return check{"mailboxes", status, detail}, entries
}

// num reads a JSON number as an int.
func num(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// recordKind buckets a DNS record into SPF, DKIM, DMARC, MX or other.
func recordKind(r sendio.Record) string {
	s := strings.ToUpper(string(r.Record) + " " + r.Name + " " + r.Value)
	switch {
	case strings.Contains(s, "DMARC"):
		return "DMARC"
	case strings.Contains(s, "DKIM") || strings.Contains(strings.ToLower(r.Name), "_domainkey"):
		return "DKIM"
	case strings.Contains(s, "SPF") || strings.Contains(strings.ToLower(r.Value), "v=spf1"):
		return "SPF"
	case strings.ToUpper(r.Type) == "MX":
		return "MX"
	}
	return "OTHER"
}

func worst(a, b string) string {
	rank := map[string]int{"": 0, "verified": 1, "not_started": 2, "pending": 3, "temporary_failure": 4, "failed": 5}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func (a *App) doctor(ctx context.Context, strict bool) error {
	p := a.P()
	report := map[string]any{"version": build.Version, "commit": build.Commit, "os": runtime.GOOS + "/" + runtime.GOARCH,
		"profile": a.ProfileName(), "base_url": a.BaseURL(), "app_url": a.appURL()}
	checks := []check{{Name: "version", Status: "ok", Detail: fmt.Sprintf("sendio %s (%s/%s)", build.Version, runtime.GOOS, runtime.GOARCH)}}
	var failure *api.Error

	cred, cerr := a.credential()
	switch {
	case cerr != nil:
		checks = append(checks, check{"credentials", "fail", cerr.Error()})
		failure = api.AsError(cerr)
	case cred.token == "":
		checks = append(checks, check{"credentials", "fail", "not signed in (run `sendio login` or set SENDIO_API_KEY)"})
		failure = &api.Error{Exit: api.ExitAuth, Code: "not_authenticated", Message: "not signed in"}
	default:
		detail := fmt.Sprintf("%s from %s", strings.ReplaceAll(cred.kind, "_", " "), cred.source)
		if cred.profile != nil {
			detail += fmt.Sprintf(" (profile %s, %s)", cred.profile.Name, cred.profile.Storage)
		}
		checks = append(checks, check{"credentials", "ok", detail})
	}

	var c *api.Client
	if failure == nil {
		c, _ = a.Client(true)
		start := time.Now()
		who, err := a.whoami(ctx, c, cred.token, cred.kind)
		lat := time.Since(start)
		if err != nil {
			e := api.AsError(err)
			if e.Exit == api.ExitNetwork {
				checks = append(checks, check{"api", "fail", a.BaseURL() + " unreachable: " + e.Message})
			} else {
				checks = append(checks, check{"api", "ok", fmt.Sprintf("%s reachable (%dms)", a.BaseURL(), lat.Milliseconds())})
				checks = append(checks, check{"auth", "fail", e.Message})
			}
			failure = e
		} else {
			report["whoami"] = who
			checks = append(checks, check{"api", "ok", fmt.Sprintf("%s reachable (%dms)", a.BaseURL(), lat.Milliseconds())})
			team := "unknown team"
			if t, ok := who["team"].(map[string]any); ok && str(t, "name") != "" {
				team = str(t, "name")
			}
			st := "ok"
			detail := fmt.Sprintf("%s, %s", team, dash(str(who, "permission")))
			if who["source"] == "fallback" {
				st = "warn"
				detail += " (inferred: the API has no /v0/cli/whoami yet)"
			}
			checks = append(checks, check{"auth", st, detail})
		}
	}

	if failure == nil {
		sdk := a.SDK(c)
		lim := 100
		list, err := sdk.Domains.ListWithOptions(ctx, &sendio.ListOptions{Limit: &lim})
		if err != nil {
			e := api.AsError(err)
			st := "warn"
			if e.Exit == api.ExitAuth {
				checks = append(checks, check{"domains", "skip", "not readable with this credential (" + e.Message + ")"})
			} else {
				checks = append(checks, check{"domains", st, e.Message})
			}
		} else {
			doms := []any{}
			verified := 0
			for i, d := range list.Data {
				entry := map[string]any{"id": d.Id, "name": d.Name, "status": d.Status}
				if d.Status == "verified" {
					verified++
				}
				if i < 20 {
					if full, err := sdk.Domains.GetWithContext(ctx, d.Id); err == nil {
						kinds := map[string]string{}
						for _, r := range full.Records {
							k := recordKind(r)
							kinds[k] = worst(kinds[k], r.Status)
						}
						for _, k := range []string{"SPF", "DKIM", "DMARC", "MX"} {
							if v, ok := kinds[k]; ok {
								entry[strings.ToLower(k)] = v
							}
						}
					}
				}
				doms = append(doms, entry)
			}
			report["domains"] = doms
			st := "ok"
			detail := fmt.Sprintf("%d domain(s), %d verified", len(list.Data), verified)
			if len(list.Data) == 0 {
				st, detail = "warn", "no domains yet (sendio domains add <domain>)"
			} else if verified == 0 {
				st = "warn"
			}
			checks = append(checks, check{"domains", st, detail})
		}
		mc, mailboxes := a.mailboxCheck(ctx, c)
		if mailboxes != nil {
			report["mailboxes"] = mailboxes
		}
		checks = append(checks, mc)
		if resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/webhooks", Query: map[string][]string{"limit": {"100"}}}); err == nil {
			var page struct {
				Data    []map[string]any `json:"data"`
				HasMore bool             `json:"has_more"`
			}
			_ = resp.Decode(&page)
			enabled := 0
			for _, w := range page.Data {
				if str(w, "status") != "disabled" {
					enabled++
				}
			}
			n := fmt.Sprint(len(page.Data))
			if page.HasMore {
				n += "+"
			}
			report["webhooks"] = len(page.Data)
			checks = append(checks, check{"webhooks", "ok", fmt.Sprintf("%s webhook(s), %d enabled", n, enabled)})
		} else {
			checks = append(checks, check{"webhooks", "skip", api.AsError(err).Message})
		}
	}

	agents := []string{}
	for _, t := range a.detectAgents() {
		if t.Detected {
			agents = append(agents, t.Name)
		}
	}
	report["agents"] = agents
	ad := "none detected"
	if len(agents) > 0 {
		ad = strings.Join(agents, ", ") + " (sendio agent setup installs the skill)"
	}
	if env := a.detectAgentEnv(); env != "" {
		ad += "; running inside an agent (" + env + ")"
	}
	checks = append(checks, check{"agents", "ok", ad})

	if latest := a.latestVersion(ctx, 3*time.Second); latest != "" {
		report["latest_version"] = latest
		if newer(latest, build.Version) {
			checks = append(checks, check{"update", "warn", "sendio " + latest + " is available"})
		} else {
			checks = append(checks, check{"update", "ok", "up to date"})
		}
	} else {
		checks = append(checks, check{"update", "skip", "update check disabled or unavailable"})
	}
	report["checks"] = checks
	ok := true
	var failed, warned []string
	for _, ch := range checks {
		switch ch.Status {
		case "fail":
			ok = false
			failed = append(failed, ch.Name)
		case "warn":
			if ch.Name != "update" {
				warned = append(warned, ch.Name)
			}
		}
	}
	if strict && len(warned) > 0 {
		ok = false
	}
	report["ok"] = ok
	if err := p.Result(report, func(w io.Writer) { a.printDoctor(w, checks, report) }); err != nil {
		return err
	}
	if failure == nil && !ok {
		names := append(failed, warned...)
		if !strict {
			names = failed
		}
		failure = &api.Error{Exit: api.ExitAPI, Code: "doctor_failed", Message: "doctor found a problem: " + strings.Join(names, ", ") + "."}
	}
	if failure != nil && !p.Machine {
		// The checks above already show the problem: printing the error
		// again repeated it word for word (SENDIO-1098).
		return silentExit(failure.Exit)
	}
	if failure != nil {
		return failure
	}
	return nil
}

func (a *App) printDoctor(w io.Writer, checks []check, report map[string]any) {
	s := a.P().S()
	icon := map[string]string{"ok": s.OK.Render("✓"), "warn": s.Warn.Render("!"), "fail": s.Err.Render("✗"), "skip": s.Dim.Render("-")}
	for _, c := range checks {
		fmt.Fprintf(w, "%s %s %s\n", icon[c.Status], s.Bold.Render(fmt.Sprintf("%-12s", c.Name)), c.Detail)
	}
	if doms, ok := report["domains"].([]any); ok && len(doms) > 0 {
		fmt.Fprintln(w)
		rows := [][]string{}
		for _, d := range doms {
			m := d.(map[string]any)
			rows = append(rows, []string{str(m, "name"), a.statusCell(str(m, "status")), a.statusCell(str(m, "spf")), a.statusCell(str(m, "dkim")), a.statusCell(str(m, "dmarc"))})
		}
		a.P().Table(w, []string{"domain", "status", "spf", "dkim", "dmarc"}, rows)
	}
}
