package cli

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemplateFolder(t *testing.T, dir, meta, html string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o644)
	os.WriteFile(filepath.Join(dir, "template.html"), []byte(html), 0o644)
}

func countMethod(f *fakeAPI, method string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method {
			n++
		}
	}
	return n
}

// SENDIO-1041: every folder is checked before anything is sent, and each
// problem names its template.
func TestTemplatesPushChecksEveryFolderFirst(t *testing.T) {
	f := newFake(t)
	f.json("POST /templates", 200, `{"object":"template","id":"t1"}`)
	h := newHarness(t, f.URL)
	withKey(h)
	root := filepath.Join(h.home, "tpl")
	writeTemplateFolder(t, filepath.Join(root, "a"), `{"name":"A","alias":"a","variables":[{"key":"name","fallback":"friend"}]}`, "<p>A</p>")
	writeTemplateFolder(t, filepath.Join(root, "b"), `{"name":"B","alias":"b","variables":[]}`, "  \n")
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		args := append([]string{"templates", "push", "tpl"}, extra...)
		if code := h.run(args...); code != 2 {
			t.Fatalf("%v: exit %d, want 2: %s", extra, code, h.errOut())
		}
		e := h.errJSON()
		msg, _ := e["message"].(string)
		for _, want := range []string{"Nothing was pushed", `a: meta.json: variable "name" has unknown field "fallback", use "fallback_value"`,
			`a: meta.json: variable "name" needs a "type"`, "b: template.html is empty"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("message %q lacks %q", msg, want)
			}
		}
		if e["code"] != "invalid_template" {
			t.Fatalf("code %v", e["code"])
		}
	}
	if n := countMethod(f, "POST") + countMethod(f, "PATCH"); n != 0 {
		t.Fatalf("%d writes sent before the check passed", n)
	}

	// A wrong type for the engine is caught too.
	writeTemplateFolder(t, filepath.Join(root, "a"), `{"name":"A","alias":"a","variables":[{"key":"vip","type":"boolean"}]}`, "<p>A</p>")
	writeTemplateFolder(t, filepath.Join(root, "b"), `{"name":"B","alias":"b"}`, "<p>B</p>")
	if code := h.run("templates", "push", "tpl"); code != 2 || !strings.Contains(h.errOut(), "handlebars") {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
}

// SENDIO-1041: an API refusal part way through names the template, lists
// what was already pushed and skips the rest.
func TestTemplatesPushReportsPartialResult(t *testing.T) {
	f := newFake(t)
	posts := 0
	f.on("POST /templates", func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.Header().Set("Content-Type", "application/json")
		if posts == 2 {
			w.WriteHeader(422)
			io.WriteString(w, `{"statusCode":422,"name":"validation_error","message":"The subject is too long."}`)
			return
		}
		io.WriteString(w, `{"object":"template","id":"t1"}`)
	})
	f.json("GET /templates/t1", 200, `{"id":"t1","name":"A","alias":"a","html":"<p>A</p>"}`)
	h := newHarness(t, f.URL)
	withKey(h)
	root := filepath.Join(h.home, "tpl")
	writeTemplateFolder(t, filepath.Join(root, "a"), `{"name":"A","alias":"a"}`, "<p>A</p>")
	writeTemplateFolder(t, filepath.Join(root, "b"), `{"name":"B","alias":"b"}`, "<p>B</p>")
	writeTemplateFolder(t, filepath.Join(root, "c"), `{"name":"C","alias":"c"}`, "<p>C</p>")
	if code := h.run("templates", "push", "tpl"); code != 1 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	e := h.errJSON()
	if msg, _ := e["message"].(string); !strings.HasPrefix(msg, "Template b: The subject is too long.") {
		t.Fatalf("message %q", msg)
	}
	if hint, _ := e["hint"].(string); !strings.Contains(hint, "1 template(s) before it were already pushed") {
		t.Fatalf("hint %q", hint)
	}
	res := h.outJSON()["templates"].([]any)
	var actions []string
	for _, r := range res {
		actions = append(actions, r.(map[string]any)["action"].(string))
	}
	if strings.Join(actions, ",") != "created,failed,skipped" {
		t.Fatalf("actions %v", actions)
	}
	if posts != 2 {
		t.Fatalf("%d creates, want 2 (c must not be sent)", posts)
	}
}

// SENDIO-1041: send.io removes scripts on save; push says so.
func TestTemplatesPushWarnsWhenServerCleansHTML(t *testing.T) {
	f := newFake(t)
	f.json("POST /templates", 200, `{"object":"template","id":"t1"}`)
	f.json("GET /templates/t1", 200, `{"id":"t1","name":"A","alias":"a","html":"<p>A</p>"}`)
	h := newHarness(t, f.URL)
	withKey(h)
	writeTemplateFolder(t, filepath.Join(h.home, "a"), `{"name":"A","alias":"a"}`, "<p>A</p><script>x()</script>")
	if code := h.run("templates", "push", "a"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	if !strings.Contains(h.errOut(), "removed scripts") {
		t.Fatalf("no warning: %s", h.errOut())
	}
	r := h.outJSON()["templates"].([]any)[0].(map[string]any)
	if r["warnings"] == nil {
		t.Fatalf("result has no warnings: %v", r)
	}
}

// SENDIO-1041: pull never silently overwrites a local edit.
func TestTemplatesPullKeepsLocalEdits(t *testing.T) {
	f := newFake(t)
	html := "<p>v1</p>"
	f.json("GET /templates", 200, `{"object":"list","data":[{"id":"t1"}],"has_more":false}`)
	f.on("GET /templates/t1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"t1","name":"Welcome","alias":"welcome","html":"`+html+`","variables":[]}`)
	})
	h := newHarness(t, f.URL)
	withKey(h)
	file := filepath.Join(h.home, "tpl", "welcome", "template.html")
	if code := h.run("templates", "pull", "tpl"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	// A change on send.io only: replaced without asking.
	html = "<p>v2</p>"
	if code := h.run("templates", "pull", "tpl"); code != 0 {
		t.Fatalf("remote change: exit %d: %s", code, h.errOut())
	}
	if b, _ := os.ReadFile(file); string(b) != "<p>v2</p>" {
		t.Fatalf("file %q", b)
	}
	// A local edit: refused, nothing written.
	os.WriteFile(file, []byte("<p>mine</p>"), 0o644)
	html = "<p>v3</p>"
	if code := h.run("templates", "pull", "tpl"); code != 2 {
		t.Fatalf("local edit: exit %d", code)
	}
	if e := h.errJSON(); e["code"] != "local_changes" || !strings.Contains(e["message"].(string), file) {
		t.Fatalf("error %v", e)
	}
	if b, _ := os.ReadFile(file); string(b) != "<p>mine</p>" {
		t.Fatalf("local edit overwritten: %q", b)
	}
	// --force replaces it.
	if code := h.run("templates", "pull", "tpl", "--force"); code != 0 {
		t.Fatalf("--force: exit %d: %s", code, h.errOut())
	}
	if b, _ := os.ReadFile(file); string(b) != "<p>v3</p>" {
		t.Fatalf("file %q", b)
	}
}

// A pushed file counts as in sync: the next pull replaces it quietly.
func TestTemplatesPushThenPull(t *testing.T) {
	f := newFake(t)
	html := "<p>v1</p>"
	f.json("GET /templates", 200, `{"object":"list","data":[{"id":"t1"}],"has_more":false}`)
	f.on("GET /templates/welcome", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"t1","name":"Welcome","alias":"welcome","html":"`+html+`","variables":[]}`)
	})
	f.on("GET /templates/t1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"t1","name":"Welcome","alias":"welcome","html":"`+html+`","variables":[]}`)
	})
	f.on("PATCH /templates/t1", func(w http.ResponseWriter, r *http.Request) {
		html = "<p>mine</p>"
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object":"template","id":"t1"}`)
	})
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("templates", "pull", "tpl"); code != 0 {
		t.Fatal(h.errOut())
	}
	file := filepath.Join(h.home, "tpl", "welcome", "template.html")
	os.WriteFile(file, []byte("<p>mine</p>"), 0o644)
	if code := h.run("templates", "push", "tpl"); code != 0 {
		t.Fatal(h.errOut())
	}
	html = "<p>theirs</p>"
	if code := h.run("templates", "pull", "tpl"); code != 0 {
		t.Fatalf("pull after push: exit %d: %s", code, h.errOut())
	}
}

func TestSafeFolderName(t *testing.T) {
	for in, want := range map[string]string{"welcome": "welcome", "../x": "x", "..": "template", "a/b": "a-b"} {
		if got := safeFolderName(in, ""); got != want {
			t.Fatalf("%q: %q, want %q", in, got, want)
		}
	}
}
