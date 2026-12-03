<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type CertAuthority, type EncryptionKey } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import { confirm } from '@mnshahawy/daffa-console-ui'
import { toast } from '@mnshahawy/daffa-console-ui'
import { daysLeft, expiry } from '@/lib/certdates'
import type { Status } from '@/lib/status'
import { AppIcon } from '@mnshahawy/daffa-console-ui'
import { BaseButton } from '@mnshahawy/daffa-console-ui'
import { EmptyState } from '@mnshahawy/daffa-console-ui'
import { StatusPill } from '@mnshahawy/daffa-console-ui'
import { DataTable, Switch, defineColumns } from '@mnshahawy/daffa-console-ui'
import FleetDeliveries from '@/components/FleetDeliveries.vue'
import AcmeIssuers from '@/components/AcmeIssuers.vue'
import DnsProviders from '@/components/DnsProviders.vue'

// The GLOBAL half of the certificate machinery: CA roots (rotation touches every
// cluster), ACME accounts and the DNS credentials they validate with, backup encryption
// keys (no env dimension at all), and fleet deliveries (cross-cluster by definition). The
// certificates themselves live on the cluster-scoped Certificates page.

const session = useSession()
const qc = useQueryClient()
const canEditCerts = computed(() => session.can(Cap.CertsEdit))
const canEditKeys = computed(() => session.can(Cap.KeysEdit))

const { data: cas, isLoading: casLoading } = useQuery({ queryKey: ['cert-cas'], queryFn: daffa.cas })
const { data: keys, isLoading: keysLoading } = useQuery({
  queryKey: ['keys'],
  queryFn: daffa.encryptionKeys,
  enabled: computed(() => session.canAnywhere(Cap.KeysView)),
})

function refresh() {
  qc.invalidateQueries({ queryKey: ['cert-cas'] })
  qc.invalidateQueries({ queryKey: ['keys'] })
}

// Outbound trust is a setting that takes effect the moment it changes, so it is a Switch in
// its own column — it used to be a button reading "Outbound: on", which is a label pretending
// to be a verb: does clicking it turn it on, or does it say it is on? As a column it is also
// visible to someone who can only read the page, and it is not hidden with the hover-only row
// actions, because it is state, not an action.
const caColumns = defineColumns([
  { key: 'name', label: 'Authority', width: 'stretch', primary: true, truncate: true },
  { key: 'status', label: 'Status', width: '8rem' },
  { key: 'outbound', label: 'Outbound trust', width: '8rem', hideBelow: 'lg' },
  { key: 'expiry', label: 'Expiry', align: 'end', width: '8rem', hideBelow: 'md' },
  { key: 'in_use', label: 'In use', align: 'end', width: '5rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const keyColumns = defineColumns([
  { key: 'name', label: 'Key', width: 'stretch', primary: true, truncate: true },
  { key: 'source', label: 'Source', width: '7rem', hideBelow: 'md' },
  { key: 'in_use', label: 'In use', align: 'end', width: '6rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

/** The bundle is a download, not JSON — a plain navigation with the session cookie. */
function openBundle() {
  window.open('/api/certs/bundle', '_blank')
}

// ── authorities ─────────────────────────────────────────────────────────────────

const addingCA = ref(false)
const caUpload = ref(false)
const caBlank = () => ({ name: '', common_name: '', org: '', cert_pem: '', key_pem: '', outbound_trust: true })
const caForm = ref(caBlank())

const createCA = useMutation({
  mutationFn: () => {
    const f = caForm.value
    return daffa.createCA(
      caUpload.value
        ? { name: f.name, cert_pem: f.cert_pem, key_pem: f.key_pem, outbound_trust: f.outbound_trust }
        : { name: f.name, common_name: f.common_name, org: f.org, outbound_trust: f.outbound_trust },
    )
  },
  onSuccess: () => {
    caForm.value = caBlank()
    addingCA.value = false
    toast.ok('CA created.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not create the CA.'),
})

function caStatus(ca: CertAuthority): Status {
  switch (ca.status) {
    case 'active':
      return daysLeft(ca.not_after) < ca.warn_days
        ? { tone: 'warn', label: 'Active', detail: 'rotation due' }
        : { tone: 'success', label: 'Active' }
    case 'next':
      return { tone: 'accent', label: 'Staged', detail: 'distribute, then activate' }
    default:
      return { tone: 'neutral', label: 'Retired' }
  }
}

const rotateCA = useMutation({
  mutationFn: (id: string) => daffa.rotateCA(id, { overlap_days: 30 }),
  onSuccess: () => {
    toast.ok('Rotation staged.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not stage the rotation.'),
})

async function onRotate(ca: CertAuthority) {
  const ok = await confirm({
    title: `Rotate the CA ${ca.name}?`,
    body: 'This stages a NEW root alongside the current one — nothing is re-signed and nothing breaks. The trust bundle carries both roots for 30 days while you install the new one everywhere that trusts the old (operator machines, WARP profiles). When distribution is done, come back and activate it.',
    confirmLabel: 'Stage successor',
    intent: 'caution',
  })
  if (ok) rotateCA.mutate(ca.id)
}

const activateCA = useMutation({
  mutationFn: (id: string) => daffa.activateCA(id),
  onSuccess: () => {
    toast.ok('CA activated.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not activate the CA.'),
})

async function onActivate(ca: CertAuthority) {
  const ok = await confirm({
    title: `Activate ${ca.name}?`,
    body: 'Every certificate under the old root is re-signed by this one, and delivered volumes update within the hour. Anything that has NOT installed the new root will stop trusting them the moment its consumer reloads. Only confirm if the new root is distributed everywhere.',
    confirmLabel: 'Activate',
    intent: 'danger',
    typeToConfirm: ca.name,
  })
  if (ok) activateCA.mutate(ca.id)
}

const toggleOutbound = useMutation({
  mutationFn: (ca: CertAuthority) => daffa.updateCA(ca.id, { outbound_trust: !ca.outbound_trust }),
  onSuccess: (ca) => {
    toast.ok(
      ca.outbound_trust
        ? `Daffa's own registry and git calls now trust ${ca.name}.`
        : `${ca.name} is bundle-only now — Daffa's own outbound calls no longer trust it.`,
    )
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not update the CA.'),
})

const removeCA = useMutation({
  mutationFn: (id: string) => daffa.deleteCA(id),
  onSuccess: () => {
    toast.ok('CA deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the CA.'),
})

async function onRemoveCA(ca: CertAuthority) {
  if (ca.in_use > 0) {
    toast.warn(`${ca.name} is in use by ${ca.in_use} certificate${ca.in_use === 1 ? '' : 's'} or deliveries. Delete or re-point them first.`)
    return
  }
  const ok = await confirm({
    title: `Delete the CA ${ca.name}?`,
    body: 'Its private key is destroyed with it. Anything that still trusts this root keeps trusting it until the certificate expires, but nothing new can ever be signed by it again.',
    confirmLabel: 'Delete',
    intent: 'danger',
    typeToConfirm: ca.name,
  })
  if (ok) removeCA.mutate(ca.id)
}

// ── encryption keys ─────────────────────────────────────────────────────────────

const addingKey = ref(false)
const keyImport = ref(false)
const keyForm = ref({ name: '', recipient: '' })

/** The one-time generate result. Held only until the operator confirms the download. */
const generated = ref<{ name: string; recipient: string; identity_file: string } | null>(null)
const downloaded = ref(false)

const createKey = useMutation({
  mutationFn: () =>
    daffa.createKey(
      keyImport.value
        ? { name: keyForm.value.name, recipient: keyForm.value.recipient }
        : { name: keyForm.value.name },
    ),
  onSuccess: (res) => {
    if (res.identity_file) {
      // Generated: the private key exists HERE and nowhere else. Do not close
      // anything until the person has it.
      generated.value = { name: res.name, recipient: res.recipient, identity_file: res.identity_file }
      downloaded.value = false
    }
    keyForm.value = { name: '', recipient: '' }
    addingKey.value = false
    toast.ok('Key created.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not create the key.'),
})

function downloadIdentity() {
  if (!generated.value) return
  const blob = new Blob([generated.value.identity_file], { type: 'text/plain' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `daffa-${generated.value.name}.key`
  a.click()
  URL.revokeObjectURL(url)
  downloaded.value = true
}

const removeKey = useMutation({
  mutationFn: (id: string) => daffa.deleteKey(id),
  onSuccess: () => {
    toast.ok('Key deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the key.'),
})

async function onRemoveKey(k: EncryptionKey) {
  if (k.in_use > 0) {
    toast.warn(`${k.name} is used by ${k.in_use} backup job${k.in_use === 1 ? '' : 's'}. Point them at another key first.`)
    return
  }
  const ok = await confirm({
    title: `Delete the key ${k.name}?`,
    body: 'Only the public half is deleted — Daffa never had the private one. Snapshots already encrypted to it stay readable by whoever holds the private key.',
    confirmLabel: 'Delete',
    intent: 'danger',
  })
  if (ok) removeKey.mutate(k.id)
}
</script>

<template>
  <div class="space-y-10">
    <!-- ── authorities ─────────────────────────────────────────────────────── -->
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Certificate authorities</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            The internal roots your fleet trusts. Daffa signs, renews and rotates with them —
            rotation staged first with an overlap window, so both roots are trusted while the new
            one is distributed. The certificates they sign live on each cluster's Certificates
            page.
          </p>
        </div>
        <div class="ml-auto flex items-center gap-2">
          <BaseButton intent="secondary" size="sm" @click="openBundle">
            <AppIcon name="shield" class="size-3.5" />
            Trust bundle
          </BaseButton>
          <BaseButton
            v-if="canEditCerts"
            :intent="addingCA ? 'secondary' : 'primary'"
            size="sm"
            @click="addingCA = !addingCA"
          >
            <AppIcon v-if="!addingCA" name="plus" class="size-3.5" />
            {{ addingCA ? 'Cancel' : 'Add CA' }}
          </BaseButton>
        </div>
      </div>

      <form
        v-if="addingCA"
        class="surface mb-5 rounded-[var(--radius-card)] p-5"
        @submit.prevent="createCA.mutate()"
      >
        <div class="mb-3 flex flex-wrap items-center gap-4 gap-y-2 text-sm">
          <label class="flex items-center gap-2">
            <input v-model="caUpload" type="radio" :value="false" class="accent-[var(--color-accent-500)]" />
            Create a new root
          </label>
          <label class="flex items-center gap-2">
            <input v-model="caUpload" type="radio" :value="true" class="accent-[var(--color-accent-500)]" />
            Upload an existing one
          </label>
        </div>

        <div class="grid gap-4 sm:grid-cols-3">
          <div>
            <label for="ca-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input id="ca-name" v-model="caForm.name" required placeholder="internal-ca" class="field" data-cursor="text" />
          </div>
          <template v-if="!caUpload">
            <div>
              <label for="ca-cn" class="mb-1.5 block text-sm font-medium">Common name</label>
              <input id="ca-cn" v-model="caForm.common_name" required placeholder="Example Internal CA" class="field" data-cursor="text" />
            </div>
            <div>
              <label for="ca-org" class="mb-1.5 block text-sm font-medium">Organization</label>
              <input id="ca-org" v-model="caForm.org" placeholder="optional" class="field" data-cursor="text" />
            </div>
          </template>
        </div>

        <div v-if="caUpload" class="mt-4 grid gap-4 sm:grid-cols-2">
          <div>
            <label for="ca-pem" class="mb-1.5 block text-sm font-medium">CA certificate (PEM)</label>
            <textarea id="ca-pem" v-model="caForm.cert_pem" required rows="5" class="field font-mono text-xs" placeholder="-----BEGIN CERTIFICATE-----" />
          </div>
          <div>
            <label for="ca-key" class="mb-1.5 block text-sm font-medium">CA private key (PEM)</label>
            <textarea id="ca-key" v-model="caForm.key_pem" rows="5" class="field font-mono text-xs" placeholder="-----BEGIN PRIVATE KEY----- (leave empty for a trust-only anchor)" />
            <p class="subtle mt-1 text-xs">
              With the key, Daffa can issue and auto-renew. Without it, the CA is bundled and
              delivered but never signs.
            </p>
          </div>
        </div>

        <label class="mt-3 flex items-center gap-2 text-sm">
          <input v-model="caForm.outbound_trust" type="checkbox" class="accent-[var(--color-accent-500)]" />
          Trust for Daffa's own outbound calls (registry, git)
        </label>
        <p class="subtle mt-1 text-xs">
          Untick for a root that exists only to be bundled into deliveries — someone else's trust
          anchor should not widen what this console itself accepts.
        </p>

        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="createCA.isPending.value">
          {{ caUpload ? 'Import CA' : 'Create CA' }}
        </BaseButton>
      </form>

      <!-- Both empty states used to render while their lists were still loading, so the page
           opened on "No certificate authorities yet" before showing the ones that exist. -->
      <DataTable v-if="casLoading" :columns="caColumns" :rows="[]" :row-key="() => ''" loading />

      <EmptyState
        v-else-if="!cas?.length && !addingCA"
        icon="shield"
        title="No certificate authorities yet"
        body="Create an internal root here (or import the one from /etc/internal-ca), and Daffa takes over what the renewal cron and the rotation checklist used to do: issuing, renewing, rotating with overlap, and telling you when to act."
      >
        <template #action>
          <BaseButton v-if="canEditCerts" intent="primary" size="md" @click="addingCA = true">
            <AppIcon name="plus" class="size-4" />
            Add CA
          </BaseButton>
        </template>
      </EmptyState>

      <DataTable v-else-if="cas?.length" :columns="caColumns" :rows="cas" :row-key="(ca) => ca.id">
        <template #cell-name="{ row: ca }">
          <div class="flex items-center gap-2">
            <span class="truncate">{{ ca.name }}</span>
            <span v-if="!ca.can_sign" class="shrink-0 rounded-md px-1.5 py-0.5 text-xs font-normal" :style="{ background: 'var(--surface-sunken)', color: 'var(--text-muted)' }" title="Uploaded without its key: bundled and delivered, never signs">trust-only</span>
            <!-- The Outbound column says this from lg up; below it, the badge does. -->
            <span v-if="!ca.outbound_trust" class="shrink-0 rounded-md px-1.5 py-0.5 text-xs font-normal lg:hidden" :style="{ background: 'var(--surface-sunken)', color: 'var(--text-muted)' }" title="Bundled into deliveries, but Daffa's own registry/git calls do not trust it">bundle-only</span>
          </div>
          <div class="subtle mt-0.5 truncate font-mono text-xs font-normal" :title="ca.subject">{{ ca.subject }}</div>
        </template>
        <template #cell-status="{ row: ca }"><StatusPill :status="caStatus(ca)" /></template>
        <template #cell-outbound="{ row: ca }">
          <Switch
            :model-value="ca.outbound_trust"
            :disabled="!canEditCerts || toggleOutbound.isPending.value"
            :aria-label="`Trust ${ca.name} for Daffa's own registry and git calls`"
            :label="ca.outbound_trust ? 'On' : 'Off'"
            @update:model-value="toggleOutbound.mutate(ca)"
          />
        </template>
        <template #cell-expiry="{ row: ca }"><span class="subtle" :title="ca.not_after">{{ expiry(ca.not_after) }}</span></template>
        <template #cell-in_use="{ row: ca }"><span class="subtle">{{ ca.in_use }}</span></template>
        <template #cell-actions="{ row: ca }">
          <div v-if="canEditCerts" class="flex items-center justify-end gap-1">
            <BaseButton v-if="ca.status === 'active' && ca.can_sign" intent="secondary" size="xs" :disabled="rotateCA.isPending.value" @click="onRotate(ca)">
              <AppIcon name="restart" class="size-3" />
              Rotate
            </BaseButton>
            <BaseButton v-if="ca.status === 'next'" intent="caution" size="xs" :disabled="activateCA.isPending.value" @click="onActivate(ca)">
              Activate
            </BaseButton>
            <!-- Was an unlabelled trash icon: a screen reader heard only "button". -->
            <BaseButton intent="danger" size="xs" :disabled="removeCA.isPending.value" :aria-label="`Delete ${ca.name}`" title="Delete" @click="onRemoveCA(ca)">
              <AppIcon name="trash" class="size-3.5" />
            </BaseButton>
          </div>
        </template>
      </DataTable>
    </section>

    <!-- ── public CAs over ACME, and the DNS they validate through ─────────── -->
    <AcmeIssuers />
    <DnsProviders v-if="session.canAnywhere(Cap.DnsprovidersView)" />

    <!-- ── encryption keys ─────────────────────────────────────────────────── -->
    <section v-if="session.canAnywhere(Cap.KeysView)">
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Backup encryption keys</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            age keypairs backups encrypt to. Daffa keeps only the public half — the private key is
            downloaded once at generation and never stored, so this box can write backups it
            cannot read. Keep two: a personal key and a break-glass key held somewhere independent.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton v-if="canEditKeys" :intent="addingKey ? 'secondary' : 'primary'" size="sm" @click="addingKey = !addingKey">
            <AppIcon v-if="!addingKey" name="key" class="size-3.5" />
            {{ addingKey ? 'Cancel' : 'Add key' }}
          </BaseButton>
        </div>
      </div>

      <!-- The one-time download. Modal-ish on purpose: this value exists nowhere else. -->
      <div v-if="generated" class="mb-5 rounded-[var(--radius-card)] p-5" :style="{ background: 'var(--warn-soft)', border: '1px solid color-mix(in oklch, var(--warn) 40%, transparent)' }">
        <p class="mb-1 text-sm font-semibold">Download the private key for “{{ generated.name }}” — now.</p>
        <p class="mb-3 text-sm leading-relaxed">
          This is the only time it will ever exist outside your machine. Daffa stored the public
          half only; close this without downloading and the key is gone — backups encrypted to it
          would be unreadable by anyone, forever. Put the file in a password manager and an
          offline copy, never on this box.
        </p>
        <div class="flex flex-wrap items-center gap-3">
          <BaseButton intent="primary" size="md" @click="downloadIdentity">
            Download daffa-{{ generated.name }}.key
          </BaseButton>
          <BaseButton intent="secondary" size="md" :disabled="!downloaded" :title="downloaded ? '' : 'Download it first'" @click="generated = null">
            I have stored it safely
          </BaseButton>
        </div>
      </div>

      <form v-if="addingKey" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="createKey.mutate()">
        <div class="mb-3 flex flex-wrap items-center gap-4 gap-y-2 text-sm">
          <label class="flex items-center gap-2">
            <input v-model="keyImport" type="radio" :value="false" class="accent-[var(--color-accent-500)]" />
            Generate a keypair
          </label>
          <label class="flex items-center gap-2">
            <input v-model="keyImport" type="radio" :value="true" class="accent-[var(--color-accent-500)]" />
            Import a public key
          </label>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <div>
            <label for="key-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input id="key-name" v-model="keyForm.name" required placeholder="mohamed-personal" class="field" data-cursor="text" />
          </div>
          <div v-if="keyImport">
            <label for="key-recipient" class="mb-1.5 block text-sm font-medium">age public key</label>
            <input id="key-recipient" v-model="keyForm.recipient" required placeholder="age1…" class="field font-mono text-xs" data-cursor="text" />
            <p class="subtle mt-1 text-xs">
              From <code class="font-mono">age-keygen -y key.txt</code>. Never paste the private
              key — the server refuses it.
            </p>
          </div>
        </div>
        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="createKey.isPending.value">
          {{ keyImport ? 'Import key' : 'Generate key' }}
        </BaseButton>
        <p v-if="!keyImport" class="subtle mt-2 text-xs">
          Generated in memory, handed to you once, never stored. The next screen is the download —
          do not skip it.
        </p>
      </form>

      <DataTable v-if="keysLoading" :columns="keyColumns" :rows="[]" :row-key="() => ''" loading />

      <DataTable v-else-if="keys?.length" :columns="keyColumns" :rows="keys" :row-key="(k) => k.id">
        <template #cell-name="{ row: k }">
          {{ k.name }}
          <div class="subtle mt-0.5 truncate font-mono text-xs font-normal" :title="k.recipient">{{ k.recipient }}</div>
        </template>
        <template #cell-source="{ row: k }"><span class="subtle">{{ k.source }}</span></template>
        <template #cell-in_use="{ row: k }">
          <span class="subtle">{{ k.in_use }} job{{ k.in_use === 1 ? '' : 's' }}</span>
        </template>
        <template #cell-actions="{ row: k }">
          <BaseButton v-if="canEditKeys" intent="danger" size="xs" :disabled="removeKey.isPending.value" :aria-label="`Delete ${k.name}`" title="Delete" @click="onRemoveKey(k)">
            <AppIcon name="trash" class="size-3.5" />
          </BaseButton>
        </template>
      </DataTable>
      <p v-else-if="!addingKey" class="muted text-sm">No encryption keys yet.</p>
    </section>

    <!-- ── fleet deliveries ────────────────────────────────────────────────── -->
    <FleetDeliveries v-if="session.canAnywhere(Cap.FleetView)" />
  </div>
</template>
