import { computed, nextTick, reactive } from 'vue'
import type { WritableComputedRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQuery, LocationQueryValue, LocationQueryValueRaw } from 'vue-router'

/**
 * View state that lives in the URL: filters, sort, the open tab, the page size.
 *
 * If it is not in the URL, a reload forgets it, Back cannot undo it, and "look at this" in a
 * chat sends somebody to a different screen from the one you were looking at. So list and
 * detail views keep this state in `route.query` and read it back as typed refs:
 *
 *   const qs = useQueryState({
 *     q: query.string(),
 *     state: query.oneOf(['all', 'failed', 'running'] as const, 'all'),
 *     size: query.number(50),
 *     mine: query.bool(),
 *     tag: query.list(),
 *   })
 *   qs.state.value = 'failed'   // → ?state=failed
 *   qs.state.value = 'all'      // → the key is removed: defaults never reach the URL
 *
 * Writes use `router.replace`, not `push`: typing a search must not leave thirty history
 * entries for Back to walk through.
 *
 * Writes made in the same tick are merged into ONE navigation. Without that, setting two
 * refs back to back (say, a filter and the page size) gives two `replace` calls that each
 * start from the query as it was before either, and the second one undoes the first.
 */

type Raw = LocationQueryValue | LocationQueryValue[] | undefined

export interface QueryField<T> {
  default: T
  parse(raw: Raw): T
  /** undefined drops the key. */
  serialize(value: T): LocationQueryValueRaw | LocationQueryValueRaw[] | undefined
}

function first(raw: Raw): string | undefined {
  const v = Array.isArray(raw) ? raw[0] : raw
  return v ?? undefined
}

function same(a: unknown, b: unknown): boolean {
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((x, i) => x === b[i])
  return a === b
}

/** Field constructors for `useQueryState`. */
export const query = {
  string(def = ''): QueryField<string> {
    return {
      default: def,
      parse: (raw) => first(raw) ?? def,
      serialize: (v) => (v === def ? undefined : v),
    }
  },

  /**
   * One of known values — strings or numbers. Anything else in the URL (a stale link, a typo,
   * `?size=9999` aimed at the server) reads as the default. Prefer it to `number` for a page
   * size: an unconstrained one goes straight to the server, and a select cannot show it.
   */
  oneOf<const V extends string | number>(values: readonly V[], def: V): QueryField<V> {
    return {
      default: def,
      parse: (raw) => {
        const v = first(raw)
        return values.find((x) => String(x) === v) ?? def
      },
      serialize: (v) => (v === def ? undefined : String(v)),
    }
  },

  number(def = 0): QueryField<number> {
    return {
      default: def,
      parse: (raw) => {
        const v = first(raw)
        if (v === undefined || v === '') return def
        const n = Number(v)
        return Number.isFinite(n) ? n : def
      },
      serialize: (v) => (v === def ? undefined : String(v)),
    }
  },

  /** `1`/`0` in the URL; `true`/`false` are read too, because people type them. */
  bool(def = false): QueryField<boolean> {
    return {
      default: def,
      parse: (raw) => {
        const v = first(raw)
        if (v === '1' || v === 'true') return true
        if (v === '0' || v === 'false') return false
        return def
      },
      serialize: (v) => (v === def ? undefined : v ? '1' : '0'),
    }
  },

  /** Repeated keys, `?tag=a&tag=b`. Empty list is the default and leaves no key. */
  list(): QueryField<string[]> {
    return {
      default: [],
      parse: (raw) => {
        if (raw === undefined || raw === null) return []
        return (Array.isArray(raw) ? raw : [raw]).filter((v): v is string => !!v)
      },
      serialize: (v) => (v.length ? v : undefined),
    }
  },
}

type Schema = Record<string, QueryField<any>>
type Value<F> = F extends QueryField<infer T> ? T : never

export type QueryState<S extends Schema> = { [K in keyof S]: WritableComputedRef<Value<S[K]>> } & {
  /** Put the named fields (all of them, with no names) back to their defaults, in one navigation. */
  $reset(...keys: (keyof S)[]): void
  /** True when the named fields (all, with no names) are at their defaults. Reactive. */
  $isDefault(...keys: (keyof S)[]): boolean
}

export interface QueryStateOptions {
  /**
   * Prepended to every URL key, so two views on one page (sibling tabs, a list inside a detail
   * page) can both have a `q` without overwriting each other: `{ prefix: 'logs.' }` → `?logs.q=`.
   */
  prefix?: string
}

export function useQueryState<S extends Schema>(schema: S, options: QueryStateOptions = {}): QueryState<S> {
  const urlKey = (k: string) => (options.prefix ?? '') + k
  const route = useRoute()
  const router = useRouter()

  // Writes not yet in route.query. Reads see them straight away, so a v-model reads back what
  // was just typed instead of the old value until the navigation settles.
  const pending = reactive<Record<string, unknown>>({})
  let flushing = false

  function flush() {
    flushing = false
    const next: LocationQuery = { ...route.query }
    for (const [k, v] of Object.entries(pending)) {
      const s = schema[k].serialize(v)
      if (s === undefined) delete next[urlKey(k)]
      else next[urlKey(k)] = s as LocationQuery[string]
    }
    const done = () => {
      for (const k of Object.keys(pending)) delete pending[k]
    }
    router.replace({ query: next }).then(done, done)
  }

  function write(key: string, value: unknown) {
    pending[key] = value
    if (!flushing) {
      flushing = true
      void nextTick(flush)
    }
  }

  function read(key: string): unknown {
    if (key in pending) return pending[key]
    return schema[key].parse(route.query[urlKey(key)])
  }

  const out: Record<string, unknown> = {}
  for (const key of Object.keys(schema)) {
    out[key] = computed({
      get: () => read(key),
      set: (v) => {
        if (!same(v, read(key))) write(key, v)
      },
    })
  }

  const names = (keys: (keyof S)[]) => (keys.length ? keys : Object.keys(schema)) as string[]

  out.$reset = (...keys: (keyof S)[]) => {
    for (const k of names(keys)) {
      if (!same(read(k), schema[k].default)) write(k, schema[k].default)
    }
  }
  out.$isDefault = (...keys: (keyof S)[]) => names(keys).every((k) => same(read(k), schema[k].default))

  return out as QueryState<S>
}
