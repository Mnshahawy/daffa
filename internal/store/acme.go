package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DNSProvider is a credential that can write DNS records in a declared set of zones. ACME's
// DNS-01 challenge is its first consumer; it is a resource of its own so the power to edit
// DNS is granted, listed and revoked in one place rather than buried in each certificate.
//
// Zones bounds what Daffa will write with it, independently of what the token itself allows:
// a challenge whose record would land outside them is refused before the provider is called.
// The intended set-up is a token scoped to ONE dedicated validation zone, with each
// certificate name's _acme-challenge record CNAMEd into it — then a leaked token can forge
// validation records and nothing else (.ai/acme.md).
type DNSProvider struct {
	ID   string
	Name string
	Kind string // cloudflare | rfc2136
	// Config is the provider's non-secret settings as JSON (a nameserver address, a TSIG key
	// name); SecretEnc is the sealed JSON of its secrets (an API token, a TSIG secret).
	Config    string
	SecretEnc string
	Zones     string // space-separated
	CreatedAt time.Time
	CreatedBy string
}

const dnsProviderCols = `id, name, kind, config, secret_enc, zones, created_at, created_by`

func scanDNSProvider(sc interface{ Scan(...any) error }) (*DNSProvider, error) {
	var p DNSProvider
	var createdAt string
	var createdBy sql.NullString
	err := sc.Scan(&p.ID, &p.Name, &p.Kind, &p.Config, &p.SecretEnc, &p.Zones, &createdAt, &createdBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.CreatedAt = parseTS(createdAt)
	p.CreatedBy = createdBy.String
	return &p, nil
}

func (s *Store) CreateDNSProvider(ctx context.Context, p *DNSProvider) error {
	if p.ID == "" {
		p.ID = "dns_" + NewID()
	}
	p.CreatedAt = now()
	_, err := s.exec(ctx, `INSERT INTO dns_providers (`+dnsProviderCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Kind, p.Config, p.SecretEnc, p.Zones, ts(p.CreatedAt), nullStr(p.CreatedBy))
	if err != nil {
		return fmt.Errorf("store: creating DNS provider: %w", err)
	}
	return nil
}

func (s *Store) DNSProviderByID(ctx context.Context, id string) (*DNSProvider, error) {
	return scanDNSProvider(s.queryRow(ctx, `SELECT `+dnsProviderCols+` FROM dns_providers WHERE id = ?`, id))
}

func (s *Store) ListDNSProviders(ctx context.Context) ([]*DNSProvider, error) {
	rows, err := s.query(ctx, `SELECT `+dnsProviderCols+` FROM dns_providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: listing DNS providers: %w", err)
	}
	defer rows.Close()
	var out []*DNSProvider
	for rows.Next() {
		p, err := scanDNSProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateDNSProvider rewrites settings, secrets and zones. The kind is fixed: a different
// kind is a different credential.
func (s *Store) UpdateDNSProvider(ctx context.Context, p *DNSProvider) error {
	_, err := s.exec(ctx, `UPDATE dns_providers SET config = ?, secret_enc = ?, zones = ? WHERE id = ?`,
		p.Config, p.SecretEnc, p.Zones, p.ID)
	return err
}

// DNSProviderInUse counts the certificates that validate through this provider.
func (s *Store) DNSProviderInUse(ctx context.Context, id string) (int, error) {
	var n int
	err := s.queryRow(ctx, `SELECT COUNT(*) FROM certificates WHERE dns_provider_id = ?`, id).Scan(&n)
	return n, err
}

func (s *Store) DeleteDNSProvider(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM dns_providers WHERE id = ?`, id)
	return err
}

// ACMEIssuer is an account at an ACME CA. The account key is sealed; the account URL is the
// CA's name for it and is public. Profile, when set, is asked for on every order (a CA's
// profiles trade lifetime against other properties — see .ai/acme.md).
type ACMEIssuer struct {
	ID            string
	Name          string
	DirectoryURL  string
	Email         string
	AccountURI    string
	AccountKeyEnc string
	Profile       string
	CreatedAt     time.Time
	CreatedBy     string
}

const acmeIssuerCols = `id, name, directory_url, email, account_uri, account_key_enc, profile, created_at, created_by`

func scanACMEIssuer(sc interface{ Scan(...any) error }) (*ACMEIssuer, error) {
	var a ACMEIssuer
	var createdAt string
	var createdBy sql.NullString
	err := sc.Scan(&a.ID, &a.Name, &a.DirectoryURL, &a.Email, &a.AccountURI, &a.AccountKeyEnc,
		&a.Profile, &createdAt, &createdBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.CreatedAt = parseTS(createdAt)
	a.CreatedBy = createdBy.String
	return &a, nil
}

func (s *Store) CreateACMEIssuer(ctx context.Context, a *ACMEIssuer) error {
	if a.ID == "" {
		a.ID = "acme_" + NewID()
	}
	a.CreatedAt = now()
	_, err := s.exec(ctx, `INSERT INTO acme_issuers (`+acmeIssuerCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.DirectoryURL, a.Email, a.AccountURI, a.AccountKeyEnc, a.Profile,
		ts(a.CreatedAt), nullStr(a.CreatedBy))
	if err != nil {
		return fmt.Errorf("store: creating ACME issuer: %w", err)
	}
	return nil
}

func (s *Store) ACMEIssuerByID(ctx context.Context, id string) (*ACMEIssuer, error) {
	return scanACMEIssuer(s.queryRow(ctx, `SELECT `+acmeIssuerCols+` FROM acme_issuers WHERE id = ?`, id))
}

func (s *Store) ListACMEIssuers(ctx context.Context) ([]*ACMEIssuer, error) {
	rows, err := s.query(ctx, `SELECT `+acmeIssuerCols+` FROM acme_issuers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: listing ACME issuers: %w", err)
	}
	defer rows.Close()
	var out []*ACMEIssuer
	for rows.Next() {
		a, err := scanACMEIssuer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateACMEIssuer changes what may change without a new account: the profile.
func (s *Store) UpdateACMEIssuer(ctx context.Context, a *ACMEIssuer) error {
	_, err := s.exec(ctx, `UPDATE acme_issuers SET profile = ? WHERE id = ?`, a.Profile, a.ID)
	return err
}

// ACMEIssuerInUse counts the certificates this account renews.
func (s *Store) ACMEIssuerInUse(ctx context.Context, id string) (int, error) {
	var n int
	err := s.queryRow(ctx, `SELECT COUNT(*) FROM certificates WHERE issuer_id = ?`, id).Scan(&n)
	return n, err
}

func (s *Store) DeleteACMEIssuer(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM acme_issuers WHERE id = ?`, id)
	return err
}

// ACMECertificates returns every certificate an ACME issuer renews — the renewal sweep's
// working set.
func (s *Store) ACMECertificates(ctx context.Context) ([]*Certificate, error) {
	rows, err := s.query(ctx, `SELECT `+certCols+` FROM certificates WHERE issuer_id IS NOT NULL ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: listing ACME certificates: %w", err)
	}
	defer rows.Close()
	var out []*Certificate
	for rows.Next() {
		c, err := scanCert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
