// Reusable Tailwind/theme primitives.
import { useEffect, useState } from 'react'
import { Help } from './Tooltip.jsx'
import { ENGINE_TONE, NEUTRAL_TONE, nodeCode } from '../lib/engines.js'

// The ui-* classes carry no styles of their own. They are the hooks a LOOK styles
// (index.css): a look needs to reach the chrome that no token can describe — the
// typeface a control is set in, a card's title bar, a pill button — and these four
// are the shapes the app actually repeats. Anything not wearing one still gets the
// look's radius, borders, elevation and density, because those come from tokens the
// utilities already read.
// A field's width, padding and text size come from .ui-field (index.css), so a width or padding
// added beside inputCls replaces the default rather than competing with it.
export const inputCls =
  'ui-input ui-field rounded-lg border bg-bg text-fg outline-none ' +
  'transition focus:ring-2 focus:ring-primary/30 focus:border-primary placeholder:text-muted'

export function Card({ title, subtitle, action, className = '', children }) {
  const hasHeader = title || subtitle || action
  return (
    <div className={`ui-card rounded-xl border bg-surface ${className}`}>
      {hasHeader && (
        <div className="ui-card-head flex items-start justify-between gap-3 border-b px-4 py-3">
          <div>
            {title && <h3 className="text-sm font-semibold text-fg">{title}</h3>}
            {subtitle && <p className="text-xs text-muted">{subtitle}</p>}
          </div>
          {action}
        </div>
      )}
      <div className="p-4">{children}</div>
    </div>
  )
}

// toneTile is a tinted icon tile in a group's (or an engine's) colour: the colour on
// the glyph, a wash of it behind, and a rim of it — readable on all six themes because
// the wash is mixed into the theme's own surface rather than laid over it.
// --tone carries the colour on for a look that draws the tile differently (Glass makes
// an engine's tile glossy — see [data-engine-tile] in index.css).
export const toneTile = (tone) => ({
  '--tone': tone,
  color: tone,
  background: `color-mix(in srgb, ${tone} 14%, var(--surface))`,
  borderColor: `color-mix(in srgb, ${tone} 30%, transparent)`,
})

// EngineDot and EngineChip name an engine (mysql, postgres, mongodb, valkey — the keys
// every page's ENGINE_LABEL uses) in its colour from lib/engines.js. The label is always
// printed: the dot is a faster way to find MySQL in a list, never the only way to know.
// NodeCode is a node type's short code (lib/engines.js NODE_CODE), set to fit the tile it sits
// in: `size` is the tile's height in px, and a three-letter code is set a little smaller so it
// fits a square tile; a small chip (a cluster member's) widens to the code instead of shrinking
// it below 10px. Decorative — the tile around it carries the full name as its label.
export function NodeCode({ type, label, size = 34 }) {
  const code = nodeCode(type, label)
  const fs = Math.max(10, Math.round(size * (code.length > 2 ? 0.34 : 0.42)))
  return (
    <span aria-hidden="true" className="select-none font-semibold leading-none tracking-tight"
      style={{ fontFamily: 'var(--ui-display)', fontSize: fs }}>
      {code}
    </span>
  )
}

export function EngineDot({ engine, className = '' }) {
  return <span className={`inline-block h-2 w-2 shrink-0 rounded-full align-middle ${className}`} style={{ background: ENGINE_TONE[engine] || NEUTRAL_TONE }} />
}

export function EngineChip({ engine, children }) {
  const tone = ENGINE_TONE[engine] || NEUTRAL_TONE
  return (
    <span className="ui-badge inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium text-fg"
      style={{ borderColor: `color-mix(in srgb, ${tone} 35%, transparent)`, background: `color-mix(in srgb, ${tone} 8%, transparent)` }}>
      <EngineDot engine={engine} />{children}
    </span>
  )
}

// FirstUse is what a page says before it has anything to show: what it does, as three
// steps, in place of an empty box. It goes away by itself — the caller renders it only
// while there is no result yet — so it never stands between a returning user and their
// work.
export function FirstUse({ title, steps, footer }) {
  return (
    <div className="ui-card rounded-xl border bg-surface p-5">
      {title && <div className="mb-3 text-sm font-semibold text-fg">{title}</div>}
      <ol className="grid gap-3 sm:grid-cols-3">
        {steps.map((st, i) => (
          <li key={st.title} className="flex gap-3">
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary/15 text-xs font-semibold text-primary">{i + 1}</span>
            <span className="min-w-0">
              <span className="block text-sm font-medium text-fg">{st.title}</span>
              <span className="mt-0.5 block text-xs leading-relaxed text-muted">{st.text}</span>
            </span>
          </li>
        ))}
      </ol>
      {footer && <div className="mt-4 border-t pt-3 text-xs text-muted">{footer}</div>}
    </div>
  )
}

// EmptyState is an empty list that says what will be in it and how it gets there, rather
// than "nothing yet" alone. `action` is the one button that fills it, when there is one.
export function EmptyState({ icon, title, text, action }) {
  return (
    <div className="flex flex-col items-center px-4 py-7 text-center">
      {icon && <span className="mb-2 flex h-10 w-10 items-center justify-center rounded-xl bg-surface2 text-muted">{icon}</span>}
      <div className="text-sm font-medium text-fg">{title}</div>
      {text && <div className="mt-1 max-w-md text-xs leading-relaxed text-muted">{text}</div>}
      {action && <div className="mt-3">{action}</div>}
    </div>
  )
}

// pageTabs and pageTab are the classes of a page's section tabs: one strip with a rule under it,
// the open tab underlined in the accent. Every page with sections uses them (Diagnose, Settings,
// API), so a tab looks like a tab wherever it is; a switch between two views of one thing
// (Canvas / Table, List / Cards) is a segmented control instead.
export const pageTabs = 'flex items-center gap-1 overflow-x-auto overflow-y-hidden border-b'
export const pageTab = (on) => `-mb-px inline-flex items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2 text-[13px] ${on ? 'border-primary font-semibold text-fg' : 'border-transparent text-muted hover:text-fg'}`

const BTN_VARIANTS = {
  primary: 'bg-primary text-primary-fg hover:opacity-90',
  ghost: 'text-fg hover:bg-surface2',
  outline: 'border text-fg hover:bg-surface2',
  danger: 'bg-danger text-white hover:opacity-90',
  subtle: 'bg-surface2 text-fg hover:opacity-80',
}
const BTN_SIZES = {
  sm: 'text-xs px-2.5 py-1.5 gap-1',
  md: 'text-sm px-3.5 py-2 gap-1.5',
  lg: 'text-base px-5 py-2.5 gap-2',
}

// Button. A disabled one stays under the pointer (it shows not-allowed, and its title) so it can
// say why: pass `why` — "Pick a connection first" — and it is the button's title while disabled.
// A disabled primary is drawn flat and grey (index.css), not as a paler primary, which read as
// a style rather than as "not yet".
export function Button({
  variant = 'primary',
  size = 'md',
  className = '',
  why,
  children,
  ...rest
}) {
  return (
    <button
      className={`ui-btn inline-flex items-center justify-center rounded-lg font-medium transition ` +
        `enabled:active:scale-[.97] disabled:opacity-50 disabled:cursor-not-allowed ` +
        `${BTN_VARIANTS[variant] || BTN_VARIANTS.primary} ${BTN_SIZES[size] || BTN_SIZES.md} ${className}`}
      {...rest}
      title={rest.disabled && why ? why : rest.title}
    >
      {children}
    </button>
  )
}

const BADGE_TONES = {
  muted: 'bg-muted/15 text-muted',
  primary: 'bg-primary/15 text-primary',
  // accent is for a category rather than a status — the Packet Inspector labels DNS and
  // ARP with it, which are neither good news nor bad, just not the database.
  accent: 'bg-accent/15 text-accent',
  success: 'bg-success/15 text-success',
  warning: 'bg-warning/15 text-warning',
  danger: 'bg-danger/15 text-danger',
}

export function Badge({ tone = 'muted', children }) {
  return (
    <span className={`ui-badge inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium ${BADGE_TONES[tone] || BADGE_TONES.muted}`}>
      {children}
    </span>
  )
}

// name is what a screen reader calls the switch when the label beside it is not plain text.
export function Toggle({ checked, onChange, label, name }) {
  return (
    <label className="inline-flex items-center gap-2 cursor-pointer select-none">
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        aria-label={name || undefined}
        onClick={() => onChange(!checked)}
        className={`relative h-6 w-11 rounded-full transition ${checked ? 'bg-primary' : 'bg-surface2'}`}
      >
        {/* The knob travels by the track's own scale (11 - 5 - 0.5 - 0.5 = 5 units)
            rather than a fixed 22px, so it still lands in the corner when a look
            changes the spacing scale — see index.css. */}
        <span
          className={`absolute top-0.5 left-0.5 h-5 w-5 rounded-full bg-white shadow transition-all ${checked ? 'translate-x-5' : ''}`}
        />
      </button>
      {label && <span className="text-sm text-fg">{label}</span>}
    </label>
  )
}

// ConfirmButton requires a second click (within a few seconds) to fire its
// action — an in-app replacement for window.confirm().
export function ConfirmButton({ onConfirm, children, confirmLabel = 'Confirm?', ...props }) {
  const [armed, setArmed] = useState(false)
  useEffect(() => {
    if (!armed) return
    const t = setTimeout(() => setArmed(false), 2500)
    return () => clearTimeout(t)
  }, [armed])
  return (
    <Button
      {...props}
      variant={armed ? 'danger' : props.variant}
      onClick={(e) => {
        e.stopPropagation()
        if (armed) { setArmed(false); onConfirm() } else { setArmed(true) }
      }}
    >
      {armed ? confirmLabel : children}
    </Button>
  )
}

// Field is one labelled control. Two levels of explanation hang off it and they do
// different jobs: `hint` is always-visible text under the input, for the one line
// somebody needs every time they look at the field ("0 / empty = random unused port");
// `help` is the tooltip behind the "?" next to the label, for what the setting is for
// and when you would change it — the paragraph that would be noise if it were always
// on screen. Either may be used alone.
export function Field({ label, hint, help, children }) {
  return (
    <label className="block space-y-1">
      {label && (
        <span className="flex items-center gap-1 text-xs font-medium text-muted">
          <span>{label}</span>
          <Help text={help} />
        </span>
      )}
      {children}
      {hint && <span className="block text-xs text-muted">{hint}</span>}
    </label>
  )
}

// InfoRow is one label/value line in a deployed node's panel — the address, the
// container, the port, the generated password. `help` says what to do with the value,
// which is the question these rows actually raise.
export function InfoRow({ label, help, children, className = '' }) {
  return (
    <div className={`flex items-start justify-between gap-3 ${className}`}>
      <span className="flex shrink-0 items-center gap-1 text-muted">
        <span>{label}</span>
        <Help text={help} />
      </span>
      {children}
    </div>
  )
}
