<script setup lang="ts">
import { computed } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { bytes, daffa, type Volume } from '@/lib/api'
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

// In the URL: "the unused ones" is the view people open this page for, usually more than once
// while they work down the list, and it should survive a reload.
const qs = useQueryState({
  q: query.string(),
  usage: query.oneOf(['all', 'mounted', 'unused'] as const, 'all'),
  sort: query.oneOf(['name', 'size'] as const, 'name'),
  dir: query.oneOf(['asc', 'desc'] as const, 'asc'),
})
const filter = qs.q

const { data: volumes, isLoading } = useQuery({
  queryKey: ['volumes', () => session.envId],
  queryFn: () => daffa.volumes(session.envId),
  enabled: computed(() => !!session.envId),
})

// The attachments that declare what a volume IS: sourced from git (disposable copies of a
// repo) or backed up (someone said the contents are precious). Fetched only for someone
// who could see them — otherwise this is a guaranteed 403 on every visit to the page.
const { data: sources } = useQuery({
  queryKey: ['volume-sources'],
  queryFn: daffa.volumeSources,
  enabled: computed(() => session.can(Cap.VolsourcesView)),
})
const { data: backupJobs } = useQuery({
  queryKey: ['backups'],
  queryFn: daffa.backups,
  enabled: computed(() => session.can(Cap.BackupsView)),
})
const { data: deliveries } = useQuery({
  queryKey: ['cert-deliveries'],
  queryFn: daffa.certDeliveries,
  enabled: computed(() => session.can(Cap.CertsView)),
})

const sourced = computed(() => {
  const set = new Set<string>()
  for (const s of sources.value ?? []) if (s.env_id === session.envId) set.add(s.volume)
  return set
})

// A volume can carry BOTH: a git source for the config fragments and a delivery for the
// certificates, in one directory. That is the point of the mixed Traefik dynamic volume —
// Traefik reads exactly one directory — so both badges show, side by side.
const certified = computed(() => {
  const set = new Set<string>()
  for (const d of deliveries.value ?? []) if (d.env_id === session.envId) set.add(d.volume)
  return set
})

// Only ENABLED jobs count: a paused backup looks exactly like a working one on the morning
// you need it, and this badge must not help it hide.
const backedUp = computed(() => {
  const set = new Set<string>()
  for (const j of backupJobs.value ?? []) {
    if (j.enabled && j.engine === 'volume' && j.env_id === session.envId && j.volume) {
      set.add(j.volume)
    }
  }
  return set
})

// Also match the containers that mount it: "which volumes does this stack use?" is the
// question, and the answer is not in the volume's own (often hash-shaped) name.
const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const usage = qs.usage.value
  const rows = (volumes.value ?? []).filter(
    (v) =>
      (usage === 'all' || (usage === 'unused' ? isUnused(v) : !!v.used_by?.length)) &&
      (!q ||
        v.name.toLowerCase().includes(q) ||
        (v.used_by ?? []).some((c) => c.toLowerCase().includes(q))),
  )
  const dir = qs.dir.value === 'asc' ? 1 : -1
  // Size is -1 when Docker did not measure it; those sort as smallest rather than scattering.
  return [...rows].sort((a, b) =>
    qs.sort.value === 'size' ? dir * (a.size - b.size) : dir * a.name.localeCompare(b.name),
  )
})

const sort = computed({
  get: () => ({ key: qs.sort.value, dir: qs.dir.value }),
  set: (v) => {
    qs.sort.value = v.key as 'name' | 'size'
    qs.dir.value = v.dir
  },
})

const counts = computed(() => {
  const all = volumes.value ?? []
  return {
    all: all.length,
    mounted: all.filter((v) => v.used_by?.length).length,
    unused: all.filter(isUnused).length,
  }
})

const columns = defineColumns([
  { key: 'name', label: 'Volume', width: 'stretch', sortable: true, primary: true },
  { key: 'used', label: 'Mounted by', width: '14rem' },
  { key: 'size', label: 'Size', align: 'end', width: '6rem', sortable: true, hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

// The refusal has to reach the person: a volume a source or an enabled backup job
// references is refused server-side, and the error names what to detach first.
const remove = useMutation({
  mutationFn: (name: string) => daffa.removeVolume(session.envId, name),
  onSuccess: () => toast.ok('Volume removed.'),
  onError: (e) => toast.err(e, 'Could not remove the volume.'),
  onSettled: () => qc.invalidateQueries({ queryKey: ['volumes'] }),
})

// "Mounted by nothing" is Docker's view — it only sees RUNNING containers, so a volume that is
// load-bearing but not currently mounted reads as unused. The classic case: a `sourced` volume
// (repopulated from git) that a deploy-time HOOK mounts via `compose run --rm` and unmounts the
// instant it exits — precisely db-initdb here. Daffa already refuses to delete a sourced, backed-up,
// or system volume even when nothing mounts it (resource_handlers.go), so the list must not flag
// those "unused" and invite exactly the deletion the server would block. The `sourced`/`backed up`
// name badge is what says WHY it is kept.
const kept = (name: string) =>
  sourced.value.has(name) || backedUp.value.has(name) || certified.value.has(name)
const isUnused = (v: Volume) => !v.used_by?.length && !kept(v.name) && !v.system

const orphaned = computed(() => counts.value.unused)

async function onRemove(v: Volume) {
  // A volume is DATA. Deleting one is not like deleting a container, and the dialog
  // should not pretend otherwise — so it names the volume and demands it back.
  const users = v.used_by?.length
    ? ` It is currently mounted by ${v.used_by.join(', ')}.`
    : ''
  const ok = await confirm({
    title: `Remove ${v.name}?`,
    body: `Deleting this volume destroys its data permanently. This cannot be undone.${users}`,
    confirmLabel: 'Remove',
    intent: 'danger',
    typeToConfirm: v.name,
  })
  if (!ok) return

  remove.mutate(v.name)
}
</script>

<template>
  <div>
    <PageHeader
      title="Volumes"
      :count="volumes ? (shown.length !== volumes.length ? `${shown.length} of ${volumes.length}` : volumes.length) : undefined"
      :description="
        volumes?.length
          ? orphaned === 1
            ? '1 of these is unused — mounted by nothing and not kept by Daffa.'
            : `${orphaned} of these are unused — mounted by nothing and not kept by Daffa.`
          : undefined
      "
    >
      <template #actions>
        <PruneButton target="volumes" label="Prune anonymous" />
      </template>
    </PageHeader>

    <FilterBar v-if="volumes?.length" :active="!qs.$isDefault('q', 'usage')" @clear="qs.$reset('q', 'usage')">
      <template #search>
        <SearchInput v-model="filter" placeholder="Name or container…" />
      </template>
      <QuickFilters
        v-model="qs.usage.value"
        label="Filter by usage"
        :options="[
          { value: 'all', label: 'All', count: counts.all },
          { value: 'mounted', label: 'Mounted', count: counts.mounted },
          { value: 'unused', label: 'Unused', count: counts.unused },
        ]"
      />
    </FilterBar>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!volumes?.length"
      icon="database"
      title="No volumes on this cluster"
      body="A volume is where a container's data outlives the container. Compose creates them on the first deploy; nothing here is deleted when a stack comes down."
    />

    <EmptyState
      v-else-if="!shown.length"
      icon="search"
      title="No volumes match"
      body="Nothing on this cluster matches the search and filter above."
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset('q', 'usage')">Clear filters</BaseButton>
      </template>
    </EmptyState>

    <DataTable v-else v-model:sort="sort" :columns="columns" :rows="shown" :row-key="(v) => v.name">
      <template #cell-name="{ row: v }">
        <div class="flex flex-wrap items-center gap-2">
          <span class="break-all">{{ v.name }}</span>
          <!-- The declared attachments, so the list shows each volume for what it is.
               Declared, never inferred: nothing here guesses from the name. -->
          <span
            v-if="sourced.has(v.name)"
            class="rounded-md px-1.5 py-0.5 text-xs font-medium"
            :style="{ background: 'var(--accent-soft)', color: 'var(--accent-text)' }"
            title="A volume source keeps this volume in sync from git — its contents are disposable copies of the repo"
          >
            sourced
          </span>
          <span
            v-if="backedUp.has(v.name)"
            class="rounded-md px-1.5 py-0.5 text-xs font-medium"
            :style="{ background: 'var(--success-soft)', color: 'var(--success)' }"
            title="An enabled backup job snapshots this volume to object storage"
          >
            backed up
          </span>
          <span
            v-if="certified.has(v.name)"
            class="rounded-md px-1.5 py-0.5 text-xs font-medium"
            :style="{ background: 'var(--surface-sunken)', color: 'var(--text-muted)' }"
            title="A certificate delivery keeps this volume's certificates and trust bundle current"
          >
            certificates
          </span>
        </div>
        <div class="subtle mt-0.5 font-mono text-xs font-normal">
          {{ v.driver }}<span v-if="v.size >= 0" class="md:hidden"> · {{ bytes(v.size) }}</span>
        </div>
      </template>

      <template #cell-used="{ row: v }">
        <span v-if="v.used_by?.length" class="muted text-xs">{{ v.used_by.join(', ') }}</span>
        <!-- Unused is amber, not red: an orphaned volume is very often the last copy of
             something, and the point of flagging it is "look at this", not "delete it". Only
             truly orphaned volumes get it — one Daffa keeps (sourced/backed up/system) is not
             orphaned even though nothing mounts it right now. -->
        <span
          v-else-if="isUnused(v)"
          class="rounded-md px-1.5 py-0.5 text-xs font-medium"
          :style="{ background: 'var(--warn-soft)', color: 'var(--warn)' }"
        >
          unused
        </span>
        <span
          v-else
          class="subtle text-xs"
          title="Nothing mounts this right now, but Daffa keeps it — a volume source, a backup job, or a deploy-time hook uses it."
        >
          not mounted
        </span>
      </template>

      <template #cell-size="{ row: v }">
        <template v-if="v.size >= 0">{{ bytes(v.size) }}</template>
        <span v-else class="subtle">—</span>
      </template>

      <template #cell-actions="{ row: v }">
        <BaseButton
          v-if="session.can(Cap.VolumesEdit)"
          intent="danger"
          size="xs"
          :loading="remove.isPending.value && remove.variables.value === v.name"
          :disabled="remove.isPending.value"
          @click="onRemove(v)"
        >
          Remove
        </BaseButton>
      </template>
    </DataTable>
  </div>
</template>
