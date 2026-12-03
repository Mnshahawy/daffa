# Certificates

Daffa issues, renews and delivers TLS certificates. A certificate comes from one of three
places:

- **An internal CA** Daffa holds: for names only your own machines need to trust — service
  meshes, mTLS between services, internal dashboards.
- **A public CA over ACME** — Let's Encrypt, Google Trust Services, or any RFC 8555 CA: for
  names the rest of the world connects to.
- **An upload**: tracked, delivered and alerted on, but only you can renew it.

Either way, a **delivery** keeps the certificate current inside a named volume on a cluster,
where a container mounts it. Certificates live on each cluster's **Certificates** page; the
CAs, ACME accounts and DNS credentials behind them are under **Settings → Authorities**.

## Public certificates (ACME)

Daffa validates ACME certificates over **DNS** (the `dns-01` challenge). That means:

- **Wildcards work** (`*.example.com`).
- **Nothing needs port 80 or 443.** A mail server that exposes only 25, 465, 587 and 993
  gets a publicly trusted certificate the same way a web server does.
- Daffa needs to **write one TXT record per name** while validating, through a DNS provider
  you configure.

### 1. Add a DNS provider

**Settings → Authorities → DNS providers → Add provider.** Cloudflare and RFC 2136
(dynamic updates to BIND, PowerDNS, Knot…) are supported.

Every provider lists the **zones it may write in**, and Daffa refuses to write outside them,
whatever the token itself allows. The safe set-up keeps the token away from your real zone:

1. Create a small zone used only for validation, e.g. `acme.example.com`.
2. Give the token **DNS edit on that zone only** (for Cloudflare: Zone · DNS · Edit, scoped to
   that one zone).
3. For each certificate name, add a CNAME once, by hand:

   ```
   _acme-challenge.mail.example.com.  CNAME  mail.acme.example.com.
   ```

   A wildcard validates at the name below it, so `*.mx.example.com` and `mx.example.com`
   share `_acme-challenge.mx.example.com`.

Now a leaked token can forge validation records in `acme.example.com`, and change nothing
else: not your MX records, not your A records. The certificate form shows where each name's
record will land before you order, with a ✓ or ✗ per name.

### 2. Add an ACME issuer

**Settings → Authorities → ACME issuers → Add issuer.** Pick the CA:

| CA | Notes |
| --- | --- |
| Let's Encrypt | No account needed beforehand. |
| Google Trust Services | Needs an **external account binding**: create one with `gcloud publicca external-account-keys create` in a Google Cloud project with the Public CA API enabled, and paste the key id and HMAC key. It is used once, to register, and is not stored. |
| Either one's **staging** | Issues untrusted certificates against generous rate limits. Prove your set-up there first. |
| Another ACME directory | Any RFC 8555 CA, by its directory URL. A private ACME server (step-ca, for example) works if its root is a CA Daffa trusts for outbound calls. |

Registering creates an account at the CA and asks you to accept its terms. The account key
is generated on the box and sealed at rest.

**Profiles.** Some CAs offer profiles that trade lifetime against other properties. Daffa
offers each CA's default (90 days at both CAs today) and any longer-lived profile, but
**refuses short-lived ones** (days): if Daffa were down for a few days, their certificates
would expire.

### 3. Order the certificate

On a cluster's **Certificates** page, **Add certificate → Public CA (ACME)**. Choose the
issuer and the DNS provider, and list the host names. The order runs in the background:
validation over DNS takes a minute or two, during which the certificate shows
**Issuing**. Deliveries that carry it wait until it exists.

### Renewal

Daffa renews when the **CA** says to: it asks the CA for a renewal window
([RFC 9773](https://www.rfc-editor.org/rfc/rfc9773)) and picks a random time inside it, so
certificates do not all renew at once. A CA without renewal windows gets a renewal a third of
the lifetime before expiry (30 days ahead, for 90 days). Daffa asks again every six hours, so
a CA that pulls a window earlier (ahead of a mass revocation, say) is followed.

Each renewal uses a **fresh key**, unless you switch on **Keep the same key**. Do that for
consumers that pin the key itself, such as a DANE TLSA `3 1 1` record for a mail server.

**When it fails**, the certificate shows the CA's or DNS provider's error, and Daffa:

- keeps serving and delivering the current certificate, which is still valid;
- retries after one hour, then two, then four, and so on up to a day; after a rate-limit
  refusal it waits at least three hours;
- notifies on the first failure and again as expiry gets close.

**Renew** on the certificate retries immediately, ignoring the wait, for when you have just
fixed the cause.

## Deliveries and reloading

A delivery writes `<name>.crt` (leaf plus chain) and `<name>.key` into a volume, on every node
of the cluster. Your service should **reload the files when they change** rather than be
restarted:

- **Traefik**: tick *Render a Traefik file-provider fragment*; Traefik's file provider
  hot-reloads.
- **Your own service**: watch the **directory**, not the files. Daffa writes the certificate
  and key first and its `.daffa-certs-manifest` file last, so a change to `.daffa-certs-manifest` means
  the pair is complete and consistent. Watching a file directly can miss a replaced file, and
  can see a new certificate before its new key.

*Restart after sync* (restart named containers) exists for consumers that cannot reload. It
restarts containers by name on each node, which does not reach a Swarm service's tasks; give
those services a reload instead.
