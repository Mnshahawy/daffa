<script setup lang="ts">
import { computed } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { daffa, type AuditEntry } from '@/lib/api'
import { type Status } from '@/lib/status'
import {
  BaseButton,
  DataTable,
  EmptyState,
  FilterBar,
  PageHeader,
  QuickFilters,
  SearchInput,
  StatusPill,
  defineColumns,
  query,
  useQueryState,
} from '@mnshahawy/daffa-console-ui'

// Every mutating action lands here. A tool holding a root-equivalent socket that
// cannot tell you who restarted what, and when, is not one you should trust.
//
// The server returns the newest entries only (LIMIT, default 200) and has no cursor, so
// everything below — the search included — works on that window. The page says so when the
// window is full; a search that silently skips older rows reads as "it never happened",
// which on an audit page is the one wrong answer.
const LIMIT = 200
const { data: entries, isLoading } = useQuery({
  queryKey: ['audit'],
  queryFn: () => daffa.audit({ query: { limit: LIMIT } }),
})

// In the URL: an audit question ("every denied sign-in") is one you link to a colleague.
const qs = useQueryState({
  q: query.string(),
  outcome: query.oneOf(['all', 'denied', 'error', 'ok'] as const, 'all'),
})
const filter = qs.q

const counts = computed(() => {
  const c = { all: 0, denied: 0, error: 0, ok: 0 }
  for (const e of entries.value ?? []) {
    c.all++
    c[e.outcome]++
  }
  return c
})

const columns = defineColumns([
  { key: 'at', label: 'When', width: '11rem', hideBelow: 'md', mono: true },
  { key: 'user', label: 'Who', width: '9rem' },
  { key: 'action', label: 'Action', width: '12rem', mono: true },
  { key: 'target', label: 'Target', width: '14rem', truncate: true, mono: true },
  { key: 'outcome', label: 'Outcome', width: 'stretch' },
])

// A refused row carries a red rule down its left edge and the faintest wash of red. It is the
// row you came to this page to find, and it should be findable without being read — but the
// wash has to stay FAINT, because a page of refusals is the normal shape of a brute-force
// attempt, and at any real strength the rows fuse into one red slab with no borders and no
// countable edges. The rule is what you scan; the wash only groups.
const deniedRow = {
  background: 'color-mix(in oklch, var(--danger) 7%, transparent)',
  boxShadow: 'inset 2px 0 0 var(--danger)',
}

// Entries have no id; the timestamp plus what happened is unique enough for a key, and the
// index is appended for the rare same-instant duplicate (two refused logins in one tick).
const rowKey = (e: AuditEntry) => `${e.at}|${e.action}|${e.target}|${(entries.value ?? []).indexOf(e)}`

// The audit log is the longest list in the app and the one you arrive at with a specific
// question — "who removed that volume", "what did the failed deploy say". Searching the
// outcome too means `denied` and `error` work as filters, which is how you find trouble.
const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const outcome = qs.outcome.value
  return (entries.value ?? []).filter(
    (e) =>
      (outcome === 'all' || e.outcome === outcome) &&
      (!q ||
        e.action.toLowerCase().includes(q) ||
        e.user.toLowerCase().includes(q) ||
        e.target.toLowerCase().includes(q) ||
        e.outcome.toLowerCase().includes(q) ||
        (e.detail ?? '').toLowerCase().includes(q)),
  )
})

function when(iso: string): string {
  return new Date(iso).toLocaleString()
}

/**
 * A refused action is the security-relevant row on this page, and it used to read exactly like
 * every other one — amber, the same colour the UI uses for "restarting". Someone probing what
 * they are not allowed to do is not a warning, it is the thing you came here to find, so it is
 * `danger` and the whole row is tinted.
 *
 * `error` moves down to amber in exchange: a command that ran and failed is an operational
 * problem, not a security one.
 *
 * The labels stay the words the filter matches — you can read "denied" on the row and then type
 * it into the box above.
 */
function outcomeStatus(e: AuditEntry): Status {
  switch (e.outcome) {
    case 'denied':
      return { tone: 'danger', label: 'denied' }
    case 'error':
      return { tone: 'warn', label: 'error' }
    default:
      return { tone: 'success', label: 'ok' }
  }
}

/** Why a row has nobody in the Who column. Hover text, so the dash stops reading as a gap. */
function noActorReason(e: AuditEntry): string {
  if (e.action === 'auth.login' && e.outcome === 'denied')
    return 'Nobody was signed in — the sign-in was refused. The username that was tried is the target.'
  if (e.action.startsWith('stack.') && e.detail?.includes('webhook'))
    return 'Started by a webhook, not by a person.'
  return 'No signed-in user was attached to this action.'
}

/**
 * The detail is stored as a JSON object (store.AuditDetail), and it was being printed as one:
 *
 *     {"ip":"::1","reason":"unknown_or_disabled"}
 *
 * That is the database's rendering of the fact, not a person's. Unpack it into pairs.
 *
 * `reason` leads, because on a refused row it is the entire point — everything else is
 * provenance. The values stay exactly as they were written (`bad_password`, not "bad password"),
 * because the reason you are reading this page is usually to grep it, and a word you can read
 * but cannot type into the filter box above is a word that has been taken away from you.
 */
const KEY_ORDER = ['reason', 'error', 'event', 'container', 'agent_id', 'version', 'ip']

function detailPairs(detail?: string): [string, string][] {
  if (!detail) return []

  let parsed: unknown
  try {
    parsed = JSON.parse(detail)
  } catch {
    // Not JSON after all — show whatever it is rather than nothing.
    return [['', detail]]
  }
  if (typeof parsed !== 'object' || parsed === null) return [['', detail]]

  return Object.entries(parsed as Record<string, unknown>)
    .filter(([, v]) => v !== '' && v != null)
    .map(([k, v]) => [k, String(v)] as [string, string])
    .sort(([a], [b]) => {
      const ia = KEY_ORDER.indexOf(a)
      const ib = KEY_ORDER.indexOf(b)
      return (ia < 0 ? KEY_ORDER.length : ia) - (ib < 0 ? KEY_ORDER.length : ib)
    })
}
</script>

<template>
  <div>
    <PageHeader
      title="Audit"
      :count="entries ? (shown.length !== entries.length ? `${shown.length} of ${entries.length}` : entries.length) : undefined"
      description="Every mutating action, and every one refused."
    />

    <FilterBar
      v-if="entries?.length"
      :active="!qs.$isDefault()"
      search-class="w-full sm:w-80"
      @clear="qs.$reset()"
    >
      <template #search>
        <SearchInput v-model="filter" placeholder="Action, user, target, or detail…" />
      </template>
      <!-- Denied leads: a refusal is the security-relevant row, and the count beside it answers
           "has anyone been probing?" before a single row is read. -->
      <QuickFilters
        v-model="qs.outcome.value"
        label="Filter by outcome"
        :options="[
          { value: 'all', label: 'All', count: counts.all },
          { value: 'denied', label: 'Denied', count: counts.denied, tone: 'danger' },
          { value: 'error', label: 'Error', count: counts.error },
          { value: 'ok', label: 'OK', count: counts.ok },
        ]"
      />
    </FilterBar>

    <DataTable v-if="isLoading" :columns="columns" :rows="[]" :row-key="() => ''" loading />

    <EmptyState
      v-else-if="!entries?.length"
      icon="scroll"
      title="Nothing recorded yet"
      body="Every action that changes something — a deploy, a restart, a removed volume — is written here with who did it, and so is every action Daffa refused. Nothing has happened yet."
    />

    <EmptyState
      v-else-if="!shown.length"
      icon="search"
      title="Nothing matches"
      :body="
        entries.length >= LIMIT
          ? `None of the newest ${LIMIT} entries match the search and filter above. Older entries are not searched from here.`
          : 'No entry matches the search and filter above.'
      "
    >
      <template #action>
        <BaseButton size="sm" @click="qs.$reset()">Clear filters</BaseButton>
      </template>
    </EmptyState>

    <DataTable
      v-else
      :columns="columns"
      :rows="shown"
      :row-key="rowKey"
      :row-style="(e) => (e.outcome === 'denied' ? deniedRow : undefined)"
      compact
    >
      <template #cell-at="{ row: e }">
        <time class="subtle text-xs" :title="e.at">{{ when(e.at) }}</time>
      </template>

      <!-- A blank Who is a fact, not a gap — but only for the rows where nobody was signed in. A
           refused login has no authenticated user by definition (the username that was TRIED is
           the target, not the actor), and a webhook deploy has no person behind it at all. Say
           which, rather than leaving a dash to be read as missing data. -->
      <template #cell-user="{ row: e }">
        <template v-if="e.user">{{ e.user }}</template>
        <span v-else class="subtle" :title="noActorReason(e)">—</span>
      </template>

      <template #cell-action="{ row: e }">
        <span class="text-xs">{{ e.action }}</span>
        <!-- The timestamp still matters on a phone; it stacks here when its column hides. -->
        <div class="subtle mt-0.5 whitespace-normal font-sans text-[11px] md:hidden">
          <time :title="e.at">{{ when(e.at) }}</time>
        </div>
      </template>

      <template #cell-target="{ row: e }">
        <span class="subtle text-xs" :title="e.target">{{ e.target || '—' }}</span>
      </template>

      <!-- The pill and the reason sit on ONE line. Stacked, the refused rows grew a second line
           and every row on the page ended up a different height. -->
      <template #cell-outcome="{ row: e }">
        <div class="flex min-w-0 items-center gap-2.5">
          <StatusPill :status="outcomeStatus(e)" />
          <!-- On a refused row the detail is the only thing that says what they were actually
               turned away from. -->
          <div
            v-if="e.outcome !== 'ok' && detailPairs(e.detail).length"
            class="flex min-w-0 items-center gap-x-3 gap-y-0.5 overflow-hidden"
            :title="e.detail"
          >
            <span
              v-for="[k, v] in detailPairs(e.detail)"
              :key="k"
              class="flex min-w-0 items-baseline gap-1 whitespace-nowrap text-xs"
            >
              <span v-if="k" class="subtle">{{ k }}</span>
              <span class="muted truncate font-mono">{{ v }}</span>
            </span>
          </div>
        </div>
      </template>

      <template v-if="entries.length >= LIMIT" #footer>
        <p class="subtle text-xs">
          The newest {{ LIMIT }} entries. Older ones are kept, but this page neither lists nor
          searches them.
        </p>
      </template>
    </DataTable>
  </div>
</template>
