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

// Regression for the wiring verification V3 (2026-11-30, red on af3912d5):
// the lease URL Hub.Egress issues must be a credential form the scan
// pipeline's client library actually transmits. Egress put the route token in
// the userinfo username position with no password; the proxyclient library
// behind spray/zombie/gogo/neutron sets Proxy-Authorization only when the
// userinfo carries a password (its setBasicAuth skips user-only URLs), so
// every scan probe hit LeaseAuth with empty credentials and got 407 — the
// fake-target run dropped from 2 fingerprints (pre-gate build bc2a5608) to 0,
// while curl, which also transmits username-only basic auth, kept passing.
// This pins the seam end to end: a URL straight from Hub.Egress, driven
// through proxyclient's own client chain (the same NewClient the scanners
// feed http.Transport.DialContext with), must pass the production ingress
// policy (LeaseAuth, installed by exts/proxy Load).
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
	// The issued userinfo must have the password bit present (an empty
	// password is enough): that is the only form proxyclient's setBasicAuth
	// transmits. Assert the shape here so the failure names the exact defect.
	if proxyURL.User == nil || proxyURL.User.Username() == "" {
		t.Fatalf("egress URL %q carries no credential", route)
	}
	if _, hasPassword := proxyURL.User.Password(); !hasPassword {
		t.Fatalf("egress URL %q issues a username-only credential: scan clients send no Proxy-Authorization for it and hit the lease gate with 407", route)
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
