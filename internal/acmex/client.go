package acmex

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/acme"
	"github.com/go-acme/lego/v4/acme/api"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/lego"
	legolog "github.com/go-acme/lego/v4/log"
	"github.com/go-acme/lego/v4/registration"
)

func init() {
	// lego narrates every order on stderr. Daffa logs through slog; lego's play-by-play is
	// debug detail, and the outcome is logged (and stored on the certificate) by the caller.
	legolog.Logger = log.New(debugWriter{}, "", 0)
}

// debugWriter resolves slog.Default at every write, not at init, so lego's lines follow
// whatever handler the process installs after start-up.
type debugWriter struct{}

func (debugWriter) Write(p []byte) (int, error) {
	slog.Debug(strings.TrimSpace(string(p)), "component", "acme")
	return len(p), nil
}

// Well-known directories, offered as presets. Any RFC 8555 directory works.
const (
	LetsEncrypt        = "https://acme-v02.api.letsencrypt.org/directory"
	LetsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
	GoogleTrust        = "https://dv.acme-v02.api.pki.goog/directory"
	GoogleTrustStaging = "https://dv.acme-v02.test-api.pki.goog/directory"
)

// Preset is a directory the UI offers by name.
type Preset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url"`
	// EAB: the CA binds every ACME account to an account of its own, so registration needs a
	// key id and HMAC key issued there.
	EAB     bool   `json:"eab"`
	Staging bool   `json:"staging"`
	Help    string `json:"help,omitempty"`
}

// Presets are the CAs Daffa knows by name. Their staging twins issue untrusted certificates
// against generous rate limits, for proving a set-up before it counts.
func Presets() []Preset {
	gts := "Create the binding with `gcloud publicca external-account-keys create` in a project with the Public CA API enabled. The key is single-use and expires if unused."
	return []Preset{
		{ID: "letsencrypt", Label: "Let's Encrypt", URL: LetsEncrypt},
		{ID: "letsencrypt-staging", Label: "Let's Encrypt (staging)", URL: LetsEncryptStaging, Staging: true},
		{ID: "gts", Label: "Google Trust Services", URL: GoogleTrust, EAB: true, Help: gts},
		{ID: "gts-staging", Label: "Google Trust Services (staging)", URL: GoogleTrustStaging, EAB: true, Staging: true,
			Help: "Staging needs its own binding: create it with `gcloud publicca external-account-keys create` after `gcloud config set api_endpoint_overrides/publicca https://preprod-publicca.googleapis.com/`."},
	}
}

// Directory is what a CA says about itself, read before an account is made there.
type Directory struct {
	URL            string            `json:"url"`
	TermsOfService string            `json:"terms_of_service,omitempty"`
	Website        string            `json:"website,omitempty"`
	CAAIdentities  []string          `json:"caa_identities,omitempty"`
	EABRequired    bool              `json:"eab_required"`
	Profiles       map[string]string `json:"profiles,omitempty"`
	RenewalInfo    bool              `json:"renewal_info"` // the CA offers RFC 9773 renewal windows
}

// Probe reads a directory. It is a plain GET: no account, no state.
func Probe(ctx context.Context, hc *http.Client, url string) (*Directory, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("an ACME directory URL starts with https://")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching the ACME directory: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the ACME directory answered %s", resp.Status)
	}
	var d acme.Directory
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return nil, fmt.Errorf("that URL is not an ACME directory: %w", err)
	}
	if d.NewOrderURL == "" || d.NewAccountURL == "" {
		return nil, errors.New("that URL is not an ACME directory (no newOrder or newAccount)")
	}
	return &Directory{
		URL: url, TermsOfService: d.Meta.TermsOfService, Website: d.Meta.Website,
		CAAIdentities: d.Meta.CaaIdentities, EABRequired: d.Meta.ExternalAccountRequired,
		Profiles: d.Meta.Profiles, RenewalInfo: d.RenewalInfo != "",
	}, nil
}

// Account is an account at a CA, as the caller stores it: the key sealed, the rest plain.
type Account struct {
	DirectoryURL string
	Email        string
	URI          string
	KeyPEM       string
}

type user struct {
	email string
	reg   *registration.Resource
	key   crypto.PrivateKey
}

func (u *user) GetEmail() string                        { return u.email }
func (u *user) GetRegistration() *registration.Resource { return u.reg }
func (u *user) GetPrivateKey() crypto.PrivateKey        { return u.key }

func client(hc *http.Client, dirURL string, u *user) (*lego.Client, error) {
	cfg := lego.NewConfig(u)
	cfg.CADirURL = dirURL
	cfg.HTTPClient = hc
	cfg.UserAgent = "daffa"
	// The private key is always ours (Order.KeyPEM), so the certifier's own default never
	// applies; it is set to the common case anyway.
	cfg.Certificate.Timeout = 90 * time.Second
	return lego.NewClient(cfg)
}

// Register creates an account at a CA. eabKID and eabHMAC bind it to an account at the CA
// (Google Trust Services requires this); they are used here and nowhere else. The caller
// has the person's agreement to the CA's terms — Register asserts it to the CA.
func Register(hc *http.Client, dirURL, email, eabKID, eabHMAC string) (*Account, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	u := &user{email: email, key: key}
	c, err := client(hc, dirURL, u)
	if err != nil {
		return nil, fmt.Errorf("reaching the ACME directory: %w", err)
	}
	var reg *registration.Resource
	if eabKID != "" || eabHMAC != "" {
		reg, err = c.Registration.RegisterWithExternalAccountBinding(registration.RegisterEABOptions{
			TermsOfServiceAgreed: true, Kid: strings.TrimSpace(eabKID), HmacEncoded: strings.TrimSpace(eabHMAC),
		})
	} else {
		if c.GetExternalAccountRequired() {
			return nil, errors.New("this CA requires an external account binding: give its key id and HMAC key")
		}
		reg, err = c.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
	}
	if err != nil {
		return nil, fmt.Errorf("registering the account: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &Account{
		DirectoryURL: dirURL, Email: email, URI: reg.URI,
		KeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	}, nil
}

func (a *Account) user() (*user, error) {
	block, _ := pem.Decode([]byte(a.KeyPEM))
	if block == nil {
		return nil, errors.New("the account key is not PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the account key: %w", err)
	}
	return &user{email: a.Email, key: key, reg: &registration.Resource{URI: a.URI}}, nil
}

// SetResolvers points every DNS lookup ACME validation makes — CNAME following, zone
// discovery, propagation checks — at these servers instead of the system's. lego keeps this
// process-wide, so it is set once, at start-up, and not per order.
func SetResolvers(servers []string) {
	if len(servers) == 0 {
		return
	}
	_ = dns01.AddRecursiveNameservers(servers)(nil)
	resolversSet = true
}

// resolversSet: with explicit resolvers, propagation is checked against them rather than the
// zone's authoritative servers, which a split-horizon set-up cannot reach.
var resolversSet bool

// Order is one certificate request.
type Order struct {
	Names []string
	// Key is the certificate's private key — fresh for a new key, the old one to keep it.
	Key crypto.Signer
	// Profile is the CA profile to ask for; empty takes the CA's default.
	Profile string
	// Replaces is the RFC 9773 identifier of the certificate this order renews. A CA that
	// supports it exempts the order from some rate limits and keeps its renewal statistics
	// straight; one that does not ignores it.
	Replaces string
}

// Issued is what a completed order returns.
type Issued struct {
	CertPEM  string // the leaf
	ChainPEM string // the intermediates, leaf excluded
}

// Obtain runs an order to completion: authorizations over DNS-01 through provider, then
// finalization. It blocks for as long as DNS propagation takes — minutes, on a slow
// provider — and is not cancellable mid-flight (lego's API is not), so callers run it off
// the request path.
func Obtain(hc *http.Client, acct *Account, provider challenge.Provider, o Order) (*Issued, error) {
	if len(o.Names) == 0 {
		return nil, errors.New("an order needs at least one name")
	}
	u, err := acct.user()
	if err != nil {
		return nil, err
	}
	c, err := client(hc, acct.DirectoryURL, u)
	if err != nil {
		return nil, fmt.Errorf("reaching the ACME directory: %w", err)
	}
	var opts []dns01.ChallengeOption
	if resolversSet {
		opts = append(opts, dns01.DisableAuthoritativeNssPropagationRequirement())
	}
	if err := c.Challenge.SetDNS01Provider(provider, opts...); err != nil {
		return nil, err
	}
	res, err := c.Certificate.Obtain(certificate.ObtainRequest{
		Domains: o.Names, PrivateKey: o.Key, Bundle: false,
		Profile: o.Profile, ReplacesCertID: o.Replaces,
	})
	if err != nil {
		return nil, Explain(err)
	}
	return &Issued{CertPEM: string(res.Certificate), ChainPEM: string(res.IssuerCertificate)}, nil
}

// Window is a CA's suggested renewal window for one certificate (RFC 9773).
type Window struct {
	Start, End time.Time
	// RetryAfter is when to ask again; the CA may move the window (ahead of a revocation).
	RetryAfter time.Duration
	// Explanation is a URL the CA gives when the window is unusual — show it to the operator.
	Explanation string
}

// ErrNoRenewalInfo means the CA does not offer renewal windows; schedule by lifetime instead.
var ErrNoRenewalInfo = errors.New("the CA does not offer renewal information")

// RenewalWindow asks the CA when a certificate should be renewed.
func RenewalWindow(hc *http.Client, acct *Account, certPEM string) (*Window, error) {
	leaf, err := parseLeaf(certPEM)
	if err != nil {
		return nil, err
	}
	u, err := acct.user()
	if err != nil {
		return nil, err
	}
	c, err := client(hc, acct.DirectoryURL, u)
	if err != nil {
		return nil, err
	}
	info, err := c.Certificate.GetRenewalInfo(certificate.RenewalInfoRequest{Cert: leaf})
	if errors.Is(err, api.ErrNoARI) {
		return nil, ErrNoRenewalInfo
	}
	if err != nil {
		return nil, err
	}
	return &Window{
		Start: info.SuggestedWindow.Start, End: info.SuggestedWindow.End,
		RetryAfter: info.RetryAfter, Explanation: info.ExplanationURL,
	}, nil
}

// CertID is the RFC 9773 identifier of a certificate, for Order.Replaces.
func CertID(certPEM string) string {
	leaf, err := parseLeaf(certPEM)
	if err != nil {
		return ""
	}
	id, err := certificate.MakeARICertID(leaf)
	if err != nil {
		return ""
	}
	return id
}

func parseLeaf(certPEM string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, errors.New("not a PEM certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

// RateLimited reports an error the CA returned because a rate limit was hit, so the caller
// can back off for longer than it would after an ordinary failure.
func RateLimited(err error) bool {
	var pd *acme.ProblemDetails
	return errors.As(err, &pd) && pd.Type == "urn:ietf:params:acme:error:rateLimited"
}

// Explain trims lego's error chains into something an operator can act on. lego wraps an
// order's per-name failures into one long string; the CA's problem detail is the useful part.
func Explain(err error) error {
	if err == nil {
		return nil
	}
	var pd *acme.ProblemDetails
	if errors.As(err, &pd) {
		msg := pd.Detail
		if msg == "" {
			msg = pd.Type
		}
		return &caError{msg: "the CA refused: " + msg, err: err}
	}
	return err
}

type caError struct {
	msg string
	err error
}

func (e *caError) Error() string { return e.msg }
func (e *caError) Unwrap() error { return e.err }
