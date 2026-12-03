<script setup lang="ts">
// DNS providers: the credentials Daffa writes DNS records with — today ACME's validation
// records — each fenced to the zones it declares. The safe set-up is a token for ONE
// validation zone, with every certificate name's _acme-challenge record CNAMEd into it.
import { computed, ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type DnsProvider } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import {
  confirm,
  defineColumns,
  toast,
  AppIcon,
  BaseButton,
  DataTable,
  ListInput,
  RowMenu,
  Select,
} from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qc = useQueryClient()
const canEdit = computed(() => session.can(Cap.DnsprovidersEdit))

const { data: providers, isLoading } = useQuery({ queryKey: ['dns-providers'], queryFn: daffa.dnsProviders })
const { data: kinds } = useQuery({ queryKey: ['dns-provider-kinds'], queryFn: daffa.dnsProviderKinds, staleTime: Infinity })

const columns = defineColumns([
  { key: 'name', label: 'Provider', width: 'stretch', primary: true, truncate: true },
  { key: 'zones', label: 'May write in', width: '16rem', hideBelow: 'md' },
  { key: 'in_use', label: 'In use', align: 'end', width: '6rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end' },
])

function refresh() {
  qc.invalidateQueries({ queryKey: ['dns-providers'] })
  qc.invalidateQueries({ queryKey: ['acme-options'] })
}

const kindLabel = (k: string) => kinds.value?.find((x) => x.kind === k)?.label ?? k

// ── the form ────────────────────────────────────────────────────────────────────

const adding = ref(false)
const editing = ref<DnsProvider | null>(null)
const blank = () => ({
  name: '',
  kind: 'cloudflare',
  values: {} as Record<string, string>,
  zones: [] as string[],
})
const form = ref(blank())
const kind = computed(() => kinds.value?.find((k) => k.kind === form.value.kind))

function startEdit(p: DnsProvider) {
  editing.value = p
  adding.value = true
  form.value = { name: p.name, kind: p.kind, values: { ...p.config }, zones: [...p.zones] }
}

function close() {
  adding.value = false
  editing.value = null
  form.value = blank()
}

const save = useMutation({
  mutationFn: () => {
    const f = form.value
    const config: Record<string, string> = {}
    const secrets: Record<string, string> = {}
    for (const field of kind.value?.fields ?? []) {
      const v = (f.values[field.key] ?? '').trim()
      if (field.secret) {
        if (v) secrets[field.key] = v
      } else config[field.key] = v
    }
    return editing.value
      ? daffa.updateDNSProvider(editing.value.id, { config, secrets, zones: f.zones })
      : daffa.createDNSProvider({ name: f.name.trim(), kind: f.kind, config, secrets, zones: f.zones })
  },
  onSuccess: () => {
    toast.ok(editing.value ? 'Provider updated.' : 'Provider added.')
    close()
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not save the provider.'),
})

const remove = useMutation({
  mutationFn: (id: string) => daffa.deleteDNSProvider(id),
  onSuccess: () => {
    toast.ok('Provider deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the provider.'),
})

async function onRemove(p: DnsProvider) {
  if (p.in_use > 0) {
    toast.warn(`${p.in_use} certificate${p.in_use === 1 ? ' validates' : 's validate'} through ${p.name}. Move them first.`)
    return
  }
  const ok = await confirm({
    title: `Delete the DNS provider ${p.name}?`,
    body: 'Daffa forgets the credentials. Revoke the token at the provider too — Daffa cannot.',
    confirmLabel: 'Delete',
    intent: 'danger',
  })
  if (ok) remove.mutate(p.id)
}
</script>

<template>
  <section>
    <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
      <div class="min-w-0">
        <h2 class="text-base font-semibold">DNS providers</h2>
        <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
          Credentials Daffa writes ACME validation records with, only inside the zones listed. Safest
          set-up: a token for one dedicated validation zone, and a CNAME from each name's
          <code class="font-mono text-xs">_acme-challenge</code> record into it — then the token can
          forge validation records and change nothing else.
        </p>
      </div>
      <div class="ml-auto">
        <BaseButton v-if="canEdit" :intent="adding ? 'secondary' : 'primary'" size="sm" @click="adding ? close() : (adding = true)">
          <AppIcon v-if="!adding" name="plus" class="size-3.5" />
          {{ adding ? 'Cancel' : 'Add provider' }}
        </BaseButton>
      </div>
    </div>

    <form v-if="adding" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="save.mutate()">
      <div class="grid gap-4 sm:grid-cols-3">
        <div>
          <label for="dns-name" class="mb-1.5 block text-sm font-medium">Name</label>
          <input id="dns-name" v-model="form.name" required :disabled="!!editing" placeholder="cloudflare-validation" class="field disabled:opacity-60" data-cursor="text" />
        </div>
        <div>
          <label for="dns-kind" class="mb-1.5 block text-sm font-medium">Kind</label>
          <Select id="dns-kind" v-model="form.kind" :disabled="!!editing">
            <option v-for="k in kinds" :key="k.kind" :value="k.kind">{{ k.label }}</option>
          </Select>
        </div>
        <div v-for="f in kind?.fields ?? []" :key="f.key" :class="f.secret ? 'sm:col-span-1' : ''">
          <label :for="`dns-${f.key}`" class="mb-1.5 block text-sm font-medium">{{ f.label }}</label>
          <input
            :id="`dns-${f.key}`"
            v-model="form.values[f.key]"
            :type="f.secret ? 'password' : 'text'"
            :required="f.required && !(editing && f.secret && editing.secrets_set.includes(f.key))"
            :placeholder="editing && f.secret && editing.secrets_set.includes(f.key) ? 'stored — leave empty to keep' : ''"
            autocomplete="off"
            class="field font-mono text-xs"
            data-cursor="text"
          />
          <p v-if="f.help" class="subtle mt-1 text-xs">{{ f.help }}</p>
        </div>
        <div class="sm:col-span-3">
          <label for="dns-zones" class="mb-1.5 block text-sm font-medium">Zones it may write in</label>
          <ListInput id="dns-zones" v-model="form.zones" required placeholder="acme-validation.example.com — Enter to add" input-class="font-mono text-xs" />
          <p class="subtle mt-1 text-xs">
            Daffa refuses to write a record outside these, whatever the token itself allows.
          </p>
        </div>
      </div>
      <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="save.isPending.value">
        {{ editing ? 'Save provider' : 'Add provider' }}
      </BaseButton>
    </form>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />
    <DataTable v-else-if="providers?.length" :columns="columns" :rows="providers" :row-key="(p) => p.id">
      <template #cell-name="{ row: p }">
        <span class="truncate">{{ p.name }}</span>
        <div class="subtle mt-0.5 truncate text-xs font-normal">{{ kindLabel(p.kind) }}</div>
      </template>
      <template #cell-zones="{ row: p }">
        <span class="subtle truncate font-mono text-xs" :title="p.zones.join(' ')">{{ p.zones.join(', ') }}</span>
      </template>
      <template #cell-in_use="{ row: p }"><span class="subtle">{{ p.in_use }}</span></template>
      <template #cell-actions="{ row: p }">
        <RowMenu
          v-if="canEdit"
          :name="p.name"
          :actions="[
            { label: 'Edit', icon: 'pencil', inline: true, run: () => startEdit(p) },
            { label: 'Delete', icon: 'trash', intent: 'danger', run: () => onRemove(p) },
          ]"
        />
      </template>
    </DataTable>
    <p v-else-if="!adding" class="muted text-sm">No DNS providers yet.</p>
  </section>
</template>
