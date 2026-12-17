package netguard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPolicyValidateURL(t *testing.T) {
	strict := Policy{AllowPrivate: false}
	dev := Policy{AllowPrivate: true}

	alwaysBlocked := []string{
		"http://169.254.169.254/computeMetadata/v1/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://metadata.goog/",
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_PING",
	}
	for _, u := range alwaysBlocked {
		if err := strict.ValidateURL(u); err == nil {
			t.Fatalf("strict policy should block %q", u)
		}
		if err := dev.ValidateURL(u); err == nil {
			t.Fatalf("dev policy should still block metadata/non-http URL %q", u)
		}
	}

	privateURLs := []string{
		"http://127.0.0.1:8080/healthz",
		"http://10.0.0.5:8000/v1/models",
		"http://172.16.0.10/v1/models",
		"http://192.168.1.100/v1/models",
		"http://[::1]:3000/",
	}
	for _, u := range privateURLs {
		if err := strict.ValidateURL(u); err == nil {
			t.Fatalf("strict policy should block private URL %q", u)
		}
		if err := dev.ValidateURL(u); err != nil {
			t.Fatalf("dev policy should allow private URL %q, got %v", u, err)
		}
	}

	withAllowlist := Policy{
		AllowPrivate: false,
		AllowHosts:   []string{"mock-upstream", "10.0.5.0/24", "*.internal"},
	}
	if err := withAllowlist.ValidateURL("http://10.0.5.42:8000/v1/models"); err != nil {
		t.Fatalf("expected whitelisted CIDR to pass, got %v", err)
	}
	if err := withAllowlist.ValidateURL("http://10.0.6.42:8000/v1/models"); err == nil {
		t.Fatalf("expected non-whitelisted CIDR to be blocked")
	}
	if err := withAllowlist.ValidateURL("http://169.254.169.254/"); err == nil {
		t.Fatalf("cloud metadata must stay blocked even with allowlist")
	}
}

func TestSafeHTTPClientBlocksLoopbackAndMetadataRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-imds" {
			http.Redirect(w, r, "http://169.254.169.254/computeMetadata/v1/", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Strict production client must block dialing loopback httptest server.
	strictClient := NewSafeHTTPClient(3*time.Second, Policy{AllowPrivate: false})
	if resp, err := strictClient.Get(srv.URL); err == nil {
		resp.Body.Close()
		t.Fatalf("expected strict client to block loopback server %s", srv.URL)
	} else if !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error, got: %v", err)
	}

	// Dev/whitelisted client reaches loopback server, but redirect to IMDS must still be blocked.
	devClient := NewSafeHTTPClient(3*time.Second, Policy{AllowPrivate: true})
	resp, err := devClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected dev client to reach %s, got %v", srv.URL, err)
	}
	resp.Body.Close()

	if r2, err := devClient.Get(srv.URL + "/redirect-imds"); err == nil {
		r2.Body.Close()
		t.Fatal("expected redirect to 169.254.169.254 to be blocked")
	} else if !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error on IMDS redirect, got: %v", err)
	}
}
