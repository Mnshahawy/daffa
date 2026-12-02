import { getCurrentScope, onScopeDispose, ref, shallowRef, toValue, watch } from 'vue'
import type { MaybeRefOrGetter } from 'vue'

/**
 * One thing loaded from the server: an object for a detail page, or a small read that is not
 * paged. The sibling of `usePagedList`, with the same rules — loads when created, reloads when
 * `params` change by value, drops a response that was overtaken, cancels on unmount.
 *
 * It separates NOT FOUND from FAILED, because a detail page must say different things: "this
 * no longer exists" (followed a stale link; offer the way back to the list) is not "the server
 * is unwell" (offer Retry). `isNotFound` decides which an error is; the default reads an
 * HTTP-style `status === 404`, and a caller whose transport reports it differently passes its
 * own test.
 *
 *   const project = useResource({ params: () => route.params.id, fetch: (id, signal) => api.project(id, { signal }) })
 *   // project.data, project.loading, project.error, project.notFound, project.refresh()
 */
export interface ResourceOptions<P, T> {
  /** What identifies the thing. Omit for a read that takes nothing. */
  params?: MaybeRefOrGetter<P>
  fetch: (params: P, signal: AbortSignal) => Promise<T>
  /** While false, nothing is fetched and `data` is cleared. */
  enabled?: MaybeRefOrGetter<boolean>
  isNotFound?: (e: unknown) => boolean
}

const defaultNotFound = (e: unknown) =>
  !!e && typeof e === 'object' && (e as { status?: unknown }).status === 404

export function useResource<P = void, T = unknown>(opts: ResourceOptions<P, T>) {
  const data = shallowRef<T | undefined>(undefined)
  const loading = ref(false)
  const error = shallowRef<unknown>(null)
  const notFound = ref(false)
  /** True once a load has finished either way, so "nothing yet" differs from "nothing". */
  const settled = ref(false)

  const isEnabled = () => (opts.enabled === undefined ? true : !!toValue(opts.enabled))
  const isNotFound = opts.isNotFound ?? defaultNotFound

  let controller: AbortController | undefined
  let seq = 0
  let lastKey: string | undefined

  async function load() {
    controller?.abort()
    const mine = ++seq
    if (!isEnabled()) {
      data.value = undefined
      loading.value = false
      error.value = null
      notFound.value = false
      settled.value = false
      return
    }
    const ac = new AbortController()
    controller = ac
    loading.value = true
    try {
      const res = await opts.fetch(toValue(opts.params) as P, ac.signal)
      if (mine !== seq) return
      data.value = res
      error.value = null
      notFound.value = false
    } catch (e) {
      if (mine !== seq || ac.signal.aborted) return
      notFound.value = isNotFound(e)
      error.value = notFound.value ? null : e
    } finally {
      if (mine === seq) {
        loading.value = false
        settled.value = true
      }
    }
  }

  // A different object (not a refresh of the same one) must not show the old one meanwhile.
  watch(
    () => `${isEnabled()}|${JSON.stringify(toValue(opts.params) ?? null)}`,
    (key) => {
      if (lastKey !== undefined && key !== lastKey) {
        data.value = undefined
        settled.value = false
      }
      lastKey = key
      void load()
    },
    { immediate: true },
  )

  if (getCurrentScope()) {
    onScopeDispose(() => {
      seq++
      controller?.abort()
    })
  }

  return { data, loading, error, notFound, settled, refresh: load }
}
