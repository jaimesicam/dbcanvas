import { useState } from 'react'
import { Icon } from './Icons.jsx'

// DbLoginGuide — shown on a deployed DB node that was provisioned with directory authentication.
// The server is already configured; this tab tells the operator how to LOG IN as a directory
// user (and the one-time step to register that user with the engine). Driven by dep.config.dirAuth
// { dirType, dirFQDN, nodeFQDN, realm, kerberos, userAttr, scope, primaryFQDN }; `engine` ∈ {pg, ps, psm}.

function CopyButton({ text }) {
  const [done, setDone] = useState(false)
  return (
    <button title="Copy" onClick={async () => { try { await navigator.clipboard.writeText(text) } catch { /* */ } setDone(true); setTimeout(() => setDone(false), 1200) }}
      className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg">
      {done ? <Icon.Check size={14} /> : <Icon.Copy size={14} />}
    </button>
  )
}
function Code({ label, text }) {
  return (
    <div>
      <div className="mb-1 flex items-center justify-between">
        <span className="text-xs font-medium text-muted">{label}</span>
        <CopyButton text={text} />
      </div>
      <pre className="max-h-60 overflow-auto whitespace-pre rounded-lg border bg-bg p-2 font-mono text-[11px] leading-relaxed text-fg">{text}</pre>
    </div>
  )
}

export default function DbLoginGuide({ engine, info }) {
  if (!info || !info.enabled) return null
  const dir = info.dirType === 'sambaad' ? 'Samba AD DC' : 'Intranet OpenLDAP'
  const node = info.nodeFQDN
  const realm = info.realm || 'REALM'
  const u = 'alice' // placeholder directory username

  const blocks = []
  if (engine === 'pg') {
    blocks.push({ label: 'One-time: create a matching role (run as postgres on this node)', text:
`sudo -u postgres psql -c 'CREATE ROLE ${u} LOGIN;'   # role name = directory username` })
    if (info.ldap) {
      blocks.push({ label: 'Log in with an LDAP password', text:
`psql "host=${node} user=${u} dbname=postgres gssencmode=disable"
# prompts for ${u}'s directory password` })
    }
    if (info.kerberos) {
      blocks.push({ label: 'Log in with Kerberos single sign-on', text:
`kinit ${u}@${realm}                       # get a ticket (once per session)
psql "host=${node} user=${u} dbname=postgres gssencmode=require"` })
    }
  } else if (engine === 'ps') {
    // A cluster member's account is a cluster's: created where it replicates from.
    const where = info.scope === 'primary' ? `on the primary, ${info.primaryFQDN} — it replicates to every member`
      : info.scope === 'galera' ? 'on any member — PXC replicates it to the rest'
        : 'on this node'
    blocks.push({ label: `One-time: register the user (run as MySQL root ${where})`, text:
`CREATE USER '${u}'@'%' IDENTIFIED WITH authentication_ldap_simple;
GRANT SELECT ON *.* TO '${u}'@'%';   -- grant what you need` })
    blocks.push({ label: 'Log in with an LDAP password (cleartext plugin required)', text:
`mysql -h ${node} -u ${u} -p --enable-cleartext-plugin
# enter ${u}'s directory password at the prompt` })
  } else if (engine === 'psm') {
    // A cluster member's account is a cluster's: created where the cluster keeps its users.
    const where = info.scope === 'replset' ? "run as mongo admin on the replica set's primary — it replicates to every member"
      : info.scope === 'mongos' ? `run as mongo admin through the mongos router, ${info.primaryFQDN}`
        : 'run as mongo admin'
    if (info.ldap) {
      blocks.push({ label: `One-time: create the $external user (${where})`, text:
`db.getSiblingDB("$external").runCommand({
  createUser: "${u}",
  roles: [ { role: "readWriteAnyDatabase", db: "admin" } ]
})` })
      blocks.push({ label: 'Log in with an LDAP password', text:
`mongosh --host ${node} --authenticationMechanism PLAIN \\
  --authenticationDatabase '$external' -u ${u} -p` })
    }
    if (info.kerberos) {
      blocks.push({ label: `One-time: create the $external user named after the Kerberos principal (${where})`, text:
`db.getSiblingDB("$external").runCommand({
  createUser: "${u}@${realm}",
  roles: [ { role: "readWriteAnyDatabase", db: "admin" } ]
})` })
      blocks.push({ label: 'Log in with Kerberos single sign-on', text:
`kinit ${u}@${realm}
mongosh --host ${node} --authenticationMechanism GSSAPI \\
  --authenticationDatabase '$external' -u '${u}@${realm}'` })
    }
  }

  const modes = [info.ldap && 'an LDAP password', info.kerberos && 'a Kerberos ticket (GSSAPI)'].filter(Boolean).join(' or ')
  return (
    <div className="space-y-3">
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        {info.ldap && <>{info.scope === 'mongos' ? 'This cluster' : 'This node'} authenticates against <span className="font-medium">{dir}</span> (<span className="font-mono">{info.dirFQDN}</span>). </>}
        {info.kerberos && <>Kerberos SSO uses the Samba AD DC (realm <span className="font-mono">{realm}</span>). </>}
        Create directory users on the Intranet/Samba LDAP tab, then log in here with a directory
        username using {modes}. Replace <span className="font-mono">{u}</span> with a real directory user.
      </div>
      {blocks.map((b, i) => <Code key={i} label={b.label} text={b.text} />)}
    </div>
  )
}
