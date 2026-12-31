package cli

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"send.io/cli/internal/spec"
)

// The README lists the flags that take JSON objects instead of repeats or commas
// (SENDIO-898). Each must be an array-of-objects parameter in the spec, so the
// text cannot name a flag that takes plain values, and the examples must show the
// object form that works.
func TestReadmeNamesObjectListFlags(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Skip("no README.md (CLI-only checkout)")
	}
	readme := strings.Join(strings.Fields(string(b)), " ")
	m := regexp.MustCompile(`except lists of objects \(([^)]*)\)`).FindStringSubmatch(readme)
	if m == nil {
		t.Fatal("README does not say which list flags take objects")
	}
	for _, f := range regexp.MustCompile("`--([a-z-]+)`").FindAllStringSubmatch(m[1], -1) {
		param := strings.ReplaceAll(f[1], "-", "_")
		found := false
		for _, tool := range spec.Tools() {
			if p, ok := tool.Param(param); ok && p.Type == "array" && p.Items == "object" {
				found = true
			}
		}
		if !found {
			t.Errorf("README lists --%s as a list of objects, but no tool has an array-of-objects parameter %q", f[1], param)
		}
	}
	for _, want := range []string{`--segments '{"id":`, `--topics '[{"id":`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("README has no example with %s", want)
		}
	}
}
