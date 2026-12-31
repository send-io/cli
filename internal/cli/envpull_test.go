package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envPullFake(t *testing.T) *fakeAPI {
	f := newFake(t)
	f.json("GET /domains", 200, `{"data":[{"id":"d-pending","name":"new.example.com","status":"pending"},{"id":"d-ok","name":"Example.com","status":"verified"}]}`)
	f.json("POST /api-keys", 201, `{"id":"k1","object":"api_key","token":"mx_newkey_abcdef"}`)
	return f
}

func TestEnvPullWritesFileWithScopedKey(t *testing.T) {
	f := envPullFake(t)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("env", "pull", "--domain", "example.com", "--name", "starter"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	body := f.last(t).JSON(t)
	if body["name"] != "starter" || body["permission"] != "sending_access" || body["domain_id"] != "d-ok" {
		t.Fatalf("key body: %v", body)
	}
	path := filepath.Join(h.home, ".env.local")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"SENDIO_API_KEY=mx_newkey_abcdef\n", "SENDIO_FROM=onboarding@example.com\n", "SENDIO_BASE_URL=" + f.URL + "\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("file missing %q:\n%s", want, got)
		}
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}
	if strings.Contains(h.out(), "mx_newkey") {
		t.Fatalf("the token must not be printed: %s", h.out())
	}
}

func TestEnvPullNeverOverwritesWithoutForce(t *testing.T) {
	f := envPullFake(t)
	h := newHarness(t, f.URL)
	withKey(h)
	path := filepath.Join(h.home, ".env.local")
	os.WriteFile(path, []byte("DATABASE_URL=postgres://x\nSENDIO_API_KEY=mx_old\n"), 0o644)

	if code := h.run("env", "pull"); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, h.errOut())
	}
	for _, r := range f.requests() {
		if r.Method == "POST" {
			t.Fatal("a key was created although the file was refused")
		}
	}

	if code := h.run("env", "pull", "--force"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	if !strings.HasPrefix(got, "DATABASE_URL=postgres://x\n") || strings.Contains(got, "mx_old") || strings.Count(got, "SENDIO_API_KEY=") != 1 {
		t.Fatalf("--force should replace only the SENDIO lines:\n%s", got)
	}
	// No --domain: unscoped key, From on the first verified domain.
	if body := f.last(t).JSON(t); body["domain_id"] != nil {
		t.Fatalf("unexpected domain_id: %v", body)
	}
	if !strings.Contains(got, "SENDIO_FROM=onboarding@example.com") {
		t.Fatalf("from: %s", got)
	}
}

func TestEnvPullRefusals(t *testing.T) {
	f := envPullFake(t)
	h := newHarness(t, f.URL)
	withKey(h)
	if code := h.run("env", "pull", "--domain", "nope.com"); code != 5 {
		t.Fatalf("unknown domain: exit %d", code)
	}
	if code := h.run("env", "pull", "--domain", "example.com", "--permission", "full_access"); code != 2 {
		t.Fatalf("domain with full_access: exit %d", code)
	}
	if code := h.run("env", "pull", "--vercel"); code != 2 || !strings.Contains(h.errOut(), "vercel") {
		t.Fatalf("no vercel binary: exit %d %s", code, h.errOut())
	}
	for _, r := range f.requests() {
		if r.Method == "POST" {
			t.Fatal("a refused run created a key")
		}
	}
}

func TestEnvPullVercel(t *testing.T) {
	f := envPullFake(t)
	h := newHarness(t, f.URL)
	withKey(h)
	os.MkdirAll(filepath.Join(h.home, ".vercel"), 0o755)
	os.WriteFile(filepath.Join(h.home, ".vercel", "project.json"), []byte(`{}`), 0o644)
	a := h.newApp("")
	a.LookPath = func(string) (string, error) { return "/usr/bin/vercel", nil }
	stdin := map[string]string{}
	a.RunCmd = func(name string, args ...string) error {
		b, _ := io.ReadAll(a.Stdin)
		stdin[args[2]] = string(b)
		h.ran = append(h.ran, append([]string{name}, args...))
		return nil
	}
	if code := a.Run([]string{"env", "pull", "--vercel"}); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut())
	}
	if len(h.ran) != 3 {
		t.Fatalf("ran %v", h.ran)
	}
	key := strings.Join(h.ran[0], " ")
	if key != "vercel env add SENDIO_API_KEY --environment production,preview --force --yes --sensitive" {
		t.Fatalf("key command: %s", key)
	}
	if strings.Contains(strings.Join(h.ran[1], " "), "--sensitive") {
		t.Fatalf("SENDIO_FROM should not be sensitive: %v", h.ran[1])
	}
	if stdin["SENDIO_API_KEY"] != "mx_newkey_abcdef" || stdin["SENDIO_FROM"] != "onboarding@example.com" {
		t.Fatalf("values must go in on stdin: %v", stdin)
	}
}
