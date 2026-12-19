import { useEffect, useState } from 'react'
import { inputCls, Button } from '../ui.jsx'

// FilterBar is the filter line above the reading views (8.9 of the spec), in the filter
// language of pktfilter.go:
//
//   proto:ldap  host:intranet-01  user:testuser01  result:!0  slower:100ms  "invalidCredentials"  -proto:dns
//
// The line is sent to the server as it is (the `filter` parameter); a line it cannot read
// comes back as a 400 with the reason, shown here under the field, and the views keep what
// they last drew.
export const PKT_FILTER_KEYS = ['proto', 'host', 'from', 'to', 'port', 'tap', 'process', 'user', 'db', 'dn', 'name',
  'result', 'error', 'issue', 'slower', 'larger', 'chain', 'conn']

export function FilterBar({ value, onApply, error, disabled = false }) {
  const [draft, setDraft] = useState(value || '')
  useEffect(() => { setDraft(value || '') }, [value])
  const apply = (v) => onApply?.(String(v).trim())
  return (
    <form className="space-y-1" role="search" aria-label="Filter the views"
      onSubmit={(e) => { e.preventDefault(); apply(draft) }}>
      <div className="flex flex-wrap items-center gap-2">
        <input className={`${inputCls} min-w-0 flex-1 px-2.5 py-1.5 font-mono text-xs`}
          aria-label="Filter" aria-invalid={error ? 'true' : undefined}
          aria-describedby={error ? 'pkt-filter-error' : 'pkt-filter-hint'}
          placeholder='proto:ldap host:intranet-01 user:testuser01 result:!0 slower:100ms "text" -proto:dns'
          value={draft} disabled={disabled} onChange={(e) => setDraft(e.target.value)} />
        <Button type="submit" size="sm" variant="subtle" disabled={disabled}>Apply</Button>
        {(value || draft) && (
          <Button type="button" size="sm" variant="ghost" disabled={disabled}
            aria-label="Clear the filter" onClick={() => { setDraft(''); apply('') }}>
            Clear
          </Button>
        )}
      </div>
      {error ? (
        <p id="pkt-filter-error" role="alert" className="text-[11px] text-danger">
          <span aria-hidden="true">✕ </span>{error}
        </p>
      ) : (
        <p id="pkt-filter-hint" className="text-[11px] text-muted">
          Keys: {PKT_FILTER_KEYS.join(' ')}. A bare word or &quot;quoted text&quot; matches the info, the
          statement, the DN and the result. <span className="font-mono">!</span> before a value or{' '}
          <span className="font-mono">-</span> before a token negates it.
        </p>
      )}
    </form>
  )
}
