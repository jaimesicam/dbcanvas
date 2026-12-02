import { useState } from 'react'
import { Icon } from './Icons.jsx'

// NotFound.jsx — what an address that names no page opens. The hash picks the page
// (lib/route.js hashPage), and anything can be typed or linked there: a page that was
// renamed, one hidden from this account, a typo. Falling back to the first page would make such
// an address open a second copy of that page under a title that does not match, so an
// unknown id gets a page of its own that says so and offers the page finder.

// pageMeta is the nav entry for a page id, or the not-found entry when there is none.
export function pageMeta(nav, id) {
  return nav.find((n) => n.id === id) ?? {
    id, label: 'Page not found', icon: 'Search', hint: `No page called “${id}”`, notFound: true,
  }
}

// PageFinder is a search box over the pages with the matches under it; Enter opens the first.
export function PageFinder({ items, onPick, autoFocus = false, placeholder = 'Find a page…' }) {
  const [q, setQ] = useState('')
  const needle = q.trim().toLowerCase()
  const filtered = items.filter((i) => `${i.label} ${i.hint || ''}`.toLowerCase().includes(needle))
  return (
    <div className="overflow-hidden rounded-xl border bg-surface">
      <div className="flex items-center gap-2 border-b px-3">
        <Icon.Search size={16} />
        <input
          autoFocus={autoFocus}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && filtered[0]) onPick(filtered[0].id) }}
          placeholder={placeholder}
          aria-label="Find a page"
          className="w-full bg-transparent py-2.5 text-sm outline-none placeholder:text-muted"
        />
      </div>
      <div className="max-h-80 overflow-y-auto p-1">
        {filtered.length === 0 && <div className="px-3 py-6 text-center text-sm text-muted">No matches</div>}
        {filtered.map((i) => {
          const Ico = Icon[i.icon] || Icon.Dashboard
          return (
            <button
              key={i.id}
              onClick={() => onPick(i.id)}
              className="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm hover:bg-surface2"
            >
              {/* The icon and the name keep their size; a long description is what gets cut. */}
              <Ico size={16} className="shrink-0" />
              <span className="shrink-0 whitespace-nowrap font-medium">{i.label}</span>
              <span className="ml-auto min-w-0 truncate text-xs text-muted" title={i.hint}>{i.hint}</span>
            </button>
          )
        })}
      </div>
    </div>
  )
}

// NotFoundPage says which address named no page and offers every page there is. Picking one
// goes through the hash, the same way a link would.
export function NotFoundPage({ id, nav }) {
  return (
    <div className="mx-auto max-w-xl space-y-4 py-6">
      <div className="space-y-1">
        <h2 className="text-lg font-semibold">Page not found</h2>
        <p className="text-sm text-muted">
          There is no page called <span className="font-mono text-fg">{id}</span>. It may have been renamed, or it is not
          available to this account. Pick the page you were after:
        </p>
      </div>
      <PageFinder items={nav} autoFocus onPick={(pid) => { location.hash = pid }} />
    </div>
  )
}
