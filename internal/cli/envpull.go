package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"send.io/cli/internal/api"
)

// envVarLine matches a dotenv line that sets one of the variables env pull writes.
var envVarLine = regexp.MustCompile(`^\s*(?:export\s+)?(SENDIO_API_KEY|SENDIO_FROM|SENDIO_BASE_URL)\s*=`)

type envPullOpts struct {
	file, domain, name, permission string
	vercel, force                  bool
}

func (a *App) addEnvCommands(root *cobra.Command) {
	env := a.group(root, []string{"env"})
	var o envPullOpts
	pull := &cobra.Command{
		Use:   "pull",
		Short: "Create an API key and write SENDIO_API_KEY and SENDIO_FROM to .env.local",
		Long: `Create a new API key for this project and write it to a dotenv file
(mode 600) with SENDIO_API_KEY and SENDIO_FROM, plus SENDIO_BASE_URL when the
CLI is not pointed at the default API.

The key is sending-only by default. --domain scopes it to one domain and
sends from onboarding@<domain>; without it SENDIO_FROM uses your first
verified domain. A file that already sets these variables is never changed
without --force; other lines in it are kept.

--vercel also sets the variables on the linked Vercel project (run
"vercel link" first) for production and preview. The key is stored as
sensitive.

API: GET /domains, POST /api-keys`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annWrite: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.envPull(cmd.Context(), o)
		},
	}
	f := pull.Flags()
	f.StringVar(&o.file, "file", ".env.local", "dotenv file to write")
	f.StringVar(&o.domain, "domain", "", "scope the key to this domain (name, such as example.com) and send from it")
	f.StringVar(&o.name, "name", "", "key name (default: env pull <folder>)")
	f.StringVar(&o.permission, "permission", "sending_access", "sending_access or full_access")
	f.BoolVar(&o.vercel, "vercel", false, "also set the variables on the linked Vercel project (production and preview)")
	f.BoolVar(&o.force, "force", false, "replace SENDIO_* variables the file already sets")
	env.AddCommand(pull)
}

func (a *App) envPull(ctx context.Context, o envPullOpts) error {
	if o.permission != "sending_access" && o.permission != "full_access" {
		return api.UsageError("--permission must be sending_access or full_access.")
	}
	if o.domain != "" && o.permission != "sending_access" {
		return api.UsageError("--domain scopes a sending_access key; it cannot be used with --permission full_access.")
	}
	path := o.file
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.WorkDir, path)
	}
	// Every check that can fail runs before the key exists, so a refusal never leaves a stray key.
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return api.Errorf(api.ExitUsage, "file_error", "%v", err)
	}
	if !o.force {
		for _, l := range strings.Split(string(existing), "\n") {
			if m := envVarLine.FindStringSubmatch(l); m != nil {
				return &api.Error{Exit: api.ExitUsage, Code: "file_exists", Message: fmt.Sprintf("%s already sets %s.", o.file, m[1]), Hint: "Pass --force to replace the SENDIO_* lines (the rest of the file is kept)."}
			}
		}
	}
	if o.vercel {
		if _, err := a.LookPath("vercel"); err != nil {
			return &api.Error{Exit: api.ExitUsage, Code: "vercel_not_found", Message: "The Vercel CLI is not installed.", Hint: "npm i -g vercel, then vercel link"}
		}
		if _, err := os.Stat(filepath.Join(a.WorkDir, ".vercel", "project.json")); err != nil {
			return &api.Error{Exit: api.ExitUsage, Code: "vercel_not_linked", Message: "This folder is not linked to a Vercel project.", Hint: "Run vercel link first."}
		}
	}

	c, err := a.Client(true)
	if err != nil {
		return err
	}
	domainID, from, warn, err := a.envPullSender(ctx, c, o.domain)
	if err != nil {
		return err
	}
	name := o.name
	if name == "" {
		name = "env pull " + filepath.Base(a.WorkDir)
	}
	if r := []rune(name); len(r) > 50 {
		name = string(r[:50])
	}
	body := map[string]any{"name": name, "permission": o.permission}
	if domainID != "" {
		body["domain_id"] = domainID
	}
	resp, err := c.Do(ctx, &api.Request{Method: "POST", Path: "/api-keys", JSON: body})
	if err != nil {
		return err
	}
	var key struct{ ID, Token string }
	if err := resp.Decode(&key); err != nil || key.Token == "" {
		return api.Errorf(api.ExitAPI, "unexpected_response", "POST /api-keys returned no token.")
	}

	vars := [][2]string{{"SENDIO_API_KEY", key.Token}, {"SENDIO_FROM", from}}
	if base := strings.TrimRight(c.BaseURL, "/"); base != strings.TrimRight(DefaultBaseURL, "/") {
		vars = append(vars, [2]string{"SENDIO_BASE_URL", base})
	}
	if err := writeEnvFile(path, existing, vars); err != nil {
		// Nothing holds the token now, so the key would only be clutter.
		_, _ = c.Do(ctx, &api.Request{Method: "DELETE", Path: "/api-keys/" + key.ID})
		return api.Errorf(api.ExitUsage, "file_error", "%v (the new key was deleted again)", err)
	}

	res := map[string]any{"file": o.file, "key_id": key.ID, "key_name": name, "permission": o.permission, "from": from}
	if o.domain != "" {
		res["domain"] = o.domain
	}
	var vercelErr error
	if o.vercel {
		var set []string
		for _, v := range vars {
			args := []string{"env", "add", v[0], "--environment", "production,preview", "--force", "--yes"}
			if v[0] == "SENDIO_API_KEY" {
				args = append(args, "--sensitive")
			}
			// The value goes in on stdin, never in the arguments (ps would show it).
			old := a.Stdin
			a.Stdin = strings.NewReader(v[1])
			err := a.RunCmd("vercel", args...)
			a.Stdin = old
			if err != nil {
				vercelErr = &api.Error{Exit: api.ExitAPI, Code: "vercel_failed", Message: fmt.Sprintf("vercel env add %s failed: %v", v[0], err), Hint: "The key is in " + o.file + "; add the variables in the Vercel dashboard or with vercel env add."}
				break
			}
			set = append(set, v[0])
		}
		res["vercel"] = map[string]any{"environments": []string{"production", "preview"}, "variables": set}
	}

	p := a.P()
	if err := p.Result(res, func(w io.Writer) {
		p.Success("Created key %q (%s) and wrote %s (mode 600).", name, o.permission, o.file)
		fmt.Fprintf(w, "  SENDIO_FROM=%s\n", from)
		if o.vercel && vercelErr == nil {
			p.Success("Set the variables on Vercel for production and preview. Redeploy to use them.")
		}
	}); err != nil {
		return err
	}
	if warn != "" {
		p.Warn("%s", warn)
	}
	return vercelErr
}

// envPullSender picks the domain id to scope the key to (only with --domain)
// and the From address.
func (a *App) envPullSender(ctx context.Context, c *api.Client, want string) (domainID, from, warn string, err error) {
	resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/domains", Query: map[string][]string{"limit": {"100"}}})
	var page struct {
		Data []struct{ ID, Name, Status string } `json:"data"`
	}
	if err == nil {
		err = resp.Decode(&page)
	}
	if err != nil {
		if want != "" {
			return "", "", "", err
		}
		// A sending-only credential cannot list domains; fall back to the test sender.
		page.Data = nil
	}
	if want != "" {
		for _, d := range page.Data {
			if strings.EqualFold(d.Name, want) {
				if d.Status != "verified" {
					warn = fmt.Sprintf("%s is %s, not verified yet: sends fail until it is (sendio domains verify %s).", d.Name, d.Status, d.ID)
				}
				return d.ID, "onboarding@" + strings.ToLower(d.Name), warn, nil
			}
		}
		return "", "", "", &api.Error{Exit: api.ExitNotFound, Code: "not_found", Message: fmt.Sprintf("No domain named %s in this team.", want), Hint: "sendio domains list"}
	}
	for _, d := range page.Data {
		if d.Status == "verified" {
			return "", "onboarding@" + strings.ToLower(d.Name), "", nil
		}
	}
	return "", "onboarding@send.io", "No verified domain yet, so SENDIO_FROM is onboarding@send.io, which only sends to test addresses such as delivered@send.io. Add a domain with sendio domains create.", nil
}

// writeEnvFile drops the lines that set vars and appends the new values,
// keeping every other line. It writes a temp file (mode 600) and renames it
// over path, so a crash never leaves half a file.
func writeEnvFile(path string, existing []byte, vars [][2]string) error {
	var keep []string
	for _, l := range strings.Split(strings.TrimRight(string(existing), "\n"), "\n") {
		if l != "" || len(keep) > 0 {
			if !envVarLine.MatchString(l) {
				keep = append(keep, l)
			}
		}
	}
	for _, v := range vars {
		keep = append(keep, v[0]+"="+v[1])
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".env-pull-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(strings.Join(keep, "\n") + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
