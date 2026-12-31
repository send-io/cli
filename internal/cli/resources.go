package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"send.io/cli/internal/api"
	"send.io/cli/internal/out"
	"send.io/cli/internal/spec"
)

// Command annotations read by `sendio commands --json`.
const (
	annTool        = "sendio/tool"
	annMethod      = "sendio/method"
	annPath        = "sendio/path"
	annWrite       = "sendio/write"
	annDestructive = "sendio/destructive"
	annPaginated   = "sendio/paginated"
)

// group finds or creates the group command at path under root.
func (a *App) group(root *cobra.Command, path []string) *cobra.Command {
	cur := root
	for i, name := range path {
		var next *cobra.Command
		for _, c := range cur.Commands() {
			if c.Name() == name {
				next = c
				break
			}
		}
		if next == nil {
			key := strings.Join(path[:i+1], " ")
			next = &cobra.Command{Use: name, Short: groupShort[key]}
			cur.AddCommand(next)
		}
		cur = next
	}
	return cur
}

func (a *App) addResourceCommands(root *cobra.Command) {
	for _, rc := range resourceTable {
		if rc.Hand {
			continue
		}
		t, ok := spec.Lookup(rc.Tool)
		if !ok {
			continue // TestEveryToolIsMapped reports it
		}
		parts := strings.Fields(rc.Path)
		parent := a.group(root, parts[:len(parts)-1])
		parent.AddCommand(a.toolCommand(rc, t, parts[len(parts)-1]))
	}
}

// toolBinding ties a command's flags to one API operation.
type toolBinding struct {
	rc    resCmd
	t     spec.Tool
	cmd   *cobra.Command
	flags map[string]string // param → flag name
	strs  map[string]*string
	bools map[string]*bool
	ints  map[string]*int
	lists map[string]*[]string
	objs  map[string]*[]string
	data  string
	all   bool
	// mutate adjusts the request after it is built (tool-specific extras).
	mutate func(req *api.Request, args []string) error
	// prepare adjusts the parameters before required ones are checked and
	// the body is built (tool-specific defaults).
	prepare func(vals map[string]any) error
	// onError may replace an API error with a clearer one.
	onError func(ctx context.Context, c *api.Client, args []string, err error) error
	// human prints the result for people instead of the generic view.
	human func(w io.Writer, v any)
}

func argName(p string) string { return "<" + strings.ReplaceAll(p, "_", "-") + ">" }

func (a *App) toolCommand(rc resCmd, t spec.Tool, verb string) *cobra.Command {
	pp := append(t.PathParams(), rc.Args...)
	use := verb
	for _, p := range pp {
		use += " " + argName(p)
	}
	cmd := &cobra.Command{
		Use:     use,
		Aliases: rc.Aliases,
		Short:   strings.TrimSuffix(t.Description, "."),
		Long:    fmt.Sprintf("%s\n\nAPI: %s %s  (MCP tool: %s)", t.Description, t.Method, t.Path, t.Name),
		Args:    exactArgs(len(pp)),
		Annotations: map[string]string{
			annTool: t.Name, annMethod: t.Method, annPath: t.Path,
		},
	}
	b := a.bindTool(cmd, rc, t)
	if len(pp) > 0 && pp[0] == "id" {
		if list := listToolFor(rc.Path); list != "" {
			cmd.ValidArgsFunction = a.completeIDs(list)
		}
	}
	if hook, ok := toolHooks[t.Name]; ok {
		hook(a, b)
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return a.runTool(cmd.Context(), b, args)
	}
	return cmd
}

// exactArgs is cobra.ExactArgs with a usage error (exit 2).
func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return &api.Error{Exit: api.ExitUsage, Code: "usage_error",
				Message: fmt.Sprintf("%s takes %d argument(s), got %d", cmd.CommandPath(), n, len(args)),
				Hint:    "Usage: " + cmd.UseLine()}
		}
		return nil
	}
}

func isDestructive(rc resCmd, t spec.Tool) bool { return t.Method == "DELETE" || rc.Confirm }

// bindTool registers one flag per non-path parameter.
func (a *App) bindTool(cmd *cobra.Command, rc resCmd, t spec.Tool) *toolBinding {
	b := &toolBinding{rc: rc, t: t, cmd: cmd, flags: map[string]string{}, strs: map[string]*string{}, bools: map[string]*bool{},
		ints: map[string]*int{}, lists: map[string]*[]string{}, objs: map[string]*[]string{}}
	path := map[string]bool{}
	for _, p := range append(t.PathParams(), rc.Args...) {
		path[p] = true
	}
	f := cmd.Flags()
	for _, p := range t.Params {
		if path[p.Name] {
			continue
		}
		name := kebab(p.Name)
		if rn, ok := rc.Flags[p.Name]; ok {
			name = rn
		}
		b.flags[p.Name] = name
		usage := p.Description
		if usage == "" {
			usage = strings.ReplaceAll(p.Name, "_", " ")
		}
		if len(p.Enum) > 0 && !strings.Contains(usage, "|") {
			usage += " (" + strings.Join(p.Enum, "|") + ")"
		}
		if p.Required {
			usage += " [required]"
		}
		switch {
		case p.Type == "boolean":
			b.bools[p.Name] = f.Bool(name, false, usage)
		case p.Type == "integer":
			b.ints[p.Name] = f.Int(name, 0, usage)
		case p.Type == "array" && p.Items == "object":
			b.objs[p.Name] = f.StringArray(name, nil, usage+" (JSON object/array or @file; repeatable)")
		case p.Type == "array":
			b.lists[p.Name] = f.StringSlice(name, nil, usage+" (repeatable or comma-separated)")
		case p.Type == "object":
			b.objs[p.Name] = f.StringArray(name, nil, usage+" (key=value, key:=json, JSON object or @file; repeatable)")
		default:
			if t.Upload == p.Name {
				usage += " (@file or - for stdin)"
			}
			b.strs[p.Name] = f.String(name, "", usage)
		}
		markFlag(cmd, name, p.Required, p.Enum)
	}
	// SENDIO-1342: accept --var as an alias of --variables, so template
	// variables are passed the same way as `emails send` (which uses --var).
	// A normalize func (not a second flag) so --var sets the variables flag
	// itself, and the body builder's Changed("variables") check sees it.
	if f.Lookup("variables") != nil {
		f.SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
			if name == "var" {
				name = "variables"
			}
			return pflag.NormalizedName(name)
		})
	}
	ann := cmd.Annotations
	if api.IsWrite(t.Method) {
		f.StringVar(&b.data, "data", "", "raw JSON request body (JSON, @file.json or - for stdin); flags override its fields")
		ann[annWrite] = "true"
	}
	if isDestructive(rc, t) {
		ann[annDestructive] = "true"
	}
	if t.Paginated() {
		// SENDIO-1289: say what --all changes, so scripts are not surprised.
		f.BoolVar(&b.all, "all", false, "fetch every page; JSON mode prints one item per line (NDJSON) instead of the {data, has_more} object, and --limit sets the page size, not a total")
		ann[annPaginated] = "true"
	}
	return b
}

func (b *toolBinding) changed(param string) bool {
	name, ok := b.flags[param]
	return ok && b.cmd.Flags().Changed(name)
}

// request builds the API request from positional args and flags.
func (b *toolBinding) request(a *App, args []string) (*api.Request, error) {
	t := b.t
	pp := t.PathParams()
	path := t.Path
	for i, p := range pp {
		if i >= len(args) || args[i] == "" {
			return nil, api.UsageError("missing %s", argName(p))
		}
		path = strings.Replace(path, "{"+p+"}", url.PathEscape(args[i]), 1)
	}
	vals := map[string]any{}
	if b.data != "" {
		v, err := a.readJSON("data", b.data)
		if err != nil {
			return nil, err
		}
		m, ok := v.(map[string]any)
		if !ok {
			// Some endpoints take an array body (emails batch).
			if t.Method != "GET" {
				return &api.Request{Method: t.Method, Path: path, JSON: v}, nil
			}
			return nil, api.UsageError("--data must be a JSON object")
		}
		vals = m
	}
	for _, p := range t.Params {
		if !b.changed(p.Name) {
			continue
		}
		flag := b.flags[p.Name]
		switch {
		case b.strs[p.Name] != nil:
			v := *b.strs[p.Name]
			if t.Upload == p.Name || strings.HasPrefix(v, "@") && (p.Name == "html" || p.Name == "text" || p.Name == "csv") || v == "-" {
				s, err := a.readValue(v)
				if err != nil {
					return nil, err
				}
				v = s
			}
			if len(p.Enum) > 0 && !contains(p.Enum, v) {
				return nil, api.UsageError("--%s must be one of %s", flag, strings.Join(p.Enum, ", "))
			}
			if p.Name == "scheduled_at" || p.Name == "scheduledAt" {
				v = parseWhen(v, a.now())
			}
			vals[p.Name] = v
		case b.bools[p.Name] != nil:
			vals[p.Name] = *b.bools[p.Name]
		case b.ints[p.Name] != nil:
			vals[p.Name] = *b.ints[p.Name]
		case b.lists[p.Name] != nil:
			l := splitList(*b.lists[p.Name])
			anyl := make([]any, len(l))
			for i, s := range l {
				anyl[i] = s
			}
			vals[p.Name] = anyl
		case b.objs[p.Name] != nil:
			if vs := *b.objs[p.Name]; p.Nullable && len(vs) == 1 && strings.TrimSpace(vs[0]) == "null" {
				vals[p.Name] = nil // --schema null clears it
			} else if p.Type == "object" {
				m, err := a.objectFlag(flag, *b.objs[p.Name])
				if err != nil {
					return nil, err
				}
				vals[p.Name] = m
			} else {
				l, err := a.objectsFlag(flag, *b.objs[p.Name])
				if err != nil {
					return nil, err
				}
				vals[p.Name] = l
			}
		}
	}
	for i, p := range b.rc.Args {
		if i+len(pp) >= len(args) || args[i+len(pp)] == "" {
			return nil, api.UsageError("missing %s", argName(p))
		}
		vals[p] = args[i+len(pp)]
	}
	if b.prepare != nil {
		if err := b.prepare(vals); err != nil {
			return nil, err
		}
	}
	// An update with nothing to change answered with the unchanged object
	// and exit 0, so a script could not tell it did nothing (SENDIO-1259).
	if t.Method == "PATCH" && len(vals) == len(b.rc.Args) {
		names := []string{}
		for _, p := range t.Params {
			if fl, ok := b.flags[p.Name]; ok {
				names = append(names, "--"+fl)
			}
		}
		if len(names) > 0 {
			return nil, api.UsageError("nothing to update: pass at least one of %s (or --data)", strings.Join(names, ", "))
		}
	}
	for _, p := range t.Params {
		if p.Required && !contains(pp, p.Name) {
			if _, ok := vals[p.Name]; !ok {
				return nil, api.UsageError("missing required flag --%s", b.flags[p.Name])
			}
		}
	}
	// The MCP registry's camelCase names map to the API's snake_case.
	for from, to := range map[string]string{"replyTo": "reply_to", "scheduledAt": "scheduled_at"} {
		if v, ok := vals[from]; ok {
			vals[to] = v
			delete(vals, from)
		}
	}
	req := &api.Request{Method: t.Method, Path: path}
	// idempotency_key (idempotencyKey before SENDIO-1281) is a header.
	for _, name := range []string{"idempotency_key", "idempotencyKey"} {
		if k, ok := vals[name]; ok {
			req.Header = map[string][]string{"Idempotency-Key": {fmt.Sprint(k)}}
			delete(vals, name)
		}
	}
	// GET and DELETE send their flags as query parameters
	// (inboxes delete --keep-mailbox: DELETE /inboxes/{id}?keep_mailbox=true).
	if t.Method == "GET" || t.Method == "DELETE" {
		q := url.Values{}
		for _, k := range sortedKeys(vals) {
			switch v := vals[k].(type) {
			case []any:
				for _, x := range v {
					q.Add(k, fmt.Sprint(x))
				}
			case map[string]any:
				bs, _ := out.Marshal(v)
				q.Set(k, string(bs))
			default:
				q.Set(k, fmt.Sprint(v))
			}
		}
		req.Query = q
	} else if file, ok := vals[t.Upload].(string); t.Upload != "" && ok && file != "" {
		delete(vals, t.Upload)
		raw, ct, err := multipartBody(vals, "file", "contacts.csv", []byte(file))
		if err != nil {
			return nil, err
		}
		req.Raw, req.ContentType = raw, ct
	} else {
		req.JSON = vals
	}
	if b.mutate != nil {
		if err := b.mutate(req, args); err != nil {
			return nil, err
		}
	}
	return req, nil
}

func multipartBody(fields map[string]any, fileField, fileName string, file []byte) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, k := range sortedKeys(fields) {
		v := fields[k]
		s, isStr := v.(string)
		if !isStr {
			bs, _ := out.Marshal(v)
			s = string(bs)
		}
		if err := mw.WriteField(k, s); err != nil {
			return nil, "", err
		}
	}
	fw, err := mw.CreateFormFile(fileField, fileName)
	if err != nil {
		return nil, "", err
	}
	if _, err := fw.Write(file); err != nil {
		return nil, "", err
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// runTool executes a generated resource command.
func (a *App) runTool(ctx context.Context, b *toolBinding, args []string) error {
	req, err := b.request(a, args)
	if err != nil {
		return err
	}
	if isDestructive(b.rc, b.t) {
		line := strings.TrimSpace(b.cmd.CommandPath() + " " + strings.Join(args, " "))
		if err := a.Confirm(line + "?"); err != nil {
			if e := api.AsError(err); e.Code == "confirmation_required" {
				e.Hint = "To confirm, run `" + line + " --yes`."
			}
			return err
		}
	}
	c, err := a.Client(true)
	if err != nil {
		return err
	}
	if b.all {
		return a.listAll(ctx, c, req, b.rc.Columns)
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		if b.onError != nil {
			return b.onError(ctx, c, args, err)
		}
		return err
	}
	v, err := resp.Value()
	if err != nil {
		return err
	}
	return a.P().Result(v, func(w io.Writer) { a.renderHuman(w, b, v) })
}

// listAll walks every page: NDJSON in machine mode, one table for humans.
func (a *App) listAll(ctx context.Context, c *api.Client, req *api.Request, cols []string) error {
	p := a.P()
	size := 100
	if l := req.Query.Get("limit"); l != "" {
		fmt.Sscan(l, &size)
	}
	var items []any
	err := c.Paginate(ctx, req, size, 0, func(raw json.RawMessage) error {
		v := out.Normalize(raw)
		if p.Machine {
			return p.Line(v)
		}
		items = append(items, v)
		return nil
	})
	if err != nil {
		return err
	}
	if !p.Machine {
		a.renderList(a.Stdout, items, cols, false)
	}
	return nil
}

// preferredColumns orders the auto-picked table columns.
var preferredColumns = []string{"id", "name", "email", "address", "endpoint", "alias", "from", "to", "subject", "status", "last_event",
	"type", "event", "method", "path", "endpoint", "response_status", "permission", "region", "key", "created_at"}

func pickColumns(items []any) []string {
	first, _ := firstMap(items)
	if first == nil {
		return []string{"value"}
	}
	var cols []string
	for _, k := range preferredColumns {
		if _, ok := first[k]; ok && !contains(cols, k) {
			cols = append(cols, k)
		}
		if len(cols) == 6 {
			break
		}
	}
	if len(cols) < 2 {
		keys := sortedKeys(first)
		for _, k := range keys {
			if _, nested := first[k].(map[string]any); !nested && !contains(cols, k) {
				cols = append(cols, k)
			}
			if len(cols) == 5 {
				break
			}
		}
	}
	return cols
}

func firstMap(items []any) (map[string]any, bool) {
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			return m, true
		}
	}
	return nil, false
}

func (a *App) renderList(w io.Writer, items []any, cols []string, hasMore bool) {
	p := a.P()
	if len(items) == 0 {
		fmt.Fprintln(w, p.S().Dim.Render("No results."))
		return
	}
	if len(cols) == 0 {
		cols = pickColumns(items)
	}
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			rows = append(rows, []string{out.Cell(it, 80)})
			continue
		}
		r := make([]string, len(cols))
		for i, c := range cols {
			r[i] = out.Cell(m[c], 48)
			switch c {
			case "id":
				r[i] = out.Cell(m[c], 0)
			case "status":
				if s, ok := m[c].(string); ok && s != "" {
					r[i] = a.statusCell(s)
				}
			}
		}
		rows = append(rows, r)
	}
	p.Table(w, cols, rows)
	if hasMore {
		last, _ := items[len(items)-1].(map[string]any)
		fmt.Fprintln(w, p.S().Dim.Render(fmt.Sprintf("More results: --after %s, or --all for every page.", str(last, "id"))))
	}
}

// renderHuman prints an API response for people.
func (a *App) renderHuman(w io.Writer, b *toolBinding, v any) {
	p := a.P()
	var cols []string
	if b != nil {
		if b.human != nil {
			b.human(w, v)
			return
		}
		cols = b.rc.Columns
	}
	switch x := v.(type) {
	case nil:
		p.Success("Done.")
	case map[string]any:
		if data, ok := x["data"].([]any); ok {
			more, _ := x["has_more"].(bool)
			a.renderList(w, data, cols, more)
			return
		}
		if d, _ := x["deleted"].(bool); d {
			p.Success("Deleted %s.", str(x, "id"))
			return
		}
		a.renderObject(w, x)
	case []any:
		a.renderList(w, x, cols, false)
	default:
		fmt.Fprintln(w, out.Cell(x, 0))
	}
}

// renderObject prints one object as aligned key/value lines; nested lists
// of objects (records, variables) become small tables.
func (a *App) renderObject(w io.Writer, m map[string]any) {
	p := a.P()
	keys := sortedKeys(m)
	sort.SliceStable(keys, func(i, j int) bool { return keys[i] == "id" && keys[j] != "id" })
	flat := map[string]any{}
	var order []string
	var nested []string
	for _, k := range keys {
		if l, ok := m[k].([]any); ok && len(l) > 0 {
			if _, isObj := l[0].(map[string]any); isObj {
				nested = append(nested, k)
				continue
			}
		}
		v := m[k]
		if s, ok := v.(string); ok && len([]rune(s)) > 300 {
			v = string([]rune(s)[:300]) + "… (truncated; use --json for the full value)"
		}
		// A nested object is shown as key.field lines, not a JSON blob
		// (billing balance daily_limit, SENDIO-1283).
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 && len(sub) <= 12 {
			for _, sk := range sortedKeys(sub) {
				flat[k+"."+sk] = sub[sk]
				order = append(order, k+"."+sk)
			}
			continue
		}
		flat[k] = v
		order = append(order, k)
	}
	p.KV(w, flat, order)
	for _, k := range nested {
		fmt.Fprintln(w)
		fmt.Fprintln(w, p.S().Bold.Render(k))
		a.renderList(w, m[k].([]any), nil, false)
	}
}

// templateVersionNotFound tells a missing template from a missing version:
// the API answers both with the same generic 404 (SENDIO-1259).
func templateVersionNotFound(a *App, b *toolBinding) {
	b.onError = func(ctx context.Context, c *api.Client, args []string, err error) error {
		if !api.IsStatus(err, 404) || len(args) < 2 {
			return err
		}
		e := *api.AsError(err)
		_, terr := c.Do(ctx, &api.Request{Method: "GET", Path: "/templates/" + url.PathEscape(args[0])})
		switch {
		case terr == nil:
			e.Code, e.Message = "template_version_not_found", fmt.Sprintf("Template version %s not found: template %s has no such version.", args[1], args[0])
			e.Hint = "List its versions with `sendio templates versions list " + args[0] + "`."
		case api.IsStatus(terr, 404):
			e.Code, e.Message = "template_not_found", fmt.Sprintf("Template %s not found.", args[0])
			e.Hint = "List templates with `sendio templates list`."
		}
		return &e
	}
}

// broadcastStateLine prints one line after pause, resume or continue
// instead of the whole broadcast with its HTML (SENDIO-1257).
func broadcastStateLine(verb string) func(a *App, b *toolBinding) {
	return func(a *App, b *toolBinding) {
		b.human = func(w io.Writer, v any) {
			m, _ := v.(map[string]any)
			line := fmt.Sprintf("%s broadcast %s (status %s", verb, str(m, "id"), dash(str(m, "status")))
			if pa := str(m, "paused_at"); pa != "" {
				line += ", paused at " + pa
			}
			a.P().Success("%s). Details: sendio broadcasts get %s", line, str(m, "id"))
		}
	}
}

// money formats cents in a currency ("12.50 USD").
func money(cents any, currency string) string {
	n, ok := cents.(float64)
	if !ok {
		if i, isInt := num(cents); isInt {
			n, ok = float64(i), true
		}
	}
	if !ok {
		return "-"
	}
	return fmt.Sprintf("%.2f %s", n/100, strings.ToUpper(currency))
}

// toolHooks add tool-specific flags and request tweaks to generated commands.
var toolHooks = map[string]func(a *App, b *toolBinding){
	"pause-broadcast":    broadcastStateLine("Paused"),
	"resume-broadcast":   broadcastStateLine("Resumed"),
	"continue-broadcast": broadcastStateLine("Continued"),
	// billing pricing: what people run it for, the cost of each service and
	// the monthly plans (SENDIO-1283). Credit packs are listed only while
	// the operator has them on sale and checkout is open.
	"get-pricing": func(a *App, b *toolBinding) {
		b.human = func(w io.Writer, v any) {
			m, _ := v.(map[string]any)
			p := a.P()
			if svcs, ok := m["services"].([]any); ok && len(svcs) > 0 {
				rows := [][]string{}
				for _, x := range svcs {
					sv, _ := x.(map[string]any)
					rows = append(rows, []string{str(sv, "name"), out.Cell(sv["credits_per_unit"], 0), str(sv, "unit")})
				}
				fmt.Fprintln(w, p.S().Bold.Render("Services"))
				p.Table(w, []string{"service", "credits", "per"}, rows)
			}
			monthly, _ := m["monthly"].(map[string]any)
			catalog, _ := monthly["catalog"].(map[string]any)
			if plans, ok := catalog["plans"].([]any); ok {
				rows := [][]string{}
				for _, x := range plans {
					pl, _ := x.(map[string]any)
					if pl["active"] != true || pl["contact_sales"] == true {
						continue
					}
					rows = append(rows, []string{str(pl, "name"), out.Cell(pl["credits"], 0), money(pl["price_cents"], str(catalog, "currency"))})
				}
				if len(rows) > 0 {
					fmt.Fprintln(w)
					fmt.Fprintln(w, p.S().Bold.Render("Monthly plans"))
					p.Table(w, []string{"plan", "credits each month", "price per month"}, rows)
				}
			}
			if packs, ok := m["packs"].([]any); ok && len(packs) > 0 && m["checkout_available"] != false {
				rows := [][]string{}
				for _, x := range packs {
					pk, _ := x.(map[string]any)
					cur := str(pk, "currency")
					if cur == "" {
						cur = str(m, "currency")
					}
					rows = append(rows, []string{str(pk, "id"), str(pk, "name"), out.Cell(pk["credits"], 0), money(pk["price_cents"], cur), money(pk["price_per_1000_cents"], cur)})
				}
				fmt.Fprintln(w)
				fmt.Fprintln(w, p.S().Bold.Render("Credit packs"))
				p.Table(w, []string{"id", "name", "credits", "price", "per 1,000 credits"}, rows)
			}
			if m["tax_added_at_checkout"] == true {
				fmt.Fprintln(w, p.S().Dim.Render("Prices are before tax; tax is added at checkout."))
			}
		}
	},
	// templates use: without --sender, say up front what else a template
	// needs, not one refusal at a time.
	"create-automation-from-template": func(a *App, b *toolBinding) {
		b.prepare = func(vals map[string]any) error {
			if _, ok := vals["sender"]; ok {
				return nil
			}
			e := api.UsageError("missing required flag --sender")
			e.Hint = fmt.Sprintf("Pass --sender from=you@your-domain.com. `sendio automations templates get %v` shows what else it needs: "+
				"--topic-id for a marketing template, and --params <ref>=https://... for each url param (they have no default).", vals["slug"])
			return e
		}
	},
	// A mailbox on a domain that is not verified yet: say how to verify it.
	"create-mailbox": func(a *App, b *toolBinding) {
		b.onError = func(ctx context.Context, c *api.Client, args []string, err error) error {
			e := api.AsError(err)
			if e.Status == 422 && strings.Contains(e.Message, "not verified") {
				id := "<domain-id>"
				if v := b.strs["domain_id"]; v != nil && *v != "" {
					id = *v
				}
				e.Hint = "Verify the domain first with `sendio domains verify " + id + " --watch`, then create the mailbox again."
			}
			return err
		}
	},
	"get-template-version":      templateVersionNotFound,
	"update-template-version":   templateVersionNotFound,
	"remove-template-version":   templateVersionNotFound,
	"activate-template-version": templateVersionNotFound,
	// contacts imports create: without --column-map, match the CSV's header
	// names as `contacts import` does (the API needs column_map.email and
	// refused the import with no hint in the help). SENDIO-1268.
	"create-contact-import": func(a *App, b *toolBinding) {
		f := b.cmd.Flags()
		if fl := f.Lookup("column-map"); fl != nil {
			fl.Usage = strings.Replace(fl.Usage, " (key=value", ". Default with --csv: matched by the header row's names (email, first_name, last_name, unsubscribed); without a header pass it, e.g. --column-map email:=0 (key=value", 1)
		}
		b.prepare = func(vals map[string]any) error {
			if _, set := vals["column_map"]; set {
				return nil
			}
			csvText, ok := vals["csv"].(string)
			if !ok || csvText == "" {
				return nil // file_url or a staged upload: the API decides
			}
			if hh, set := vals["has_header"].(bool); set && !hh {
				return &api.Error{Exit: api.ExitUsage, Code: "usage_error", Message: "Without a header row, --column-map is required.",
					Hint: "Map columns by zero-based position, for example --column-map email:=0 --column-map first_name:=1."}
			}
			delim, _ := vals["delimiter"].(string)
			if delim == "tab" {
				delim = "\t"
			}
			create, _ := vals["create_missing_properties"].(bool)
			cm := headerColumnMap(csvHeader([]byte(csvText), delim), nil, create)
			if cm["email"] == nil {
				return &api.Error{Exit: api.ExitUsage, Code: "usage_error", Message: "No column holds the email address.",
					Hint: "Name a header column email, or pass --column-map email=<column name>."}
			}
			vals["column_map"] = cm
			return nil
		}
	},
	// broadcasts send --test-to: send a test to addresses instead.
	"send-broadcast": func(a *App, b *toolBinding) {
		testTo := b.cmd.Flags().StringSlice("test-to", nil, "send a test of the broadcast to these addresses instead of sending it (repeatable or comma-separated)")
		b.cmd.Annotations[annPath] += " | POST /broadcasts/{id}/test (--test-to)"
		b.mutate = func(req *api.Request, args []string) error {
			if len(*testTo) == 0 {
				return nil
			}
			req.Path = "/broadcasts/" + url.PathEscape(args[0]) + "/test"
			to := []any{}
			for _, s := range splitList(*testTo) {
				to = append(to, s)
			}
			req.JSON = map[string]any{"to": to}
			return nil
		}
	},
}

// listToolFor finds the list tool of a command's group ("domains get" →
// list-domains via "domains list"), for completing ids.
func listToolFor(path string) string {
	parts := strings.Fields(path)
	if len(parts) < 2 {
		return ""
	}
	want := strings.Join(append(append([]string{}, parts[:len(parts)-1]...), "list"), " ")
	for _, rc := range resourceTable {
		if rc.Path == want && !rc.Hand {
			if t, ok := spec.Lookup(rc.Tool); ok && t.Method == "GET" && len(t.PathParams()) == 0 {
				return rc.Tool
			}
		}
	}
	return ""
}

// completeIDs offers the ids of the first page of a list as completions of
// the first argument (with the name as the description), for example after
// "sendio domains get". SENDIO-1271.
func (a *App) completeIDs(listTool string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		t, ok := spec.Lookup(listTool)
		if !ok {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		c, err := a.Client(true)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		c.Timeout, c.Progress = 5*time.Second, nil
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: t.Path, Query: url.Values{"limit": {"100"}}})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var page struct {
			Data []map[string]any `json:"data"`
		}
		_ = resp.Decode(&page)
		var outl []string
		for _, m := range page.Data {
			id := str(m, "id")
			if id == "" || !strings.HasPrefix(id, toComplete) {
				continue
			}
			label := ""
			for _, k := range []string{"name", "address", "email", "endpoint", "subject"} {
				if label = str(m, k); label != "" {
					break
				}
			}
			if label != "" {
				id += "\t" + label
			}
			outl = append(outl, id)
		}
		return outl, cobra.ShellCompDirectiveNoFileComp
	}
}
