// stackPasswords.js — what the Passwords panel (components/StackPasswords.jsx) does with the
// list the server gives it (app/stackpasswords.go): which accounts a search lists, the text of
// "Copy all", and the terminal command that prints the same list. Pure, so it is checked
// without a browser.

// SECRET_MASK is what a guest gets in place of a password while the host hides secrets
// (secretMask in app/share.go). It is not a value: it is never offered to show or to copy.
export const SECRET_MASK = '••••••••'

export const isHidden = (account) => account.password === SECRET_MASK

// SHOWN_MS is how long "Show all" lasts.
export const SHOWN_MS = 30000

// listGroups is the groups a search lists, each with its rows: { ...group, rows, more }. A row is
// an account with its key; `more` are the internal accounts folded behind "N more", empty while
// searching, when a match is listed wherever it is. Every word has to be found somewhere in the
// row: the node, its kind, the account, its use, or where it was read. Never in the password.
export function listGroups(groups, query = '') {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const out = []
  for (const g of groups) {
    const about = [g.name, g.kind, ...(g.nodes || [])].join(' ').toLowerCase()
    const all = (g.accounts || []).map((a, i) => ({ ...a, key: `${g.id}/${i}/${a.user}` }))
    if (!words.length) {
      out.push({ ...g, rows: all.filter((a) => !a.internal), more: all.filter((a) => a.internal) })
      continue
    }
    const rows = all.filter((a) => {
      const text = `${about} ${a.user} ${a.use || ''} ${a.from || ''}`.toLowerCase()
      return words.every((w) => text.includes(w))
    })
    // A group with no accounts to look through is listed by its own name, and one that is still
    // being read always: what is looked for may be in it.
    const unread = g.state === 'cluster' || g.state === 'error'
    if (rows.length || unread || (!all.length && words.every((w) => about.includes(w)))) out.push({ ...g, rows, more: [] })
  }
  return out
}

// accountsText is the listed accounts as text, a block per node with its columns lined up. A cluster
// that has not been read is named, so the text does not pass for the whole stack; what is known of
// it all the same (an account recorded at deploy) follows.
export function accountsText(stackName, listed) {
  const blocks = [stackName]
  for (const g of listed) {
    const rows = [...g.rows, ...g.more]
    const title = g.kind ? `${g.name} (${g.kind})` : g.name
    const unread = g.state === 'cluster' || g.state === 'error' ? ['  not read'] : []
    if (!rows.length && !unread.length) continue
    const cells = rows.map((a) => [a.user, isHidden(a) ? '(hidden by the host)' : a.password, a.use || ''])
    const width = (i) => Math.max(...cells.map((c) => c[i].length))
    const w0 = width(0), w1 = width(1)
    blocks.push([title, ...unread, ...cells.map((c) => `  ${c[0].padEnd(w0)}  ${c[1].padEnd(w1)}  ${c[2]}`.trimEnd())].join('\n'))
  }
  return `${blocks.join('\n\n')}\n`
}

// linkHere is a sign-in page's address from this browser: the server writes a published port as
// localhost, and DBCanvas may be open from another machine (as in lib/nodeLinks.js).
export const linkHere = (link, host = location.hostname) => link.replace(/^(https?:\/\/)localhost(?=[:/]|$)/, `$1${host}`)

// cliCommand prints the same list in a terminal. A name the shell would split or expand is quoted.
export const cliCommand = (stackName) => `dbcanvas passwords ${/^[\w.][\w.-]*$/.test(stackName) ? stackName : `'${stackName.replace(/'/g, "'\\''")}'`}`
