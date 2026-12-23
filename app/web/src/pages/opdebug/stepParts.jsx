import { keyText } from '../../lib/opdKeys.js'
import { armedAs, kindWord } from '../../lib/opdMarkers.js'

// The small pieces the panels of the Step tab share.

export const btn = 'inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-lg border px-2 text-xs text-fg transition hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-45 disabled:hover:bg-transparent'
export const link = 'rounded text-xs text-primary underline-offset-2 hover:underline disabled:cursor-not-allowed disabled:no-underline disabled:opacity-45'
export const iconBtn = 'inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted transition hover:bg-surface2 hover:text-fg disabled:cursor-not-allowed disabled:opacity-40'

export const Kbd = ({ id, className = '' }) => <kbd className={`rounded border bg-surface2 px-1 font-sans text-[10px] leading-4 text-muted ${className}`}>{keyText(id)}</kbd>

const SIGN_CLS = { stop: 'text-danger', once: 'text-danger', trace: 'text-primary', watch: 'text-danger' }

// MarkerSign draws a marker by its shape: a dot stops, a ring with a dot in it stops once, a diamond
// traces, a square stops on a change. Hollow and dashed is one that could not be placed; hollow is one
// that is off or waits to be armed. The words are the caller's: the sign says nothing to a screen reader.
export function MarkerSign({ marker, attached = true, size = 11 }) {
  const as = armedAs(marker, attached)
  const kind = marker.watch ? 'watch' : marker.kind
  const full = as === 'armed'
  const fill = full && kind !== 'once' ? (kind === 'trace' ? 'color-mix(in srgb, currentColor 25%, transparent)' : 'currentColor') : 'none'
  const line = { fill, stroke: 'currentColor', strokeWidth: 1.5, strokeDasharray: as === 'unresolved' ? '2 1.6' : undefined }
  return (
    <svg width={size} height={size} viewBox="0 0 12 12" aria-hidden="true" data-sign={`${kind} ${as}`} className={`shrink-0 ${as === 'armed' || as === 'saved' ? SIGN_CLS[kind] : 'text-muted'}`}>
      {kind === 'trace' ? <path d="M6 1 11 6 6 11 1 6z" {...line} /> : kind === 'watch' ? <rect x="1.7" y="1.7" width="8.6" height="8.6" rx="1.4" {...line} /> : <circle cx="6" cy="6" r="4.6" {...line} />}
      {kind === 'once' && full && <circle cx="6" cy="6" r="2" fill="currentColor" />}
      {as === 'off' && <path d="M2 10 10 2" stroke="currentColor" strokeWidth="1.5" />}
    </svg>
  )
}
export const AS_WORD = { armed: 'armed', off: 'off', saved: 'saved, armed when attached', unresolved: 'could not be placed' }
export const markerName = (m, attached) => `${kindWord(m)}, ${AS_WORD[armedAs(m, attached)]}`

// Switch is a small on and off with its words beside it.
export function Switch({ on, onChange, disabled, label, hint, title }) {
  return (
    <button type="button" role="switch" aria-checked={!!on} disabled={disabled} title={title} onClick={() => onChange(!on)}
      className="flex w-full items-start gap-2 rounded-lg px-1 py-1 text-left text-xs text-fg hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-60">
      <span aria-hidden="true" className={`mt-0.5 flex h-3.5 w-6 shrink-0 items-center rounded-full border transition ${on ? 'justify-end border-primary bg-primary' : 'justify-start bg-surface2'}`}>
        <span className={`mx-px h-2.5 w-2.5 rounded-full ${on ? 'bg-primary-fg' : 'bg-muted'}`} />
      </span>
      <span className="min-w-0"><span className="block">{label}</span>{hint && <span className="block text-[11px] leading-snug text-muted">{hint}</span>}</span>
    </button>
  )
}
