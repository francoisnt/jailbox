package gitrelay

import (
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// This uses native Git smart HTTP over loopback TLS, not a mock of porcelain
// output. The server has only a disposable repository and dummy credentials.
func TestAuthenticatedHTTPSRelayDiagnostics(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	backend := &cgi.Handler{
		Path: r.git, Args: []string{"http-backend"}, Dir: r.root,
		Env: []string{"GIT_PROJECT_ROOT=" + r.root, "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"REMOTE_USER=fixture"},
	}
	var sawHeader atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Jailbox-Fixture") == "host-config" {
			sawHeader.Store(true)
		}
		user, password, ok := req.BasicAuth()
		if !ok || user != "fixture" || password != "disposable-password" {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, req)
	}))
	defer server.Close()

	ca := filepath.Join(r.root, "fixture-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	global := os.Getenv("RELAY_TEST_GLOBAL")
	r.run(r.root, "config", "--file", global, "http.sslCAInfo", ca)
	address, err := url.Parse(server.URL + "/upstream.git")
	if err != nil {
		t.Fatal(err)
	}
	address.User = url.UserPassword("fixture", "disposable-password")
	r.run(r.project, "remote", "set-url", "origin", address.String())
	r.relaunch(ModeDirect, false, PushAllow{})
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/https-work")
	if got := r.upstreamRef(r.upstream, "refs/heads/https-work"); got != r.base {
		t.Errorf("authenticated publication tip = %q", got)
	}

	hook := filepath.Join(r.upstream, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf 'private fixture detail\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(clone, "push", "origin", "HEAD:refs/heads/https-refused")
	r.expectRefused(output, err, "pre-receive hook declined")
	for _, forbidden := range []string{"disposable-password", server.URL, "private fixture detail"} {
		if strings.Contains(output, forbidden) {
			t.Error("relay exposed private host or destination diagnostics")
		}
	}

	// The opt-in replays a directory-conditional credential helper, reset
	// and header in host order, with relative paths in the host checkout.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// Exercise Git's native credential helper without credentials in the URL.
	// Only the disposable store is consulted, with no interactive fallback.
	store := filepath.Join(r.root, "credential-store")
	credentials := address.String() + "\n"
	if err := os.WriteFile(store, []byte(credentials), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", "")
	t.Setenv("SSH_ASKPASS", "")
	r.run(r.root, "config", "--file", global, "credential.helper",
		"store --file '"+strings.ReplaceAll(store, "'", "'\\''")+"'")
	address.User = nil
	r.run(r.project, "remote", "set-url", "origin", address.String())
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/https-helper")
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	r.expectAuthenticationUnavailable(server.URL, "disposable-password")
	if err := os.WriteFile(store, []byte(credentials), 0600); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/https-recovered")

	if runtime.GOOS == "darwin" && os.Getenv("RUNNER_ENVIRONMENT") == "github-hosted" {
		testKeychainRelay(t, r, global, address.Host)
	}

	helper := filepath.Join(r.project, "fixture-helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nif [ \"$1\" = get ]; then printf 'username=fixture\\npassword=disposable-password\\n'; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	conditional := filepath.Join(r.root, "tls-conditional")
	r.run(r.root, "config", "--file", global, "includeIf.gitdir:"+r.project+"/.path", conditional)
	r.run(r.root, "config", "--file", conditional, "http.sslCAInfo", "../fixture-ca.pem")
	r.run(r.root, "config", "--file", conditional, "http.extraHeader", "X-Jailbox-Fixture: host-config")
	r.run(r.root, "config", "--file", conditional, "--add", "credential.helper", "!false")
	r.run(r.root, "config", "--file", conditional, "--add", "credential.helper", "")
	r.run(r.root, "config", "--file", conditional, "--add", "credential.helper", "!./fixture-helper")
	r.relaunch(ModeDirect, true, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/https-opt-in")
	if got := r.upstreamRef(r.upstream, "refs/heads/https-opt-in"); got != r.base || !sawHeader.Load() {
		t.Error("project-context authentication and header replay did not reach the server")
	}

	// The same directory-conditional settings also support a native helper
	// with a path relative to the trusted host repository.
	r.run(r.root, "config", "--file", conditional, "--unset-all", "credential.helper")
	r.run(r.root, "config", "--file", conditional, "--add", "credential.helper", "")
	r.run(r.root, "config", "--file", conditional, "--add", "credential.helper", "store --file ../credential-store")
	r.relaunch(ModeDirect, true, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/https-helper-opt-in")
}
