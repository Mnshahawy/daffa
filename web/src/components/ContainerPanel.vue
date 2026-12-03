<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { daffa } from '@/lib/api'
import { streamLogs, type LogLine } from '@/lib/stream'
import { useSession } from '@/stores/session'
import { Cap } from '@/lib/caps'
import StatsPanel from '@/components/StatsPanel.vue'
import MetricPanel from '@/components/MetricPanel.vue'
import { Switch, Tabs, type Tab as PanelTab } from '@mnshahawy/daffa-console-ui'

// xterm is ~290 KB — most of this panel's weight, for a feature most visits never use.
// Loading it only when someone actually opens the Shell tab keeps the rest cheap.
const ExecTerminal = defineAsyncComponent(() => import('@/components/ExecTerminal.vue'))

/**
 * One container's working surface — stats, logs, shell — reusable anywhere a container
 * appears: the container page owns one, and a stack's Containers tab embeds one per
 * selected container.
 *
 * Stats first, deliberately. The question that opens a container is usually "what is it
 * DOING", and the answer to that is a graph; the log is where you go when the graph made
 * you suspicious.
 */
const props = defineProps<{
  env: string
  id: string
  /** Which machine the container is on — required on a multi-node swarm, absent otherwise. */
  node?: string
}>()

const session = useSession()

const tab = ref('stats')

// Deduplicated with any other query for the same container by key, so embedding this
// panel next to a header that also inspects costs one request, not two.
const { data: inspect } = useQuery({
  queryKey: ['container', () => props.env, () => props.id, () => props.node],
  queryFn: () => daffa.container(props.env, props.id, props.node),
  enabled: computed(() => !!props.env && !!props.id),
})

const name = computed(() => {
  const n = (inspect.value?.Name as string) ?? ''
  return n.replace(/^\//, '') || props.id.slice(0, 12)
})
const state = computed(
  () => ((inspect.value?.State as Record<string, unknown>)?.Status as string) ?? '',
)
const running = computed(() => state.value === 'running')
const image = computed(() => (inspect.value?.Config as Record<string, unknown>)?.Image as string)

// A shell is only meaningful in a running container, and only for someone allowed to open
// one. Rather than show a tab that errors when clicked, we don't show it.
//
// containers.exec, NOT containers.edit: the Docker socket runs as root, so a shell in a
// container is effectively root on the host. Someone trusted to restart a service is not
// thereby trusted with that.
const canExec = computed(() => running.value && session.can(Cap.ContainersExec))

// The Shell tab disappears the moment the container stops. Tabs falls back to the first tab
// when the open one is hidden — so standing on Shell when the container dies lands you on the
// stats, the front door, rather than on a strip with nothing selected and nothing below it.
const tabs = computed<PanelTab[]>(() => [
  { key: 'stats', label: 'Stats' },
  { key: 'logs', label: 'Logs' },
  { key: 'shell', label: 'Shell', hidden: !canExec.value },
])

// ── logs ──────────────────────────────────────────────────────────────────────
// A ring buffer: a chatty container would otherwise grow the DOM without bound until
// the tab dies. shallowRef because the lines are immutable — deep reactivity on 2000
// objects buys nothing and costs on every push.
const MAX_LINES = 2000
const lines = shallowRef<LogLine[]>([])
const follow = ref(true)
const logEl = ref<HTMLElement>()

let stop: (() => void) | undefined

watch(
  [() => props.env, () => props.id, () => props.node],
  ([env, cid, nodeID]) => {
    stop?.()
    lines.value = []
    if (!env || !cid) return

    stop = streamLogs(
      env,
      cid,
      {
        onMessage: (line) => {
          const next =
            lines.value.length >= MAX_LINES
              ? [...lines.value.slice(lines.value.length - MAX_LINES + 1), line]
              : [...lines.value, line]
          lines.value = next

          if (follow.value) {
            nextTick(() => {
              if (logEl.value) logEl.value.scrollTop = logEl.value.scrollHeight
            })
          }
        },
      },
      200,
      nodeID,
    )
  },
  { immediate: true },
)
onUnmounted(() => stop?.())

// Turning Follow back on, or opening the Logs tab (its panel is rebuilt each time), should land
// on the newest line — a follow switch that waits for the next line to move is one that looks
// broken on a quiet container.
function toBottom() {
  nextTick(() => {
    if (logEl.value) logEl.value.scrollTop = logEl.value.scrollHeight
  })
}
watch(tab, (t) => t === 'logs' && follow.value && toBottom())

// If the person scrolls up, stop yanking them back to the bottom — that fight is the
// most irritating thing a log viewer can do.
function onScroll() {
  const el = logEl.value
  if (!el) return
  follow.value = el.scrollHeight - el.scrollTop - el.clientHeight < 40
}
</script>

<template>
  <div>
    <p v-if="image" class="subtle mb-4 truncate font-mono text-xs">{{ image }}</p>

    <!-- unmount: every panel here holds something live — a stats stream, a shell session —
         that must stop when you leave it, not idle hidden. The log stream itself lives in this
         component, so the Logs panel loses nothing by being rebuilt. -->
    <Tabs v-model="tab" :tabs="tabs" label="Container" unmount>
      <!-- Stats: what it is doing now, and what it has been doing.
           The live panel streams from the daemon; the history comes from the sampler, and is
           keyed on the container's NAME rather than its id — a redeploy mints a new id, and a
           chart that resets every deploy is a chart that can never show you a slow leak. -->
      <template #stats>
        <StatsPanel :env="env" :container="id" :running="running" :node="node" />
        <div class="mt-8 border-t pt-6" :style="{ borderColor: 'var(--border)' }">
          <MetricPanel :container="name" />
        </div>
      </template>

      <template #logs>
        <div class="surface overflow-hidden rounded-[var(--radius-card)]">
          <div
            class="flex items-center justify-between border-b px-4 py-2"
            :style="{ borderColor: 'var(--border)' }"
          >
            <span class="text-sm font-medium">Logs</span>
            <!-- A switch, not a checkbox: it takes effect the moment you flip it. -->
            <Switch v-model="follow" label="Follow" @change="(on) => on && toBottom()" />
          </div>

          <div
            ref="logEl"
            class="h-[60vh] overflow-y-auto p-3 font-mono text-xs leading-relaxed"
            :style="{ background: 'var(--surface-sunken)' }"
            @scroll="onScroll"
          >
            <p v-if="!lines.length" class="muted">Waiting for output…</p>
            <!-- stderr is the half of the stream you came for. It is red, and it is the only red
                 on this panel — `appear` so a feed that is moving looks like it is moving. -->
            <div
              v-for="(line, i) in lines"
              :key="i"
              class="appear whitespace-pre-wrap break-all"
              :style="line.stream === 'stderr' ? { color: 'var(--danger)' } : undefined"
            >{{ line.text }}</div>
          </div>
        </div>
      </template>

      <!-- Shell. Keyed on the container so switching containers gets a fresh session
           rather than a terminal still attached to the last one. -->
      <template #shell>
        <ExecTerminal :key="id" :env="env" :container="id" :node="node" />
      </template>
    </Tabs>
  </div>
</template>
