package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// consoleReference is the command reference the console shows on /docs/cli,
// generated from `sendio commands --json` by
// frontend/console/scripts/gen-cli-commands.mjs.
const consoleReference = "../../../../frontend/console/src/modules/docs/cli/cli-commands.json"

// TestConsoleReferenceUpToDate fails when the console's CLI reference no
// longer matches the CLI: a command, flag, summary, usage line or API mark
// changed without `npm run gen:cli-commands` in frontend/console. It projects
// `commands --json` the way gen-cli-commands.mjs does (keep the two in step)
// and compares the result field by field, ignoring the file's order and
// formatting. Like TestSpecUpToDate it skips when the console is not
// checked out next to the CLI.
func TestConsoleReferenceUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	raw, err := os.ReadFile(consoleReference)
	if err != nil {
		t.Skip("console not checked out next to the CLI")
	}
	var committed map[string]any
	if err := json.Unmarshal(raw, &committed); err != nil {
		t.Fatalf("%s is not JSON: %v", consoleReference, err)
	}

	h := newHarness(t, "")
	if code := h.run("commands", "--json"); code != 0 {
		t.Fatal(h.errOut())
	}
	generated := roundTrip(t, consoleProjection(h.outJSON()))

	want, got := normalizeReference(generated), normalizeReference(committed)
	if reflect.DeepEqual(want, got) {
		return
	}
	diffs := referenceDiff(want, got)
	if len(diffs) > 15 {
		diffs = append(diffs[:15], fmt.Sprintf("... and %d more", len(diffs)-15))
	}
	t.Fatalf("frontend/console/src/modules/docs/cli/cli-commands.json is stale: run `npm run gen:cli-commands` in frontend/console\n%s", strings.Join(diffs, "\n"))
}

// consoleProjection mirrors gen-cli-commands.mjs.
func consoleProjection(tree map[string]any) map[string]any {
	str := func(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }
	strip := func(p any) string { return strings.TrimPrefix(str(p), "sendio ") }
	list := func(v any) []map[string]any {
		var out []map[string]any
		arr, _ := v.([]any)
		for _, x := range arr {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	flag := func(f map[string]any) map[string]any {
		typ := str(f["type"])
		if typ == "" {
			typ = "string"
		}
		out := map[string]any{"name": str(f["name"]), "type": typ, "usage": str(f["usage"])}
		if s := str(f["shorthand"]); s != "" {
			out["short"] = s
		}
		if d, ok := f["default"]; ok && d != nil {
			if ds := fmt.Sprint(d); ds != "" && ds != "false" && ds != "[]" && ds != "0" {
				out["default"] = ds
			}
		}
		if f["required"] == true {
			out["required"] = true
		}
		return out
	}

	var globalFlags []any
	globals := map[string]bool{}
	for _, f := range list(tree["global_flags"]) {
		globalFlags = append(globalFlags, flag(f))
		globals[str(f["name"])] = true
	}

	command := func(c map[string]any) map[string]any {
		out := map[string]any{"path": strip(c["path"]), "summary": str(c["description"])}
		if out["path"] == "" {
			out["path"] = str(c["name"])
		}
		if u := strip(c["usage"]); u != "" && u != out["path"] {
			out["usage"] = u
		}
		var aliases []any
		for _, a := range func() []any { a, _ := c["aliases"].([]any); return a }() {
			if s := str(a); s != "" {
				aliases = append(aliases, s)
			}
		}
		if len(aliases) > 0 {
			out["aliases"] = aliases
		}
		if m, p := strings.ToUpper(str(c["method"])), str(c["api_path"]); m != "" && p != "" {
			out["api"] = m + " " + p
		}
		if s := str(c["mcp_tool"]); s != "" {
			out["mcp"] = s
		}
		for _, k := range []string{"writes", "destructive", "paginated"} {
			if c[k] == true {
				out[k] = true
			}
		}
		var flags []any
		for _, f := range append(list(c["flags"]), list(c["persistent_flags"])...) {
			if n := str(f["name"]); n != "" && n != "help" && !globals[n] {
				flags = append(flags, flag(f))
			}
		}
		if len(flags) > 0 {
			out["flags"] = flags
		}
		return out
	}
	kidsOf := func(c map[string]any) []map[string]any {
		var kids []map[string]any
		for _, k := range list(c["commands"]) {
			if n := str(k["name"]); n != "" && n != "help" {
				kids = append(kids, k)
			}
		}
		return kids
	}
	var flatten func(c map[string]any, acc []any) []any
	flatten = func(c map[string]any, acc []any) []any {
		kids := kidsOf(c)
		hasFlags := len(list(c["flags"])) > 0 || len(list(c["persistent_flags"])) > 0
		if len(kids) == 0 || hasFlags || str(c["method"]) != "" {
			acc = append(acc, command(c))
		}
		for _, k := range kids {
			acc = flatten(k, acc)
		}
		return acc
	}

	var general []any
	groups := []any{}
	for _, top := range list(tree["commands"]) {
		name := str(top["name"])
		if name == "" || name == "help" || name == "__complete" {
			continue
		}
		if len(kidsOf(top)) == 0 {
			general = append(general, command(top))
			continue
		}
		g := map[string]any{"id": name, "title": name, "summary": str(top["description"]), "commands": flatten(top, nil)}
		if a, _ := top["aliases"].([]any); len(a) > 0 {
			g["aliases"] = a
		}
		groups = append(groups, g)
	}
	if len(general) > 0 {
		groups = append([]any{map[string]any{"id": "general", "title": "General", "summary": "Sign-in, setup, streams and tools", "commands": general}}, groups...)
	}

	var exits []any
	if m, ok := tree["exit_codes"].(map[string]any); ok {
		for code, meaning := range m {
			var n int
			fmt.Sscan(code, &n)
			exits = append(exits, map[string]any{"code": n, "meaning": str(meaning)})
		}
	}
	var env []any
	for _, e := range list(tree["environment"]) {
		if n := str(e["name"]); n != "" {
			env = append(env, map[string]any{"name": n, "description": str(e["description"])})
		}
	}
	return map[string]any{"globalFlags": globalFlags, "exitCodes": exits, "environment": env, "groups": groups}
}

// roundTrip turns v into the shapes json.Unmarshal produces (float64, []any).
func roundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// normalizeReference keeps the compared fields and puts lists whose order
// the generator sets with JavaScript collation into one Go order.
func normalizeReference(doc map[string]any) map[string]any {
	byKey := func(v any, key string) []any {
		arr, _ := v.([]any)
		out := append([]any{}, arr...)
		sort.SliceStable(out, func(i, j int) bool {
			return fmt.Sprint(out[i].(map[string]any)[key]) < fmt.Sprint(out[j].(map[string]any)[key])
		})
		return out
	}
	groups := byKey(doc["groups"], "id")
	for i, g := range groups {
		gm := copyMap(g.(map[string]any))
		cmds, _ := gm["commands"].([]any)
		var outCmds []any
		for _, c := range cmds {
			cm := copyMap(c.(map[string]any))
			if f, ok := cm["flags"]; ok {
				cm["flags"] = byKey(f, "name")
			}
			outCmds = append(outCmds, cm)
		}
		gm["commands"] = outCmds
		groups[i] = gm
	}
	return map[string]any{
		"globalFlags": byKey(doc["globalFlags"], "name"),
		"exitCodes":   byKey(doc["exitCodes"], "code"),
		"environment": doc["environment"],
		"groups":      groups,
	}
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// referenceDiff names what differs: sections, then commands by path.
func referenceDiff(want, got map[string]any) []string {
	var diffs []string
	for _, k := range []string{"globalFlags", "exitCodes", "environment"} {
		if !reflect.DeepEqual(want[k], got[k]) {
			diffs = append(diffs, k+" differ")
		}
	}
	index := func(doc map[string]any) (map[string]map[string]any, []string) {
		m := map[string]map[string]any{}
		var order []string
		groups, _ := doc["groups"].([]any)
		for _, g := range groups {
			gm := g.(map[string]any)
			head := copyMap(gm)
			delete(head, "commands")
			key := "group " + fmt.Sprint(gm["id"])
			m[key] = head
			order = append(order, key)
			cmds, _ := gm["commands"].([]any)
			for _, c := range cmds {
				cm := c.(map[string]any)
				key := "command " + fmt.Sprint(cm["path"])
				m[key] = cm
				order = append(order, key)
			}
		}
		return m, order
	}
	w, wOrder := index(want)
	g, gOrder := index(got)
	for _, k := range wOrder {
		switch gv, ok := g[k]; {
		case !ok:
			diffs = append(diffs, k+": missing from the file")
		case !reflect.DeepEqual(w[k], gv):
			wb, _ := json.Marshal(w[k])
			gb, _ := json.Marshal(gv)
			diffs = append(diffs, fmt.Sprintf("%s:\n  CLI:  %s\n  file: %s", k, wb, gb))
		}
	}
	for _, k := range gOrder {
		if _, ok := w[k]; !ok {
			diffs = append(diffs, k+": in the file, not in the CLI")
		}
	}
	if len(diffs) == 0 {
		diffs = append(diffs, "order of commands differs")
	}
	return diffs
}
