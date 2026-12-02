<script setup lang="ts">
import { computed } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type Network } from '@/lib/api'
import { useSession } from '@/stores/session'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  PageHeader,
  QuickFilters,
  SearchInput,
  confirm,
  defineColumns,
  query,
  toast,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'
import PruneButton from '@/components/PruneButton.vue'
import { Cap } from '@/lib/caps'

const session = useSession()
const qc = useQueryClient()

const qs = useQueryState({
  q: query.string(),
  usage: query.oneOf(['all', 'in-use', 'unused'] as const, 'all'),
})
const filter = qs.q

const { data: networks, isLoading } = useQuery({
  queryKey: ['networks', () => session.envId],
  queryFn: () => daffa.networks(session.envId),
  enabled: computed(() => !!session.envId),
})

// Match the attached containers too — a compose network's name is often less memorable
// than the services sitting on it.
// Docker's three system networks are never "unused" in a sense that matters — nothing can
// remove them — so they count with neither side of the filter but All.
const isUnused = (n: Network) => !n.system && !n.containers?.length

const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const usage = qs.usage.value
  return (networks.value ?? []).filter(
    (n) =>
      (usage === 'all' || (usage === 'unused' ? isUnused(n) : !!n.containers?.length)) &&
      (!q ||
        n.name.toLowerCase().includes(q) ||
        n.driver.toLowerCase().includes(q) ||
        (n.containers ?? []).some((c) => c.toLowerCase().includes(q))),
  )
})

const counts = computed(() => {
  const all = networks.value ?? []
  return {
    all: all.length,
    used: all.filter((n) => n.containers?.length).length,
    unused: all.filter(isUnused).length,
  }
})

const columns = defineColumns([
  { key: 'name', label: 'Network', width: 'stretch', primary: true },
  { key: 'kind', label: 'Kind', width: '7rem' },
  { key: 'attached', label: 'Attached', align: 'end', width: '6rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const remove = useMutation({
  mutationFn: (id: string) => daffa.removeNetwork(session.envId, id),
  onSuccess: () => toast.ok('Network removed.'),
  onError: (e) => toast.err(e, 'Could not remove the network.'),
  onSettled: () => qc.invalidateQueries({ queryKey: ['networks'] }),
})

// bridge/host/none are Docker's own — system networks. The server refuses to touch them
// (400 system_network), so no button is offered: one that always fails is worse than none.
function removable(n: Network): boolean {
  return !n.system && !n.containers?.length && session.can(Cap.NetworksEdit)
}

async function onRemove(n: Network) {
  const ok = await confirm({
    title: `Remove ${n.name}?`,
    body: 'Nothing is attached to it, so nothing loses connectivity today. The network is gone for good — anything that expects it will fail to start until it is recreated.',
    confirmLabel: 'Remove',
    intent: 'danger',
  })
  if (!ok) return

  remove.mutate(n.id)
}
</script>

<template>
  <div>
    <PageHeader
      title="Networks"
      :count="networks ? (shown.length !== networks.length ? `${shown.length} of ${networks.length}` : networks.length) : undefined"
    >
      <template #actions>
        <PruneButton target="networks" label="Prune unused" />
      </template>
    </PageHeader>

    <FilterBar v-if="networks?.length" :active="!qs.$isDefault()" @clear="qs.$reset()">
      <template #search>
        <SearchInput v-model="filter" placeholder="Name, driver, or container…" />
      </template>
      <QuickFilters
        v-model="qs.usage.value"
        label="Filter by usage"
        :options="[
          { value: 'all', label: 'All', count: counts.all },
          { value: 'in-use', label: 'In use', count: counts.used },
          { value: 'unused', label: 'Unused', count: counts.unused },
        ]"
      />
    </FilterBar>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!networks?.length"
      icon="network"
      title="No networks on this cluster"
      body="A network is what lets containers find each other by name. Compose makes one per stack; bridge, host and none are built into Docker and are always here."
    />

    <EmptyState
      v-else-if="!shown.length"
      icon="search"
      title="No networks match"
      body="Nothing on this cluster matches the search and filter above."
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset()">Clear filters</BaseButton>
      </template>
    </EmptyState>

    <DataTable v-else :columns="columns" :rows="shown" :row-key="(n) => n.id">
      <template #cell-name="{ row: n }">
        <span class="break-all">{{ n.name }}</span>
        <div class="subtle mt-0.5 font-mono text-xs font-normal">
          {{ n.driver }}<span v-if="n.internal"> · internal</span>
        </div>
      </template>

      <template #cell-kind="{ row: n }">
        <span
          v-if="n.system"
          class="inline-block rounded-md border px-1.5 py-0.5 font-mono text-[10px]"
          :style="{ borderColor: 'var(--border)' }"
          title="Docker's own network — it exists on every daemon and cannot be changed or removed."
        >
          system
        </span>
        <span v-else-if="n.containers?.length" class="muted text-xs">in use</span>
        <span v-else class="subtle text-xs">unused</span>
      </template>

      <!-- The count, not the sentence. It is the number you compare down the column. -->
      <template #cell-attached="{ row: n }">{{ n.containers?.length ?? 0 }}</template>

      <template #cell-actions="{ row: n }">
        <BaseButton
          v-if="removable(n)"
          intent="danger"
          size="xs"
          :loading="remove.isPending.value && remove.variables.value === n.id"
          :disabled="remove.isPending.value"
          @click="onRemove(n)"
        >
          Remove
        </BaseButton>
      </template>
    </DataTable>
  </div>
</template>
