// pktPrepare.js — the Prepare block's logic (pktprepare.go): which recipes need it, the
// request, and how its answer reads. Pure, so the smoke test checks it.

export const PKT_PREP_DEFAULT_USER = 'pkt-user01'

const ENGINE_NAME = { mysql: 'MySQL', postgres: 'PostgreSQL', mongodb: 'MongoDB' }

// pktPrepNeeded says whether a recipe's action logs in through a directory or Kerberos.
export const pktPrepNeeded = (recipe) => ['ldap', 'kerberos'].includes(recipe?.action?.auth)

// pktPrepBody is the request for a proposed path: its stack and ends, never another stack.
export function pktPrepBody(plan, recipe, user, create = false) {
  if (!plan || !recipe?.file) return null
  const body = { recipe: recipe.file, stackId: Number(plan.stackId), from: plan.from, to: plan.to, user: String(user || '').trim() || PKT_PREP_DEFAULT_USER }
  if (create) body.create = true
  return body
}

const item = (res, id) => (res?.items || []).find((x) => x.id === id) || null

// pktPrepSummary is what the block says about an answer: a headline, its tone, and the
// label of the Create button ('' when there is nothing to create).
export function pktPrepSummary(res) {
  if (!res) return { headline: '', tone: 'muted', create: '' }
  const engine = ENGINE_NAME[res.engine] || 'database'
  const krb = res.auth === 'kerberos'
  const dir = item(res, 'directory-user')
  const acct = item(res, 'db-account')
  const blocked = (res.items || []).filter((x) => x.state === 'cannot' || x.state === 'error')
  const needUser = dir?.state === 'missing'
  const needAcct = acct?.state === 'missing'
  let create = ''
  if (needUser && needAcct) create = `Create ${res.user} and its ${engine} account`
  else if (needUser) create = `Create ${res.user}`
  else if (needAcct) create = `Create the ${engine} account of ${res.user}`
  let headline
  let tone = 'warning'
  if (needUser) {
    headline = krb ? `This stack has no Kerberos principal for the login` : `This stack has no directory user for the login`
  } else if (needAcct) {
    headline = `${res.user} has no ${engine} account mapped to ${krb ? 'its principal' : 'the directory'}`
  } else if (blocked.length) {
    headline = 'The login cannot pass yet'
    tone = 'danger'
  } else {
    headline = `Ready: ${res.loginUser || res.user} can log in${res.directory ? ` through ${res.directory}` : ''}`
    tone = 'success'
  }
  if (blocked.length && create) tone = 'danger'
  return { headline, tone, create: blocked.some((x) => x.id === 'server-config') ? '' : create }
}

// PKT_PREP_STATE is how an item's state reads, with its badge tone.
export const PKT_PREP_STATE = {
  ok: ['there', 'success'],
  missing: ['missing', 'warning'],
  created: ['created', 'primary'],
  reset: ['new password', 'primary'],
  removed: ['removed', 'muted'],
  kept: ['kept', 'muted'],
  cannot: ['cannot pass', 'danger'],
  error: ['error', 'danger'],
}
