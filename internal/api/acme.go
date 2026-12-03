package api

import (
	"context"
	"crypto"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge"

	"github.com/Mnshahawy/daffa/internal/acmex"
	"github.com/Mnshahawy/daffa/internal/auth"
	"github.com/Mnshahawy/daffa/internal/certs"
	"github.com/Mnshahawy/daffa/internal/httpx"
	"github.com/Mnshahawy/daffa/internal/notify"
	"github.com/Mnshahawy/daffa/internal/store"
)

// ACME: publicly trusted certificates, issued by a CA Daffa holds an account at and validated
// over DNS. The certificate record, its sealing, its deliveries and its alarms are the ones
// internal certificates already use; what is new is who signs (a CA reached over the network,
// slowly, sometimes not at all) and when (when the CA says, not a fixed number of days). See
// .ai/acme.md.

// acmeEngine is the part that talks to CAs and DNS, behind an interface so the scheduling
// around it can be tested without either.
type acmeEngine interface {
	Probe(ctx context.Context, hc *http.Client, url string) (*acmex.Directory, error)
	Register(hc *http.Client, dirURL, email, eabKID, eabHMAC string) (*acmex.Account, error)
	Obtain(hc *http.Client, acct *acmex.Account, p challenge.Provider, o acmex.Order) (*acmex.Issued, error)
	RenewalWindow(hc *http.Client, acct *acmex.Account, certPEM string) (*acmex.Window, error)
	Provider(kind string, cfg, secrets map[string]string, zones []string) (challenge.Provider, error)
	ChallengeRecord(name string) string
}

type realACME struct{}

func (realACME) Probe(ctx context.Context, hc *http.Client, url string) (*acmex.Directory, error) {
	return acmex.Probe(ctx, hc, url)
}
func (realACME) Register(hc *http.Client, dirURL, email, kid, hmac string) (*acmex.Account, error) {
	return acmex.Register(hc, dirURL, email, kid, hmac)
}
func (realACME) Obtain(hc *http.Client, a *acmex.Account, p challenge.Provider, o acmex.Order) (*acmex.Issued, error) {
	return acmex.Obtain(hc, a, p, o)
}
func (realACME) RenewalWindow(hc *http.Client, a *acmex.Account, certPEM string) (*acmex.Window, error) {
	return acmex.RenewalWindow(hc, a, certPEM)
}
func (realACME) Provider(kind string, cfg, secrets map[string]string, zones []string) (challenge.Provider, error) {
	return acmex.NewDNSProvider(kind, cfg, secrets, zones)
}
func (realACME) ChallengeRecord(name string) string { return acmex.ChallengeRecord(name) }

// acmeInflight is the set of certificates with an order running. An order takes minutes and
// must not be started twice — two orders for one certificate spend the CA's rate limit and
// race to write the row. In memory on purpose: a restart abandons the running order, and the
// next sweep (a minute after boot) starts it again.
type acmeInflight struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (f *acmeInflight) start(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ids == nil {
		f.ids = map[string]bool{}
	}
	if f.ids[id] {
		return false
	}
	f.ids[id] = true
	return true
}

func (f *acmeInflight) done(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.ids, id)
}

func (f *acmeInflight) running(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ids[id]
}

// acmeHTTP is the client Daffa reaches CAs with: the system roots plus the CAs Daffa trusts
// for its own outbound TLS — the same policy as registries and git, which is also what lets
// a private ACME server (step-ca, a test CA) work without a skip-verify switch.
func (s *Server) acmeHTTP(ctx context.Context) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if pool := s.registryTrust(ctx); pool != nil {
		t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: t, Timeout: 60 * time.Second}
}

// Timings. A failed attempt backs off from an hour, doubling, to a day — DNS that is wrong
// stays wrong until someone fixes it, and Let's Encrypt allows five failed validations per
// name per hour. A rate-limit answer waits at least three hours.
const (
	acmeBackoffBase   = time.Hour
	acmeBackoffMax    = 24 * time.Hour
	acmeRateLimitWait = 3 * time.Hour
	// How often to ask the CA whether the renewal window moved. RFC 9773 lets the CA say
	// (Retry-After); Let's Encrypt says six hours.
	acmeWindowRecheck = 6 * time.Hour
)

func acmeBackoff(failures int, rateLimited bool) time.Duration {
	d := acmeBackoffBase
	for i := 1; i < failures && d < acmeBackoffMax; i++ {
		d *= 2
	}
	d = min(d, acmeBackoffMax)
	if rateLimited {
		d = max(d, acmeRateLimitWait)
	}
	return d
}

// ── DNS providers ───────────────────────────────────────────────────────────────

type dnsProviderView struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Config map[string]string `json:"config"`
	// SecretsSet names the secrets that are stored — never their values.
	SecretsSet []string  `json:"secrets_set"`
	Zones      []string  `json:"zones"`
	InUse      int       `json:"in_use"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Server) viewDNSProvider(ctx context.Context, p *store.DNSProvider) dnsProviderView {
	v := dnsProviderView{ID: p.ID, Name: p.Name, Kind: p.Kind, Config: map[string]string{},
		SecretsSet: []string{}, Zones: strings.Fields(p.Zones), CreatedAt: p.CreatedAt}
	_ = json.Unmarshal([]byte(p.Config), &v.Config)
	if sec, err := s.dnsSecrets(p); err == nil {
		for k, val := range sec {
			if val != "" {
				v.SecretsSet = append(v.SecretsSet, k)
			}
		}
	}
	v.InUse, _ = s.store.DNSProviderInUse(ctx, p.ID)
	return v
}

func (s *Server) dnsSecrets(p *store.DNSProvider) (map[string]string, error) {
	out := map[string]string{}
	if p.SecretEnc == "" {
		return out, nil
	}
	plain, err := s.sealer.Open(p.SecretEnc)
	if err != nil {
		return nil, errors.New("could not decrypt the DNS provider's secrets (was the master key replaced?)")
	}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) handleListDNSProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDNSProviders(r.Context())
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]dnsProviderView, 0, len(list))
	for _, p := range list {
		out = append(out, s.viewDNSProvider(r.Context(), p))
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) handleDNSProviderKinds(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, acmex.Kinds())
}

type dnsProviderRequest struct {
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Config map[string]string `json:"config"`
	// Secrets: on update, a key that is absent or empty keeps the stored value, so a form
	// can change the zones without asking for the token again.
	Secrets map[string]string `json:"secrets"`
	Zones   []string          `json:"zones"`
}

func trimMap(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if v = strings.TrimSpace(v); v != "" {
			out[k] = v
		}
	}
	return out
}

func (s *Server) handleCreateDNSProvider(w http.ResponseWriter, r *http.Request) {
	var req dnsProviderRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !certName.MatchString(req.Name) {
		badName(w, r)
		return
	}
	cfg, sec := trimMap(req.Config), trimMap(req.Secrets)
	if err := acmex.ValidateProvider(req.Kind, cfg, sec); err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_dns_provider", err.Error())
		return
	}
	zones, err := acmex.NormalizeZones(req.Zones)
	if err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_zones", err.Error())
		return
	}
	if _, err := s.acme.Provider(req.Kind, cfg, sec, zones); err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_dns_provider", err.Error())
		return
	}
	p := &store.DNSProvider{Name: req.Name, Kind: req.Kind, Zones: strings.Join(zones, " ")}
	if err := s.sealDNSProvider(p, cfg, sec); err != nil {
		httpx.Error(w, r, err)
		return
	}
	if u, ok := auth.UserFrom(r.Context()); ok {
		p.CreatedBy = u.ID
	}
	if err := s.store.CreateDNSProvider(r.Context(), p); err != nil {
		if store.IsDuplicate(err) {
			httpx.Fail(w, r, http.StatusConflict, "name_taken", "A DNS provider with that name already exists.")
			return
		}
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "dnsprovider.create", Target: p.Name, Outcome: "ok",
		Detail: store.AuditDetail(map[string]any{"kind": p.Kind, "zones": p.Zones})})
	httpx.JSON(w, http.StatusOK, s.viewDNSProvider(r.Context(), p))
}

func (s *Server) sealDNSProvider(p *store.DNSProvider, cfg, sec map[string]string) error {
	cb, _ := json.Marshal(cfg)
	p.Config = string(cb)
	if len(sec) == 0 {
		p.SecretEnc = ""
		return nil
	}
	sb, _ := json.Marshal(sec)
	sealed, err := s.sealer.Seal(string(sb))
	if err != nil {
		return err
	}
	p.SecretEnc = sealed
	return nil
}

func (s *Server) dnsProviderByPath(w http.ResponseWriter, r *http.Request) (*store.DNSProvider, bool) {
	p, err := s.store.DNSProviderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Fail(w, r, http.StatusNotFound, "no_such_dns_provider", "No such DNS provider.")
		return nil, false
	}
	if err != nil {
		httpx.Error(w, r, err)
		return nil, false
	}
	return p, true
}

func (s *Server) handleUpdateDNSProvider(w http.ResponseWriter, r *http.Request) {
	p, ok := s.dnsProviderByPath(w, r)
	if !ok {
		return
	}
	var req dnsProviderRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	if req.Kind != "" && req.Kind != p.Kind {
		httpx.Fail(w, r, http.StatusBadRequest, "immutable_kind", "A DNS provider's kind cannot change. Add a new provider instead.")
		return
	}
	sec, err := s.dnsSecrets(p)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	for k, v := range trimMap(req.Secrets) {
		sec[k] = v
	}
	cfg := map[string]string{}
	if req.Config != nil {
		cfg = trimMap(req.Config)
	} else {
		_ = json.Unmarshal([]byte(p.Config), &cfg)
	}
	if err := acmex.ValidateProvider(p.Kind, cfg, sec); err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_dns_provider", err.Error())
		return
	}
	zones := strings.Fields(p.Zones)
	if req.Zones != nil {
		if zones, err = acmex.NormalizeZones(req.Zones); err != nil {
			httpx.Fail(w, r, http.StatusBadRequest, "bad_zones", err.Error())
			return
		}
	}
	if _, err := s.acme.Provider(p.Kind, cfg, sec, zones); err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_dns_provider", err.Error())
		return
	}
	p.Zones = strings.Join(zones, " ")
	if err := s.sealDNSProvider(p, cfg, sec); err != nil {
		httpx.Error(w, r, err)
		return
	}
	if err := s.store.UpdateDNSProvider(r.Context(), p); err != nil {
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "dnsprovider.update", Target: p.Name, Outcome: "ok",
		Detail: store.AuditDetail(map[string]any{"zones": p.Zones, "secrets_changed": len(trimMap(req.Secrets)) > 0})})
	httpx.JSON(w, http.StatusOK, s.viewDNSProvider(r.Context(), p))
}

func (s *Server) handleDeleteDNSProvider(w http.ResponseWriter, r *http.Request) {
	p, ok := s.dnsProviderByPath(w, r)
	if !ok {
		return
	}
	if n, err := s.store.DNSProviderInUse(r.Context(), p.ID); err != nil {
		httpx.Error(w, r, err)
		return
	} else if n > 0 {
		httpx.Fail(w, r, http.StatusConflict, "in_use",
			fmt.Sprintf("%d certificate(s) validate through this provider. Move them to another provider or delete them first.", n))
		return
	}
	if err := s.store.DeleteDNSProvider(r.Context(), p.ID); err != nil {
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "dnsprovider.delete", Target: p.Name, Outcome: "ok"})
	w.WriteHeader(http.StatusNoContent)
}

type dnsCheckRequest struct {
	Names []string `json:"names"`
}

// dnsCheck is where one name's validation record lands, and whether the provider may write
// there.
type dnsCheck struct {
	Name    string `json:"name"`
	Record  string `json:"record"`
	Allowed bool   `json:"allowed"`
}

// handleCheckDNSProvider answers "if I issue for these names, where will the validation
// records go?" — the CNAME-delegation set-up is invisible until it is wrong, so the form
// shows it before anything is ordered.
func (s *Server) handleCheckDNSProvider(w http.ResponseWriter, r *http.Request) {
	p, ok := s.dnsProviderByPath(w, r)
	if !ok {
		return
	}
	var req dnsCheckRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	if len(req.Names) > 100 {
		httpx.BadRequest(w, r, "At most 100 names at a time.")
		return
	}
	httpx.JSON(w, http.StatusOK, s.checkChallengeRecords(p, req.Names))
}

func (s *Server) checkChallengeRecords(p *store.DNSProvider, names []string) []dnsCheck {
	zones := strings.Fields(p.Zones)
	out := make([]dnsCheck, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		rec := s.acme.ChallengeRecord(n)
		out = append(out, dnsCheck{Name: n, Record: rec, Allowed: acmex.InZones(rec, zones)})
	}
	return out
}

// ── ACME issuers ────────────────────────────────────────────────────────────────

type acmeIssuerView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	DirectoryURL string    `json:"directory_url"`
	Email        string    `json:"email,omitempty"`
	AccountURI   string    `json:"account_uri"`
	Profile      string    `json:"profile,omitempty"`
	InUse        int       `json:"in_use"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Server) viewACMEIssuer(ctx context.Context, a *store.ACMEIssuer) acmeIssuerView {
	n, _ := s.store.ACMEIssuerInUse(ctx, a.ID)
	return acmeIssuerView{ID: a.ID, Name: a.Name, DirectoryURL: a.DirectoryURL, Email: a.Email,
		AccountURI: a.AccountURI, Profile: a.Profile, InUse: n, CreatedAt: a.CreatedAt}
}

func (s *Server) handleListACMEIssuers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListACMEIssuers(r.Context())
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]acmeIssuerView, 0, len(list))
	for _, a := range list {
		out = append(out, s.viewACMEIssuer(r.Context(), a))
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) handleACMEPresets(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, acmex.Presets())
}

type acmeProbeRequest struct {
	URL string `json:"url"`
}

func (s *Server) handleProbeACME(w http.ResponseWriter, r *http.Request) {
	var req acmeProbeRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	d, err := s.acme.Probe(r.Context(), s.acmeHTTP(r.Context()), strings.TrimSpace(req.URL))
	if err != nil {
		httpx.Fail(w, r, http.StatusBadGateway, "acme_unreachable", err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, d)
}

type acmeIssuerRequest struct {
	Name         string `json:"name"`
	DirectoryURL string `json:"directory_url"`
	Email        string `json:"email"`
	// The external account binding, for CAs that require one. Used once, to register, and
	// not stored.
	EABKID  string `json:"eab_kid"`
	EABHMAC string `json:"eab_hmac"`
	// AgreeTOS is the person's acceptance of the CA's terms, which registration asserts.
	AgreeTOS bool   `json:"agree_tos"`
	Profile  string `json:"profile"`
}

// checkProfile refuses a profile the CA does not offer, and the short-lived ones. A
// certificate that lives a few days turns a few days of Daffa being down into an outage of
// everything that serves it; the CA default (90 days at both presets today, shrinking under
// CA/B Forum rules) or a profile of weeks keeps a comfortable margin.
func checkProfile(d *acmex.Directory, profile string) error {
	if profile == "" {
		return nil
	}
	if _, ok := d.Profiles[profile]; !ok {
		return fmt.Errorf("this CA offers no profile %q", profile)
	}
	if strings.Contains(strings.ToLower(profile), "short") {
		return fmt.Errorf("the %q profile issues certificates that live only days: a short outage of Daffa would let them expire. Use the CA's default or a longer profile", profile)
	}
	return nil
}

func (s *Server) handleCreateACMEIssuer(w http.ResponseWriter, r *http.Request) {
	var req acmeIssuerRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !certName.MatchString(req.Name) {
		badName(w, r)
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email != "" {
		if _, err := mail.ParseAddress(req.Email); err != nil {
			httpx.BadRequest(w, r, "That contact email does not parse.")
			return
		}
	}
	if !req.AgreeTOS {
		httpx.Fail(w, r, http.StatusBadRequest, "terms_not_accepted", "Creating an account at a CA means accepting its terms of service. Read them and tick the box.")
		return
	}
	hc := s.acmeHTTP(r.Context())
	dir, err := s.acme.Probe(r.Context(), hc, strings.TrimSpace(req.DirectoryURL))
	if err != nil {
		httpx.Fail(w, r, http.StatusBadGateway, "acme_unreachable", err.Error())
		return
	}
	if err := checkProfile(dir, req.Profile); err != nil {
		httpx.Fail(w, r, http.StatusBadRequest, "bad_profile", err.Error())
		return
	}
	if dir.EABRequired && (strings.TrimSpace(req.EABKID) == "" || strings.TrimSpace(req.EABHMAC) == "") {
		httpx.Fail(w, r, http.StatusBadRequest, "eab_required",
			"This CA binds ACME accounts to an account of its own: give the key id and HMAC key it issued.")
		return
	}
	acct, err := s.acme.Register(hc, dir.URL, req.Email, req.EABKID, req.EABHMAC)
	if err != nil {
		httpx.Fail(w, r, http.StatusBadGateway, "acme_register_failed", err.Error())
		return
	}
	sealed, err := s.sealer.Seal(acct.KeyPEM)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	a := &store.ACMEIssuer{Name: req.Name, DirectoryURL: dir.URL, Email: req.Email,
		AccountURI: acct.URI, AccountKeyEnc: sealed, Profile: req.Profile}
	if u, ok := auth.UserFrom(r.Context()); ok {
		a.CreatedBy = u.ID
	}
	if err := s.store.CreateACMEIssuer(r.Context(), a); err != nil {
		if store.IsDuplicate(err) {
			httpx.Fail(w, r, http.StatusConflict, "name_taken", "An ACME issuer with that name already exists.")
			return
		}
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "acme.register", Target: a.Name, Outcome: "ok",
		Detail: store.AuditDetail(map[string]any{"directory": a.DirectoryURL, "account": a.AccountURI,
			"terms": dir.TermsOfService, "eab": req.EABKID != ""})})
	httpx.JSON(w, http.StatusOK, s.viewACMEIssuer(r.Context(), a))
}

func (s *Server) acmeIssuerByPath(w http.ResponseWriter, r *http.Request) (*store.ACMEIssuer, bool) {
	a, err := s.store.ACMEIssuerByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Fail(w, r, http.StatusNotFound, "no_such_issuer", "No such ACME issuer.")
		return nil, false
	}
	if err != nil {
		httpx.Error(w, r, err)
		return nil, false
	}
	return a, true
}

func (s *Server) handleUpdateACMEIssuer(w http.ResponseWriter, r *http.Request) {
	a, ok := s.acmeIssuerByPath(w, r)
	if !ok {
		return
	}
	var req acmeIssuerRequest
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.BadRequest(w, r, err.Error())
		return
	}
	if req.Profile != a.Profile {
		dir, err := s.acme.Probe(r.Context(), s.acmeHTTP(r.Context()), a.DirectoryURL)
		if err != nil {
			httpx.Fail(w, r, http.StatusBadGateway, "acme_unreachable", err.Error())
			return
		}
		if err := checkProfile(dir, req.Profile); err != nil {
			httpx.Fail(w, r, http.StatusBadRequest, "bad_profile", err.Error())
			return
		}
		a.Profile = req.Profile
	}
	if err := s.store.UpdateACMEIssuer(r.Context(), a); err != nil {
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "acme.update", Target: a.Name, Outcome: "ok",
		Detail: store.AuditDetail(map[string]any{"profile": a.Profile})})
	httpx.JSON(w, http.StatusOK, s.viewACMEIssuer(r.Context(), a))
}

func (s *Server) handleDeleteACMEIssuer(w http.ResponseWriter, r *http.Request) {
	a, ok := s.acmeIssuerByPath(w, r)
	if !ok {
		return
	}
	if n, err := s.store.ACMEIssuerInUse(r.Context(), a.ID); err != nil {
		httpx.Error(w, r, err)
		return
	} else if n > 0 {
		httpx.Fail(w, r, http.StatusConflict, "in_use",
			fmt.Sprintf("%d certificate(s) are issued and renewed through this account. Delete them first.", n))
		return
	}
	if err := s.store.DeleteACMEIssuer(r.Context(), a.ID); err != nil {
		httpx.Error(w, r, err)
		return
	}
	s.audit(r.Context(), store.AuditEntry{Action: "acme.delete", Target: a.Name, Outcome: "ok"})
	w.WriteHeader(http.StatusNoContent)
}

// ── certificates over ACME ──────────────────────────────────────────────────────

// acmeCertSettings validates what an ACME certificate request carries beyond a name: its
// issuer, its DNS provider, and names the CA can validate and the provider can reach.
func (s *Server) acmeCertSettings(ctx context.Context, issuerID, providerID string, rawSANs []string) (*store.ACMEIssuer, *store.DNSProvider, []string, string, error) {
	iss, err := s.store.ACMEIssuerByID(ctx, issuerID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil, "no_such_issuer", errors.New("no such ACME issuer")
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	prov, err := s.store.DNSProviderByID(ctx, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil, "dns_provider_required", errors.New("choose the DNS provider the validation records are written with")
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	sans, err := acmeNames(rawSANs)
	if err != nil {
		return nil, nil, nil, "bad_san", err
	}
	var outside []string
	for _, c := range s.checkChallengeRecords(prov, sans) {
		if !c.Allowed {
			outside = append(outside, fmt.Sprintf("%s → %s", c.Name, c.Record))
		}
	}
	if len(outside) > 0 {
		return nil, nil, nil, "outside_zones", fmt.Errorf(
			"these validation records fall outside the zones %s may write (%s): %s. CNAME each _acme-challenge name into one of those zones, or add the zone to the provider",
			prov.Name, strings.ReplaceAll(prov.Zones, " ", ", "), strings.Join(outside, "; "))
	}
	return iss, prov, sans, "", nil
}

// acmeNames normalises the names of a publicly trusted certificate: DNS names only — a
// public CA validates neither IP addresses over DNS nor URIs at all — with wildcards allowed
// one label deep, as DNS-01 permits.
func acmeNames(in []string) ([]string, error) {
	sans, err := certs.NormalizeSANs(in)
	if err != nil {
		return nil, err
	}
	if len(sans) == 0 {
		return nil, errors.New("at least one host name is required")
	}
	if len(sans) > 100 {
		return nil, errors.New("a CA issues at most 100 names on one certificate")
	}
	for _, n := range sans {
		kind, _ := certs.ClassifySAN(n)
		if kind != certs.SANDNS {
			return nil, fmt.Errorf("%s: a public CA validates host names over DNS, not IP addresses or URIs", n)
		}
		if strings.Count(n, "*") > 1 || (strings.Contains(n, "*") && !strings.HasPrefix(n, "*.")) {
			return nil, fmt.Errorf("%s: a wildcard covers exactly one leftmost label (*.example.com)", n)
		}
	}
	return sans, nil
}

// startACMEOrder runs an order in the background, unless one is already running for this
// certificate. rotate forces a fresh key even when the certificate keeps its key.
func (s *Server) startACMEOrder(ctx context.Context, id string, rotate bool) bool {
	if !s.acmeBusy.start(id) {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer s.acmeBusy.done(id)
		// An edit to the names while an order ran asks for another order; twice more at most,
		// so a form saved in a loop cannot keep the CA busy.
		for range 3 {
			if !s.runACMEOrder(ctx, id, rotate) {
				return
			}
		}
	}()
	return true
}

// runACMEOrder obtains a certificate and records the outcome. A failure leaves the previous
// certificate — still valid, still delivered — exactly where it was. It reports whether the
// order must run again because the names changed while it ran.
func (s *Server) runACMEOrder(ctx context.Context, id string, rotate bool) (again bool) {
	c, err := s.store.CertificateByID(ctx, id)
	if err != nil || !c.ACME() {
		return false
	}
	first := c.Pending()
	issued, keyPEM, err := s.orderFor(ctx, c, rotate)

	// Re-read: the order took minutes, and the row may have been edited meanwhile.
	fresh, rerr := s.store.CertificateByID(ctx, id)
	if rerr != nil {
		return false // deleted while ordering — the certificate goes with it
	}
	if fresh.SANs != c.SANs {
		// The names changed under the order. Whatever came back is for the OLD names;
		// storing it (or its failure) would describe a request nobody is making any more.
		return true
	}
	if err != nil {
		s.recordACMEFailure(ctx, fresh, err)
		return false
	}
	parsed, err := certs.ParseCert(issued.CertPEM)
	if err != nil {
		s.recordACMEFailure(ctx, fresh, fmt.Errorf("the CA returned a certificate that does not parse: %w", err))
		return false
	}
	if err := certs.CheckPair(issued.CertPEM, keyPEM); err != nil {
		s.recordACMEFailure(ctx, fresh, fmt.Errorf("the CA returned a certificate for another key: %w", err))
		return false
	}
	sealed, err := s.sealer.Seal(keyPEM)
	if err != nil {
		s.recordACMEFailure(ctx, fresh, err)
		return false
	}
	fresh.CertPEM, fresh.ChainPEM, fresh.KeyEnc = issued.CertPEM, issued.ChainPEM, sealed
	fresh.KeyAlgo = certs.DescribeKey(parsed.PublicKey)
	fresh.NotBefore, fresh.NotAfter = parsed.NotBefore, parsed.NotAfter
	fresh.ValidityDays = int(parsed.NotAfter.Sub(parsed.NotBefore).Hours()/24 + 0.5)
	fresh.Status, fresh.LastError = "ok", ""
	fresh.Failures, fresh.RetryAt = 0, time.Time{}
	s.scheduleACMERenewal(ctx, fresh)
	if err := s.store.UpdateCertificate(ctx, fresh); err != nil {
		slog.Error("storing an issued certificate failed", "cert", fresh.Name, "err", err)
		return false
	}
	action := "cert.renew"
	if first {
		action = "cert.issue"
	}
	s.audit(ctx, store.AuditEntry{EnvID: fresh.EnvID, Action: action, Target: fresh.Name, Outcome: "ok",
		Detail: store.AuditDetail(map[string]any{"acme": true, "not_after": fresh.NotAfter, "renew_at": fresh.RenewAt})})
	s.alarms().fire(fresh.ID+"/renewfail", "")
	s.notifyCert(ctx, notify.CertRenewed, fresh, false,
		fmt.Sprintf("%s “%s”: valid until %s; next renewal around %s.",
			map[bool]string{true: "Issued", false: "Renewed"}[first], fresh.Name,
			fresh.NotAfter.Format("2006-01-02"), fresh.RenewAt.Format("2006-01-02")), "")
	s.resyncDeliveries(ctx)
	return false
}

// orderFor gathers what an order needs and runs it. The key is the certificate's own when it
// keeps its key, a fresh one otherwise.
func (s *Server) orderFor(ctx context.Context, c *store.Certificate, rotate bool) (*acmex.Issued, string, error) {
	iss, err := s.store.ACMEIssuerByID(ctx, c.IssuerID)
	if err != nil {
		return nil, "", fmt.Errorf("the ACME issuer is gone: %w", err)
	}
	prov, err := s.store.DNSProviderByID(ctx, c.DNSProviderID)
	if err != nil {
		return nil, "", errors.New("the certificate has no DNS provider to validate with")
	}
	acctKey, err := s.sealer.Open(iss.AccountKeyEnc)
	if err != nil {
		return nil, "", errors.New("could not decrypt the ACME account key (was the master key replaced?)")
	}
	sec, err := s.dnsSecrets(prov)
	if err != nil {
		return nil, "", err
	}
	cfg := map[string]string{}
	_ = json.Unmarshal([]byte(prov.Config), &cfg)
	p, err := s.acme.Provider(prov.Kind, cfg, sec, strings.Fields(prov.Zones))
	if err != nil {
		return nil, "", err
	}

	var key crypto.Signer
	if c.ReuseKey && !rotate && c.KeyEnc != "" {
		keyPEM, err := s.sealer.Open(c.KeyEnc)
		if err != nil {
			return nil, "", errors.New("could not decrypt the certificate's key (was the master key replaced?)")
		}
		if key, err = certs.ParseKey(keyPEM); err != nil {
			return nil, "", err
		}
	} else {
		if key, err = certs.GenerateKey(certs.KeyAlgo(c.KeyAlgo)); err != nil {
			return nil, "", err
		}
	}
	keyPEM, err := certs.EncodeKey(key)
	if err != nil {
		return nil, "", err
	}
	o := acmex.Order{Names: strings.Fields(c.SANs), Key: key, Profile: iss.Profile}
	if !c.Pending() {
		o.Replaces = acmex.CertID(c.CertPEM)
	}
	acct := &acmex.Account{DirectoryURL: iss.DirectoryURL, Email: iss.Email, URI: iss.AccountURI, KeyPEM: acctKey}
	issued, err := s.acme.Obtain(s.acmeHTTP(ctx), acct, p, o)
	if err != nil {
		return nil, "", err
	}
	return issued, keyPEM, nil
}

func (s *Server) recordACMEFailure(ctx context.Context, c *store.Certificate, err error) {
	c.Failures++
	wait := acmeBackoff(c.Failures, acmex.RateLimited(err))
	c.RetryAt = time.Now().Add(wait)
	c.Status, c.LastError = "error", err.Error()
	if uerr := s.store.UpdateCertificate(ctx, c); uerr != nil {
		slog.Error("recording an ACME failure failed", "cert", c.Name, "err", uerr)
	}
	slog.Warn("ACME order failed", "cert", c.Name, "failures", c.Failures, "retry_in", wait, "err", err)
	s.audit(ctx, store.AuditEntry{EnvID: c.EnvID, Action: "cert.renew", Target: c.Name, Outcome: "error",
		Detail: store.AuditDetail(map[string]any{"acme": true, "error": err.Error(), "retry_at": c.RetryAt})})

	if c.Pending() {
		// Never issued: nothing is at risk yet, but nothing works either. Tell once, then
		// again on the third failure in a row (the set-up is wrong, not the weather).
		stage := "first"
		if c.Failures >= 3 {
			stage = "repeated"
		}
		if s.alarms().fire(c.ID+"/renewfail", stage) {
			s.notifyCert(ctx, notify.CertRenewFailed, c, true,
				fmt.Sprintf("Daffa could not obtain “%s” from the CA. It will try again around %s.", c.Name, c.RetryAt.Format("2006-01-02 15:04 MST")),
				err.Error())
		}
		return
	}
	s.notifyCertFailure(ctx, c, time.Until(c.NotAfter), err)
}

// scheduleACMERenewal sets RenewAt: a random point in the CA's suggested window, or a third
// of the lifetime before expiry when the CA offers no window. Random within the window is
// what RFC 9773 asks — a fleet of clients renewing at the same instant is the load spike the
// window exists to spread.
func (s *Server) scheduleACMERenewal(ctx context.Context, c *store.Certificate) {
	now := time.Now()
	c.RenewCheckedAt = now
	if w := s.renewalWindow(ctx, c); w != nil {
		if !c.RenewAt.IsZero() && !c.RenewAt.Before(w.Start) && !c.RenewAt.After(w.End) {
			return // the chosen time is still inside the window: keep it, so it does not wander
		}
		at := w.Start
		if span := w.End.Sub(w.Start); span > 0 {
			at = at.Add(time.Duration(rand.Int64N(int64(span))))
		}
		c.RenewAt = at
		return
	}
	life := c.NotAfter.Sub(c.NotBefore)
	c.RenewAt = c.NotAfter.Add(-life / 3)
}

func (s *Server) renewalWindow(ctx context.Context, c *store.Certificate) *acmex.Window {
	iss, err := s.store.ACMEIssuerByID(ctx, c.IssuerID)
	if err != nil {
		return nil
	}
	acctKey, err := s.sealer.Open(iss.AccountKeyEnc)
	if err != nil {
		return nil
	}
	acct := &acmex.Account{DirectoryURL: iss.DirectoryURL, Email: iss.Email, URI: iss.AccountURI, KeyPEM: acctKey}
	w, err := s.acme.RenewalWindow(s.acmeHTTP(ctx), acct, c.CertPEM)
	if err != nil {
		if !errors.Is(err, acmex.ErrNoRenewalInfo) {
			slog.Info("asking the CA for a renewal window failed; scheduling by lifetime", "cert", c.Name, "err", err)
		}
		return nil
	}
	if !w.End.After(time.Time{}) || w.End.Before(w.Start) {
		return nil
	}
	return w
}

// sweepACME is the hourly sweep's turn for one ACME certificate: re-ask the CA for its window
// now and then, and start an order when one is due and no backoff is holding it.
func (s *Server) sweepACME(ctx context.Context, c *store.Certificate, now time.Time) {
	if s.acmeBusy.running(c.ID) {
		return
	}
	if now.Before(c.RetryAt) {
		return
	}
	if c.Pending() {
		s.startACMEOrder(ctx, c.ID, false)
		return
	}
	if c.RenewAt.IsZero() || now.Sub(c.RenewCheckedAt) >= acmeWindowRecheck {
		before := c.RenewAt
		s.scheduleACMERenewal(ctx, c)
		if err := s.store.UpdateCertificate(ctx, c); err != nil {
			return
		}
		if !before.IsZero() && c.RenewAt.Before(before) {
			slog.Info("the CA moved a renewal earlier", "cert", c.Name, "was", before, "now", c.RenewAt)
		}
	}
	if !now.Before(c.RenewAt) {
		s.startACMEOrder(ctx, c.ID, false)
	}
}

// handleACMEProviderOptions lists what a certificate form needs to offer ACME: issuers and
// DNS providers, by name. certs.view is enough — names only.
type acmeOptionsView struct {
	Issuers   []acmeOption `json:"issuers"`
	Providers []acmeOption `json:"providers"`
}

type acmeOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) handleACMEOptions(w http.ResponseWriter, r *http.Request) {
	out := acmeOptionsView{Issuers: []acmeOption{}, Providers: []acmeOption{}}
	if list, err := s.store.ListACMEIssuers(r.Context()); err == nil {
		for _, a := range list {
			out.Issuers = append(out.Issuers, acmeOption{a.ID, a.Name})
		}
	}
	if list, err := s.store.ListDNSProviders(r.Context()); err == nil {
		for _, p := range list {
			out.Providers = append(out.Providers, acmeOption{p.ID, p.Name})
		}
	}
	httpx.JSON(w, http.StatusOK, out)
}
