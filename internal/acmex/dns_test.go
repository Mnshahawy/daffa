package acmex

import (
	"strings"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/challenge"
)

func TestNormalizeZones(t *testing.T) {
	got, err := NormalizeZones([]string{" Example.COM. ", "acme.example.net", "example.com", ""})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "acme.example.net,example.com" {
		t.Fatalf("got %v", got)
	}
	for _, bad := range [][]string{nil, {""}, {"*.example.com"}, {"localhost"}, {"https://example.com"}} {
		if _, err := NormalizeZones(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestInZones(t *testing.T) {
	zones := []string{"example.com"}
	for name, want := range map[string]bool{
		"_acme-challenge.mx.example.com.": true,
		"example.com":                     true,
		"EXAMPLE.com.":                    true,
		"notexample.com":                  false, // a suffix match must be on a label boundary
		"example.com.evil.net":            false,
		"_acme-challenge.example.org":     false,
	} {
		if got := InZones(name, zones); got != want {
			t.Errorf("InZones(%q) = %v; want %v", name, got, want)
		}
	}
}

func TestValidateProvider(t *testing.T) {
	if err := ValidateProvider("cloudflare", nil, map[string]string{"api_token": "t"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProvider("cloudflare", nil, nil); err == nil {
		t.Error("a Cloudflare provider without its token was accepted")
	}
	// A secret passed as plain config would be stored unsealed.
	if err := ValidateProvider("cloudflare", map[string]string{"api_token": "t"}, nil); err == nil {
		t.Error("a secret given as config was accepted")
	}
	if err := ValidateProvider("rfc2136", map[string]string{"nameserver": "ns1.example.com:53"}, map[string]string{"bogus": "x"}); err == nil {
		t.Error("an unknown secret was accepted")
	}
	if err := ValidateProvider("route66", nil, nil); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

type recorder struct{ presented, cleaned []string }

func (r *recorder) Present(domain, _, _ string) error {
	r.presented = append(r.presented, domain)
	return nil
}

func (r *recorder) CleanUp(domain, _, _ string) error {
	r.cleaned = append(r.cleaned, domain)
	return nil
}

// The fence refuses a record outside the provider's zones before the provider is called,
// and names the record and the fix.
func TestFenceRefusesRecordsOutsideZones(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true") // no DNS lookups in a unit test
	inner := &recorder{}
	f := &fenced{inner: inner, zones: []string{"example.com"}}

	if err := f.Present("mx.example.com", "tok", "auth"); err != nil {
		t.Fatal(err)
	}
	err := f.Present("mx.example.org", "tok", "auth")
	if err == nil || !strings.Contains(err.Error(), "_acme-challenge.mx.example.org") || !strings.Contains(err.Error(), "CNAME") {
		t.Fatalf("an out-of-zone record: %v", err)
	}
	_ = f.CleanUp("mx.example.org", "tok", "auth")
	_ = f.CleanUp("mx.example.com", "tok", "auth")
	if strings.Join(inner.presented, ",") != "mx.example.com" || strings.Join(inner.cleaned, ",") != "mx.example.com" {
		t.Fatalf("the provider was called for %v / %v", inner.presented, inner.cleaned)
	}
}

func TestChallengeRecordStripsWildcard(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")
	if got := ChallengeRecord("*.mx.example.com"); got != "_acme-challenge.mx.example.com" {
		t.Fatalf("got %q", got)
	}
}

func TestPresetsAreHTTPS(t *testing.T) {
	for _, p := range Presets() {
		if !strings.HasPrefix(p.URL, "https://") || !strings.HasSuffix(p.URL, "/directory") {
			t.Errorf("%s: %s", p.ID, p.URL)
		}
	}
}

type seqRecorder struct{ recorder }

func (*seqRecorder) Sequential() time.Duration { return 7 * time.Second }

// The fence must not hide lego's Sequential marker: without it, a provider that replaces a
// name's TXT set on insert loses the wildcard's record when the base name is presented.
func TestFencePassesSequentialThrough(t *testing.T) {
	kinds = append(kinds, Kind{Kind: "test-seq", build: func(_, _ map[string]string) (challenge.Provider, error) { return &seqRecorder{}, nil }},
		Kind{Kind: "test-par", build: func(_, _ map[string]string) (challenge.Provider, error) { return &recorder{}, nil }})
	defer func() { kinds = kinds[:len(kinds)-2] }()

	p, err := NewDNSProvider("test-seq", nil, nil, []string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := p.(sequential)
	if !ok || s.Sequential() != 7*time.Second {
		t.Fatal("a sequential provider lost its Sequential method behind the fence")
	}
	p, _ = NewDNSProvider("test-par", nil, nil, []string{"example.com"})
	if _, ok := p.(sequential); ok {
		t.Fatal("a parallel provider gained a Sequential method")
	}
	// The real RFC 2136 provider is sequential; make sure the kind table keeps it so.
	p, err = NewDNSProvider("rfc2136", map[string]string{"nameserver": "127.0.0.1:53"}, nil, []string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(sequential); !ok {
		t.Fatal("rfc2136 behind the fence is not sequential")
	}
}
