<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { bytes, daffa, type Container, type ContainerAction } from '@/lib/api'

type ContainerStats = Awaited<ReturnType<typeof daffa.stats>>[number]
import { streamEvents } from '@/lib/stream'
import { toast } from '@mnshahawy/daffa-console-ui'
import { useSession } from '@/stores/session'
import { containerStatus, containerUptime } from '@/lib/status'
import { Cap } from '@/lib/caps'
import ContainerActions from '@/components/ContainerActions.vue'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  PageHeader,
  SearchInput,
  StatusPill,
  Switch,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qc = useQueryClient()

// The search lives in the URL, so a reload keeps it and a pasted link shows the same rows.
const qs = useQueryState({ q: query.string() })
const filter = qs.q

// Running containers by default. A swarm host keeps every task that ever exited, often many
// times more stopped containers than running ones, and listing one costs the daemon as much as
// listing a running one. They are a click away, and the choice is remembered per browser.
const STOPPED_KEY = 'daffa.containers.showStopped'
const showStopped = ref(readFlag(STOPPED_KEY))
watch(showStopped, (v) => writeFlag(STOPPED_KEY, v))

function readFlag(key: string): boolean {
  try {
    return localStorage.getItem(key) === '1'
  } catch {
    return false
  }
}
function writeFlag(key: string, v: boolean) {
  try {
    localStorage.setItem(key, v ? '1' : '0')
  } catch {
    // Private window or blocked storage: the toggle still works, it just is not remembered.
  }
}

const { data: containers, isLoading } = useQuery({
  queryKey: ['containers', () => session.envId, () => (showStopped.value ? 'all' : 'running')],
  // The signal matters: a refetch that supersedes this one cancels it, and the server stops
  // waiting on the daemon for it instead of leaving one more listing in flight.
  queryFn: ({ signal }) =>
    daffa.containers(session.envId, { signal, query: { all: showStopped.value } }),
  enabled: computed(() => !!session.envId),
})

// When a node's daemon did not answer, its rows are its last good listing. Say so, and when.
const snapshotAt = computed(() => {
  const stamps = (containers.value ?? []).map((c) => c.snapshot_at).filter((s): s is string => !!s)
  return stamps.length ? stamps.sort()[0] : undefined
})

// Stats for the RUNNING containers only, as periodic snapshots rather than N held-open streams —
// the difference between a dashboard that idles at nothing and one that pins a core by being
// left open on a second monitor.
//
// In rotating batches, one request at a time. This page used to ask for every running
// container every three seconds. The server refuses more than 100 ids in one snapshot, so on a
// host with 141 running containers every request was a 400 and the CPU and memory columns never
// filled; and below that cap, a 100-container snapshot takes the daemon ~14s, so a 3s interval
// stacks requests onto it — the same flood the container list itself was fixed for. So: a batch
// of BATCH ids, then the next batch, never two in flight; only containers the current search
// shows; paused while the tab is hidden; and each value stays on screen until its next sample.
const BATCH = 40
const PAUSE_MS = 2000

const sampleIds = computed(() =>
  groups.value.flatMap(([, items]) => items.filter((c) => c.state === 'running').map((c) => c.id)),
)

const statsById = shallowRef(new Map<string, ContainerStats>())

let sampling = true
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

async function sampleLoop() {
  let cursor = 0
  while (sampling) {
    const env = session.envId
    const ids = sampleIds.value
    if (!env || !ids.length || document.hidden) {
      await sleep(PAUSE_MS)
      continue
    }
    if (cursor >= ids.length) cursor = 0
    const batch = ids.slice(cursor, cursor + BATCH)
    cursor += BATCH
    try {
      const res = await daffa.stats(env, batch)
      if (!sampling || env !== session.envId) continue
      const next = new Map(statsById.value)
      for (const st of res ?? []) next.set(st.id, st)
      statsById.value = next
    } catch {
      // A missed sample leaves the last numbers on screen; the next batch tries again.
    }
    await sleep(PAUSE_MS)
  }
}
onMounted(() => void sampleLoop())
onUnmounted(() => {
  sampling = false
})
watch(
  () => session.envId,
  () => (statsById.value = new Map()),
)

// Docker tells us what changed; we invalidate rather than poll. A list that refreshes on a
// timer is either stale or wasteful, and usually both.
//
// But not once per event. A deploy produces dozens of container events a second, and each one
// used to be a full refetch. Events are coalesced: the first schedules one refresh a moment
// later, and everything arriving before it fires folds into that refresh. Not a debounce that
// restarts its timer on every event: during a long deploy the events never pause, and the list
// would never refresh at all. Only container events count; an image pull or a new network does
// not change this list.
const REFRESH_DELAY = 1500
let stop: (() => void) | undefined
let pending: ReturnType<typeof setTimeout> | undefined

function refreshSoon() {
  if (pending) return
  pending = setTimeout(() => {
    pending = undefined
    void qc.invalidateQueries({ queryKey: ['containers'] })
  }, REFRESH_DELAY)
}

function teardown() {
  stop?.()
  stop = undefined
  clearTimeout(pending)
  pending = undefined
}

watch(
  () => session.envId,
  (env) => {
    teardown()
    if (!env) return
    stop = streamEvents(env, {
      onMessage: (e) => {
        if (e.type === 'container') refreshSoon()
      },
    })
  },
  { immediate: true },
)
onUnmounted(teardown)

// Group by compose project, so a stack reads as a stack rather than as scattered containers.
const groups = computed(() => {
  const q = filter.value.toLowerCase()
  const matched = (containers.value ?? []).filter(
    (c) =>
      !q ||
      c.name.toLowerCase().includes(q) ||
      c.image.toLowerCase().includes(q) ||
      c.project.toLowerCase().includes(q),
  )

  const byProject = new Map<string, Container[]>()
  for (const c of matched) {
    const key = c.project || ''
    if (!byProject.has(key)) byProject.set(key, [])
    byProject.get(key)!.push(c)
  }
  // Ungrouped containers sort last: named stacks are what people look for first.
  return [...byProject.entries()].sort(([a], [b]) =>
    a === '' ? 1 : b === '' ? -1 : a.localeCompare(b),
  )
})

// How many rows are actually on screen. The header used to show the unfiltered total while the
// table showed one row, which is a header describing a page you are not looking at.
const shownCount = computed(() => groups.value.reduce((n, [, items]) => n + items.length, 0))

// Past tense, for the toast. The one the operator just clicked, confirmed.
const acted: Record<ContainerAction, string> = {
  start: 'started',
  stop: 'stopped',
  restart: 'restarted',
  pause: 'paused',
  unpause: 'resumed',
  kill: 'killed',
  remove: 'removed',
}

async function act(c: Container, action: ContainerAction) {
  try {
    await daffa.action(session.envId, c.id, action, action === 'remove')
    toast.ok(`${c.name} ${acted[action]}.`)
  } catch (e) {
    toast.err(e, `Could not ${action} ${c.name}.`)
  }
  await qc.invalidateQueries({ queryKey: ['containers'] })
}

// Fixed widths, declared once and identical for every project. Each project is its own table,
// and with automatic layout each sized its columns to its own contents — so one project's CPU
// column landed somewhere else from the next one's, and the eye could not run down a column
// that did not stay still.
const columns = defineColumns([
  { key: 'status', label: 'Status', width: '9.5rem' },
  { key: 'name', label: 'Container', width: 'stretch' },
  { key: 'cpu', label: 'CPU', align: 'end', width: '5rem', hideBelow: 'md' },
  { key: 'memory', label: 'Memory', align: 'end', width: '6rem', hideBelow: 'md' },
  { key: 'ports', label: 'Ports', width: '13rem', hideBelow: 'lg', mono: true },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const containerTo = (c: Container) => ({
  name: 'container',
  params: { id: c.id },
  query: c.node_id ? { node: c.node_id } : {},
})

// A container started from an image id rather than a tag reports the full 71-character digest
// as its image, which wrapped across the row and said nothing a person can use. The short id is
// what `docker images` shows and what the Images page searches by.
function imageLabel(image: string): string {
  return image.startsWith('sha256:') ? image.slice(7, 19) : image
}

// Docker reports a published port once per address family, so a plainly-bound 8080 arrives
// twice and used to render as "8080→8080 8080→8080". Nobody has two of that port; they have
// one port on two stacks. Collapse them.
function ports(c: Container): string {
  const seen = new Set<string>()
  for (const p of c.ports ?? []) {
    if (p.public) seen.add(`${p.public}→${p.private}`)
  }
  return [...seen].join('  ')
}
</script>

<template>
  <div>
    <PageHeader
      title="Containers"
      :count="
        containers
          ? filter
            ? `${shownCount} of ${containers.length}`
            : containers.length
          : undefined
      "
    />

    <FilterBar :active="!!filter" @clear="qs.$reset()">
      <template #search>
        <SearchInput v-model="filter" placeholder="Name, image, or project…" />
      </template>
      <Switch v-model="showStopped" label="Show stopped" />
    </FilterBar>

    <!-- Not an error toast, and not instead of the list: the rows below are still the best
         answer there is, they are just old. (This used to sit in the same v-if chain as the
         list, so the notice that said "some rows are old" hid every row.) -->
    <p v-if="snapshotAt" class="muted mb-4 text-sm">
      The Docker daemon is not answering. Some rows are from its last listing, taken at
      {{ new Date(snapshotAt).toLocaleTimeString() }}.
    </p>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!containers?.length"
      icon="box"
      title="Nothing is running on this cluster"
      :body="
        showStopped
          ? 'Containers show up here the moment they exist, whether Daffa deployed them or not. Deploy a stack, or start something on the host directly.'
          : 'Nothing is running. Turn on Show stopped to see containers that have exited, or deploy a stack.'
      "
    />

    <!-- A filter that matches nothing rendered a blank page, which reads as a broken list rather
         than as an empty result. -->
    <EmptyState
      v-else-if="!shownCount"
      icon="search"
      title="No containers match"
      :body="`Nothing here has “${filter}” in its name, image, or project.`"
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset()">Clear the search</BaseButton>
      </template>
    </EmptyState>

    <div v-else class="space-y-6">
      <section v-for="[project, items] in groups" :key="project">
        <h2 v-if="project" class="eyebrow mb-2">{{ project }}</h2>

        <DataTable :columns="columns" :rows="items" :row-key="(c) => c.id" :row-to="containerTo">
          <!-- One status component, everywhere. Running is green — which sounds obvious until
               you notice Dokploy renders a running container as a solid BLACK badge. -->
          <template #cell-status="{ row: c }">
            <StatusPill :status="containerStatus(c.state, c.status)" />
            <div v-if="containerUptime(c.status)" class="subtle mt-1 text-xs">
              up {{ containerUptime(c.status) }}
            </div>
          </template>

          <template #cell-name="{ row: c }">
            {{ c.service || c.name }}
            <div class="subtle mt-0.5 truncate font-mono text-xs font-normal" :title="c.image">
              {{ imageLabel(c.image) }}
            </div>
          </template>

          <template #cell-cpu="{ row: c }">
            <template v-if="statsById.get(c.id)">{{ statsById.get(c.id)!.cpu.toFixed(1) }}%</template>
            <span v-else class="subtle">—</span>
          </template>

          <template #cell-memory="{ row: c }">
            <template v-if="statsById.get(c.id)">{{ bytes(statsById.get(c.id)!.memory) }}</template>
            <span v-else class="subtle">—</span>
          </template>

          <template #cell-ports="{ row: c }">
            <span :class="!ports(c) && 'subtle'">{{ ports(c) || '—' }}</span>
          </template>

          <template #cell-actions="{ row: c }">
            <ContainerActions
              :state="c.state"
              :name="c.service || c.name"
              :disabled="!session.can(Cap.ContainersEdit)"
              @action="(a) => act(c, a)"
            />
          </template>
        </DataTable>
      </section>
    </div>
  </div>
</template>
