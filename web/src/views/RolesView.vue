<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { daffa, type Role } from '@/lib/api'
import { Cap } from '@/lib/caps'
import { useSession } from '@/stores/session'
import CapabilityMatrix from '@/components/CapabilityMatrix.vue'
import {
  AppIcon,
  BaseButton,
  DataTable,
  EmptyState,
  confirm,
  defineColumns,
  toast,
} from '@mnshahawy/daffa-console-ui'

const session = useSession()
const qc = useQueryClient()

const canEdit = computed(() => session.can(Cap.RolesEdit))

const { data: roles, isLoading, error: rolesError, refetch } = useQuery({
  queryKey: ['roles'],
  queryFn: daffa.roles,
})

const columns = computed(() =>
  defineColumns([
    { key: 'name', label: 'Role', width: 'stretch', primary: true },
    { key: 'members', label: 'Members', align: 'end', width: '6rem', hideBelow: 'sm' },
    { key: 'grants', label: 'Grants', width: '18rem', hideBelow: 'sm' },
    ...(canEdit.value
      ? [{ key: 'actions', label: 'Actions', hideLabel: true, align: 'end' as const, reveal: true }]
      : []),
  ]),
)

// The editor opens above the list. Clicking Edit on a role near the bottom of a long list
// opened it off screen, so the click looked like it did nothing; bring it into view.
const editor = ref<HTMLElement>()
async function reveal() {
  await nextTick()
  editor.value?.scrollIntoView({ block: 'start', behavior: 'smooth' })
  editor.value?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true })
}
const { data: capabilities } = useQuery({
  queryKey: ['capabilities'],
  queryFn: daffa.capabilities,
})

const editing = ref<Role | null>(null)
const creating = ref(false)
const busy = ref(false)

const form = ref({ name: '', description: '', cap_names: [] as string[] })

function startCreate() {
  creating.value = true
  editing.value = null
  form.value = { name: '', description: '', cap_names: [] }
  void reveal()
}

function startEdit(r: Role) {
  creating.value = false
  editing.value = r
  form.value = { name: r.name, description: r.description, cap_names: [...r.cap_names] }
  void reveal()
}

function cancel() {
  creating.value = false
  editing.value = null
}

async function save() {
  busy.value = true
  try {
    if (editing.value) {
      await daffa.updateRole(editing.value.id, form.value)
    } else {
      await daffa.createRole(form.value)
    }
    await qc.invalidateQueries({ queryKey: ['roles'] })
    // The person editing may have just changed their OWN permissions. Re-read them, or
    // the UI keeps showing buttons they no longer have.
    await session.refresh()
    cancel()
    toast.ok('Role saved.')
  } catch (e) {
    toast.err(e, 'Could not save the role.')
  } finally {
    busy.value = false
  }
}

async function remove(r: Role) {
  // Who actually loses something is the whole question, and it is knowable — so say it, and
  // say it in people rather than in rows. A role nobody holds is a different act from one
  // that will strip four people of everything it grants, and only the second is worth making
  // someone type the name out.
  const ok = await confirm({
    title: `Delete the role “${r.name}”?`,
    body:
      r.members > 0
        ? `${r.members} ${r.members === 1 ? 'person holds' : 'people hold'} it and will lose everything it grants, on every cluster, the moment you delete it. Their accounts stay; their access does not.`
        : 'Nobody holds it, so nobody loses access. It cannot be brought back — the capabilities would have to be ticked again from scratch.',
    confirmLabel: 'Delete role',
    intent: 'danger',
    typeToConfirm: r.members > 0 ? r.name : undefined,
  })
  if (!ok) return

  try {
    await daffa.deleteRole(r.id)
    await qc.invalidateQueries({ queryKey: ['roles'] })
    await session.refresh()
    toast.ok('Role deleted.')
  } catch (e) {
    toast.err(e, 'Could not delete the role.')
  }
}
</script>

<template>
  <div>
    <!-- A settings sub-page sits under the Settings title, so it gets a section heading rather
         than a second <h1> competing with it. -->
    <div class="mb-5 flex flex-wrap items-start gap-x-3 gap-y-2">
      <div class="min-w-0">
        <h2 class="text-base font-semibold">Roles</h2>
        <p class="muted mt-0.5 text-sm">
          A role is a set of capabilities. What someone may do is the union of every role they
          hold.
        </p>
      </div>

      <div class="ml-auto shrink-0">
        <BaseButton v-if="canEdit && !creating && !editing" intent="primary" @click="startCreate">
          <AppIcon name="plus" class="size-4" />
          New role
        </BaseButton>
      </div>
    </div>

    <!-- Editor -->
    <div
      v-if="creating || editing"
      ref="editor"
      class="surface mb-6 scroll-mt-4 rounded-[var(--radius-card)] p-5"
    >
      <p class="mb-4 text-sm font-medium">
        {{ editing ? `Edit “${editing.name}”` : 'New role' }}
      </p>

      <div class="mb-5 grid gap-4 sm:grid-cols-2">
        <div>
          <label for="role-name" class="mb-1.5 block text-sm font-medium">Name</label>
          <input
            id="role-name"
            v-model="form.name"
            placeholder="Deployers"
            class="field"
            data-cursor="text"
          />
        </div>
        <div>
          <label for="role-desc" class="mb-1.5 block text-sm font-medium">Description</label>
          <input
            id="role-desc"
            v-model="form.description"
            placeholder="Can deploy stacks, but not touch backups"
            class="field"
            data-cursor="text"
          />
        </div>
      </div>

      <CapabilityMatrix
        v-if="capabilities"
        v-model="form.cap_names"
        :areas="capabilities.areas"
        :capabilities="capabilities.capabilities"
      />

      <div class="mt-5 flex gap-2">
        <BaseButton
          intent="primary"
          size="md"
          :disabled="!form.name"
          :loading="busy"
          @click="save"
        >
          Save role
        </BaseButton>
        <BaseButton intent="secondary" size="md" @click="cancel">Cancel</BaseButton>
      </div>
    </div>

    <!-- List -->
    <EmptyState
      v-if="roles && !roles.length && !creating"
      icon="check"
      title="No roles yet"
      body="A role bundles the capabilities someone is trusted with — deploy stacks, read logs, open a shell. Nobody can be granted anything until one exists."
    >
      <template #action>
        <BaseButton v-if="canEdit" intent="primary" size="md" @click="startCreate">
          <AppIcon name="plus" class="size-4" />
          New role
        </BaseButton>
      </template>
    </EmptyState>

    <DataTable
      v-else-if="isLoading || rolesError || roles?.length"
      :columns="columns"
      :rows="roles ?? []"
      :row-key="(r) => r.id"
      :loading="isLoading"
      :error="rolesError ? 'Could not load the roles.' : undefined"
      :row-class="(r) => (editing?.id === r.id ? 'bg-[var(--accent-soft)]' : '')"
      @retry="refetch()"
    >
      <template #cell-name="{ row: r }">
        <div class="flex flex-wrap items-center gap-2">
          <span>{{ r.name }}</span>
          <span
            v-if="r.is_admin"
            class="rounded-md px-1.5 py-0.5 text-xs font-medium"
            :style="{ background: 'var(--accent-soft)', color: 'var(--accent-text)' }"
          >
            every capability
          </span>
          <span v-if="r.builtin" class="subtle text-xs font-normal">built in</span>
        </div>
        <p v-if="r.description" class="muted mt-0.5 text-sm font-normal">{{ r.description }}</p>
      </template>

      <template #cell-members="{ row: r }">
        <span :class="!r.members && 'subtle'">{{ r.members }}</span>
      </template>

      <template #cell-grants="{ row: r }">
        <span v-if="r.is_admin" class="muted text-xs">
          everything, including capabilities added in future versions
        </span>
        <span v-else-if="r.cap_names.length" class="muted text-xs">
          {{ r.cap_names.length }} {{ r.cap_names.length === 1 ? 'capability' : 'capabilities' }}
        </span>
        <span v-else class="text-xs" :style="{ color: 'var(--warn)' }">
          no capabilities — this role grants nothing
        </span>
      </template>

      <template #cell-actions="{ row: r }">
        <div class="flex items-center justify-end gap-1">
          <!-- The Admin role is all-capabilities by definition; a checkbox grid for it would be a
               grid that does nothing. -->
          <BaseButton v-if="!r.is_admin" intent="secondary" size="xs" @click="startEdit(r)">
            <AppIcon name="pencil" class="size-3" />
            Edit
          </BaseButton>
          <BaseButton v-if="!r.builtin" intent="danger" size="xs" @click="remove(r)">
            <AppIcon name="trash" class="size-3" />
            Delete
          </BaseButton>
        </div>
      </template>
    </DataTable>
  </div>
</template>
