<script setup lang="ts">
import { useQuery } from '@tanstack/vue-query'
import { computed } from 'vue'
import { daffa, type Deployment, type DeploymentStatus as Status } from '@/lib/api'
import { ago, absolute, actionLabel, duration, shortSha } from '@/lib/format'
import { deploymentStatus } from '@/lib/status'
import { useSession } from '@/stores/session'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  FilterField,
  PageHeader,
  QuickFilters,
  Select,
  StatusPill,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

// The cross-stack feed.
//
// It exists because the per-stack history only helps once you already know which stack broke.
// When somebody says "the site is down", you do not — and until now there was nowhere to look
// that would tell you.

const session = useSession()

// Both filters live in the URL: "failed deploys, every cluster" is the link you paste into the
// incident channel, and it has to open on the same rows for whoever clicks it.
const qs = useQueryState({
  status: query.oneOf(['all', 'failed', 'running', 'ok', 'cancelled'] as const, 'all'),
  // Absent means "the cluster you are looking at", so the default follows the cluster switcher
  // instead of freezing whichever id was current when the link was made. `all` widens it.
  host: query.string(),
})

const status = computed<Status | ''>(() => (qs.status.value === 'all' ? '' : qs.status.value))

// Opens on the cluster you are looking at, rather than on every cluster at once: the feed is
// LIMIT 50, so an unscoped default can push this host's deploys off the bottom with another
// host's noise. "Every cluster" is still one click away, and the filter is server-side
// (?host= → the stacks join), so widening it re-queries rather than showing a truncated page.
const host = computed({
  get: () => (qs.host.value === 'all' ? '' : qs.host.value || session.envId),
  set: (id: string) => (qs.host.value = id === session.envId ? '' : id || 'all'),
})

const FEED_LIMIT = 50 // the server's cap on this feed; it has no cursor

const { data: hosts } = useQuery({ queryKey: ['environments'], queryFn: daffa.environments })

const { data: deployments, isLoading } = useQuery({
  queryKey: ['deployments', () => status.value, () => host.value],
  queryFn: () =>
    daffa.deployments({
      status: status.value || undefined,
      host: host.value || undefined,
    }),
  // A deploy in the list that is still running is a deploy somebody is probably watching.
  refetchInterval: (q) =>
    q.state.data?.some((d) => d.status === 'running') ? 3000 : 30_000,
})

const hostName = computed(() => {
  const map = new Map((hosts.value ?? []).map((h) => [h.id, h.name]))
  return (id?: string) => (id ? (map.get(id) ?? id) : '')
})

const hostOptions = computed(() => [
  { value: '', label: 'Every cluster' },
  ...(hosts.value ?? []).map((h) => ({ value: h.id, label: h.name })),
])

// The whole row is the link: a deployment has one URL and the row is how you get to it.
// It used to be the stack name only, a small target in a wide row that looked clickable all over.
const columns = defineColumns([
  { key: 'status', label: 'Outcome', width: '8.5rem' },
  { key: 'stack', label: 'Stack', width: 'stretch', primary: true, link: true },
  { key: 'host', label: 'Cluster', width: '9rem', hideBelow: 'sm' },
  { key: 'commit', label: 'Commit', width: '6rem', hideBelow: 'md', mono: true },
  { key: 'trigger', label: 'Trigger', width: '8rem', hideBelow: 'lg' },
  { key: 'took', label: 'Took', align: 'end', width: '5rem', hideBelow: 'sm' },
  { key: 'started', label: 'Started', align: 'end', width: '7rem' },
])
const deploymentTo = (d: Deployment) => ({ name: 'deployment', params: { id: d.id } })

// What started it, in two words, because the column is narrow and "manual" tells you nothing
// that the person's name does not tell you better.
function triggeredBy(d: { trigger_kind: string; started_by_name?: string }): string {
  if (d.trigger_kind === 'webhook') return 'push'
  if (d.trigger_kind === 'rollback') return 'rollback'
  return d.started_by_name || 'manual'
}

</script>

<template>
  <div>
    <PageHeader
      title="Deployments"
      :count="deployments?.length"
      description="Every attempt to change what is running, on every cluster — the place to start when somebody says “the site is down” and nobody knows which stack broke."
    />

    <FilterBar :active="!qs.$isDefault()" @clear="qs.$reset()">
      <!-- Failed first among the filters, because that is the reason anybody opens this page. -->
      <QuickFilters
        v-model="qs.status.value"
        label="Filter by outcome"
        :options="[
          { value: 'all', label: 'All' },
          { value: 'failed', label: 'Failed' },
          { value: 'running', label: 'Running' },
          { value: 'ok', label: 'Succeeded' },
          { value: 'cancelled', label: 'Cancelled' },
        ]"
      />
      <FilterField v-if="(hosts?.length ?? 0) > 1" label="Cluster">
        <Select v-model="host" :options="hostOptions" fit />
      </FilterField>
    </FilterBar>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!deployments?.length"
      :icon="qs.$isDefault() ? 'rocket' : 'search'"
      :title="status ? `No ${status === 'ok' ? 'succeeded' : status} deployments` : qs.$isDefault() ? 'Nothing has been deployed here yet' : 'No deployments match'"
      :body="
        qs.$isDefault()
          ? 'Every deploy Daffa runs — by hand, by webhook, or by rollback — is recorded here with its full output, so a failure that happened at 3am is still readable at 9am. Deploy a stack and the first one shows up.'
          : 'Nothing in the feed matches the filters above.'
      "
    >
      <template #action>
        <BaseButton v-if="qs.$isDefault()" intent="primary" size="md" :to="{ name: 'stacks' }">
          Go to stacks
        </BaseButton>
        <BaseButton v-else size="sm" @click="qs.$reset()">Clear filters</BaseButton>
      </template>
    </EmptyState>

    <DataTable v-else :columns="columns" :rows="deployments" :row-key="(d) => d.id" :row-to="deploymentTo">
      <template #cell-status="{ row: d }">
        <StatusPill :status="deploymentStatus(d.status, d.exit_code)" />
      </template>

      <template #cell-stack="{ row: d }">
        {{ d.stack_name || 'a deleted stack' }}
        <span class="muted ml-2 text-xs font-normal">{{ actionLabel(d.action) }}</span>
      </template>

      <template #cell-host="{ row: d }">
        <span class="muted text-xs">{{ hostName(d.env_id) }}</span>
      </template>

      <template #cell-commit="{ row: d }">
        <span v-if="d.commit_sha" class="subtle text-xs" :title="d.commit_subject">{{ shortSha(d.commit_sha) }}</span>
        <span v-else class="subtle">—</span>
      </template>

      <template #cell-trigger="{ row: d }">
        <span class="muted text-xs">{{ triggeredBy(d) }}</span>
      </template>

      <template #cell-took="{ row: d }">
        <span class="subtle text-xs">{{ duration(d) || '—' }}</span>
      </template>

      <template #cell-started="{ row: d }">
        <time class="subtle text-xs" :title="absolute(d.started_at)">{{ ago(d.started_at) }}</time>
      </template>

      <!-- The feed is capped server-side with no way to page further, so a full page says so
           rather than letting the 50th row read as the oldest deploy there ever was. -->
      <template v-if="deployments.length >= FEED_LIMIT" #footer>
        <p class="subtle text-xs">
          The {{ FEED_LIMIT }} most recent. Narrow by outcome or cluster to reach older ones; each
          stack's own page keeps its full history.
        </p>
      </template>
    </DataTable>
  </div>
</template>
