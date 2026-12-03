package api

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	legoacme "github.com/go-acme/lego/v4/acme"
	"github.com/go-acme/lego/v4/challenge"

	"github.com/Mnshahawy/daffa/internal/acmex"
	"github.com/Mnshahawy/daffa/internal/certs"
	"github.com/Mnshahawy/daffa/internal/store"
)

// fakeACME is a CA and a DNS in one: orders are signed by a throwaway internal CA, and
// challenge records land where records says (a CNAME map), or at the plain
// _acme-challenge name.
type fakeACME struct {
	mu       sync.Mutex
	caCert   string
	caKey    string
	eab      bool
	profiles map[string]string
	records  map[string]string
	fail     error
	window   *acmex.Window // nil ⇒ the CA offers no renewal information
	orders   []acmex.Order
	gate     chan struct{} // when set, Obtain waits on it
}

func newFakeACME(t *testing.T) *fakeACME {
	t.Helper()
	caCert, caKey, err := certs.CreateCA("Fake ACME CA", "Test", certs.ECDSAP256, 365)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeACME{caCert: caCert, caKey: caKey, records: map[string]string{},
		profiles: map[string]string{"classic": "90 days", "shortlived": "6 days"}}
}

func (f *fakeACME) Probe(_ context.Context, _ *http.Client, url string) (*acmex.Directory, error) {
	return &acmex.Directory{URL: url, EABRequired: f.eab, Profiles: f.profiles, RenewalInfo: f.window != nil,
		TermsOfService: "https://ca.test/terms"}, nil
}

func (f *fakeACME) Register(_ *http.Client, dirURL, email, kid, hmac string) (*acmex.Account, error) {
	if f.eab && (kid == "" || hmac == "") {
		return nil, errors.New("binding required")
	}
	key, err := certs.GenerateKey(certs.ECDSAP256)
	if err != nil {
		return nil, err
	}
	keyPEM, _ := certs.EncodeKey(key)
	return &acmex.Account{DirectoryURL: dirURL, Email: email, URI: "https://ca.test/acct/1", KeyPEM: keyPEM}, nil
}

func (f *fakeACME) Obtain(_ *http.Client, _ *acmex.Account, _ challenge.Provider, o acmex.Order) (*acmex.Issued, error) {
	f.mu.Lock()
	gate := f.gate
	f.orders = append(f.orders, o)
	fail := f.fail
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if fail != nil {
		return nil, fail
	}
	keyPEM, err := certs.EncodeKey(o.Key)
	if err != nil {
		return nil, err
	}
	leaf, err := certs.Reissue(f.caCert, f.caKey, keyPEM, o.Names, 90, "server")
	if err != nil {
		return nil, err
	}
	return &acmex.Issued{CertPEM: leaf, ChainPEM: f.caCert}, nil
}

func (f *fakeACME) RenewalWindow(*http.Client, *acmex.Account, string) (*acmex.Window, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.window == nil {
		return nil, acmex.ErrNoRenewalInfo
	}
	w := *f.window
	return &w, nil
}

func (f *fakeACME) Provider(string, map[string]string, map[string]string, []string) (challenge.Provider, error) {
	return nil, nil
}

func (f *fakeACME) ChallengeRecord(name string) string {
	name = strings.TrimPrefix(name, "*.")
	if r, ok := f.records[name]; ok {
		return r
	}
	return "_acme-challenge." + name
}

func (f *fakeACME) orderCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.orders)
}

func acmeServer(t *testing.T) (*Server, context.Context, *fakeACME) {
	t.Helper()
	s, ctx := certServer(t)
	f := newFakeACME(t)
	s.acme, s.acmeBusy, s.certAlarms = f, &acmeInflight{}, &certAlarms{}
	return s, ctx, f
}

// acmeSetup creates a DNS provider fenced to example.com and an issuer.
func acmeSetup(t *testing.T, s *Server) (provider dnsProviderView, issuer acmeIssuerView) {
	t.Helper()
	provider = postJSON[dnsProviderView](t, s.handleCreateDNSProvider, "POST", "/api/certs/dns-providers", nil,
		`{"name":"cf","kind":"cloudflare","secrets":{"api_token":"s3cr3t-v4lue"},"zones":["Example.com."]}`, http.StatusOK)
	issuer = postJSON[acmeIssuerView](t, s.handleCreateACMEIssuer, "POST", "/api/certs/acme/issuers", nil,
		`{"name":"le","directory_url":"https://ca.test/dir","email":"ops@example.com","agree_tos":true}`, http.StatusOK)
	return
}

// waitIdle waits for a certificate's running order to finish.
func waitIdle(t *testing.T, s *Server, id string) *store.Certificate {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.acmeBusy.running(id) {
		if time.Now().After(deadline) {
			t.Fatal("the order never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
	c, err := s.store.CertificateByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func leafKeyDER(t *testing.T, s *Server, c *store.Certificate) string {
	t.Helper()
	keyPEM, err := s.sealer.Open(c.KeyEnc)
	if err != nil {
		t.Fatal(err)
	}
	key, err := certs.ParseKey(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(key.Public())
	return string(der)
}

// The whole path: a request becomes a pending row, the order completes in the background,
// and the row carries a sealed key, the leaf, the chain and a renewal time. Then renewals
// rotate the key by default and keep it when asked to.
func TestACMEIssueAndRenew(t *testing.T) {
	s, ctx, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	if strings.Join(prov.Zones, ",") != "example.com" || len(prov.SecretsSet) != 1 {
		t.Fatalf("provider view: %+v", prov)
	}
	f.window = &acmex.Window{Start: time.Now().Add(50 * 24 * time.Hour), End: time.Now().Add(52 * 24 * time.Hour)}

	v := postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"mail","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["*.mx.example.com","mx.example.com"]}`,
		http.StatusOK)
	if v.Status != "pending" && !v.Pending {
		t.Fatalf("a new ACME certificate should be pending: %+v", v)
	}

	c := waitIdle(t, s, v.ID)
	if c.Status != "ok" || c.Pending() || c.ChainPEM != f.caCert || c.Failures != 0 {
		t.Fatalf("after the order: status=%s pending=%v failures=%d err=%q", c.Status, c.Pending(), c.Failures, c.LastError)
	}
	if c.RenewAt.Before(f.window.Start) || c.RenewAt.After(f.window.End) {
		t.Fatalf("renew_at %v is outside the CA's window %v–%v", c.RenewAt, f.window.Start, f.window.End)
	}
	if err := certs.Verify(c.CertPEM, f.caCert); err != nil {
		t.Fatal(err)
	}
	if f.orders[0].Replaces != "" {
		t.Fatal("a first order replaces nothing")
	}
	first := leafKeyDER(t, s, c)

	// Default renewal: a fresh key, and the order names the certificate it replaces.
	postJSON[certView](t, s.handleRenewCertificate, "POST", "/api/certs/"+c.ID+"/renew",
		map[string]string{"id": c.ID}, `{}`, http.StatusAccepted)
	c = waitIdle(t, s, c.ID)
	if leafKeyDER(t, s, c) == first {
		t.Fatal("a renewal without reuse_key kept the key")
	}
	if f.orders[1].Replaces == "" {
		t.Fatal("a renewal must name the certificate it replaces (RFC 9773)")
	}

	// reuse_key: the key survives renewal — what a DANE TLSA 3 1 1 record needs.
	postJSON[certView](t, s.handleUpdateCertificate, "PUT", "/api/certs/"+c.ID,
		map[string]string{"id": c.ID}, `{"reuse_key":true}`, http.StatusOK)
	c, _ = s.store.CertificateByID(ctx, c.ID)
	kept := leafKeyDER(t, s, c)
	postJSON[certView](t, s.handleRenewCertificate, "POST", "/api/certs/"+c.ID+"/renew",
		map[string]string{"id": c.ID}, `{}`, http.StatusAccepted)
	c = waitIdle(t, s, c.ID)
	if leafKeyDER(t, s, c) != kept {
		t.Fatal("reuse_key renewal changed the key")
	}
	// …unless the renewal asks to rotate.
	postJSON[certView](t, s.handleRenewCertificate, "POST", "/api/certs/"+c.ID+"/renew",
		map[string]string{"id": c.ID}, `{"rotate_key":true}`, http.StatusAccepted)
	c = waitIdle(t, s, c.ID)
	if leafKeyDER(t, s, c) == kept {
		t.Fatal("rotate_key did not rotate a reused key")
	}

	// The issuer and provider are in use now.
	if rec := call(s.handleDeleteACMEIssuer, "DELETE", "/", map[string]string{"id": iss.ID}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("deleting an issuer in use returned %d", rec.Code)
	}
	if rec := call(s.handleDeleteDNSProvider, "DELETE", "/", map[string]string{"id": prov.ID}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("deleting a provider in use returned %d", rec.Code)
	}
}

// A validation record that would land outside the provider's zones is refused at request
// time, with the record named; a CNAME into a listed zone makes the same name acceptable.
func TestACMEZoneFence(t *testing.T) {
	s, _, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	body := `{"name":"other","issuer_id":"` + iss.ID + `","dns_provider_id":"` + prov.ID + `","sans":["mail.example.org"]}`
	rec := call(s.handleCreateCertificate, "POST", "/api/certs", nil, body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "_acme-challenge.mail.example.org") {
		t.Fatalf("an out-of-zone name returned %d: %s", rec.Code, rec.Body)
	}
	f.records["mail.example.org"] = "mail-example-org.acme.example.com"
	postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil, body, http.StatusOK)

	// IP addresses and URIs are not something a public CA validates over DNS.
	rec = call(s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"ip","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["10.0.0.1"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("an IP SAN over ACME returned %d", rec.Code)
	}
}

// A failed order leaves the error on the row and backs off, doubling; a rate-limit answer
// waits at least three hours; the sweep does not retry inside the backoff; a success clears it.
func TestACMEFailureBacksOff(t *testing.T) {
	s, ctx, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	f.fail = errors.New("DNS propagation timed out")

	v := postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"mail","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["mx.example.com"]}`, http.StatusOK)
	c := waitIdle(t, s, v.ID)
	if c.Status != "error" || c.Failures != 1 || !strings.Contains(c.LastError, "propagation") {
		t.Fatalf("after a failure: %+v", c)
	}
	if d := time.Until(c.RetryAt); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("first backoff is %v; want an hour", d)
	}

	// Inside the backoff, the sweep leaves it alone.
	n := f.orderCount()
	s.sweepACME(ctx, c, time.Now())
	if waitIdle(t, s, c.ID); f.orderCount() != n {
		t.Fatal("the sweep ordered inside the backoff")
	}

	// Past it, the sweep orders; a second failure doubles the wait.
	s.sweepACME(ctx, c, c.RetryAt.Add(time.Second))
	c = waitIdle(t, s, c.ID)
	if d := time.Until(c.RetryAt); c.Failures != 2 || d < 119*time.Minute || d > 121*time.Minute {
		t.Fatalf("second failure: failures=%d backoff=%v", c.Failures, d)
	}

	// A rate limit waits at least three hours, whatever the count.
	f.fail = &legoacme.ProblemDetails{Type: "urn:ietf:params:acme:error:rateLimited", Detail: "too many"}
	postJSON[certView](t, s.handleRenewCertificate, "POST", "/", map[string]string{"id": c.ID}, `{}`, http.StatusAccepted)
	c = waitIdle(t, s, c.ID)
	if d := time.Until(c.RetryAt); d < 179*time.Minute {
		t.Fatalf("rate-limited backoff is %v; want ≥ 3h", d)
	}
	if !strings.Contains(c.LastError, "too many") {
		t.Fatalf("the CA's problem detail should reach the operator: %q", c.LastError)
	}

	// A success clears all of it.
	f.fail = nil
	postJSON[certView](t, s.handleRenewCertificate, "POST", "/", map[string]string{"id": c.ID}, `{}`, http.StatusAccepted)
	c = waitIdle(t, s, c.ID)
	if c.Status != "ok" || c.Failures != 0 || !c.RetryAt.IsZero() || c.LastError != "" {
		t.Fatalf("after success: %+v", c)
	}
}

// Without renewal information, the renewal is due a third of the lifetime before expiry —
// 30 days ahead for a 90-day certificate. The sweep orders once it is due.
func TestACMESchedulesByLifetimeWithoutRenewalInfo(t *testing.T) {
	s, ctx, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	v := postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"mail","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["mx.example.com"]}`, http.StatusOK)
	c := waitIdle(t, s, v.ID)
	life := c.NotAfter.Sub(c.NotBefore)
	if want := c.NotAfter.Add(-life / 3); !c.RenewAt.Equal(want) {
		t.Fatalf("renew_at = %v; want %v", c.RenewAt, want)
	}

	n := f.orderCount()
	s.sweepACME(ctx, c, time.Now()) // not due
	waitIdle(t, s, c.ID)
	if f.orderCount() != n {
		t.Fatal("the sweep ordered before renew_at")
	}
	s.sweepACME(ctx, c, c.RenewAt.Add(time.Minute))
	waitIdle(t, s, c.ID)
	if f.orderCount() != n+1 {
		t.Fatal("the sweep did not order once renew_at passed")
	}
}

// Names edited while an order runs are not overwritten by that order's result: the order
// runs again for the new names.
func TestACMEEditDuringOrderReorders(t *testing.T) {
	s, ctx, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	f.gate = make(chan struct{})
	v := postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"mail","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["mx.example.com"]}`, http.StatusOK)

	postJSON[certView](t, s.handleUpdateCertificate, "PUT", "/", map[string]string{"id": v.ID},
		`{"sans":["mx.example.com","mail.example.com"]}`, http.StatusOK)
	close(f.gate)
	c := waitIdle(t, s, v.ID)

	leaf, _ := certs.ParseCert(c.CertPEM)
	if len(leaf.DNSNames) != 2 {
		t.Fatalf("stored certificate covers %v; want the edited names", leaf.DNSNames)
	}
	_ = ctx
}

// A certificate whose first order has not completed has nothing to deliver; the delivery
// says so instead of writing an empty key.
func TestACMEPendingCertificateIsNotDelivered(t *testing.T) {
	s, ctx, f := acmeServer(t)
	prov, iss := acmeSetup(t, s)
	f.gate = make(chan struct{})
	defer close(f.gate)
	v := postJSON[certView](t, s.handleCreateCertificate, "POST", "/api/certs", nil,
		`{"name":"mail","issuer_id":"`+iss.ID+`","dns_provider_id":"`+prov.ID+`","sans":["mx.example.com"]}`, http.StatusOK)
	_, _, err := s.deliveryFiles(ctx, &store.CertDelivery{Certs: []store.DeliveryCert{{CertID: v.ID}}})
	if err == nil || !strings.Contains(err.Error(), "not been issued") {
		t.Fatalf("delivering a pending certificate: %v", err)
	}
}

// Registration: the terms must be accepted, a CA that requires a binding gets one, the
// binding is not stored, and short-lived profiles are refused.
func TestACMEIssuerRegistration(t *testing.T) {
	s, ctx, f := acmeServer(t)

	rec := call(s.handleCreateACMEIssuer, "POST", "/", nil, `{"name":"le","directory_url":"https://ca.test/dir"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "terms_not_accepted") {
		t.Fatalf("without agree_tos: %d %s", rec.Code, rec.Body)
	}
	rec = call(s.handleCreateACMEIssuer, "POST", "/", nil,
		`{"name":"le","directory_url":"https://ca.test/dir","agree_tos":true,"profile":"shortlived"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad_profile") {
		t.Fatalf("a short-lived profile: %d %s", rec.Code, rec.Body)
	}

	f.eab = true
	rec = call(s.handleCreateACMEIssuer, "POST", "/", nil, `{"name":"gts","directory_url":"https://ca.test/dir","agree_tos":true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "eab_required") {
		t.Fatalf("a binding-requiring CA without one: %d %s", rec.Code, rec.Body)
	}
	iss := postJSON[acmeIssuerView](t, s.handleCreateACMEIssuer, "POST", "/", nil,
		`{"name":"gts","directory_url":"https://ca.test/dir","agree_tos":true,"eab_kid":"kid-1","eab_hmac":"c2VjcmV0LWhtYWM","profile":"classic"}`,
		http.StatusOK)
	if iss.AccountURI == "" || iss.Profile != "classic" {
		t.Fatalf("issuer view: %+v", iss)
	}
	a, err := s.store.ACMEIssuerByID(ctx, iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(a.AccountKeyEnc, "PRIVATE KEY") {
		t.Fatal("the account key is stored unsealed")
	}
	keyPEM, err := s.sealer.Open(a.AccountKeyEnc)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := pem.Decode([]byte(keyPEM)); b == nil {
		t.Fatal("the sealed account key is not PEM")
	}
}

// DNS provider secrets are sealed, never served, and kept when an update leaves them out.
func TestDNSProviderSecrets(t *testing.T) {
	s, ctx, _ := acmeServer(t)
	prov, _ := acmeSetup(t, s)
	p, _ := s.store.DNSProviderByID(ctx, prov.ID)
	if strings.Contains(p.SecretEnc, "s3cr3t") || strings.Contains(p.Config, "s3cr3t") {
		t.Fatal("the token is stored in the clear")
	}
	rec := call(s.handleListDNSProviders, "GET", "/", nil, "")
	if strings.Contains(rec.Body.String(), "s3cr3t") {
		t.Fatal("the list serves the token")
	}
	up := postJSON[dnsProviderView](t, s.handleUpdateDNSProvider, "PUT", "/", map[string]string{"id": prov.ID},
		`{"zones":["example.com","acme.example.net"]}`, http.StatusOK)
	if len(up.Zones) != 2 || len(up.SecretsSet) != 1 {
		t.Fatalf("after a zones-only update: %+v", up)
	}
	p, _ = s.store.DNSProviderByID(ctx, prov.ID)
	if sec, _ := s.dnsSecrets(p); sec["api_token"] != "s3cr3t-v4lue" {
		t.Fatal("a zones-only update lost the token")
	}
	if rec := call(s.handleCreateDNSProvider, "POST", "/", nil, `{"name":"x","kind":"cloudflare","zones":["example.com"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("a provider without its token returned %d", rec.Code)
	}
	if rec := call(s.handleCreateDNSProvider, "POST", "/", nil, `{"name":"x","kind":"cloudflare","secrets":{"api_token":"t"}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("a provider without zones returned %d", rec.Code)
	}
}
