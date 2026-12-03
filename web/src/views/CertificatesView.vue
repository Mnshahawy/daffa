<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type CertDelivery, type Certificate, type DnsCheck } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import { confirm } from '@mnshahawy/daffa-console-ui'
import { toast } from '@mnshahawy/daffa-console-ui'
import { daysLeft, expiry } from '@/lib/certdates'
import type { Status } from '@/lib/status'
import { AppIcon } from '@mnshahawy/daffa-console-ui'
import { BaseButton } from '@mnshahawy/daffa-console-ui'
import { ListInput } from '@mnshahawy/daffa-console-ui'
import { Select } from '@mnshahawy/daffa-console-ui'
import { StatusPill } from '@mnshahawy/daffa-console-ui'
import { Switch } from '@mnshahawy/daffa-console-ui'
import {
  DataTable,
  FilterBar,
  SearchInput,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

// Cluster-scoped: this page shows the certificates THIS cluster consumes — its own plus
// the shared ones — and the deliveries that put them into its volumes. The lists come
// back visibility-filtered from the server; the cut by CURRENT cluster happens here,
// because the cluster switcher is a client-side lens, not a capability. The roots that
// sign everything are fleet trust and live under Settings → Authorities.

const session = useSession()
const qc = useQueryClient()
const canEditCerts = computed(() => session.can(Cap.CertsEdit))

const { data: cas } = useQuery({ queryKey: ['cert-cas'], queryFn: daffa.cas })
// An ACME order takes a minute or two and has no event to hang off, so the list polls while
// one is running — and only then.
const { data: allCerts, isLoading: certsLoading } = useQuery({
  queryKey: ['certs'],
  queryFn: daffa.certs,
  refetchInterval: (q) => (q.state.data?.some((c) => c.ordering) ? 3_000 : false),
})
const { data: acmeOptions } = useQuery({
  queryKey: ['acme-options'],
  queryFn: daffa.acmeOptions,
  enabled: canEditCerts,
})
const { data: allDeliveries, isLoading: deliveriesLoading } = useQuery({ queryKey: ['cert-deliveries'], queryFn: daffa.certDeliveries })
const { data: envs } = useQuery({ queryKey: ['environments'], queryFn: daffa.environments })

const clusterName = computed(
  () => envs.value?.find((e) => e.id === session.envId)?.name ?? 'this cluster',
)

const certs = computed(() =>
  (allCerts.value ?? []).filter((c) => !c.env_id || c.env_id === session.envId),
)
const deliveries = computed(() =>
  (allDeliveries.value ?? []).filter((d) => d.env_id === session.envId),
)

// "What expires next?" is the question this page exists to answer, so the list is sorted
// soonest-first by default rather than in creation order, where the one about to lapse could
// sit anywhere. Search and sort live in the URL; the search only appears once the list is long
// enough to need it.
const qs = useQueryState({
  q: query.string(),
  sort: query.oneOf(['expiry', 'name'] as const, 'expiry'),
  dir: query.oneOf(['asc', 'desc'] as const, 'asc'),
})
const SEARCH_FROM = 8

const shownCerts = computed(() => {
  const q = qs.q.value.trim().toLowerCase()
  const rows = q
    ? certs.value.filter(
        (c) =>
          c.name.toLowerCase().includes(q) ||
          c.sans.some((n) => n.toLowerCase().includes(q)) ||
          (c.ca_name ?? c.issuer_name ?? '').toLowerCase().includes(q),
      )
    : certs.value
  const dir = qs.dir.value === 'asc' ? 1 : -1
  return [...rows].sort((a, b) =>
    qs.sort.value === 'name'
      ? dir * a.name.localeCompare(b.name)
      : dir * (a.not_after ?? '').localeCompare(b.not_after ?? ''),
  )
})

const certSort = computed({
  get: () => ({ key: qs.sort.value, dir: qs.dir.value }),
  set: (v) => {
    qs.sort.value = v.key as 'expiry' | 'name'
    qs.dir.value = v.dir
  },
})

const certColumns = defineColumns([
  { key: 'name', label: 'Certificate', width: 'stretch', primary: true, truncate: true, sortable: true },
  { key: 'status', label: 'Status', width: '8rem' },
  { key: 'ca', label: 'Authority', width: '10rem', hideBelow: 'md' },
  { key: 'expiry', label: 'Expiry', align: 'end', width: '8rem', hideBelow: 'md', sortable: true },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const deliveryColumns = defineColumns([
  { key: 'name', label: 'Delivery', width: 'stretch', primary: true, truncate: true },
  { key: 'status', label: 'Status', width: '8rem' },
  { key: 'synced', label: 'Last synced', align: 'end', width: '12rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

function refresh() {
  qc.invalidateQueries({ queryKey: ['cert-cas'] })
  qc.invalidateQueries({ queryKey: ['certs'] })
  qc.invalidateQueries({ queryKey: ['cert-deliveries'] })
}

// ── certificates ────────────────────────────────────────────────────────────────

const addingCert = ref(false)
// Set while editing an existing issued certificate; null while creating one. Only SANs and
// usages are editable — the server re-issues immediately with the same key. Name, CA and
// environment are fixed, so the form disables or hides them.
const editingCert = ref<Certificate | null>(null)
// Where the certificate comes from: one of Daffa's own CAs, a public CA over ACME, or an
// upload. The three share a name and SANs and little else.
const certSource = ref<'ca' | 'acme' | 'upload'>('ca')
const certUpload = computed(() => certSource.value === 'upload')
const certBlank = () => ({
  name: '',
  shared: false,
  ca_id: '',
  sans: [] as string[],
  server: true,
  client: false,
  cert_pem: '',
  chain_pem: '',
  key_pem: '',
  issuer_id: '',
  dns_provider_id: '',
  key_algo: 'ecdsa-p256',
  reuse_key: false,
})
const certForm = ref(certBlank())
const signingCAs = computed(() => (cas.value ?? []).filter((c) => c.can_sign && c.status === 'active'))

// What the server will make of one SAN, shown on its chip. A mirror of certs.ClassifySAN,
// not a second copy of it: the server still decides and still refuses, this only lets the
// operator SEE that `spiffe://…` was read as an identity rather than as a hostname —
// before a handshake somewhere else fails and says nothing about why.
function sanKind(san: string): string {
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(san)) return 'uri'
  if (/^[0-9.]+$/.test(san) || san.includes(':')) return 'ip'
  return 'dns'
}

function startEditCert(c: Certificate) {
  editingCert.value = c
  addingCert.value = true
  certSource.value = c.issuer_id ? 'acme' : 'ca'
  certForm.value = {
    ...certBlank(),
    name: c.name,
    shared: !c.env_id,
    ca_id: c.ca_id ?? '',
    sans: [...c.sans],
    server: c.usages?.includes('server') ?? true,
    client: c.usages?.includes('client') ?? false,
    issuer_id: c.issuer_id ?? '',
    dns_provider_id: c.dns_provider_id ?? '',
    reuse_key: !!c.reuse_key,
  }
}

// Where each name's validation record will land, after CNAMEs — shown before anything is
// ordered, because a delegation that is wrong is otherwise invisible until the CA says so.
const challengeChecks = ref<DnsCheck[]>([])
let checkTimer: ReturnType<typeof setTimeout> | undefined
watch(
  () => [certSource.value, certForm.value.dns_provider_id, certForm.value.sans.join(' ')] as const,
  ([source, provider, names]) => {
    clearTimeout(checkTimer)
    challengeChecks.value = []
    if (source !== 'acme' || !provider || !names || !session.canAnywhere(Cap.DnsprovidersView)) return
    checkTimer = setTimeout(async () => {
      try {
        challengeChecks.value = await daffa.checkDNSProvider(provider, { names: names.split(' ') })
      } catch {
        challengeChecks.value = []
      }
    }, 400)
  },
)

function closeCertForm() {
  addingCert.value = false
  editingCert.value = null
  certForm.value = certBlank()
}

const saveCert = useMutation({
  mutationFn: () => {
    const f = certForm.value
    const usages = [...(f.server ? ['server'] : []), ...(f.client ? ['client'] : [])]
    const acme = certSource.value === 'acme'
    if (editingCert.value)
      return daffa.updateCert(
        editingCert.value.id,
        acme ? { sans: f.sans, dns_provider_id: f.dns_provider_id, reuse_key: f.reuse_key } : { sans: f.sans, usages },
      )
    // Created from a cluster's page, the cert belongs to that cluster unless
    // explicitly shared — the narrow default; other clusters never see it.
    const env_id = f.shared ? '' : session.envId
    return daffa.createCert(
      certUpload.value
        ? { name: f.name, env_id, cert_pem: f.cert_pem, chain_pem: f.chain_pem, key_pem: f.key_pem }
        : acme
          ? {
              name: f.name,
              env_id,
              issuer_id: f.issuer_id,
              dns_provider_id: f.dns_provider_id,
              sans: f.sans,
              key_algo: f.key_algo,
              reuse_key: f.reuse_key,
            }
          : { name: f.name, env_id, ca_id: f.ca_id, sans: f.sans, usages },
    )
  },
  onSuccess: (c) => {
    const edited = !!editingCert.value
    closeCertForm()
    if (c.issuer_id)
      toast.ok(
        c.ordering
          ? 'Ordering from the CA — validation over DNS takes a minute or two.'
          : edited
            ? 'Certificate updated.'
            : 'Certificate requested.',
      )
    else toast.ok(edited ? 'Certificate re-issued.' : 'Certificate created.')
    refresh()
  },
  onError: (e) =>
    toast.err(e, editingCert.value ? 'Could not re-issue the certificate.' : 'Could not create the certificate.'),
})

function renewLabel(at: string): string {
  const d = daysLeft(at)
  return d <= 0 ? 'renewal due' : `renews in ${d}d`
}

const when = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })

function certStatus(c: Certificate): Status {
  if (c.ordering) return { tone: 'accent', label: c.pending ? 'Issuing' : 'Renewing', live: true }
  if (c.pending)
    return c.status === 'error'
      ? { tone: 'danger', label: 'Issuance failing', detail: c.retry_at ? `retry ${when(c.retry_at)}` : undefined }
      : { tone: 'accent', label: 'Queued' }
  if (c.status === 'error')
    return { tone: 'danger', label: 'Renewal failing', detail: c.retry_at ? `retry ${when(c.retry_at)}` : undefined }
  const d = daysLeft(c.not_after)
  if (d < 0) return { tone: 'danger', label: 'Expired' }
  // Only an upload needs a person: issued certificates (internal CA or ACME) renew themselves,
  // and an ACME one renews on the CA's window, not renew_before_days.
  if (d <= c.renew_before_days && !c.ca_id && !c.issuer_id)
    return { tone: 'warn', label: 'Expiring', detail: 'upload a replacement' }
  return { tone: 'success', label: 'Valid' }
}

const renewCert = useMutation({
  mutationFn: (id: string) => daffa.renewCert(id),
  onSuccess: (c) => {
    toast.ok(c.issuer_id ? 'Renewal started — the CA takes a minute or two.' : 'Certificate renewed.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not renew the certificate.'),
})

const removeCert = useMutation({
  mutationFn: (id: string) => daffa.deleteCert(id),
  onSuccess: () => {
    toast.ok('Certificate deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the certificate.'),
})

async function onRemoveCert(c: Certificate) {
  if (c.in_use > 0) {
    toast.warn(`${c.name} is carried by ${c.in_use} deliver${c.in_use === 1 ? 'y' : 'ies'}. Delete them first.`)
    return
  }
  const ok = await confirm({
    title: `Delete the certificate ${c.name}?`,
    body: 'Its private key is destroyed with it. Files already delivered to volumes are left in place — Daffa never deletes key material out from under a running consumer — but they will never be renewed again.',
    confirmLabel: 'Delete',
    intent: 'danger',
  })
  if (ok) removeCert.mutate(c.id)
}

// ── deliveries ──────────────────────────────────────────────────────────────────

const addingDelivery = ref(false)
// Set while editing an existing delivery; null while creating one. The form is the same
// shape either way — a delivery IS the set of files Daffa manages in one volume, so
// "carries these certificates" and "lands at this path" are edits, not a new delivery.
const editingDelivery = ref<CertDelivery | null>(null)
const DEFAULT_MOUNT_PATH = '/etc/traefik/dynamic-certs'
const deliveryBlank = () => ({
  certs: [] as { cert_id: string; is_default: boolean }[],
  volume: 'daffa-certs',
  mount_path: DEFAULT_MOUNT_PATH,
  traefik: true,
  restart_targets: '',
  bundle_cas: [] as string[],
})
const deliveryForm = ref(deliveryBlank())

function carriesCert(id: string) {
  return deliveryForm.value.certs.some((c) => c.cert_id === id)
}

function toggleDeliveryCert(id: string) {
  const sel = deliveryForm.value.certs
  const i = sel.findIndex((c) => c.cert_id === id)
  if (i >= 0) sel.splice(i, 1)
  // First certificate added becomes the default: with one certificate that is what the
  // old single-cert fragment always said, and it is the answer an operator expects.
  else sel.push({ cert_id: id, is_default: !sel.some((c) => c.is_default) })
}

// Exactly one default, or none: Traefik has a single stores.default.defaultCertificate,
// and clicking the current default again clears it (Traefik then keeps its own self-signed
// default for unmatched SNI, which the hint below says out loud).
function setDefaultCert(id: string) {
  const sel = deliveryForm.value.certs
  const wasDefault = sel.find((c) => c.cert_id === id)?.is_default
  sel.forEach((c) => (c.is_default = !wasDefault && c.cert_id === id))
}

function startEditDelivery(d: CertDelivery) {
  editingDelivery.value = d
  addingDelivery.value = true
  deliveryForm.value = {
    certs: (d.certs ?? []).map((c) => ({ cert_id: c.cert_id, is_default: c.is_default })),
    volume: d.volume,
    mount_path: d.mount_path || DEFAULT_MOUNT_PATH,
    traefik: d.traefik,
    restart_targets: d.restart_targets ?? '',
    bundle_cas: [...(d.bundle_cas ?? [])],
  }
}

function closeDeliveryForm() {
  addingDelivery.value = false
  editingDelivery.value = null
  deliveryForm.value = deliveryBlank()
}

// Selectable bundle roots: anything not mid-rotation — a staged successor rides along on
// its own and the server refuses selecting it directly.
const selectableCAs = computed(() => (cas.value ?? []).filter((c) => c.status !== 'next'))

function toggleBundleCA(id: string) {
  const sel = deliveryForm.value.bundle_cas
  const i = sel.indexOf(id)
  if (i >= 0) sel.splice(i, 1)
  else sel.push(id)
}

const caNames = computed(() => new Map((cas.value ?? []).map((c) => [c.id, c.name])))
const certNames = computed(() => new Map((certs.value ?? []).map((c) => [c.id, c.name])))
function bundleLabel(d: CertDelivery): string {
  if (!d.bundle_cas?.length) return 'all roots'
  return d.bundle_cas.map((id) => caNames.value.get(id) ?? id).join(', ')
}

const saveDelivery = useMutation({
  mutationFn: () => {
    const d = editingDelivery.value
    return d
      ? daffa.updateCertDelivery(d.id, { ...deliveryForm.value })
      : daffa.createCertDelivery({ ...deliveryForm.value, env_id: session.envId })
  },
  onSuccess: () => {
    const edited = !!editingDelivery.value
    closeDeliveryForm()
    toast.ok(edited ? 'Delivery updated.' : 'Delivery created.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not save the delivery.'),
})

// What the delivery will write into the volume — the list Traefik's file provider ignores
// (it reads only .toml/.yaml/.yml), which is exactly why a git-sourced volume source can
// share the same directory.
const deliveryFileNames = computed(() => {
  const names = deliveryForm.value.certs
    .map((c) => certNames.value.get(c.cert_id))
    .filter(Boolean)
    .flatMap((n) => [`${n}.crt`, `${n}.key`])
  if (deliveryForm.value.traefik && deliveryForm.value.certs.length) names.unshift('tls.yml')
  return [...names, 'ca-bundle.crt']
})

function deliveryStatus(d: CertDelivery): Status {
  switch (d.status) {
    case 'ok':
      return { tone: 'success', label: 'Synced' }
    case 'error':
      return { tone: 'danger', label: 'Failed' }
    default:
      return { tone: 'accent', label: 'Pending', live: true }
  }
}

const syncDelivery = useMutation({
  mutationFn: (id: string) => daffa.syncCertDelivery(id),
  onSettled: refresh,
  onSuccess: () => toast.ok('Delivery synced.'),
  onError: (e) => toast.err(e, 'Sync failed.'),
})

const removeDelivery = useMutation({
  mutationFn: (id: string) => daffa.deleteCertDelivery(id),
  onSuccess: () => {
    toast.ok('Delivery deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the delivery.'),
})

async function onRemoveDelivery(d: CertDelivery) {
  const ok = await confirm({
    title: `Stop delivering to ${d.volume} on ${d.env_name || d.env_id}?`,
    body: 'The volume and the files already in it are left in place — the consumer may be serving with them right now. They just stop being renewed. Remove the volume yourself once nothing mounts it.',
    confirmLabel: 'Delete delivery',
    intent: 'danger',
  })
  if (ok) removeDelivery.mutate(d.id)
}
</script>

<template>
  <div class="space-y-10">
    <!-- ── certificates ────────────────────────────────────────────────────── -->
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Certificates</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            What {{ clusterName }} serves and presents — its own certificates plus the shared
            ones. Issued ones renew themselves inside their window; uploaded ones are tracked and
            nagged about. The signing roots live under Settings → Authorities.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton v-if="canEditCerts" :intent="addingCert ? 'secondary' : 'primary'" size="sm" @click="addingCert ? closeCertForm() : (addingCert = true)">
            <AppIcon v-if="!addingCert" name="plus" class="size-3.5" />
            {{ addingCert ? 'Cancel' : 'Add certificate' }}
          </BaseButton>
        </div>
      </div>

      <form v-if="addingCert" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="saveCert.mutate()">
        <div v-if="!editingCert" class="mb-3 flex flex-wrap items-center gap-4 gap-y-2 text-sm">
          <label class="flex items-center gap-2">
            <input v-model="certSource" type="radio" value="ca" class="accent-[var(--color-accent-500)]" />
            Issue from an internal CA
          </label>
          <label class="flex items-center gap-2">
            <input v-model="certSource" type="radio" value="acme" class="accent-[var(--color-accent-500)]" />
            Public CA (ACME)
          </label>
          <label class="flex items-center gap-2">
            <input v-model="certSource" type="radio" value="upload" class="accent-[var(--color-accent-500)]" />
            Upload
          </label>
        </div>

        <div class="grid gap-4 sm:grid-cols-3">
          <div>
            <label for="crt-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input id="crt-name" v-model="certForm.name" required :disabled="!!editingCert" placeholder="web-frontend" class="field disabled:opacity-60" data-cursor="text" />
            <p v-if="editingCert" class="subtle mt-1 text-xs">The name is the filenames already delivered — fixed after creation.</p>
            <p v-else class="subtle mt-1 text-xs">Becomes the filenames in the volume: {{ certForm.name || 'name' }}.crt / .key</p>
          </div>
          <template v-if="certSource === 'acme'">
            <div v-if="!editingCert">
              <label for="crt-issuer" class="mb-1.5 block text-sm font-medium">ACME issuer</label>
              <Select id="crt-issuer" v-model="certForm.issuer_id" required>
                <option value="" disabled>Choose an issuer…</option>
                <option v-for="i in acmeOptions?.issuers" :key="i.id" :value="i.id">{{ i.name }}</option>
              </Select>
              <p v-if="!acmeOptions?.issuers.length" class="subtle mt-1 text-xs">Add one under Settings → Authorities first.</p>
            </div>
            <div>
              <label for="crt-dns" class="mb-1.5 block text-sm font-medium">DNS provider</label>
              <Select id="crt-dns" v-model="certForm.dns_provider_id" required>
                <option value="" disabled>Choose a provider…</option>
                <option v-for="p in acmeOptions?.providers" :key="p.id" :value="p.id">{{ p.name }}</option>
              </Select>
              <p class="subtle mt-1 text-xs">Writes the validation records.</p>
            </div>
            <div class="sm:col-span-2">
              <label for="crt-acme-sans" class="mb-1.5 block text-sm font-medium">Host names</label>
              <ListInput id="crt-acme-sans" v-model="certForm.sans" required placeholder="mail.example.com or *.example.com — Enter to add" input-class="font-mono text-xs" />
              <ul v-if="challengeChecks.length" class="mt-1.5 space-y-0.5 text-xs">
                <li v-for="ch in challengeChecks" :key="ch.name" class="flex items-center gap-1.5 font-mono">
                  <AppIcon :name="ch.allowed ? 'check' : 'x'" class="size-3 shrink-0" :style="{ color: ch.allowed ? 'var(--success)' : 'var(--danger)' }" />
                  <span class="truncate" :title="`${ch.name} validates at ${ch.record}`">{{ ch.name }} → {{ ch.record }}</span>
                </li>
              </ul>
              <p class="subtle mt-1 text-xs">
                Validated over DNS: wildcards work, and nothing needs port 80. Where a record lands
                outside the provider's zones, CNAME its <span class="font-mono">_acme-challenge</span>
                name into one of them.
                <template v-if="editingCert">Changing the names orders a new certificate; the current one stays until it arrives.</template>
              </p>
            </div>
            <div v-if="!editingCert">
              <label for="crt-algo" class="mb-1.5 block text-sm font-medium">Key</label>
              <Select id="crt-algo" v-model="certForm.key_algo">
                <option value="ecdsa-p256">ECDSA P-256</option>
                <option value="rsa-2048">RSA 2048</option>
                <option value="rsa-4096">RSA 4096</option>
              </Select>
              <p class="subtle mt-1 text-xs">RSA only for clients that cannot do ECDSA.</p>
            </div>
            <div>
              <span class="mb-1.5 block text-sm font-medium">Renewals</span>
              <Switch v-model="certForm.reuse_key" label="Keep the same key" />
              <p class="subtle mt-1 text-xs">
                Off: a fresh key every renewal. On for consumers that pin the key itself — a DANE
                TLSA <span class="font-mono">3 1 1</span> record, for one.
              </p>
            </div>
          </template>
          <template v-else-if="!certUpload">
            <div v-if="!editingCert">
              <label for="crt-ca" class="mb-1.5 block text-sm font-medium">Authority</label>
              <Select id="crt-ca" v-model="certForm.ca_id" required>
                <option value="" disabled>Choose a CA…</option>
                <option v-for="ca in signingCAs" :key="ca.id" :value="ca.id">{{ ca.name }}</option>
              </Select>
            </div>
            <!-- Two columns: the chips wrap, and a workload URI is long enough that a
                 third of a row would put every one of them on its own line. -->
            <div class="sm:col-span-2">
              <label for="crt-sans" class="mb-1.5 block text-sm font-medium">SANs</label>
              <ListInput id="crt-sans" v-model="certForm.sans" required :describe="sanKind" placeholder="app.example.com — Enter to add" input-class="font-mono text-xs" />
              <p class="subtle mt-1 text-xs">
                A host name, an IP, or a URI like <span class="font-mono">spiffe://…</span> — the
                identity an mTLS peer authorizes on. The first name or address becomes the common
                name.
                <template v-if="editingCert">Saving re-issues immediately with the same key.</template>
                <template v-else>Editable later — editing re-issues.</template>
              </p>
            </div>
            <div>
              <span class="mb-1.5 block text-sm font-medium">Used as</span>
              <div class="flex items-center gap-4 text-sm">
                <label class="flex items-center gap-2">
                  <input v-model="certForm.server" type="checkbox" class="accent-[var(--color-accent-500)]" />
                  Server
                </label>
                <label class="flex items-center gap-2">
                  <input v-model="certForm.client" type="checkbox" class="accent-[var(--color-accent-500)]" />
                  Client
                </label>
              </div>
              <p class="subtle mt-1 text-xs">
                mTLS peers need both: the client half is what lets a service PRESENT this cert to
                another. Editable later — editing re-issues with the same key.
              </p>
            </div>
          </template>
        </div>

        <div v-if="certUpload" class="mt-4 grid gap-4 sm:grid-cols-3">
          <div>
            <label for="crt-pem" class="mb-1.5 block text-sm font-medium">Certificate (PEM)</label>
            <textarea id="crt-pem" v-model="certForm.cert_pem" required rows="5" class="field font-mono text-xs" />
          </div>
          <div>
            <label for="crt-chain" class="mb-1.5 block text-sm font-medium">Chain (optional)</label>
            <textarea id="crt-chain" v-model="certForm.chain_pem" rows="5" class="field font-mono text-xs" />
          </div>
          <div>
            <label for="crt-key" class="mb-1.5 block text-sm font-medium">Private key (PEM)</label>
            <textarea id="crt-key" v-model="certForm.key_pem" required rows="5" class="field font-mono text-xs" />
          </div>
        </div>

        <label class="mt-3 flex items-center gap-2 text-sm" :class="{ 'opacity-60': !!editingCert }">
          <input v-model="certForm.shared" type="checkbox" :disabled="!!editingCert" class="accent-[var(--color-accent-500)]" />
          Share with every cluster
        </label>
        <p class="subtle mt-1 text-xs">
          Unshared, it belongs to {{ clusterName }} and other clusters never see it — and each
          cluster can have its own certificate under this name. Fixed after creation.
        </p>

        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="saveCert.isPending.value">
          {{
            editingCert
              ? certSource === 'acme'
                ? 'Save certificate'
                : 'Re-issue certificate'
              : certUpload
                ? 'Upload certificate'
                : certSource === 'acme'
                  ? 'Order certificate'
                  : 'Issue certificate'
          }}
        </BaseButton>
      </form>

      <!-- Both lists used to say "No certificates … yet" while still loading. -->
      <DataTable v-if="certsLoading" :columns="certColumns" :rows="[]" :row-key="() => ''" loading />

      <template v-else-if="certs.length">
        <FilterBar v-if="certs.length >= SEARCH_FROM || qs.q.value" :active="!!qs.q.value" @clear="qs.$reset('q')">
          <template #search>
            <SearchInput v-model="qs.q.value" placeholder="Name, hostname, or authority…" />
          </template>
        </FilterBar>

        <DataTable
          v-model:sort="certSort"
          :columns="certColumns"
          :rows="shownCerts"
          :row-key="(c) => c.id"
        >
          <template #cell-name="{ row: c }">
            <div class="flex items-center gap-2">
              <span class="truncate">{{ c.name }}</span>
              <span v-if="!c.env_id" class="shrink-0 rounded-md px-1.5 py-0.5 text-xs font-normal" :style="{ background: 'var(--surface-sunken)', color: 'var(--text-muted)' }" title="Shared: every cluster sees and can deliver it">shared</span>
              <span v-if="c.usages?.includes('client')" class="shrink-0 rounded-md px-1.5 py-0.5 text-xs font-normal" :style="{ background: 'var(--surface-sunken)', color: 'var(--text-muted)' }" :title="c.usages.includes('server') ? 'Carries both serverAuth and clientAuth — an mTLS identity' : 'clientAuth only'">{{ c.usages.includes('server') ? 'mTLS' : 'client' }}</span>
            </div>
            <div class="subtle mt-0.5 truncate font-mono text-xs font-normal" :title="c.sans.join(' ')">{{ c.sans.join(' ') }}</div>
            <!-- The expiry column is hidden on a phone, but a cert's expiry is the thing this
                 page exists to answer for — so it rides along under the name. -->
            <div v-if="!c.pending" class="subtle mt-0.5 font-mono text-xs font-normal md:hidden" :title="c.not_after">expires {{ expiry(c.not_after) }}</div>
            <div v-if="c.last_error" class="mt-0.5 truncate text-xs font-normal" :style="{ color: 'var(--danger)' }" :title="c.last_error">{{ c.last_error }}</div>
          </template>
          <template #cell-status="{ row: c }"><StatusPill :status="certStatus(c)" /></template>
          <template #cell-ca="{ row: c }">
            <span class="subtle">{{ c.ca_name || c.issuer_name || 'uploaded' }}</span>
            <div v-if="c.issuer_id && c.renew_at && !c.pending" class="subtle mt-0.5 text-xs" :title="c.renew_at">{{ renewLabel(c.renew_at) }}</div>
          </template>
          <template #cell-expiry="{ row: c }">
            <span v-if="c.pending" class="subtle">—</span>
            <span v-else class="subtle" :title="c.not_after">{{ expiry(c.not_after) }}</span>
          </template>
          <template #cell-actions="{ row: c }">
            <div v-if="canEditCerts" class="flex items-center justify-end gap-1">
              <BaseButton v-if="c.ca_id || c.issuer_id" intent="secondary" size="xs" @click="startEditCert(c)">Edit</BaseButton>
              <BaseButton v-if="c.ca_id || c.issuer_id" intent="secondary" size="xs" :disabled="renewCert.isPending.value || c.ordering" @click="renewCert.mutate(c.id)">
                <AppIcon name="restart" class="size-3" />
                {{ c.pending ? 'Retry' : 'Renew' }}
              </BaseButton>
              <BaseButton intent="danger" size="xs" :disabled="removeCert.isPending.value" :aria-label="`Delete ${c.name}`" title="Delete" @click="onRemoveCert(c)">
                <AppIcon name="trash" class="size-3.5" />
              </BaseButton>
            </div>
          </template>
          <template #empty>
            <p class="muted px-4 py-6 text-center text-sm">No certificates match “{{ qs.q.value }}”.</p>
          </template>
        </DataTable>
      </template>
      <p v-else-if="!addingCert" class="muted text-sm">
        No certificates for {{ clusterName }} yet — its own and shared ones will show here.
      </p>
    </section>

    <!-- ── deliveries ──────────────────────────────────────────────────────── -->
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Deliveries</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            A delivery keeps certificates and the trust bundle current inside a named volume on
            {{ clusterName }}. Mount it read-only; with Traefik's file provider watching that
            directory, renewals become hot reloads instead of restarts. The PEMs are invisible
            to Traefik — it reads only <code class="font-mono text-xs">.yml</code>,
            <code class="font-mono text-xs">.yaml</code> and
            <code class="font-mono text-xs">.toml</code> — so a git-sourced volume can share the
            same directory for middlewares and routers.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton v-if="canEditCerts" :intent="addingDelivery ? 'secondary' : 'primary'" size="sm" @click="addingDelivery ? closeDeliveryForm() : (addingDelivery = true)">
            <AppIcon v-if="!addingDelivery" name="plus" class="size-3.5" />
            {{ addingDelivery ? 'Cancel' : 'Add delivery' }}
          </BaseButton>
        </div>
      </div>

      <form v-if="addingDelivery" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="saveDelivery.mutate()">
        <div>
          <span class="mb-1.5 block text-sm font-medium">Certificates</span>
          <div v-if="certs.length" class="flex flex-col gap-1.5">
            <div v-for="c in certs" :key="c.id" class="flex items-center gap-3 text-sm">
              <label class="flex items-center gap-2">
                <input :checked="carriesCert(c.id)" type="checkbox" class="accent-[var(--color-accent-500)]" @change="toggleDeliveryCert(c.id)" />
                {{ c.name }}
              </label>
              <button
                v-if="carriesCert(c.id) && deliveryForm.traefik"
                type="button"
                class="rounded-md px-1.5 py-0.5 text-xs"
                :style="{
                  background: deliveryForm.certs.find((x) => x.cert_id === c.id)?.is_default ? 'var(--accent-soft)' : 'var(--surface-sunken)',
                  color: deliveryForm.certs.find((x) => x.cert_id === c.id)?.is_default ? 'var(--accent-text)' : 'var(--text-muted)',
                }"
                title="Traefik's stores.default.defaultCertificate — served when no certificate matches the requested name"
                @click="setDefaultCert(c.id)"
              >
                default
              </button>
            </div>
          </div>
          <p v-else class="subtle text-xs">No certificates on {{ clusterName }} yet.</p>
          <p class="subtle mt-1 text-xs">
            None selected = trust bundle only: the volume carries
            <code class="font-mono">ca-bundle.crt</code> and nothing else. With no default marked,
            Traefik keeps its own self-signed certificate for unmatched names.
          </p>
        </div>
        <div class="mt-4 grid gap-4 sm:grid-cols-3">
          <div>
            <label for="dlv-volume" class="mb-1.5 block text-sm font-medium">Volume</label>
            <input id="dlv-volume" v-model="deliveryForm.volume" required :disabled="!!editingDelivery" class="field font-mono text-xs disabled:opacity-60" data-cursor="text" />
            <p v-if="editingDelivery" class="subtle mt-1 text-xs">Moving to another volume means a new delivery.</p>
          </div>
          <div>
            <label for="dlv-mount" class="mb-1.5 block text-sm font-medium">Mount path</label>
            <input id="dlv-mount" v-model="deliveryForm.mount_path" required class="field font-mono text-xs" data-cursor="text" />
            <p class="subtle mt-1 text-xs">Where the consumer mounts this volume — Traefik resolves the paths inside tls.yml itself.</p>
          </div>
          <div>
            <label for="dlv-restart" class="mb-1.5 block text-sm font-medium">Restart after sync</label>
            <input id="dlv-restart" v-model="deliveryForm.restart_targets" placeholder="container names (optional)" class="field font-mono text-xs" data-cursor="text" />
            <p class="subtle mt-1 text-xs">Only for consumers that cannot hot-reload. Traefik's file provider does not need it.</p>
          </div>
        </div>
        <div v-if="selectableCAs.length > 1" class="mt-4">
          <span class="mb-1.5 block text-sm font-medium">Trust bundle roots</span>
          <div class="flex flex-wrap items-center gap-4 text-sm">
            <label v-for="ca in selectableCAs" :key="ca.id" class="flex items-center gap-2">
              <input :checked="deliveryForm.bundle_cas.includes(ca.id)" type="checkbox" class="accent-[var(--color-accent-500)]" @change="toggleBundleCA(ca.id)" />
              {{ ca.name }}
            </label>
          </div>
          <p class="subtle mt-1 text-xs">
            What this volume's ca-bundle.crt carries — the roots the consumer will trust as mTLS
            peers. None selected = every root. Rotations follow along: a staged successor joins its
            root's bundles automatically.
          </p>
        </div>
        <label class="mt-3 flex items-center gap-2 text-sm">
          <input v-model="deliveryForm.traefik" type="checkbox" class="accent-[var(--color-accent-500)]" />
          Render a Traefik file-provider fragment (tls.yml) into the volume
        </label>
        <p class="subtle mt-1 text-xs">
          One delivery per volume may do this — two would rewrite each other's tls.yml forever.
        </p>
        <p class="subtle mt-3 text-xs">
          Writes: <code class="font-mono">{{ deliveryFileNames.join(', ') }}</code>
        </p>
        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="saveDelivery.isPending.value">
          {{ editingDelivery ? 'Save delivery' : 'Create delivery' }}
        </BaseButton>
      </form>

      <DataTable v-if="deliveriesLoading" :columns="deliveryColumns" :rows="[]" :row-key="() => ''" loading />

      <DataTable v-else-if="deliveries.length" :columns="deliveryColumns" :rows="deliveries" :row-key="(d) => d.id">
        <template #cell-name="{ row: d }">
          <template v-if="d.certs?.length">
            <span v-for="(c, i) in d.certs" :key="c.cert_id">
              {{ i ? ', ' : '' }}{{ c.cert_name || c.cert_id
              }}<span v-if="c.is_default && d.traefik" class="subtle text-xs font-normal"> (default)</span>
            </span>
          </template>
          <template v-else>trust bundle</template>
          <span class="subtle font-normal"> → {{ d.volume }}</span>
          <div class="subtle mt-0.5 truncate text-xs font-normal" :title="bundleLabel(d)">
            bundle: {{ bundleLabel(d) }} · mounted at {{ d.mount_path }}
          </div>
          <div v-if="d.last_error" class="mt-0.5 truncate text-xs font-normal" :style="{ color: 'var(--danger)' }" :title="d.last_error">{{ d.last_error }}</div>
        </template>
        <template #cell-status="{ row: d }"><StatusPill :status="deliveryStatus(d)" /></template>
        <template #cell-synced="{ row: d }">
          <time v-if="d.synced_at" class="subtle" :title="d.synced_at">{{ new Date(d.synced_at).toLocaleString() }}</time>
          <span v-else class="subtle">never</span>
        </template>
        <template #cell-actions="{ row: d }">
          <div v-if="canEditCerts" class="flex items-center justify-end gap-1">
            <BaseButton intent="secondary" size="xs" @click="startEditDelivery(d)">Edit</BaseButton>
            <BaseButton intent="secondary" size="xs" :disabled="syncDelivery.isPending.value" @click="syncDelivery.mutate(d.id)">
              <AppIcon name="restart" class="size-3" />
              Sync now
            </BaseButton>
            <BaseButton intent="danger" size="xs" :disabled="removeDelivery.isPending.value" aria-label="Delete this delivery" title="Delete" @click="onRemoveDelivery(d)">
              <AppIcon name="trash" class="size-3.5" />
            </BaseButton>
          </div>
        </template>
      </DataTable>
      <p v-else-if="!addingDelivery" class="muted text-sm">No deliveries on {{ clusterName }} yet.</p>
    </section>
  </div>
</template>
