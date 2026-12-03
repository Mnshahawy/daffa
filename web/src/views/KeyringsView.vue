<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import {
  daffa,
  type Keyring,
  type KeyringDelivery,
  type KeyringVersion,
} from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import { confirm } from '@mnshahawy/daffa-console-ui'
import { toast } from '@mnshahawy/daffa-console-ui'
import type { Status } from '@/lib/status'
import { AppIcon } from '@mnshahawy/daffa-console-ui'
import { BaseButton } from '@mnshahawy/daffa-console-ui'
import { EmptyState } from '@mnshahawy/daffa-console-ui'
import { Select } from '@mnshahawy/daffa-console-ui'
import { StatusPill } from '@mnshahawy/daffa-console-ui'
import { DataTable, defineColumns } from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qc = useQueryClient()
const canEdit = computed(() => session.can(Cap.KeyringsEdit))

const { data: keyrings, isLoading: keyringsLoading } = useQuery({ queryKey: ['keyrings'], queryFn: daffa.keyrings })
const { data: deliveries, isLoading: deliveriesLoading } = useQuery({
  queryKey: ['keyring-deliveries'],
  queryFn: daffa.keyringDeliveries,
})
const { data: envs } = useQuery({ queryKey: ['environments'], queryFn: daffa.environments })

function refresh() {
  qc.invalidateQueries({ queryKey: ['keyrings'] })
  qc.invalidateQueries({ queryKey: ['keyring-deliveries'] })
}

function age(createdAt: string): string {
  const d = Math.floor((Date.now() - new Date(createdAt).getTime()) / 86_400_000)
  if (d <= 0) return 'today'
  return `${d}d old`
}

function activeVersion(k: Keyring): KeyringVersion | undefined {
  return k.versions.find((v) => v.state === 'active')
}

// ── keyrings ────────────────────────────────────────────────────────────────────

const adding = ref(false)

const keyringColumns = defineColumns([
  { key: 'name', label: 'Keyring', width: 'stretch', primary: true },
  { key: 'rotation', label: 'Rotation', width: '12rem' },
  { key: 'current', label: 'Current version', align: 'end', width: '11rem', hideBelow: 'md' },
  { key: 'versions', label: 'Versions', align: 'end', width: '6rem' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])

const deliveryColumns = defineColumns([
  { key: 'name', label: 'Delivery', width: 'stretch', primary: true, truncate: true },
  { key: 'status', label: 'Status', width: '8rem' },
  { key: 'synced', label: 'Last synced', align: 'end', width: '12rem', hideBelow: 'md' },
  { key: 'actions', label: 'Actions', hideLabel: true, align: 'end', reveal: true },
])
const form = ref({ name: '', rotate_days: 0 })

const createKeyring = useMutation({
  mutationFn: () => daffa.createKeyring({ ...form.value }),
  onSuccess: () => {
    toast.ok('Keyring created.')
    form.value = { name: '', rotate_days: 0 }
    adding.value = false
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not create the keyring.'),
})

function keyringStatus(k: Keyring): Status {
  const active = activeVersion(k)
  if (!active) return { tone: 'danger', label: 'No active version' }
  if (k.rotate_days > 0) {
    const daysOld = (Date.now() - new Date(active.created_at).getTime()) / 86_400_000
    if (daysOld >= k.rotate_days)
      return { tone: 'warn', label: 'Rotation due', detail: 'the worker retries hourly' }
    return { tone: 'success', label: `Rotates every ${k.rotate_days}d` }
  }
  return { tone: 'neutral', label: 'Manual rotation' }
}

const rotate = useMutation({
  mutationFn: (id: string) => daffa.rotateKeyring(id),
  onSuccess: () => {
    toast.ok('Keyring rotated.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not rotate the keyring.'),
})

async function onRotate(k: Keyring) {
  const ok = await confirm({
    title: `Rotate ${k.name}?`,
    body: 'A new version becomes current; consumers pick it up on their next read (or restart, if the delivery lists restart targets). Every prior version stays delivered, so old data stays readable. Rotation protects what is written from now on — it does not re-encrypt anything.',
    confirmLabel: 'Rotate',
    intent: 'caution',
  })
  if (ok) rotate.mutate(k.id)
}

const retire = useMutation({
  mutationFn: (p: { id: string; vid: string }) => daffa.retireKeyringVersion(p.id, p.vid),
  onSuccess: () => {
    toast.ok('Version retired.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not retire the version.'),
})

async function onRetire(k: Keyring, v: KeyringVersion) {
  const ok = await confirm({
    title: `Retire version ${v.id}?`,
    body: 'It is removed from every delivered volume on the next sync. Anything still encrypted under this version becomes UNREADABLE to every consumer — retire a version only after the application has re-encrypted or no longer needs that data.',
    confirmLabel: 'Retire version',
    intent: 'danger',
    typeToConfirm: k.name,
  })
  if (ok) retire.mutate({ id: k.id, vid: v.id })
}

const updateSchedule = useMutation({
  mutationFn: (p: { id: string; rotate_days: number }) =>
    daffa.updateKeyring(p.id, { rotate_days: p.rotate_days }),
  onSuccess: () => {
    toast.ok('Schedule updated.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not update the schedule.'),
})

const removeKeyring = useMutation({
  mutationFn: (id: string) => daffa.deleteKeyring(id),
  onSuccess: () => {
    toast.ok('Keyring deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the keyring.'),
})

async function onRemoveKeyring(k: Keyring) {
  const carried = (deliveries.value ?? []).filter((d) => d.keyring_id === k.id).length
  if (carried > 0) {
    toast.err(
      null,
      `${k.name} is carried by ${carried} deliver${carried === 1 ? 'y' : 'ies'}. Delete them first.`,
    )
    return
  }
  const ok = await confirm({
    title: `Delete the keyring ${k.name}?`,
    body: 'Every version is destroyed with it — the sealed rows here are the ONLY durable copy of the material. Files already delivered to volumes are left in place, but they will never rotate again, and once those volumes are gone the keys are gone with them.',
    confirmLabel: 'Delete',
    intent: 'danger',
    typeToConfirm: k.name,
  })
  if (ok) removeKeyring.mutate(k.id)
}

/** Which keyrings' version timelines are unfolded. Several at once: comparing two keyrings'
 *  versions side by side is a reason to open them. */
const openTimelines = ref(new Set<string | number>())

// ── deliveries ──────────────────────────────────────────────────────────────────

const addingDelivery = ref(false)
const deliveryBlank = () => ({
  keyring_id: '',
  env_id: '',
  volume: 'daffa-keys',
  restart_targets: '',
})
const deliveryForm = ref(deliveryBlank())

const createDelivery = useMutation({
  mutationFn: () => daffa.createKeyringDelivery({ ...deliveryForm.value }),
  onSuccess: () => {
    toast.ok('Delivery created.')
    deliveryForm.value = deliveryBlank()
    addingDelivery.value = false
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not create the delivery.'),
})

function deliveryStatus(d: KeyringDelivery): Status {
  switch (d.status) {
    case 'ok':
      return { tone: 'success', label: 'Synced' }
    case 'error':
      return { tone: 'danger', label: 'Failed' }
    default:
      return { tone: 'accent', label: 'Pending', live: true }
  }
}

const syncDelivery = useMutation({
  mutationFn: (id: string) => daffa.syncKeyringDelivery(id),
  onSuccess: () => toast.ok('Delivery synced.'),
  onSettled: refresh,
  onError: (e) => toast.err(e, 'Sync failed.'),
})

const removeDelivery = useMutation({
  mutationFn: (id: string) => daffa.deleteKeyringDelivery(id),
  onSuccess: () => {
    toast.ok('Delivery deleted.')
    refresh()
  },
  onError: (e) => toast.err(e, 'Could not delete the delivery.'),
})

async function onRemoveDelivery(d: KeyringDelivery) {
  const ok = await confirm({
    title: `Stop delivering to ${d.volume} on ${d.env_name || d.env_id}?`,
    body: 'The volume and the files already in it are left in place — the application may be encrypting with them right now. They just stop rotating. Remove the volume yourself once nothing mounts it.',
    confirmLabel: 'Delete delivery',
    intent: 'danger',
  })
  if (ok) removeDelivery.mutate(d.id)
}
</script>

<template>
  <div class="space-y-10">
    <!-- ── keyrings ────────────────────────────────────────────────────────── -->
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Keyrings</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            Rotatable encryption keys for your applications. A keyring is a stable name over
            versions: apps encrypt with the current one and keep every prior version readable, so
            rotation never bricks old data. The material is generated here, sealed, and only ever
            leaves as files in a delivered volume — it has no other copy, so keep this database
            and its master key in your backups.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton
            v-if="canEdit"
            :intent="adding ? 'secondary' : 'primary'"
            size="sm"
            @click="adding = !adding"
          >
            <AppIcon v-if="!adding" name="plus" class="size-3.5" />
            {{ adding ? 'Cancel' : 'Add keyring' }}
          </BaseButton>
        </div>
      </div>

      <form
        v-if="adding"
        class="surface mb-5 rounded-[var(--radius-card)] p-5"
        @submit.prevent="createKeyring.mutate()"
      >
        <div class="grid gap-4 sm:grid-cols-3">
          <div>
            <label for="kr-name" class="mb-1.5 block text-sm font-medium">Name</label>
            <input id="kr-name" v-model="form.name" required placeholder="orders-db" class="field" data-cursor="text" />
            <p class="subtle mt-1 text-xs">
              Becomes the filenames in the volume: {{ form.name || 'name' }}.json / .current.key.
              Not renameable later.
            </p>
          </div>
          <div>
            <label for="kr-rotate" class="mb-1.5 block text-sm font-medium">Rotate every (days)</label>
            <input id="kr-rotate" v-model.number="form.rotate_days" type="number" min="0" class="field" data-cursor="text" />
            <p class="subtle mt-1 text-xs">
              0 = manual only. Schedule it once your app re-reads the file (or is listed as a
              restart target).
            </p>
          </div>
        </div>
        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="createKeyring.isPending.value">
          Create keyring
        </BaseButton>
        <p class="subtle mt-2 text-xs">
          Version 1 is generated immediately. You never see the material — it goes sealed into the
          database and plaintext only into delivered volumes.
        </p>
      </form>

      <DataTable v-if="keyringsLoading" :columns="keyringColumns" :rows="[]" :row-key="() => ''" loading />

      <EmptyState
        v-else-if="!keyrings?.length && !adding"
        icon="key"
        title="No keyrings yet"
        body="A keyring gives an application a data-encryption key with a real rotation story: versioned material delivered into a volume, where the app encrypts with the current version and decrypts by the version id it stored beside each ciphertext."
      >
        <template #action>
          <BaseButton v-if="canEdit" intent="primary" size="md" @click="adding = true">
            <AppIcon name="plus" class="size-4" />
            Add keyring
          </BaseButton>
        </template>
      </EmptyState>

      <!-- The whole row opens the version timeline. It used to hang off the version COUNT alone —
           a dotted-underlined digit, the smallest target on the row and not one anybody reads as
           a control — so the timeline, which is where the kid an application stored stays
           findable forever, was effectively hidden. The count still toggles it, for anyone who
           learned that. -->
      <DataTable
        v-else-if="keyrings?.length"
        v-model:expanded="openTimelines"
        :columns="keyringColumns"
        :rows="keyrings"
        :row-key="(k) => k.id"
      >
        <template #cell-name="{ row: k }">
          {{ k.name }}
          <div class="subtle mt-0.5 truncate font-mono text-xs font-normal">
            {{ k.name }}.json · {{ k.name }}.current.key
          </div>
        </template>

        <template #cell-rotation="{ row: k }"><StatusPill :status="keyringStatus(k)" /></template>

        <template #cell-current="{ row: k }">
          <template v-if="activeVersion(k)">
            <span class="font-mono text-xs">{{ activeVersion(k)!.id }}</span>
            <span class="subtle ml-1 text-xs">({{ age(activeVersion(k)!.created_at) }})</span>
          </template>
          <span v-else class="subtle">—</span>
        </template>

        <template #cell-versions="{ row: k, expanded, toggle }">
          <button
            type="button"
            class="subtle font-mono text-xs underline decoration-dotted underline-offset-2"
            :aria-expanded="expanded"
            :aria-label="`${k.versions.length} version${k.versions.length === 1 ? '' : 's'} of ${k.name}: ${expanded ? 'hide' : 'show'} the timeline`"
            @click="toggle()"
          >
            {{ k.versions.length }}
          </button>
        </template>

        <template #cell-actions="{ row: k }">
          <div v-if="canEdit" class="flex items-center justify-end gap-1">
            <!-- Spins on its own row only: one rotation in flight used to grey out Rotate on
                 every keyring, which read as "rotation is unavailable" rather than "busy here". -->
            <BaseButton
              intent="secondary"
              size="xs"
              :loading="rotate.isPending.value && rotate.variables.value === k.id"
              :disabled="rotate.isPending.value && rotate.variables.value !== k.id"
              @click="onRotate(k)"
            >
              <AppIcon v-if="!(rotate.isPending.value && rotate.variables.value === k.id)" name="restart" class="size-3" />
              Rotate
            </BaseButton>
            <BaseButton
              intent="danger"
              size="xs"
              :loading="removeKeyring.isPending.value && removeKeyring.variables.value === k.id"
              :aria-label="`Delete ${k.name}`"
              title="Delete"
              @click="onRemoveKeyring(k)"
            >
              <AppIcon name="trash" class="size-3.5" />
            </BaseButton>
          </div>
        </template>

        <!-- The version timeline: the kid an app stored is findable here forever. -->
        <template #expanded="{ row: k }">
          <div class="space-y-1.5 pt-2">
            <div v-for="v in k.versions" :key="v.id" class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
              <code class="font-mono">{{ v.id }}</code>
              <StatusPill
                :status="
                  v.state === 'active'
                    ? { tone: 'success', label: 'Active' }
                    : v.state === 'decrypt_only'
                      ? { tone: 'accent', label: 'Decrypt only' }
                      : { tone: 'neutral', label: 'Retired' }
                "
              />
              <span class="subtle">created {{ new Date(v.created_at).toLocaleDateString() }}</span>
              <BaseButton
                v-if="canEdit && v.state === 'decrypt_only'"
                intent="danger"
                size="xs"
                :loading="retire.isPending.value && retire.variables.value?.vid === v.id"
                @click="onRetire(k, v)"
              >
                Retire
              </BaseButton>
            </div>
            <div v-if="canEdit" class="flex items-center gap-2 pt-2 text-xs">
              <label :for="`kr-sched-${k.id}`" class="subtle">Rotate every</label>
              <input
                :id="`kr-sched-${k.id}`"
                :value="k.rotate_days"
                type="number"
                min="0"
                class="field w-20 py-1 text-xs"
                data-cursor="text"
                @change="
                  updateSchedule.mutate({
                    id: k.id,
                    rotate_days: Number(($event.target as HTMLInputElement).value),
                  })
                "
              />
              <span class="subtle">days (0 = manual)</span>
            </div>
          </div>
        </template>
      </DataTable>
    </section>

    <!-- ── deliveries ──────────────────────────────────────────────────────── -->
    <section>
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="min-w-0">
          <h2 class="text-base font-semibold">Deliveries</h2>
          <p class="muted mt-0.5 max-w-2xl text-sm leading-relaxed">
            A delivery keeps a keyring current inside a named volume on a host — mount it
            read-only wherever you like; the files carry no paths. The app contract: encrypt with
            <code class="font-mono text-xs">keys[current]</code> from the
            <code class="font-mono text-xs">.json</code> and store that version id beside the
            ciphertext; decrypt by looking the stored id back up; re-read the file on a cadence
            that suits your rotation schedule, or list the container as a restart target.
          </p>
        </div>
        <div class="ml-auto">
          <BaseButton v-if="canEdit" :intent="addingDelivery ? 'secondary' : 'primary'" size="sm" @click="addingDelivery = !addingDelivery">
            <AppIcon v-if="!addingDelivery" name="plus" class="size-3.5" />
            {{ addingDelivery ? 'Cancel' : 'Add delivery' }}
          </BaseButton>
        </div>
      </div>

      <form v-if="addingDelivery" class="surface mb-5 rounded-[var(--radius-card)] p-5" @submit.prevent="createDelivery.mutate()">
        <div class="grid gap-4 sm:grid-cols-4">
          <div>
            <label for="kdl-keyring" class="mb-1.5 block text-sm font-medium">Keyring</label>
            <Select id="kdl-keyring" v-model="deliveryForm.keyring_id" required>
              <option value="" disabled>Choose a keyring…</option>
              <option v-for="k in keyrings" :key="k.id" :value="k.id">{{ k.name }}</option>
            </Select>
          </div>
          <div>
            <label for="kdl-env" class="mb-1.5 block text-sm font-medium">Host</label>
            <Select id="kdl-env" v-model="deliveryForm.env_id" required>
              <option value="" disabled>Choose a cluster…</option>
              <option v-for="e in envs" :key="e.id" :value="e.id">{{ e.name }}</option>
            </Select>
          </div>
          <div>
            <label for="kdl-volume" class="mb-1.5 block text-sm font-medium">Volume</label>
            <input id="kdl-volume" v-model="deliveryForm.volume" required class="field font-mono text-xs" data-cursor="text" />
          </div>
          <div>
            <label for="kdl-restart" class="mb-1.5 block text-sm font-medium">Restart after sync</label>
            <input id="kdl-restart" v-model="deliveryForm.restart_targets" placeholder="container names (optional)" class="field font-mono text-xs" data-cursor="text" />
            <p class="subtle mt-1 text-xs">Only for apps that read the key once at boot and never again.</p>
          </div>
        </div>
        <BaseButton type="submit" intent="primary" size="md" class="mt-4" :loading="createDelivery.isPending.value">
          Create delivery
        </BaseButton>
      </form>

      <DataTable v-if="deliveriesLoading" :columns="deliveryColumns" :rows="[]" :row-key="() => ''" loading />

      <DataTable v-else-if="deliveries?.length" :columns="deliveryColumns" :rows="deliveries" :row-key="(d) => d.id">
        <template #cell-name="{ row: d }">
          {{ d.keyring_name || d.keyring_id }}
          <span class="subtle font-normal">→ {{ d.volume }} on {{ d.env_name || d.env_id }}</span>
          <div v-if="d.last_error" class="mt-0.5 truncate text-xs font-normal" :style="{ color: 'var(--danger)' }" :title="d.last_error">{{ d.last_error }}</div>
        </template>
        <template #cell-status="{ row: d }"><StatusPill :status="deliveryStatus(d)" /></template>
        <template #cell-synced="{ row: d }">
          <time v-if="d.synced_at" class="subtle" :title="d.synced_at">{{ new Date(d.synced_at).toLocaleString() }}</time>
          <span v-else class="subtle">never</span>
        </template>
        <template #cell-actions="{ row: d }">
          <div v-if="canEdit" class="flex items-center justify-end gap-1">
            <BaseButton intent="secondary" size="xs" :disabled="syncDelivery.isPending.value" @click="syncDelivery.mutate(d.id)">
              <AppIcon name="restart" class="size-3" />
              Sync now
            </BaseButton>
            <BaseButton intent="danger" size="xs" :disabled="removeDelivery.isPending.value" :aria-label="`Delete this delivery`" title="Delete" @click="onRemoveDelivery(d)">
              <AppIcon name="trash" class="size-3.5" />
            </BaseButton>
          </div>
        </template>
      </DataTable>
      <p v-else-if="!addingDelivery" class="muted text-sm">No deliveries yet.</p>
    </section>
  </div>
</template>
