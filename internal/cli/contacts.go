package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"send.io/cli/internal/api"
)

func (a *App) addContactCommands(root *cobra.Command) {
	contacts := a.group(root, []string{"contacts"})
	var segments, topics, columns []string
	var onConflict, delimiter string
	var noHeader, wait, createProps, strict bool
	var timeout time.Duration
	imp := &cobra.Command{
		Use:   "import <file.csv>",
		Short: "Import contacts from a CSV file (--wait: until the import finishes)",
		Long: `Upload a CSV of contacts. Columns are matched by header (email,
first_name, last_name, unsubscribed, or any contact property; with
--create-missing-properties every other column becomes a property) unless
--column maps them: --column email=E-mail --column properties.plan=Plan.
With --no-header, map columns by zero-based position: --column email=0
(or email:=0).

--wait waits until the import ends and prints its counts. Rows that fail
(an invalid address, a value too long) are listed in failed_rows and a
warning says how many; the import still counts as completed (exit 0).
Pass --strict to exit 1 when any row failed.

API: POST /contacts/imports (multipart), GET /contacts/imports/{id}
(MCP tools: create-contact-import, get-contact-import)`,
		Example:     "  sendio contacts import ./contacts.csv --segment seg_123 --wait",
		Args:        exactArgs(1),
		Annotations: map[string]string{annTool: "create-contact-import", annMethod: "POST", annPath: "/contacts/imports", annWrite: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			// Mistakes the CLI can see are refused here, with an error that
			// names them, before the file is sent (SENDIO-1307).
			delim, err := importDelimiterFlag(delimiter)
			if err != nil {
				return err
			}
			if err := checkIDs("segment", segments); err != nil {
				return err
			}
			if err := checkIDs("topic", topics); err != nil {
				return err
			}
			data, err := a.readValue("@" + args[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(strings.TrimPrefix(data, "\ufeff")) == "" {
				return api.UsageError("%s is empty: there are no contacts to import", args[0])
			}
			if !noHeader && csvDataRows([]byte(data)) == 0 {
				a.P().Warn("%s has a header row but no contact rows: nothing will be imported", args[0])
			}
			fields := map[string]any{}
			if len(segments) > 0 {
				l := []any{}
				for _, s := range splitList(segments) {
					l = append(l, map[string]any{"id": s})
				}
				fields["segments"] = l
			}
			if len(topics) > 0 {
				l := []any{}
				for _, s := range splitList(topics) {
					l = append(l, map[string]any{"id": s, "subscription": "opt_in"})
				}
				fields["topics"] = l
			}
			c, err := a.Client(true)
			if err != nil {
				return err
			}
			cm := map[string]any{}
			props := map[string]any{}
			for _, kv := range columns {
				k, v, err := parseKV("column", kv)
				if err != nil {
					return err
				}
				// Without a header a column is a position: email=0 means the
				// first column, not a column named "0" (SENDIO-1307).
				if sv, isStr := v.(string); isStr && noHeader && isDigits(sv) {
					n, _ := strconv.Atoi(sv)
					v = n
				}
				if len(k) > 11 && k[:11] == "properties." {
					props[k[11:]] = map[string]any{"column": v}
				} else {
					cm[k] = v
				}
			}
			// Columns --column does not map are matched by header name.
			if !noHeader {
				header := csvHeader([]byte(data), delim)
				keys := map[string]bool{}
				if !createProps && needsPropertyKeys(header) {
					if keys, err = propertyKeys(ctx, c); err != nil {
						return err
					}
				}
				auto := headerColumnMap(header, keys, createProps)
				for k, v := range auto {
					if k == "properties" {
						for pk, pv := range v.(map[string]any) {
							if _, set := props[pk]; !set {
								props[pk] = pv
							}
						}
					} else if _, set := cm[k]; !set {
						cm[k] = v
					}
				}
			}
			if len(props) > 0 {
				cm["properties"] = props
			}
			if cm["email"] == nil {
				hint := "The header has no email column: name it email, or map it with --column email=<column>."
				if noHeader {
					hint = "Without a header row, map columns by position: --column email:=0."
				}
				return &api.Error{Exit: api.ExitUsage, Code: "usage_error", Message: "No column holds the email address.", Hint: hint}
			}
			fields["column_map"] = cm
			if onConflict != "" {
				fields["on_conflict"] = onConflict
			}
			if delim != "" {
				fields["delimiter"] = delimiter
			}
			if noHeader {
				fields["has_header"] = false
			}
			if createProps {
				fields["create_missing_properties"] = true
			}
			raw, ct, err := multipartBody(fields, "file", filepath.Base(args[0]), []byte(data))
			if err != nil {
				return err
			}
			resp, err := c.Do(ctx, &api.Request{Method: "POST", Path: "/contacts/imports", Raw: raw, ContentType: ct})
			if err != nil {
				return err
			}
			var im map[string]any
			_ = resp.Decode(&im)
			if !wait {
				return a.P().Result(im, func(w io.Writer) {
					a.P().Success("Import %s %s.", str(im, "id"), dash(str(im, "status")))
					fmt.Fprintf(w, "Follow it with: sendio contacts imports get %s\n", str(im, "id"))
				})
			}
			return a.waitImport(ctx, c, str(im, "id"), timeout, strict)
		},
	}
	f := imp.Flags()
	f.StringSliceVar(&segments, "segment", nil, "add imported contacts to this segment id (repeatable)")
	f.StringSliceVar(&topics, "topic", nil, "opt imported contacts in to this topic id (repeatable)")
	f.StringArrayVar(&columns, "column", nil, "map a field to a CSV column: email=Email, properties.plan=Plan (repeatable)")
	f.StringVar(&onConflict, "on-conflict", "", "existing contacts: upsert (default) or skip")
	f.StringVar(&delimiter, "delimiter", "", "column delimiter: , ; | or tab (default: guessed)")
	f.BoolVar(&noHeader, "no-header", false, "the first row is data, not a header")
	f.BoolVar(&createProps, "create-missing-properties", false, "create contact properties that do not exist yet")
	f.BoolVar(&wait, "wait", false, "wait until the import completes or fails")
	f.DurationVar(&timeout, "timeout", 10*time.Minute, "how long --wait waits")
	f.BoolVar(&strict, "strict", false, "with --wait: exit 1 when any row failed (default: a warning, exit 0)")
	contacts.AddCommand(imp)
}

func (a *App) waitImport(ctx context.Context, c *api.Client, id string, timeout time.Duration, strict bool) error {
	start := a.now()
	interval := time.Second
	p := a.P()
	for {
		resp, err := c.Do(ctx, &api.Request{Method: "GET", Path: "/contacts/imports/" + url.PathEscape(id)})
		if err != nil {
			return err
		}
		var im map[string]any
		_ = resp.Decode(&im)
		switch str(im, "status") {
		case "completed":
			failed := 0
			if counts, ok := im["counts"].(map[string]any); ok {
				failed, _ = num(counts["failed"])
			}
			if err := p.Result(im, func(w io.Writer) {
				p.Success("Import %s completed.", id)
				a.renderObject(w, im)
			}); err != nil {
				return err
			}
			// A partial import used to exit 0 without a word, so a script
			// could not notice the rows it lost (SENDIO-1282).
			if failed > 0 {
				msg := fmt.Sprintf("import %s completed but %d row(s) failed; see failed_rows", id, failed)
				if strict {
					return &api.Error{Exit: api.ExitAPI, Code: "import_rows_failed", Message: msg + "."}
				}
				p.Warn("%s (pass --strict to exit 1 when rows fail)", msg)
			}
			return nil
		case "failed":
			_ = p.Result(im, func(w io.Writer) { a.renderObject(w, im) })
			return &api.Error{Exit: api.ExitAPI, Code: "import_failed", Message: fmt.Sprintf("import %s failed: %s", id, dash(str(im, "error")))}
		}
		if a.now().Sub(start) >= timeout {
			return &api.Error{Exit: api.ExitTimeout, Code: "wait_timeout", Message: fmt.Sprintf("import %s is still %s after %s", id, str(im, "status"), timeout)}
		}
		if !p.Machine && !p.Quiet && a.StderrTTY {
			fmt.Fprintf(a.Stderr, "\r\033[2KImport %s: %s…", id, str(im, "status"))
		}
		if err := a.sleep(ctx, interval); err != nil {
			return api.NetworkError(err)
		}
		if interval < 5*time.Second {
			interval *= 2
		}
	}
}

// importDelimiterFlag checks --delimiter: one of , ; | or tab (what the API
// accepts). A longer value used to fail later as "no column holds the email
// address" (SENDIO-1307). It returns the delimiter character ("" = guess).
func importDelimiterFlag(v string) (string, error) {
	switch v {
	case "", ",", ";", "|":
		return v, nil
	case "tab", `\t`, "\t":
		return "\t", nil
	}
	return "", api.UsageError("--delimiter must be one of , ; | or tab, not %q", v)
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// checkIDs refuses --segment / --topic values that are not ids at all (the
// API answered "not found", as if the id were only unknown).
func checkIDs(kind string, vals []string) error {
	for _, v := range splitList(vals) {
		if !uuidRe.MatchString(v) {
			return api.UsageError("--%s %q is not a %s id: ids look like 3f2b9c1e-8d4a-4f6b-9e2a-1c5d7e9f0a1b (see `sendio %ss list`)", kind, v, kind, kind)
		}
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// csvDataRows counts the non-empty lines after the first (a rough count:
// enough to tell a header-only file).
func csvDataRows(data []byte) int {
	n := 0
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if i > 0 && strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}
