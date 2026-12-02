<script setup lang="ts">
import { computed } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { bytes, daffa, type Image } from '@/lib/api'
import { useSession } from '@/stores/session'
import { confirm } from '@mnshahawy/daffa-console-ui'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  PageHeader,
  QuickFilters,
  SearchInput,
  defineColumns,
  query,
  toast,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'
import PruneButton from '@/components/PruneButton.vue'
import { Cap } from '@/lib/caps'

const session = useSession()
const qc = useQueryClient()

// Filters and sort live in the URL: "the unused ones, biggest first" is the view people come
// here for, and it should survive a reload and a pasted link.
const qs = useQueryState({
  q: query.string(),
  usage: query.oneOf(['all', 'unused', 'in-use'] as const, 'all'),
  sort: query.oneOf(['size', 'name'] as const, 'size'),
  dir: query.oneOf(['desc', 'asc'] as const, 'desc'),
})
const filter = qs.q

const { data: images, isLoading } = useQuery({
  queryKey: ['images', () => session.envId],
  queryFn: () => daffa.images(session.envId),
  enabled: computed(() => !!session.envId),
})

// Match on the tag and on the id, because "which one is sha256:3f26…?" is a question you
// ask about an untagged image precisely when you cannot search for it by name.
const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const usage = qs.usage.value
  const rows = (images.value ?? []).filter(
    (i) =>
      (usage === 'all' || (usage === 'unused' ? !i.in_use : i.in_use)) &&
      (!q ||
        i.id.toLowerCase().includes(q) ||
        (i.tags ?? []).some((t) => t.toLowerCase().includes(q)) ||
        (i.dangling && '<untagged>'.includes(q))),
  )
  const dir = qs.dir.value === 'asc' ? 1 : -1
  return [...rows].sort((a, b) =>
    qs.sort.value === 'name' ? dir * label(a).localeCompare(label(b)) : dir * (a.size - b.size),
  )
})

const counts = computed(() => {
  const all = images.value ?? []
  const used = all.filter((i) => i.in_use).length
  return { all: all.length, used, unused: all.length - used }
})

const sort = computed({
  get: () => ({ key: qs.sort.value, dir: qs.dir.value }),
  set: (v) => {
    qs.sort.value = v.key as 'size' | 'name'
    qs.dir.value = v.dir
  },
})

// Size is the reason anybody opens this page: right-aligned with tabular figures so the big
// ones stand out down the column rather than having to be read one by one.
const columns = defineColumns([
  { key: 'name', label: 'Image', width: 'stretch', sortable: true, primary: true },
  { key: 'usage', label: 'Usage', width: '7rem' },
  { key: 'size', label: 'Size', align: 'end', width: '7rem', sortable: true, hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const remove = useMutation({
  mutationFn: ({ id, force }: { id: string; force: boolean }) =>
    daffa.removeImage(session.envId, id, force),
  onSuccess: () => toast.ok('Image removed.'),
  onError: (e) => toast.err(e, 'Could not remove the image.'),
  onSettled: () => qc.invalidateQueries({ queryKey: ['images'] }),
})

const reclaimable = computed(() =>
  (images.value ?? []).filter((i) => !i.in_use).reduce((sum, i) => sum + i.size, 0),
)

function label(img: Image): string {
  if (img.dangling) return '<untagged>'
  return img.tags?.[0] ?? img.id.slice(7, 19)
}

async function onRemove(img: Image) {
  // An image in use is pinned by a container (running OR stopped). Forcing it is a
  // choice someone should make deliberately, not discover — so the force flag is the
  // checkbox in the dialog, ticked, rather than something the click quietly implies.
  const ok = await confirm({
    title: `Remove ${label(img)}?`,
    body: img.in_use
      ? 'A container is still using this image. Removing it untags the image and deletes its layers; the containers built on it keep running, but nothing can be recreated or rolled back from it without pulling again.'
      : 'The image and its layers go. Anything that needs it again will have to pull it from the registry.',
    confirmLabel: 'Remove',
    intent: 'danger',
    checkbox: img.in_use
      ? {
          label: 'Force removal',
          hint: 'Docker refuses to remove an image a container depends on unless you insist.',
          default: true,
        }
      : undefined,
  })
  if (!ok) return

  remove.mutate({ id: img.id, force: img.in_use && ok.checked })
}
</script>

<template>
  <div>
    <PageHeader
      title="Images"
      :count="images ? (shown.length !== images.length ? `${shown.length} of ${images.length}` : images.length) : undefined"
      :description="images ? `${bytes(reclaimable)} of this is not in use by any container.` : undefined"
    >
      <template #actions>
        <PruneButton target="images" label="Prune dangling" />
      </template>
    </PageHeader>

    <FilterBar v-if="images?.length" :active="!qs.$isDefault('q', 'usage')" @clear="qs.$reset('q', 'usage')">
      <template #search>
        <SearchInput v-model="filter" placeholder="Tag or id…" />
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
      v-else-if="!images?.length"
      icon="archive"
      title="No images on this cluster"
      body="An image is the filesystem a container runs from. They arrive when you pull one or deploy a stack, and they stay on the host until something removes them."
    />

    <EmptyState
      v-else-if="!shown.length"
      icon="search"
      title="No images match"
      body="Nothing on this cluster matches the search and filter above."
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset('q', 'usage')">Clear filters</BaseButton>
      </template>
    </EmptyState>

    <DataTable
      v-else
      v-model:sort="sort"
      :columns="columns"
      :rows="shown"
      :row-key="(i) => i.id"
    >
      <template #cell-name="{ row: img }">
        <span class="break-all" :class="img.dangling && 'muted font-normal italic'">{{ label(img) }}</span>
        <!-- Size is why anybody opens this page, so when its column is hidden it moves into the
             identity cell rather than off the screen. -->
        <div class="subtle mt-0.5 font-mono text-xs font-normal">
          {{ img.id.slice(7, 19) }}<span class="md:hidden"> · {{ bytes(img.size) }}</span>
        </div>
      </template>

      <template #cell-usage="{ row: img }">
        <span
          v-if="img.in_use"
          class="rounded-md px-1.5 py-0.5 text-xs font-medium"
          :style="{ background: 'var(--success-soft)', color: 'var(--success)' }"
        >
          in use
        </span>
        <span v-else class="subtle text-xs">unused</span>
      </template>

      <template #cell-size="{ row: img }">{{ bytes(img.size) }}</template>

      <template #cell-actions="{ row: img }">
        <!-- Removing an image destroys layers. Red, and the only red on the row. -->
        <BaseButton
          v-if="session.can(Cap.ImagesEdit)"
          intent="danger"
          size="xs"
          :loading="remove.isPending.value && remove.variables.value?.id === img.id"
          :disabled="remove.isPending.value"
          @click="onRemove(img)"
        >
          Remove
        </BaseButton>
      </template>
    </DataTable>
  </div>
</template>
