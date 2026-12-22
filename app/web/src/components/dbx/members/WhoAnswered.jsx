import { whoText } from './lib.js'

// WhoAnswered: which server behind a proxy or a set took the statement, beside the result's time.
export function WhoAnswered({ who }) {
  if (!who) return null
  return (
    <span className={who.behind ? 'text-warning' : ''} title={`${whoText(who)}${who.server ? `: ${who.server}` : ''}. ${who.how}`}>
      · {who.guess ? 'probably ' : ''}{who.label}{who.behind && who.lag ? `, ${who.lag}` : ''}
    </span>
  )
}
