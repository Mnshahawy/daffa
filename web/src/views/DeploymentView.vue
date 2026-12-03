<script setup lang="ts">
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { computed, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import DeploymentLog from '@/components/DeploymentLog.vue'
import {
  BaseButton,
  DetailHeader,
  EmptyState,
  CopyButton,
  KeyValueList,
  type Fact,
  type KeyValue,
} from '@mnshahawy/daffa-console-ui'
import { ApiError, daffa } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { confirm } from '@mnshahawy/daffa-console-ui'
import { toast } from '@mnshahawy/daffa-console-ui'
import { absolute, actionLabel, actionNoun, ago, duration, shortSha } from '@/lib/format'
import { deploymentStatus } from '@/lib/status'
import { setTitle } from '@/lib/title'
import { useSession } from '@/stores/session'

const route = useRoute()
const router = useRouter()
const session = useSession()
const qc = useQueryClient()

const id = computed(() => route.params.id as string)

const { data: dep, isLoading, error } = useQuery({
  queryKey: ['deployment', () => id.value],
  queryFn: () => daffa.deployment(id.value),
  // Poll only while it is in flight. The log arrives over SSE; this is just the header.
  refetchInterval: (q) => (q.state.data?.status === 'running' ? 2000 : false),
})

// A 404 is "no such deployment", said plainly; only anything else is a failure worth its message.
const failed = computed(() => !!error.value && !(error.value instanceof ApiError && error.value.status === 404))

const running = computed(() => dep.value?.status === 'running')

// The tab names the stack and what is happening to it — "api-gateway · Deploying" while it runs,
// "api-gateway · Failed" once it has not. Watching a deploy from a background tab is the whole
// reason this page exists, and the title is the only part of it you can see from there.
watchEffect(() => {
  const d = dep.value
  setTitle(d?.stack_name, d && deploymentStatus(d.status, d.exit_code).label, 'Deployments')
})

// The path back up. A deployment is reachable from the cross-stack feed and from its stack's
// history, and it used to lead back to neither — the only way up was the browser's Back button.
const crumbs = computed(() => {
  const c: { label: string; to: RouteLocationRaw }[] = [
    { label: 'Deployments', to: { name: 'deployments' } },
  ]
  if (dep.value?.stack_id) {
    c.push({
      label: dep.value.stack_name || 'Stack',
      to: { name: 'stack', params: { id: dep.value.stack_id } },
    })
  }
  return c
})

// What actually happened, in a sentence, at the top of the page.
//
// Especially for a cancellation: "cancelled" alone reads as "nothing happened", and the one
// thing an operator must not believe about a cancelled deploy is that it undid itself.
const verdict = computed(() => {
  const d = dep.value
  if (!d) return ''
  switch (d.status) {
    case 'running':
      return 'This deploy is still going.'
    case 'ok':
      return ''
    case 'failed':
      return `The ${actionNoun(d.action)} failed${d.exit_code != null ? ` with exit code ${d.exit_code}` : ''}.`
    case 'cancelled':
      return (
        `This deploy was cancelled while it was running. It was stopped, not undone — ` +
        `whatever it had already changed is still changed, so the stack may be part-way ` +
        `between the old state and the new one. Deploy again to settle it.`
      )
  }
  return ''
})

// The verdict banner's tone, from the same three tokens the rest of the app uses for state.
const verdictStyle = computed(() => {
  const s = dep.value?.status
  if (s === 'failed')
    return {
      background: 'var(--danger-soft)',
      borderColor: 'color-mix(in oklch, var(--danger) 30%, transparent)',
    }
  if (s === 'cancelled')
    return {
      background: 'var(--warn-soft)',
      borderColor: 'color-mix(in oklch, var(--warn) 30%, transparent)',
    }
  return { background: 'var(--surface-sunken)', borderColor: 'var(--border)' }
})

const trigger = computed(() => {
  const d = dep.value
  if (!d) return ''
  switch (d.trigger_kind) {
    case 'webhook':
      return 'a push (auto-deploy)'
    case 'rollback':
      return 'a rollback'
    default:
      return d.started_by_name || 'a person'
  }
})

// The three facts that say what this deploy was at a glance, under its name: when, how long, who.
const facts = computed<Fact[]>(() => {
  const d = dep.value
  if (!d) return []
  return [
    { label: 'Started', value: ago(d.started_at), title: absolute(d.started_at) },
    { label: 'Took', value: duration(d) || (running.value ? 'running…' : ''), mono: true },
    { label: 'By', value: trigger.value },
  ]
})

// The rest of what somebody needs in order to say what this deploy was.
const details = computed<KeyValue[]>(() => {
  const d = dep.value
  if (!d) return []
  const items: KeyValue[] = [
    { label: 'Started', value: absolute(d.started_at), mono: true },
    { label: 'Engine', value: d.engine === 'compose' ? 'Docker Compose' : d.engine },
    {
      label: 'Stack',
      value: d.stack_name || (d.stack_id ? 'Stack' : ''),
      to: d.stack_id ? { name: 'stack', params: { id: d.stack_id } } : undefined,
    },
    // The commit is the answer to "what did this actually ship". The full sha is what gets copied
    // — the short one is for reading, and pasting it into a tool that wants the full one fails.
    { label: 'Commit', key: 'commit', value: d.commit_sha, span: 2 },
  ]
  if (d.rollback_of) {
    items.push({
      label: 'Rolled back to',
      value: 'an earlier deployment',
      to: { name: 'deployment', params: { id: d.rollback_of } },
    })
  }
  return items
})

const cancel = useMutation({
  mutationFn: () => daffa.cancelDeployment(id.value),
  onSuccess: () => {
    toast.ok('Deployment cancelled.')
    void qc.invalidateQueries({ queryKey: ['deployment'] })
  },
  onError: (e) => toast.err(e, 'Could not cancel the deploy.'),
})

const redeploy = useMutation({
  mutationFn: () => daffa.redeploy(id.value),
  onSuccess: (r) => {
    toast.ok('Redeploy started.')
    void qc.invalidateQueries({ queryKey: ['stack'] })
    void qc.invalidateQueries({ queryKey: ['deployments'] })
    // Follow the new deploy, which is what the person pressing the button wants to watch.
    void router.push({ name: 'deployment', params: { id: r.deployment_id } })
  },
  onError: (e) => toast.err(e, 'Could not redeploy.'),
})

// Stopping a run mid-flight leaves the stack between two states, and that is a thing to be told
// BEFORE the click rather than read in the verdict afterwards. Caution, not danger: nothing is
// destroyed, and the way out is to deploy again.
async function askCancel() {
  const ok = await confirm({
    title: 'Cancel this deploy?',
    body:
      'It will be stopped, not undone — whatever it has already changed stays changed, so the ' +
      'stack may be left part-way between the old state and the new one. Deploy again to settle it.',
    confirmLabel: 'Cancel deploy',
    // Never "Cancel" here: against "Cancel deploy" the word means both things at once.
    cancelLabel: 'Let it finish',
    intent: 'caution',
  })
  if (ok) cancel.mutate()
}

// Redeploy is a deploy to production. It gets a sentence, not a shrug.
async function askRedeploy() {
  const ok = await confirm({
    title: 'Put this deploy back?',
    body:
      'Daffa will re-apply the compose file from THIS deployment — it does not go back to git, ' +
      'so a moved branch or an unreachable repo cannot stop it, and your current environment ' +
      'variables and registry credentials are used. Image tags come from that file: a service on ' +
      'a floating tag such as :latest still resolves to whatever is newest now, so that service ' +
      'will not actually roll back. Pinned tags will.',
    confirmLabel: 'Redeploy',
    intent: 'primary',
  })
  if (ok) redeploy.mutate()
}
</script>

<template>
  <!-- The page's shape while it loads, not a line of text in the corner. -->
  <div v-if="isLoading" aria-busy="true">
    <div class="mb-6 space-y-2">
      <div class="h-3 w-24 animate-pulse rounded bg-[var(--surface-sunken)]" />
      <div class="h-6 w-48 animate-pulse rounded bg-[var(--surface-sunken)]" />
      <div class="h-3 w-72 animate-pulse rounded bg-[var(--surface-sunken)]" />
    </div>
    <div class="h-64 w-full animate-pulse rounded-[var(--radius-card)] bg-[var(--surface-sunken)]" />
  </div>

  <div v-else-if="dep">
    <!-- The outcome sits beside the name — it used to be a pill among the action buttons, where
         it read as one more control. -->
    <DetailHeader
      :title="actionLabel(dep.action)"
      :crumbs="crumbs"
      :statuses="[deploymentStatus(dep.status, dep.exit_code)]"
      :facts="facts"
    >
      <template v-if="session.can(Cap.StacksEdit, dep.env_id)" #actions>
        <!-- Stopping a running deploy is disruptive and recoverable: amber, not red. -->
        <BaseButton
          v-if="running"
          intent="caution"
          :loading="cancel.isPending.value"
          @click="askCancel"
        >
          Cancel deploy
        </BaseButton>

        <BaseButton
          v-if="dep.redeployable"
          intent="primary"
          :loading="redeploy.isPending.value"
          @click="askRedeploy"
        >
          Redeploy this
        </BaseButton>
      </template>
    </DetailHeader>

    <p
      v-if="verdict"
      class="mb-4 rounded-[var(--radius-control)] border px-4 py-3 text-sm"
      :style="verdictStyle"
    >
      {{ verdict }}
    </p>

    <KeyValueList :items="details" :columns="3" class="mb-6">
      <!-- An inline stack has no commit, and says so rather than showing an empty box. -->
      <template #value-commit>
        <template v-if="dep.commit_sha">
          <span class="shrink-0 font-mono text-[0.8125rem]" :title="dep.commit_sha">{{ shortSha(dep.commit_sha) }}</span>
          <CopyButton :text="dep.commit_sha" size="xs" label="" aria-label="Copy commit" class="shrink-0" />
          <span v-if="dep.commit_subject" class="muted min-w-0 truncate" :title="dep.commit_subject">
            {{ dep.commit_subject }}
          </span>
        </template>
        <span v-else class="muted">— this stack's compose file is stored in Daffa, not in git</span>
      </template>
    </KeyValueList>

    <DeploymentLog
      :deployment="dep"
      @end="() => qc.invalidateQueries({ queryKey: ['deployment'] })"
    />
  </div>

  <!-- A dead link used to say only "No such deployment." in grey, with no way anywhere. -->
  <EmptyState
    v-else
    icon="rocket"
    :title="failed ? 'This deployment could not be loaded' : 'No such deployment'"
    :body="
      failed
        ? (error as Error).message
        : 'Deployment history is pruned after a while, so an old link can outlive the record it pointed at.'
    "
  >
    <template #action>
      <BaseButton size="sm" :to="{ name: 'deployments' }">All deployments</BaseButton>
    </template>
  </EmptyState>
</template>
