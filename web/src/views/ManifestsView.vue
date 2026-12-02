<script setup lang="ts">
import { computed, nextTick, useTemplateRef } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import {
  daffa,
  type ManifestApplyView,
  type ManifestReport,
  type ManifestResourceView,
} from '@/lib/api'
import { ago, absolute } from '@/lib/format'
import { type Status } from '@/lib/status'
import {
  DataTable,
  EmptyState,
  PageHeader,
  StatusPill,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

// The manifest apply history. Manifests are a CLI-first feature — `daffa plan` and
// `daffa apply` do the work — so this page is the paper trail: which document was
// applied, by whom, and what each apply decided about each resource. The report is the
// interesting half; the document rides along verbatim so "was THIS file ever applied"
// has an answer you can diff.

const { data: applies, isLoading } = useQuery({
  queryKey: ['manifest-applies'],
  queryFn: daffa.listManifestApplies,
})

// The open report is in the URL, so "look at this apply" is a link rather than directions.
const qs = useQueryState({ apply: query.string() })
const selectedId = qs.apply

const { data: detail } = useQuery({
  queryKey: ['manifest-apply', selectedId],
  queryFn: () => daffa.getManifestApply(selectedId.value),
  enabled: computed(() => !!selectedId.value),
})

// The generated type says `report` is a string (it is json.RawMessage on the wire, and
// raw JSON arrives as the object itself, not a quoted string) — accept either shape
// rather than trusting the annotation over the runtime.
const report = computed<ManifestReport | null>(() => {
  const raw: unknown = detail.value?.report
  if (!raw) return null
  if (typeof raw === 'string') {
    try {
      return JSON.parse(raw) as ManifestReport
    } catch {
      return null
    }
  }
  return raw as ManifestReport
})

/** "sha256:9f2c…" carries no news at full width; twelve hex chars identify a file. */
function shortHash(h: string): string {
  return h.replace(/^sha256:/, '').slice(0, 12)
}

/** Plan vs apply, at a glance. A plan touched nothing; an apply is the real event. */
function modeStatus(a: ManifestApplyView): Status {
  return a.dry_run ? { tone: 'neutral', label: 'plan' } : { tone: 'accent', label: 'apply' }
}

/**
 * The verdict palette follows what each one asks of the operator. in-sync is the goal
 * state, green. create and update are intended changes — accent and info, not alarms.
 * unfilled is amber: the apply succeeded but a secret slot still needs a value before
 * the stack can boot. blocked and drifted are red — blocked means the document asked
 * for something that cannot happen, and drifted means reality disagrees with the
 * declaration in a way apply deliberately refuses to converge (trust material is never
 * rotated by a file edit).
 */
function verdictStatus(v: ManifestResourceView['verdict']): Status {
  switch (v) {
    case 'in-sync':
      return { tone: 'success', label: 'in sync' }
    case 'create':
      return { tone: 'accent', label: 'create' }
    case 'update':
      return { tone: 'info', label: 'update' }
    case 'unfilled':
      return { tone: 'warn', label: 'unfilled' }
    case 'blocked':
      return { tone: 'danger', label: 'blocked' }
    case 'drifted':
      return { tone: 'danger', label: 'drifted' }
  }
}

/** Summary chips, skipping the zeros — a row of "0 blocked, 0 drifted" is noise. */
const summaryChips = computed<Status[]>(() => {
  const s = report.value?.summary
  if (!s) return []
  const chips: [number, Status['tone'], string][] = [
    [s.create, 'accent', 'to create'],
    [s.update, 'info', 'to update'],
    [s.in_sync, 'success', 'in sync'],
    [s.unfilled, 'warn', 'unfilled'],
    [s.blocked, 'danger', 'blocked'],
    [s.drifted, 'danger', 'drifted'],
  ]
  return chips.filter(([n]) => n > 0).map(([n, tone, label]) => ({ tone, label: `${n} ${label}` }))
})

const columns = defineColumns([
  { key: 'mode', label: 'Mode', width: '6rem' },
  { key: 'name', label: 'Manifest', width: 'stretch', primary: true },
  { key: 'doc', label: 'Document', width: '8rem', hideBelow: 'md', mono: true },
  { key: 'who', label: 'Who', width: '9rem', hideBelow: 'sm' },
  { key: 'when', label: 'When', align: 'end', width: '7rem' },
])

const resourceColumns = defineColumns([
  { key: 'kind', label: 'Kind', width: '8rem', mono: true },
  { key: 'name', label: 'Name', width: '14rem', primary: true },
  { key: 'cluster', label: 'Cluster', width: '8rem', hideBelow: 'sm' },
  { key: 'verdict', label: 'Verdict', width: '7rem' },
  // The detail is the operator-facing sentence — on blocked and drifted rows it is the
  // entire point, so it must not hide behind a hover.
  { key: 'detail', label: 'Detail', width: 'stretch', hideBelow: 'md' },
])

// The report opens BELOW the whole list. With more than a screenful of applies, clicking one
// near the top changed nothing you could see — the report rendered off-screen — so it reads as
// a dead click. Bring it into view once it has loaded.
const reportEl = useTemplateRef<HTMLElement>('reportEl')
async function select(id: string) {
  selectedId.value = selectedId.value === id ? '' : id
  if (!selectedId.value) return
  // Wait for the detail query to land (or the cached one to render) before scrolling.
  for (let i = 0; i < 20 && detail.value?.id !== id; i++) await new Promise((r) => setTimeout(r, 50))
  await nextTick()
  reportEl.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
}
</script>

<template>
  <div>
    <PageHeader
      title="Manifests"
      :count="applies?.length"
      description="Declared infrastructure, applied and diffed — every plan and apply, with what each one decided."
    />

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!applies?.length"
      icon="file"
      title="No manifest has been applied yet"
      body="A manifest is one YAML file declaring the resources that should exist — stacks, certificates, deliveries — applied with `daffa plan -f manifest.yaml` to see what would change and `daffa apply -f manifest.yaml` to make it so. Every run lands here with its full report."
    />

    <template v-else>
      <!-- The whole row toggles the report below — an apply's interesting half is its verdicts,
           not this line. A real row button now: it used to be a click handler on a bare <tr>,
           which a keyboard could not reach at all. -->
      <DataTable
        :columns="columns"
        :rows="applies"
        :row-key="(a) => a.id"
        :row-class="(a) => (a.id === selectedId ? 'bg-[var(--surface-sunken)]' : undefined)"
        @row="(a) => select(a.id)"
      >
        <template #cell-mode="{ row: a }"><StatusPill :status="modeStatus(a)" /></template>
        <template #cell-name="{ row: a }">{{ a.name || '—' }}</template>
        <template #cell-doc="{ row: a }">
          <span class="subtle text-xs" :title="a.doc_hash">{{ shortHash(a.doc_hash) }}</span>
        </template>
        <template #cell-who="{ row: a }"><span class="muted text-xs">{{ a.applied_by }}</span></template>
        <template #cell-when="{ row: a }">
          <time class="subtle text-xs" :title="absolute(a.applied_at)">{{ ago(a.applied_at) }}</time>
        </template>
      </DataTable>

      <div v-if="selectedId && detail" ref="reportEl" class="surface mt-4 scroll-mt-4 rounded-[var(--radius-card)] p-4">
        <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
          <StatusPill :status="modeStatus(detail)" />
          <span class="font-medium">{{ detail.name || 'unnamed manifest' }}</span>
          <span class="subtle font-mono text-xs" :title="detail.doc_hash">{{ shortHash(detail.doc_hash) }}</span>
          <span class="muted text-xs">{{ detail.applied_by }} · {{ absolute(detail.applied_at) }}</span>
        </div>

        <div v-if="summaryChips.length" class="mt-3 flex flex-wrap gap-1.5">
          <StatusPill v-for="(c, i) in summaryChips" :key="i" :status="c" />
        </div>

        <DataTable
          v-if="report?.resources?.length"
          class="mt-4"
          :columns="resourceColumns"
          :rows="report.resources"
          :row-key="(r) => `${r.kind}/${r.cluster ?? ''}/${r.name}`"
          compact
          plain
        >
          <template #cell-cluster="{ row: r }"><span class="muted text-xs">{{ r.cluster || '—' }}</span></template>
          <template #cell-verdict="{ row: r }"><StatusPill :status="verdictStatus(r.verdict)" /></template>
          <template #cell-detail="{ row: r }">
            <span class="muted whitespace-normal text-xs">{{ r.detail || '' }}</span>
          </template>
        </DataTable>

        <!-- Unfilled slots are the "what do I still have to do" list: the apply is done,
             and these secrets still need values before their stacks can boot. -->
        <div v-if="report?.unfilled?.length" class="mt-4">
          <p class="eyebrow mb-1.5 font-medium">Unfilled secret slots</p>
          <ul class="space-y-1 text-sm">
            <li v-for="(u, i) in report.unfilled" :key="i" class="flex items-center gap-2">
              <StatusPill :status="{ tone: 'warn', label: 'unfilled' }" />
              <span class="font-mono text-xs">{{ u.name }}</span>
              <span v-if="u.stack" class="muted text-xs">
                on stack {{ u.stack }}<template v-if="u.cluster"> ({{ u.cluster }})</template>
              </span>
            </li>
          </ul>
        </div>

        <details v-if="detail.document" class="mt-4">
          <summary class="muted cursor-pointer text-sm">The document, as submitted</summary>
          <pre
            class="mt-2 overflow-x-auto rounded-[var(--radius-card)] p-3 font-mono text-xs"
            :style="{ background: 'var(--surface-sunken)' }"
            >{{ detail.document }}</pre
          >
        </details>
      </div>
    </template>
  </div>
</template>
