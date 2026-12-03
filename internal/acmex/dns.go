// Package acmex is Daffa's ACME client: accounts, DNS-validated orders and renewal
// information, over github.com/go-acme/lego. It knows nothing about the store — the API
// layer hands it decrypted material and persists what comes back — so the part that talks
// to a CA can be exercised against a test CA without a database.
package acmex

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/providers/dns/cloudflare"
	"github.com/go-acme/lego/v4/providers/dns/rfc2136"
)

// Field describes one setting of a DNS provider kind, for the form that collects it.
type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
	Help     string `json:"help,omitempty"`
}

// Kind is a DNS provider Daffa can drive.
type Kind struct {
	Kind   string  `json:"kind"`
	Label  string  `json:"label"`
	Fields []Field `json:"fields"`
	build  func(cfg, secrets map[string]string) (challenge.Provider, error)
}

// Each provider is imported on its own, never lego's providers/dns registry: that package
// links every cloud SDK lego supports into the binary. Adding a kind is one entry here.
var kinds = []Kind{
	{
		Kind: "cloudflare", Label: "Cloudflare",
		Fields: []Field{
			{Key: "api_token", Label: "API token", Secret: true, Required: true,
				Help: "A token with Zone · DNS · Edit on the zones below, and nothing else."},
			{Key: "zone_token", Label: "Zone read token", Secret: true,
				Help: "Only if the token above cannot read the zone list: a separate token with Zone · Zone · Read."},
		},
		build: func(cfg, sec map[string]string) (challenge.Provider, error) {
			c := cloudflare.NewDefaultConfig()
			c.AuthToken = sec["api_token"]
			c.ZoneToken = sec["zone_token"]
			c.PropagationTimeout = 5 * time.Minute
			return cloudflare.NewDNSProviderConfig(c)
		},
	},
	{
		Kind: "rfc2136", Label: "RFC 2136 (BIND, PowerDNS, Knot…)",
		Fields: []Field{
			{Key: "nameserver", Label: "Primary nameserver", Required: true, Help: "host:port that accepts dynamic updates, e.g. ns1.example.com:53"},
			{Key: "tsig_key", Label: "TSIG key name", Help: "Leave empty for an unauthenticated update (only on a private network)."},
			{Key: "tsig_algorithm", Label: "TSIG algorithm", Help: "Default hmac-sha256."},
			{Key: "tsig_secret", Label: "TSIG secret", Secret: true},
		},
		build: func(cfg, sec map[string]string) (challenge.Provider, error) {
			c := rfc2136.NewDefaultConfig()
			c.Nameserver = cfg["nameserver"]
			c.TSIGKey = cfg["tsig_key"]
			c.TSIGAlgorithm = cfg["tsig_algorithm"]
			if c.TSIGAlgorithm == "" {
				c.TSIGAlgorithm = "hmac-sha256"
			}
			c.TSIGAlgorithm = dns01.ToFqdn(strings.ToLower(c.TSIGAlgorithm))
			c.TSIGSecret = sec["tsig_secret"]
			if (c.TSIGKey == "") != (c.TSIGSecret == "") {
				return nil, errors.New("rfc2136: a TSIG key name and its secret go together")
			}
			c.PropagationTimeout = 5 * time.Minute
			return rfc2136.NewDNSProviderConfig(c)
		},
	},
}

// Kinds lists the DNS provider kinds, for the API to offer.
func Kinds() []Kind { return kinds }

func kindOf(kind string) (*Kind, bool) {
	i := slices.IndexFunc(kinds, func(k Kind) bool { return k.Kind == kind })
	if i < 0 {
		return nil, false
	}
	return &kinds[i], true
}

// ValidateProvider checks a provider's settings the way the form should have: a known kind,
// every required field, no field the kind does not have. It does not call the provider.
func ValidateProvider(kind string, cfg, secrets map[string]string) error {
	k, ok := kindOf(kind)
	if !ok {
		return fmt.Errorf("unknown DNS provider kind %q", kind)
	}
	known := map[string]Field{}
	for _, f := range k.Fields {
		known[f.Key] = f
		v := cfg[f.Key]
		if f.Secret {
			v = secrets[f.Key]
		}
		if f.Required && strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s needs %s", k.Label, strings.ToLower(f.Label))
		}
	}
	for key := range cfg {
		if f, ok := known[key]; !ok || f.Secret {
			return fmt.Errorf("%s has no setting %q", k.Label, key)
		}
	}
	for key := range secrets {
		if f, ok := known[key]; !ok || !f.Secret {
			return fmt.Errorf("%s has no secret %q", k.Label, key)
		}
	}
	return nil
}

// NormalizeZones turns the zones a provider may write into canonical form: lower case, no
// trailing dot, deduplicated, sorted. At least one is required — a provider with no zone
// list would be a token Daffa points at whatever a CNAME says.
func NormalizeZones(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, z := range in {
		z = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(z)), ".")
		if z == "" {
			continue
		}
		if strings.ContainsAny(z, " */:@") || !strings.Contains(z, ".") {
			return nil, fmt.Errorf("%q is not a DNS zone (expected a name like example.com)", z)
		}
		if !seen[z] {
			seen[z] = true
			out = append(out, z)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("list at least one zone this provider may write records in")
	}
	slices.Sort(out)
	return out, nil
}

// InZones reports whether a DNS name falls inside one of zones.
func InZones(fqdn string, zones []string) bool {
	name := strings.TrimSuffix(strings.ToLower(fqdn), ".")
	for _, z := range zones {
		if name == z || strings.HasSuffix(name, "."+z) {
			return true
		}
	}
	return false
}

// ChallengeRecord is where the validation TXT record for name will be written: the
// _acme-challenge name, after following any CNAME chain from it. A wildcard validates at the
// name below it, so "*.mx.example.com" and "mx.example.com" share one record.
func ChallengeRecord(name string) string {
	name = strings.TrimPrefix(name, "*.")
	return strings.TrimSuffix(dns01.GetChallengeInfo(name, "").EffectiveFQDN, ".")
}

// NewDNSProvider builds the provider a challenge is solved with, fenced to zones: a record
// that would land outside them is refused before the provider is called. The fence is
// Daffa's, not the token's, so it holds even when the token is broader than it should be.
func NewDNSProvider(kind string, cfg, secrets map[string]string, zones []string) (challenge.Provider, error) {
	k, ok := kindOf(kind)
	if !ok {
		return nil, fmt.Errorf("unknown DNS provider kind %q", kind)
	}
	p, err := k.build(cfg, secrets)
	if err != nil {
		return nil, err
	}
	f := &fenced{inner: p, zones: zones}
	if _, ok := p.(sequential); ok {
		return &fencedSequential{f}, nil
	}
	return f, nil
}

// sequential is lego's marker for a provider that can hold only one validation record per
// name at a time — RFC 2136 replaces the whole TXT set on every insert. lego then solves
// the names one after another instead of presenting them all at once. A wrapper that hid
// the method would break exactly the certificate this feature exists for: a wildcard and its
// base name share one _acme-challenge record, and the second insert would erase the first.
type sequential interface{ Sequential() time.Duration }

type fencedSequential struct{ *fenced }

func (f *fencedSequential) Sequential() time.Duration {
	return f.inner.(sequential).Sequential()
}

type fenced struct {
	inner challenge.Provider
	zones []string
}

func (f *fenced) check(domain, keyAuth string) error {
	at := strings.TrimSuffix(dns01.GetChallengeInfo(domain, keyAuth).EffectiveFQDN, ".")
	if InZones(at, f.zones) {
		return nil
	}
	return fmt.Errorf("the validation record for %s would be written at %s, outside the zones this DNS provider may write (%s). "+
		"Point _acme-challenge.%s at one of them with a CNAME, or add its zone to the provider",
		domain, at, strings.Join(f.zones, ", "), domain)
}

func (f *fenced) Present(domain, token, keyAuth string) error {
	if err := f.check(domain, keyAuth); err != nil {
		return err
	}
	return f.inner.Present(domain, token, keyAuth)
}

func (f *fenced) CleanUp(domain, token, keyAuth string) error {
	if f.check(domain, keyAuth) != nil {
		return nil // nothing was written there
	}
	return f.inner.CleanUp(domain, token, keyAuth)
}

func (f *fenced) Timeout() (timeout, interval time.Duration) {
	if t, ok := f.inner.(challenge.ProviderTimeout); ok {
		return t.Timeout()
	}
	return dns01.DefaultPropagationTimeout, dns01.DefaultPollingInterval
}
