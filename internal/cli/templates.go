package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"send.io/cli/internal/api"
	"send.io/cli/internal/out"
)

// templateMeta is meta.json in a pulled template folder.
type templateMeta struct {
	ID          string        `json:"id,omitempty"`
	Name        string        `json:"name"`
	Alias       string        `json:"alias,omitempty"`
	Subject     string        `json:"subject,omitempty"`
	From        string        `json:"from,omitempty"`
	ReplyTo     any           `json:"reply_to,omitempty"`
	PreviewText string        `json:"preview_text,omitempty"`
	Variables   []templateVar `json:"variables"`
	Engine      string        `json:"engine,omitempty"`
}

type templateVar struct {
	Key           string `json:"key"`
	Type          string `json:"type"`
	FallbackValue any    `json:"fallback_value,omitempty"`
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		return "template"
	}
	return s
}

func metaFrom(t map[string]any) templateMeta {
	m := templateMeta{ID: str(t, "id"), Name: str(t, "name"), Alias: str(t, "alias"), Subject: str(t, "subject"), From: str(t, "from"),
		PreviewText: str(t, "preview_text"), Engine: str(t, "template_engine"), Variables: []templateVar{}}
	if rt := t["reply_to"]; rt != nil {
		if l, ok := rt.([]any); !ok || len(l) > 0 {
			m.ReplyTo = rt
		}
	}
	if vs, ok := t["variables"].([]any); ok {
		for _, v := range vs {
			vm, _ := v.(map[string]any)
			m.Variables = append(m.Variables, templateVar{Key: str(vm, "key"), Type: str(vm, "type"), FallbackValue: vm["fallback_value"]})
		}
	}
	return m
}

const metaHelp = `meta.json looks like this (written by "templates pull"):

  {
    "id": "6f1c...",                (set by pull or the first push)
    "name": "Welcome",              (required)
    "alias": "welcome",             (matches the template on push)
    "subject": "Hi {{{name}}}",
    "from": "Acme <hi@acme.dev>",
    "reply_to": ["help@acme.dev"],
    "preview_text": "...",
    "variables": [
      {"key": "name", "type": "string", "fallback_value": "friend"}
    ],
    "engine": "simple"              (simple or handlebars)
  }

A variable needs "key" and "type". The type is string or number, or with
"engine": "handlebars" also boolean, object or array. "fallback_value" is
optional. template.html must not be empty.`

func (a *App) addTemplateCommands(root *cobra.Command) {
	templates := a.group(root, []string{"templates"})
	var force bool
	pull := &cobra.Command{
		Use:   "pull <dir>",
		Short: "Download every template into <dir>/<alias>/ (template.html, template.txt, meta.json)",
		Long: `Download templates as folders you can keep in git:

  <dir>/<alias or name>/template.html
  <dir>/<alias or name>/template.txt
  <dir>/<alias or name>/meta.json   (name, alias, subject, from, reply_to,
                                     preview_text, variables, engine)

Edit them and run "sendio templates push <dir>".

Pull never overwrites a file you changed since the last pull or push: it
stops and lists the files instead (nothing is written). Push your changes
first, or pass --force to replace them with the version on send.io. Pull
keeps what it wrote in .sendio-state.json in each folder to tell your
edits apart from changes made on send.io.

` + metaHelp,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.templatesPull(cmd.Context(), args[0], force) },
	}
	pull.Flags().BoolVar(&force, "force", false, "overwrite local files you changed since the last pull or push")
	templates.AddCommand(pull)

	var publish bool
	push := &cobra.Command{
		Use:   "push <dir>",
		Short: "Create or update templates from folders (matched by alias), with a diff summary",
		Long: `Push template folders (as written by "templates pull") to send.io. <dir> is
one template folder or a folder of them. Each is matched to an existing
template by alias (else by the id in meta.json) and updated when it
differs, or created. --publish publishes each changed template.
--dry-run shows the plan and the exact requests without sending them.

Every folder is checked before anything is sent: one mistake in any
folder stops the push with every problem listed, each named by its
folder. If send.io refuses a template part way through, the push stops
there, prints what was already pushed and names the template that failed;
fix it and run push again (templates already pushed show "unchanged").

` + metaHelp,
		Args:        exactArgs(1),
		Annotations: map[string]string{annWrite: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.templatesPush(cmd.Context(), args[0], publish)
		},
	}
	push.Flags().BoolVar(&publish, "publish", false, "publish each created or updated template")
	templates.AddCommand(push)
}

// templateState is .sendio-state.json in a template folder: the sha256 of
// each file as pull or push last wrote or sent it. Pull compares a local
// file with it to tell a local edit (refuse to overwrite) from a file that
// is only out of date (safe to replace). SENDIO-1041.
type templateState struct {
	Files map[string]string `json:"files"`
}

const templateStateFile = ".sendio-state.json"

func fileHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func readTemplateState(folder string) templateState {
	st := templateState{Files: map[string]string{}}
	if b, err := os.ReadFile(filepath.Join(folder, templateStateFile)); err == nil {
		_ = json.Unmarshal(b, &st)
		if st.Files == nil {
			st.Files = map[string]string{}
		}
	}
	return st
}

func writeTemplateState(folder string, st templateState) error {
	b, _ := out.MarshalIndent(st)
	return os.WriteFile(filepath.Join(folder, templateStateFile), append(b, '\n'), 0o644)
}

// safeFolderName keeps a pulled folder inside the pull directory whatever
// the alias holds.
func safeFolderName(alias, name string) string {
	if alias != "" && alias != "." && alias != ".." && !strings.ContainsAny(alias, `/\`) {
		return alias
	}
	if alias != "" {
		return slug(alias)
	}
	return slug(name)
}

// pulledTemplate is one template's files as pull will write them (nil
// content: the file is removed).
type pulledTemplate struct {
	id, name, alias, folder string
	files                   map[string][]byte
}

// localEdits lists the files in pt.folder that pull would overwrite or
// remove although they were changed since the last pull or push.
func (pt pulledTemplate) localEdits() []string {
	st := readTemplateState(pt.folder)
	var edits []string
	for _, name := range sortedKeys(pt.files) {
		want := pt.files[name]
		cur, err := os.ReadFile(filepath.Join(pt.folder, name))
		if err != nil {
			continue // missing: nothing to lose
		}
		if want != nil && bytes.Equal(cur, want) {
			continue
		}
		if h, ok := st.Files[name]; ok && h == fileHash(cur) {
			continue // as last pulled or pushed: only out of date
		}
		edits = append(edits, filepath.Join(pt.folder, name))
	}
	return edits
}

func (a *App) templatesPull(ctx context.Context, dir string, force bool) error {
	c, err := a.Client(true)
	if err != nil {
		return err
	}
	root := a.path(dir)
	var ids []string
	err = c.Paginate(ctx, &api.Request{Method: "GET", Path: "/templates"}, 100, 0, func(raw json.RawMessage) error {
		var t struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &t)
		ids = append(ids, t.ID)
		return nil
	})
	if err != nil {
		return err
	}
	// Fetch everything first and write nothing until every folder is known
	// to be safe to write: a pull that stops for a local edit changes no file.
	used := map[string]bool{}
	var pulled []pulledTemplate
	for _, id := range ids {
		resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/templates/" + url.PathEscape(id)})
		if err != nil {
			return err
		}
		var t map[string]any
		if err := resp.Decode(&t); err != nil {
			return api.Errorf(api.ExitAPI, "invalid_response", "template %s: %v", id, err)
		}
		meta := metaFrom(t)
		name := safeFolderName(meta.Alias, meta.Name)
		if used[name] {
			name += "-" + strings.SplitN(id, "-", 2)[0]
		}
		used[name] = true
		mb, _ := out.MarshalIndent(meta)
		files := map[string][]byte{"meta.json": append(mb, '\n'), "template.html": []byte(str(t, "html")), "template.txt": nil}
		if s := str(t, "text"); s != "" {
			files["template.txt"] = []byte(s)
		}
		pulled = append(pulled, pulledTemplate{id: id, name: meta.Name, alias: meta.Alias, folder: filepath.Join(root, name), files: files})
	}
	var edits []string
	for _, pt := range pulled {
		edits = append(edits, pt.localEdits()...)
	}
	if len(edits) > 0 && !force {
		if !a.Interactive() {
			return &api.Error{Exit: api.ExitUsage, Code: "local_changes",
				Message: fmt.Sprintf("Pull would overwrite %d file(s) you changed since the last pull or push: %s. Nothing was written.", len(edits), strings.Join(edits, ", ")),
				Hint:    "Push your changes first with `sendio templates push " + dir + "`, or pass --force to replace them with the version on send.io."}
		}
		for _, e := range edits {
			a.P().Warn("changed locally: %s", e)
		}
		ok := false
		ferr := huh.NewForm(huh.NewGroup(huh.NewConfirm().Title(fmt.Sprintf("Overwrite %d locally changed file(s) with the version on send.io?", len(edits))).
			Affirmative("Overwrite").Negative("Cancel").Value(&ok))).WithTheme(a.huhTheme()).WithShowHelp(false).Run()
		if ferr != nil || !ok {
			return &api.Error{Exit: api.ExitUsage, Code: "canceled", Message: "Canceled. Nothing was written."}
		}
	}
	results := []any{}
	for _, pt := range pulled {
		if err := os.MkdirAll(pt.folder, 0o755); err != nil {
			return api.Errorf(api.ExitUsage, "write_failed", "%v", err)
		}
		st := templateState{Files: map[string]string{}}
		written := []string{}
		for _, name := range sortedKeys(pt.files) {
			b := pt.files[name]
			fp := filepath.Join(pt.folder, name)
			if b == nil {
				_ = os.Remove(fp)
				continue
			}
			if err := os.WriteFile(fp, b, 0o644); err != nil {
				return api.Errorf(api.ExitUsage, "write_failed", "%v", err)
			}
			st.Files[name] = fileHash(b)
			written = append(written, name)
		}
		if err := writeTemplateState(pt.folder, st); err != nil {
			return api.Errorf(api.ExitUsage, "write_failed", "%v", err)
		}
		results = append(results, map[string]any{"id": pt.id, "name": pt.name, "alias": pt.alias, "dir": pt.folder, "files": written})
	}
	return a.P().Result(map[string]any{"dir": root, "templates": results}, func(w io.Writer) {
		a.P().Success("Pulled %d template(s) into %s.", len(results), root)
		a.renderList(w, results, []string{"alias", "name", "dir"}, false)
	})
}

// templateDirs returns dir itself when it holds meta.json, else its
// subfolders that do.
func templateDirs(dir string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(dir, "meta.json")); err == nil {
		return []string{dir}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var outd []string
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "meta.json")); err == nil {
				outd = append(outd, filepath.Join(dir, e.Name()))
			}
		}
	}
	sort.Strings(outd)
	return outd, nil
}

func templateBody(m templateMeta, html, text string) map[string]any {
	b := map[string]any{"name": m.Name, "html": html}
	put := func(k, v string) {
		if v != "" {
			b[k] = v
		}
	}
	put("alias", m.Alias)
	put("subject", m.Subject)
	put("from", m.From)
	put("preview_text", m.PreviewText)
	put("text", text)
	put("template_engine", m.Engine)
	if m.ReplyTo != nil {
		b["reply_to"] = m.ReplyTo
	}
	vars := []any{}
	for _, v := range m.Variables {
		vm := map[string]any{"key": v.Key, "type": v.Type}
		if v.FallbackValue != nil {
			vm["fallback_value"] = v.FallbackValue
		}
		vars = append(vars, vm)
	}
	b["variables"] = vars
	return b
}

func lineDelta(old, new string) string {
	count := func(s string) map[string]int {
		m := map[string]int{}
		for _, l := range strings.Split(s, "\n") {
			m[l]++
		}
		return m
	}
	o, n := count(old), count(new)
	add, del := 0, 0
	for l, c := range n {
		if d := c - o[l]; d > 0 {
			add += d
		}
	}
	for l, c := range o {
		if d := c - n[l]; d > 0 {
			del += d
		}
	}
	return fmt.Sprintf("+%d/-%d lines", add, del)
}

// templateChanges lists the fields that differ between the folder and the API.
func templateChanges(cur templateMeta, curHTML, curText string, want templateMeta, html, text string) []string {
	var ch []string
	cmp := func(name, a, b string) {
		if a != b {
			ch = append(ch, name)
		}
	}
	cmp("name", cur.Name, want.Name)
	cmp("alias", cur.Alias, want.Alias)
	cmp("subject", cur.Subject, want.Subject)
	cmp("from", cur.From, want.From)
	cmp("preview_text", cur.PreviewText, want.PreviewText)
	if want.Engine != "" {
		cmp("engine", cur.Engine, want.Engine)
	}
	if !reflect.DeepEqual(out.Normalize(cur.ReplyTo), out.Normalize(want.ReplyTo)) && !(isEmptyList(cur.ReplyTo) && isEmptyList(want.ReplyTo)) {
		ch = append(ch, "reply_to")
	}
	if curHTML != html {
		ch = append(ch, "html ("+lineDelta(curHTML, html)+")")
	}
	if curText != text {
		ch = append(ch, "text ("+lineDelta(curText, text)+")")
	}
	cv, _ := json.Marshal(out.Normalize(cur.Variables))
	wv, _ := json.Marshal(out.Normalize(want.Variables))
	if string(cv) != string(wv) {
		ch = append(ch, "variables")
	}
	return ch
}

func isEmptyList(v any) bool {
	if v == nil {
		return true
	}
	l, ok := v.([]any)
	return ok && len(l) == 0
}

// templateFolder is one folder read and checked before a push.
type templateFolder struct {
	dir, label string
	meta       templateMeta
	html, text string
	hasText    bool
	metaBytes  []byte
}

var (
	metaKeys = map[string]bool{"id": true, "name": true, "alias": true, "subject": true, "from": true, "reply_to": true,
		"preview_text": true, "variables": true, "engine": true}
	metaKeyHints = map[string]string{"template_engine": "engine", "html": "template.html (a file next to meta.json)",
		"text": "template.txt (a file next to meta.json)", "vars": "variables"}
	varKeys     = map[string]bool{"key": true, "type": true, "fallback_value": true}
	varKeyHints = map[string]string{"fallback": "fallback_value", "default": "fallback_value", "default_value": "fallback_value",
		"fallbackValue": "fallback_value", "name": "key"}
)

// checkTemplateFolder reads a template folder and lists every mistake the
// API would refuse (or silently drop), so a push stops before it sends
// anything instead of failing part way (SENDIO-1041).
func checkTemplateFolder(d string) (*templateFolder, []string) {
	tf := &templateFolder{dir: d, label: filepath.Base(d)}
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	mb, err := os.ReadFile(filepath.Join(d, "meta.json"))
	if err != nil {
		bad("cannot read meta.json: %v", err)
		return tf, problems
	}
	tf.metaBytes = mb
	var raw map[string]any
	if err := json.Unmarshal(mb, &raw); err != nil {
		bad("meta.json is not valid JSON: %v", err)
		return tf, problems
	}
	if err := json.Unmarshal(mb, &tf.meta); err != nil {
		bad("meta.json: %v", err)
		return tf, problems
	}
	if tf.meta.Alias != "" {
		tf.label = tf.meta.Alias
	}
	for _, k := range sortedKeys(raw) {
		if metaKeys[k] {
			continue
		}
		if h, ok := metaKeyHints[k]; ok {
			bad("meta.json: unknown field %q, use %s", k, h)
		} else {
			bad("meta.json: unknown field %q (allowed: id, name, alias, subject, from, reply_to, preview_text, variables, engine)", k)
		}
	}
	if tf.meta.Name == "" {
		tf.meta.Name = filepath.Base(d)
	}
	if tf.meta.Variables == nil {
		tf.meta.Variables = []templateVar{}
	}
	handlebars := false
	switch tf.meta.Engine {
	case "", "simple":
	case "handlebars":
		handlebars = true
	default:
		bad("meta.json: engine must be simple or handlebars, not %q", tf.meta.Engine)
	}
	rawVars, _ := raw["variables"].([]any)
	if len(rawVars) > 50 {
		bad("meta.json: at most 50 variables are allowed, found %d", len(rawVars))
	}
	seen := map[string]bool{}
	for i, rv := range rawVars {
		vm, ok := rv.(map[string]any)
		if !ok {
			bad("meta.json: variables[%d] must be an object like {\"key\": \"name\", \"type\": \"string\"}", i)
			continue
		}
		key, _ := vm["key"].(string)
		where := fmt.Sprintf("variables[%d]", i)
		if key != "" {
			where = fmt.Sprintf("variable %q", key)
		}
		for _, k := range sortedKeys(vm) {
			if varKeys[k] {
				continue
			}
			if h, ok := varKeyHints[k]; ok {
				bad("meta.json: %s has unknown field %q, use %q", where, k, h)
			} else {
				bad("meta.json: %s has unknown field %q (allowed: key, type, fallback_value)", where, k)
			}
		}
		if key == "" {
			bad("meta.json: %s needs a \"key\"", where)
		} else if seen[key] {
			bad("meta.json: variable %q is declared twice", key)
		}
		seen[key] = true
		typ, _ := vm["type"].(string)
		switch {
		case typ == "":
			bad("meta.json: %s needs a \"type\" (string or number)", where)
		case handlebars && typ != "string" && typ != "number" && typ != "boolean" && typ != "object" && typ != "array":
			bad("meta.json: %s type must be string, number, boolean, object or array, not %q", where, typ)
		case !handlebars && typ != "string" && typ != "number":
			bad("meta.json: %s type must be string or number, not %q (boolean, object and array need \"engine\": \"handlebars\")", where, typ)
		}
	}
	htmlB, err := os.ReadFile(filepath.Join(d, "template.html"))
	switch {
	case err != nil:
		bad("needs template.html: %v", err)
	case strings.TrimSpace(string(htmlB)) == "":
		bad("template.html is empty")
	}
	tf.html = string(htmlB)
	if textB, err := os.ReadFile(filepath.Join(d, "template.txt")); err == nil {
		tf.text, tf.hasText = string(textB), true
	}
	return tf, problems
}

func (a *App) templatesPush(ctx context.Context, dir string, publish bool) error {
	c, err := a.Client(true)
	if err != nil {
		return err
	}
	dirs, err := templateDirs(a.path(dir))
	if err != nil {
		return api.UsageError("%v", err)
	}
	if len(dirs) == 0 {
		return api.UsageError("no template folders (with meta.json) in %s", dir)
	}
	// Check every folder before sending anything: one bad folder stops the
	// whole push with all problems listed, each named by its template.
	var folders []*templateFolder
	var problems []string
	for _, d := range dirs {
		tf, ps := checkTemplateFolder(d)
		for _, p := range ps {
			problems = append(problems, tf.label+": "+p)
		}
		folders = append(folders, tf)
	}
	if len(problems) > 0 {
		return &api.Error{Exit: api.ExitUsage, Code: "invalid_template",
			Message: "Nothing was pushed. Fix these first: " + strings.Join(problems, "; "),
			Hint:    "Run `sendio templates push --help` for the meta.json format, or `sendio templates pull <dir>` for an example."}
	}
	var planned []any
	if a.g.dryRun {
		c.OnDryRun = func(r *http.Request, body []byte) {
			var bv any = string(body)
			if v, err := decodeJSON(string(body)); err == nil {
				bv = out.Normalize(v)
			}
			planned = append(planned, map[string]any{"method": r.Method, "url": r.URL.String(), "body": bv})
		}
	}
	results := []any{}
	var failure error
	for i, tf := range folders {
		res, err := a.pushOne(ctx, c, tf, publish)
		if err != nil {
			e := *api.AsError(err)
			e.Message = fmt.Sprintf("Template %s: %s", tf.label, e.Message)
			done := 0
			for _, r := range results {
				if act := str(r.(map[string]any), "action"); act != "unchanged" {
					done++
				}
			}
			if done > 0 {
				e.Hint = fmt.Sprintf("%d template(s) before it were already pushed (listed in the output). Fix %s and run push again: pushed templates show as unchanged.", done, filepath.Join(tf.dir, "meta.json"))
			} else {
				e.Hint = "Nothing was changed on send.io. Fix " + tf.label + " and run push again."
			}
			results = append(results, map[string]any{"template": tf.label, "dir": tf.dir, "action": "failed", "error": api.AsError(err).Message, "changes": []string{}})
			for _, rest := range folders[i+1:] {
				results = append(results, map[string]any{"template": rest.label, "dir": rest.dir, "action": "skipped", "changes": []string{}})
			}
			failure = &e
			break
		}
		results = append(results, res)
	}
	summary := map[string]any{"dry_run": a.g.dryRun, "templates": results}
	if a.g.dryRun {
		if planned == nil {
			planned = []any{}
		}
		summary["requests"] = planned
	}
	if perr := a.P().Result(summary, func(w io.Writer) {
		p := a.P()
		rows := [][]string{}
		for _, r := range results {
			m := r.(map[string]any)
			chs, _ := m["changes"].([]string)
			rows = append(rows, []string{str(m, "template"), a.actionCell(str(m, "action")), dash(strings.Join(chs, ", "))})
		}
		p.Table(w, []string{"template", "action", "changes"}, rows)
		if a.g.dryRun {
			fmt.Fprintln(w, p.S().Warn.Render("\nDry run: nothing was sent. Requests that would be made:"))
			for _, r := range planned {
				m := r.(map[string]any)
				fmt.Fprintf(w, "  %s %s\n", str(m, "method"), str(m, "url"))
			}
		}
	}); perr != nil {
		return perr
	}
	return failure
}

func (a *App) actionCell(s string) string {
	st := a.P().S()
	switch s {
	case "created", "would create":
		return st.OK.Render(s)
	case "updated", "would update", "published", "updated+published", "created+published":
		return st.Warn.Render(s)
	default:
		return st.Dim.Render(s)
	}
}

func (a *App) pushOne(ctx context.Context, c *api.Client, tf *templateFolder, publish bool) (map[string]any, error) {
	d, want, html, text := tf.dir, tf.meta, tf.html, tf.text
	res := map[string]any{"template": tf.label, "dir": d, "changes": []string{}}
	ref := want.Alias
	if ref == "" {
		ref = want.ID
	}
	var cur map[string]any
	if ref != "" {
		resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/templates/" + url.PathEscape(ref)})
		switch {
		case err == nil:
			_ = resp.Decode(&cur)
		case api.IsStatus(err, 404):
		default:
			return nil, err
		}
	}
	body := templateBody(want, html, text)
	dry := func(err error) bool { return errors.Is(err, api.ErrDryRun) }
	if cur == nil {
		res["action"] = "created"
		resp, err := c.Do(ctx, &api.Request{Method: "POST", Path: "/templates", JSON: body})
		if dry(err) {
			res["action"] = "would create"
			if publish {
				res["action"] = "would create+publish"
			}
			return res, nil
		}
		if err != nil {
			return nil, err
		}
		var created map[string]any
		_ = resp.Decode(&created)
		res["id"] = str(created, "id")
		if want.ID == "" && str(created, "id") != "" {
			want.ID = str(created, "id")
			nb, _ := out.MarshalIndent(want)
			tf.metaBytes = append(nb, '\n')
			_ = os.WriteFile(filepath.Join(d, "meta.json"), tf.metaBytes, 0o644)
		}
	} else {
		id := str(cur, "id")
		res["id"] = id
		changes := templateChanges(metaFrom(cur), str(cur, "html"), str(cur, "text"), want, html, text)
		res["changes"] = changes
		if len(changes) == 0 {
			res["action"] = "unchanged"
			if publish && cur["has_unpublished_versions"] == true {
				if _, err := c.Do(ctx, &api.Request{Method: "POST", Path: "/templates/" + url.PathEscape(id) + "/publish"}); dry(err) {
					res["action"] = "would publish"
				} else if err != nil {
					return nil, err
				} else {
					res["action"] = "published"
				}
			}
			if !a.g.dryRun {
				a.recordPushed(tf)
			}
			return res, nil
		}
		res["action"] = "updated"
		if _, err := c.Do(ctx, &api.Request{Method: "PATCH", Path: "/templates/" + url.PathEscape(id), JSON: body}); dry(err) {
			res["action"] = "would update"
			if publish {
				_, _ = c.Do(ctx, &api.Request{Method: "POST", Path: "/templates/" + url.PathEscape(id) + "/publish"})
				res["action"] = "would update+publish"
			}
			return res, nil
		} else if err != nil {
			return nil, err
		}
	}
	a.recordPushed(tf)
	// send.io stores template HTML without scripts, event handlers or
	// javascript: links. Say so when that changed what was pushed, instead
	// of leaving it for the next pull to reveal (SENDIO-1041).
	if resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/templates/" + url.PathEscape(str(res, "id"))}); err == nil {
		var saved map[string]any
		if resp.Decode(&saved) == nil && saved != nil {
			if _, ok := saved["html"]; ok && str(saved, "html") != html {
				msg := "send.io removed scripts, event handlers or javascript: links from template.html when saving it (email HTML cannot run code); run `sendio templates pull` to see the stored version"
				res["warnings"] = []string{msg}
				a.P().Warn("%s: %s", tf.label, msg)
			}
		}
	}
	if publish {
		if _, err := c.Do(ctx, &api.Request{Method: "POST", Path: "/templates/" + url.PathEscape(str(res, "id")) + "/publish"}); err != nil {
			return nil, err
		}
		res["action"] = str(res, "action") + "+published"
	}
	return res, nil
}

// recordPushed notes the folder's files as in sync with send.io, so the
// next pull replaces them without calling them local edits.
func (a *App) recordPushed(tf *templateFolder) {
	st := readTemplateState(tf.dir)
	st.Files["meta.json"] = fileHash(tf.metaBytes)
	st.Files["template.html"] = fileHash([]byte(tf.html))
	if tf.hasText {
		st.Files["template.txt"] = fileHash([]byte(tf.text))
	} else {
		delete(st.Files, "template.txt")
	}
	_ = writeTemplateState(tf.dir, st)
}
