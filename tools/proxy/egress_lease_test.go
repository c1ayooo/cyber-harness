package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chainreactors/proxyclient"
)

// Regression for the wiring verification V3 (2026-11-30, FORK.md #46
// follow-up): the lease URL Hub.Egress issues must be a credential form the
// scan pipeline's client library actually transmits — proxyclient's
// setBasicAuth sends no Proxy-Authorization for a username-only userinfo, so
// every scan probe hit LeaseAuth with 407 while curl kept passing. Pins the
// seam end to end: a URL straight from Hub.Egress, driven through
// proxyclient's client chain, must pass the production ingress policy
// (LeaseAuth, installed by exts/proxy Load).
//
// The second half (same day, found by cmd/harness's OrderLab smoke test):
// Python's stdlib urllib sends Proxy-Authorization only for a pair whose two
// halves are both non-empty, so the explicit-empty-password form still left
// every urllib call a model's script made at 407. The shape assertion below
// now requires a non-empty password; the OrderLab test is the urllib proof.
func TestEgressLeaseURLPassesLeaseAuthThroughProxyClient(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "probe reached target")
	}))
	defer target.Close()
	resource := newHub(NewState(""), nil, t.TempDir(), false, nil)
	if err := resource.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer resource.Close(context.Background())
	hub := resource.Hub
	hub.SetProxyAuth(hub.LeaseAuth)

	route, _, release := hub.Egress(t.Context())
	defer release()
	proxyURL, err := url.Parse(route)
	if err != nil {
		t.Fatal(err)
	}
	// The issued userinfo must be a complete user:password pair with both
	// halves non-empty: proxyclient's setBasicAuth transmits nothing for a
	// username-only userinfo, and Python's stdlib urllib nothing for an empty
	// password. Assert the shape here so the failure names the exact defect.
	if proxyURL.User == nil || proxyURL.User.Username() == "" {
		t.Fatalf("egress URL %q carries no credential", route)
	}
	password, hasPassword := proxyURL.User.Password()
	if !hasPassword || password == "" {
		shape := "username-only"
		if hasPassword {
			shape = "username-plus-empty-password"
		}
		t.Fatalf("egress URL %q issues a %s credential: proxyclient sends no Proxy-Authorization for the first and Python's urllib none for the second; both hit the lease gate with 407", route, shape)
	}
	dial, err := proxyclient.NewClient(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{DialContext: dial},
	}
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("probe through the issued lease URL failed at the hub: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "probe reached target") {
		t.Fatalf("probe status=%d body=%q, want the target's answer through LeaseAuth", response.StatusCode, body)
	}
}
