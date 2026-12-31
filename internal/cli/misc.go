package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"send.io/cli/internal/api"
	"send.io/cli/internal/build"
	"send.io/cli/internal/freeinbox"
	"send.io/cli/internal/out"
)

func jsonLine(v any) (string, error) {
	b, err := out.Marshal(v)
	return string(b), err
}

// openTargets are the pages `sendio open` knows (paths on the web app).
// They are the console's own paths (frontend/console app/config/routes.tsx),
// not the old ones it redirects from.
var openTargets = map[string]string{
	"dashboard": "/dashboard", "logs": "/logs", "domains": "/domains", "api-keys": "/integrations/api-keys", "docs": "/docs",
	"emails": "/logs?view=emails", "templates": "/templates", "transactional": "/transactional", "contacts": "/contacts", "broadcasts": "/broadcasts",
	"webhooks": "/integrations/webhooks", "automations": "/automations", "settings": "/settings/account", "mcp": "/docs/mcp", "cli": "/docs/cli",
	"mailboxes": "/mailboxes", "unibox": "/unibox", "billing": "/settings/billing", "integrations": "/integrations",
}

func (a *App) addMiscCommands(root *cobra.Command) {
	root.AddCommand(&cobra.Command{
		Use: "version", Short: "Print the CLI version", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			v := map[string]any{"version": build.Version, "commit": build.Commit, "date": build.Date, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH}
			return a.P().Result(v, func(w io.Writer) {
				fmt.Fprintf(w, "sendio %s (commit %s, built %s, %s %s/%s)\n", build.Version, build.Commit, build.Date, runtime.Version(), runtime.GOOS, runtime.GOARCH)
			})
		},
	})

	targets := sortedKeys(openTargets)
	root.AddCommand(&cobra.Command{
		Use:       "open [" + strings.Join(targets, "|") + "]",
		Short:     "Open a send.io dashboard page in the browser",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: targets,
		RunE: func(cmd *cobra.Command, args []string) error {
			t := "dashboard"
			if len(args) == 1 {
				t = args[0]
			}
			path, ok := openTargets[t]
			if !ok {
				return api.UsageError("unknown page %q (one of %s)", t, strings.Join(targets, ", "))
			}
			u := a.appURL() + path
			opened := false
			if !a.P().Machine && a.OpenURL != nil {
				opened = a.OpenURL(u) == nil
			}
			return a.P().Result(map[string]any{"url": u, "opened": opened}, func(w io.Writer) {
				if opened {
					a.P().Success("Opened %s", u)
				} else {
					fmt.Fprintln(w, u)
				}
			})
		},
	})

	var install bool
	comp := &cobra.Command{
		Use:       "completion bash|zsh|fish|powershell",
		Short:     "Print (or --install) the shell completion script",
		Args:      exactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			var buf bytes.Buffer
			var err error
			var dest string
			switch args[0] {
			case "bash":
				err = root.GenBashCompletionV2(&buf, true)
				dest = a.home(".local", "share", "bash-completion", "completions", "sendio")
			case "zsh":
				err = root.GenZshCompletion(&buf)
				dest = a.home(".zfunc", "_sendio")
			case "fish":
				err = root.GenFishCompletion(&buf, true)
				dest = a.home(".config", "fish", "completions", "sendio.fish")
			case "powershell":
				err = root.GenPowerShellCompletionWithDesc(&buf)
			default:
				return api.UsageError("unknown shell %q (bash, zsh, fish, powershell)", args[0])
			}
			if err != nil {
				return err
			}
			if !install {
				_, err := a.Stdout.Write(buf.Bytes())
				return err
			}
			if dest == "" {
				return a.P().Result(map[string]any{"installed": false, "hint": "Add `sendio completion powershell | Out-String | Invoke-Expression` to your $PROFILE."}, func(w io.Writer) {
					fmt.Fprintln(w, "Add this line to your PowerShell $PROFILE:\n  sendio completion powershell | Out-String | Invoke-Expression")
				})
			}
			if a.g.dryRun {
				return a.P().Result(map[string]any{"installed": false, "path": dest, "dry_run": true}, func(w io.Writer) { fmt.Fprintf(w, "Would write %s\n", dest) })
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return api.Errorf(api.ExitAPI, "write_failed", "%v", err)
			}
			if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
				return api.Errorf(api.ExitAPI, "write_failed", "%v", err)
			}
			hint := ""
			switch args[0] {
			case "zsh":
				hint = "Make sure ~/.zshrc has: fpath=(~/.zfunc $fpath); autoload -U compinit; compinit"
			case "bash":
				hint = "Needs the bash-completion package; open a new shell."
			}
			return a.P().Result(map[string]any{"installed": true, "path": dest, "hint": hint}, func(w io.Writer) {
				a.P().Success("Installed %s completion to %s", args[0], dest)
				if hint != "" {
					fmt.Fprintln(w, hint)
				}
			})
		},
	}
	comp.Flags().BoolVar(&install, "install", false, "write the script to the shell's completion folder")
	root.AddCommand(comp)

	root.AddCommand(&cobra.Command{
		Use:   "commands",
		Short: "List every command with its flags (use --json for agents)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tree := commandTree(root)
			return a.P().Result(tree, func(w io.Writer) { printTree(w, a, root, 0) })
		},
	})
}

type flagInfo struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default,omitempty"`
	Usage     string `json:"usage"`
	// Required: the command refuses to run without it (the help shows
	// [required]). SENDIO-1271.
	Required bool `json:"required,omitempty"`
	// Values: the only values the flag accepts.
	Values []string `json:"values,omitempty"`
}

// flagRequired and flagValues are pflag annotations: a required flag
// (checked by the command itself, so --data can still supply the value)
// and the fixed values a flag accepts (shell completion offers them).
const (
	flagRequired = "sendio/required"
	flagValues   = "sendio/values"
)

// markFlag records a flag's required mark and fixed values, and registers
// shell completion for the values.
func markFlag(cmd *cobra.Command, name string, required bool, values []string) {
	f := cmd.Flags().Lookup(name)
	if f == nil {
		return
	}
	if f.Annotations == nil {
		f.Annotations = map[string][]string{}
	}
	if required {
		f.Annotations[flagRequired] = []string{"true"}
	}
	if len(values) > 0 {
		f.Annotations[flagValues] = values
		_ = cmd.RegisterFlagCompletionFunc(name, cobra.FixedCompletions(values, cobra.ShellCompDirectiveNoFileComp))
	}
}

type cmdInfo struct {
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Use         string     `json:"usage"`
	Short       string     `json:"description"`
	Aliases     []string   `json:"aliases,omitempty"`
	Flags       []flagInfo `json:"flags,omitempty"`
	Method      string     `json:"method,omitempty"`
	APIPath     string     `json:"api_path,omitempty"`
	MCPTool     string     `json:"mcp_tool,omitempty"`
	Writes      bool       `json:"writes,omitempty"`
	Destructive bool       `json:"destructive,omitempty"`
	Paginated   bool       `json:"paginated,omitempty"`
	// PersistentFlags are flags a group defines for itself and every
	// command under it (inbox --relay). SENDIO-1265.
	PersistentFlags []flagInfo `json:"persistent_flags,omitempty"`
	Commands        []cmdInfo  `json:"commands,omitempty"`
}

func flagsOf(fs *pflag.FlagSet) []flagInfo {
	var outf []flagInfo
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		d := f.DefValue
		if d == "[]" || d == "false" || d == "0" || d == "0s" {
			d = ""
		}
		outf = append(outf, flagInfo{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: d, Usage: f.Usage,
			Required: len(f.Annotations[flagRequired]) > 0, Values: f.Annotations[flagValues]})
	})
	return outf
}

func describe(c *cobra.Command) cmdInfo {
	ci := cmdInfo{Name: c.Name(), Path: c.CommandPath(), Use: c.UseLine(), Short: c.Short, Aliases: c.Aliases,
		Flags: flagsOf(c.LocalNonPersistentFlags()), Method: c.Annotations[annMethod], APIPath: c.Annotations[annPath],
		MCPTool: c.Annotations[annTool], Writes: c.Annotations[annWrite] == "true", Destructive: c.Annotations[annDestructive] == "true",
		Paginated: c.Annotations[annPaginated] == "true"}
	if c.HasParent() {
		ci.PersistentFlags = flagsOf(c.PersistentFlags())
	}
	subs := c.Commands()
	sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
	for _, s := range subs {
		if s.Hidden || s.Name() == "help" {
			continue
		}
		ci.Commands = append(ci.Commands, describe(s))
	}
	return ci
}

// exitCodes is the exit code table (README "Exit codes").
var exitCodes = map[string]string{
	"0": "ok",
	"1": "API error, including validation errors (HTTP 400, 409, 422: a malformed id, a missing or invalid field), a failed --wait, doctor finding a problem",
	"2": "usage error (bad flags or arguments, missing --yes, a mistake the CLI catches before sending)",
	"3": "auth or permission: the credential is the problem (HTTP 401 such as an invalid, revoked, expired or restricted key; a 403 for a key that lacks a permission; not signed in)",
	"4": "network error or request timeout",
	"5": "not found (HTTP 404)",
	"6": "rate limited (HTTP 429)",
	"7": "--wait/--watch/--timeout ran out",
	"8": "the sender cannot send now: mailbox paused, free mailbox daily cap reached, workspace suspended",
	"9": "refused (HTTP 403) for a reason other than the credential, e.g. sending from a domain that is not verified yet",
}

// envVars are the environment variables the CLI reads (SENDIO-1265).
var envVars = []map[string]string{
	{"name": "SENDIO_API_KEY", "description": "API key for this command (like --api-key)"},
	{"name": "SENDIO_BASE_URL", "description": "API origin (like --base-url)"},
	{"name": "SENDIO_APP_URL", "description": "web app origin used for links (default: derived from the API origin, api.X to app.X)"},
	{"name": "SENDIO_PROFILE", "description": "profile to use (like -p)"},
	{"name": "SENDIO_AGENT", "description": "agent mode: auto, yes or no (like --agent)"},
	{"name": "SENDIO_REQUEST_TIMEOUT", "description": "API request timeout, e.g. 30s (like --request-timeout, default 60s)"},
	{"name": "SENDIO_CONFIG_DIR", "description": "folder of config.json and credentials.json (default ~/.config/sendio)"},
	{"name": "SENDIO_CREDENTIAL_STORE", "description": "file: store credentials in a 0600 file, not the OS keyring (like --insecure-storage)"},
	{"name": "SENDIO_HOME", "description": "replaces ~/.sendio, where free inboxes keep their keys and mail (<SENDIO_HOME>/free)"},
	{"name": "SENDIO_FREE_RELAY", "description": "free inbox relay URL (like inbox --relay, default " + freeinbox.DefaultRelay + ")"},
	{"name": "SENDIO_NO_UPDATE_NOTIFIER", "description": "1: no update notice"},
	{"name": "SENDIO_THEME", "description": "light or dark: terminal colours"},
	{"name": "SENDIO_NO_MOTION", "description": "1: no animation"},
	{"name": "SENDIO_LOGIN_LISTEN", "description": "address for the browser sign-in callback (default 127.0.0.1 on a random port)"},
	{"name": "NO_COLOR", "description": "any value: no colours"},
}

// commandTree describes the whole CLI for agents.
func commandTree(root *cobra.Command) map[string]any {
	d := describe(root)
	return map[string]any{
		"name": "sendio", "version": build.Version,
		"global_flags": flagsOf(root.PersistentFlags()),
		"exit_codes":   exitCodes,
		"environment":  envVars,
		"agent_mode":   "JSON on stdout, errors as {\"error\":{code,message,status}} on stderr, no prompts, destructive commands need --yes",
		"commands":     d.Commands,
	}
}

func printTree(w io.Writer, a *App, c *cobra.Command, depth int) {
	subs := c.Commands()
	sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
	for _, s := range subs {
		if s.Hidden || s.Name() == "help" {
			continue
		}
		name := strings.Repeat("  ", depth) + s.Use
		fmt.Fprintf(w, "%-52s %s\n", name, a.P().S().Dim.Render(s.Short))
		printTree(w, a, s, depth+1)
	}
}
