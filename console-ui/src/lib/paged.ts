import { computed, getCurrentScope, onScopeDispose, ref, shallowRef, toValue, watch } from 'vue'
import type { MaybeRefOrGetter } from 'vue'

/**
 * One cursor-paged list: the state machine every list view used to rebuild by hand.
 *
 * Cursor APIs answer "give me the page after THIS token" and never "give me page 7", so the
 * only way back is to remember the tokens that got you here. The stack below is that memory:
 * `tokens[i]` is what loaded page i (page 0 is loaded with no token), so Prev re-asks for the
 * previous token instead of pretending the API can count backwards.
 *
 * What it deliberately does NOT know: the shape of anybody's API. The page size, the filter
 * fields and what the token parameter is called all live in the caller's `params` and
 * `fetch`. This composable only owns ordering, cancellation and the token stack.
 *
 * Behaviour that each hand-rolled copy got wrong at least once:
 *
 * - **Stale responses.** Type "al", then "ali": the "al" request can land second and paint
 *   the wrong rows under the right filter. Every load aborts the one before it, and a
 *   response that arrives after it was superseded is dropped even if `fetch` ignored the
 *   signal.
 * - **Changed filters keep the cursor.** A token belongs to the query that produced it; sent
 *   with different filters it means nothing, or worse, something. Any change to `params`
 *   drops the stack and starts again from page 0.
 * - **Reload blanks the table.** `items` keeps the previous page while the next one loads, so
 *   the table can dim rather than collapse to "Loading…" and jump the scroll position.
 * - **Nothing loads until you press a button.** It loads as soon as it is created.
 * - **Polling flickers.** `refresh({ quiet: true })` re-asks for the page you are on without
 *   the loading dim, for a list that watches something change (a running job, every few
 *   seconds). A quiet refresh that fails leaves rows and error as they were — one dropped poll
 *   is not worth replacing a good table with an error — and one that would collide with a load
 *   the person started (Next, a filter) is skipped: theirs wins. `token` is the cursor of the
 *   current page, for a caller that needs to ask for it itself.
 */
export interface Page<T> {
  items: T[]
  /** The cursor for the page after this one. Empty, null or absent: this is the last page. */
  next?: string | null
  /** The server's count (often an estimate) of the whole result, when it gives one. */
  total?: number | null
}

export interface PagedListOptions<P, T> {
  /** Everything that defines the query, except the cursor. A change resets to page 0. */
  params: MaybeRefOrGetter<P>
  /**
   * Fetch one page. `token` is undefined for the first page. Pass `signal` to the request so a
   * superseded one is actually cancelled; if the transport cannot take one, the stale response
   * is still discarded.
   */
  fetch: (params: P, token: string | undefined, signal: AbortSignal) => Promise<Page<T>>
  /** Load straight away. Default true; false waits for the first `refresh()` or `reload()`. */
  immediate?: boolean
  /**
   * While this returns false nothing is fetched and the list is empty — for a list that cannot
   * be asked for until something is chosen (a parent, a scope). Turning true loads page 0.
   */
  enabled?: MaybeRefOrGetter<boolean>
}

export function usePagedList<P, T>(opts: PagedListOptions<P, T>) {
  const items = shallowRef<T[]>([])
  const loading = ref(false)
  const error = shallowRef<unknown>(null)
  const total = ref<number | undefined>(undefined)
  /** True once any page has come back, so "no rows" can be told apart from "not asked yet". */
  const loaded = ref(false)

  // tokens[i] loaded page i; starts[i] is how many rows came before page i.
  const tokens = ref<(string | undefined)[]>([undefined])
  const starts = ref<number[]>([0])
  const nextToken = ref<string | undefined>(undefined)

  const page = computed(() => tokens.value.length - 1)
  /** The cursor that loaded the current page; undefined on page 0. */
  const token = computed(() => tokens.value[page.value])
  const hasPrev = computed(() => page.value > 0)
  const hasNext = computed(() => !!nextToken.value)
  /** 1-based index of the first row on this page, for "51–100 of ~1,240". */
  const rangeStart = computed(() => starts.value[page.value] + 1)
  const count = computed(() => items.value.length)

  let controller: AbortController | undefined
  let seq = 0

  const isEnabled = () => (opts.enabled === undefined ? true : !!toValue(opts.enabled))

  async function load(quiet = false) {
    if (!isEnabled()) {
      if (!quiet) clear()
      return
    }
    // A visible load in flight is the person's own action; a background poll does not cut in.
    if (quiet && loading.value) return
    controller?.abort()
    const ac = new AbortController()
    controller = ac
    const mine = ++seq

    if (!quiet) {
      loading.value = true
      error.value = null
    }
    try {
      const res = await opts.fetch(toValue(opts.params), tokens.value[page.value], ac.signal)
      if (mine !== seq) return
      items.value = res.items ?? []
      nextToken.value = res.next || undefined
      total.value = res.total ?? undefined
      loaded.value = true
      error.value = null
    } catch (e) {
      // An abort is this composable cancelling its own request, not something to show; a
      // failed background poll keeps what is on screen.
      if (mine !== seq || ac.signal.aborted || quiet) return
      error.value = e
    } finally {
      if (mine === seq && !quiet) loading.value = false
    }
  }

  function next() {
    if (!nextToken.value || loading.value) return
    starts.value = [...starts.value, starts.value[page.value] + items.value.length]
    tokens.value = [...tokens.value, nextToken.value]
    return load()
  }

  function prev() {
    if (!hasPrev.value || loading.value) return
    tokens.value = tokens.value.slice(0, -1)
    starts.value = starts.value.slice(0, -1)
    return load()
  }

  /**
   * Reload the page you are on: after a mutation, or to retry a failed load. `quiet`: in the
   * background, for polling — no dim, a failure keeps what is shown, skipped while a visible
   * load is running.
   */
  function refresh(o?: { quiet?: boolean }) {
    return load(!!o?.quiet)
  }

  /**
   * Forget everything and load nothing: for when the thing the list belongs to changed (another
   * environment, another tenant) and showing the old rows, even dimmed, would be showing the
   * wrong thing. The next `reload()` — or the next params change — loads again.
   */
  function clear() {
    seq++
    controller?.abort()
    loading.value = false
    items.value = []
    error.value = null
    total.value = undefined
    loaded.value = false
    tokens.value = [undefined]
    starts.value = [0]
    nextToken.value = undefined
  }

  /** Back to page 0 and load it. */
  function reload() {
    tokens.value = [undefined]
    starts.value = [0]
    nextToken.value = undefined
    return load()
  }

  // Compare by value, not identity: a computed that rebuilds an equal params object on every
  // unrelated change would otherwise throw the person back to page 1 for nothing.
  watch(
    () => `${isEnabled()}|${JSON.stringify(toValue(opts.params))}`,
    () => void reload(),
    { immediate: opts.immediate ?? true },
  )

  if (getCurrentScope()) {
    onScopeDispose(() => {
      seq++
      controller?.abort()
    })
  }

  return {
    items,
    loading,
    error,
    total,
    loaded,
    page,
    token,
    hasPrev,
    hasNext,
    rangeStart,
    count,
    next,
    prev,
    refresh,
    reload,
    clear,
  }
}
