<script setup lang="ts">
// ACME issuers: accounts at public CAs (Let's Encrypt, Google Trust Services, any RFC 8555
// directory). Creating one registers the account there; the certificates it issues are made
// on each cluster's Certificates page, like any other certificate.
import { computed, ref, watch } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type AcmeDirectory, type AcmeIssuer } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import {
  confirm,
  defineColumns,
  toast,
  AppIcon,
  BaseButton,
  DataTable,
  RowMenu,
  Select,
} from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qc = useQueryClient()
const canEdit = computed(() => session.can(Cap.CertsEdit))

const { data: issuers, isLoading } = useQuery({ queryKey: ['acme-issuers'], queryFn: daffa.acmeIssuers })
const { data: presets } = useQuery({ queryKey: ['acme-presets'], queryFn: daffa.acmePresets, staleTime: Infinity })

const columns = defineColumns([
  { key: 'name', label: 'Issuer', width: 'stretch', primary: true, truncate: true },
  { key: 'profile', label: 'Profile', width: '9rem', hideBelow: 'md' },
  { key: 'in_use', label: 'In use', align: 'end', width: '6rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end' },
])

function refresh() {
  qc.invalidateQueries({ queryKey: ['acme-issuers'] })
  qc.invalidateQueries({ queryKey: ['acme-options'] })
}

function caLabel(url: string) {
  return presets.value?.find((p) => p.url === url)?.label ?? new URL(url).host
}

// ── the form ────────────────────────────────────────────────────────────────────

const adding = ref(false)
const blank = () => ({
  preset: 'letsencrypt',
  name: 'letsencrypt',
  directory_url: '',
  email: '',
  eab_kid: '',
  eab_hmac: '',
  profile: '',
  agree_tos: false,
})
const form = ref(blank())
const preset = computed(() => presets.value?.find((p) => p.id === form.value.preset))
const directoryURL = computed(() => preset.value?.url ?? form.value.directory_url.trim())

// The name follows the CA until the person types their own.
let nameTouched = false
watch(
  () => form.value.preset,
  (id) => {
    if (!nameTouched && id !== 'custom') form.value.name = id
    form.value.profile = ''
  },
)

// What the CA says about itself: its terms (which the checkbox accepts), whether it needs a
// binding, and its profiles. Read before anything is registered.
const dir = ref<AcmeDirectory | null>(null)
const probeError = ref('')
const probing = ref(false)
let probeSeq = 0
watch(
  [directoryURL, adding],
  async ([url, open]) => {
    dir.value = null
    probeError.value = ''
    if (!open || !url.startsWith('https://')) return
    const seq = ++probeSeq
    probing.value = true
    try {
      const d = await daffa.probeACME({ url })
      if (seq === probeSeq) dir.value = d
    } catch (e) {
      if (seq === probeSeq) probeError.value = e instanceof Error ? e.message : String(e)
    } finally {
      if (seq === probeSeq) probing.value = false
    }
  },
  { immediate: true },
)

const needsEAB = computed(() => dir.value?.eab_required || preset.value?.eab)
// Short-lived profiles are refused by the server; they are not offered here either.
const profiles = computed(() =>
  Object.entries(dir.value?.profiles ?? {}).filter(([name]) => !name.toLowerCase().includes('short')),
)

const create = useMutation({
  mutationFn: () => {
    const f = form.value
    return daffa.createACMEIssuer({
      name: f.name.trim(),
      directory_url: directoryURL.value,
      email: f.email.trim(),
      eab_kid: needsEAB.value ? f.eab_kid.trim() : '',
      eab_hmac: needsEAB.value ? f.eab_hmac.trim() : '',
      profile: f.profile,
      agree_tos: f.agree_tos,
    })
  },
  onSuccess: (a) => {
    toast.ok(`Registered ${a.name} at ${caLabel(a.directory_url)}.`)
    close()
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not register the account.'),
})

function close() {
  adding.value = false
  form.value = blank()
  nameTouched = false
}

const remove = useMutation({
  mutationFn: (id: string) => daffa.deleteACMEIssuer(id),
  onSuccess: () => {
    toast.ok('Issuer deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the issuer.'),
})

async function onRemove(a: AcmeIssuer) {
  if (a.in_use > 0) {
    toast.warn(`${a.name} renews ${a.in_use} certificate${a.in_use === 1 ? '' : 's'}. Delete those first.`)
    return
  }
  const ok = await confirm({
    title: `Delete the issuer ${a.name}?`,
    body: 'Daffa forgets the account and its key. The account itself stays registered at the CA; certificates it issued stay valid until they expire.',
    confirmLabel: 'Delete',
    intent: 'danger',
  })
  if (ok) remove.mutate(a.id)
}
</script>

<template>
  <section>
    <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
      <div class="min-w-0">
        <h2 class="text-base font-semibold">ACME issuers</h2>
        <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
          Accounts at public CAs. Their certificates are trusted everywhere, validated over DNS (so
          wildcards work and nothing needs port 80), and renewed when the CA says — about a third of
          the way before expiry. Issue them from a cluster's Certificates page.
        </p>
      </div>
      <div class="ml-auto">
        <BaseButton v-if="canEdit" :intent="adding ? 'secondary' : 'primary'" size="sm" @click="adding ? close() : (adding = true)">
          <AppIcon v-if="!adding" name="plus" class="size-3.5" />
          {{ adding ? 'Cancel' : 'Add issuer' }}
        </BaseButton>
      </div>
    </div>

    <form v-if="adding" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="create.mutate()">
      <div class="grid gap-4 sm:grid-cols-3">
        <div>
          <label for="acme-ca" class="mb-1.5 block text-sm font-medium">Certificate authority</label>
          <Select id="acme-ca" v-model="form.preset">
            <option v-for="p in presets" :key="p.id" :value="p.id">{{ p.label }}</option>
            <option value="custom">Another ACME directory…</option>
          </Select>
          <p v-if="preset?.staging" class="subtle mt-1 text-xs">
            Staging issues untrusted certificates against generous limits — for proving a set-up
            before it counts.
          </p>
        </div>
        <div v-if="form.preset === 'custom'" class="sm:col-span-2">
          <label for="acme-url" class="mb-1.5 block text-sm font-medium">Directory URL</label>
          <input id="acme-url" v-model="form.directory_url" required placeholder="https://acme.example.com/directory" class="field font-mono text-xs" data-cursor="text" />
        </div>
        <div>
          <label for="acme-name" class="mb-1.5 block text-sm font-medium">Name</label>
          <input id="acme-name" v-model="form.name" required class="field" data-cursor="text" @input="nameTouched = true" />
        </div>
        <div>
          <label for="acme-email" class="mb-1.5 block text-sm font-medium">Contact email</label>
          <input id="acme-email" v-model="form.email" type="email" placeholder="optional" class="field" data-cursor="text" />
          <p class="subtle mt-1 text-xs">Where the CA writes about problems with this account.</p>
        </div>
      </div>

      <p v-if="probing" class="subtle mt-3 text-xs">Reading the CA's directory…</p>
      <p v-else-if="probeError" class="mt-3 text-xs" :style="{ color: 'var(--danger)' }">{{ probeError }}</p>

      <template v-if="dir">
        <div v-if="needsEAB" class="mt-4 grid gap-4 sm:grid-cols-3">
          <div>
            <label for="acme-kid" class="mb-1.5 block text-sm font-medium">EAB key id</label>
            <input id="acme-kid" v-model="form.eab_kid" required class="field font-mono text-xs" autocomplete="off" data-cursor="text" />
          </div>
          <div class="sm:col-span-2">
            <label for="acme-hmac" class="mb-1.5 block text-sm font-medium">EAB HMAC key</label>
            <input id="acme-hmac" v-model="form.eab_hmac" required type="password" class="field font-mono text-xs" autocomplete="off" data-cursor="text" />
            <p class="subtle mt-1 text-xs">
              This CA binds every ACME account to an account of its own.
              <template v-if="preset?.help">{{ preset.help }}</template>
              Used once, to register; Daffa does not keep it.
            </p>
          </div>
        </div>

        <div v-if="profiles.length" class="mt-4 max-w-sm">
          <label for="acme-profile" class="mb-1.5 block text-sm font-medium">Profile</label>
          <Select id="acme-profile" v-model="form.profile">
            <option value="">The CA's default</option>
            <option v-for="[name, desc] in profiles" :key="name" :value="name">{{ name }}{{ desc ? ` — ${desc}` : '' }}</option>
          </Select>
          <p class="subtle mt-1 text-xs">
            Short-lived profiles (days) are not offered: a short outage of Daffa would let their
            certificates expire.
          </p>
        </div>

        <label class="mt-4 flex items-start gap-2 text-sm">
          <input v-model="form.agree_tos" type="checkbox" required class="mt-0.5 accent-[var(--color-accent-500)]" />
          <span>
            I accept the CA's
            <a v-if="dir.terms_of_service" :href="dir.terms_of_service" target="_blank" rel="noopener" class="underline">terms of service</a>
            <template v-else>terms of service</template>
            for this account.
          </span>
        </label>
      </template>

      <BaseButton type="submit" intent="primary" size="md" class="mt-4" :disabled="!dir || !form.agree_tos" :loading="create.isPending.value">
        Register account
      </BaseButton>
    </form>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />
    <DataTable v-else-if="issuers?.length" :columns="columns" :rows="issuers" :row-key="(a) => a.id">
      <template #cell-name="{ row: a }">
        <span class="truncate">{{ a.name }}</span>
        <div class="subtle mt-0.5 truncate text-xs font-normal" :title="a.directory_url">
          {{ caLabel(a.directory_url) }}<template v-if="a.email"> · {{ a.email }}</template>
        </div>
      </template>
      <template #cell-profile="{ row: a }"><span class="subtle">{{ a.profile || 'default' }}</span></template>
      <template #cell-in_use="{ row: a }"><span class="subtle">{{ a.in_use }}</span></template>
      <template #cell-actions="{ row: a }">
        <RowMenu
          v-if="canEdit"
          :name="a.name"
          :actions="[{ label: 'Delete', icon: 'trash', intent: 'danger', run: () => onRemove(a) }]"
        />
      </template>
    </DataTable>
    <p v-else-if="!adding" class="muted text-sm">No ACME issuers yet.</p>
  </section>
</template>
