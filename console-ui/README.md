# @mnshahawy/daffa-console-ui

The shared component kit for Daffa-family operations consoles — Daffa itself
and any other single-binary Go + Vue console that wants the same grammar: quiet chrome,
one status vocabulary, one action grammar, colour that always means something.

Extracted from Daffa's `web/src` after a second console forked the same
components file-for-file. The fork proved the components were stable; this package stops
the copies drifting.

## What's in it

- **`styles/tokens.css`** — the full colour system (accent ramp, surfaces, status tones,
  radii, shadows, dark mode), parameterized on five hue variables so each console keeps
  its own brand. See the header comment for the knobs.
- **`styles/fonts.css`** — IBM Plex Sans Variable + IBM Plex Mono, bundled woff2, latin only.
- **`styles/base.css`** — Tailwind v4 layer: cursor grammar, focus ring, `surface` /
  `card` / `eyebrow` / `field` / `pulse-ring` / `appear` / `skeleton` utilities, and the `.btn` action
  grammar (primary / secondary / ghost / caution / danger / danger-solid × xs / sm / md).
- **Components** — `BaseButton`, `ComboBox`, `SearchInput`, `SecretInput`,
  `ListInput` (a `string[]` edited as removable chips, instead of a text field with a
  separator rule in the hint underneath), `Modal`, `WizardModal` (one long ordered form
  split into steps, with a rail that says how many there are before you commit to the
  first — for a dialog that has outgrown a screen, never for an unordered form),
  `DropdownMenu`, `RowMenu` (a row's actions: `inline` ones as buttons, the rest behind a
  kebab, coloured by what they cost, all folded in on a phone; arrow-key menu), `Skeleton`
  (placeholder lines at the shape of what is loading), `PageHeader`,
  `StatusPill`, `EmptyState`, `AppIcon` (+
  `iconPaths`), `CopyButton`, `Spinner`, `RailItem`, `ThemeToggle`, and the singleton
  hosts `ToastHost` / `ConfirmHost`. Overlays share one layer stack (`openLayer`): Escape
  closes the topmost only, wherever focus is; dialogs take focus on open, keep Tab inside,
  and hand focus back on close.
- **`Switch`** — on/off for settings and filters that apply immediately (`role="switch"`,
  label and description, `sm`/`md`). Checkboxes stay for picking items and for form fields
  that wait for a submit.
- **`Select`** — themed listbox with the native `<option>`/`<optgroup>` API, or an `options`
  prop for descriptions, groups, disabled-with-reason, hidden search keywords and per-label
  `dir`. The list is as wide as its widest option (at least the trigger, at most the
  viewport); `fit` sizes the trigger the same way. A search box appears from 8 options
  (`searchable` forces it); `load(query)` makes it an async lookup; `multiple` takes an
  array model and shows chips. `#option="{ option, active, selected }"` and `#value="{ option,
  label }"` render rich rows and a rich trigger (a pill, a mono id; `#value` only when the
  value resolves to an option or to `valueLabel`); `clearable` adds a clear
  button (model → `null`); `freeEntry` + `validate` offer "Use “<text>”" for a value the list
  does not have; `#empty="{ query }"` replaces "No matches".
- **Lists** — `DataTable` (declared columns, `#cell-<key>` slots, server-side sort,
  dim-while-reloading, row links via `rowTo`, optional `v-model:selected` behind a
  Select/Done toggle (`v-model:selecting`), tabular digits, `primary` / `mono` columns,
  `hideBelow` / `hideLabel` / `reveal` (hover-only row actions), rows that open in place
  (`#expanded` + `v-model:expanded`, `expandOne`), a `current` row (accent edge,
  `aria-current`), `rowStyle`, display-only order (`sortable: { fixed: 'asc' }`: arrow and
  `aria-sort`, no button), a first-click direction (`sortable: { first: 'desc' }`), `caption` / `#caption` (how to read the list, above the header), `captionHint` (a skippable caveat behind an info button), `@reset-sort` (while a sort is set, the caption row offers the way back to a default order no column shows; `defaultOrder` names it; `defaultSort` hides it at a default a column shows). `@row`, `@retry` and `@reset-sort` may be bound conditionally,
  `#empty` / `#error` / `#footer`), `Pager` (cursor Prev/Next, page size, "51–100 of ~1,240"),
  `FilterBar` (search · filters · clear · actions in one row), `FilterField` (inline label for a filter control) and `QuickFilters`
  (segmented, `aria-pressed`, optional counts).
- **Detail pages** — `DetailHeader` (PageHeader + status pills beside the title + a
  key-facts row + actions), `KeyValueList` (`<dl>` grid: mono, copy, links, a dash for
  empty, `#value-<key>` overrides), `Tabs` (lazy panels as `#<key>` slots kept alive once
  opened — or unmounted on leave, per tab, for live streams — counts with a tone, optional
  `syncQuery: 'tab'`; the strip scrolls sideways rather than wrapping, `wrap` to opt out). `PageHeader` gained a `#meta`
  slot beside the title and a default slot under the description.
- **Object state** — `useResource` (one object or a small unpaged read: loading, error,
  `notFound` kept apart from failure, `refresh`, `enabled`).
- **List state** — `usePagedList` (cursor token stack, stale-request cancellation, resets on
  param change; `refresh({ quiet: true })` re-polls the current page with no dim and keeps
  the table on a failed poll; `token` is the current page's cursor; knows nothing about your API) and `useQueryState` (typed refs two-way bound to
  `route.query`; defaults stay out of the URL; same-tick writes merge into one
  `router.replace`).

  ```ts
  const qs = useQueryState({ q: query.string(), size: query.number(50) })
  const list = usePagedList({
    params: () => ({ q: qs.q.value, size: qs.size.value }),
    fetch: (p, token, signal) => api.things({ ...p, token }, { signal })
      .then((r) => ({ items: r.things, next: r.next_token, total: r.total })),
  })
  ```
  ```vue
  <FilterBar :active="!qs.$isDefault('q')" @clear="qs.$reset('q')">
    <template #search><SearchInput v-model="qs.q.value" /></template>
  </FilterBar>
  <DataTable :columns :rows="list.items.value" :row-key="(r) => r.id"
             :loading="list.loading.value" :error="list.error.value" :row-to="(r) => `/things/${r.id}`">
    <template #footer>
      <Pager v-model:page-size="qs.size.value" :has-prev="list.hasPrev.value" :has-next="list.hasNext.value"
             :loading="list.loading.value" :range-start="list.rangeStart.value" :count="list.count.value"
             :total-estimate="list.total.value" @prev="list.prev" @next="list.next" />
    </template>
  </DataTable>
  ```
- **`Timeline`** — a history, one event per row: a narrow time column (absolute, relative
  beneath; `#time` to replace), a rail with a `tone`-coloured dot, then `#title` / `#meta` /
  `#body`. `order: 'newest-first' | 'oldest-first'` sorts by `at` and captions it; `dense`
  for panels. An item with no (or an unparseable) `at` shows `unknownLabel` ("Time unknown")
  and sorts last in either order. An `<ol>` with `<time datetime>`.
- **Channels** — `toast` (transient feedback, errors linger), `confirm` (typed/checkbox
  confirm flow), `theme` (system/light/dark with per-app storage key).
- **Helpers** — `hasCap` (BigInt capability masking), `setTitle`, `ago` / `bytes` /
  `duration` / `daysLeft` formatters, the `Tone`/`Status` vocabulary.

Distributed as **source**. Consumers compile the `.vue` files with their own Vite + Vue
plugin — no build step here, no double-compiled runtime, and the embedded-binary use case
keeps full tree-shaking.

## Using it

Published to the **GitHub Packages** npm registry, not npmjs.com, so the scope has to be
pointed at it — and GitHub Packages requires a token even for reading a public package.
A personal access token with `read:packages` is enough; in CI, `GITHUB_TOKEN` works.

```ini
# .npmrc (consumer, next to package.json)
@mnshahawy:registry=https://npm.pkg.github.com
//npm.pkg.github.com/:_authToken=${GITHUB_TOKEN}
```

```jsonc
// package.json (published) …
"dependencies": { "@mnshahawy/daffa-console-ui": "^0.1.0" }
// … or, inside this repo / a sibling checkout (no registry, no token):
"dependencies": { "@mnshahawy/daffa-console-ui": "file:../daffa/console-ui" }
```

App stylesheet (order matters — tokens and fonts are plain CSS, `base.css` needs Tailwind):

```css
@import 'tailwindcss';

/* Your brand: Daffa indigo 285 / marine 198; a lapis/sand brand might be 258 / 85 ×0.65. */
:root {
  --ui-hue: 285;
  --ui-hue-2: 198;
  --ui-chroma-2: 1;
  --ui-hue-neutral: 265;
  --ui-hue-rail: 275;
}

@import '@mnshahawy/daffa-console-ui/styles/tokens.css';
@import '@mnshahawy/daffa-console-ui/styles/fonts.css';
@import '@mnshahawy/daffa-console-ui/styles/base.css';

/* Tailwind must scan the package source for the utilities its components use. */
@source '../node_modules/@mnshahawy/daffa-console-ui/src';

@theme {
  --font-sans: 'IBM Plex Sans Variable', ui-sans-serif, system-ui, sans-serif;
  --font-mono: 'IBM Plex Mono', ui-monospace, 'SF Mono', monospace;
}
```

App startup:

```ts
import { initTheme, setAppName } from '@mnshahawy/daffa-console-ui'

setAppName('Acme Console')
initTheme({ storageKey: 'acme.theme' })
```

Mount `ToastHost` and `ConfirmHost` exactly once, in `App.vue`.

## What stays in the app

The generated `api.ts` / `caps.ts`, `nav.ts`, the session store, the router, `AppShell`
(built from `RailItem`s), brand marks, and every domain component. The rule of thumb: if
it names a domain noun (container, mailbox, cell), it does not belong here.

## Versioning / publishing

Published to GitHub Packages from this repo's release workflow alongside the Daffa image,
under the same version number, authenticated with the workflow's own `GITHUB_TOKEN` — there
is no npm publish secret to rotate, and the package is owned by the repository that builds
it. Consumers pin a caret range; breaking component API changes are a major bump like
anywhere else.
