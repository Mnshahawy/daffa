<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type Alert, type Monitor, type MonitorAction } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import { type Status } from '@/lib/status'
import {
  AppIcon,
  BaseButton,
  ComboBox,
  DataTable,
  EmptyState,
  Select,
  StatusPill,
  Switch,
  confirm,
  defineColumns,
  toast,
} from '@mnshahawy/daffa-console-ui'
import MonitorActionsEditor from '@/components/MonitorActionsEditor.vue'

const session = useSession()
const qc = useQueryClient()

const canEdit = computed(() => session.canAnywhere(Cap.MonitorsEdit))
// Sampling and retention are one setting for the whole fleet, so changing them takes the
// capability EVERYWHERE, not on the host you happen to have selected.
const canEditFleet = computed(() => session.can(Cap.MonitorsEdit, ''))

const {
  data: monitors,
  isLoading: monitorsLoading,
  error: monitorsError,
  refetch: refetchMonitors,
} = useQuery({ queryKey: ['monitors'], queryFn: daffa.monitors })

const alertColumns = defineColumns([
  { key: 'state', label: 'State', width: '8rem' },
  { key: 'service', label: 'Service', width: 'stretch', primary: true },
  { key: 'monitor', label: 'Monitor', width: '12rem', hideBelow: 'md' },
  { key: 'value', label: 'Value', align: 'end', width: '7rem', mono: true },
  { key: 'since', label: 'Since', align: 'end', width: '7rem', hideBelow: 'sm' },
])

const ruleColumns = defineColumns([
  { key: 'state', label: 'State', width: '9rem' },
  { key: 'rule', label: 'Rule', width: 'stretch', primary: true },
  // Hidden on phones without loss: the sentence already ends "on <cluster>".
  { key: 'cluster', label: 'Cluster', width: '9rem', hideBelow: 'md' },
  { key: 'on', label: 'Enabled', width: '5.5rem', hideBelow: 'sm' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const recoveredColumns = defineColumns([
  { key: 'state', label: 'State', width: '8rem' },
  { key: 'service', label: 'Service', width: '16rem', primary: true },
  { key: 'why', label: 'Why it cleared', width: 'stretch' },
  { key: 'when', label: 'Recovered', align: 'end', width: '7rem', hideBelow: 'sm' },
])

// Turning a rule off for the night used to mean Edit, find the checkbox at the bottom of the
// form, untick, Save — four steps for one bit, through a form that also held every other field
// of the rule. It takes effect the moment it is flipped, so it is a switch on the row.
const toggling = ref<string | null>(null)
function canEditRule(m: Monitor): boolean {
  return session.can(Cap.MonitorsEdit, m.env_id)
}
async function setEnabled(m: Monitor, enabled: boolean) {
  toggling.value = m.id
  try {
    await daffa.updateMonitor(m.id, { ...m, enabled })
    await qc.invalidateQueries({ queryKey: ['monitors'] })
    toast.ok(enabled ? `${m.name} is watching again.` : `${m.name} is off. Nothing fires until you turn it back on.`)
  } catch (e) {
    toast.err(e, 'Could not change the monitor.')
  } finally {
    toggling.value = null
  }
}

// The editor sits under the list. Edit on a rule near the top of a long list opened it below the
// fold, so the click looked like it did nothing; bring it into view and put the cursor in Name.
const editorEl = ref<HTMLElement>()
async function revealEditor() {
  await nextTick()
  editorEl.value?.scrollIntoView({ block: 'start', behavior: 'smooth' })
  editorEl.value?.querySelector<HTMLInputElement>('#m-name')?.focus({ preventScroll: true })
}
const { data: alerts } = useQuery({
  queryKey: ['alerts'],
  queryFn: daffa.alerts,
  refetchInterval: 30_000,
})
const { data: config } = useQuery({ queryKey: ['monitor-config'], queryFn: daffa.monitorConfig })
const { data: envs } = useQuery({
  queryKey: ['environments'],
  queryFn: daffa.environments,
})

const busy = ref(false)

// ── sampling and retention ────────────────────────────────────────────────────

// The three numbers a person can choose, and ONLY those. updated_at belongs to the server, which
// stamps it — sending one back was how this form spent its life failing on every save: an empty
// string is not a timestamp, and the request never got past decoding.
const form = ref({ enabled: true, interval_secs: 30, retention_days: 7 })
const loaded = ref(false)
const _seed = computed(() => {
  if (!loaded.value && config.value) {
    const { enabled, interval_secs, retention_days } = config.value.settings
    form.value = { enabled, interval_secs, retention_days }
    loaded.value = true
  }
  return null
})

// The floor comes from the server, which is the thing that enforces it — a second copy here would
// be a second place to forget. The fallback only covers the moment before the config has landed.
const minInterval = computed(() => config.value?.min_interval ?? 30)
const tooFast = computed(() => form.value.interval_secs < minInterval.value)

async function saveConfig() {
  busy.value = true
  try {
    await daffa.saveMonitorConfig(form.value)
    await qc.invalidateQueries({ queryKey: ['monitor-config'] })
    toast.ok('Sampling settings saved.')
  } catch (e) {
    toast.err(e, 'Could not save.')
  } finally {
    busy.value = false
  }
}

// ── the rules ─────────────────────────────────────────────────────────────────

const blank = {
  name: '',
  enabled: true,
  metric: 'mem_pct',
  op: '>',
  threshold: 70,
  duration_secs: 600,
  env_id: '',
  stack: '',
  container: '',
  actions: [] as MonitorAction[],
  action_cooldown_secs: 900,
}
const draft = ref({ ...blank, actions: [] as MonitorAction[] })
const editing = ref<string | null>(null)

// ── target suggestions (stack / container comboboxes) ─────────────────────────
// The Stack and Container targets are name filters ("" = any). These feed a ComboBox so an
// operator can pick from what exists without losing the ability to type a name that is not running
// yet (a stopped container, a not-yet-deployed stack, an "Every cluster" rule). Declared after draft:
// vue-query reads the reactive key/enabled during setup, so draft must already exist.
const { data: stacks } = useQuery({ queryKey: ['stacks'], queryFn: daffa.stacks })

// Containers are listed per host, and the endpoint needs containers.view on it — so the query is
// gated on both a chosen host and the capability. That also means "Every cluster" fetches nothing (no
// single host to enumerate) and the operator simply types the name there.
const { data: containers } = useQuery({
  queryKey: ['monitor-containers', () => draft.value.env_id],
  queryFn: ({ signal }) =>
    daffa.containers(draft.value.env_id, { signal, query: { all: true } }),
  enabled: computed(() => !!draft.value.env_id && session.can(Cap.ContainersView, draft.value.env_id)),
})

// Stack names for the chosen host (all hosts when fleet-wide), de-duped.
const stackOptions = computed(() => {
  const list = stacks.value ?? []
  const scoped = draft.value.env_id ? list.filter((s) => s.env_id === draft.value.env_id) : list
  return [...new Set(scoped.map((s) => s.name))].sort()
})

// The target below the stack is the SERVICE, not a single container — a monitor watches "the api
// service", and its replicas come and go. So the options are service names (`c.service`), narrowed
// to the chosen stack; a standalone container with no service is offered by its own name, which is
// exactly the identity the evaluator keys on (COALESCE(service, container_name)).
const serviceOptions = computed(() => {
  const list = containers.value ?? []
  const stack = draft.value.stack
  const scoped = stack ? list.filter((c) => c.project === stack) : list
  return [...new Set(scoped.map((c) => c.service || c.name))].sort()
})

// ── what a rule is written in, versus what it is stored in ────────────────────
//
// A rule is stored in exactly one unit per metric: percent, or BYTES, or cores. Nobody types
// bytes. So the editor is written in the units a person thinks in — GB, MB, vCPU — and these
// three refs are the translation.
//
// They are deliberately NOT part of `draft`: the number in the box and the number on the wire
// are different quantities, and keeping them in one field is how "512" becomes 512 bytes, or how
// switching MB to GB silently multiplies somebody's threshold by 1024.

type Resource = 'mem' | 'cpu'
type Unit = '%' | 'MB' | 'GB' | 'vCPU'

const MB = 1024 ** 2
const GB = 1024 ** 3

const resource = ref<Resource>('mem')
const unit = ref<Unit>('%')
const amount = ref(70)

const unitsFor: Record<Resource, Unit[]> = {
  mem: ['%', 'MB', 'GB'],
  cpu: ['%', 'vCPU'],
}

/** A sensible line to draw, per unit, so a switch never leaves a nonsense number in the box. */
const defaults: Record<Unit, number> = { '%': 70, MB: 512, GB: 1, vCPU: 1 }

const isBytes = (u: Unit) => u === 'MB' || u === 'GB'
const round2 = (v: number) => Math.round(v * 100) / 100

/** Which metric the (resource, unit) pair means on the wire. */
const metric = computed<string>(() => {
  if (resource.value === 'cpu') return unit.value === '%' ? 'cpu_pct' : 'cpu_cores'
  return unit.value === '%' ? 'mem_pct' : 'mem_bytes'
})

/** The threshold in the unit the server stores — percent, bytes, or cores. */
const threshold = computed(() => {
  if (unit.value === 'MB') return Math.round(amount.value * MB)
  if (unit.value === 'GB') return Math.round(amount.value * GB)
  return amount.value
})

/** The rule as it would be saved. The sentence reads from this, so it describes what you are
 *  about to create rather than what you started from. */
const pending = computed(() => ({
  ...draft.value,
  metric: metric.value,
  threshold: threshold.value,
}))

function pickResource(r: Resource) {
  if (r === resource.value) return
  const wasPercent = unit.value === '%'
  resource.value = r
  // Carry the KIND of rule across. Someone moving a "> 2 GB" memory rule to CPU means "> n vCPU";
  // dropping them back onto a percentage would quietly undo the decision they just made.
  pickUnit(wasPercent ? '%' : r === 'cpu' ? 'vCPU' : 'GB')
}

function pickUnit(u: Unit) {
  if (u === unit.value) return
  // MB → GB is the same quantity said differently, so the number comes with it. Every other move
  // crosses into a different kind of quantity, where the old number means nothing: 70 percent is
  // not 70 GB, and carrying it over would be a nasty little surprise.
  if (isBytes(u) && isBytes(unit.value)) {
    amount.value = u === 'GB' ? round2(amount.value / 1024) : Math.round(amount.value * 1024)
  } else {
    amount.value = defaults[u]
  }
  unit.value = u
}

/** The reverse translation: a stored rule, back into the units it was written in. */
function decompose(m: Monitor) {
  resource.value = m.metric.startsWith('cpu') ? 'cpu' : 'mem'

  // Assigned directly, NOT through pickUnit — that one converts and re-defaults, which is what
  // you want when a person changes their mind and exactly what you do not want when loading a
  // rule that already exists.
  if (m.metric === 'mem_bytes') {
    // Say it back in the unit it was typed in. GB when GB can say it EXACTLY — 1.5 GB comes back
    // as 1.5 GB, not as 1536 MB — and MB otherwise, which is the finer of the two and so the
    // likelier to be exact. Exactness is the constraint that matters: renaming a monitor must
    // not quietly move its threshold, and it can only do that if the number the box shows
    // multiplies back to the number that was stored.
    const exact = (u: number) => round2(m.threshold / u) * u === m.threshold
    const gb = m.threshold >= GB && exact(GB)
    unit.value = gb ? 'GB' : 'MB'
    amount.value = round2(m.threshold / (gb ? GB : MB))
  } else if (m.metric === 'cpu_cores') {
    unit.value = 'vCPU'
    amount.value = round2(m.threshold)
  } else {
    unit.value = '%'
    amount.value = m.threshold
  }
}

function edit(m: Monitor) {
  editing.value = m.id
  // A copy of each action: the editor mutates them in place, and Cancel must leave the list alone.
  draft.value = { ...m, actions: (m.actions ?? []).map((a) => ({ ...a })) }
  decompose(m)
  void revealEditor()
}

function reset() {
  editing.value = null
  draft.value = { ...blank, actions: [] }
  resource.value = 'mem'
  unit.value = '%'
  amount.value = 70
}

async function save() {
  busy.value = true
  try {
    const rule = pending.value
    if (editing.value) await daffa.updateMonitor(editing.value, rule)
    else await daffa.createMonitor(rule)
    await qc.invalidateQueries({ queryKey: ['monitors'] })
    reset()
    toast.ok('Monitor saved.')
  } catch (e) {
    toast.err(e, 'Could not save the monitor.')
  } finally {
    busy.value = false
  }
}

async function remove(m: Monitor) {
  const ok = await confirm({
    title: `Delete the monitor ${m.name}?`,
    body: 'Its alert history goes with it — including the record of every time it fired and recovered. Nothing will watch this condition afterwards, and nobody will be emailed about it.',
    confirmLabel: 'Delete',
    intent: 'danger',
  })
  if (!ok) return
  busy.value = true
  try {
    await daffa.deleteMonitor(m.id)
    await qc.invalidateQueries({ queryKey: ['monitors'] })
    await qc.invalidateQueries({ queryKey: ['alerts'] })
    toast.ok('Monitor deleted.')
  } catch (e) {
    toast.err(e, 'Could not delete.')
  } finally {
    busy.value = false
  }
}

// ── how a rule reads ──────────────────────────────────────────────────────────

const durations = [
  { value: 60, label: '1 minute' },
  { value: 300, label: '5 minutes' },
  { value: 600, label: '10 minutes' },
  { value: 1800, label: '30 minutes' },
  { value: 3600, label: '1 hour' },
]

function metricLabel(metric: string): string {
  return metric.startsWith('cpu') ? 'CPU' : 'Memory'
}

/**
 * A number in the unit its metric is actually in. A rule that reads "above 2147483648" is one
 * somebody has to do arithmetic on at 3am, and "above 1.5" is one they have to guess at — the
 * CPU rule two lines up is measured in percent.
 */
function inUnits(metric: string, v: number): string {
  if (metric === 'mem_bytes') return bytes(v)
  if (metric === 'cpu_cores') return `${round2(v)} vCPU`
  return `${round2(v)}%`
}

function envName(id: string): string {
  if (!id) return 'every cluster'
  return envs.value?.find((e) => e.id === id)?.name ?? id
}

/** The rule, as a sentence. It is the only reliable way to know you typed what you meant. */
function sentence(m: Monitor | typeof blank): string {
  const dir = m.op === '>' ? 'stays above' : 'stays below'
  const dur = durations.find((d) => d.value === m.duration_secs)?.label ?? `${m.duration_secs}s`
  const where = [
    m.container ? `service ${m.container}` : '',
    m.stack ? `stack ${m.stack}` : '',
    `on ${envName(m.env_id)}`,
  ]
    .filter(Boolean)
    .join(', ')
  const then = m.actions?.length ? ` Then: ${m.actions.map((a) => a.kind).join(', then ')}.` : ''
  return `Alert when ${metricLabel(m.metric)} ${dir} ${inUnits(m.metric, m.threshold)} for ${dur} — ${where}.${then}`
}

function fmtValue(a: Alert, m?: Monitor): string {
  return inUnits(m?.metric ?? 'mem_pct', a.value)
}

function monitorFor(a: Alert): Monitor | undefined {
  return monitors.value?.find((m) => m.id === a.monitor_id)
}

function bytes(v: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  // Unary + drops a trailing zero, so a threshold reads "512 MB" rather than "512.0 MB" — while
  // 1.5 GB is still 1.5 GB.
  return `${i === 0 ? v.toFixed(0) : +v.toFixed(1)} ${units[i]}`
}

function ago(iso: string): string {
  const secs = (Date.now() - new Date(iso).getTime()) / 1000
  if (secs < 90) return 'just now'
  if (secs < 3600) return `${Math.round(secs / 60)}m ago`
  if (secs < 86400) return `${Math.round(secs / 3600)}h ago`
  return `${Math.round(secs / 86400)}d ago`
}

const firing = computed(() => alerts.value?.filter((a) => a.state === 'firing') ?? [])
const recent = computed(() => alerts.value?.filter((a) => a.state !== 'firing').slice(0, 10) ?? [])

/**
 * A monitor's own state. A rule that is currently firing is the only thing on this page worth
 * interrupting for, so it says so on the rule itself and not only in the table above — and it
 * pulses, because it is happening right now.
 */
function monitorState(m: Monitor): Status {
  if (!m.enabled) return { tone: 'neutral', label: 'Disabled' }
  const hits = firing.value.filter((a) => a.monitor_id === m.id)
  if (hits.length)
    return {
      tone: 'danger',
      label: 'Firing',
      live: true,
      detail: hits.length === 1 ? hits[0].container_name : `${hits.length} containers`,
    }
  return { tone: 'success', label: 'OK' }
}

const firingStatus: Status = { tone: 'danger', label: 'Firing', live: true }
const recoveredStatus: Status = { tone: 'success', label: 'Recovered' }
</script>

<template>
  <div>
    <span hidden>{{ _seed }}</span>

    <div class="mb-5">
      <h2 class="text-base font-semibold">Resource monitors</h2>
      <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
        Alert when a container stays over the line — not when it merely touches it.
      </p>
    </div>

    <!-- Firing first. It is the only thing on this page that might need doing right now. -->
    <section
      v-if="firing.length"
      class="surface mb-5 overflow-hidden rounded-[var(--radius-card)]"
      :style="{ borderColor: 'var(--danger)' }"
    >
      <h3
        class="eyebrow border-b px-4 py-2.5"
        :style="{ borderColor: 'var(--border)', color: 'var(--danger)' }"
      >
        Firing
      </h3>

      <DataTable plain :columns="alertColumns" :rows="firing" :row-key="(a) => a.id">
        <template #cell-state><StatusPill :status="firingStatus" /></template>
        <template #cell-service="{ row: a }">
          {{ a.container_name }}
          <span v-if="a.stack" class="subtle text-xs font-normal"> · {{ a.stack }}</span>
          <ul v-if="a.actions?.length" class="mt-1 space-y-0.5 text-xs font-normal">
            <li v-for="(r, i) in a.actions" :key="i" :title="r.detail" class="truncate">
              <span :style="{ color: r.ok ? 'var(--success)' : 'var(--danger)' }">{{ r.kind }}</span>
              <span class="subtle"> — {{ r.detail.split('\n')[0] }}</span>
            </li>
          </ul>
        </template>
        <template #cell-monitor="{ row: a }">{{ a.monitor_name }}</template>
        <template #cell-value="{ row: a }">
          <span class="font-medium">{{ fmtValue(a, monitorFor(a)) }}</span>
        </template>
        <template #cell-since="{ row: a }">
          <time class="subtle text-xs" :datetime="a.started_at" :title="new Date(a.started_at).toLocaleString()">
            {{ ago(a.started_at) }}
          </time>
        </template>
      </DataTable>
    </section>

    <!-- ── the rules ─────────────────────────────────────────────────────────── -->
    <section class="surface mb-5 rounded-[var(--radius-card)] p-5">
      <h3 class="text-sm font-semibold">Monitors</h3>
      <p class="muted mb-4 mt-1 max-w-[70ch] text-sm leading-relaxed">
        A monitor fires when the condition holds for the <em>whole</em> window — a single sample
        back under the threshold resets the clock. Who gets emailed is set under
        <RouterLink to="/settings/notifications" class="transition hover:text-[var(--accent-text)]">
          Notifications
        </RouterLink>
        , on the <em>Resource monitor fired</em> event.
      </p>

      <EmptyState
        v-if="!monitorsLoading && !monitorsError && !monitors?.length"
        icon="gauge"
        title="No monitors yet"
        body="A monitor watches CPU or memory for a container and emails you when it stays over the line for a whole window — the difference between a spike, which is normal, and a leak, which is not."
      />

      <DataTable
        v-else
        :columns="ruleColumns"
        :rows="monitors ?? []"
        :row-key="(m) => m.id"
        :loading="monitorsLoading"
        :error="monitorsError ? 'Could not load the monitors.' : undefined"
        :skeleton-rows="3"
        :current="editing"
        :row-class="(m) => (!m.enabled && editing !== m.id ? 'opacity-60' : undefined)"
        @retry="refetchMonitors()"
      >
        <template #cell-state="{ row: m }"><StatusPill :status="monitorState(m)" /></template>

        <template #cell-rule="{ row: m }">
          {{ m.name }}
          <div class="subtle mt-0.5 text-xs font-normal leading-snug">{{ sentence(m) }}</div>
        </template>

        <template #cell-cluster="{ row: m }">
          <span
            class="subtle inline-block whitespace-nowrap rounded-md border px-1.5 py-0.5 font-mono text-[10px]"
            :style="{ borderColor: 'var(--border)' }"
          >
            {{ envName(m.env_id) }}
          </span>
        </template>

        <template #cell-on="{ row: m }">
          <Switch
            :model-value="m.enabled"
            :aria-label="`${m.name} enabled`"
            :disabled="!canEditRule(m) || toggling === m.id"
            @change="(v) => setEnabled(m, v)"
          />
        </template>

        <template #cell-actions="{ row: m }">
          <div v-if="canEditRule(m)" class="flex items-center justify-end gap-1">
            <BaseButton intent="secondary" size="xs" @click="edit(m)">
              <AppIcon name="pencil" class="size-3.5" />
              Edit
            </BaseButton>
            <BaseButton intent="danger" size="xs" :disabled="busy" @click="remove(m)">
              <AppIcon name="trash" class="size-3.5" />
              Delete
            </BaseButton>
          </div>
        </template>
      </DataTable>

      <!-- ── the editor ───────────────────────────────────────────────────────── -->
      <form
        v-if="canEdit"
        ref="editorEl"
        class="mt-5 scroll-mt-4 space-y-4 border-t pt-5"
        :style="{ borderColor: 'var(--border)' }"
        @submit.prevent="save"
      >
        <h4 class="text-sm font-semibold">{{ editing ? 'Edit monitor' : 'New monitor' }}</h4>

        <div class="grid gap-4 sm:grid-cols-2">
          <div>
            <label for="m-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input
              id="m-name"
              v-model="draft.name"
              required
              placeholder="Memory high"
              class="field"
              data-cursor="text"
            />
          </div>
          <div class="flex items-end">
            <label for="m-enabled" class="mb-2.5 flex items-center gap-2 text-sm">
              <input
                id="m-enabled"
                v-model="draft.enabled"
                type="checkbox"
                class="accent-[var(--accent)]"
              />
              Enabled
            </label>
          </div>
        </div>

        <div class="grid gap-4 sm:grid-cols-4">
          <div>
            <label for="m-metric" class="mb-1.5 block text-sm font-medium">Watch</label>
            <Select
              id="m-metric"
              :model-value="resource"
              @update:model-value="pickResource($event as Resource)"
            >
              <option value="mem">Memory</option>
              <option value="cpu">CPU</option>
            </Select>
          </div>
          <div>
            <label for="m-op" class="mb-1.5 block text-sm font-medium">When it</label>
            <Select id="m-op" v-model="draft.op">
              <option value=">">stays above</option>
              <option value="<">stays below</option>
            </Select>
          </div>

          <!-- The threshold and its unit are one control, because they are one decision: "70"
               means nothing until you have said whether it is percent, megabytes or cores. -->
          <div>
            <label for="m-threshold" class="mb-1.5 block text-sm font-medium">Threshold</label>
            <div class="flex gap-1.5">
              <input
                id="m-threshold"
                v-model.number="amount"
                type="number"
                step="any"
                min="0"
                required
                class="field min-w-0 flex-1 font-mono text-xs"
              />
              <label :for="'m-unit'" class="sr-only">Unit</label>
              <Select
                id="m-unit"
                class="w-20 shrink-0"
                :model-value="unit"
                @update:model-value="pickUnit($event as Unit)"
              >
                <option v-for="u in unitsFor[resource]" :key="u" :value="u">{{ u }}</option>
              </Select>
            </div>
          </div>

          <div>
            <label for="m-duration" class="mb-1.5 block text-sm font-medium">For</label>
            <Select id="m-duration" v-model.number="draft.duration_secs">
              <option v-for="d in durations" :key="d.value" :value="d.value">{{ d.label }}</option>
            </Select>
          </div>
        </div>

        <!--
          A percentage of WHAT. This is the one thing about this form that will bite somebody,
          and it bites silently: the monitor looks healthy and simply never fires.
        -->
        <p
          v-if="unit === '%'"
          class="flex items-start gap-2.5 rounded-[var(--radius-control)] px-3 py-2.5 text-sm leading-relaxed"
          :style="{ background: 'var(--warn-soft)' }"
        >
          <AppIcon name="alert" class="mt-0.5 size-4 shrink-0" :style="{ color: 'var(--warn)' }" />
          <span>
            A percentage is measured against the container's <strong>limit</strong> —
            <span class="font-mono text-xs">cpus:</span> and
            <span class="font-mono text-xs">mem_limit:</span> in its compose file. A container
            without one is allowed the whole machine, so the ceiling becomes the host's
            {{ resource === 'cpu' ? 'cores' : 'memory' }} and the rule quietly means
            “{{ amount }}% of the entire node” — a line one container will almost never cross.
            <strong>Set a limit on the service, or write the rule in
              {{ resource === 'cpu' ? 'vCPU' : 'MB / GB' }}.</strong>
          </span>
        </p>

        <div class="grid gap-4 sm:grid-cols-3">
          <div>
            <label for="m-env" class="mb-1.5 block text-sm font-medium">Cluster</label>
            <Select id="m-env" v-model="draft.env_id">
              <!--
                Every cluster is a FLEET-WIDE rule, and it takes monitors.edit everywhere. A
                host-scoped holder is not offered it, because the server would refuse it — and
                being told "no" after filling in a form is worse than not being offered.
              -->
              <option v-if="canEditFleet" value="">Every cluster</option>
              <option v-for="e in envs" :key="e.id" :value="e.id">{{ e.name }}</option>
            </Select>
          </div>
          <div>
            <label for="m-stack" class="mb-1.5 block text-sm font-medium">
              Stack <span class="subtle font-normal">(optional)</span>
            </label>
            <ComboBox
              id="m-stack"
              v-model="draft.stack"
              :options="stackOptions"
              placeholder="any"
              input-class="font-mono text-xs"
            />
          </div>
          <div>
            <label for="m-service" class="mb-1.5 block text-sm font-medium">
              Service <span class="subtle font-normal">(optional)</span>
            </label>
            <ComboBox
              id="m-service"
              v-model="draft.container"
              :options="serviceOptions"
              placeholder="any"
              input-class="font-mono text-xs"
            />
          </div>
        </div>

        <MonitorActionsEditor
          v-model="draft.actions"
          v-model:cooldown="draft.action_cooldown_secs"
          :env-id="draft.env_id"
        />

        <p
          class="rounded-[var(--radius-control)] px-3 py-2 text-sm"
          :style="{ background: 'var(--surface-sunken)' }"
        >
          {{ sentence(pending) }}
        </p>

        <div class="flex items-center gap-2">
          <BaseButton type="submit" intent="primary" size="md" :loading="busy">
            {{ editing ? 'Save' : 'Create monitor' }}
          </BaseButton>
          <BaseButton v-if="editing" intent="secondary" size="md" @click="reset">Cancel</BaseButton>
        </div>
      </form>
    </section>

    <!-- ── sampling ─────────────────────────────────────────────────────────── -->
    <section class="surface mb-5 rounded-[var(--radius-card)] p-5">
      <h3 class="text-sm font-semibold">Sampling</h3>
      <p class="muted mb-4 mt-1 max-w-[70ch] text-sm leading-relaxed">
        Daffa records CPU and memory for every running container. Everything above is built on
        these samples, and so are the charts on the container, stack and host pages.
      </p>

      <form class="space-y-4" @submit.prevent="saveConfig">
        <div class="grid gap-4 sm:grid-cols-3">
          <div class="flex items-end">
            <label for="s-enabled" class="mb-2.5 flex items-center gap-2 text-sm">
              <input
                id="s-enabled"
                v-model="form.enabled"
                type="checkbox"
                :disabled="!canEditFleet"
                class="accent-[var(--accent)]"
              />
              Record samples
            </label>
          </div>

          <div>
            <label for="s-interval" class="mb-1.5 block text-sm font-medium">
              Every <span class="subtle font-normal">(seconds)</span>
            </label>
            <input
              id="s-interval"
              v-model.number="form.interval_secs"
              type="number"
              :min="minInterval"
              :disabled="!canEditFleet"
              class="field font-mono text-xs"
              :aria-describedby="tooFast ? 's-interval-floor' : undefined"
            />
            <!-- Said before the save, not after it. The server refuses anything under the floor,
                 and a person who has to submit a form to discover the rule has been made to fail
                 for no reason. -->
            <p
              v-if="tooFast"
              id="s-interval-floor"
              class="mt-1.5 text-xs leading-snug"
              :style="{ color: 'var(--warn)' }"
            >
              The minimum is {{ minInterval }} seconds. Sampling faster costs a
              <span class="font-mono">stats</span> call per container per round and tells you
              nothing more — the shortest rule window is 60 seconds.
            </p>
          </div>

          <div>
            <label for="s-retention" class="mb-1.5 block text-sm font-medium">
              Keep for <span class="subtle font-normal">(days)</span>
            </label>
            <input
              id="s-retention"
              v-model.number="form.retention_days"
              type="number"
              min="1"
              :max="config?.max_retention ?? 90"
              :disabled="!canEditFleet"
              class="field font-mono text-xs"
            />
          </div>
        </div>

        <p class="muted max-w-[70ch] text-sm leading-relaxed">
          Samples older than the retention window are expired by dropping whole days at a time, so
          it costs nothing to keep. The ceiling is
          <span class="font-mono">{{ config?.max_retention ?? 90 }}</span> days — Daffa is a
          container console, not a time-series database.
        </p>

        <!-- A feature that quietly grows a database owes you the number. -->
        <p v-if="config?.usage" class="muted text-sm">
          <span class="font-mono font-medium">{{ config.usage.samples.toLocaleString() }}</span>
          samples across
          <span class="font-mono font-medium">{{ config.usage.partitions }}</span>
          {{ config.usage.partitions === 1 ? 'day' : 'days'
          }}<template v-if="config.usage.oldest">, oldest {{ ago(config.usage.oldest) }}</template
          >. Roughly <span class="font-mono">{{ bytes(config.usage.bytes) }}</span> on disk.
        </p>

        <div v-if="canEditFleet">
          <BaseButton type="submit" intent="primary" size="md" :loading="busy">Save</BaseButton>
        </div>
      </form>
    </section>

    <!-- ── history ──────────────────────────────────────────────────────────── -->
    <section v-if="recent.length" class="surface overflow-hidden rounded-[var(--radius-card)]">
      <div class="border-b px-5 pb-4 pt-5" :style="{ borderColor: 'var(--border)' }">
        <h3 class="text-sm font-semibold">Recently recovered</h3>
        <p class="muted mt-1 max-w-[70ch] text-sm leading-relaxed">
          Kept on purpose: “it was in trouble for an hour last night and recovered” is the thing you
          most want to find in the morning.
        </p>
      </div>

      <DataTable plain :columns="recoveredColumns" :rows="recent" :row-key="(a) => a.id">
        <template #cell-state><StatusPill :status="recoveredStatus" /></template>
        <template #cell-service="{ row: a }">
          {{ a.container_name }}
          <span class="subtle text-xs font-normal"> · {{ a.monitor_name }}</span>
          <ul v-if="a.actions?.length" class="mt-1 space-y-0.5 text-xs font-normal">
            <li v-for="(r, i) in a.actions" :key="i" :title="r.detail" class="truncate">
              <span :style="{ color: r.ok ? 'var(--success)' : 'var(--danger)' }">{{ r.kind }}</span>
              <span class="subtle"> — {{ r.detail.split('\n')[0] }}</span>
            </li>
          </ul>
        </template>
        <template #cell-why="{ row: a }"><span class="muted text-xs">{{ a.resolve_reason }}</span></template>
        <template #cell-when="{ row: a }">
          <time
            v-if="a.resolved_at"
            class="subtle text-xs"
            :datetime="a.resolved_at"
            :title="new Date(a.resolved_at).toLocaleString()"
          >
            {{ ago(a.resolved_at) }}
          </time>
        </template>
      </DataTable>
    </section>
  </div>
</template>
