package cli

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SENDIO-1307: common mistakes get an error that names them, before upload.
func TestContactsImportPlainErrors(t *testing.T) {
	f := newFake(t)
	var maps []string
	f.on("POST /contacts/imports", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		maps = append(maps, r.FormValue("column_map"))
		fmt.Fprint(w, `{"id":"imp1","status":"queued"}`)
	})
	h := newHarness(t, f.URL)
	withKey(h)
	write := func(name, body string) { os.WriteFile(filepath.Join(h.home, name), []byte(body), 0o644) }
	write("empty.csv", "")
	write("data.csv", "a@x.dev,Ann\n")
	write("header.csv", "email,first_name\n")

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"empty.csv"}, "is empty"},
		{[]string{"data.csv", "--delimiter", "xx"}, "--delimiter must be one of"},
		{[]string{"data.csv", "--no-header", "--column", "email=0", "--segment", "notauuid"}, "is not a segment id"},
		{[]string{"data.csv", "--no-header", "--column", "email=0", "--topic", "t1"}, "is not a topic id"},
	}
	for _, c := range cases {
		if code := h.run(append([]string{"contacts", "import"}, c.args...)...); code != 2 || !strings.Contains(h.errOut(), c.want) {
			t.Fatalf("%v: exit %d %s", c.args, code, h.errOut())
		}
	}
	if len(maps) != 0 {
		t.Fatalf("%d uploads before the checks passed", len(maps))
	}
	// --no-header --column email=0 is column 0, as email:=0 is.
	if code := h.run("contacts", "import", "data.csv", "--no-header", "--column", "email=0", "--column", "first_name=1"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	mustEqualJSON(t, []byte(maps[0]), `{"email":0,"first_name":1}`)
	// A header with no rows: sent, with a warning.
	if code := h.run("contacts", "import", "header.csv"); code != 0 || !strings.Contains(h.errOut(), "no contact rows") {
		t.Fatalf("header only: exit %d %s", code, h.errOut())
	}
}

// SENDIO-1282: rows that failed are a warning, or exit 1 with --strict.
func TestContactsImportFailedRows(t *testing.T) {
	f := newFake(t)
	f.json("POST /contacts/imports", 200, `{"id":"imp1","status":"queued"}`)
	f.json("GET /contacts/imports/imp1", 200, `{"id":"imp1","status":"completed","counts":{"total":2,"created":1,"failed":1},"failed_rows":[{"line":3,"reason":"invalid email"}]}`)
	h := newHarness(t, f.URL)
	withKey(h)
	os.WriteFile(filepath.Join(h.home, "c.csv"), []byte("email\na@x.dev\nnot-an-email\n"), 0o644)
	if code := h.run("contacts", "import", "c.csv", "--wait"); code != 0 || !strings.Contains(h.errOut(), "1 row(s) failed") {
		t.Fatalf("default: exit %d %s", code, h.errOut())
	}
	if code := h.run("contacts", "import", "c.csv", "--wait", "--strict"); code != 1 || h.errJSON()["code"] != "import_rows_failed" {
		t.Fatalf("--strict: exit %d %s", code, h.errOut())
	}
	if m := h.outJSON(); m["status"] != "completed" {
		t.Fatalf("result still printed: %v", m)
	}
}

// SENDIO-1268: contacts imports create matches the header without
// --column-map, and its help does not offer email verification.
func TestContactsImportsCreateHeaderMap(t *testing.T) {
	f := newFake(t)
	var cm string
	f.on("POST /contacts/imports", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		cm = r.FormValue("column_map")
		fmt.Fprint(w, `{"id":"imp1","status":"queued","verify":false}`)
	})
	h := newHarness(t, f.URL)
	withKey(h)
	os.WriteFile(filepath.Join(h.home, "f.csv"), []byte("email,first_name,last_name\na@x.dev,Ann,Lee\n"), 0o644)
	if code := h.run("contacts", "imports", "create", "--csv", "@f.csv"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	mustEqualJSON(t, []byte(cm), `{"email":"email","first_name":"first_name","last_name":"last_name"}`)
	if code := h.run("contacts", "imports", "create", "--csv", "@f.csv", "--has-header=false"); code != 2 || !strings.Contains(h.errOut(), "email:=0") {
		t.Fatalf("no header: exit %d %s", code, h.errOut())
	}
	// Email verification is not offered yet: the help does not name it.
	h.run("contacts", "imports", "create", "--help", "--agent", "no")
	if low := strings.ToLower(h.out()); !strings.Contains(low, "--column-map") || strings.Contains(low, "verif") {
		t.Fatalf("help: %s", h.out())
	}
}
