<script setup lang="ts">
import { computed, h, ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type APIToken } from '@/lib/api'
import { toast } from '@mnshahawy/daffa-console-ui'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import { confirm } from '@mnshahawy/daffa-console-ui'
import { AppIcon } from '@mnshahawy/daffa-console-ui'
import { BaseButton } from '@mnshahawy/daffa-console-ui'
import { EmptyState } from '@mnshahawy/daffa-console-ui'
import { DataTable, defineColumns } from '@mnshahawy/daffa-console-ui'
import TokenReveal from '@/components/TokenReveal.vue'

const session = useSession()
const qc = useQueryClient()
const isAdmin = computed(() => session.can(Cap.UsersEdit))

const { data: mine, isLoading } = useQuery({ queryKey: ['tokens'], queryFn: daffa.myTokens })
const { data: all } = useQuery({
  queryKey: ['tokens-all'],
  queryFn: daffa.allTokens,
  enabled: isAdmin,
})

/** Everyone's tokens except my own — mine are already in the first table. */
const others = computed(() =>
  (all.value ?? []).filter((t) => t.user_id !== session.user?.id),
)

function refresh() {
  qc.invalidateQueries({ queryKey: ['tokens'] })
  qc.invalidateQueries({ queryKey: ['tokens-all'] })
}

const mineColumns = defineColumns([
  { key: 'name', label: 'Token', width: 'stretch', primary: true, truncate: true },
  { key: 'expires', label: 'Expires', width: '8rem' },
  { key: 'used', label: 'Last used', align: 'end', width: '12rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])
const othersColumns = defineColumns([
  mineColumns[0],
  { key: 'owner', label: 'Owner', width: '12rem' },
  ...mineColumns.slice(1),
])

// The two tables share their first and expiry cells; one definition so they cannot drift.
// The revoke button was an unlabelled trash icon — no text, no aria-label — which a screen
// reader announced as "button", on the one control on this page that kills a credential.
const TokenIdentity = (p: { token: APIToken }) =>
  h('span', [
    p.token.name,
    h('div', { class: 'subtle mt-0.5 truncate font-mono text-xs font-normal' }, `${p.token.prefix}…`),
  ])
TokenIdentity.props = ['token']

const TokenExpiry = (p: { token: APIToken }) =>
  p.token.expired
    ? h('span', { style: { color: 'var(--danger)' }, class: 'font-medium' }, 'Expired')
    : h(
        'span',
        { class: p.token.expires_at ? '' : 'subtle' },
        p.token.expires_at ? new Date(p.token.expires_at).toLocaleDateString() : 'never',
      )
TokenExpiry.props = ['token']

function when(ts?: string): string {
  return ts ? new Date(ts).toLocaleString() : 'never'
}

// ── creation, and the one-time reveal ───────────────────────────────────────────

const adding = ref(false)
const form = ref({ name: '', expires_days: 0 })

/** The freshly minted secret. Held only until the operator confirms they stored it. */
const created = ref<{ name: string; token: string } | null>(null)

const create = useMutation({
  mutationFn: () => daffa.createToken({ ...form.value }),
  onSuccess: (res) => {
    created.value = { name: res.name, token: res.token }
    form.value = { name: '', expires_days: 0 }
    adding.value = false
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not create the token.'),
})

const remove = useMutation({
  mutationFn: (id: string) => daffa.deleteToken(id),
  onSuccess: () => {
    toast.ok('Token revoked.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not revoke the token.'),
})

async function onRevoke(t: APIToken) {
  const ok = await confirm({
    title: `Revoke the token ${t.name}?`,
    body: 'Whatever authenticates with it stops working on its next request. This cannot be undone — a replacement is a new token.',
    confirmLabel: 'Revoke',
    intent: 'danger',
  })
  if (ok) remove.mutate(t.id)
}
</script>

<template>
  <div class="space-y-10">
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">API tokens</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            A token lets a script or CI job call the API as you — same permissions, no
            browser, sent as
            <code class="font-mono text-xs">Authorization: Bearer daffa_…</code>. For
            automation that should not be you — and should keep working after you leave —
            create a bot under Users, give it a narrow role and mint its token there. Tokens
            cannot mint other tokens or change passwords.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton :intent="adding ? 'secondary' : 'primary'" size="sm" @click="adding = !adding">
            <AppIcon v-if="!adding" name="plus" class="size-3.5" />
            {{ adding ? 'Cancel' : 'New token' }}
          </BaseButton>
        </div>
      </div>

      <TokenReveal v-if="created" :name="created.name" :token="created.token" class="mb-5" @done="created = null" />

      <form v-if="adding" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="create.mutate()">
        <div class="grid gap-4 sm:grid-cols-3">
          <div>
            <label for="tok-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input id="tok-name" v-model="form.name" required placeholder="forgejo-deploy" class="field" data-cursor="text" />
            <p class="subtle mt-1 text-xs">Names the credential in the audit log: “{{ session.user?.label }} (token: {{ form.name || 'name' }})”.</p>
          </div>
          <div>
            <label for="tok-expiry" class="mb-1.5 block text-sm font-medium">Expires after (days)</label>
            <input id="tok-expiry" v-model.number="form.expires_days" type="number" min="0" class="field" data-cursor="text" />
            <p class="subtle mt-1 text-xs">0 = never. CI tokens are usually long-lived on purpose — revoke beats rotate-by-calendar.</p>
          </div>
        </div>
        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="create.isPending.value">
          Create token
        </BaseButton>
      </form>

      <EmptyState
        v-if="!isLoading && !mine?.length && !adding && !created"
        icon="key"
        title="No API tokens yet"
        body="Mint one to let a script, CI job or curl call the API as you — no password in anyone's secret storage, revocable on its own, and every action it takes is attributed to it in the audit log."
      >
        <template #action>
          <BaseButton intent="primary" size="md" @click="adding = true">
            <AppIcon name="plus" class="size-4" />
            New token
          </BaseButton>
        </template>
      </EmptyState>

      <!-- The empty state used to render while the list was still loading, so every visit
           opened on "No API tokens yet" and then swapped it out. -->
      <DataTable v-else-if="isLoading" :columns="mineColumns" :rows="[]" :row-key="() => ''" loading />

      <DataTable v-else-if="mine?.length" :columns="mineColumns" :rows="mine" :row-key="(t) => t.id">
        <template #cell-name="{ row: t }"><TokenIdentity :token="t" /></template>
        <template #cell-expires="{ row: t }"><TokenExpiry :token="t" /></template>
        <template #cell-used="{ row: t }"><span class="subtle">{{ when(t.last_used_at) }}</span></template>
        <template #cell-actions="{ row: t }">
          <BaseButton intent="danger" size="xs" :disabled="remove.isPending.value" @click="onRevoke(t)">
            <AppIcon name="trash" class="size-3.5" />
            Revoke
          </BaseButton>
        </template>
      </DataTable>
    </section>

    <!-- Oversight, not impersonation: admins see that a token exists and can kill it;
         the secret is unrecoverable even here. -->
    <section v-if="isAdmin && others.length">
      <div class="mb-4">
        <h2 class="text-base font-semibold">Everyone's tokens</h2>
        <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
          Every token in the system, with its owner. Revoking one here is the kill switch
          for a credential you no longer trust; disabling the user kills all of theirs at
          once.
        </p>
      </div>
      <DataTable :columns="othersColumns" :rows="others" :row-key="(t) => t.id">
        <template #cell-name="{ row: t }"><TokenIdentity :token="t" /></template>
        <template #cell-owner="{ row: t }">
          {{ t.user_label || t.user_id }}
          <span
            v-if="t.user_kind === 'bot'"
            class="subtle ml-1 rounded-md border px-1.5 py-0.5 font-mono text-[10px]"
            :style="{ borderColor: 'var(--border)' }"
          >bot</span>
        </template>
        <template #cell-expires="{ row: t }"><TokenExpiry :token="t" /></template>
        <template #cell-used="{ row: t }"><span class="subtle">{{ when(t.last_used_at) }}</span></template>
        <template #cell-actions="{ row: t }">
          <BaseButton intent="danger" size="xs" :disabled="remove.isPending.value" @click="onRevoke(t)">
            <AppIcon name="trash" class="size-3.5" />
            Revoke
          </BaseButton>
        </template>
      </DataTable>
    </section>
  </div>
</template>
