// connections.js — drag to connect: what a line drawn between a database (or PMM, or anything
// else that uses a service) and a service node means. PMM monitors it, Orchestrator manages its
// topology, Keycloak, Samba AD or the Intranet's OpenLDAP logs people in, OpenBao keys its
// encryption, a Repository serves its packages, SeaweedFS keeps its backups, Ceph its volumes.
//
// Each of these is a setting in the holder's properties panel; a connection writes the same
// setting the panel would, with the same companions (the backup engine a store needs, the
// version Keycloak SSO needs), and the canvas then draws it like any other relationship
// (lib/relations.js reads it back). The line can be drawn from either end: the rules say which
// end holds the setting. A holder type missing from a rule has no such setting in its panel, so
// the drop is refused with the reason rather than writing a key nothing reads.
//
// An end is { obj, frame }: obj a node or a cluster frame, frame true for a frame. A cluster
// member is never an end — its frame holds the cluster's settings.
import { ppgAvailable, ppgComponents } from './ppgComponents.js'
import { cmpDottedVersions, psOidcPinPatch, pxcOidcPinPatch, pgOidcPinPatch } from './versions.js'

const set = (...xs) => new Set(xs)
const nameOf = (x) => x?.label || x?.name || x?.type || '?'

// The Kubernetes operators installed from a Helm chart rather than Percona's manifests.
const HELM_OPS = set('cnpg', 'pgo', 'everest')
const OP_NAMES = { cnpg: 'CloudNativePG', pgo: 'Crunchy PGO', everest: 'OpenEverest' }

// k3dBao is what a K3D cluster's OpenBao setting is for its operator: the panel's flag, or the
// reason it has none. The PXC operator always has it; PSMDB's spec.secrets.vault starts at
// operator 1.13.0 and pg_tde at the PostgreSQL operator's 3.1.0 (a blank version is the latest).
function k3dBao(f) {
  const op = f.k3dOperator || ''
  const ver = f.k3dOperatorVer || ''
  if (op === 'pxc') return { flag: 'k3dVaultEncryption' }
  if (op === 'psmdb') {
    return !ver || cmpDottedVersions(ver, '1.13.0') >= 0
      ? { flag: 'k3dVaultEncryption' }
      : { why: `the MongoDB operator keeps keys in OpenBao from 1.13.0, and ${nameOf(f)} runs ${ver}` }
  }
  if (op === 'pg') {
    return !ver || cmpDottedVersions(ver, '3.1.0') >= 0
      ? { flag: 'k3dPgTde', wal: 'k3dPgTdeWal' }
      : { why: `pg_tde comes with the PostgreSQL operator 3.1.0, and ${nameOf(f)} runs ${ver}` }
  }
  return { why: op ? `the ${OP_NAMES[op] || op} operator has no OpenBao encryption` : `${nameOf(f)} has no operator to encrypt with` }
}

// backupFlag is the backup engine a SeaweedFS store is for on each holder: XtraBackup on the
// MySQL family, PBM on MongoDB, pgBackRest (or Barman, where repmgr has it on) on PostgreSQL.
// K3D has none of its own: the operator's backup storage is the store itself.
function backupFlag(h) {
  if (h.type === 'k3d') return null
  if (/^(pxc|mysql|mysqlcerepl|ps|mysqlce)$/.test(h.type)) return 'useXtraBackup'
  if (/^psm/.test(h.type)) return 'enablePBM'
  if (h.type === 'repmgr' && h.useBarman) return 'useBarman'
  return 'usePgBackRest'
}

const isValkey = (h) => h.type === 'valkey' || h.type === 'valkeycluster'

const MYSQL_FRAMES = ['pxc', 'mysql', 'innodb', 'mariadbrepl', 'mariadbgalera', 'mysqlcerepl', 'mysqlceinnodb']
const PG_FRAMES = ['patroni', 'repmgr', 'pgstream', 'spock']
const MONGO_FRAMES = ['psmdb', 'psmrs']
// A PSMDB standalone node or cluster frame: the three panels with MongoDB's login settings.
const isMongo = (h) => h.type === 'psm' || MONGO_FRAMES.includes(h.type)

// RULES, one per service. For each: the holders whose panel has the setting (frames and
// standalone nodes apart, since a ProxySQL node and a ProxySQL cluster are different panels),
// the verb, what the drop writes (patch) and what Disconnect writes (unpatch), whether it is
// already in place (live), why a holder of the right type still cannot have it (refuse), the
// optional extras the panel offers with it (choices), and what it changes besides (notes).
// `cant` finishes "<holder> can't …" for a holder type without the setting.
export const RULES = [
  {
    service: ['pmm'], kind: 'monitor', field: 'pmmNodeId', section: 'Monitoring',
    cant: 'be monitored by PMM',
    verb: (h, now) => (now ? 'is monitored by' : 'will be monitored by'),
    frames: set(...MYSQL_FRAMES, ...MONGO_FRAMES, ...PG_FRAMES, 'valkeycluster', 'proxysql', 'k3d'),
    nodes: set('ps', 'pg', 'psm', 'mariadb', 'mysqlce', 'valkey', 'proxysql', 'haproxy'),
    refuse: (h) => (h.type === 'k3d' && HELM_OPS.has(h.k3dOperator)
      ? `${OP_NAMES[h.k3dOperator]} has no PMM integration: it ships no pmm-client sidecar`
      : ''),
    live: (h, s) => h.pmmNodeId === s.id,
    patch: (h, s) => ({ pmmNodeId: s.id }),
    unpatch: () => ({ pmmNodeId: '' }),
    title: 'Monitoring',
    explain: (h, s) => {
      const pmm = nameOf(s)
      if (h.type === 'k3d') {
        return [
          `Creates a PMM service account token for ${nameOf(h)} (it expires in a year unless you change it).`,
          `Puts the token in the operator's secret and points \`spec.pmm\` at ${pmm}: the operator runs pmm-client beside each database pod.`,
        ]
      }
      const out = [`Installs \`pmm-client\` and registers with ${pmm} on port 8443.`]
      if (MYSQL_FRAMES.includes(h.type) || /^(ps|mariadb|mysqlce)$/.test(h.type)) {
        out.push('Creates a \`pmm\` monitoring user with read-only grants.')
        out.push('Query Analytics reads the slow query log when it is on, otherwise Performance Schema.')
      } else if (PG_FRAMES.includes(h.type) || h.type === 'pg') {
        out.push('Creates a \`pmm\` role on the primary.')
        out.push('Query Analytics reads pg_stat_statements, or pg_stat_monitor where you pick it.')
      } else if (/^psm/.test(h.type)) {
        out.push('Creates a \`pmm\` user with cluster-monitoring roles and adds it with every collector on.')
      } else if (/^valkey/.test(h.type)) {
        out.push('Creates a \`pmm\` ACL user limited to read and diagnostic commands.')
      } else if (h.type === 'proxysql') {
        out.push('Reads ProxySQL through its admin interface on port 6032.')
      } else if (h.type === 'haproxy') {
        out.push('Reads HAProxy\'s statistics on port 7000.')
      }
      return out
    },
  },
  {
    service: ['orchestrator'], kind: 'orchestrate', field: 'orchestratorNodeId', section: 'Monitoring',
    cant: 'be managed by Orchestrator: it needs MySQL or MariaDB asynchronous replication',
    verb: (h, now) => (now ? 'has its topology managed by' : 'will have its topology managed by'),
    frames: set('mysql', 'mariadbrepl', 'mysqlcerepl'),
    nodes: set(),
    live: (h, s) => h.orchestratorNodeId === s.id,
    patch: (h, s) => ({ orchestratorNodeId: s.id }),
    unpatch: () => ({ orchestratorNodeId: '' }),
    title: 'Topology',
    explain: (h, s) => [
      'Creates an \`orchestrator\` user on every member.',
      `Seeds ${nameOf(s)}'s discovery with each member; it polls the topology every 5 seconds.`,
      `Failures are detected and shown; failovers are run from ${nameOf(s)} (automatic recovery is not set up).`,
    ],
  },
  {
    service: ['keycloak'], kind: 'auth', field: 'keycloakNodeId', section: 'Security',
    cant: 'log in through Keycloak',
    verb: (h, now) => (now ? 'lets its users sign in through' : 'will let its users sign in through'),
    frames: set('pxc', 'mysql', ...MONGO_FRAMES),
    nodes: set('ps', 'pg', 'psm', 'pmm'),
    refuse: (h) => {
      if (isMongo(h) && h.distribution === 'community') return 'MongoDB Community Server has no Keycloak login: it comes with PSMDB'
      if (h.type === 'pg' && h.ldapAuth) return 'PostgreSQL cannot do LDAP and Keycloak logins at once: turn off LDAP first'
      if (isMongo(h) && (h.ldapAuth || h.kerberosAuth)) return 'MongoDB cannot do directory logins and Keycloak at once: turn off LDAP and Kerberos first'
      if (h.type === 'pg') {
        const v = ppgAvailable(ppgComponents(), 'pg_oidc_validator', { ...h, ...pgOidcPinPatch(h) })
        if (!v.ok) return v.why
      }
      return ''
    },
    live: (h, s) => !!h.enableOIDC && h.keycloakNodeId === s.id,
    // A MongoDB cluster stores the group-claim choice its panel shows ticked, and the realm the
    // other engines use (the standalone node gets both when it is added). Without one the realm is
    // "mongodb", as in a design from before.
    patch: (h, s) => ({ enableOIDC: true, keycloakNodeId: s.id, ...oidcPin(h),
      ...(MONGO_FRAMES.includes(h.type) ? { oidcUseAuthClaim: h.oidcUseAuthClaim ?? true, oidcRealm: h.oidcRealm || 'dbcanvas' } : {}) }),
    unpatch: () => ({ enableOIDC: false, keycloakNodeId: '' }),
    title: 'Single sign-on',
    explain: (h, s) => {
      const kc = nameOf(s)
      if (h.type === 'pmm') {
        return [
          `Creates a confidential client \`pmm\` on ${kc}, with groups \`pmm-admins\` (Admin) and \`pmm-viewers\` (Viewer).`,
          'Turns on Grafana\'s OAuth login, so PMM shows a Keycloak sign-in button.',
        ]
      }
      if (isMongo(h)) {
        return [
          h.type === 'psm' ? 'Turns on \`MONGODB-OIDC\` authentication.'
            : `Turns on \`MONGODB-OIDC\` authentication on every member${h.type === 'psmdb' ? ' and the mongos router' : ''}, before the first start.`,
          `Creates realm \`${h.oidcRealm || (h.enableOIDC ? 'mongodb' : 'dbcanvas')}\`, client \`${h.oidcClientId || 'mongodb-client'}\`, groups and sample users alice and bob on ${kc}.`,
          'Roles come from the token\'s group claim.',
        ]
      }
      if (h.type === 'pg') {
        return [
          'Adds an \`oauth\` line to pg_hba.conf, validated by \`pg_oidc_validator\`.',
          `Creates a public client \`postgres\` (device login) on ${kc}, and LOGIN roles for sample users jane and john.`,
        ]
      }
      return [
        `Loads the \`auth_openid_connect\` plugin${h.type === 'ps' ? '' : ' on every member'}, configured in \`/etc/mysql-oidc-idp.json\`.`,
        `Creates realm \`${h.oidcRealm || 'dbcanvas'}\` with a public client \`mysql\` on ${kc}.`,
        'Sample users jane and john log in with tokens; the Keycloak group \`accounting\` maps to a MySQL role.',
      ]
    },
    notes: (h, s) => {
      const out = []
      const moved = versionMove(h, oidcPin(h))
      if (moved) out.push(`Moves ${nameOf(h)} to ${moved}: the version with Keycloak login support.`)
      if (!s.generateCert) out.push(`Turn on "Use Intranet CA SSL" on ${nameOf(s)}: an OIDC issuer must be HTTPS.`)
      return out
    },
  },
  {
    service: ['openbao'], kind: 'encryption', field: 'openbaoNodeId', section: 'Security',
    cant: 'keep encryption keys in OpenBao',
    verb: (h, now) => (now ? 'keeps its encryption keys in' : 'will keep its encryption keys in'),
    frames: set('pxc', 'mysql', 'patroni', ...MONGO_FRAMES, 'k3d'),
    nodes: set('ps', 'psm', 'pg'),
    refuse: (h) => {
      if (isMongo(h) && h.distribution === 'community') return 'MongoDB Community Server has no encryption at rest: it comes with PSMDB'
      if (h.type === 'k3d') return k3dBao(h).why || ''
      if (h.type === 'pg' || h.type === 'patroni') {
        const v = ppgAvailable(ppgComponents(), 'pg_tde', h)
        if (!v.ok) return `encryption at rest for PostgreSQL is pg_tde, and ${v.why}`
      }
      return ''
    },
    live: (h, s) => h.openbaoNodeId === s.id && (h.type === 'k3d' ? !!h[k3dBao(h).flag] : !!h.enableVault),
    patch: (h, s) => (h.type === 'k3d'
      ? { [k3dBao(h).flag]: true, openbaoNodeId: s.id }
      : { enableVault: true, openbaoNodeId: s.id, ...(h.keyringFile ? { keyringFile: false } : {}) }),
    unpatch: (h) => (h.type === 'k3d'
      ? { [k3dBao(h).flag]: false, ...(k3dBao(h).wal ? { [k3dBao(h).wal]: false } : {}), openbaoNodeId: '' }
      : { enableVault: false, openbaoNodeId: '' }),
    title: 'Encryption at rest',
    explain: (h, s) => {
      const bao = nameOf(s)
      if (h.type === 'k3d') {
        return h.k3dOperator === 'pg'
          ? [`Turns on \`spec.extensions.pg_tde\`, keyed to ${bao} through the secret \`${nameOf(h)}-pgtde-vault\` and the mount \`postgresql-${nameOf(h)}\`.`]
          : [`Creates the secret \`${nameOf(h)}-vault\` the operator uses to keep its encryption keys in ${bao}.`]
      }
      if (h.type === 'psm') {
        return [
          `Creates a KV mount \`mongodb-<host>\` on ${bao} and a token for it in \`/etc/mongo/vault.token\`.`,
          'Adds \`security.enableEncryption\` and a \`vault\` block to mongod.conf before the first start.',
        ]
      }
      if (MONGO_FRAMES.includes(h.type)) {
        return [
          `Creates a KV mount \`mongodb-<host>\` for every mongod member on ${bao}, with a token for it in \`/etc/mongo/vault.token\`.`,
          `Adds \`security.enableEncryption\` and a \`vault\` block to each member's mongod.conf before the first start${h.type === 'psmdb' ? '; mongos stores no data and gets none' : ''}.`,
        ]
      }
      if (h.type === 'pg') {
        return [
          'Installs and preloads \`pg_tde\`, and creates the extension in \`postgres\` and \`template1\`.',
          `Registers ${bao} as the key provider (mount \`postgresql-<host>\`, token in \`/etc/pg_tde/vault.token\`) with a principal key.`,
          'Makes \`tde_heap\` the default, so new tables are encrypted.',
        ]
      }
      if (h.type === 'patroni') {
        return [
          `One KV mount \`postgresql-${nameOf(h)}\` and one principal key on ${bao} for the whole cluster: replicas are physical copies.`,
          'Preloads \`pg_tde\` on every member, and makes \`tde_heap\` the default through Patroni\'s configuration.',
        ]
      }
      const major = (h.type === 'pxc' ? h.pxcMajor : h.psMajor) || '8.0'
      const keyring = cmpDottedVersions(major, '8.4') >= 0
        ? 'the \`component_keyring_vault\` component'
        : major === '5.7' ? 'the \`keyring_vault\` plugin (KV v1: 5.7 predates KV v2)' : 'the \`keyring_vault\` plugin'
      const out = [
        `Creates a KV mount \`mysql-<host>\`${h.type === 'ps' ? '' : ' for every member'} on ${bao}, with a token scoped to it.`,
        `Loads ${keyring} before the first start, and checks it by writing an encrypted table.`,
      ]
      if (h.type !== 'ps') out.push('Sets \`default_table_encryption=ON\`, so new tables are encrypted.')
      if (h.type === 'pxc') out.push('Encrypts cluster traffic with one certificate from the Intranet CA: PXC requires it with a keyring.')
      return out
    },
    choices: (h) => {
      if (h.type === 'pg' || h.type === 'patroni') return [{ key: 'pgTdeWal', label: 'Encrypt WAL too' }]
      if (h.type === 'k3d' && k3dBao(h).wal) return [{ key: k3dBao(h).wal, label: 'Encrypt WAL too' }]
      return []
    },
    notes: (h) => {
      const out = []
      if (h.keyringFile) out.push('Turns off the keyring file: a server keeps its keys in one place.')
      if (isMongo(h)) out.push(`MongoDB writes its master key at first start, so this is set before the ${h.type === 'psm' ? 'node' : 'cluster'} is deployed and cannot be added later without re-creating the data.`)
      return out
    },
  },
  {
    // A directory is a Samba AD DC or the Intranet's OpenLDAP: the same picker in the panel.
    // Valkey has no picker: its valkey-ldap module is a checkbox, and only for the Intranet.
    service: ['sambaad', 'intranet'], kind: 'auth', field: 'ldapDirNodeId', section: 'Security',
    cant: 'authenticate users against a directory',
    verb: (h, now) => (now ? 'authenticates users against' : 'will authenticate users against'),
    frames: set('pxc', 'mysql', ...MONGO_FRAMES, 'valkeycluster'),
    nodes: set('ps', 'pg', 'psm', 'pmm', 'valkey'),
    refuse: (h, s) => {
      if (isMongo(h) && h.distribution === 'community') return 'MongoDB Community Server has no LDAP or Kerberos login: they come with PSMDB'
      if (isValkey(h)) {
        if (s.type !== 'intranet') return 'Valkey authenticates against the Intranet\'s OpenLDAP only: draw the line to the Intranet'
        if (h.os === 'ubuntu' || h.os === 'debian') return 'percona-valkey-ldap is not published for Ubuntu: choose Oracle Linux'
        return ''
      }
      if (h.type === 'mysql' && (h.psMajor || '8.0') === '5.7') return 'Percona Server 5.7 has no authentication_ldap_simple: choose 8.0 or newer'
      if (h.type === 'pg' && h.enableOIDC) return 'PostgreSQL cannot do LDAP and Keycloak logins at once: turn off Keycloak SSO first'
      if (isMongo(h) && h.enableOIDC) return 'MongoDB cannot do directory logins and Keycloak at once: turn off Keycloak SSO first'
      return ''
    },
    live: (h, s) => (isValkey(h) ? s.type === 'intranet' && !!h.useLdap : !!h.ldapAuth && h.ldapDirNodeId === s.id),
    patch: (h, s) => (isValkey(h) ? { useLdap: true } : { ldapAuth: true, ldapDirNodeId: s.id }),
    unpatch: (h) => (isValkey(h) ? { useLdap: false } : { ldapAuth: false, ldapDirNodeId: '' }),
    title: 'Directory login',
    explain: (h, s) => {
      const dc = nameOf(s)
      if (isValkey(h)) {
        return [
          `Loads the \`valkey-ldap\` module${h.type === 'valkey' ? '' : ' on every member'}, pointed at ${dc}'s OpenLDAP on port 389.`,
          'Directory users under \`ou=People\` log in with their own password; the default user keeps its password.',
        ]
      }
      const bind = s.type === 'intranet'
        ? `binding as the directory's admin and finding users by \`uid\` under \`ou=People\`, over LDAP on port 389`
        : `binding as \`ldapbind\` and finding users by \`sAMAccountName\`, over LDAP on port 389`
      if (h.type === 'pmm') {
        return [
          `Writes Grafana's \`ldap.toml\` for ${dc}, ${bind}.`,
          'Directory users sign in to PMM with the Editor role; accounts are created at first sign-in.',
        ]
      }
      if (h.type === 'pg') {
        return [
          `Adds an \`ldap\` line to pg_hba.conf, ${bind}. The \`postgres\` user keeps its password.`,
          ...(s.type === 'sambaad' ? ['With Kerberos: a \`postgres/<host>\` principal and keytab from the Samba DC, and a \`gss\` line in pg_hba.conf.'] : []),
        ]
      }
      if (h.type === 'psm') {
        return [
          `Adds \`security.ldap\` to mongod.conf, ${bind} (mechanism PLAIN).`,
          ...(s.type === 'sambaad' ? ['With Kerberos: a \`mongodb/<host>\` principal and keytab from the Samba DC, and GSSAPI.'] : []),
        ]
      }
      if (MONGO_FRAMES.includes(h.type)) {
        return [
          `Adds \`security.ldap\` to every member's mongod.conf${h.type === 'psmdb' ? ' and to mongos.conf' : ''} before the first start, ${bind} (mechanism PLAIN).`,
          ...(s.type === 'sambaad' ? [`With Kerberos: a \`mongodb/<host>\` principal and keytab from the Samba DC for every member${h.type === 'psmdb' ? ' and the mongos router' : ''}, and GSSAPI.`] : []),
        ]
      }
      return [
        `Loads \`authentication_ldap_simple\`${h.type === 'ps' ? '' : ' on every member'} through /etc/my.cnf.`,
        `Points it at ${dc}, ${bind}.`,
      ]
    },
    // Kerberos comes from a Samba DC; the Intranet's OpenLDAP has no KDC.
    choices: (h, s) => (s.type === 'sambaad' && (h.type === 'pg' || isMongo(h)) ? [{ key: 'kerberosAuth', label: 'Kerberos (GSSAPI) single sign-on too' }] : []),
  },
  {
    service: ['repository'], kind: 'repository', field: 'repositoryNodeId', section: 'General',
    cant: 'install from a Repository mirror',
    verb: (h, now) => (h.type === 'k3d'
      ? (now ? 'pulls its images from' : 'will pull its images from')
      : (now ? 'installs its packages from' : 'will install its packages from')),
    frames: set('pxc', 'mysql', 'innodb', ...MONGO_FRAMES, ...PG_FRAMES, 'valkeycluster', 'proxysql', 'k3d'),
    nodes: set('ps', 'pg', 'psm', 'valkey', 'proxysql', 'haproxy', 'pgbouncer', 'orchestrator', 'linuxclient'),
    live: (h, s) => h.repositoryNodeId === s.id,
    patch: (h, s) => ({ repositoryNodeId: s.id }),
    unpatch: () => ({ repositoryNodeId: '' }),
    title: 'Packages',
    explain: (h, s) => (h.type === 'k3d'
      ? [`Sets containerd's registry mirrors to ${nameOf(s)} (port 5000) and takes the operator from it, when the cluster is created.`]
      : [
          `Points the Percona repositories at ${nameOf(s)} for what it mirrors; anything else still comes from upstream unless the Repository is strict.`,
          `Waits for ${nameOf(s)} to be ready before installing.`,
        ]),
  },
  {
    service: ['seaweedfs'], kind: 'backup', field: 'seaweedfsNodeId', section: 'Backup',
    cant: 'back up to SeaweedFS',
    verb: (h, now) => (now ? 'backs up to' : 'will back up to'),
    frames: set('pxc', 'mysql', 'mysqlcerepl', ...MONGO_FRAMES, 'patroni', 'repmgr', 'pgstream', 'k3d'),
    nodes: set('ps', 'mysqlce', 'pg'),
    refuse: (h) => (h.type === 'k3d' && h.k3dOperator === 'everest'
      ? 'OpenEverest keeps its own backup storages: add SeaweedFS as one in the Everest UI'
      : ''),
    live: (h, s) => h.seaweedfsNodeId === s.id && (!backupFlag(h) || !!h[backupFlag(h)]),
    patch: (h, s) => {
      const flag = backupFlag(h)
      return {
        seaweedfsNodeId: s.id,
        ...(flag ? { [flag]: true } : {}),
        // Turning XtraBackup on also ships binary logs, as the panel does.
        ...(flag === 'useXtraBackup' && !h.useXtraBackup ? { xbPitr: true } : {}),
      }
    },
    unpatch: (h) => {
      const flag = backupFlag(h)
      return { seaweedfsNodeId: '', ...(flag ? { [flag]: false } : {}) }
    },
    title: 'Backups',
    explain: (h, s) => {
      const sw = nameOf(s)
      const flag = backupFlag(h)
      if (!flag) return [`Creates the secret \`${nameOf(h)}-backup-s3\` and makes ${sw} the operator's backup storage.`]
      if (flag === 'useXtraBackup') {
        return [
          `Configures XtraBackup's \`xbcloud\` for ${sw}'s S3 bucket; backups go under \`xtrabackup/${nameOf(h)}/\`.`,
          'You take backups from the Backup tab; with point-in-time restore, a timer ships the binary logs.',
        ]
      }
      if (flag === 'enablePBM') {
        return [
          `Creates a \`pbm\` user and runs \`pbm-agent\` on every member, storing to \`pbm/${nameOf(h)}\` in ${sw}'s bucket.`,
          'You take backups from the Backup tab.',
        ]
      }
      if (flag === 'useBarman') {
        return [`Archives WAL with \`barman-cloud-wal-archive\` to ${sw}'s bucket, and takes a first backup at deploy.`]
      }
      const out = [
        `Writes \`pgbackrest.conf\` with ${sw} as an S3 repository, and sets \`archive_command\` to archive WAL there.`,
        'Takes a first full backup at deploy.',
      ]
      if (h.type === 'patroni') out.push('New replicas are built from the backups.')
      return out
    },
    choices: (h) => (backupFlag(h) === 'useXtraBackup' ? [{ key: 'xbPitr', label: 'Ship binary logs for point-in-time restore', on: true }] : []),
  },
  {
    service: ['ceph'], kind: 'storage', field: 'cephNodeId', section: 'General',
    cant: 'keep its volumes on Ceph: only a K3D cluster can',
    verb: (h, now) => (now ? 'keeps its volumes on' : 'will keep its volumes on'),
    frames: set('k3d'),
    nodes: set(),
    refuse: (h) => {
      if (h.k3dOperator === 'everest') return 'OpenEverest manages its own storage'
      if (!h.k3dOperator) return `${nameOf(h)} has no operator yet: pick one first`
      return ''
    },
    live: (h, s) => h.k3dStorage === 'ceph' && h.cephNodeId === s.id,
    patch: (h, s) => ({ k3dStorage: 'ceph', cephNodeId: s.id }),
    unpatch: () => ({ k3dStorage: '', cephNodeId: '' }),
    title: 'Volumes',
    explain: (h, s) => [
      `Installs the Ceph CSI driver and makes \`ceph-rbd\` the default StorageClass: volumes are RBD images on ${nameOf(s)}, and can grow.`,
      'Creates the cluster without k3s\'s local-path storage and with the host\'s /dev mounted, which is decided when the cluster is created.',
    ],
  },
]

// SERVICE_TYPES are the node types a connection points at. They take a line from either end.
export const SERVICE_TYPES = new Set(RULES.flatMap((r) => r.service))

// oidcPin is the version move Keycloak SSO makes on each engine, as the panel's toggle does.
function oidcPin(h) {
  if (h.type === 'ps' || h.type === 'mysql') return psOidcPinPatch(h)
  if (h.type === 'pxc') return pxcOidcPinPatch(h)
  if (h.type === 'pg') return pgOidcPinPatch(h)
  return {}
}

// versionMove says in words what a version pin changes, or '' when it changes nothing visible.
function versionMove(h, pin) {
  const [mk, vk] = Object.keys(pin)
  if (!mk) return ''
  const product = { psMajor: 'Percona Server', pxcMajor: 'PXC', pgMajor: 'PostgreSQL' }[mk]
  if (pin[mk] === (h[mk] || '') && !h[vk]) return ''
  return `${product} ${pin[mk]} (latest minor)`
}

const isService = (end) => !end.frame && !end.obj.frameId && SERVICE_TYPES.has(end.obj.type)

// connectionBetween is what a line between ends a and b means, or null when neither end is a
// service (then it is a link, not a setting). Otherwise it is one of:
//   { ok: true, holder, service, rule, frame, sentence, live, replaces, patch, notes, choices }
//   { ok: false, holder, service, why }
// typeName(end) names an end's type for the refusal ("a Valkey cluster").
export function connectionBetween(a, b, typeName = (e) => e.obj.type) {
  if (!a?.obj || !b?.obj || a.obj.id === b.obj.id) return null
  if (!isService(a) && !isService(b)) return null
  // Either way round: the end a rule says holds the setting is the holder.
  const pairs = []
  if (isService(b)) pairs.push([a, b])
  if (isService(a)) pairs.push([b, a])
  for (const [h, s] of pairs) {
    const rule = RULES.find((r) => r.service.includes(s.obj.type) && (h.frame ? r.frames : r.nodes).has(h.obj.type))
    if (rule) return describe(rule, h, s)
  }
  // No rule fits. Say why from the service the line was dropped on, or else from the one it
  // started at.
  const [h, s] = pairs[0]
  const rule = RULES.find((r) => r.service.includes(s.obj.type))
  return { ok: false, holder: h.obj, service: s.obj, why: `${typeName(h)} can't ${rule.cant}.` }
}

function describe(rule, h, s) {
  const holder = h.obj
  const service = s.obj
  const refusal = rule.refuse?.(holder, service) || ''
  if (refusal) return { ok: false, holder, service, rule, why: `${refusal[0].toUpperCase()}${refusal.slice(1)}.` }
  const live = rule.live(holder, service)
  const prev = holder[rule.field]
  return {
    ok: true,
    holder,
    service,
    rule,
    frame: !!h.frame,
    live,
    // What it replaces: the holder already points at another node of this kind.
    replaces: !live && typeof prev === 'string' && prev && prev !== service.id ? prev : '',
    sentence: `${nameOf(holder)} ${rule.verb(holder, live)} ${nameOf(service)}`,
    patch: rule.patch(holder, service),
    unpatch: rule.unpatch(holder, service),
    choices: (rule.choices?.(holder, service) || []).map((c) => ({ ...c, on: holder[c.key] ?? c.on ?? false })),
    title: rule.title,
    explain: rule.explain(holder, service),
    notes: rule.notes?.(holder, service) || [],
  }
}

// connectableWith lists the ends a line from `from` could be dropped on to make a connection,
// for highlighting them while the line is drawn.
export function connectableWith(from, ends) {
  const out = new Set()
  for (const e of ends) {
    const c = connectionBetween(from, e)
    if (c?.ok) out.add(e.obj.id)
  }
  return out
}
