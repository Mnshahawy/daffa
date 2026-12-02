<script setup lang="ts">
import { computed } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { daffa, type Service } from '@/lib/api'
import { useSession } from '@/stores/session'
import { serviceStatus } from '@/lib/status'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  PageHeader,
  SearchInput,
  StatusPill,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qs = useQueryState({ q: query.string() })
const filter = qs.q

const { data: services, isLoading } = useQuery({
  queryKey: ['services', () => session.envId],
  queryFn: () => daffa.services(session.envId),
  enabled: computed(() => !!session.envId),
})

const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const list = services.value ?? []
  if (!q) return list
  return list.filter(
    (s) =>
      s.name.toLowerCase().includes(q) ||
      s.tag.toLowerCase().includes(q) ||
      (s.stack ?? '').toLowerCase().includes(q),
  )
})

// Each row is a real link now. It used to be a click handler on a <tr>, which a keyboard could
// not reach and a middle-click could not open in a new tab.
const columns = defineColumns([
  { key: 'name', label: 'Service', width: 'stretch', primary: true },
  { key: 'state', label: 'State', width: '12rem' },
  { key: 'replicas', label: 'Replicas', align: 'end', width: '7rem' },
  { key: 'ports', label: 'Ports', width: '12rem', hideBelow: 'md', mono: true },
])
const serviceTo = (s: Service) => ({ name: 'service', params: { id: s.id } })

/** Replicas, in the unit the service actually has. A global service has no replica count. */
function replicas(s: Service): string {
  return `${s.running}/${s.desired}`
}

/**
 * Swarm records how the LAST update ended, and this is the one place anybody would see it.
 *
 * `rollback_completed` means swarm gave up on a deploy and put the old spec back — so the deploy
 * reported success, and then quietly undid itself. That is precisely the gap between "the command
 * worked" and "the thing is running", and neither Portainer nor Dokploy shows it.
 */
function rolledBack(s: Service): boolean {
  return s.update_state === 'rollback_completed' || s.update_state === 'rollback_started'
}
</script>

<template>
  <div>
    <PageHeader
      title="Services"
      :count="services ? (filter ? `${shown.length} of ${services.length}` : services.length) : undefined"
      description="What the Swarm is running. A service is a desired state; its tasks are the attempts to reach it."
    />

    <FilterBar v-if="services?.length" :active="!!filter" @clear="qs.$reset()">
      <template #search>
        <SearchInput v-model="filter" placeholder="Name, image, or stack…" />
      </template>
    </FilterBar>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!services?.length"
      icon="layers"
      title="No services on this cluster"
      body="A service is what a Swarm runs: a desired number of copies of one image, placed on whatever nodes can take them. Deploy a stack to create some."
    />

    <EmptyState
      v-else-if="!shown.length"
      icon="search"
      title="No services match"
      :body="`Nothing here has “${filter}” in its name, image, or stack.`"
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset()">Clear the search</BaseButton>
      </template>
    </EmptyState>

    <DataTable v-else :columns="columns" :rows="shown" :row-key="(s) => s.id" :row-to="serviceTo">
      <template #cell-name="{ row: s }">
        {{ s.name }}
        <div class="subtle mt-0.5 break-all font-mono text-xs font-normal">
          {{ s.tag }}
          <span v-if="s.stack"> · {{ s.stack }}</span>
          <span v-if="s.mode === 'global'"> · global</span>
        </div>
      </template>

      <template #cell-state="{ row: s }">
        <StatusPill :status="serviceStatus(s)" />
        <!-- The deploy that succeeded and then undid itself. -->
        <div v-if="rolledBack(s)" class="mt-1 text-xs" :style="{ color: 'var(--warn)' }">
          Last update rolled back
        </div>
      </template>

      <template #cell-replicas="{ row: s }">
        {{ replicas(s) }}<span class="subtle">{{ s.mode === 'global' ? ' nodes' : '' }}</span>
      </template>

      <template #cell-ports="{ row: s }">
        <span v-if="s.ports?.length" class="muted text-xs">{{ s.ports.join(', ') }}</span>
        <span v-else class="subtle">—</span>
      </template>
    </DataTable>
  </div>
</template>
