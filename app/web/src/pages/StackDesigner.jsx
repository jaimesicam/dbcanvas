import { Fragment, createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../components/Icons.jsx'
import { FileToolChecks, DBFileToolChecks } from '../components/FileTools.jsx'
import { MySQLTuningFields } from '../components/MySQLTuning.jsx'
import { Card, Button, Badge, Field, ConfirmButton, InfoRow, inputCls, toneTile, NodeCode } from '../components/ui.jsx'
import { ArchField, archFacts, archCardLabel } from '../components/ArchField.jsx'
import { RuntimeField, SELinuxField, isVMNode, limaShellCommand, nodeHandle, nodeHandleLabel } from '../components/RuntimeField.jsx'
import { useCrumbs } from '../components/Shell.jsx'
import { StatusPill as SharedPill, deployStatus } from '../components/StatusPill.jsx'
import { hashPage, hashSection, pageAddress, stackSection, parseStackSection } from '../lib/route.js'
import { engineOf, engineTone, nodeCode, tileGradient, tileStyle } from '../lib/engines.js'
import { Avatar } from '../components/Avatar.jsx'
import { relTime, notifApi } from '../lib/notifApi.js'
import { stackState, lifeLeft, rowAction, FILTERS, attention, describe } from '../lib/stacksHome.js'
import { StatusPill, StatusDot, Sparkline, LifeRing, HostFooter, AttentionCard, ActivityCard } from '../components/StacksHome.jsx'
import { dashApi } from '../lib/dashApi.js'
import { Help, Hint } from '../components/Tooltip.jsx'
import { HELP, MENU_HELP, nodeHelp } from '../lib/help.js'
import { usePolling } from '../lib/usePolling.jsx'
import { usePPGComponents, ppgComponents, ppgAvailable } from '../lib/ppgComponents.js'
import { useMySQLFeatures, mysqlHas } from '../lib/mysqlFeatures.js'
import { useLiveStates, LIVE_INTERVALS } from '../lib/useLiveStates.js'
import LiveOverlay, { LiveDetailsBody } from '../components/LiveOverlay.jsx'
import NodeTable from '../components/NodeTable.jsx'
import {
  LiveStrip, ProblemBadge, ClusterTable, LBList, problemCount, healthRing, healthDot, Track,
  LIVE_MEMBER_EXTRA, LIVE_NODE_EXTRA, TABLE_GAP, tableHeight, tableWidth, lbHeight, LB_MIN_W, footprints, countOverlaps, fixLayout, sizeSignature,
} from '../components/LiveCard.jsx'
import { sendHandoff, useHandoff } from '../lib/handoff.js'
import { stackGoneState, stackUnavailable, markStackDeleting, useStacksGone } from '../lib/stackGone.js'
import { stackApi, templateApi, imageApi, mongoDownloadURL, k8sPods, isBuiltinTemplate, frameApi, patroniApi, k3dPGPromote, TTL_OPTIONS, DEPLOY_TONE, NODE_UPLOAD_DESTS, PRODUCT_OS_FAMILIES } from '../lib/stackApi.js'
import { kindOf as aioKindOf, familyOf as aioFamilyOf } from '../lib/aioPorts.js'
import { showEOL, showExperimental, visibleGroups } from '../lib/experimental.js'
import IntranetManager from './IntranetManager.jsx'
import SambaManager from './SambaManager.jsx'
import PMMManager from './PMMManager.jsx'
import PXCManager from './PXCManager.jsx'
import ProxySQLManager from './ProxySQLManager.jsx'
import MySQLManager from './MySQLManager.jsx'
import ClusterSyncPanel from '../components/ClusterSyncPanel.jsx'
import InnoDBManager from './InnoDBManager.jsx'
import MongoDBManager from './MongoDBManager.jsx'
import SeaweedFSManager from './SeaweedFSManager.jsx'
import CephManager from './CephManager.jsx'
import OpenBaoManager from './OpenBaoManager.jsx'
import K3DManager from './K3DManager.jsx'
import PatroniManager from './PatroniManager.jsx'
import HAProxyManager from './HAProxyManager.jsx'
import { BigHoleLink, BigHoleOption } from '../components/BigHole.jsx'
import PgBouncerManager from './PgBouncerManager.jsx'
import PGManager from './PGManager.jsx'
import RepmgrManager from './RepmgrManager.jsx'
import PGStreamManager from './PGStreamManager.jsx'
import SpockManager from './SpockManager.jsx'
import { AllInOneForm, AllInOneManager } from './AllInOne.jsx'
import { RepositoryForm, RepositoryManager, RepositoryPicker } from './Repository.jsx'
import {
  MariaDBNodeForm, MariaDBFrameForm, MariaDBGaleraFrameForm,
  MySQLCENodeForm, MySQLCEFrameForm, MySQLCEInnoDBFrameForm,
  UpstreamMemberForm,
} from './UpstreamForms.jsx'
import { useTerminals } from '../terminal/TerminalProvider.jsx'
import { useFiles } from '../dock/Files.jsx'
import { SecretInline, SecretValue, CopyButton as CopyBtn } from '../components/Secret.jsx'
import {
  PORTS, dist, portPoint, edgePath, screenToWorld, zoomAt,
} from '../lib/canvas.js'
import { useSettings } from '../settings/SettingsProvider.jsx'
import { useAuth } from '../auth/AuthProvider.jsx'
import { useRefresh } from '../lib/useRefresh.jsx'
import { useSession } from '../session/SessionProvider.jsx'
import { useBrowser } from '../browser/BrowserProvider.jsx'
import { nodeDesktopPages, nodeWebLinks } from '../lib/nodeLinks.js'
import { stackRelations, relationPorts, bezierMid, RELATION_KINDS } from '../lib/relations.js'
import { DIST_MDB, DIST_PGDG, isMDB, isPGDG, distTypeLabel, distNamePrefix, mongoShort, repmgrMajors } from '../lib/distribution.js'
import { useDialog } from '../components/Dialog.jsx'
import { ActivityPanel } from '../components/Activity.jsx'
import { useStackAlerts, HealthButton, StackHistoryPanel, ErrorLogTail, BackupChip } from '../components/StackHistory.jsx'

const NODE_W = 212
// A node card carries an icon, its name, one short word on what it is, and its status
// — so it is one row tall. It used to also print the type blurb and the OS/version
// line, which is what a canvas is worst at: three lines of prose in 212px wrapped,
// clipped at the card's bottom edge, and turned a diagram into a wall of
// half-sentences. Those details moved into the card's tooltip, where they have room to
// be readable. The one line that stayed under the name is a label, never prose: the
// type ("ProxySQL") until the node is deployed, then what it runs ("PXC 8.4.5-5").
const NODE_H = 56
const SNAP = 26

// Node-type catalog.
export const NODE_TYPES = {
  intranet: {
    label: 'Intranet',
    sub: 'Squid Proxy · DNS · Mail · OpenLDAP · CA',
    color: '#6366f1',
    icon: 'Server',
    singleton: true,
    ports: false, // self-contained; no connection endpoints
    osOptions: [{ id: 'oel9', label: 'Oracle Linux 9' }],
  },
  sambaad: {
    label: 'Samba AD DC',
    slug: 'sambaad',
    sub: 'Active Directory · LDAP · Kerberos',
    color: '#0ea5e9',
    icon: 'Server',
    singleton: true,
    ports: false,
    osOptions: [{ id: 'ubuntu', label: 'Ubuntu 24.04' }],
    defaults: { osVersion: '24.04', generateCert: false, certTtlValue: 365, certTtlUnit: 'days', useProxy: false },
  },
  pmm: {
    label: 'PMM 3',
    slug: 'pmm',
    sub: 'Percona Monitoring & Management',
    color: '#0ea5e9',
    icon: 'Monitor',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'pmm', label: 'percona/pmm-server' }],
    defaults: { version: '', adminPassword: '', generateCert: false },
  },
  // PMM 2 — end of life, offered only where EOL is on (app/eol.go, app/pmm2.go). Its own
  // type rather than a version of PMM3 because nothing about the two is shared past the
  // image name, and deliberately bare: a version, and nothing on the canvas can point at
  // it — every PMM picker here filters on type 'pmm'.
  // Repository — a yum/apt mirror of the Percona repositories plus a container registry, holding
  // only what its design lists (app/repository.go). Nothing links to it with a line: database
  // nodes, clusters and K3D frames point at it through their own Repository field.
  repository: {
    label: 'Repository',
    slug: 'repo',
    sub: 'yum/apt mirror + container registry for other nodes',
    color: '#0d9488',
    icon: 'Package',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'ubuntu', label: 'Ubuntu 24.04' }],
    defaults: {
      osVersion: '24.04', repoTargets: ['oraclelinux-9'], repoArches: [],
      repoPackages: [], repoImages: [], repoOperators: [],
      repoDebug: false, repoStrict: false, repoProtocol: 'auto', useProxy: false,
    },
  },
  pmm2: {
    label: 'PMM 2',
    slug: 'pmm2',
    sub: 'PMM 2 server (end of life)',
    color: '#64748b',
    icon: 'Monitor',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'pmm2', label: 'percona/pmm-server' }],
    defaults: { version: '2.44.1' },
  },
  // PXC nodes live inside a PXC cluster frame (not added from the toolbar
  // directly); this entry only supplies the color/icon used to render them.
  pxc: {
    label: 'PXC Node',
    slug: 'pxc',
    sub: 'Percona XtraDB Cluster',
    color: '#a855f7',
    icon: 'Database',
  },
  // Percona Server replication members live inside a Percona Server Replication frame.
  mysql: {
    label: 'Percona Server',
    slug: 'mysql',
    sub: 'Percona Server replication member',
    color: '#2563eb',
    icon: 'Database',
  },
  // InnoDB Cluster / GR members live inside an InnoDB Cluster/GR frame.
  innodb: {
    label: 'InnoDB Cluster / GR',
    slug: 'innodb',
    sub: 'Group Replication member',
    color: '#0891b2',
    icon: 'Database',
  },
  // PS MongoDB members (mongod shard/config + mongos router) live inside a fixed
  // PSMDB Sharded Cluster frame.
  psmdb: {
    label: 'PS MongoDB',
    slug: 'psmdb',
    sub: 'PS MongoDB member',
    color: '#10b981',
    icon: 'Database',
  },
  // PS MongoDB replica-set members live inside a PSMDB RS frame.
  psmrs: {
    label: 'PSMDB RS',
    slug: 'psmrs',
    sub: 'PS MongoDB replica-set member',
    color: '#059669',
    icon: 'Database',
  },
  // Valkey Cluster members. This entry existed nowhere for a long time, which was not
  // harmless: the member card lookup falls back to NODE_TYPES.intranet, so every shard
  // in a Valkey Cluster rendered with the Intranet's icon and colour. Every other
  // frame's member type has an entry here; this was the only one missing.
  valkeycluster: {
    label: 'Valkey Cluster',
    slug: 'valkeycluster',
    sub: 'Valkey Cluster shard member',
    color: '#7c3aed',
    icon: 'Database',
  },
  // Patroni members (PostgreSQL + Patroni + etcd) live inside a Patroni cluster frame.
  patroni: {
    label: 'Patroni',
    slug: 'patroni',
    sub: 'PostgreSQL + Patroni + etcd',
    color: '#336791',
    icon: 'Database',
  },
  // repmgr members (PostgreSQL + repmgr streaming replication) live inside a repmgr
  // cluster frame.
  repmgr: {
    label: 'repmgr',
    slug: 'repmgr',
    sub: 'PostgreSQL + repmgr',
    color: '#0e7490',
    icon: 'Database',
  },
  // Streaming replication members (PostgreSQL's own physical replication, no failover
  // manager) live inside a streaming replication frame.
  pgstream: {
    label: 'Streaming',
    slug: 'pgstream',
    sub: 'PostgreSQL streaming replication',
    color: '#1d4ed8',
    icon: 'Database',
  },
  spock: {
    label: 'Spock',
    slug: 'spock',
    sub: 'PostgreSQL + Spock (multi-master)',
    color: '#dc2626',
    icon: 'Database',
  },
  // k3s nodes inside a K3D cluster frame (the first is the server, the rest agents).
  k3d: {
    label: 'k3s node',
    slug: 'k3s',
    sub: 'Kubernetes node (k3s)',
    color: '#326ce5',
    icon: 'Grid',
  },
  // Nodes of a Kubeadm cluster frame (the first by label is the control plane, the rest workers).
  kubeadm: {
    label: 'Kubeadm node',
    slug: 'kube',
    sub: 'Kubernetes node (kubeadm)',
    color: '#3f51b5',
    icon: 'Grid',
  },
  // Standalone single Percona Server for MongoDB instance (no replication).
  psm: {
    label: 'PSMDB',
    slug: 'psm',
    sub: 'PS MongoDB (standalone)',
    color: '#059669',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — the Support Sim and Stock Market Sim link to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', psmdbMajor: '8.0', psmdbVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0,
      enableOIDC: false, keycloakNodeId: '', oidcRealm: 'mongodb',
      oidcClientId: 'mongodb-client', oidcAuthClaim: 'MyClaim', oidcUseAuthClaim: true,
      enableVault: false, openbaoNodeId: '',
    },
  },
  // Standalone single Percona Server instance (no replication).
  ps: {
    label: 'Percona Server',
    slug: 'ps',
    sub: 'Percona Server (standalone)',
    color: '#2563eb',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — the Stock Market Sim and Ledger Sim link to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', psMajor: '8.0', psVersion: '',
      rootPassword: '', gtid: true, pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0,
      enableOIDC: false, keycloakNodeId: '', oidcRealm: 'dbcanvas',
      enableVault: false, openbaoNodeId: '',
    },
  },
  // MariaDB, from mariadb.org. Both packaging families are offered: unlike the
  // Percona nodes this upstream publishes Debian builds dbcanvas can use directly.
  mariadb: {
    label: 'MariaDB',
    slug: 'mariadb',
    sub: 'MariaDB (standalone)',
    color: '#c0765a',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — a Stock Market Sim node links to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', mariadbMajor: '11.4', mariadbVersion: '',
      rootPassword: '', gtid: true, pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0,
    },
  },
  mariadbrepl: {
    label: 'MariaDB Replication',
    slug: 'mariadbrepl',
    sub: 'MariaDB replication member',
    color: '#c0765a',
    icon: 'Database',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: { exportEnabled: false, exportHostPort: 0 },
  },
  mariadbgalera: {
    label: 'MariaDB Galera',
    slug: 'mariadbgalera',
    sub: 'MariaDB Galera member',
    color: '#a85d43',
    icon: 'Database',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: { exportEnabled: false, exportHostPort: 0 },
  },
  // Oracle's MySQL Community builds, from repo.mysql.com.
  mysqlce: {
    label: 'MySQL',
    slug: 'mysqlce',
    sub: 'MySQL Community (standalone)',
    color: '#00758f',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — a Stock Market Sim node links to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', mysqlceMajor: '8.4', mysqlceVersion: '',
      rootPassword: '', gtid: true, pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0,
    },
  },
  mysqlcerepl: {
    label: 'MySQL Replication',
    slug: 'mysqlcerepl',
    sub: 'MySQL replication member',
    color: '#00758f',
    icon: 'Database',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: { exportEnabled: false, exportHostPort: 0 },
  },
  mysqlceinnodb: {
    label: 'MySQL InnoDB / GR',
    slug: 'mysqlceinnodb',
    sub: 'MySQL InnoDB Cluster member',
    color: '#005d72',
    icon: 'Database',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: { exportEnabled: false, exportHostPort: 0 },
  },
  // Standalone single PostgreSQL instance (no Patroni/etcd/replication).
  pg: {
    label: 'PostgreSQL',
    slug: 'pg',
    sub: 'PostgreSQL (standalone)',
    color: '#336791',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — the Stock Market Sim, Ledger Sim and pgvector Support Sim link to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', pgMajor: '16', pgVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      usePgBackRest: false, seaweedfsNodeId: '',
      enableVault: false, openbaoNodeId: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0,
    },
  },
  proxysql: {
    label: 'ProxySQL',
    slug: 'proxysql',
    sub: 'ProxySQL — MySQL proxy',
    color: '#f59e0b',
    icon: 'ProxySQL',
    singleton: false,
    ports: true, // links to a PXC or MySQL replication frame (data flows backend → ProxySQL)
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9',
      proxysqlMajor: '2', proxysqlVersion: '', mode: 'singlewrite',
      exportEnabled: false, exportHostPort: 0, pmmNodeId: '', useProxy: false,
    },
  },
  // HAProxy — a TCP load balancer fronting ONE database cluster: a Patroni PostgreSQL
  // cluster OR a Percona XtraDB Cluster (mutually exclusive). Links to the cluster frame
  // (data flows cluster → HAProxy) and routes writes/reads via the backend's health
  // checks (Patroni REST for Patroni; clustercheck :9200 for PXC).
  haproxy: {
    label: 'HAProxy',
    slug: 'haproxy',
    sub: 'HAProxy — fronts Patroni, repmgr, Spock, PXC or MySQL replication',
    color: '#22c55e',
    icon: 'ProxySQL',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9',
      exportEnabled: false, exportHostPort: 0, pmmNodeId: '', useProxy: false,
    },
  },
  // PgBouncer — a PostgreSQL connection pooler in front of ONE PostgreSQL backend: a
  // standalone PostgreSQL node, or a Patroni, repmgr or Spock cluster frame (mutually
  // exclusive). Links to the backend the same way HAProxy does (data flows backend →
  // pool), but it is the other half of the proxy pair and not a second copy of it:
  // HAProxy balances TCP across members and leaves N clients as N backend connections;
  // PgBouncer terminates the PostgreSQL protocol so N clients share a much smaller
  // pool of server connections. Its options are almost all Postgres-topology-aware —
  // see PgBouncerForm.
  pgbouncer: {
    label: 'PgBouncer',
    slug: 'pgbouncer',
    sub: 'PgBouncer — pooling for PostgreSQL, Patroni, repmgr or Spock',
    color: '#0ea5e9',
    icon: 'ProxySQL',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9',
      pgMajor: '', // "" → follow the linked backend's PostgreSQL series
      pgbPoolMode: 'transaction', pgbAuthType: 'scram-sha-256', pgbAuthQuery: true,
      pgbMaxClientConn: 500, pgbDefaultPoolSize: 20, pgbMinPoolSize: 0,
      pgbReservePoolSize: 0, pgbMaxDbConnections: 0, pgbServerIdleTimeout: 0,
      pgbIgnoreStartupParams: 'extra_float_digits,options,search_path',
      pgbServerTLS: 'prefer',
      pgbRouting: '', pgbDatabase: '',
      pgbFollowPrimary: true, pgbWatchInterval: 5,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      exportEnabled: false, exportHostPort: 0, useProxy: false,
    },
  },
  // Percona Orchestrator — topology visualization / failure-detection for an async or
  // semi-sync MySQL replication frame (not PXC, and not the Galera/GR types: their
  // members elect their own primary). Unlike HAProxy/ProxySQL it is NOT wired via a
  // canvas association line: a replication frame optionally points at
  // it through its own "Monitored by (Orchestrator)" picker (orchestratorNodeId),
  // the same optional relationship PMM already has (pmmNodeId) — so it carries no
  // connection endpoints of its own. Its web UI is always published to the host
  // (like PMM and the app simulators), not an opt-in export toggle.
  orchestrator: {
    label: 'Orchestrator',
    slug: 'orchestrator',
    sub: 'Percona Orchestrator — MySQL topology & failure detection',
    color: '#f97316',
    icon: 'Monitor',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9',
      orchestratorVersion: '', alertEmail: 'admin', useProxy: false,
    },
  },
  // SeaweedFS — an S3-compatible object store (backup target). Like PMM it runs a
  // ready-made image (pulled at deploy), not a systemd OS image.
  seaweedfs: {
    label: 'SeaweedFS',
    slug: 'seaweedfs',
    sub: 'S3-compatible object storage (backups)',
    color: '#14b8a6',
    icon: 'Bucket',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'seaweedfs', label: 'chrislusf/seaweedfs' }],
    defaults: { accessKey: 'seaweedfs', secretKey: '', bucket: '' },
  },
  // Ceph — block storage for K3D frames (app/ceph.go): one container from Ceph's own image with a
  // monitor, a manager and one OSD on a sparse file. A frame that picks it keeps its volumes there
  // as RBD images, which — unlike k3s's local-path — can grow.
  ceph: {
    label: 'Ceph',
    slug: 'ceph',
    sub: 'Block storage for K3D volumes',
    color: '#ef4444',
    icon: 'Disk',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'ceph', label: 'quay.io/ceph/ceph' }],
    defaults: { cephOsdSizeGb: 20 },
  },
  // Keycloak — a per-stack singleton OpenID Connect identity provider. A standalone
  // PSMDB node can enable MONGODB-OIDC authentication against it. Runs the upstream
  // keycloak image in dev mode (pulled at deploy); console published to the host.
  keycloak: {
    label: 'Keycloak',
    slug: 'keycloak',
    sub: 'OIDC identity provider',
    color: '#4f46e5',
    icon: 'Users',
    singleton: true,
    ports: false,
    osOptions: [{ id: 'keycloak', label: 'quay.io/keycloak/keycloak' }],
    defaults: { generateCert: true, certTtlValue: 365, certTtlUnit: 'days' },
  },
  // OpenBao — a Vault-compatible secrets manager, used as the KMS for Percona data-at-rest
  // encryption (PS MySQL keyring_vault, PSMDB security.vault). Installed from EPEL on the
  // systemd Oracle Linux 9 image, so — unlike the pulled-image nodes — it is OEL9-only.
  // TLS from the Intranet CA is the default: the Percona engines verify it with that CA.
  openbao: {
    label: 'OpenBao',
    slug: 'openbao',
    sub: 'Secrets manager (Vault-compatible KMS)',
    color: '#eab308',
    icon: 'Vault',
    singleton: true,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux 9' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', useProxy: false,
      generateCert: true, certTtlValue: 365, certTtlUnit: 'days',
    },
  },
  // VNC — a desktop "jump box" (XFCE over web VNC) with the Percona client
  // tools preinstalled, for ad-hoc troubleshooting. Runs the pre-baked desktop image
  // dbcanvas-vnc:ubuntu-24.04-<arch> (built from the bundled Dockerfile), so the release is pinned and
  // the form asks for the architecture only.
  vnc: {
    label: 'VNC',
    slug: 'vnc',
    sub: 'Desktop + web VNC (DB clients)',
    color: '#dd4814',
    icon: 'Monitor',
    singleton: true,
    ports: false,
    osOptions: [{ id: 'ubuntu', label: 'Ubuntu' }],
    defaults: {
      os: 'ubuntu', osVersion: '24.04',
      vncUser: 'dbadmin', vncPassword: '', useProxy: false,
    },
  },
  // Standalone Valkey — installed via percona-release (the "valkey-91" repo) on a
  // systemd base image, like every other Percona product. Analogue of the standalone
  // Percona Server node: a password (requirepass) + optional LDAP auth.
  valkey: {
    label: 'Valkey',
    slug: 'valkey',
    sub: 'Valkey (standalone)',
    color: '#7c3aed',
    icon: 'Database',
    singleton: false,
    ports: true, // connectable — a Stock Market Sim node links to it
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', valkeyMajor: '9.1', valkeyVersion: '',
      rootPassword: '', useLdap: false, pmmNodeId: '', useProxy: false,
      exportEnabled: false, exportHostPort: 0,
    },
  },
  // Linux Client — a bare systemd host on any OS image dbcanvas supports, with no
  // product installed and no PMM monitoring. A jump box / test client for reaching
  // the stack's other nodes. Hosts are named linuxclient1, linuxclient2, … (no
  // zero-padded dash, unlike every other type) via plainSequentialLabel below.
  linuxclient: {
    label: 'Linux Client',
    slug: 'linuxclient',
    sub: 'Bare OS host — no product, no monitoring',
    color: '#64748b',
    icon: 'Server',
    singleton: false,
    ports: false,
    plainSequentialLabel: true,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }, { id: 'debian', label: 'Debian' }],
    defaults: { os: 'oraclelinux', osVersion: '9', useProxy: false, lcKubectl: false, lcHelm: false, lcCmctl: false, lcCfssl: false,
      lcMysqlClient: false, lcMysqlShell: false, lcMongosh: false, lcPsql: false, lcClusterSync: false,
      lcInnodump: false, lcBinlogsum: false, lcGcacheInspector: false, lcMydumper: false },
  },
  // MClusterAdmin — a third-party MongoDB administration panel. Runs upstream's own
  // published image, pulled at deploy like PMM's and Keycloak's, so it carries no
  // os/osVersion/arch. Its web UI port is published to the host like PMM's, so no
  // VNC desktop is needed.
  //
  // ports:false, unlike the simulators. A simulator's association
  // line is load-bearing — its provisioner walks the edge graph to find the database
  // it drives — but this panel talks to nothing at deploy time, so a connector on it
  // offered a line that carried a hint and no wiring. What replaces it: if the stack
  // has exactly one MongoDB, DBCanvas prepares that cluster's connection string
  // (mcaTarget in app/mclusteradmin.go); with several, the panel hands over the
  // madmin credentials and you type the host.
  mclusteradmin: {
    label: 'MClusterAdmin',
    slug: 'mclusteradmin',
    sub: 'MongoDB administration panel',
    color: '#10b981',
    icon: 'Sliders',
    singleton: false,
    ports: false,
    // The id stays 'mclusteradmin' — it is the persisted `os` of every panel node
    // already saved in a design; only the label follows the image to its registry.
    osOptions: [{ id: 'mclusteradmin', label: 'ghcr.io/przemekmalkowski/mclusteradmin' }],
    defaults: { viewOnly: false, mcaAdminPassword: '', mcaReadonlyPassword: '' },
  },
  // Support Sim — the MongoDB Vector Search Support Desk: a help desk whose tickets are
  // embedded in-process and acted on with $vectorSearch (answer, route, merge, raise an
  // incident), scored live against keyword search, plus a Vector Lab that teaches the
  // pieces. First-party image, no OS fields. Links to a PSMDB node or frame — ideally a
  // replica set / sharded cluster with Vector search on — or to a K3D frame running the
  // PSMDB operator (see supportSimTarget in app/supportsim.go).
  supportsim: {
    label: 'Support Sim',
    slug: 'supportsim',
    sub: 'MongoDB Vector Search Support Desk + Vector Lab',
    color: '#00a37a',
    icon: 'Flask',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'supportsim', label: 'dbcanvas-supportsim' }],
    defaults: {},
  },
  // pgvector Support Sim — the same help desk and image as Support Sim, run against
  // PostgreSQL (DB_ENGINE=postgres) with pgvector's HNSW index instead of $vectorSearch.
  // Links to one PostgreSQL target: a standalone pg node, a Patroni/repmgr/Spock frame,
  // an HAProxy or PgBouncer node in front of one, or a K3D frame running a PostgreSQL
  // operator (see pgVectorSimTarget in app/pgvectorsim.go).
  pgvectorsim: {
    label: 'pgvector Support Sim',
    slug: 'pgvectorsim',
    sub: 'PostgreSQL pgvector Support Desk + Vector Lab',
    color: '#336791',
    icon: 'Flask',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'supportsim', label: 'dbcanvas-supportsim' }],
    defaults: {},
  },
  // All in One — ONE container running many database instances side by side,
  // instead of one product per node. It carries no connection endpoints
  // (ports:false) on purpose: every relationship an instance has (PMM, LDAP,
  // OpenBao, the instance a proxy fronts) is a drop-down inside the node's form,
  // not a line drawn on the canvas. Instance options live in node.aioInstances;
  // see app/aio.go and pages/AllInOne.jsx.
  aio: {
    label: 'All in One',
    slug: 'aio',
    sub: 'Every database feature in one container',
    color: '#7c3aed',
    icon: 'Server',
    singleton: false,
    ports: false,
    osOptions: [{ id: 'oraclelinux', label: 'Oracle Linux' }, { id: 'ubuntu', label: 'Ubuntu' }],
    defaults: {
      os: 'oraclelinux', osVersion: '9', useProxy: false,
      aioPsMajor: '8.0', aioPsVersion: '', aioPxcMajor: '8.0', aioPxcVersion: '',
      aioPsmdbMajor: '8.0', aioValkeyMajor: '9.1', aioProxysqlMajor: '2',
      aioInstances: [],
    },
  },
  // Stock Market Sim — a stock-exchange app with full browser CRUD, a live
  // dashboard and a printable report: a working application you operate. Runs dbcanvas's
  // own first-party image, so no os/osVersion/arch fields. Two ways to reach a
  // database: linked to a standalone node on the canvas via an association line
  // (see endpointKind/tryConnect), or a manual connection typed into the form —
  // which needs no line at all and can point at a database outside the stack.
  // Its dashboard port is published to the host (like PMM), so no VNC desktop
  // is needed to reach it.
  stocksim: {
    label: 'Stock Market Sim',
    slug: 'stocksim',
    sub: 'Stock exchange app on MySQL, PostgreSQL, MongoDB or Valkey',
    color: '#14b8a6',
    icon: 'Flask',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'stocksim', label: 'dbcanvas-stocksim' }],
    defaults: {
      ssMode: 'linked', ssEngine: 'mysql', ssTLS: 'prefer', ssDatabase: 'stocksim',
      ssWorkingSet: '', ssThreads: 0, ssSplitReads: false,
      ssIdleTxn: '', ssExtraTables: 0, ssTempTables: 'off',
      ssLockContention: 'off', ssScanQueries: 0, ssWritePressure: 'off',
    },
  },
  // The Stock Market Sim's JDBC sibling. Same two-mode connection story, but what
  // it varies is the *client*: which JDBC driver, which URL properties, which
  // HikariCP settings, which isolation level. Amber rather than teal so the two
  // are not mistaken for each other on a canvas that holds both.
  ledgersim: {
    label: 'Ledger Sim',
    slug: 'ledgersim',
    sub: 'JDBC + HikariCP order/payment ledger on MySQL or PostgreSQL',
    color: '#f59e0b',
    icon: 'Flask',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'ledgersim', label: 'dbcanvas-ledgersim' }],
    defaults: {
      lsMode: 'linked', lsEngine: 'mysql', lsDriver: 'mysql-connector-j',
      lsTLS: 'prefer', lsDatabase: 'ledgersim', lsPoolMode: 'pooled', lsThreads: 0, lsPoolMax: 0,
      lsIsolation: '', lsRevenueShards: 8, lsDeadlockShare: 0, lsHotShare: 0,
      lsCustomers: 0, lsStartPaused: false,
    },
  },
  // Performance Sim: stressors for a MySQL-family, PostgreSQL, MongoDB or Valkey
  // server or cluster, every one of them chosen on its dashboard; the node sets
  // only where the database is (a line, an All in One instance or an address).
  perfsim: {
    label: 'Performance Sim',
    slug: 'perfsim',
    sub: 'Stressors and their live impact on a MySQL, PostgreSQL, MongoDB or Valkey cluster',
    color: '#e11d48',
    icon: 'Sliders',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'perfsim', label: 'dbcanvas-perfsim' }],
    defaults: {},
  },
  // Pager Panic: an on-call game played against a Kubeadm Cluster of 3 or more nodes.
  // Its only setting is the line to that cluster; everything else happens in the game.
  pagerpanic: {
    label: 'Pager Panic',
    slug: 'pagerpanic',
    sub: 'An on-call game: real faults on a Kubeadm Cluster, a timer on each ticket',
    color: '#ff3d7f',
    icon: 'Sparkles',
    singleton: false,
    ports: true,
    osOptions: [{ id: 'pagerpanic', label: 'dbcanvas-pagerpanic' }],
    defaults: {},
  },
}

// SIM_NODE_TYPES are the application simulators: the nodes that exist to put load on
// a database rather than to be one. What they have in common on the canvas is a
// load-bearing association line — their provisioner walks the edge graph to find the
// database they drive — which is why the line gets a caption of its own ("app
// connection"), and why MClusterAdmin, a panel that merely *displays* data, is not in
// here: it carries no connector at all.
export const SIM_NODE_TYPES = new Set(['stocksim', 'ledgersim', 'supportsim', 'pgvectorsim', 'perfsim', 'pagerpanic'])

// isReplEdge distinguishes the two kinds of line the canvas draws with one edge list: a
// cross-cluster replication link ('async' / 'bidir'), and everything else — an
// association line, which is a data-flow relationship between an application, a proxy
// and a database. They are stored together and must not be counted together: see the
// cardinality guards in createFlow.
export const isReplEdge = (ed) => ed?.type === 'async' || ed?.type === 'bidir'

// associationBlocked reports why a proposed association edge may not be added, or '' if
// it may. It is the cardinality rule, and it is a pure exported function because that is
// where a real bug lived unnoticed: the counts used to include replication edges, so a
// PXC-operator cluster that replicated to another one was already "sending" and a Stock
// Market Sim node could not be attached to it, while its replica accepted the same line.
//
//   - a destination takes at most one incoming edge — this is what makes "an HAProxy
//     fronts exactly one cluster" and "a simulator drives exactly one target" true;
//   - with singleOutgoing, a source sends at most one;
//   - and one line per pair, whichever way round it was drawn.
export function associationBlocked(edges, fromId, toId, opts = {}) {
  const E = (edges || []).filter((ed) => !isReplEdge(ed))
  if (E.some((ed) => ed.to.node === toId)) return 'destination already receives'
  if (opts.singleOutgoing && E.some((ed) => ed.from.node === fromId)) return 'source already sends'
  if (E.some((ed) => (ed.from.node === fromId && ed.to.node === toId) || (ed.from.node === toId && ed.to.node === fromId))) return 'already linked'
  return ''
}

// ---------------------------------------------------------- PXC cluster frames
const PXC_NODE_W = 116
// Same for a cluster member, which had even less room for it: name and status, with
// the role and version in the tooltip.
const PXC_NODE_H = 48
const FRAME_TITLE = 32
const FRAME_PAD = 14
const FRAME_GAP = 12
// A frame used to be exactly as wide as its members needed, which for a one-member
// frame is 144px — and a header with an icon, two lines of text and the ± buttons in
// it does not fit that. The name is the thing you are looking for, so the frame grows
// to fit its own title instead of clipping it into "clust…" / "k3s 1.3…".
//
// FRAME_MAX_W bounds that: a frame whose description is genuinely enormous should not
// drag a 900px box across the canvas, and past this width the description (never the
// name) is the part that gives.
const FRAME_MAX_W = 380
// The header's non-text pixels: px-2 either side, the type icon, the gap after it, and
// the add/remove member buttons on the frames that have them.
const FRAME_HEAD_CHROME = 8 + 15 + 8 + 8
const FRAME_HEAD_BUTTONS = 44

// approxTextW estimates a string's rendered width. Measuring for real would mean a
// canvas 2d context (or a DOM read) inside a pure layout function called on every
// drag frame; 0.58em per character is the average for the UI font at these two sizes
// and errs wide, which is the harmless direction — a little slack in the header.
const approxTextW = (s, px) => (s || '').length * px * 0.58

// frameHeaderW is the width a frame's title bar needs for both its lines to read in
// full: the name at 12px semibold, and the description + node count at 10px.
//
// `sub` is the description as it is ACTUALLY rendered, which is the whole point: a
// deployed frame swaps the design-time description ("Kubernetes (k3s via k3d) · PXC
// operator") for the version it is running ("k3s 1.36.4+k3s1"), and sizing for the
// longer of the two left a deployed cluster in a box half again as wide as its own
// title needed. Callers pass frameSubLabel; omitting it falls back to the design-time
// text, which is what a frame with no deployment shows anyway.
export function frameHeaderW(frame, memberCount, sub) {
  const n = Math.max(1, memberCount)
  const line = sub || `${frameVersionLabel(frame)} · ${n} node${n === 1 ? '' : 's'}`
  const text = Math.max(approxTextW(frame?.label, 12), approxTextW(line, 10))
  const chrome = FRAME_HEAD_CHROME + (frame?.type === 'psmdb' ? 0 : FRAME_HEAD_BUTTONS)
  return Math.min(FRAME_MAX_W, Math.ceil(text + chrome))
}

// frameSubLabel is the description line under a frame's name, and the single source of
// it: the header renders this, and the layout sizes the box to it. They were two
// expressions saying the same thing, which is how the box came to be sized for text the
// header was not showing.
export function frameSubLabel(frame, members, depByNode) {
  const n = members?.length || 0
  const built = depByNode ? frameDeployedLabel(frame, members, depByNode) : ''
  return `${built || frameVersionLabel(frame)} · ${n} node${n === 1 ? '' : 's'}`
}

// layoutFrame derives a frame's size and lays its member nodes out in a row.
// memberH is the member card's height — taller while Live draws its strips (components/LiveCard.jsx).
export function layoutFrame(frame, frameNodes, sub, memberH = PXC_NODE_H) {
  const n = Math.max(1, frameNodes.length)
  const contentW = FRAME_PAD * 2 + n * PXC_NODE_W + (n - 1) * FRAME_GAP
  const w = Math.max(contentW, frameHeaderW(frame, frameNodes.length, sub))
  const h = FRAME_TITLE + FRAME_PAD * 2 + memberH
  // Members stay centred when the title is what set the width, so a one-node frame
  // does not read as a wide box with something forgotten in the corner.
  const ox = frame.x + Math.round((w - contentW) / 2) + FRAME_PAD
  const positioned = frameNodes.map((nd, i) => ({
    ...nd,
    x: ox + i * (PXC_NODE_W + FRAME_GAP),
    y: frame.y + FRAME_TITLE + FRAME_PAD,
  }))
  return { frame: { ...frame, w, h }, nodes: positioned }
}

// FRAME_SEPARATION is the gap left between two frames that had to be pushed apart.
const FRAME_SEPARATION = 24

// separateFrames returns the horizontal shifts that pull overlapping cluster frames apart,
// as [{id, dx}] in the order they must be applied. Frames are walked left to right, so a
// chain resolves in one pass — a pushed frame can push the next one — and running it again
// on the result produces nothing, which is what makes it safe on every load.
//
// It exists because frames are now sized to fit their own title: a one-member frame that was
// 144px when its neighbour was placed is 360 now, and it would sit across it. Two overlapping
// title bars is worse than the clipping this was fixing.
//
// It repairs ANY overlap, not only a newly created one. That was the first attempt — leave
// alone what somebody arranged deliberately — and it does not work: the grown geometry is
// saved by the next autosave, so one load later the overlap *is* what the design says, and
// the rule declined to fix its own mess. Overlapping frames are not an arrangement anyone
// wants (each hides the other's members and its name), so the simpler rule is the honest one.
//
// Exported for the smoke test: this runs once, on load, on designs that already exist, which
// is the hardest place to notice it going wrong.
export function separateFrames(frames) {
  const box = (f) => ({ x: f.x, y: f.y, w: f.w || 0, h: f.h || 0 })
  const hits = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
  const order = [...frames].sort((a, b) => a.x - b.x || a.y - b.y)
  const now = new Map(order.map((f) => [f.id, box(f)]))
  const shifts = []
  for (let i = 0; i < order.length; i++) {
    for (let j = i + 1; j < order.length; j++) {
      const a = now.get(order[i].id)
      const b = now.get(order[j].id)
      if (!hits(a, b)) continue
      const dx = Math.round(a.x + a.w + FRAME_SEPARATION - b.x)
      if (dx <= 0) continue
      shifts.push({ id: order[j].id, dx })
      now.set(order[j].id, { ...b, x: b.x + dx })
    }
  }
  return shifts
}

// layoutPSMDBFrame lays out a sharded cluster as a grouped grid: a top row with
// the mongos router + the config-server RS members, then one column per shard
// (its replica-set members stacked below). Sizes adapt to the member count so it
// fits both the standard (13-node) and minimum (5-node) setups; the single-row
// layoutFrame is unusable here.
function layoutPSMDBFrame(frame, frameNodes, sub, memberH = PXC_NODE_H) {
  // Stable ordering independent of array order: derive columns/rows from role.
  const mongos = frameNodes.filter((n) => n.role === 'mongos')
  const config = frameNodes.filter((n) => n.role === 'config')
  const shardIdx = [...new Set(frameNodes.filter((n) => n.role === 'shard').map((n) => n.shard))].sort((a, b) => a - b)
  const shards = shardIdx.map((s) => frameNodes.filter((n) => n.role === 'shard' && n.shard === s))
  const colW = PXC_NODE_W + FRAME_GAP
  const rowH = memberH + FRAME_GAP
  // columns: max(top row = 1 mongos + config members, shard columns).
  const ncols = Math.max(1 + config.length, shards.length, 3)
  const contentW = FRAME_PAD * 2 + ncols * PXC_NODE_W + (ncols - 1) * FRAME_GAP
  const w = Math.max(contentW, frameHeaderW(frame, frameNodes.length, sub))
  // rows: 1 top row + the tallest shard replica set.
  const maxShardRows = shards.reduce((m, s) => Math.max(m, s.length), 0)
  const nrows = 1 + maxShardRows
  const h = FRAME_TITLE + FRAME_PAD * 2 + nrows * memberH + (nrows - 1) * FRAME_GAP
  const ox = frame.x + Math.round((w - contentW) / 2) + FRAME_PAD
  const oy = frame.y + FRAME_TITLE + FRAME_PAD
  const positioned = []
  // Top row: mongos at col 0, config RS at cols 1..n.
  mongos.forEach((nd) => positioned.push({ ...nd, x: ox, y: oy }))
  config.forEach((nd, i) => positioned.push({ ...nd, x: ox + (i + 1) * colW, y: oy }))
  // Shard columns: each shard a column, members stacked in the rows below.
  shards.forEach((members, s) => {
    members.forEach((nd, r) => positioned.push({ ...nd, x: ox + s * colW, y: oy + (r + 1) * rowH }))
  })
  // Preserve original order for any node not matched (defensive).
  const placedIds = new Set(positioned.map((n) => n.id))
  frameNodes.forEach((nd) => { if (!placedIds.has(nd.id)) positioned.push({ ...nd, x: ox, y: oy }) })
  return { frame: { ...frame, w, h }, nodes: positioned }
}

// relayoutFrame picks the right layout for a frame type.
function relayoutFrame(frame, frameNodes, sub, memberH = PXC_NODE_H) {
  return frame.type === 'psmdb' ? layoutPSMDBFrame(frame, frameNodes, sub, memberH) : layoutFrame(frame, frameNodes, sub, memberH)
}

// TABLE_FRAMES are the clusters that get a Live table under them: databases, not proxies or
// Kubernetes.
const TABLE_FRAMES = new Set(['pxc', 'mysql', 'mysqlcerepl', 'mariadbrepl', 'mariadbgalera', 'innodb', 'mysqlceinnodb',
  'patroni', 'repmgr', 'pgstream', 'spock', 'psmrs', 'psmdb', 'valkeycluster'])

// nextClusterName → pxc-cluster-NN, unique across all PXC frames (from 00).
function nextClusterName(frames) {
  let max = -1
  for (const f of frames) {
    const m = (f.label || '').match(/^pxc-cluster-(\d+)$/)
    if (m) max = Math.max(max, parseInt(m[1], 10))
  }
  return `pxc-cluster-${String(max + 1).padStart(2, '0')}`
}

// nextPXCName → lowest pxcNN not already used by any PXC node in the stack.
function nextPXCName(usedSet) {
  for (let i = 1; ; i++) {
    const name = `pxc${String(i).padStart(2, '0')}`
    if (!usedSet.has(name)) return name
  }
}

// nextNamedCluster → "<prefix>-NN" unique across the frames (from 00).
function nextNamedCluster(frames, prefix) {
  let max = -1
  const re = new RegExp(`^${prefix}-(\\d+)$`)
  for (const f of frames) {
    const m = (f.label || '').match(re)
    if (m) max = Math.max(max, parseInt(m[1], 10))
  }
  return `${prefix}-${String(max + 1).padStart(2, '0')}`
}

// nextMemberName → lowest "<prefix>NN" not already used by any node in the stack.
function nextMemberName(usedSet, prefix) {
  for (let i = 1; ; i++) {
    const name = `${prefix}${String(i).padStart(2, '0')}`
    if (!usedSet.has(name)) return name
  }
}

// Per-frame-type presentation: accent color and the description line.

const FRAME_COLORS = { pxc: '#a855f7', proxysql: '#f59e0b', mysql: '#2563eb', innodb: '#0891b2', mariadbrepl: '#c0765a', mariadbgalera: '#a85d43', mysqlcerepl: '#00758f', mysqlceinnodb: '#005d72', psmdb: '#10b981', psmrs: '#059669', patroni: '#336791', repmgr: '#0e7490', pgstream: '#1d4ed8', spock: '#dc2626', valkeycluster: '#7c3aed', k3d: '#326ce5', kubeadm: '#3f51b5' }

// A SeaweedFS node creates up to ten buckets, so several databases can share one object store
// without sharing a bucket. Every consumer picks which one it uses; "" means the node's first.
export const MAX_SEAWEED_BUCKETS = 10

// seaweedBucketsOf is a SeaweedFS node's bucket list. `bucket` is the older single-bucket field,
// kept as the fallback (and as the default bucket) for designs saved before the list existed.
// forEdit keeps blanks, so a freshly added row stays editable.
export function seaweedBucketsOf(n, forEdit) {
  const list = (n?.buckets && n.buckets.length ? n.buckets : [n?.bucket || '']).map((b) => b ?? '')
  return forEdit ? list : list.map((b) => b.trim()).filter(Boolean)
}

function validBucketName(b) {
  const s = (b || '').trim()
  return /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(s) && !/(\.\.|\.-|-\.)/.test(s)
}

// The Percona operators a K3D frame can install (PostgreSQL is discovered by the version catalogue but
// not deployable yet).
// K3D_NO_DATABASE is the operator choices that deploy no database of their own. OpenEverest
// installs operators and leaves creating databases to its UI, so like a frame with no operator
// there is nothing on it for a sim or a load tool to be pointed at.
export const K3D_NO_DATABASE = new Set(['everest'])
export const K3D_OPERATOR_LABEL = { pxc: 'PXC operator', ps: 'MySQL (PS) operator', psmdb: 'MongoDB operator', pg: 'PostgreSQL operator', cnpg: 'CloudNativePG', pgo: 'Crunchy PGO', everest: 'OpenEverest' }

// The operators that can be run under Delve — k3ddebug.go's k3dDebugProfiles, which is the
// authority (the server warns on a frame that asks for one it cannot give). The two community
// PostgreSQL operators are installed from a Helm chart, so there is no source tree to compile
// with the optimiser off or to read line numbers out of, and they are not on this list.
const K3D_DEBUGGABLE = new Set(['pxc', 'ps', 'psmdb', 'pg'])

// typeColor maps a node/frame type to its canvas color so a toolbar "add" button can
// be tinted to match the node/frame it creates. addBtnStyle turns that into inline
// styles (disabled buttons keep the tint but the shared disabled:opacity-50 fades it).
const typeColor = (t) => FRAME_COLORS[t] || NODE_TYPES[t]?.color || null
// PaletteEntry is the inside of a library button: the product on the first line and, under it,
// what it is for. The label stays the name the canvas and the menus use; the role line is what
// tells two similar-sounding entries apart (an S3 store for backups, block volumes for
// Kubernetes) without hovering for the tooltip.
//
// The role wraps rather than truncating — a cut-off role loses its last phrase, and on PMM 2 that
// is "end of life" — and it wraps only at its " · " separators, so a phrase such as "Group
// Replication" is never split across the two lines.
export function PaletteEntry({ label, role }) {
  const parts = role ? role.split(' · ') : []
  return (
    <>
      <Icon.Plus size={13} className="shrink-0" />
      <span className="flex min-w-0 flex-col leading-tight">
        <span className="truncate">{label}</span>
        {role && (
          <span className="text-[10px] font-normal leading-snug opacity-80">
            {parts.map((p, i) => <Fragment key={i}>{i > 0 && ' · '}<span className="whitespace-nowrap">{p}</span></Fragment>)}
          </span>
        )}
      </span>
    </>
  )
}

const addBtnStyle = (t) => {
  const c = typeColor(t)
  return c ? { backgroundColor: c, borderColor: c, color: '#fff' } : undefined
}
const frameColor = (f) => FRAME_COLORS[f?.type] || '#a855f7'

// Member-name prefixes for the MariaDB / MySQL Community cluster frames. Having one
// table means the add-cluster builder and the add-member button cannot disagree
// about what a member of a given frame type is called — or what type it is.
const UPSTREAM_FRAME_PREFIX = { mariadbrepl: 'mariadb', mariadbgalera: 'galera', mysqlcerepl: 'mysqlce', mysqlceinnodb: 'myidc' }

// osLabel is the OS line on a node's canvas card. It compacts "Oracle Linux 9" to "OL9" — the
// cards are small, and this is the same shortening pxcOSLabel does for the nodes that carry their
// own os/osVersion. The node's *form* still shows the full name (it renders osOptions directly).
const osLabel = (type, os) => {
  const label = (NODE_TYPES[type]?.osOptions.find((o) => o.id === os)?.label) || os || ''
  return label.replace(/^Oracle Linux\s*/, 'OL')
}

// pxcOSLabel formats a node/frame's OS compactly for the canvas — "OL9", "Ubuntu 24.04". The
// cards are small and the OS is the least interesting thing on them; the full name still appears
// in the node's form.
const PXC_OS_NAMES = { oraclelinux: 'OL', ubuntu: 'Ubuntu', debian: 'Debian', centos: 'CentOS' }
const pxcOSLabel = (f) => {
  const os = PXC_OS_NAMES[f?.os] || f?.os || ''
  const ver = f?.osVersion || ''
  // "OL" + "9" reads as one token (OL9); the others keep the space (Ubuntu 24.04).
  return os === 'OL' ? `${os}${ver}` : [os, ver].filter(Boolean).join(' ')
}

// ENGINE_SHORT is what a deployed node calls its engine on the canvas, in front of the version it
// actually deployed with: "PS 8.4.10-10", "PMM 3.3.1". Long marketing names ("Percona Monitoring &
// Management") do not fit and say less than the version does.
const ENGINE_SHORT = {
  pxc: 'PXC', ps: 'PS', mysql: 'PS', innodb: 'PS',
  psm: 'PSMDB', psmdb: 'PSMDB', psmrs: 'PSMDB',
  pg: 'PG', patroni: 'PG', repmgr: 'PG', pgstream: 'PG', spock: 'PG',
  proxysql: 'ProxySQL', haproxy: 'HAProxy', pgbouncer: 'PgBouncer',
  valkey: 'Valkey', valkeycluster: 'Valkey',
  pmm: 'PMM', pmm2: 'PMM', openbao: 'OpenBao', keycloak: 'Keycloak',
  seaweedfs: 'SeaweedFS', ceph: 'Ceph', sambaad: 'Samba', vnc: 'Ubuntu', k3d: 'k3s', kubeadm: 'Kubernetes',
  orchestrator: 'Orchestrator', repository: 'Repository',
}

// frameDeployedLabel is the same for a cluster frame: the version its members actually deployed
// with (they share one engine, so the first member that has been probed speaks for the frame).
const frameDeployedLabel = (f, members, depByNode) => {
  for (const m of members) {
    const l = deployedLabel(m.type, depByNode[m.id])
    if (l) return l
  }
  return ''
}

// deployedLabel is "<engine> <version>" once a node is running and its version has been probed
// (dep.config.serverVersion, see app/nodeversion.go), else "" — callers fall back to the
// design-time description.
const deployedLabel = (type, dep) => {
  const v = dep?.config?.serverVersion
  if (!v) return ''
  // A community build deployed under a Percona type names itself (app/distribution.go).
  const dist = dep?.config?.distribution || ''
  const eng = dist === DIST_MDB ? 'MDB' : dist === DIST_PGDG ? 'PG (PGDG)' : ENGINE_SHORT[type] || ''
  return `${eng} ${v}`.trim()
}

// NodeStatus is the status half of a node card, and it is a DOT for the state every
// node is in most of the time.
//
// "running" as a word cost about sixty of the card's 212 pixels and pushed the name
// into an ellipsis — "mcluster…", "stocksim-…" — which is the wrong trade: the name
// is the thing you are looking for, and "running" on a green pill is the least
// surprising sentence in the app. So running is a dot, and the states that are
// actually worth reading keep their word: an error, a stop, a node still pending.
// Provisioning keeps its ring, which carries a number a word cannot.
//
// The state is in the card's tooltip either way, so nothing is only a colour.
export function NodeStatus({ dep }) {
  if (!dep) return null
  if (dep.state === 'provisioning') {
    return <ProgressRing percent={dep.progress?.percent || 0} size={20} />
  }
  // Running, but DBCanvas has not finished with it — a spinner, not the ready dot.
  if (nodeConfiguring(dep)) {
    return <Spinner size={16} />
  }
  if (dep.state === 'running') {
    return <span className="block h-2.5 w-2.5 rounded-full" style={{ background: 'var(--success)' }} />
  }
  const st = deployStatus(dep.state)
  return <SharedPill tone={st.tone} label={st.label} />
}

// nodeCardTip is what a node card no longer prints: the type, what it is, and what
// it was built from. It is the tooltip on every card, and it exists because the card
// itself is now one row — an icon, a name and a status.
//
// Exported so the render smoke test can assert a card still ANSWERS for itself: the
// risk in trimming a card down is that the detail is not moved but lost.
//
// Short on purpose: a line each for the name, what it is and runs on, and its state, plus
// what only the tooltip can say (still configuring, a port exported). The status shows on
// the card, so a running node's state is its build; the right-click line is a pointer.
export const CARD_TIP_DELAY = 600
export const CARD_TIP_AVOID = '[data-tip-avoid]'

// BarHint is a toolbar button's tooltip, on the cards' rules: it waits CARD_TIP_DELAY (the
// pointer crosses the toolbar on its way to the canvas), and opens below the whole toolbar
// rather than against its button, so it never covers a wrapped second row (see barRect).
export function BarHint(props) {
  return <Hint delay={CARD_TIP_DELAY} placement="bottom" anchor={CARD_TIP_AVOID} {...props} />
}
const cardState = (dep, built) => (built ? `Running ${built}` : dep ? `Deployment: ${dep.state}` : '')
export function nodeCardTip(n, def, dep, arch) {
  const state = cardState(dep, deployedLabel(n.type, dep))
  return (
    <span className="block space-y-0.5">
      <span className="block font-semibold">{n.label}</span>
      <span className="block text-muted">{def.label} · {nodeOSLabel(n)}{arch ? ` · ${arch}` : ''}</span>
      {state && <span className="block">{state}</span>}
      {/* The spinner's own sentence: what is still being done, so the state is never
          only a moving graphic. */}
      {nodeConfiguring(dep) && <span className="block text-warning">Still configuring — {configPhaseOf(dep)}</span>}
      {n.exportEnabled && <span className="block text-primary">Port exported to the host</span>}
      <span className="block text-[11px] text-muted">Right-click for actions</span>
    </span>
  )
}

// memberCardTip is the same for a cluster member, whose card is smaller still. The
// role is the part worth reading — arbitrator, mongos, config server, shard member,
// primary or secondary — and it is what the card used to squeeze into 10px text.
export function memberCardTip(f, n, dep, sub, built, arch) {
  const state = cardState(dep, built)
  return (
    <span className="block space-y-0.5">
      <span className="block font-semibold">{n.label}</span>
      <span className="block text-muted">{sub ? `${sub} in ${f.label}` : `In ${f.label}`}</span>
      {!built && <span className="block text-muted">{pxcOSLabel(f)}{arch ? ` · ${arch}` : ''}</span>}
      {state && <span className="block">{state}</span>}
      {nodeConfiguring(dep) && <span className="block text-warning">Still configuring — {configPhaseOf(dep)}</span>}
      {n.exportEnabled && <span className="block text-primary">Port exported to the host</span>}
      <span className="block text-[11px] text-muted">Right-click for actions</span>
    </span>
  )
}

// pxcVersionLabel formats a PXC frame's version for display (minor if pinned,
// else the major series, e.g. "Percona XtraDB Cluster 8.0").
const pxcVersionLabel = (f) => `Percona XtraDB Cluster ${f?.pxcVersion || f?.pxcMajor || ''}`.trim()

// Frames whose members are a primary plus read-only secondaries. Grouped because
// three places need the same answer: the member's description, the greyed accent on
// a secondary, and which added members default to 'secondary'.
export const REPL_FRAME_TYPES = new Set(['mysql', 'mariadbrepl', 'mysqlcerepl'])

// k8sReplLinkable — may a replication link be drawn between these two Kubernetes frames?
//
// Both must run the PXC operator: of the six operators a K3D frame can install, it is the only
// one whose custom resource can replicate from another cluster (`pxc.replicationChannels`). And
// they must be two different frames — a cluster already replicates within itself, that is what
// Galera is. Exported so the rule can be checked without driving the canvas; tryConnect is its
// only caller.
export function k8sReplLinkable(f1, f2) {
  if (!f1 || !f2 || f1.id === f2.id) return false
  if (f1.type !== 'k3d' || f2.type !== 'k3d') return false
  // Two Percona PostgreSQL operator clusters: a standby link (app/k3dpgstandby.go).
  if (f1.k3dOperator === 'pg' && f2.k3dOperator === 'pg') return true
  return f1.k3dOperator === 'pxc' && f2.k3dOperator === 'pxc'
}

// k8sPGStandbyPair — is this a link between two Percona PostgreSQL operator clusters, which makes
// the replica end a standby cluster rather than a replication channel?
export function k8sPGStandbyPair(f1, f2) {
  return f1?.type === 'k3d' && f2?.type === 'k3d' && f1.k3dOperator === 'pg' && f2.k3dOperator === 'pg'
}

// patroniStandbyLinkable — may a standby link be drawn between these two Patroni frames? Any
// two different ones; the validator checks the rest (same major and build, no pgBackRest on
// the standby, no pg_tde, no loop). See app/patronistandby.go.
export function patroniStandbyLinkable(f1, f2) {
  if (!f1 || !f2 || f1.id === f2.id) return false
  return f1.type === 'patroni' && f2.type === 'patroni'
}

// patroniStandbySourceOf is the Patroni frame a Patroni frame is a standby of, or null.
export function patroniStandbySourceOf(frameId, edges, frames) {
  const byId = (id) => frames.find((f) => f.id === id && f.type === 'patroni')
  for (const ed of edges || []) {
    if (ed?.type !== 'async' || ed.to.node !== frameId) continue
    const src = byId(ed.from.node)
    if (src && byId(frameId)) return src
  }
  return null
}

// k8sReplRoleOf is what a Kubernetes frame is on the canvas's replication edges:
// 'source', 'replica', or '' for neither. Mirrors k3dReplRole in app/k3drepl.go — the
// edge is stored source → replica, and being the source is what forces the frame's
// database Service to a LoadBalancer (see K3D_SOURCE_EXPOSE).
export function k8sReplRoleOf(frameId, edges, frames) {
  const isK3D = (id) => frames.some((f) => f.id === id && f.type === 'k3d')
  for (const ed of edges || []) {
    if (!isReplEdge(ed) || !isK3D(ed.from.node) || !isK3D(ed.to.node)) continue
    if (ed.from.node === frameId) return 'source'
    if (ed.to.node === frameId) return 'replica'
  }
  return ''
}

// k8sReplSourceOf is the frame a Kubernetes frame replicates FROM, or null — the frame whose
// certificates a replica over SSL verifies. Separate from k8sReplRoleOf because a frame in a
// chain (A → B → C) is reported there as a source and is a replica all the same.
export function k8sReplSourceOf(frameId, edges, frames) {
  const byId = (id) => frames.find((f) => f.id === id && f.type === 'k3d')
  for (const ed of edges || []) {
    if (!isReplEdge(ed) || ed.to.node !== frameId) continue
    const src = byId(ed.from.node)
    if (src && byId(frameId)) return src
  }
  return null
}

// k8sReplSslReplicasOf lists the frames that replicate from this one over SSL — which is what
// decides this frame's certificates, though the choice is made on theirs.
export function k8sReplSslReplicasOf(frameId, edges, frames) {
  return (edges || []).filter((ed) => isReplEdge(ed) && ed.from.node === frameId)
    .map((ed) => frames.find((f) => f.id === ed.to.node && f.type === 'k3d' && f.k3dReplSsl))
    .filter(Boolean)
}

// K3D_SOURCE_EXPOSE is the Service type a replication source's database pods must have.
//
// A replica in another Kubernetes cluster dials the source's per-pod addresses, and a
// ClusterIP is a name that resolves inside one cluster and nowhere else. The deploy has
// always overridden the frame's own setting for this (provisionK3DFrame), which left the
// canvas showing a ClusterIP that was never what ran — so the canvas is corrected
// instead, at the moment the link is drawn, and the field is then held.
export const K3D_SOURCE_EXPOSE = 'loadbalancer'

// frameMemberSub is the one-line description under a cluster member's name on the
// canvas.
//
// Extracted and exported so the render smoke test can assert every frame type
// answers for itself. It used to default to 'Galera data node', which silently
// mislabelled the members of every frame type added afterwards — MariaDB and MySQL
// replication members were being described as Galera data nodes.
export function frameMemberSub(f, n, kids = []) {
  if (n?.role === 'arbitrator') return 'Arbitrator · garbd'
  switch (f?.type) {
    case 'proxysql': return 'ProxySQL'
    case 'pxc': return 'Galera data node'
    case 'mariadbgalera': return 'Galera data node'
    case 'mysql':
    case 'mariadbrepl':
    case 'mysqlcerepl': return n?.role === 'primary' ? 'Primary' : 'Secondary · read-only'
    case 'innodb':
    case 'mysqlceinnodb': return f.replMode === 'groupreplication' ? 'GR member' : 'Cluster member'
    case 'psmdb': return n?.role === 'mongos' ? 'mongos router' : n?.role === 'config' ? 'config server' : `shard ${n?.shard} member`
    case 'psmrs': return 'replica-set member'
    case 'patroni': return 'Patroni node'
    case 'repmgr': return 'PostgreSQL + repmgr'
    case 'pgstream': return 'PostgreSQL · streaming'
    case 'spock': return 'PostgreSQL + Spock'
    case 'valkeycluster': return 'Valkey shard'
    case 'k3d': return kids.indexOf(n) === 0 ? 'k3s server' : 'k3s agent'
    case 'kubeadm': return kubeadmControlPlane(kids) === n ? 'control plane' : 'worker'
    default: return 'Cluster member'
  }
}

// KUBEADM_STAGES mirrors kubeadmStages in app/kubeadm.go: how far a deploy takes the cluster.
const KUBEADM_STAGES = [
  { value: '', label: 'Ready', note: 'kubeadm init, every worker joined, the pod network installed' },
  { value: 'initialized', label: 'Initialized', note: 'init and the joins, no pod network — the nodes stay NotReady' },
  { value: 'prepared', label: 'Prepared', note: 'packages and configuration only — init and the joins are yours' },
]
// kubeadmControlPlane is a Kubeadm frame's control plane: its first member by label, as
// kubeadmMembers in app/kubeadm.go picks it (a byte-wise order, not a locale one).
function kubeadmControlPlane(members) {
  return [...members].sort((a, b) => ((a.label || '') < (b.label || '') ? -1 : (a.label || '') > (b.label || '') ? 1 : 0))[0]
}

// frameVersionLabel: the description line for a cluster-frame type.
export const frameVersionLabel = (f) => {
  if (f?.type === 'proxysql') return `ProxySQL ${f?.proxysqlVersion || f?.proxysqlMajor || ''}`.trim()
  if (f?.type === 'mysql') return `Percona Server ${f?.psVersion || f?.psMajor || ''} replication`.trim()
  if (f?.type === 'innodb') return `${f?.replMode === 'groupreplication' ? 'Group Replication' : 'InnoDB Cluster'}${f?.pdpsRepo ? ` · ${f.pdpsRepo}` : ''}`
  if (f?.type === 'mariadbrepl') return `MariaDB ${f?.mariadbVersion || f?.mariadbMajor || ''} replication`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'mariadbgalera') return `MariaDB ${f?.mariadbVersion || f?.mariadbMajor || ''} Galera`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'mysqlcerepl') return `MySQL ${f?.mysqlceVersion || f?.mysqlceMajor || ''} replication`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'mysqlceinnodb') return `MySQL ${f?.mysqlceVersion || f?.mysqlceMajor || ''} · ${f?.replMode === 'groupreplication' ? 'Group Replication' : 'InnoDB Cluster'}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'psmdb' && isMDB(f)) return `MDB ${f?.psmdbVersion || f?.psmdbMajor || ''} sharded · ${f?.psmdbSetup === 'minimum' ? 'minimum' : 'standard'}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'psmrs' && isMDB(f)) return `MDB ${f?.psmdbVersion || f?.psmdbMajor || ''} replica set`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'patroni' && isPGDG(f)) return `PGDG PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · Patroni${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'pgstream' && isPGDG(f)) return `PGDG PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · streaming${f?.pgSyncStandbys > 0 ? ` · sync ${f.pgSyncStandbys}` : ' · async'}${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'psmdb') return `PS MongoDB ${f?.psmdbVersion || f?.psmdbMajor || ''} sharded · ${f?.psmdbSetup === 'minimum' ? 'minimum' : 'standard'}${f?.vectorSearch ? ' · vector search' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'psmrs') return `PS MongoDB ${f?.psmdbVersion || f?.psmdbMajor || ''} replica set${f?.vectorSearch ? ' · vector search' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'patroni') return `Percona PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · Patroni${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'repmgr') return `PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · repmgr (PGDG)${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'pgstream') return `Percona PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · streaming${f?.pgSyncStandbys > 0 ? ` · sync ${f.pgSyncStandbys}` : ' · async'}${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'spock') return `PostgreSQL ${f?.pgVersion || f?.pgMajor || ''} · Spock multi-master${f?.pgVector ? ' · pgvector' : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'valkeycluster') return `${f?.valkeyMode === 'sentinel' ? 'Valkey Sentinel' : 'Valkey Cluster'} ${f?.valkeyVersion || f?.valkeyMajor || ''}`.trim()
  if (f?.type === 'kubeadm') return `Kubernetes ${f?.kubeadmVersion || ''} · kubeadm · ${(KUBEADM_STAGES.find((x) => x.value === (f?.kubeadmStage || '')) || KUBEADM_STAGES[0]).label.toLowerCase()}${!f?.kubeadmStage ? ` · ${f?.kubeadmCni || 'calico'}` : ''}`.replace(/\s+/g, ' ').trim()
  if (f?.type === 'k3d') return `Kubernetes (k3s via k3d)${K3D_OPERATOR_LABEL[f?.k3dOperator] ? ` · ${K3D_OPERATOR_LABEL[f.k3dOperator]}` : ''}${['pg', 'cnpg', 'pgo'].includes(f?.k3dOperator) && f?.k3dPgVector ? ' · pgvector' : ''}`
  return pxcVersionLabel(f)
}

// HAPROXY_BACKENDS are the cluster frames an HAProxy node fronts (haproxyClusterFrames in
// app/intranet.go), with what its two ports route to for each (app/haproxy.go).
const HAPROXY_BACKENDS = {
  patroni: { label: 'Patroni', routes: 'writes → leader (:5000), reads → replicas (:5001)' },
  repmgr: { label: 'repmgr', routes: 'writes → primary (:5000), reads → standbys (:5001)' },
  pgstream: { label: 'streaming replication', routes: 'writes → primary (:5000), reads → standbys (:5001)' },
  spock: { label: 'Spock', routes: 'writes → single writer (:5000), reads → round-robin (:5001)' },
  pxc: { label: 'PXC', routes: 'writes → single writer (:5000), reads → round-robin (:5001)' },
  mysql: { label: 'Percona Server replication', routes: 'writes → primary (:5000), reads → replicas (:5001)' },
  mysqlcerepl: { label: 'MySQL replication', routes: 'writes → primary (:5000), reads → replicas (:5001)' },
}

// ProxySQL implementation-mode options depend on the linked backend type: PXC
// (proxysql-admin singlewrite/loadbal) vs MySQL replication (primary/rwsplit). The
// "wrong" set is never shown — they switch with the associated cluster.
const PROXY_MODE_OPTS = {
  pxc: [{ id: 'singlewrite', label: 'single writer (default)' }, { id: 'loadbal', label: 'load balancer' }],
  mysql: [{ id: 'rwsplit', label: 'read/write split' }, { id: 'primary', label: 'primary only (all to primary)' }],
}
// A MySQL Community replication frame is routed like a Percona Server one (app/intranet.go
// replBackendFrame).
const proxyModeOpts = (backendType) => PROXY_MODE_OPTS[backendType === 'mysql' || backendType === 'mysqlcerepl' || PROXY_PG_KINDS.has(backendType) ? 'mysql' : 'pxc']
// PROXY_BACKEND_FRAMES are the cluster frames a ProxySQL fronts (backendFrameForProxySQL).
const PROXY_BACKEND_FRAMES = new Set(['pxc', 'mysql', 'mysqlcerepl'])
// PROXY_PG_KINDS are the PostgreSQL endpoints a standalone ProxySQL node may front, linked
// directly (proxysqlPGBackend in app/proxysqlpg.go); they route like MySQL replication.
const PROXY_PG_KINDS = new Set(['pg', 'patroni', 'repmgr', 'pgstream', 'spock'])
const PROXY_PG_LABELS = { pg: 'PostgreSQL node', patroni: 'Patroni cluster', repmgr: 'repmgr cluster', pgstream: 'PostgreSQL replication cluster', spock: 'Spock cluster' }
const proxyBackendLabel = (f) => (PROXY_PG_LABELS[f.type] ? PROXY_PG_LABELS[f.type].replace(/ (node|cluster)$/, '') : f.type === 'pxc' ? 'PXC' : f.type === 'mysqlcerepl' ? 'MySQL Community' : 'Percona Server')

// nodeOSLabel renders a free node's OS line; ProxySQL carries its own os/version
// (like a PXC frame), other nodes map via their osOptions.
const nodeOSLabel = (n) => (n.type === 'proxysql' || n.type === 'ps' || n.type === 'pg' || n.type === 'psm' || n.type === 'haproxy' || n.type === 'pgbouncer' || n.type === 'orchestrator' || n.type === 'vnc' || n.type === 'linuxclient' || n.type === 'valkey' || n.type === 'aio' ? pxcOSLabel(n) : osLabel(n.type, n.os))

// Auto-numbered per-type labels: a non-singleton node is named "<slug>-NN" with
// NN zero-padded from 01 and increasing per node type (pmm-01, pmm-02, …, and in
// future psmysql-01, psmysql-02, …). These labels become the node hostnames in
// the Intranet DNS / FQDNs. The Intranet singleton keeps its plain label.
function nextLabel(type, nodes, prefix) {
  const def = NODE_TYPES[type]
  if (def.singleton) return def.label
  const base = prefix || def.slug || type
  // linuxclient1, linuxclient2, … — no dash, no zero-padding (unlike every other type).
  if (def.plainSequentialLabel) {
    const re = new RegExp(`^${base}(\\d+)$`)
    let max = 0
    for (const n of nodes) {
      if (n.type !== type) continue
      const m = (n.label || '').match(re)
      if (m) max = Math.max(max, parseInt(m[1], 10))
    }
    return `${base}${max + 1}`
  }
  const re = new RegExp(`^${base}-(\\d+)$`)
  let max = 0
  for (const n of nodes) {
    if (n.type !== type) continue
    const m = (n.label || '').match(re)
    if (m) max = Math.max(max, parseInt(m[1], 10))
  }
  return `${base}-${String(max + 1).padStart(2, '0')}`
}

// ------------------------------------------------------- template insertion

// uniqueLabel returns label if it is free, else the lowest "label-N" (from 2) that
// is. The "-N" shape is not invented here: psmdbMembers already names a second
// sharded frame's members mongos-2 / cfg1-2 / s0r1-2, so a template inserted twice
// reads the same way as a cluster added twice.
function uniqueLabel(label, used) {
  if (!used.has(label)) return label
  for (let i = 2; ; i++) {
    const candidate = `${label}-${i}`
    if (!used.has(candidate)) return candidate
  }
}

// remapIds deep-copies an object, replacing any string that is a key of idMap with
// its mapped value. Design objects reference other nodes and frames through a dozen
// differently-named fields — frameId, pmmNodeId, keycloakNodeId,
// seaweedfsNodeId, ldapDirNodeId, openbaoNodeId, orchestratorNodeId, ssAIONode, both
// edge endpoints, and more inside aioInstances[] — and the set grows with every new
// node type. Matching on the *value* covers all of them, including the ones that do
// not exist yet, which a field list could not.
function remapIds(value, idMap) {
  if (typeof value === 'string') return idMap[value] ?? value
  if (Array.isArray(value)) return value.map((v) => remapIds(v, idMap))
  if (value && typeof value === 'object') {
    const out = {}
    for (const [k, v] of Object.entries(value)) out[k] = remapIds(v, idMap)
    return out
  }
  return value
}

// boundsOf is the bounding box of a set of nodes and frames, or null when empty.
function boundsOf(nodes, frames) {
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
  const add = (x, y, w, h) => {
    minX = Math.min(minX, x); minY = Math.min(minY, y)
    maxX = Math.max(maxX, x + w); maxY = Math.max(maxY, y + h)
  }
  for (const n of nodes) add(n.x, n.y, n.frameId ? PXC_NODE_W : NODE_W, n.frameId ? PXC_NODE_H : NODE_H)
  for (const f of frames) add(f.x, f.y, f.w || 0, f.h || 0)
  return minX === Infinity ? null : { minX, minY, maxX, maxY }
}

const TEMPLATE_INSERT_GAP = 60

// insertTemplateDesign merges a template's design into the canvas already open.
// It is the half of "load a template" that a fresh stack does not need: a new stack
// takes the design verbatim (node ids only have to be unique within one stack), but
// merging into existing content has to resolve four collisions.
//
//   ids       — every node and frame gets a new id, and every reference to it is
//               rewritten (see remapIds).
//   singletons— a type the canvas may only hold one of (Intranet, Keycloak, VNC…)
//               is not duplicated; the template's copy is dropped and anything that
//               pointed at it is redirected to the node already there.
//   labels    — labels become DNS hostnames and must be unique stack-wide, so a
//               colliding one is suffixed rather than silently breaking the deploy.
//   position  — the whole block is offset clear of what is already on the canvas,
//               so an insert never lands on top of existing nodes.
//
// Returns the merged design plus what it had to change, so the caller can say so.
export function insertTemplateDesign(tpl, current, uid) {
  const curNodes = current.nodes || []
  const curFrames = current.frames || []
  const curEdges = current.edges || []
  const tplNodes = tpl.nodes || []
  const tplFrames = tpl.frames || []
  const tplEdges = tpl.edges || []

  // 1. ids, and the singletons that resolve to a node already on the canvas.
  const idMap = {}
  const skipped = []
  const keptNodes = []
  for (const n of tplNodes) {
    const def = NODE_TYPES[n.type]
    const incumbent = def?.singleton ? curNodes.find((x) => x.type === n.type) : null
    if (incumbent) {
      idMap[n.id] = incumbent.id
      skipped.push(def.label || n.type)
      continue
    }
    idMap[n.id] = uid(def?.slug || n.type)
    keptNodes.push(n)
  }
  for (const f of tplFrames) idMap[f.id] = uid('frame')

  // 2. offset the block below whatever is already there.
  const curBox = boundsOf(curNodes, curFrames)
  const tplBox = boundsOf(keptNodes, tplFrames)
  let dx = 0, dy = 0
  if (curBox && tplBox) {
    dx = curBox.minX - tplBox.minX
    dy = curBox.maxY + TEMPLATE_INSERT_GAP - tplBox.minY
  }

  // 3. rewrite ids, then labels.
  const usedNodeLabels = new Set(curNodes.map((n) => n.label))
  const renamed = []
  const newNodes = keptNodes.map((n) => {
    const out = remapIds(n, idMap)
    out.x = n.x + dx
    out.y = n.y + dy
    const label = uniqueLabel(n.label, usedNodeLabels)
    if (label !== n.label) renamed.push({ from: n.label, to: label })
    usedNodeLabels.add(label)
    out.label = label
    return out
  })
  const usedFrameLabels = new Set(curFrames.map((f) => f.label))
  const newFrames = tplFrames.map((f) => {
    const out = remapIds(f, idMap)
    out.x = f.x + dx
    out.y = f.y + dy
    const label = uniqueLabel(f.label, usedFrameLabels)
    if (label !== f.label) renamed.push({ from: f.label, to: label })
    usedFrameLabels.add(label)
    out.label = label
    return out
  })

  // 4. edges. An edge whose two ends collapsed onto the same node (both were
  // singletons the canvas already had) is meaningless, and one that duplicates a
  // link already drawn would render twice over the same path.
  const edgeKey = (e) => `${e.from.node}:${e.from.port}->${e.to.node}:${e.to.port}`
  const seen = new Set(curEdges.map(edgeKey))
  const newEdges = []
  for (const e of tplEdges) {
    const out = remapIds(e, idMap)
    out.id = uid('edge')
    if (out.from.node === out.to.node) continue
    const key = edgeKey(out)
    if (seen.has(key)) continue
    seen.add(key)
    newEdges.push(out)
  }

  return {
    nodes: [...curNodes, ...newNodes],
    frames: [...curFrames, ...newFrames],
    edges: [...curEdges, ...newEdges],
    added: newNodes.length,
    skipped,
    renamed,
  }
}

// Small SVG progress ring (upper-right of a provisioning node).
function ProgressRing({ percent = 0, size = 24 }) {
  const r = (size - 5) / 2
  const c = 2 * Math.PI * r
  const off = c * (1 - Math.max(0, Math.min(100, percent)) / 100)
  const k = size / 2
  return (
    <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} title={`${percent}%`}>
      <circle cx={k} cy={k} r={r} fill="var(--surface)" stroke="var(--surface2)" strokeWidth="2.5" />
      <circle cx={k} cy={k} r={r} fill="none" stroke="var(--warning)" strokeWidth="2.5" strokeLinecap="round"
        strokeDasharray={c} strokeDashoffset={off} transform={`rotate(-90 ${k} ${k})`} />
    </svg>
  )
}

// Spinner is the card status for a node that is running but not yet finished being
// configured: DBCanvas is still working on it (progress.configuring — see setConfiguring in
// app/replication.go), so the green dot, which means ready, would be a lie.
//
// A ring with a gap in it, rotating: the two states it sits between are a partial ring with a
// number in it (provisioning) and a filled dot (running), so it reads as the same family
// mid-way through. It carries no number on purpose — nothing here can honestly say how far
// along an operator is with building a cluster, and a percentage that only ever crawled would
// be worse than motion.
export function Spinner({ size = 16 }) {
  const r = (size - 3) / 2
  const c = 2 * Math.PI * r
  const k = size / 2
  return (
    <svg className="shrink-0 animate-spin" width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
      <circle cx={k} cy={k} r={r} fill="none" stroke="var(--surface2)" strokeWidth="2" />
      {/* A quarter of the circumference drawn, the rest gap — the arc that makes it read as
          turning rather than pulsing. */}
      <circle cx={k} cy={k} r={r} fill="none" stroke="var(--warning)" strokeWidth="2" strokeLinecap="round"
        strokeDasharray={`${c / 4} ${c}`} />
    </svg>
  )
}

// nodeConfiguring is the one place that decides whether a card spins: running, and DBCanvas
// still working on it. Both halves matter — a provisioning node has a progress ring with a
// real number in it, which says more, and a stopped or failed node keeps its word.
export const nodeConfiguring = (dep) => dep?.state === 'running' && !!dep?.progress?.configuring
// The phase to name in the tooltip, with a fallback for a marker set without one.
export const configPhaseOf = (dep) => (nodeConfiguring(dep) ? (dep.progress.configPhase || 'still being configured') : '')

const STATUS_TONE = { draft: 'muted', deployed: 'success', expired: 'danger' }

// moreMenuPos places a portalled toolbar menu under its button, right edges aligned.
export function moreMenuPos(button, vw = typeof innerWidth === 'number' ? innerWidth : 1024) {
  const r = button?.getBoundingClientRect?.()
  if (!r) return { top: 0, right: 8 }
  return { top: Math.round(r.bottom + 4), right: Math.max(8, Math.round(vw - r.right)) }
}

// stackStatusChip is what the toolbar's status chip says. The server marks a stack "deployed"
// as soon as a deploy starts, so while one runs the stored status is ahead of the nodes; the
// chip says "deploying" with how many nodes are ready (running and no longer being configured)
// until every one is, and the stored status after that.
export function stackStatusChip(status, deploying, deployments, nodeCount = 0) {
  if (!deploying) return { label: status, tone: STATUS_TONE[status] || 'muted' }
  // The deployments are the nodes being built; before the first one is recorded, the canvas count.
  const total = deployments.length || nodeCount
  const ready = deployments.filter((d) => d.state === 'running' && !nodeConfiguring(d)).length
  return { label: total ? `deploying · ${Math.min(ready, total)}/${total} ready` : 'deploying', tone: 'warning' }
}

export default function StackDesigner() {
  const [stacks, setStacks] = useState([])
  const [templates, setTemplates] = useState([])
  // A stack has an address of its own (#stacks/6, lib/route.js), so a link or a reload opens it.
  const [openId, setOpenIdRaw] = useState(() => (hashPage() === 'stack-designer' ? parseStackSection(hashSection()).stackId : null))
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  // A stack being deleted, or found gone (lib/stackGone.js), cannot be opened: not from a
  // row, a desktop icon's handoff, a Pager Panic page or a session being followed.
  const setOpenId = useCallback((id) => {
    if (id != null && stackUnavailable(id)) { setNotice('That stack has been deleted.'); return }
    setNotice('')
    setOpenIdRaw(id)
  }, [])
  const gone = useStacksGone()

  const load = useCallback(async () => {
    setError('')
    try {
      setStacks(await stackApi.listDetail())
    } catch (err) {
      setError(err.message)
    } finally {
      setLoading(false)
    }
  }, [])

  // Templates load alongside the stacks and are handed down to both views: the
  // list needs them for the New stack picker, the editor for Insert template.
  const loadTemplates = useCallback(async () => {
    try {
      setTemplates(await templateApi.list())
    } catch { /* the picker just shows Blank canvas */ }
  }, [])

  useEffect(() => {
    load()
    loadTemplates()
  }, [load, loadTemplates])
  useRefresh(() => Promise.all([load(), loadTemplates()]))
  // The list follows what changes elsewhere (another window, the CLI, a stack's expiry)
  // while it is the view on screen. A failed poll keeps the rows it has.
  const pollList = useCallback(() => stackApi.listDetail().then(setStacks, () => {}), [])
  usePolling(pollList, 5000, { enabled: openId == null })

  // Follow mode (session/SessionProvider.jsx): the driver says which stack is open,
  // and everyone following opens the same one — or goes back to the list with them.
  const session = useSession()
  useEffect(() => { session.publishFollow({ stackId: openId }) }, [openId]) // eslint-disable-line react-hooks/exhaustive-deps
  const followStack = session.following && session.follow?.page === 'stack-designer' ? session.follow.stackId : undefined
  // A node to select and centre once its stack is open: from the address (#stacks/<id>/<node>),
  // which ⌘K and notifications set too (lib/stackNav.js).
  const [focusNode, setFocusNode] = useState(() => {
    const a = hashPage() === 'stack-designer' ? parseStackSection(hashSection()) : {}
    return a.nodeId ? { stackId: a.stackId, nodeId: a.nodeId } : null
  }) // { stackId, nodeId }
  // The address is what the page shows: #stacks is the list, always — the rail's Stacks
  // button, a typed address, Back — and #stacks/<id> opens that stack (#stacks/<id>/<node>
  // selects and centres a node on it).
  const openIdRef = useRef(openId)
  openIdRef.current = openId
  useEffect(() => {
    const on = () => {
      if (hashPage() !== 'stack-designer') return
      const a = parseStackSection(hashSection())
      if (a.stackId == null) {
        if (openIdRef.current != null) { setFocusNode(null); setOpenId(null) }
        return
      }
      if (a.nodeId) setFocusNode({ stackId: a.stackId, nodeId: a.nodeId })
      if (a.stackId !== openIdRef.current) setOpenId(a.stackId)
    }
    addEventListener('hashchange', on)
    return () => removeEventListener('hashchange', on)
  }, [setOpenId])
  // …and the address follows the open stack: a history entry per stack opened or closed, so
  // Back goes where you were. Only while this page is the one on screen.
  useEffect(() => {
    if (hashPage() !== 'stack-designer') return
    const cur = parseStackSection(hashSection()).stackId
    if (cur === openId) return
    location.hash = pageAddress('stack-designer', stackSection(openId))
  }, [openId])
  // A template picked in ⌘K search: the stack list, with New stack open on it.
  const [newFromTemplate, setNewFromTemplate] = useState(null) // { id, at }
  useHandoff('dbcanvas.newFromTemplate', (raw) => { setOpenId(null); setNewFromTemplate({ id: raw, at: Date.now() }) })
  useEffect(() => {
    if (followStack !== undefined && followStack !== openId) setOpenId(followStack ?? null)
  }, [followStack]) // eslint-disable-line react-hooks/exhaustive-deps

  // The open stack was deleted (here, in another tab, by the CLI or at expiry): back to the list.
  useEffect(() => {
    if (openId == null || !stackUnavailable(openId)) return
    setOpenIdRaw(null)
    setNotice('That stack has been deleted.')
    load()
  }, [openId, gone, load])
  const listed = useMemo(() => stacks.filter((s) => stackGoneState(s.id) !== 'gone'), [stacks, gone])
  // The top bar's breadcrumb: Stacks / <the open stack>, and "Stacks" goes back to the list.
  const editing = openId != null && !stackUnavailable(openId)
  const openName = editing ? stacks.find((s) => s.id === openId)?.name || `Stack ${openId}` : null
  useCrumbs(editing ? [{ label: openName }] : [], editing ? () => { setOpenId(null); setFocusNode(null); load() } : null,
    editing ? { id: openId, name: openName } : null)

  if (editing) {
    return (
      <StackEditor
        stackId={openId}
        focusNodeId={focusNode?.stackId === openId ? focusNode.nodeId : null}
        templates={templates}
        onTemplatesChanged={loadTemplates}
        onBack={() => { setOpenId(null); setFocusNode(null); load() }}
      />
    )
  }

  return (
    <StackList
      stacks={listed}
      templates={templates}
      newFromTemplate={newFromTemplate}
      loading={loading}
      error={error}
      notice={notice}
      onOpen={setOpenId}
      onCreated={(s) => setOpenId(s.id)}
      onChanged={load}
      onTemplatesChanged={loadTemplates}
    />
  )
}

// ---------------------------------------------------------------- list view

function ttlLabel(id) {
  return TTL_OPTIONS.find((t) => t.id === id)?.label ?? id
}

function expiresIn(iso) {
  if (!iso) return 'never expires'
  const ms = new Date(iso) - new Date()
  if (ms <= 0) return 'expired'
  const h = Math.floor(ms / 3.6e6)
  if (h >= 24) return `expires in ${Math.floor(h / 24)}d`
  if (h >= 1) return `expires in ${h}h`
  return `expires in ${Math.max(1, Math.floor(ms / 6e4))}m`
}

// ExpiryChip is the stack's lifetime in the canvas header: its TTL and how long is left, amber in
// the last hour and red in the last quarter of it, and a menu to push the end out — so a lab in
// use is extended from where it is being used, not torn down under somebody.
// labelsText and parseLabels turn a stack's labels into the editor's text — one key=value a
// line — and back. The server checks the keys and values (app/stacklabels.go); this only
// splits the lines, so its message is the one shown.
export function labelsText(labels) {
  return Object.keys(labels || {}).sort().map((k) => `${k}=${labels[k]}`).join('\n')
}

export function parseLabels(text) {
  const out = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const i = line.indexOf('=')
    if (i <= 0) throw new Error(`"${line}": write key=value`)
    out[line.slice(0, i).trim()] = line.slice(i + 1).trim()
  }
  return out
}

// StackLabels shows a stack's labels, sorted, and edits them in place: the same labels the CLI
// sets with `stack label` and filters on with --label.
// StackLabels is a stack's labels as chips, and the editor for them. editSignal opens the editor
// from elsewhere (the row's ⋯ menu): each new value is one request to open it. With no labels,
// nothing shows until it is opened.
function StackLabels({ stack, onSaved, editSignal = 0 }) {
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const ref = useRef(null)
  useEffect(() => {
    if (!open) return undefined
    const away = (e) => { if (ref.current && !ref.current.contains(e.target)) setOpen(false) }
    addEventListener('pointerdown', away)
    return () => removeEventListener('pointerdown', away)
  }, [open])
  const labels = stack.labels || {}
  const keys = Object.keys(labels).sort()
  const start = () => { setText(labelsText(labels)); setErr(''); setOpen(true) }
  useEffect(() => { if (editSignal) start() }, [editSignal]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!keys.length && !open) return null
  const save = async () => {
    setErr('')
    let next
    try { next = parseLabels(text) } catch (e) { setErr(e.message); return }
    setBusy(true)
    try { await stackApi.setLabels(stack.id, next); setOpen(false); onSaved() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  return (
    <span ref={ref} className="relative mt-1 flex flex-wrap items-center gap-1">
      {keys.map((k) => (
        <span key={k} className="rounded border bg-surface2 px-1.5 py-px font-mono text-[10px] text-muted">{k}={labels[k]}</span>
      ))}
      <button type="button" onClick={() => (open ? setOpen(false) : start())} aria-expanded={open}
        title={keys.length ? 'Edit labels' : 'Add labels'} aria-label={keys.length ? `Edit labels of ${stack.name}` : `Add labels to ${stack.name}`}
        className="inline-flex items-center gap-0.5 rounded px-1 py-px text-[10px] text-muted hover:bg-surface2 hover:text-fg">
        <Icon.Pencil size={11} />{keys.length ? '' : 'labels'}
      </button>
      {open && (
        <div className="absolute left-0 top-full z-30 mt-1 w-72 space-y-2 rounded-lg border bg-surface p-2 text-xs shadow-xl">
          <div className="text-muted">One <span className="font-mono">key=value</span> a line. Empty removes them all.</div>
          <textarea value={text} onChange={(e) => setText(e.target.value)} rows={4} autoFocus spellCheck={false}
            aria-label="Labels" placeholder={'team=dba\npurpose=demo'}
            onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) save(); if (e.key === 'Escape') setOpen(false) }}
            className={`${inputCls} w-full font-mono text-xs`} />
          {err && <div className="text-danger">{err}</div>}
          <div className="flex justify-end gap-1">
            <Button size="sm" variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
            <Button size="sm" disabled={busy} onClick={save}>{busy ? 'Saving…' : 'Save'}</Button>
          </div>
        </div>
      )}
    </span>
  )
}

function ExpiryChip({ stack, onExtended }) {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [, tick] = useState(0)
  const ref = useRef(null)
  useEffect(() => { const t = setInterval(() => tick((n) => n + 1), 30000); return () => clearInterval(t) }, [])
  useEffect(() => {
    if (!open) return undefined
    const away = (e) => { if (ref.current && !ref.current.contains(e.target)) setOpen(false) }
    addEventListener('pointerdown', away)
    return () => removeEventListener('pointerdown', away)
  }, [open])
  const left = stack.expiresAt ? new Date(stack.expiresAt) - new Date() : null
  const tone = left == null ? 'primary' : left < 15 * 60e3 ? 'danger' : left < 60 * 60e3 ? 'warning' : 'primary'
  const extend = async (by) => {
    setBusy(true); setErr('')
    try { onExtended(await stackApi.extend(stack.id, by)); setOpen(false) } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const style = { background: `color-mix(in srgb, var(--${tone}) 15%, transparent)`, color: `var(--${tone})` }
  return (
    <span ref={ref} className="relative inline-flex">
      <button type="button" onClick={() => setOpen((o) => !o)} className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium" style={style}
        aria-haspopup="menu" aria-expanded={open}>
        {ttlLabel(stack.ttl)}{left != null && <span className="opacity-80">· {expiresIn(stack.expiresAt)}</span>}
        {tone !== 'primary' && <span className="font-semibold">· Extend</span>}
      </button>
      {open && (
        <div role="menu" className="absolute left-0 top-full z-30 mt-1 w-48 rounded-lg border bg-surface p-1 text-xs shadow-xl">
          <div className="px-2 py-1 text-muted">{left == null ? 'Never expires' : `Torn down ${expiresIn(stack.expiresAt).replace('expires ', '')}`}</div>
          {['2h', '4h', '8h', '24h', '2w', '30d'].map((by) => (
            <button key={by} type="button" role="menuitem" disabled={busy} onClick={() => extend(by)}
              className="block w-full rounded px-2 py-1 text-left hover:bg-surface2">Extend by {ttlLabel(by)}</button>
          ))}
          <div className="px-2 py-1 text-muted">A stack lives at most 30 days from now.</div>
          {err && <div className="px-2 py-1 text-danger">{err}</div>}
        </div>
      )}
    </span>
  )
}

// StackList is the Stacks home page — where DBCanvas opens. The stacks first, as a list (or
// cards): each row's state, what is on it, its last hour of load, how long it has left and the
// one action that fits it; this machine's figures under them; templates to start from below. A
// side column says what needs attention and what happened lately. The rules are in
// lib/stacksHome.js, the drawing in components/StacksHome.jsx.
function StackList({ stacks, templates, newFromTemplate, loading, error, notice, onOpen, onCreated, onChanged, onTemplatesChanged }) {
  const [showNew, setShowNew] = useState(false)
  // A template handed over by ⌘K search, or picked from a card, opens New stack with it chosen.
  const [newTemplateId, setNewTemplateId] = useState('')
  useEffect(() => {
    if (!newFromTemplate) return
    setNewTemplateId(newFromTemplate.id)
    setShowNew(true)
  }, [newFromTemplate])
  const [allTemplates, setAllTemplates] = useState(false)
  const [dialogEl, ask] = useDialog()

  // The overview: load lines, open alerts and this machine (app/stacksoverview.go), and the
  // latest notifications for the side column.
  const [overview, setOverview] = useState(null)
  const [activity, setActivity] = useState(null)
  const loadOverview = useCallback(() => stackApi.overview().then(setOverview).catch(() => {}), [])
  const loadActivity = useCallback(() => notifApi.list().then((d) => setActivity(d.items || [])).catch(() => setActivity([])), [])
  useEffect(() => { loadOverview(); loadActivity() }, [loadOverview, loadActivity])
  usePolling(loadOverview, 20000)
  usePolling(loadActivity, 15000)
  useRefresh(() => Promise.all([loadOverview(), loadActivity()]))
  const ov = overview?.stacks || {}

  const [view, setViewRaw] = useState(() => { try { return localStorage.getItem('dbcanvas.stacksView') === 'cards' ? 'cards' : 'list' } catch { return 'list' } })
  const setView = (v) => { setViewRaw(v); try { localStorage.setItem('dbcanvas.stacksView', v) } catch { /* not kept */ } }
  const [q, setQ] = useState('')
  const [only, setOnly] = useState('all')
  const [sort, setSort] = useState({ key: 'expires', dir: 1 })
  const [picked, setPicked] = useState(() => new Set())
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  const now = Date.now()
  const rowsAll = stacks.map((s) => {
    const o = ov[s.id]
    const state = stackState(s, o)
    const life = lifeLeft(s, now)
    return { s, o, state, life, action: rowAction(s, state, life) }
  })
  const needle = q.trim().toLowerCase()
  const filter = FILTERS.find((f) => f.id === only) || FILTERS[0]
  const rows = rowsAll
    .filter((r) => filter.test(r.s, r.state, r.life))
    .filter(({ s }) => !needle || [s.name, ...Object.keys(s.types || {}).map((t) => NODE_TYPES[t]?.label || t),
      ...Object.entries(s.labels || {}).map(([k, v]) => `${k}=${v}`)].some((v) => (v || '').toLowerCase().includes(needle)))
  const key = { name: (r) => (r.s.name || '').toLowerCase(), nodes: (r) => r.s.nodes?.total || 0, expires: (r) => expiresKey(r.s) }[sort.key]
  rows.sort((a, b) => { const x = key(a), y = key(b); return (x < y ? -1 : x > y ? 1 : 0) * sort.dir || b.s.id - a.s.id })

  const runningN = stacks.filter((s) => s.status === 'deployed').length
  const nodesN = stacks.reduce((n, s) => n + (s.status === 'deployed' ? s.nodes?.total || 0 : 0), 0)
  const attentionN = rowsAll.filter((r) => r.state.kind === 'attention').length
  const draftsN = stacks.filter((s) => s.status === 'draft').length
  const needs = attention(stacks, ov)
  const labelOf = (t) => NODE_TYPES[t]?.label || t

  const act = async (r, what = r.action) => {
    r = { ...r, action: what }
    setErr('')
    try {
      if (r.action === 'Deploy' || r.action === 'Redeploy') { setBusy(`deploy:${r.s.id}`); await stackApi.deploy(r.s.id); onOpen(r.s.id) }
      else if (r.action === 'Extend') { setBusy(`extend:${r.s.id}`); await stackApi.extend(r.s.id, '2h'); onChanged() }
      else onOpen(r.s.id)
    } catch (e) { setErr(`${r.s.name}: ${e.message}`) } finally { setBusy('') }
  }
  const remove = async (s) => {
    const ok = await ask.confirm({ title: `Delete ${s.name}?`, body: 'Its containers and their data are removed, and the design with them. This cannot be undone.', confirmLabel: 'Delete stack', danger: true })
    if (!ok) return
    try { await stackApi.remove(s.id) } catch (e) { setErr(`${s.name}: ${e.message}`) }
    onChanged()
  }
  const exportFile = (s) => { window.open(`/api/stacks/${s.id}/stackfile`, '_blank', 'noreferrer') }

  // Import: a dry run first. Over an existing stack of that name the file replaces its design,
  // and nodes no longer in it lose their containers — so that is asked first, with the count.
  const fileRef = useRef(null)
  const importFile = async (f) => {
    if (!f) return
    setErr('')
    try {
      const file = await f.text()
      const plan = await stackApi.applyFile(file, true)
      if (!plan.ok) { setErr(`${f.name}: ${(plan.issues || []).filter((i) => i.level === 'error').map((i) => i.message).join('; ') || 'the design has errors'}`); return }
      if (plan.action === 'update') {
        const gone = plan.removed?.length || 0
        const ok = await ask.confirm({
          title: `Replace the design of ${plan.name}?`,
          body: `A stack named ${plan.name} exists. The file adds ${plan.added?.length || 0}, changes ${plan.changed?.length || 0} and removes ${gone} node${gone === 1 ? '' : 's'}${gone ? '; removed nodes lose their containers' : ''}.`,
          confirmLabel: 'Replace', danger: gone > 0,
        })
        if (!ok) return
      }
      const done = plan.action === 'unchanged' ? plan : await stackApi.applyFile(file, false)
      onChanged()
      if (done.stackId) onOpen(done.stackId)
    } catch (e) { setErr(`${f.name}: ${e.message}`) } finally { if (fileRef.current) fileRef.current.value = '' }
  }

  const sel = rows.filter((r) => picked.has(r.s.id)).map((r) => r.s)
  const toggle = (id) => setPicked((p) => { const n = new Set(p); n.has(id) ? n.delete(id) : n.add(id); return n })
  const runBulk = async (what, fn) => {
    if (what === 'delete') {
      const ok = await ask.confirm({ title: `Delete ${sel.length} stack${sel.length === 1 ? '' : 's'}?`, body: `${sel.map((s) => s.name).join(', ')}. Their containers and data are removed. This cannot be undone.`, confirmLabel: 'Delete', danger: true })
      if (!ok) return
      sel.forEach((s) => markStackDeleting(s.id))
    }
    setBusy(what)
    for (const s of sel) { try { await fn(s) } catch { /* the reload shows what stuck */ } }
    setBusy('')
    if (what === 'delete') setPicked(new Set())
    onChanged()
  }

  const shown = templates.filter((t) => t.builtin).slice(0, 4)
  const builtinN = templates.filter((t) => t.builtin).length
  const cols = 'grid-cols-[20px_minmax(0,2.2fr)_110px_70px_120px_120px_150px]'
  const Head = ({ k, children }) => k
    ? <button type="button" onClick={() => setSort((x) => ({ key: k, dir: x.key === k ? -x.dir : 1 }))}
        className={`text-left uppercase hover:text-fg ${sort.key === k ? 'text-fg' : ''}`} aria-label={`Sort by ${children.toLowerCase()}`}>
        {children}{sort.key === k && <span aria-hidden="true"> {sort.dir > 0 ? '↑' : '↓'}</span>}
      </button>
    : <span className="uppercase">{children}</span>

  return (
    // Padded here: the stack page draws to its edges for the canvas (its `bare` entry in App.jsx).
    <div className="grid gap-[22px] px-7 py-6 xl:grid-cols-[minmax(0,1fr)_300px]">
      {dialogEl}
      <div className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap items-end gap-3">
          <div className="flex-1">
            <h1 className="text-[26px] font-semibold tracking-[-0.02em]">Stacks</h1>
            <p className="mt-1 text-[13.5px] text-muted">
              {runningN} running · {nodesN} node{nodesN === 1 ? '' : 's'}
              {attentionN > 0 && <> · <span className="text-warning">{attentionN} need{attentionN === 1 ? 's' : ''} attention</span></>}
              {' · '}{draftsN} draft{draftsN === 1 ? '' : 's'}
            </p>
          </div>
          <input ref={fileRef} type="file" accept=".yaml,.yml,.json" className="hidden" aria-hidden="true" tabIndex={-1}
            onChange={(e) => importFile(e.target.files?.[0])} />
          <Button variant="outline" className="h-[38px] rounded-[11px] px-3.5" onClick={() => fileRef.current?.click()}>Import stack file</Button>
          <Button className="h-[38px] gap-2 rounded-[11px] px-4" onClick={() => setShowNew(true)}><Icon.Plus size={15} /> New stack</Button>
        </div>

        {error && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}
        {err && <div role="alert" className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{err}</div>}
        {notice && <div className="rounded-lg border bg-surface2 px-3 py-2 text-sm text-muted">{notice}</div>}

        <div className="flex flex-wrap items-center gap-2">
          <label className="flex h-[34px] w-[260px] items-center gap-2 rounded-[10px] border bg-fg/[0.03] px-[11px] text-muted">
            <Icon.Search size={13} />
            <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter by name, engine or label"
              aria-label="Filter stacks" className="min-w-0 flex-1 bg-transparent text-[13px] text-fg outline-none" />
          </label>
          {FILTERS.map((f) => {
            const n = rowsAll.filter((r) => f.test(r.s, r.state, r.life)).length
            const on = only === f.id
            return (
              <button key={f.id} type="button" aria-pressed={on} onClick={() => setOnly(f.id)}
                className={`h-[30px] rounded-full border px-[11px] text-xs font-medium ${on ? 'border-transparent bg-primary-soft text-primary' : 'text-fg hover:bg-surface2'}`}>
                {f.label} <span className="font-mono opacity-70">{n}</span>
              </button>
            )
          })}
          <div className="flex-1" />
          <div role="group" aria-label="View" className="inline-flex rounded-[10px] border bg-fg/[0.03] p-[3px]">
            {['list', 'cards'].map((v) => (
              <button key={v} type="button" aria-pressed={view === v} onClick={() => setView(v)}
                className={`h-[26px] rounded-[7px] px-2.5 text-xs ${view === v ? 'bg-primary-soft font-semibold text-primary' : 'text-muted hover:text-fg'}`}>
                {v === 'list' ? 'List' : 'Cards'}
              </button>
            ))}
          </div>
        </div>

        {loading ? (
          <div className="space-y-2" aria-label="Loading stacks">{[0, 1, 2].map((i) => <div key={i} className="h-16 animate-pulse rounded-2xl bg-surface2" />)}</div>
        ) : stacks.length === 0 ? (
          <section className="rounded-2xl border bg-surface px-6 py-10 text-center shadow-sm">
            <h2 className="text-base font-semibold">No stacks yet</h2>
            <p className="mt-1 text-sm text-muted">Start from a template below, or design one from an empty canvas.</p>
            <Button className="mt-4" onClick={() => setShowNew(true)}><Icon.Plus size={15} /> New stack</Button>
          </section>
        ) : view === 'list' ? (
          <section aria-label="Stacks list" className="overflow-x-auto rounded-2xl border bg-surface shadow-sm">
            <div className="min-w-[860px]">
              <div className={`grid ${cols} h-9 items-center gap-3 border-b px-4 text-[11px] font-semibold tracking-[0.05em] text-muted`}>
                <input type="checkbox" aria-label="Select all stacks" checked={rows.length > 0 && rows.every((r) => picked.has(r.s.id))}
                  onChange={(e) => setPicked(e.target.checked ? new Set(rows.map((r) => r.s.id)) : new Set())} />
                <Head k="name">Stack</Head><Head>Engines</Head><Head k="nodes">Nodes</Head><Head>Load · 1h</Head><Head k="expires">Expires</Head><span />
              </div>
              {rows.length === 0 && <div className="py-10 text-center text-sm text-muted">No stacks match.</div>}
              {rows.map((r) => (
                <StackRow key={r.s.id} r={r} cols={cols} picked={picked.has(r.s.id)} onPick={() => toggle(r.s.id)}
                  busy={busy} onAct={(what) => act(r, what)} onOpen={onOpen} onChanged={onChanged} onDelete={remove} onExport={exportFile} labelOf={labelOf} />
              ))}
              <HostFooter host={overview?.host} />
            </div>
          </section>
        ) : (
          <section aria-label="Stacks" className="grid gap-3 sm:grid-cols-2 2xl:grid-cols-3">
            {rows.length === 0 && <div className="col-span-full py-10 text-center text-sm text-muted">No stacks match.</div>}
            {rows.map((r) => (
              <StackCard key={r.s.id} r={r} busy={busy} onAct={(what) => act(r, what)} onOpen={onOpen} onChanged={onChanged} onDelete={remove} onExport={exportFile} labelOf={labelOf} />
            ))}
            <div className="col-span-full rounded-2xl border bg-surface shadow-sm"><HostFooter host={overview?.host} /></div>
          </section>
        )}

        {sel.length > 0 && (
          <div className="sticky bottom-3 z-20 flex justify-center">
            <div className="flex flex-wrap items-center gap-2 rounded-full border bg-surface/95 px-4 py-1.5 text-sm shadow-xl backdrop-blur-xl">
              <span className="font-semibold">{sel.length} selected</span>
              <Button size="sm" variant="outline" disabled={!!busy} onClick={() => runBulk('extend', (s) => stackApi.extend(s.id, '2h'))}>
                {busy === 'extend' ? 'Extending…' : 'Extend by 2 hours'}
              </Button>
              <Button size="sm" variant="danger" disabled={!!busy} onClick={() => runBulk('delete', (s) => stackApi.remove(s.id))}>
                {busy === 'delete' ? 'Deleting…' : `Delete ${sel.length}…`}
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setPicked(new Set())}>Clear</Button>
            </div>
          </div>
        )}

        <section aria-label="Start from a template">
          <div className="mb-2.5 flex items-baseline gap-2.5">
            <h2 className="text-sm font-semibold">Start from a template</h2>
            <span className="text-xs text-muted">{builtinN} built-in{templates.length > builtinN ? ` · ${templates.length - builtinN} saved` : ''}</span>
            <button type="button" onClick={() => setAllTemplates((v) => !v)} aria-expanded={allTemplates}
              className="ml-auto text-[12.5px] text-primary hover:underline">{allTemplates ? 'Hide templates' : 'All templates →'}</button>
          </div>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {shown.map((t) => (
              <button key={t.id} type="button" onClick={() => { setNewTemplateId(t.id); setShowNew(true) }}
                className="flex flex-col gap-2.5 rounded-[14px] border bg-surface p-3.5 text-left shadow-sm hover:border-primary/40">
                <span className="flex gap-1">
                  {stackEngines(t.types).slice(0, 4).map((e) => (
                    <span key={e.code} data-engine-tile={tileGradient(e.type) ? '' : undefined} role="img" aria-label={[...e.labels][0]}
                      className="flex h-[22px] min-w-[22px] items-center justify-center rounded-md border px-0.5" style={tileStyle(e.type)}>
                      <NodeCode type={e.type} label={[...e.labels][0]} size={22} />
                    </span>
                  ))}
                </span>
                <span>
                  <span className="block text-[13px] font-semibold">{t.name}</span>
                  <span className="block text-[11.5px] text-muted">{t.nodes} node{t.nodes === 1 ? '' : 's'}{t.category ? ` · ${t.category}` : ''}</span>
                </span>
              </button>
            ))}
          </div>
          {allTemplates && <div className="mt-3"><TemplatesPanel templates={templates} onChanged={onTemplatesChanged} /></div>}
        </section>
      </div>

      <aside className="flex min-w-0 flex-col gap-3.5">
        <AttentionCard items={needs} onOpen={onOpen} />
        <ActivityCard items={activity} onOpen={onOpen} />
      </aside>

      {showNew && (
        <NewStackModal
          templates={templates}
          initialTemplateId={newTemplateId}
          onClose={() => { setShowNew(false); setNewTemplateId('') }}
          onCreated={(s) => { setShowNew(false); setNewTemplateId(''); onCreated(s) }}
        />
      )}
    </div>
  )
}

// stackEngines is a stack's node types as tiles: one per code (all Percona Server types are one
// Ps), databases first, then the rest by how many there are.
function stackEngines(types) {
  const by = new Map()
  for (const [t, n] of Object.entries(types || {})) {
    const code = nodeCode(t, NODE_TYPES[t]?.label)
    const cur = by.get(code) || { code, type: t, n: 0, labels: new Set() }
    cur.n += n
    cur.labels.add(NODE_TYPES[t]?.label || t)
    by.set(code, cur)
  }
  return [...by.values()].sort((a, b) => (engineOf(b.type) ? 1 : 0) - (engineOf(a.type) ? 1 : 0) || b.n - a.n)
}

// expiresKey orders stacks by how soon they go: the soonest first, never-expiring after every
// stack with a deadline, expired ones (already gone) last.
const expiresKey = (s) => (s.status === 'expired' ? Number.MAX_SAFE_INTEGER : s.expiresAt ? Date.parse(s.expiresAt) : Number.MAX_SAFE_INTEGER - 1)

function EngineTiles({ types, size = 24 }) {
  const eng = stackEngines(types)
  if (!eng.length) return <span className="text-xs text-muted">—</span>
  return (
    <span className="flex items-center gap-1">
      {eng.slice(0, 3).map((e) => (
        <span key={e.code} title={`${[...e.labels].join(', ')} ×${e.n}`} data-engine-tile={tileGradient(e.type) ? '' : undefined}
          role="img" aria-label={`${[...e.labels].join(', ')}, ${e.n}`}
          className="flex items-center justify-center rounded-[7px] border px-0.5" style={{ ...tileStyle(e.type), height: size, minWidth: size }}>
          <NodeCode type={e.type} label={[...e.labels][0]} size={size} />
        </span>
      ))}
      {eng.length > 3 && <span className="text-xs text-muted" title={eng.slice(3).map((e) => [...e.labels].join(', ')).join(', ')}>+{eng.length - 3}</span>}
    </span>
  )
}

// RowActions is the row's one action — the gradient for Deploy, plain for the rest — and the
// ⋯ menu with everything else: Open, Extend, Export stack file, Delete (asked first).
function RowActions({ r, busy, onAct, onOpen, onChanged, onDelete, onExport, onLabels }) {
  const [menu, setMenu] = useState(false)
  const ref = useRef(null)
  useEffect(() => {
    if (!menu) return undefined
    const away = (e) => { if (!ref.current?.contains(e.target)) setMenu(false) }
    const key = (e) => { if (e.key === 'Escape') setMenu(false) }
    addEventListener('pointerdown', away, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', away, true); removeEventListener('keydown', key) }
  }, [menu])
  const { s, action } = r
  const dying = stackGoneState(s.id) === 'deleting'
  const working = busy === `deploy:${s.id}` || busy === `extend:${s.id}`
  const extend = async (by) => { setMenu(false); try { await stackApi.extend(s.id, by); onChanged() } catch { /* the reload shows it */ } }
  return (
    <span ref={ref} className="relative flex justify-end gap-1.5">
      {action && (
        <button type="button" disabled={dying || working} onClick={() => onAct(action)}
          className={`ui-btn inline-flex h-[30px] items-center rounded-[9px] px-3 text-[12.5px] font-medium disabled:opacity-50 ${action === 'Deploy' ? 'bg-primary text-primary-fg' : 'border bg-fg/[0.03] text-fg hover:bg-surface2'}`}>
          {working ? (action === 'Deploy' ? 'Deploying…' : 'Extending…') : action}
        </button>
      )}
      <button type="button" aria-label={`More actions for ${s.name}`} aria-haspopup="menu" aria-expanded={menu} disabled={dying}
        onClick={() => setMenu((v) => !v)} className="h-[30px] w-[30px] rounded-[9px] border text-muted hover:bg-surface2 hover:text-fg">⋯</button>
      {menu && (
        <div role="menu" className="absolute right-0 top-full z-30 mt-1 w-52 rounded-[14px] border bg-surface/95 p-1 text-sm shadow-xl backdrop-blur-xl">
          {s.status === 'expired'
            ? <button role="menuitem" type="button" onClick={() => { setMenu(false); onAct('Redeploy') }} className="block w-full rounded-lg px-2.5 py-1.5 text-left hover:bg-surface2"
                title={`Build it again from its design, without its old data, for a new ${ttlLabel(s.ttl).toLowerCase()}`}>Redeploy</button>
            : <button role="menuitem" type="button" onClick={() => { setMenu(false); onOpen(s.id) }} className="block w-full rounded-lg px-2.5 py-1.5 text-left hover:bg-surface2">Open</button>}
          {s.status === 'deployed' && s.expiresAt && ['2h', '24h'].map((by) => (
            <button key={by} role="menuitem" type="button" onClick={() => extend(by)} className="block w-full rounded-lg px-2.5 py-1.5 text-left hover:bg-surface2">Extend by {ttlLabel(by)}</button>
          ))}
          <button role="menuitem" type="button" onClick={() => { setMenu(false); onLabels() }} className="block w-full rounded-lg px-2.5 py-1.5 text-left hover:bg-surface2">Edit labels…</button>
          <button role="menuitem" type="button" onClick={() => { setMenu(false); onExport(s) }} className="block w-full rounded-lg px-2.5 py-1.5 text-left hover:bg-surface2">Export stack file</button>
          <div className="my-1 border-t" />
          <button role="menuitem" type="button" onClick={() => { setMenu(false); onDelete(s) }} className="block w-full rounded-lg px-2.5 py-1.5 text-left text-danger hover:bg-danger/10">Delete…</button>
        </div>
      )}
    </span>
  )
}

function StackRow({ r, cols, picked, onPick, busy, onAct, onOpen, onChanged, onDelete, onExport, labelOf }) {
  const { s, o, state, life } = r
  const [labelsAsk, setLabelsAsk] = useState(0)
  const dying = stackGoneState(s.id) === 'deleting'
  const nodes = s.status === 'draft' ? `${s.nodes?.total ?? 0}` : `${s.nodes?.running ?? 0}/${s.nodes?.total ?? 0}`
  return (
    <div className={`grid ${cols} min-h-16 items-center gap-3 border-b px-4 py-2 ${dying ? 'opacity-50' : picked ? 'bg-primary/[0.06] shadow-[inset_3px_0_0_var(--primary)]' : 'hover:bg-primary/[0.04]'}`}
      onDoubleClick={() => { if (!dying) onOpen(s.id) }}>
      <input type="checkbox" aria-label={`Select ${s.name}`} checked={picked} onChange={onPick} />
      <div className="flex min-w-0 items-center gap-[11px]">
        <StatusDot state={state} />
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <button type="button" disabled={dying} onClick={() => onOpen(s.id)} className="truncate text-[13.5px] font-semibold hover:text-primary">{s.name}</button>
            {dying ? <span className="text-[10.5px] text-muted">deleting…</span> : <StatusPill state={state} />}
          </div>
          <div className="truncate text-xs text-muted">{describe(s.types, labelOf, (t) => !!engineOf(t))}</div>
          <StackLabels stack={s} onSaved={onChanged} editSignal={labelsAsk} />
        </div>
      </div>
      <EngineTiles types={s.types} />
      <span className="font-mono text-[12.5px] tabular-nums">
        {nodes}{s.nodes?.error ? <span className="block text-[11px] text-danger">{s.nodes.error} failed</span> : null}
      </span>
      <Sparkline load={o?.load} tone={state.tone === 'primary' ? 'muted' : state.tone} />
      <LifeRing life={life} never={s.status === 'deployed' && !s.expiresAt} />
      <RowActions r={r} busy={busy} onAct={onAct} onOpen={onOpen} onChanged={onChanged} onDelete={onDelete} onExport={onExport} onLabels={() => setLabelsAsk((n) => n + 1)} />
    </div>
  )
}

function StackCard({ r, busy, onAct, onOpen, onChanged, onDelete, onExport, labelOf }) {
  const { s, o, state, life } = r
  const [labelsAsk, setLabelsAsk] = useState(0)
  return (
    <div className="flex flex-col gap-3 rounded-2xl border bg-surface p-4 shadow-sm">
      <div className="flex items-start gap-2.5">
        <span className="mt-1.5 flex"><StatusDot state={state} /></span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <button type="button" onClick={() => onOpen(s.id)} className="truncate text-sm font-semibold hover:text-primary">{s.name}</button>
            <StatusPill state={state} />
          </div>
          <div className="truncate text-xs text-muted">{describe(s.types, labelOf, (t) => !!engineOf(t))}</div>
          <StackLabels stack={s} onSaved={onChanged} editSignal={labelsAsk} />
        </div>
        <LifeRing life={life} never={s.status === 'deployed' && !s.expiresAt} />
      </div>
      <div className="flex items-center justify-between gap-3">
        <EngineTiles types={s.types} />
        <Sparkline load={o?.load} tone={state.tone === 'primary' ? 'muted' : state.tone} w={120} />
      </div>
      <div className="flex items-center justify-between gap-2 border-t pt-3">
        <span className="font-mono text-xs text-muted">{s.status === 'draft' ? s.nodes?.total ?? 0 : `${s.nodes?.running ?? 0}/${s.nodes?.total ?? 0}`} nodes</span>
        <RowActions r={r} busy={busy} onAct={onAct} onOpen={onOpen} onChanged={onChanged} onDelete={onDelete} onExport={onExport} onLabels={() => setLabelsAsk((n) => n + 1)} />
      </div>
    </div>
  )
}

function NewStackModal({ onClose, onCreated, templates, initialTemplateId = '' }) {
  const [name, setName] = useState('')
  const [ttl, setTtl] = useState('24h')
  const [templateId, setTemplateId] = useState(initialTemplateId)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const chosen = templates.find((t) => t.id === templateId)

  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      // Naming a stack after the template it came from beats "Untitled stack"
      // when someone picks one and skips the name field.
      const fallback = chosen ? chosen.name : 'Untitled stack'
      const s = await stackApi.create(name.trim(), ttl, undefined, templateId || undefined, fallback)
      onCreated(s)
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-md rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-4 text-sm font-semibold">New stack</h3>
        {error && <div className="mb-3 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}
        <form onSubmit={submit} className="space-y-3">
          <Field label="Name" help={HELP.label}>
            <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder={chosen ? chosen.name : 'My database stack'} autoFocus />
          </Field>
          <Field label="Start from" help={HELP.tplStartFrom} hint="A template puts a whole topology on the canvas; you can edit it before deploying.">
            <TemplateSelect templates={templates} value={templateId} onChange={setTemplateId} />
          </Field>
          {chosen && (
            <div className="rounded-lg border bg-bg px-3 py-2 text-xs text-muted">
              {chosen.description}
              <div className="mt-1 text-fg">{templateSizeLabel(chosen)}</div>
            </div>
          )}
          <Field label="Lifetime" help={HELP.stackTTL} hint="The stack and its containers are torn down when this elapses.">
            <select className={inputCls} value={ttl} onChange={(e) => setTtl(e.target.value)}>
              {TTL_OPTIONS.map((t) => (
                <option key={t.id} value={t.id}>{t.label}</option>
              ))}
            </select>
          </Field>
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={busy}>{busy ? 'Creating…' : 'Create'}</Button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  )
}

// ----------------------------------------------------------------- templates

export function templateSizeLabel(t) {
  const parts = [`${t.nodes} node${t.nodes === 1 ? '' : 's'}`]
  if (t.frames) parts.push(`${t.frames} cluster${t.frames === 1 ? '' : 's'}`)
  return parts.join(' · ')
}

// groupTemplates buckets the picker by category, built-ins first within each so the
// defaults stay findable once someone has saved a dozen of their own.
export function groupTemplates(templates) {
  const byCategory = new Map()
  for (const t of templates) {
    const key = t.category || 'Uncategorized'
    if (!byCategory.has(key)) byCategory.set(key, [])
    byCategory.get(key).push(t)
  }
  for (const list of byCategory.values()) {
    list.sort((a, b) => (a.builtin === b.builtin ? a.name.localeCompare(b.name) : a.builtin ? -1 : 1))
  }
  return [...byCategory.entries()].map(([category, items]) => ({ category, items }))
}

function TemplateSelect({ templates, value, onChange, blankLabel = 'Blank canvas' }) {
  return (
    <select aria-label="Template" className={inputCls} value={value} onChange={(e) => onChange(e.target.value)}>
      <option value="">{blankLabel}</option>
      {groupTemplates(templates).map((g) => (
        <optgroup key={g.category} label={g.category}>
          {g.items.map((t) => (
            <option key={t.id} value={t.id}>{t.name} — {templateSizeLabel(t)}</option>
          ))}
        </optgroup>
      ))}
    </select>
  )
}

// TemplatesPanel is the management half: what a template is called, who can see
// it, and getting one in or out of this installation as a file. Applying one
// happens elsewhere — from the New stack modal, or the designer's toolbar.
function TemplatesPanel({ templates, onChanged }) {
  const [open, setOpen] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [editing, setEditing] = useState(null)
  const fileRef = useRef(null)

  async function importFile(file) {
    if (!file) return
    setError('')
    setBusy('import')
    try {
      await templateApi.importFile(file)
      onChanged()
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy('')
      if (fileRef.current) fileRef.current.value = ''
    }
  }


  const mine = templates.filter((t) => !t.builtin)

  return (
    <Card>
      <div className="flex items-center justify-between">
        <button onClick={() => setOpen((v) => !v)} className="flex items-center gap-2 text-left">
          <Icon.Chevron size={14} className={open ? '' : '-rotate-90'} />
          <span className="text-sm font-semibold">Templates</span>
          <Badge tone="muted">{templates.length}</Badge>
        </button>
        <div className="flex gap-1">
          <input ref={fileRef} type="file" accept=".json,application/json" className="hidden"
            onChange={(e) => importFile(e.target.files?.[0])} />
          <Button size="sm" variant="outline" disabled={busy === 'import'} onClick={() => fileRef.current?.click()}>
            <Icon.Plus size={15} /> {busy === 'import' ? 'Importing…' : 'Import'}
          </Button>
        </div>
      </div>

      {error && <div className="mt-3 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}

      {open && (
        <div className="mt-3 space-y-3">
          {groupTemplates(templates).map((g) => (
            <div key={g.category}>
              <div className="mb-1 text-xs font-semibold uppercase tracking-wide text-muted">{g.category}</div>
              <div className="space-y-1">
                {g.items.map((t) => (
                  <div key={t.id} className="flex items-start gap-2 rounded-lg border bg-bg px-3 py-2">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-medium text-fg">{t.name}</span>
                        {t.builtin && <Badge tone="primary">built-in</Badge>}
                      </div>
                      <div className="mt-0.5 text-xs text-muted">{t.description}</div>
                      <div className="mt-0.5 text-xs text-muted">{templateSizeLabel(t)}</div>
                    </div>
                    <div className="flex shrink-0 gap-1">
                      <a href={templateApi.exportUrl(t.id)} download title="Export to a file"
                        className="rounded-lg p-1.5 text-muted hover:bg-surface2 hover:text-fg">
                        <Icon.External size={15} />
                      </a>
                      {!t.builtin && (
                        <Button size="sm" variant="ghost" title="Rename" onClick={() => setEditing(t)}>
                          <Icon.Pencil size={15} />
                        </Button>
                      )}
                      {!t.builtin && (
                        <ConfirmButton size="sm" variant="ghost" title="Delete template" confirmLabel="Delete?"
                          onConfirm={async () => { await templateApi.remove(t.id); onChanged() }}>
                          <Icon.Trash size={15} />
                        </ConfirmButton>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          ))}
          {mine.length === 0 && (
            <p className="text-xs text-muted">
              Only the built-in templates so far. Open a stack and use <em>Save as template</em> to add one of your own.
            </p>
          )}
        </div>
      )}

      {editing && (
        <TemplateMetaModal
          template={editing}
          onClose={() => setEditing(null)}
          onSaved={() => { setEditing(null); onChanged() }}
        />
      )}
    </Card>
  )
}

// SaveTemplateModal turns the open canvas into a reusable template. The design goes
// up as-is and the server sanitizes it (app/templates.go) — passwords, host paths
// and fixed host ports are cleared there, not here, so an export can never carry
// them regardless of which client saved it.
function SaveTemplateModal({ defaultName, design, onClose, onSaved }) {
  const [name, setName] = useState(defaultName || '')
  const [description, setDescription] = useState('')
  const [category, setCategory] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      onSaved(await templateApi.create(name.trim() || 'Untitled template', description, category, design))
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-sm rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-1 text-sm font-semibold">Save as template</h3>
        <p className="mb-4 text-xs text-muted">
          {design.nodes.length} node{design.nodes.length === 1 ? '' : 's'} and {design.frames.length} cluster
          {design.frames.length === 1 ? '' : 's'}. Passwords, host paths and fixed host ports are not saved — the
          template picks those up from this installation each time it is used.
        </p>
        {error && <div className="mb-3 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}
        <form onSubmit={submit} className="space-y-3">
          <Field label="Name" help={HELP.label}>
            <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
          </Field>
          <Field label="Description" help={HELP.tplDescription}>
            <textarea className={inputCls} rows={3} value={description} onChange={(e) => setDescription(e.target.value)}
              placeholder="What this topology is for" />
          </Field>
          <Field label="Category" help={HELP.tplCategory} hint="Groups the template in the picker — e.g. MySQL, PostgreSQL, MongoDB.">
            <input className={inputCls} value={category} onChange={(e) => setCategory(e.target.value)} placeholder="Uncategorized" />
          </Field>
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save template'}</Button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  )
}

// InsertTemplateModal merges a template into the open canvas.
function InsertTemplateModal({ templates, onClose, onInsert }) {
  const [templateId, setTemplateId] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const chosen = templates.find((t) => t.id === templateId)

  async function submit(e) {
    e.preventDefault()
    if (!templateId) return
    setBusy(true)
    setError('')
    try {
      await onInsert(templateId)
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-md rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-1 text-sm font-semibold">Insert template</h3>
        <p className="mb-4 text-xs text-muted">
          Its nodes are added below what is already on the canvas. A node this stack may only have one of — the
          Intranet, Keycloak, the VNC desktop — is not duplicated, and colliding labels are numbered.
        </p>
        {error && <div className="mb-3 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}
        <form onSubmit={submit} className="space-y-3">
          <Field label="Template" help={HELP.tplPick}>
            <TemplateSelect templates={templates} value={templateId} onChange={setTemplateId} blankLabel="Choose a template…" />
          </Field>
          {chosen && (
            <div className="rounded-lg border bg-bg px-3 py-2 text-xs text-muted">
              {chosen.description}
              <div className="mt-1 text-fg">{templateSizeLabel(chosen)}</div>
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={busy || !templateId}>{busy ? 'Inserting…' : 'Insert'}</Button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  )
}

// TemplateMetaModal renames/redescribes an existing template (its design is left
// alone — that comes from a stack, not from a text field).
function TemplateMetaModal({ template, onClose, onSaved }) {
  const [name, setName] = useState(template.name)
  const [description, setDescription] = useState(template.description || '')
  const [category, setCategory] = useState(template.category || '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await templateApi.update(template.id, name.trim() || template.name, description, category)
      onSaved()
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-sm rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-4 text-sm font-semibold">Edit template</h3>
        {error && <div className="mb-3 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>}
        <form onSubmit={submit} className="space-y-3">
          <Field label="Name" help={HELP.label}>
            <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
          </Field>
          <Field label="Description" help={HELP.tplDescription}>
            <textarea className={inputCls} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>
          <Field label="Category" help={HELP.tplCategory} hint="Groups the template in the picker — e.g. MySQL, PostgreSQL, MongoDB.">
            <input className={inputCls} value={category} onChange={(e) => setCategory(e.target.value)} />
          </Field>
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save'}</Button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  )
}

// -------------------------------------------------------------- editor view

// The Infrastructure Library holds 40 entries across 14 categories — far more than
// fits a 200px column, so everything below the fold used to be a scroll-hunt. The
// palette persists which categories you collapsed and the handful of entries you
// actually reach for, per browser.
const PALETTE_KEY = 'dbcanvas-palette'
const RELATIONS_KEY = 'dbcanvas-relations'
const LIVE_KEY = 'dbcanvas-live'
// LAYOUT_KEY: the stack is shown as its canvas or as a table of its nodes (components/NodeTable.jsx).
// A viewer preference, like Live, kept per browser rather than per stack.
const LAYOUT_KEY = 'dbcanvas-stack-layout'
const LIVE_MS_KEY = 'dbcanvas-live-ms'
const LIVE_TABLES_KEY = 'dbcanvas-live-tables'
const RECENT_MAX = 5
// Extra search terms per node type — the words people actually type that appear in no
// label or category ("redis" for Valkey, "k8s" for K3D, "mongo" for the PSMDB entries).
const PALETTE_ALIASES = {
  valkey: 'redis cache kv', valkeycluster: 'redis cache kv',
  k3d: 'k8s kubernetes k3s cluster',
  kubeadm: 'k8s kubernetes kubeadm kubelet kubectl etcd control plane cluster upgrade',
  pmm2: 'pmm monitoring eol end of life',
  repository: 'mirror yum apt dnf rpm deb registry docker offline air-gapped airgap helm charts packages',
  psmdb: 'mongo mongodb shard', psmrs: 'mongo mongodb replica', psm: 'mongo mongodb',
  pxc: 'galera mysql cluster', ps: 'mysql percona', mysql: 'replication source replica',
  innodb: 'mysql group replication gr',
  pg: 'postgres postgresql', patroni: 'postgres postgresql ha', repmgr: 'postgres postgresql ha',
  pgstream: 'postgres postgresql streaming replication standby hot standby physical pg_basebackup slot synchronous',
  spock: 'postgres postgresql logical replication',
  proxysql: 'mysql lb load balancer', haproxy: 'lb load balancer',
  pgbouncer: 'postgres postgresql pool pooler connection pooling pgbouncer',
  orchestrator: 'mysql topology failover failure detection recovery',
  pmm: 'monitoring metrics grafana', openbao: 'vault secrets',
  sambaad: 'ldap active directory domain', keycloak: 'sso oidc identity',
  seaweedfs: 's3 object storage', vnc: 'desktop gui ubuntu',
  ceph: 'block storage rbd volumes pvc kubernetes k3d resize grow csi',
  intranet: 'dns gateway core',
  linuxclient: 'client host bare vm jump box test tools centos el7',
  supportsim: 'demo simulation support help desk tickets vector search vectorsearch semantic embeddings ai rag mongot mongo mongodb lab learn',
  pgvectorsim: 'demo simulation support help desk tickets vector search pgvector hnsw semantic embeddings ai rag postgres postgresql patroni lab learn',
  mclusteradmin: 'mongodb admin panel administration mca mclusteradmin gui web ui manage replica set sharding balancer oplog users roles',
  stocksim: 'demo simulation stock market portfolio trading crud report dashboard external mysql postgres mongodb valkey',
}
// menuEntriesFor shapes the library catalog into context-menu entries: one per
// category, flattened to a direct action when the category holds a single item,
// because a submenu with one row in it is a wasted hop. Deliberately no
// recently-used block — the menu is opened at a point on the canvas and closed
// again in one gesture, so a list that reorders itself between openings moves the
// row you were reaching for. The docked library keeps its recents, where the panel
// stays put and the list is worth scanning. `toAction` turns a catalog entry into
// a menu action; kept a parameter so this stays pure and the smoke suite can
// assert the shape without a canvas to click on.
export function menuEntriesFor(groups, toAction) {
  const out = []
  for (const g of groups) {
    if (g.items.length === 1) {
      out.push(toAction(g.items[0]))
      continue
    }
    const items = g.items.map(toAction)
    // A category whose every entry is unavailable is itself unavailable. Opening
    // it to find nothing but greyed rows tells you nothing the closed row could
    // not, and before the Intranet goes on that is *every* category — which would
    // make a first right-click eleven submenus of dead ends. The reason comes from
    // the children when they agree on one, which they do in the cases that matter:
    // "Add an Intranet node first" before anything exists, "Locked while deploying"
    // during a deploy.
    const disabled = items.every((it) => it.disabled)
    const reasons = new Set(items.map((it) => it.help))
    out.push({
      label: g.title,
      items,
      disabled,
      help: disabled
        ? (reasons.size === 1 ? [...reasons][0] : 'Nothing in this category can be added right now')
        : undefined,
    })
  }
  return out
}

// POD_SHELLS — the last hop of the pod console, and the only part of that menu that
// is not read off the cluster. "Auto" is what the node console already does (try
// bash, fall back to sh) and is right for nearly every database image; the explicit
// two are for the containers where it is not — an image whose bash is broken, or one
// where /bin/sh is the shell you actually meant. Mirrors k3dPodShells in
// app/k3dpods.go, which is what validates the choice server-side.
export const POD_SHELLS = [
  { id: 'auto', label: 'Auto (bash, then sh)', help: 'Run bash if the container has it, otherwise /bin/sh. The safest choice, and what the node console does.' },
  { id: 'bash', label: 'bash', help: 'Run bash. The session ends immediately if the container does not ship it.' },
  { id: 'sh', label: '/bin/sh', help: 'Run /bin/sh — busybox or dash in a minimal image. Use it when bash is present but not what you want.' },
]

// POD_CLIENTS — the other kind of last hop. On a database container the thing you
// actually want is that database's own client, already logged in, and the fourth level
// offers it above the shells.
//
// No credential is sent from here, or from the app at all: all four Percona operators
// mount the cluster's users Secret into the pods they create, and the script the server
// runs reads it INSIDE the container (see app/k3dpods.go's k3dPodClients). A row is
// shown only where the pod inventory says that container has a client — the ids are the
// server's own, and it validates them.
export const POD_CLIENTS = [
  { id: 'mysql', label: 'mysql', help: 'Open the mysql client as root, with the root password the operator mounted in this container — nothing to look up, nothing typed. On a proxy container (haproxy, proxysql) it connects through the proxy rather than the database socket, which is a different path and sometimes the broken one.' },
  { id: 'psql', label: 'psql', help: 'Open psql as the postgres superuser. The container runs as postgres, so local peer authentication is the login — there is no password in this at all.' },
  { id: 'mongosh', label: 'mongosh', help: 'Open mongosh as the database admin user, from the users secret the operator mounted in this container, authenticating against admin.' },
]

// podMenuEntries turns the cluster's pod inventory (app/k3dpods.go) into the nested
// menu the pod console is picked from: namespace → pod → container → shell. Four
// levels because that is genuinely the address of a shell in Kubernetes (the fourth
// also carries the database clients — see POD_CLIENTS), and none of the four can be
// assumed — a stack can run two operators in two namespaces, an
// operator names its pods with a generated suffix, and a database pod has sidecars
// you sometimes want instead of the database.
//
// A container that is not running is shown and disabled rather than hidden: "pxc-init
// is waiting" is the answer somebody opening this menu on a broken pod is looking
// for, and an empty submenu is not. `onPick` takes { namespace, name, container,
// shell } — kept a parameter so this stays pure and the smoke suite can assert the
// tree without a cluster to build it from.
export function podMenuEntries(pods, onPick) {
  const byNs = new Map()
  for (const p of pods || []) {
    if (!byNs.has(p.namespace)) byNs.set(p.namespace, [])
    byNs.get(p.namespace).push(p)
  }
  return [...byNs.entries()].map(([namespace, list]) => ({
    label: namespace,
    help: `${list.length} pod${list.length === 1 ? '' : 's'} in ${namespace}`,
    items: list.map((p) => ({
      // The phase rides in the label only when it is not the boring one, so a
      // healthy namespace reads as a list of names.
      label: p.phase && p.phase !== 'Running' ? `${p.name} · ${p.phase}` : p.name,
      help: `${p.name} — ${p.phase || 'unknown phase'}, ${(p.containers || []).length} container${(p.containers || []).length === 1 ? '' : 's'}`,
      empty: 'No containers',
      items: (p.containers || []).map((c) => {
        // The clients the inventory reported for this container, in the server's order.
        // A container it said nothing about gets the shells alone, exactly as before.
        const clients = (c.clients || [])
          .map((id) => POD_CLIENTS.find((cl) => cl.id === id))
          .filter(Boolean)
        const pick = (shell) => () => onPick({ namespace, name: p.name, container: c.name, shell })
        return {
          label: c.init ? `${c.name} · init` : c.name,
          disabled: c.state !== 'running',
          help: c.state === 'running'
            ? clients.length
              ? `Open ${clients.map((cl) => cl.label).join(' or ')}, or a shell, in the ${c.name} container of ${p.name}.`
              : `Open a shell in the ${c.name} container of ${p.name}.`
            : `${c.name} is ${c.state || 'not started yet'} — kubectl exec only reaches a running container.`,
          items: [
            ...clients.map((cl) => ({ label: cl.label, help: cl.help, fn: pick(cl.id) })),
            ...(clients.length ? [{ sep: true }] : []),
            ...POD_SHELLS.map((sh) => ({ label: sh.label, help: sh.help, fn: pick(sh.id) })),
          ],
        }
      }),
    })),
  }))
}

// BuildImageRow is the offer to build a missing node image, under the validation
// error that named it.
//
// It exists because `make images` reports a failed image and carries on rather than
// failing a first run over it, so a stack can be designed against an image nobody has
// built yet. Sending somebody to a terminal in
// a checkout is a poor answer when DBCanvas is already talking to the daemon that
// would do the build — so an admin can do it here, and everyone else is told the
// target that does it.
//
// Progress is polled rather than streamed: the build runs in a container of its own
// (app/extraimages.go) and its output arrives when the step finishes, so there is
// nothing to stream until then. What matters while waiting is that it is still
// going, and how long it has been.
export function BuildImageRow({ id, onBuilt }) {
  const [img, setImg] = useState(null)
  const [err, setErr] = useState('')
  const [asked, setAsked] = useState(false)

  const load = useCallback(async () => {
    try {
      const r = await imageApi.list()
      const found = (r.images || []).find((x) => x.id === id) || null
      setImg(found)
      return found
    } catch (e) {
      setErr(e.message)
      return null
    }
  }, [id])

  useEffect(() => { load() }, [load])

  // While a build is running, poll — and when it stops, re-validate so the error
  // this row sits under goes away by itself.
  const building = !!img?.build?.running
  useEffect(() => {
    if (!building) return undefined
    const t = setInterval(async () => {
      const next = await load()
      if (next && !next.build?.running) {
        clearInterval(t)
        if (next.present && onBuilt) onBuilt()
      }
    }, 2000)
    return () => clearInterval(t)
  }, [building, load, onBuilt])

  if (!img) return null

  const build = img.build
  const start = async () => {
    setErr(''); setAsked(true)
    try {
      await imageApi.build(id)
      await load()
    } catch (e) {
      setErr(e.message)
    }
  }

  return (
    <div className="mt-1 space-y-1">
      {!img.buildable ? (
        <div className="text-xs text-muted">{img.why}</div>
      ) : build?.running ? (
        <div className="flex items-center gap-2 text-xs text-muted">
          <span className="h-3 w-3 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
          Building {img.tag} — this reaches out to npm, GitHub or a Percona repo, so it can take a few minutes.
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" disabled={asked} onClick={start}>
            <Icon.Play size={14} /> Build {img.label}
          </Button>
          <span className="text-xs text-muted">
            On this Docker daemon. The equivalent of <code className="rounded bg-surface2 px-1">make {img.make}</code>.
          </span>
        </div>
      )}
      {build?.error && (
        <div className="space-y-1">
          <div className="text-xs text-danger">Build failed: {build.error}</div>
          {build.log?.length > 0 && (
            <pre className="max-h-40 overflow-auto rounded-lg bg-surface2 p-2 text-[10px] leading-snug text-muted">{build.log.slice(-40).join('\n')}</pre>
          )}
        </div>
      )}
      {err && <div className="text-xs text-danger">{err}</div>}
    </div>
  )
}

// PALETTE_RENAMED maps library labels that have since been renamed to their current label.
// Recents are stored by label, so without it a renamed entry would quietly drop off the list.
export const PALETTE_RENAMED = {
  'PXC Cluster': 'PXC',
  'PS Replication': 'Percona Server Replication',
  'InnoDB / GR': 'Percona Server InnoDB / GR',
  'Streaming Replication': 'PostgreSQL Replication',
  PMM3: 'PMM 3',
  PMM2: 'PMM 2',
  'Ubuntu VNC': 'VNC',
}

export function loadPalettePrefs() {
  try {
    const p = { collapsed: [], recent: [], ...JSON.parse(localStorage.getItem(PALETTE_KEY) || '{}') }
    p.recent = [...new Set((p.recent || []).map((l) => PALETTE_RENAMED[l] || l))]
    return p
  } catch { return { collapsed: [], recent: [] } }
}

// Exported for the browser smoke check, which opens a stack in it — the page-level mount
// never gets this far, and that is where an editor that blanks on open hides.
export function StackEditor({ stackId, focusNodeId = null, templates = [], onTemplatesChanged, onBack }) {
  // In a shared session only the driver's canvas saves. Everyone else's — the host's
  // too, while a guest drives — is a view of the design that reloads when the driver
  // changes it: a stale copy that autosaved would take nodes the driver just added
  // with it (the server tears down whatever a save leaves out).
  const session = useSession()
  const locked = session.active && !session.isDriver
  const lockedRef = useRef(locked)
  lockedRef.current = locked
  const [reloadKey, setReloadKey] = useState(0)
  const [stack, setStack] = useState(null)
  const [error, setError] = useState('')
  const [nodes, setNodesRaw] = useState([])
  const [edges, setEdgesRaw] = useState([])
  const [frames, setFramesRaw] = useState([])
  const [view, setView] = useState({ x: 40, y: 20, z: 1 })
  // The canvas fills the area
  // and the toolbar, the Properties panel and a pill toolbar float over it. barH is the
  // floating toolbar's height — it wraps to two rows in a narrow window — so what floats
  // below it, and the view's starting offset, know where the clear canvas begins.
  const [barH, setBarH] = useState(0)
  // A callback ref, not an effect: the editor renders a loading state before the toolbar
  // exists, and an effect that ran then never saw it (barH stayed 0 and the Properties
  // panel floated over the toolbar's right end).
  const barObs = useRef(null)
  const barRef = useCallback((el) => {
    barObs.current?.disconnect()
    barObs.current = null
    if (!el) return
    setBarH(el.offsetHeight)
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => setBarH(el.offsetHeight))
    ro.observe(el)
    barObs.current = ro
  }, [])
  const topInset = barH ? barH + 24 : 0
  // Once per editor: a view that would start under the floating toolbar is moved down
  // by its height, so the first thing on screen is the design rather than the bar.
  const insetApplied = useRef(false)
  useEffect(() => {
    if (!topInset || insetApplied.current) return
    insetApplied.current = true
    setView((v) => (v.y < topInset ? { ...v, y: v.y + topInset } : v))
  }, [topInset])
  const resetView = () => setView({ x: 40, y: 20 + topInset, z: 1 })
  // While someone else drives, the design is theirs: this canvas only shows it. The
  // save is off (below), and so is every edit — each one goes through these three
  // setters, so a drag, a delete, a menu action or a field in Properties that would
  // change the design is refused here, with a word to say why. Loads and reloads from
  // the server use the raw setters. Pan, zoom and selection are not the design and
  // stay free.
  const designRef = useRef({ nodes: [], edges: [], frames: [] })
  designRef.current = { nodes, edges, frames }

  // Undo / redo of the design. A burst of changes (a drag, a typed name) settles into one step
  // after half a second; a reload, and the canvas re-laying itself for Live, are not steps
  // (histSkip). Nodes, links and clusters are restored; what was deployed is not touched.
  const hist = useRef({ undo: [], redo: [], base: null, timer: null, skip: true })
  const [, setHistTick] = useState(0)
  const histSkip = () => { hist.current.skip = true }
  useEffect(() => {
    const h = hist.current
    const snap = { nodes, edges, frames }
    if (h.skip || !h.base) {
      h.skip = false
      clearTimeout(h.timer)
      h.timer = null
      h.base = snap
      return
    }
    clearTimeout(h.timer)
    h.timer = setTimeout(() => {
      h.timer = null
      const b = h.base
      if (b.nodes === snap.nodes && b.edges === snap.edges && b.frames === snap.frames) return
      h.undo.push(b)
      if (h.undo.length > 100) h.undo.shift()
      h.redo = []
      h.base = snap
      setHistTick((t) => t + 1)
    }, 500)
  }, [nodes, edges, frames])
  const histMove = (from, to) => {
    const h = hist.current
    if (h.timer) { // a step still settling is recorded first, so undo undoes it
      clearTimeout(h.timer)
      h.timer = null
      if (h.base && (h.base.nodes !== designRef.current.nodes || h.base.edges !== designRef.current.edges || h.base.frames !== designRef.current.frames)) {
        h.undo.push(h.base)
        h.redo = []
        h.base = designRef.current
      }
    }
    const stack = h[from]
    if (!stack.length) return
    const snap = stack.pop()
    h[to].push(designRef.current)
    h.skip = true
    setNodesRaw(snap.nodes)
    setEdgesRaw(snap.edges)
    setFramesRaw(snap.frames)
    setSelected((sel) => (sel && sel.kind === 'node' && !snap.nodes.some((n) => n.id === sel.id) ? null : sel))
    setHistTick((t) => t + 1)
  }
  const undo = () => { if (!refuseLocked()) histMove('undo', 'redo') }
  const redo = () => { if (!refuseLocked()) histMove('redo', 'undo') }
  const lockedNotice = useRef(0)
  const guarded = (raw, key) => (v) => {
    if (!lockedRef.current) return raw(v)
    const cur = designRef.current[key]
    const next = typeof v === 'function' ? v(cur) : v
    if (next === cur) return
    if (Date.now() - lockedNotice.current > 3000) {
      lockedNotice.current = Date.now()
      setFlash({ tone: 'err', text: `View only — ${session.controllerName || 'someone else'} has control. Ask for control to change the design.` })
    }
  }
  // refuseLocked stops an edit at its start — before a confirmation dialog offers a
  // delete the setters would then refuse.
  const refuseLocked = () => {
    if (!lockedRef.current) return false
    setFlash({ tone: 'err', text: `View only — ${session.controllerName || 'someone else'} has control. Ask for control to change the design.` })
    return true
  }
  const setNodes = guarded(setNodesRaw, 'nodes')
  const setEdges = guarded(setEdgesRaw, 'edges')
  const setFrames = guarded(setFramesRaw, 'frames')
  // Node palette: docked to the left by default; can be undocked into a floating,
  // resizable panel (drag by its header, resize via the corner handle) and re-docked.
  const [paletteDocked, setPaletteDocked] = useState(true)
  const [palettePos, setPalettePos] = useState({ x: 24, y: 24, w: 210, h: 380 })
  const paletteDockRef = useRef(null)
  const [paletteQuery, setPaletteQuery] = useState('')
  const [collapsed, setCollapsed] = useState(() => loadPalettePrefs().collapsed)
  const [recent, setRecent] = useState(() => loadPalettePrefs().recent)
  const [selected, setSelected] = useState(null)
  // The selected node is part of the stack's address (#stacks/6/<node>), so a link can point at
  // it. Replaced, not pushed: every click is not a step for Back to walk through.
  const selNode = selected?.kind === 'node' ? selected.id : null
  useEffect(() => {
    if (hashPage() !== 'stack-designer' || parseStackSection(hashSection()).stackId !== stackId) return
    const want = pageAddress('stack-designer', stackSection(stackId, selNode))
    if (location.hash !== want) history.replaceState(null, '', want)
  }, [selNode, stackId])
  // Relationship lines: the picker settings (PMM, repository, OpenBao, …) drawn as
  // labelled lines. Off by default — a viewer preference, so it lives in this browser.
  const [showRelations, setShowRelations] = useState(() => { try { return localStorage.getItem(RELATIONS_KEY) === '1' } catch { return false } })
  useEffect(() => { try { localStorage.setItem(RELATIONS_KEY, showRelations ? '1' : '0') } catch { /* */ } }, [showRelations])
  // Live view: every card grows a strip with its role, health and bars, clusters can carry a
  // table, and the selected or pinned cards open their full figures beside them
  // (components/LiveCard.jsx, LiveOverlay.jsx). A viewer preference, like the lines above.
  const [liveOn, setLiveOn] = useState(() => { try { return localStorage.getItem(LIVE_KEY) === '1' } catch { return false } })
  const [liveMs, setLiveMs] = useState(() => { try { const v = Number(localStorage.getItem(LIVE_MS_KEY)); return LIVE_INTERVALS.includes(v) ? v : 5000 } catch { return 5000 } })
  const [liveTables, setLiveTables] = useState(() => { try { return localStorage.getItem(LIVE_TABLES_KEY) === '1' } catch { return false } })
  useEffect(() => { try { localStorage.setItem(LIVE_KEY, liveOn ? '1' : '0'); localStorage.setItem(LIVE_MS_KEY, String(liveMs)); localStorage.setItem(LIVE_TABLES_KEY, liveTables ? '1' : '0') } catch { /* */ } }, [liveOn, liveMs, liveTables])
  const [livePinned, setLivePinned] = useState(() => new Set())
  const [liveDismissed, setLiveDismissed] = useState(null) // the selected card whose details were closed
  const [liveOffsets, setLiveOffsets] = useState({})
  const { live, error: liveError, lbs: liveLbs } = useLiveStates(stackId, liveOn, liveMs)
  // Canvas or Table: the same stack, read as a drawing or down a column. The canvas stays mounted
  // while the table shows (hidden), so its view, selection and listeners are where they were.
  const [layout, setLayout] = useState(() => { try { return localStorage.getItem(LAYOUT_KEY) === 'table' ? 'table' : 'canvas' } catch { return 'canvas' } })
  useEffect(() => { try { localStorage.setItem(LAYOUT_KEY, layout) } catch { /* */ } }, [layout])
  const tableView = layout === 'table'
  const [propsW, setPropsW] = useState(0) // the docked Properties column's width, which the table leaves clear
  // Health: the server watcher's open alerts, timeline and trends (components/StackHistory.jsx).
  const [healthTab, setHealthTab] = useState(null) // null = closed, else the open tab
  const [{ alerts: stackAlerts, rules: alertRules, intervalSec: watchSec }, reloadAlerts] = useStackAlerts(stackId, stack?.status === 'deployed')
  const toggleLive = () => {
    if (!liveOn) { setLiveOffsets({}); setLiveDismissed(null) }
    setLiveOn(!liveOn)
  }
  const togglePin = (id) => setLivePinned((s) => { const n = new Set(s); if (n.has(id)) n.delete(id); else n.add(id); return n })
  // Card sizes follow the Live mode: strips make every card taller, except cluster members while
  // their cluster's table carries the figures instead.
  const memberH = liveOn && !liveTables ? PXC_NODE_H + LIVE_MEMBER_EXTRA : PXC_NODE_H
  const nodeH = liveOn ? NODE_H + LIVE_NODE_EXTRA : NODE_H
  const sizeRef = useRef({ memberH, nodeH })
  sizeRef.current = { memberH, nodeH }
  // A member's height sets its frame's: re-lay every frame when the mode changes it. The raw
  // setters, because this is the viewer's display, not an edit — and a viewer without control in
  // a shared session sees it too.
  const laidMemberH = useRef(memberH)
  useEffect(() => {
    if (laidMemberH.current === memberH) return
    laidMemberH.current = memberH
    let fz = designRef.current.frames
    let nz = designRef.current.nodes
    for (const f of fz) {
      const r = relayout(f.id, fz, nz)
      fz = r.frames
      nz = r.nodes
    }
    histSkip()
    setFramesRaw(fz)
    setNodesRaw(nz)
  }, [memberH]) // eslint-disable-line react-hooks/exhaustive-deps
  // Selecting another card brings its details back after one was closed.
  useEffect(() => { setLiveDismissed(null) }, [selected?.id])
  // The details shown: the selected card (unless closed) and the pinned ones.
  const liveShow = new Set(liveOn ? livePinned : [])
  if (liveOn && selected?.kind === 'node' && selected.id !== liveDismissed) liveShow.add(selected.id)
  // tableMembers is how many rows a frame's Live table has, 0 when it has none.
  const tableMembers = (f) => (liveOn && liveTables && TABLE_FRAMES.has(f.type) ? nodes.filter((n) => n.frameId === f.id).length : 0)
  // A K3D frame's LoadBalancer addresses, listed under it with Live on (LBList) — how many rows.
  const lbCount = (f) => (liveOn && f.type === 'k3d' ? (liveLbs?.[f.id]?.length || 0) : 0)
  const tableBlocks = frames.filter((f) => tableMembers(f) > 0)
    .map((f) => ({ x: f.x, y: f.y + f.h + TABLE_GAP, w: tableWidth(f), h: tableHeight(tableMembers(f)) }))
    .concat(frames.filter((f) => lbCount(f) > 0)
      .map((f) => ({ x: f.x, y: f.y + f.h + TABLE_GAP, w: Math.max(f.w, LB_MIN_W), h: lbHeight(lbCount(f)) })))
  // What Live made overlap: taller cards, tables and address lists run into whatever was placed under them.
  const liveBoxes = liveOn ? footprints(nodes, frames, { node: [NODE_W, nodeH] }, tableMembers, lbCount) : []
  const liveOverlaps = liveOn ? countOverlaps(liveBoxes) : 0
  // runFixLayout pulls overlapping cards, clusters and tables apart (components/LiveCard.jsx
  // fixLayout) and saves the result: an edit of the design, so not while someone else has control.
  function runFixLayout(auto = false) {
    if (auto ? lockedRef.current : refuseLocked()) return
    const moves = fixLayout(liveOn ? liveBoxes : footprints(nodes, frames, { node: [NODE_W, nodeH] }, () => 0))
    const n = Object.keys(moves).length
    if (!n) { if (!auto) setFlash({ tone: 'success', text: 'Nothing overlaps.' }); return }
    const moveOf = (key) => moves[key]
    setFrames((fs) => fs.map((f) => { const m = moveOf(`frame:${f.id}`); return m ? { ...f, x: f.x + m.dx, y: f.y + m.dy } : f }))
    setNodes((ns) => ns.map((nd) => {
      const m = nd.frameId ? moveOf(`frame:${nd.frameId}`) : moveOf(`node:${nd.id}`)
      return m ? { ...nd, x: nd.x + m.dx, y: nd.y + m.dy } : nd
    }))
    setFlash({ tone: 'success', text: `${auto ? 'Live made cards larger: moved' : 'Moved'} ${n} item${n === 1 ? '' : 's'} so nothing overlaps.` })
  }
  const [menu, setMenu] = useState(null)
  const [addMenu, setAddMenu] = useState(null) // right-click on empty canvas: add a node here
  const [connect, setConnect] = useState(null)
  const [replPrompt, setReplPrompt] = useState(null) // member↔member: choose replication direction/type
  const [confirmDel, setConfirmDel] = useState(null) // confirm deleting a deployed node/cluster
  const [switchDlg, setSwitchDlg] = useState(null) // { targetId, target, from, phase, steps, error }
  const [rebuildDlg, setRebuildDlg] = useState(null) // { nodeId, label }
  const [deployPreview, setDeployPreview] = useState(null) // what a redeploy would do, awaiting a yes
  const [driftDlg, setDriftDlg] = useState(null) // node id
  const [usersDlg, setUsersDlg] = useState(null) // node id
  const [drillDlg, setDrillDlg] = useState(null) // node id
  const [activityDlg, setActivityDlg] = useState(null) // { nodeId, focus }
  const [rollingDlg, setRollingDlg] = useState(null) // node id
  // Find on canvas (Ctrl/⌘+F): the query, and which match Enter last went to.
  const [findQ, setFindQ] = useState(null) // null = closed
  const [multi, setMulti] = useState(() => new Set()) // node ids, Shift/Ctrl-clicked
  const [multiBusy, setMultiBusy] = useState('')
  const [findAt, setFindAt] = useState(0)
  const [saveState, setSaveState] = useState('saved') // saved | saving
  // What a redeploy would do, for the Deploy button's label: null until known (and on a stack
  // that was never deployed, where Deploy simply builds everything). Read from the same preview
  // the confirm dialog shows, after each save, so "Up to date" is the server's word, not a guess
  // from the canvas.
  const [pendingChanges, setPendingChanges] = useState(null)
  const [deployments, setDeployments] = useState([])
  const [issues, setIssues] = useState(null) // validate results panel
  // The server's issues for the design as last saved, re-asked quietly after every save
  // (app/issuesubject.go attributes each to its node or frame), so each form shows its own
  // problems as you edit and the canvas marks the items that have errors.
  const [liveIssues, setLiveIssues] = useState([])
  const liveValidateT = useRef(0)
  const quietValidate = useCallback(() => {
    clearTimeout(liveValidateT.current)
    liveValidateT.current = setTimeout(async () => {
      if (!stackRef.current) return
      try {
        const r = await stackApi.validate(stackRef.current.id)
        setLiveIssues(r.issues || [])
      } catch { /* keep the last answer */ }
    }, 800)
  }, [])
  useEffect(() => () => clearTimeout(liveValidateT.current), [])
  const errorSubjects = useMemo(() => new Set(liveIssues.filter((i) => i.level === 'error' && i.subject).map((i) => i.subject)), [liveIssues])
  const { guest } = useAuth()
  const { openBrowser, openInDesktop } = useBrowser()
  const [busy, setBusy] = useState('') // 'validate' | 'deploy' | ''
  const [configNode, setConfigNode] = useState(null) // node whose profile is shown
  const [deployPanel, setDeployPanel] = useState('hidden') // 'open' | 'min' | 'hidden'
  // The designer's own box: the minimized Deployment button is placed in it (its bottom left),
  // so it stays on the canvas and never sits on the dock under the page.
  const [deployHost, setDeployHost] = useState(null)
  const designerRoot = useCallback((el) => { if (el) setDeployHost(el) }, [])
  // The architecture this installation targets. Nodes no longer carry one — an
  // installation builds images for a single DOCKER_PLATFORM — so the canvas cards
  // label them from the catalogue instead of from the design.
  const [platform, setPlatform] = useState('')
  const [fileDrag, setFileDrag] = useState(false) // host files are being dragged over the canvas
  const [dropNode, setDropNode] = useState(null) // node id currently under a file drag
  const [drop, setDrop] = useState(null) // dropped files awaiting a destination choice
  const [xfer, setXfer] = useState(null) // the transfer dialog, once a destination is picked
  // The file managers open in the dock and outlive this canvas (dock/Files.jsx).
  const { openFiles } = useFiles()
  const xferAbort = useRef(null)
  const [flash, setFlash] = useState(null) // transient bottom toast ({ tone, text })
  const [saveTpl, setSaveTpl] = useState(false)   // "Save as template" dialog
  const [moreOpen, setMoreOpen] = useState(false)  // the toolbar's More menu
  const moreRef = useRef(null)
  const moreMenuRef = useRef(null)
  // Closed by Escape or a press anywhere outside it — a document listener rather than a
  // backdrop, because a backdrop inside this window cannot see a click on the top bar or
  // another window. The menu itself is portalled (moreMenuPos), so a press on it counts as
  // inside too. A resize or a scroll moves the button away from it, so those close it.
  useEffect(() => {
    if (!moreOpen) return undefined
    const down = (e) => { if (!moreRef.current?.contains(e.target) && !moreMenuRef.current?.contains(e.target)) setMoreOpen(false) }
    const key = (e) => { if (e.key === 'Escape') setMoreOpen(false) }
    const away = (e) => { if (!moreMenuRef.current?.contains(e.target)) setMoreOpen(false) }
    document.addEventListener('pointerdown', down, true)
    document.addEventListener('keydown', key)
    addEventListener('resize', away)
    document.addEventListener('scroll', away, true)
    return () => {
      document.removeEventListener('pointerdown', down, true); document.removeEventListener('keydown', key)
      removeEventListener('resize', away); document.removeEventListener('scroll', away, true)
    }
  }, [moreOpen])
  const [insertTpl, setInsertTpl] = useState(false) // "Insert template" dialog
  const { openTerminal } = useTerminals()
  const { settings, system } = useSettings() // how the library is offered; the upload ceiling, SSH forwarding, experimental features
  // 'menu' (the default) drops the docked column and adds nodes from the canvas
  // right-click instead. The add menu works in both modes — this only decides
  // whether the Infrastructure Library column is there as well.
  const libraryColumn = settings.nodeLibrary === 'docked'

  const wrapRef = useRef(null)
  const dragRef = useRef(null)
  // With Live on, cards, tables and address lists grow as samples arrive, and grown ones run
  // into whatever was placed under them. When their sizes change (not their positions, so a
  // card somebody is placing stays where they put it) and something overlaps, Fix layout runs
  // by itself, once the sizes have held for a moment and not in the middle of a drag.
  const liveSizes = liveOn ? sizeSignature(liveBoxes) : ''
  const liveSizesSeen = useRef('')
  useEffect(() => {
    if (!liveOn) { liveSizesSeen.current = ''; return undefined }
    if (liveSizes === liveSizesSeen.current) return undefined
    const t = setTimeout(() => {
      if (dragRef.current) return
      liveSizesSeen.current = liveSizes
      if (liveOverlaps > 0) runFixLayout(true)
    }, 800)
    return () => clearTimeout(t)
  }, [liveOn, liveSizes]) // eslint-disable-line react-hooks/exhaustive-deps
  // Where the next node or cluster should land, in canvas coordinates. The add
  // menu sets it to the point that was right-clicked so a node appears under the
  // cursor; the Infrastructure Library leaves it null, and everything falls back
  // to the fixed viewport offset it has always used. Cleared after every add, so
  // one right-click never positions the *next* thing added from somewhere else.
  const dropAt = useRef(null)
  // nodeId -> in-flight/settled promise of that node's SSH tunnel command; see openMenu.
  const sshFwd = useRef({})
  const counter = useRef(0)
  const uid = (p) => `${p}-${Date.now().toString(36)}-${++counter.current}`

  useEffect(() => {
    try { localStorage.setItem(PALETTE_KEY, JSON.stringify({ collapsed, recent })) } catch { /* */ }
  }, [collapsed, recent])

  const refs = useRef({})
  refs.current = { nodes, edges, frames, view }
  const stackRef = useRef(null)
  stackRef.current = stack
  const lastSaved = useRef('')
  // The live issues for the design as it was opened (quietValidate above).
  useEffect(() => { if (stack?.id) quietValidate() }, [stack?.id, quietValidate])

  // load
  useEffect(() => {
    let alive = true
    stackApi.imagesCatalog().then((c) => setPlatform(c.platform || '')).catch(() => { /* the cards fall back */ })
    stackApi.get(stackId).then((s) => {
      if (!alive) return
      setStack(s)
      setDeployments(s.deployments || [])
      const d = s.design || {}
      const ez = d.edges || []
      const vw = d.view || { x: 40, y: 20, z: 1 }
      // Re-lay every frame on load. A design saved before frames were sized to fit
      // their own title carries the old member-derived width, and nothing would
      // recompute it until somebody happened to add or remove a member — so the
      // header would still be clipped on exactly the stacks that already exist.
      // Idempotent for a frame that is already the right size.
      let fz = d.frames || []
      let nz = d.nodes || []
      const deps = {}
      for (const x of s.deployments || []) deps[x.nodeId] = x
      for (const f of fz) {
        const r = relayout(f.id, fz, nz, deps)
        fz = r.frames
        nz = r.nodes
      }
      // A frame that grew can now cover the one next to it, which was placed when it was
      // narrower — two overlapping title bars, which is worse than the clipping this was
      // fixing. So overlapping frames are pushed clear, and their members travel with them
      // (relayout derives member positions from the frame's).
      for (const shift of separateFrames(fz)) {
        const moved = fz.map((f) => (f.id === shift.id ? { ...f, x: f.x + shift.dx } : f))
        const r = relayout(shift.id, moved, nz, deps)
        fz = r.frames
        nz = r.nodes
      }
      histSkip()
      hist.current.undo = []
      hist.current.redo = []
      setNodesRaw(nz)
      setEdgesRaw(ez)
      setFramesRaw(fz)
      setView(vw)
      lastSaved.current = JSON.stringify({ nodes: nz, edges: ez, frames: fz, view: vw })
    }).catch((err) => setError(err.message))
    return () => { alive = false }
  }, [stackId, reloadKey])

  // The driver saved: a follower re-reads the design. And a follower who becomes the
  // driver re-reads it once more before their first save, so it saves what is there.
  useEffect(() => {
    if (!session.active) return undefined
    let t = null
    const on = (e) => {
      const path = e.detail?.path || ''
      if (lockedRef.current && path.startsWith(`/api/stacks/${stackId}`)) {
        clearTimeout(t)
        t = setTimeout(() => setReloadKey((k) => k + 1), 300)
      }
    }
    addEventListener('dbcanvas:invalidate', on)
    return () => { clearTimeout(t); removeEventListener('dbcanvas:invalidate', on) }
  }, [session.active, stackId])
  const wasLocked = useRef(locked)
  useEffect(() => {
    if (wasLocked.current && !locked) setReloadKey((k) => k + 1)
    wasLocked.current = locked
  }, [locked])

  // poll deployment state (does NOT touch the local design while editing)
  const pollDeployments = async () => {
    try {
      const s = await stackApi.get(stackId)
      setDeployments(s.deployments || [])
      setStack((prev) => (prev ? { ...prev, status: s.status } : prev))
    } catch {
      // ignore transient errors
    }
  }
  usePolling(pollDeployments, 3000)
  // Refresh is the same read, now: the node states, never the design, which may
  // hold edits that are not saved yet.
  useRefresh(pollDeployments)

  const depByNode = {}
  for (const d of deployments) depByNode[d.nodeId] = d

  // While a deployment is in progress the node set is frozen: no adding or removing
  // nodes (the server rejects it too). Option/position edits stay live. Cleared once
  // every node finishes provisioning.
  const deploying = busy === 'deploy' || deployments.some((d) => d.state === 'pending' || d.state === 'provisioning')
  const statusChip = stackStatusChip(stack?.status, deploying, deployments, nodes.length)
  const expired = stack?.status === 'expired'

  // A redeploy leaves running and stopped nodes alone (app/deploypreview.go), so on a built stack
  // whose canvas adds, removes and repairs nothing, Deploy does nothing — and said only "Deploy".
  // Counted after every save and every deployment change.
  const depKey = deployments.map((d) => `${d.nodeId}:${d.state}`).join(',')
  // stack is null until the first load — this effect runs before the editor's loading return.
  const stackID = stack?.id
  useEffect(() => {
    if (!stackID || saveState !== 'saved' || deploying || !deployments.length) { if (!deployments.length) setPendingChanges(null); return }
    let alive = true
    stackApi.deployPreview(stackID).then((p) => {
      if (!alive) return
      const n = ['remove', 'create', 'recreate', 'rebuild', 'join'].reduce((t, k) => t + (p[k]?.length || 0), 0)
      setPendingChanges(n + (p.refused?.length ? 1 : 0))
    }).catch(() => { if (alive) setPendingChanges(null) })
    return () => { alive = false }
  }, [stackID, saveState, depKey, deploying]) // eslint-disable-line react-hooks/exhaustive-deps

  // auto-open the deployment console while anything is provisioning, but never
  // override the user's minimized choice.
  useEffect(() => {
    if (deployments.some((d) => d.state === 'pending' || d.state === 'provisioning')) {
      setDeployPanel((p) => (p === 'hidden' ? 'open' : p))
    }
  }, [deployments])

  // A frame's header text changes when it deploys — the design-time description is replaced
  // by the version it is actually running, which is shorter — so the box is re-fitted then.
  // Without this a deployed cluster kept a width sized for a sentence it had stopped showing,
  // which is how a one-node frame ended up half again as wide as its own title.
  useEffect(() => {
    for (const f of frames) {
      const mine = nodes.filter((n) => n.frameId === f.id)
      const want = relayoutFrame(f, mine, frameSubLabel(f, mine, depByNode), sizeRef.current.memberH).frame
      if (want.w !== f.w || want.h !== f.h) {
        const r = relayout(f.id, frames, nodes)
        setFrames(r.frames)
        setNodes(r.nodes)
        return // one frame per pass; the next render picks up the next one
      }
    }
  }, [deployments, frames, nodes]) // eslint-disable-line react-hooks/exhaustive-deps

  // A Kubernetes replication source's database pods have to be reachable from the other
  // cluster, so its expose setting is LoadBalancer — see K3D_SOURCE_EXPOSE. This is the
  // one place that has to hold, because there are four ways to become a source: drawing
  // the link, flipping its direction from the link's own form, deleting the link that
  // made you a replica, and opening a design saved before this rule existed. Writing it
  // once here, rather than at each of those, is why the canvas can no longer disagree
  // with what deploys. Converges in one pass: the patch is skipped when it would change
  // nothing.
  useEffect(() => {
    for (const f of frames) {
      if (f.type !== 'k3d' || f.k3dOperator !== 'pxc') continue
      if (k8sReplRoleOf(f.id, edges, frames) !== 'source') continue
      if ((f.k3dExposePxc || 'clusterip') === K3D_SOURCE_EXPOSE) continue
      patchFrame(f.id, { k3dExposePxc: K3D_SOURCE_EXPOSE })
    }
    // The same for a Percona PostgreSQL operator standby link: the standby dials the source's
    // primary Service from another cluster.
    for (const f of frames) {
      if (f.type !== 'k3d' || f.k3dOperator !== 'pg') continue
      if (k8sReplRoleOf(f.id, edges, frames) !== 'source') continue
      if ((f.k3dExposePg || 'clusterip') === K3D_SOURCE_EXPOSE) continue
      patchFrame(f.id, { k3dExposePg: K3D_SOURCE_EXPOSE })
    }
  }, [edges, frames]) // eslint-disable-line react-hooks/exhaustive-deps

  // debounced autosave — only when the design actually differs from the last
  // saved snapshot (so the 3s status poll never triggers a save).
  useEffect(() => {
    if (!stackRef.current || lockedRef.current) return
    const cur = JSON.stringify({ nodes, edges, frames, view })
    if (cur === lastSaved.current) return
    setSaveState('saving')
    const t = setTimeout(async () => {
      try {
        await stackApi.update(stackRef.current.id, stackRef.current.name, { nodes, edges, frames, view })
        lastSaved.current = cur
        quietValidate()
      } catch { /* keep dirty; will retry on next change */ }
      setSaveState('saved')
    }, 600)
    return () => clearTimeout(t)
  }, [nodes, edges, frames, view, locked])

  // Follow mode: the driver's viewport and selection, published; a follower's, set
  // from what the driver published.
  useEffect(() => { session.publishFollow({ view, selected }) }, [view, selected]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    const f = session.follow
    if (!session.following || f?.page !== 'stack-designer' || f.stackId !== stackId) return
    if (f.view) setView(f.view)
    setSelected(f.selected ?? null)
  }, [session.follow, session.following, stackId])

  const getWorld = useCallback((cx, cy) => {
    const rect = wrapRef.current.getBoundingClientRect()
    return screenToWorld(rect, refs.current.view, cx, cy)
  }, [])

  const relations = useMemo(() => stackRelations(nodes, frames), [nodes, frames])

  // rectOf resolves a connection endpoint id to its rectangle — a free node uses
  // the fixed node size, a PXC cluster frame its own geometry.
  const rectOf = useCallback((id) => {
    const n = refs.current.nodes.find((x) => x.id === id)
    // A cluster member (inside a frame) uses the small member-card geometry; a free
    // node uses the full node size.
    if (n) return n.frameId ? { x: n.x, y: n.y, w: PXC_NODE_W, h: sizeRef.current.memberH } : { x: n.x, y: n.y, w: NODE_W, h: sizeRef.current.nodeH }
    const f = refs.current.frames.find((x) => x.id === id)
    if (f) return { x: f.x, y: f.y, w: f.w, h: f.h }
    return null
  }, [])

  // Endpoints that expose connection ports: free nodes whose type opts in
  // (def.ports), and the cluster frames in CONNECTABLE_FRAMES. Cluster member
  // nodes connect via their frame, not individually.
  function hitPort(world, excludeId) {
    let best = null
    let bestD = SNAP
    const consider = (id, r) => {
      if (id === excludeId) return
      for (const port of PORTS) {
        const d = dist(world, portPoint(r, port))
        if (d < bestD) { bestD = d; best = { id, port } }
      }
    }
    for (const n of refs.current.nodes) {
      if (n.frameId) {
        // PXC and Percona Server replication members expose ports for cross-cluster
        // replication links; other members (ProxySQL, InnoDB) do not.
        if (n.type === 'pxc' || n.type === 'mysql') consider(n.id, { x: n.x, y: n.y, w: PXC_NODE_W, h: sizeRef.current.memberH })
        continue
      }
      if (!NODE_TYPES[n.type]?.ports) continue
      consider(n.id, { x: n.x, y: n.y, w: NODE_W, h: sizeRef.current.nodeH })
    }
    for (const f of refs.current.frames) {
      if (CONNECTABLE_FRAMES.has(f.type)) consider(f.id, { x: f.x, y: f.y, w: f.w, h: f.h })
    }
    return best
  }

  // global pointer move/up
  useEffect(() => {
    function onMove(e) {
      const d = dragRef.current
      if (!d) return
      if (d.kind === 'pan') {
        setView((v) => ({ ...v, x: d.ox + (e.clientX - d.sx), y: d.oy + (e.clientY - d.sy) }))
        return
      }
      if (d.kind === 'palette') {
        // Kept inside the canvas and below the toolbar (which floats over the
        // canvas), so the title bar it is dragged by can never end up out of reach.
        const r = wrapRef.current?.getBoundingClientRect()
        const x = Math.max(0, d.ox + (e.clientX - d.sx)), y = Math.max(d.minY, d.oy + (e.clientY - d.sy))
        setPalettePos((p) => ({ ...p, x: r ? Math.min(x, r.width - 80) : x, y: r ? Math.max(d.minY, Math.min(y, r.height - 40)) : y }))
        return
      }
      const w = getWorld(e.clientX, e.clientY)
      if (d.kind === 'node') {
        setNodes((ns) => ns.map((n) => (n.id === d.id ? { ...n, x: w.x + d.offx, y: w.y + d.offy } : n)))
      } else if (d.kind === 'frame') {
        const nx = w.x + d.offx, ny = w.y + d.offy
        const frame = refs.current.frames.find((f) => f.id === d.id)
        if (frame) {
          // Take the size from the same layout pass as the positions, rather than
          // moving the box and leaving its width behind: a frame renamed to something
          // longer resizes as soon as it is next dragged.
          const mine = refs.current.nodes.filter((n) => n.frameId === d.id)
          const r = relayoutFrame({ ...frame, x: nx, y: ny }, mine, undefined, sizeRef.current.memberH)
          const laid = new Map(r.nodes.map((n) => [n.id, n]))
          setFrames((fs) => fs.map((f) => (f.id === d.id ? r.frame : f)))
          setNodes((ns) => ns.map((n) => laid.get(n.id) || n))
        } else {
          setFrames((fs) => fs.map((f) => (f.id === d.id ? { ...f, x: nx, y: ny } : f)))
        }
      } else if (d.kind === 'connect') {
        const tgt = hitPort(w, d.fromId)
        const src = portPoint(rectOf(d.fromId), d.fromPort)
        const to = tgt ? portPoint(rectOf(tgt.id), tgt.port) : w
        d.lastTarget = tgt
        setConnect({ from: src, to, targetId: tgt?.id ?? null, targetPort: tgt?.port ?? null })
      }
    }
    function onUp() {
      const d = dragRef.current
      if (d?.kind === 'connect') {
        const t = d.lastTarget
        if (t && t.id !== d.fromId) {
          tryConnect({ node: d.fromId, port: d.fromPort }, { node: t.id, port: t.port })
        }
      }
      dragRef.current = null
      setConnect(null)
    }
    addEventListener('pointermove', onMove)
    addEventListener('pointerup', onUp)
    return () => {
      removeEventListener('pointermove', onMove)
      removeEventListener('pointerup', onUp)
    }
  }, [getWorld, rectOf])

  // wheel zoom
  useEffect(() => {
    const el = wrapRef.current
    if (!el) return
    function onWheel(e) {
      e.preventDefault()
      const rect = el.getBoundingClientRect()
      setView((v) => zoomAt(v, e.clientX - rect.left, e.clientY - rect.top, e.deltaY))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
    // Re-run once the canvas actually mounts: StackEditor renders a "Loading…"
    // placeholder while stack is null, so wrapRef.current is null on first mount and
    // the listener would otherwise never attach (breaking wheel zoom).
  }, [stack])

  useEffect(() => {
    if (!flash) return
    const t = setTimeout(() => setFlash(null), 4000)
    return () => clearTimeout(t)
  }, [flash])

  // A drag abandoned outside the window (Escape, or released over another app)
  // never reaches the canvas handlers, so clear the drop affordances globally.
  useEffect(() => {
    const end = () => { setFileDrag(false); setDropNode(null) }
    addEventListener('dragend', end)
    addEventListener('drop', end)
    return () => { removeEventListener('dragend', end); removeEventListener('drop', end) }
  }, [])

  // delete key, and Ctrl/⌘+F for find
  useEffect(() => {
    function onKey(e) {
      const typing = e.target && (e.target.tagName === 'INPUT' || e.target.tagName === 'TEXTAREA' || e.target.tagName === 'SELECT' || e.target.isContentEditable)
      if ((e.metaKey || e.ctrlKey) && !e.altKey && !typing && (e.key === 'z' || e.key === 'Z' || e.key === 'y')) {
        e.preventDefault()
        if (e.key === 'y' || e.shiftKey) redo()
        else undo()
        return
      }
      if ((e.metaKey || e.ctrlKey) && (e.key === 'f' || e.key === 'F') && !e.shiftKey && !e.altKey) {
        if (tableView) return // the table has its own filter, and the browser's find works on it
        e.preventDefault()
        setFindQ((q) => (q == null ? '' : q))
        return
      }
      if (e.key === 'Escape') {
        setMenu(null)
        setAddMenu(null)
        setMulti((m) => (m.size ? new Set() : m))
        setDrop(null)
        // The transfer dialog is not Escape-dismissible: while it runs, closing
        // it would orphan a copy the user can no longer see or cancel; once it
        // has finished, the outcome is the thing they have to acknowledge.
      }
      if (e.key !== 'Delete') return
      const t = e.target
      if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return
      if (selected) { e.preventDefault(); deleteSelected() }
    }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  })

  // interactions
  function startPan(e) {
    if (e.button !== 0) return
    setSelected(null)
    setMenu(null)
    dragRef.current = { kind: 'pan', sx: e.clientX, sy: e.clientY, ox: view.x, oy: view.y }
  }
  // Shift- or Ctrl/⌘-click adds a card to (or takes it out of) a multi-selection, which the bar
  // at the bottom of the canvas acts on; a plain click selects one card as before.
  function toggleMulti(e, id) {
    if (!(e.shiftKey || e.metaKey || e.ctrlKey)) {
      if (multi.size) setMulti(new Set())
      return false
    }
    setMulti((m) => {
      const next = new Set(m)
      if (selected?.kind === 'node' && !next.size && selected.id !== id) next.add(selected.id)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
    return true
  }
  function startNode(e, id) {
    if (e.button !== 0) return
    e.stopPropagation()
    if (toggleMulti(e, id)) return
    setSelected({ kind: 'node', id })
    setMenu(null)
    const w = getWorld(e.clientX, e.clientY)
    const n = nodes.find((x) => x.id === id)
    dragRef.current = { kind: 'node', id, offx: n.x - w.x, offy: n.y - w.y }
  }
  function startFrame(e, id) {
    if (e.button !== 0) return
    e.stopPropagation()
    setSelected({ kind: 'frame', id })
    setMenu(null)
    const w = getWorld(e.clientX, e.clientY)
    const f = frames.find((x) => x.id === id)
    dragRef.current = { kind: 'frame', id, offx: f.x - w.x, offy: f.y - w.y }
  }
  function selectFrameNode(e, id) {
    if (e.button !== 0) return
    e.stopPropagation()
    if (toggleMulti(e, id)) return
    setSelected({ kind: 'node', id })
    setMenu(null)
  }
  function startConnect(e, ownerId, port) {
    if (e.button !== 0) return
    e.stopPropagation()
    setMenu(null)
    const src = portPoint(rectOf(ownerId), port)
    dragRef.current = { kind: 'connect', fromId: ownerId, fromPort: port, lastTarget: null }
    setConnect({ from: src, to: src, targetId: null, targetPort: null })
  }
  // Right-click on empty canvas: offer the whole library, and remember where the
  // pointer was so whatever gets picked lands *there*. Node and frame right-clicks
  // stop propagation before this, so it only ever fires on bare canvas.
  function openAddMenu(e) {
    e.preventDefault()
    openAddMenuAt(e.clientX, e.clientY)
  }
  // openAddMenuAt opens the add-node menu at a screen point, placing the node there —
  // the right-click on the canvas, and the Glass pill toolbar's Add (at the centre).
  function openAddMenuAt(clientX, clientY) {
    const r = wrapRef.current?.getBoundingClientRect()
    if (!r) return
    const v = refs.current.view
    setMenu(null)
    setAddMenu({
      x: clientX,
      y: clientY,
      at: { x: (clientX - r.left - v.x) / v.z, y: (clientY - r.top - v.y) / v.z },
    })
  }
  // Zoom about the canvas's centre, for the Glass pill toolbar's − and +.
  const zoomBy = (dir) => {
    const r = wrapRef.current?.getBoundingClientRect()
    if (!r) return
    setView((v) => zoomAt(v, r.width / 2, r.height / 2, dir > 0 ? -1 : 1))
  }
  function openMenu(e, id) {
    e.preventDefault()
    e.stopPropagation()
    setSelected({ kind: 'node', id })
    setMenu({ x: e.clientX, y: e.clientY, id })
    // Start fetching the tunnel command as the menu opens, so the click that
    // asks for it can reach the clipboard without waiting on a round trip —
    // browsers only honour a clipboard write while the user's gesture is still
    // live. Re-fetched every time: a restart re-assigns the host ports.
    if (system.sshForwarding?.enabled && depByNode[id]?.state === 'running') {
      sshFwd.current[id] = stackApi.nodeSSHForward(stack.id, id).catch((err) => ({ error: err.message }))
    }
  }

  // copyExecCommand puts `docker exec -it <container> bash` on the clipboard and
  // flashes what happened — a menu item that copies silently gives the operator
  // no way to tell a success from a browser that refused the clipboard. A k3s node
  // (k3d names its containers k3d-…) is the rancher/k3s image, busybox with no bash.
  async function copyExecCommand(name) {
    const cmd = `docker exec -it ${name} ${name.startsWith('k3d-') ? 'sh' : 'bash'}`
    setFlash(await copyText(cmd) ? { tone: 'ok', text: `Copied: ${cmd}` } : { tone: 'err', text: `Could not reach the clipboard. Command: ${cmd}` })
  }

  // copyLimaShellCommand is copyExecCommand for a node that runs as a VM: a root shell on its Lima
  // instance (the deployment's container id, dbc-…), with LIMA_HOME pointing limactl at the folder
  // this installation keeps its VMs in.
  async function copyLimaShellCommand(instance) {
    const cmd = limaShellCommand(system.limaHome, instance)
    setFlash(await copyText(cmd) ? { tone: 'ok', text: `Copied: ${cmd}` } : { tone: 'err', text: `Could not reach the clipboard. Command: ${cmd}` })
  }

  // copySSHTunnelCommand hands over the `ssh -L` line that brings this node's
  // published ports to the operator's own machine. It exists because a server
  // install binds those ports to the server's loopback (CONTAINER_BIND_IP), so
  // the browser and the DB client on the operator's laptop cannot reach them.
  // The port list is read from the engine rather than kept in the deployment
  // (host ports are re-assigned on every restart), prefetched by openMenu.
  async function copySSHTunnelCommand(nid) {
    const info = await (sshFwd.current[nid] || stackApi.nodeSSHForward(stack.id, nid).catch((err) => ({ error: err.message })))
    if (info.error) {
      setFlash({ tone: 'err', text: info.error })
      return
    }
    if (!info.enabled) {
      setFlash({ tone: 'err', text: 'SSH forwarding is not configured \u2014 set SSH_FORWARDING_HOST under env: in ~/.dbcanvas/config.yaml, then dbcanvas stop.' })
      return
    }
    if (!info.command) {
      setFlash({ tone: 'err', text: 'This node publishes no host ports, so there is nothing to forward.' })
      return
    }
    setFlash(await copyText(info.command)
      ? { tone: 'ok', text: `Copied: ${info.command}` }
      : { tone: 'err', text: `Could not reach the clipboard. Command: ${info.command}` })
  }

  // --- drag files from the host onto a node -------------------------------
  // Only a *running* node can take a drop: the copy goes through the engine's
  // put-archive on a live container. Everything else (a stopped node, a node
  // that was never deployed, empty canvas) refuses the drag so the cursor says
  // "no" rather than the drop failing after the fact.
  const canDrop = (id) => depByNode[id]?.state === 'running'

  // isFileDrag distinguishes a drag from the desktop from the editor's own
  // pointer drags — dataTransfer.types carries 'Files' only for the former.
  const isFileDrag = (e) => Array.from(e.dataTransfer?.types || []).includes('Files')

  function nodeDragOver(e, id) {
    if (!isFileDrag(e)) return
    if (!fileDrag) setFileDrag(true)
    if (!canDrop(id)) return
    // preventDefault on dragover is what marks an element as a drop target;
    // without it the browser navigates to the file on drop.
    e.preventDefault()
    e.stopPropagation()
    e.dataTransfer.dropEffect = 'copy'
    if (dropNode !== id) setDropNode(id)
  }

  function nodeDragLeave(e, id) {
    // A drag moving over child elements fires leave/enter pairs; only clear when
    // the pointer has actually left the card.
    if (e.currentTarget.contains(e.relatedTarget)) return
    setDropNode((cur) => (cur === id ? null : cur))
  }

  async function nodeDrop(e, id) {
    if (!isFileDrag(e) || !canDrop(id)) return
    e.preventDefault()
    e.stopPropagation()
    setFileDrag(false)
    setDropNode(null)
    const { x, y } = { x: e.clientX, y: e.clientY }
    let files = []
    try {
      files = await collectDroppedFiles(e.dataTransfer)
    } catch (err) {
      setDrop({ id, x, y, phase: 'error', message: `Could not read the dropped items: ${err.message}` })
      return
    }
    if (files.length === 0) {
      setDrop({ id, x, y, phase: 'error', message: 'Nothing to copy — the drop held no files.' })
      return
    }
    // Refuse an over-size drop here rather than after pushing it up the wire.
    // The server enforces the same ceiling (app/nodeupload.go); this only saves
    // the upload, so a stale limit costs a round trip, never correctness.
    const total = files.reduce((n, f) => n + f.file.size, 0)
    const max = system.maxUploadBytes
    if (max > 0 && total > max) {
      setDrop({
        id, x, y, phase: 'error',
        message: `That drop is ${fmtBytes(total)} — over this instance's ${fmtBytes(max)} limit for node uploads. An admin can raise it in Settings.`,
      })
      return
    }
    setDrop({ id, x, y, phase: 'choose', files, total })
  }

  // runUpload hands the drop off to the transfer dialog: the little picker
  // closes, and everything from here is reported in a modal the user has to
  // acknowledge. A copy that can run for minutes needs somewhere to live that
  // an accidental click cannot dismiss.
  async function runUpload(dest) {
    const d = drop
    if (!d?.files) return
    setDrop(null)
    const ctrl = new AbortController()
    xferAbort.current = ctrl
    const base = {
      nodeId: d.id,
      label: nodes.find((n) => n.id === d.id)?.label || 'node',
      dest,
      count: d.files.length,
      total: d.total || 0,
    }
    setXfer({ ...base, phase: 'uploading', sent: 0, wire: 0 })
    try {
      const r = await stackApi.nodeUpload(stack.id, d.id, dest, d.files, {
        signal: ctrl.signal,
        onProgress: (sent, wire) => setXfer((x) => (x && x.phase === 'uploading' ? { ...x, sent, wire } : x)),
        // The bytes are away; the server is now extracting the tar into the
        // container. No percentage exists for that half, and cancelling it
        // would leave the destination half-written — so the dialog switches to
        // an indeterminate state with Cancel withdrawn.
        onSent: () => setXfer((x) => (x && x.phase === 'uploading' ? { ...x, phase: 'extracting' } : x)),
      })
      setXfer((x) => (x ? { ...x, phase: 'done', count: r?.files?.length ?? x.count } : x))
    } catch (err) {
      setXfer((x) => (x ? { ...x, phase: err.aborted ? 'cancelled' : 'error', message: err.message } : x))
    } finally {
      xferAbort.current = null
    }
  }

  function cancelUpload() {
    xferAbort.current?.abort()
  }

  // --- association links (read refs.current so they're correct when called from
  // the captured pointer-up handler) ---
  // endpointKind classifies a connectable endpoint:
  //   'pxc'           — PXC cluster frame (source only)
  //   'proxysql'      — standalone ProxySQL node (1 incoming, many outgoing)
  //   'proxysql-frame'— ProxySQL cluster frame (1 incoming from PXC, no outgoing)
  // Member nodes inside a frame are not linkable (no ports).
  // 'backend' = a PXC or MySQL cluster frame (source only); 'proxysql' = standalone
  // ProxySQL node; 'proxysql-frame' = ProxySQL cluster frame.
  // 'replmember' = a PXC or Percona Server replication member node (a source/replica
  // for a cross-cluster replication link).
  function endpointKind(id) {
    const n = refs.current.nodes.find((x) => x.id === id)
    if (n) {
      if (n.type === 'proxysql' && !n.frameId) return 'proxysql'
      if (n.type === 'haproxy' && !n.frameId) return 'haproxy'
      if (n.type === 'pgbouncer') return 'pgbouncer'
      if ((n.type === 'pxc' || n.type === 'mysql') && n.frameId) return 'replmember'
      if (n.type === 'valkey') return 'valkey'
      if (n.type === 'psm') return 'psm'
      if (n.type === 'supportsim') return 'supportsim'
      if (n.type === 'pgvectorsim') return 'pgvectorsim'
      if (n.type === 'ps' && !n.frameId) return 'ps'
      if (n.type === 'pg' && !n.frameId) return 'pg'
      // Standalone MariaDB and MySQL CE had no kind at all until Stock Market
      // Sim became able to drive them; nothing else links to them yet.
      if (n.type === 'mariadb' && !n.frameId) return 'mariadb'
      if (n.type === 'mysqlce' && !n.frameId) return 'mysqlce'
      if (n.type === 'stocksim') return 'stocksim'
      if (n.type === 'ledgersim') return 'ledgersim'
      if (n.type === 'perfsim') return 'perfsim'
      if (n.type === 'pagerpanic') return 'pagerpanic'
      return null
    }
    const f = refs.current.frames.find((x) => x.id === id)
    if (f) {
      if (f.type === 'pxc' || f.type === 'mysql') return 'backend'
      if (f.type === 'proxysql') return 'proxysql-frame'
      if (f.type === 'patroni') return 'patroni'
      if (f.type === 'repmgr') return 'repmgr'
      if (f.type === 'pgstream') return 'pgstream'
      if (f.type === 'spock') return 'spock'
      if (f.type === 'valkeycluster') return 'valkeycluster'
      if (f.type === 'psmrs') return 'psmrs'
      if (f.type === 'psmdb') return 'psmdb'
      // MySQL-family frames other than PXC/MySQL replication, and the
      // Kubernetes frame. Each keeps its own kind rather than joining
      // 'backend', because only Stock Market Sim accepts them and the rules
      // below have to stay able to tell them apart.
      if (f.type === 'innodb') return 'innodb'
      if (f.type === 'mariadbrepl') return 'mariadbrepl'
      if (f.type === 'mariadbgalera') return 'mariadbgalera'
      if (f.type === 'mysqlcerepl') return 'mysqlcerepl'
      if (f.type === 'mysqlceinnodb') return 'mysqlceinnodb'
      if (f.type === 'k3d') return 'k3d'
      if (f.type === 'kubeadm') return 'kubeadm'
      return null
    }
    return null
  }
  // createFlow adds an association edge between two endpoints, and reports whether it
  // made one. from→to is a storage convention, not a claim about which way traffic
  // runs: the canvas draws these lines without an arrowhead and every resolver that
  // reads them — backendFrameForProxySQL, haproxyClusterFrames, each sim's target
  // lookup — walks them undirected. What the two ends *do* carry is cardinality: a
  // destination may have at most ONE incoming edge (this is what makes "an HAProxy
  // fronts exactly one cluster" and "a simulator drives exactly one target" true),
  // and with opts.singleOutgoing a source may have at most ONE outgoing edge.
  //
  // Both cardinality guards count ASSOCIATION edges only. A replication link is a
  // different relation that happens to share the edge list, and counting it here made
  // the canvas refuse real links: a replication edge is stored source → replica, so a
  // PXC-operator cluster that replicates to another one had already "sent" its one
  // outgoing edge, and a Stock Market Sim node could not be attached to it — while the
  // replica, which only *receives* that edge, accepted the same line. Two clusters in a
  // replication pair, one of them undrivable, for no reason a user could see.
  function createFlow(fromEnd, toEnd, opts = {}) {
    if (associationBlocked(refs.current.edges, fromEnd.node, toEnd.node, opts)) return false
    const id = uid('e')
    setEdges((es) => [...es, { id, from: fromEnd, to: toEnd, type: 'directional' }])
    setSelected({ kind: 'edge', id })
    return true
  }
  // tryConnect applies the association rules to a dropped connection.
  function tryConnect(e1, e2) {
    const k1 = endpointKind(e1.node)
    const k2 = endpointKind(e2.node)
    if (!k1 || !k2) return
    // No second link between the same pair.
    if (refs.current.edges.some((ed) => (ed.from.node === e1.node && ed.to.node === e2.node) || (ed.from.node === e2.node && ed.to.node === e1.node))) return
    const isProxyDest = (k) => k === 'proxysql' || k === 'proxysql-frame'
    // PXC/MySQL backend frame → ProxySQL node/cluster frame (frame is always the
    // source, max 1 outgoing).
    if (k1 === 'backend' && isProxyDest(k2)) return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'backend' && isProxyDest(k1)) return createFlow(e2, e1, { singleOutgoing: true })
    // A PostgreSQL node or cluster → a standalone ProxySQL node (upstream ProxySQL 3 only, which
    // validation checks — app/proxysqlpg.go). Not a ProxySQL cluster frame.
    if (PROXY_PG_KINDS.has(k1) && k2 === 'proxysql') return createFlow(e1, e2, { singleOutgoing: true })
    if (PROXY_PG_KINDS.has(k2) && k1 === 'proxysql') return createFlow(e2, e1, { singleOutgoing: true })
    // Patroni, repmgr, or Spock cluster frame → HAProxy node (frame is the source,
    // max 1 outgoing; HAProxy takes a single incoming via the createFlow dest
    // guard, so a node can front at most one of these three PostgreSQL topologies).
    if (k1 === 'patroni' && k2 === 'haproxy') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'patroni' && k1 === 'haproxy') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'repmgr' && k2 === 'haproxy') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'repmgr' && k1 === 'haproxy') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'pgstream' && k2 === 'haproxy') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'pgstream' && k1 === 'haproxy') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'spock' && k2 === 'haproxy') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'spock' && k1 === 'haproxy') return createFlow(e2, e1, { singleOutgoing: true })
    // PXC or MySQL-replication frame → HAProxy node. HAProxy fronts exactly one
    // cluster (Patroni, PXC, or MySQL replication) — its single incoming (createFlow
    // dest guard) enforces the mutual exclusivity.
    if (k1 === 'backend' && k2 === 'haproxy') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'backend' && k1 === 'haproxy') return createFlow(e2, e1, { singleOutgoing: true })
    // A MySQL Community replication frame takes a ProxySQL node or cluster, or an HAProxy
    // node, like a Percona Server one. It keeps its own kind rather than joining 'backend',
    // because 'backend' also means "its members can replicate across clusters", which
    // MySQL Community members cannot.
    if (k1 === 'mysqlcerepl' && (isProxyDest(k2) || k2 === 'haproxy')) return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'mysqlcerepl' && (isProxyDest(k1) || k1 === 'haproxy')) return createFlow(e2, e1, { singleOutgoing: true })
    // Standalone PostgreSQL node, or a Patroni, repmgr or Spock cluster frame →
    // PgBouncer node. Same shape as the HAProxy rules above — the backend is the
    // source with singleOutgoing, and PgBouncer's single incoming (the createFlow
    // dest guard) is what makes "a pool fronts exactly one backend" true. The 'pg'
    // rule is the one HAProxy has no equivalent of: a pooler in front of a single
    // server is the most ordinary PgBouncer deployment there is, while a load
    // balancer in front of one server balances nothing.
    if (k1 === 'pg' && k2 === 'pgbouncer') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'pg' && k1 === 'pgbouncer') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'patroni' && k2 === 'pgbouncer') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'patroni' && k1 === 'pgbouncer') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'repmgr' && k2 === 'pgbouncer') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'repmgr' && k1 === 'pgbouncer') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'pgstream' && k2 === 'pgbouncer') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'pgstream' && k1 === 'pgbouncer') return createFlow(e2, e1, { singleOutgoing: true })
    if (k1 === 'spock' && k2 === 'pgbouncer') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'spock' && k1 === 'pgbouncer') return createFlow(e2, e1, { singleOutgoing: true })
    // A standalone PS MongoDB node, a PSMDB replica-set or sharded-cluster frame, or a
    // K3D frame → Support Sim (its operator is checked by validation: it must be the
    // MongoDB one). A Support Sim node links to exactly one target, single incoming.
    if (['psm', 'psmrs', 'psmdb', 'k3d'].includes(k1) && k2 === 'supportsim') return createFlow(e1, e2, { singleOutgoing: true })
    if (['psm', 'psmrs', 'psmdb', 'k3d'].includes(k2) && k1 === 'supportsim') return createFlow(e2, e1, { singleOutgoing: true })
    // Any PostgreSQL target → pgvector Support Sim: a pg node, a Patroni/repmgr/Spock
    // frame, an HAProxy or PgBouncer node fronting one, or a K3D
    // frame (validation checks that it runs a PostgreSQL operator, and that an HAProxy
    // fronts PostgreSQL rather than MySQL).
    if (PGV_LINKABLE_KINDS.has(k1) && k2 === 'pgvectorsim') return createFlow(e1, e2, { singleOutgoing: true })
    if (PGV_LINKABLE_KINDS.has(k2) && k1 === 'pgvectorsim') return createFlow(e2, e1, { singleOutgoing: true })
    // Any database → Stock Market Sim node. This is the one sim that is not
    // tied to an engine, so its rule is a table rather than a pair of lines per
    // type; SS_LINKABLE_KINDS mirrors stockSimStandaloneTargets and
    // stockSimFrameTargets in app/stocksim.go. singleOutgoing is what enforces
    // "one Stock Market Sim node drives exactly one database" — four separate
    // applications means four nodes, each with its own line and its own
    // dashboard. A node set to a manual connection needs no line at all and
    // simply never uses this rule.
    if (SS_LINKABLE_KINDS.has(k1) && k2 === 'stocksim') return createFlow(e1, e2, { singleOutgoing: true })
    if (SS_LINKABLE_KINDS.has(k2) && k1 === 'stocksim') return createFlow(e2, e1, { singleOutgoing: true })
    // Ledger Sim links the same way over the JDBC subset of those kinds — one
    // node drives exactly one database, for the same reason.
    if (LS_LINKABLE_KINDS.has(k1) && k2 === 'ledgersim') return createFlow(e1, e2, { singleOutgoing: true })
    if (LS_LINKABLE_KINDS.has(k2) && k1 === 'ledgersim') return createFlow(e2, e1, { singleOutgoing: true })
    // Performance Sim stresses one MySQL-family server or cluster, directly or
    // through the router in front of it; PS_LINKABLE_KINDS mirrors perfSimTargets.
    if (PS_LINKABLE_KINDS.has(k1) && k2 === 'perfsim') return createFlow(e1, e2, { singleOutgoing: true })
    if (PS_LINKABLE_KINDS.has(k2) && k1 === 'perfsim') return createFlow(e2, e1, { singleOutgoing: true })
    // Pager Panic plays against one Kubeadm Cluster (frame → game).
    if (k1 === 'kubeadm' && k2 === 'pagerpanic') return createFlow(e1, e2, { singleOutgoing: true })
    if (k2 === 'kubeadm' && k1 === 'pagerpanic') return createFlow(e2, e1, { singleOutgoing: true })
    // ProxySQL node ↔ ProxySQL node: a chained proxy. This used to open a modal
    // asking which way SQL traffic flows, but the answer was never read — the
    // backend BFSs the association graph undirected precisely so a ProxySQL behind
    // another ProxySQL still resolves the upstream backend — and the single-incoming
    // guard could disable the true answer, leaving only the backwards one enabled.
    // So just link them, taking whichever orientation the cardinality allows.
    if (k1 === 'proxysql' && k2 === 'proxysql') {
      if (!createFlow(e1, e2)) createFlow(e2, e1)
      return
    }
    // Cluster member ↔ cluster member (PXC/Percona Server, different frames): a
    // cross-cluster replication link. Ask for async direction or bidirectional.
    if (k1 === 'replmember' && k2 === 'replmember') {
      const n1 = refs.current.nodes.find((x) => x.id === e1.node)
      const n2 = refs.current.nodes.find((x) => x.id === e2.node)
      if (!n1 || !n2 || n1.frameId === n2.frameId) return // same cluster — already replicating
      setReplPrompt({ e1, e2 })
      return
    }
    // Patroni frame ↔ Patroni frame: one becomes a standby cluster of the other. Drawn frame to
    // frame because a standby follows a whole cluster, not one member. Async only: a standby
    // takes no writes, so there is no other way round.
    if (k1 === 'patroni' && k2 === 'patroni') {
      const f1 = refs.current.frames.find((x) => x.id === e1.node)
      const f2 = refs.current.frames.find((x) => x.id === e2.node)
      if (!patroniStandbyLinkable(f1, f2)) return
      if (refs.current.edges.some((ed) => isReplEdge(ed) && [ed.from.node, ed.to.node].includes(f1.id) && [ed.from.node, ed.to.node].includes(f2.id))) return
      setReplPrompt({ e1, e2, kind: 'patroni' })
      return
    }
    // Kubernetes frame ↔ Kubernetes frame, both running the PXC operator: a
    // cross-cluster replication link between two operator-managed clusters. This is
    // the one frame↔frame connection there is, and it has to be one: a Kubernetes
    // cluster's identity on the canvas is its frame — its member nodes are k3s
    // servers, not database servers, so there is nothing else to draw between.
    // Only async is offered. The operator holds a cluster carrying an inbound
    // channel read-only, so replicating both ways would leave nowhere to write.
    if (k1 === 'k3d' && k2 === 'k3d') {
      const f1 = refs.current.frames.find((x) => x.id === e1.node)
      const f2 = refs.current.frames.find((x) => x.id === e2.node)
      if (!k8sReplLinkable(f1, f2)) return
      setReplPrompt({ e1, e2, kind: k8sPGStandbyPair(f1, f2) ? 'k8s-pg' : 'k8s' })
      return
    }
    // Everything else (the remaining frame↔frame pairs, ProxySQL cluster frame as
    // source, node↔cluster frame, self) is not allowed.
  }
  // createReplEdge adds a cross-cluster replication link. mode "async" → From is the
  // source, To the replica (arrow at the replica). mode "bidir" → both replicate
  // from each other (double-headed). One link per node pair (tryConnect rejects a
  // second); change direction/type later from the link's Properties panel.
  function createReplEdge(fromEnd, toEnd, mode) {
    const id = uid('e')
    setEdges((es) => [...es, { id, from: fromEnd, to: toEnd, type: mode }])
    setSelected({ kind: 'edge', id })
  }

  // mutations
  const patchNode = (id, patch) => setNodes((ns) => ns.map((n) => (n.id === id ? { ...n, ...patch } : n)))
  // patchFrame re-lays the frame afterwards because a frame's width now depends on its
  // own header text (frameHeaderW): renaming a cluster, or switching the operator its
  // description names, changes how much room the title needs. The layout is idempotent,
  // so a patch that changes neither is a no-op on the geometry.
  const patchFrame = (id, patch) => {
    const fs = refs.current.frames.map((f) => (f.id === id ? { ...f, ...patch } : f))
    const r = relayout(id, fs, refs.current.nodes)
    setFrames(r.frames)
    setNodes(r.nodes)
  }
  const patchEdge = (id, patch) => setEdges((es) => es.map((e) => (e.id === id ? { ...e, ...patch } : e)))
  // askDelete opens the confirmation modal (used before destroying a *deployed*
  // node/cluster, whose containers + volumes get torn down in real time).
  function askDelete(kind, label, onConfirm, count) {
    if (refuseLocked()) return // every "delete this deployed thing?" dialog comes through here
    setConfirmDel({ kind, label, count, onConfirm })
  }
  function deleteNode(id) {
    if (deploying || refuseLocked()) return
    const node = nodes.find((n) => n.id === id)
    // PS MongoDB sharded-cluster topology is fixed: members can't be removed
    // individually (delete the whole frame to remove the cluster).
    if (node?.type === 'psmdb') return
    // A deployed node has live containers/volumes — confirm before deleting.
    if (depByNode[id]) { askDelete('node', node?.label || 'node', () => doDeleteNode(id)); return }
    doDeleteNode(id)
  }
  function doDeleteNode(id) {
    // A PXC member belongs to a frame: re-lay the frame after removing it (and
    // drop the frame entirely if it was the last node), so the menu/manager
    // delete behaves like the frame's own remove control.
    const node = nodes.find((n) => n.id === id)
    if (node?.frameId) {
      const siblings = nodes.filter((n) => n.frameId === node.frameId)
      if (siblings.length <= 1) { doDeleteFrame(node.frameId); return }
      const r = relayout(node.frameId, frames, nodes.filter((n) => n.id !== id))
      setFrames(r.frames)
      setNodes(r.nodes)
      // Drop any replication links attached to the removed member.
      setEdges((es) => es.filter((e) => e.from.node !== id && e.to.node !== id))
      setSelected((s) => (s?.kind === 'node' && s.id === id ? { kind: 'frame', id: node.frameId } : s))
      return
    }
    setNodes((ns) => ns.filter((n) => n.id !== id))
    setEdges((es) => es.filter((e) => e.from.node !== id && e.to.node !== id))
    setSelected((s) => (s?.kind === 'node' && s.id === id ? null : s))
  }
  function deleteEdge(id) {
    setEdges((es) => es.filter((e) => e.id !== id))
    setSelected((s) => (s?.kind === 'edge' && s.id === id ? null : s))
  }
  function deleteFrame(id) {
    if (deploying || refuseLocked()) return
    // Confirm when the cluster has deployed members (their containers + volumes go).
    const deployedMembers = nodes.filter((n) => n.frameId === id && depByNode[n.id]).length
    if (deployedMembers > 0) {
      const label = frames.find((f) => f.id === id)?.label || 'cluster'
      askDelete('frame', label, () => doDeleteFrame(id), deployedMembers)
      return
    }
    doDeleteFrame(id)
  }
  function doDeleteFrame(id) {
    const memberIds = new Set(nodes.filter((n) => n.frameId === id).map((n) => n.id))
    setNodes((ns) => ns.filter((n) => n.frameId !== id))
    setFrames((fs) => fs.filter((f) => f.id !== id))
    // Drop any association lines attached to the frame (or its member nodes).
    setEdges((es) => es.filter((e) => e.from.node !== id && e.to.node !== id && !memberIds.has(e.from.node) && !memberIds.has(e.to.node)))
    setSelected((s) => (s && (s.id === id) ? null : s))
  }
  function deleteSelected() {
    if (refuseLocked()) return
    if (selected?.kind === 'node') deleteNode(selected.id)
    else if (selected?.kind === 'edge') deleteEdge(selected.id)
    else if (selected?.kind === 'frame') deleteFrame(selected.id)
  }

  // --- PXC cluster frame operations ---
  // Re-lay a frame's member nodes (positions derive from the frame geometry).
  // deps is the deployment map to size the header against; it defaults to the one this
  // render is holding. The load effect passes its own, because the deployments it just
  // fetched are not in this closure yet — and a frame laid out without them is sized for
  // the design-time description rather than the version it is actually running.
  function relayout(frameId, framesArr, nodesArr, deps = depByNode) {
    const frame = framesArr.find((f) => f.id === frameId)
    if (!frame) return { frames: framesArr, nodes: nodesArr }
    const mine = nodesArr.filter((n) => n.frameId === frameId)
    const others = nodesArr.filter((n) => n.frameId !== frameId)
    const r = relayoutFrame(frame, mine, frameSubLabel(frame, mine, deps), sizeRef.current.memberH)
    return {
      frames: framesArr.map((f) => (f.id === frameId ? r.frame : f)),
      nodes: [...others, ...r.nodes],
    }
  }
  function addPXCCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'pxc', label: nextClusterName(frames), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', pxcMajor: '8.0', pxcVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false, gtid: true,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      enableVault: false, openbaoNodeId: '',
    }
    const used = new Set(nodes.filter((n) => n.type === 'pxc').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextPXCName(used)
      used.add(name)
      newNodes.push({ id: uid('pxc'), type: 'pxc', label: name, frameId: fid, role: 'regular', exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function addPXCNode(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'pxc').map((n) => n.label))
    const name = nextPXCName(used)
    const newNode = { id: uid('pxc'), type: 'pxc', label: name, frameId, role: 'regular', exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
    const r = relayout(frameId, frames, [...nodes, newNode])
    setFrames(r.frames)
    setNodes(r.nodes)
  }
  function newProxySQLMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'proxysql').map((n) => n.label))
    return { id: uid('proxysql'), type: 'proxysql', label: nextMemberName(used, 'proxysql'), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  function addProxySQLCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'proxysql', label: nextNamedCluster(frames, 'proxysql-cluster'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', proxysqlMajor: '2', proxysqlVersion: '',
      mode: 'singlewrite', pmmNodeId: '', useProxy: false,
    }
    const used = new Set(nodes.filter((n) => n.type === 'proxysql').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'proxysql')
      used.add(name)
      newNodes.push({ id: uid('proxysql'), type: 'proxysql', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newMySQLMember(frameId, role) {
    const used = new Set(nodes.filter((n) => n.type === 'mysql').map((n) => n.label))
    return { id: uid('mysql'), type: 'mysql', label: nextMemberName(used, 'mysql'), frameId, role: role || 'secondary', exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  function addMySQLCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'mysql', label: nextNamedCluster(frames, 'psrepl'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', psMajor: '8.0', psVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false, gtid: true, replMode: 'async',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      enableVault: false, openbaoNodeId: '',
    }
    const used = new Set(nodes.filter((n) => n.type === 'mysql').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'mysql')
      used.add(name)
      newNodes.push({ id: uid('mysql'), type: 'mysql', label: name, frameId: fid, role: i === 0 ? 'primary' : 'secondary', exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newInnoDBMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'innodb').map((n) => n.label))
    return { id: uid('innodb'), type: 'innodb', label: nextMemberName(used, 'innodb'), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  function addInnoDBCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'innodb', label: nextNamedCluster(frames, 'innodb'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', pdpsRepo: '', replMode: 'innodbcluster',
      rootPassword: '', pmmNodeId: '', useProxy: false, mysqlRouter: true,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'innodb').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'innodb')
      used.add(name)
      newNodes.push({ id: uid('innodb'), type: 'innodb', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // The four upstream cluster kinds share one shape — a frame carrying the version
  // and options, plus N member nodes of the same type — so one builder serves them
  // all. Only the defaults and the member count differ.
  function addUpstreamCluster(type, prefix, count, frameDefaults, withRoles) {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type, label: nextNamedCluster(frames, prefix), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
      ...frameDefaults,
    }
    const used = new Set(nodes.filter((n) => n.type === type).map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < count; i++) {
      const name = nextMemberName(used, prefix)
      used.add(name)
      const node = { id: uid(prefix), type, label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
      // Galera and Group Replication are multi-master: no member is "the primary",
      // and the seed is chosen positionally by the provisioner.
      if (withRoles) node.role = i === 0 ? 'primary' : 'secondary'
      newNodes.push(node)
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // newUpstreamMember adds one member to an existing MariaDB / MySQL Community
  // frame. Without this the generic fallback in addFrameMember would create a
  // `pxc` node inside, say, a MariaDB frame — the member type must match the
  // frame's, because the provisioner selects members by n.Type == frame.Type.
  function newUpstreamMember(frameId, type) {
    const prefix = UPSTREAM_FRAME_PREFIX[type]
    const used = new Set(nodes.filter((n) => n.type === type).map((n) => n.label))
    const node = { id: uid(prefix), type, label: nextMemberName(used, prefix), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
    // Replication frames keep exactly one primary, so an added member is a
    // secondary. Galera and Group Replication members carry no role at all.
    if (REPL_FRAME_TYPES.has(type)) node.role = 'secondary'
    return node
  }
  const addMariaDBCluster = () => addUpstreamCluster('mariadbrepl', UPSTREAM_FRAME_PREFIX['mariadbrepl'], 3,
    { mariadbMajor: '11.4', mariadbVersion: '', gtid: true, replMode: 'async' }, true)
  const addMariaDBGaleraCluster = () => addUpstreamCluster('mariadbgalera', UPSTREAM_FRAME_PREFIX['mariadbgalera'], 3,
    { mariadbMajor: '11.4', mariadbVersion: '' }, false)
  const addMySQLCECluster = () => addUpstreamCluster('mysqlcerepl', UPSTREAM_FRAME_PREFIX['mysqlcerepl'], 3,
    { mysqlceMajor: '8.4', mysqlceVersion: '', gtid: true, replMode: 'async' }, true)
  const addMySQLCEInnoDBCluster = () => addUpstreamCluster('mysqlceinnodb', UPSTREAM_FRAME_PREFIX['mysqlceinnodb'], 3,
    { mysqlceMajor: '8.4', mysqlceVersion: '', replMode: 'innodbcluster', mysqlRouter: true }, false)

  // A K3D cluster's members are the k3s nodes k3d creates: the first is the server, the rest
  // agents. Default 1 node (a k3s cluster is perfectly happy single-node), resizable to 3.
  function newK3DMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'k3d').map((n) => n.label))
    return { id: uid('k3s'), type: 'k3d', label: nextMemberName(used, 'k3s'), frameId, x: 0, y: 0 }
  }
  function addK3DCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'k3d', label: nextNamedCluster(frames, 'k3d'), x: fx, y: fy, w: 0, h: 0,
      k3dNodes: 1, k3dCpus: 4, k3dMemoryGb: 8, k3dK3sVersion: '',
      k3dOperator: '', k3dOperatorVer: '', k3dCertManagerVer: '', k3dNamespace: 'default',
      k3dProxy: 'haproxy', k3dExposePxc: 'clusterip', k3dExposeHaproxy: 'loadbalancer', k3dExposeProxysql: 'loadbalancer',
      k3dSharding: false, k3dExposeReplset: 'clusterip', k3dExposeMongos: 'loadbalancer',
      k3dExposePg: 'clusterip', k3dExposePgbouncer: 'loadbalancer',
      k3dPgoInstances: 2, k3dPgoStorageGb: 1, k3dPgoVersion: '',
      k3dPgLogicalReplicas: 0, k3dPgLogicalStorageGb: 1, k3dPgLogicalBootstrap: 'pgbackrest',
      k3dPgLogicalDatabases: '',
      k3dPgNoLogCollector: false, k3dPgTde: false, k3dPgTdeWal: false, openbaoNodeId: '',
      k3dVaultEncryption: false,
      k3dClusterType: 'group-replication', k3dExposeMysql: 'clusterip', k3dExposeRouter: 'loadbalancer',
      k3dPmmTokenTtlValue: 365, k3dPmmTokenTtlUnit: 'days',
      k3dDebug: false, k3dDebugPort: 40000, k3dDebugNoPublish: false,
      pmmNodeId: '', seaweedfsNodeId: '',
    }
    const r = relayout(fid, [...frames, frame], [...nodes, newK3DMember(fid)])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // A Kubeadm cluster's members are Ubuntu nodes: the first by label is the control plane, the
  // rest workers. Default 3 (a control plane and two workers — what Pager Panic needs, and
  // enough for a drain to have somewhere to go), resizable 1–4.
  function newKubeadmMember(frameId, list = nodes) {
    const used = new Set(list.filter((n) => n.type === 'kubeadm').map((n) => n.label))
    return { id: uid('kube'), type: 'kubeadm', label: nextMemberName(used, 'kube'), frameId, x: 0, y: 0 }
  }
  function addKubeadmCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'kubeadm', label: nextNamedCluster(frames, 'kubeadm'), x: fx, y: fy, w: 0, h: 0,
      kubeadmVersion: '', kubeadmStage: '', kubeadmCni: '',
    }
    const members = []
    for (let i = 0; i < 3; i++) members.push(newKubeadmMember(fid, [...nodes, ...members]))
    const r = relayout(fid, [...frames, frame], [...nodes, ...members])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // psmdbMembers builds the member nodes for a PS MongoDB sharded cluster of the
  // given setup, always 1 mongos + 3 shards + a config-server RS:
  //   standard → 3-node config RS + 3 shards × 3-node RS (13 nodes)
  //   minimum  → 1 config server + 3 single-node shard RS    (5 nodes)
  // Member labels: mongos (role mongos), cfgNN (role config), sNrM (role shard).
  // Labels become DNS hostnames and must be unique stack-wide, so a second sharded frame
  // takes a "-2" suffix (mongos-2, cfg1-2, s0r1-2, …) — the lowest suffix that clears every
  // label already used by psmdb members outside this frame. `others` = the nodes the new
  // members will join (excludes the frame's own members when rebuilding).
  function psmdbMembers(fid, setup, others) {
    const rs = setup === 'minimum' ? 1 : 3
    const cfgN = setup === 'minimum' ? 1 : 3
    const base = ['mongos']
    for (let i = 0; i < cfgN; i++) base.push(`cfg${i + 1}`)
    for (let s = 0; s < 3; s++) {
      for (let r = 0; r < rs; r++) base.push(`s${s}r${r + 1}`)
    }
    const used = new Set(others.filter((x) => x.type === 'psmdb' && x.frameId !== fid).map((x) => x.label))
    let suffix = ''
    for (let i = 2; base.some((b) => used.has(`${b}${suffix}`)); i++) suffix = `-${i}`

    const mk = (label, role, shard, slot) => {
      const nd = { id: uid('psmdb'), type: 'psmdb', label: `${label}${suffix}`, frameId: fid, role, _slot: slot, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
      if (shard !== undefined) nd.shard = shard
      return nd
    }
    const out = []
    out.push(mk('mongos', 'mongos', undefined, 0)) // the "mongosh" node
    for (let i = 0; i < cfgN; i++) out.push(mk(`cfg${i + 1}`, 'config', undefined, i)) // config RS
    for (let s = 0; s < 3; s++) {
      for (let r = 0; r < rs; r++) out.push(mk(`s${s}r${r + 1}`, 'shard', s, r)) // shard RS
    }
    return out
  }
  // addMongoDBCluster builds a PS MongoDB sharded cluster frame. Topology is fixed
  // per setup (no add/remove); the setup can be switched in the frame form before
  // deploy.
  function addMongoDBCluster(setup = 'standard', dist = '') {
    if (!nodes.some((n) => n.type === 'intranet')) return
    setup = setup === 'minimum' ? 'minimum' : 'standard'
    dist = typeof dist === 'string' ? dist : ''
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'psmdb', label: nextNamedCluster(frames, distNamePrefix('frame_psmdb', dist, 'psmdb')), x: fx, y: fy, w: 0, h: 0,
      ...(dist ? { distribution: dist } : {}),
      os: 'oraclelinux', osVersion: '9', psmdbMajor: '8.0', psmdbVersion: '',
      psmdbSetup: setup, rootPassword: '', pmmNodeId: '', useProxy: false,
      enablePBM: false, seaweedfsNodeId: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...psmdbMembers(fid, setup, nodes)])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // rebuildMongoCluster swaps a PS MongoDB frame's members for a different setup
  // (standard ↔ minimum). Only allowed before deploy; replication links never
  // attach to psmdb members, so none need pruning.
  function rebuildMongoCluster(frameId, setup) {
    const frame = frames.find((f) => f.id === frameId)
    if (!frame || frame.type !== 'psmdb') return
    const others = nodes.filter((n) => n.frameId !== frameId)
    const r = relayout(frameId, frames.map((f) => (f.id === frameId ? { ...f, psmdbSetup: setup } : f)), [...others, ...psmdbMembers(frameId, setup, others)])
    setFrames(r.frames)
    setNodes(r.nodes)
  }
  // memberPrefix names a new member after its frame's distribution (mdbrs01 in an MDB
  // replica set): a member's label is its host name.
  function memberPrefix(frameId, type) {
    const f = frames.find((x) => x.id === frameId)
    return distNamePrefix(type, f?.distribution || '', type)
  }
  function newPSMRSMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'psmrs').map((n) => n.label))
    return { id: uid('psmrs'), type: 'psmrs', label: nextMemberName(used, memberPrefix(frameId, 'psmrs')), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addMongoRSCluster builds a PS MongoDB replica-set frame with 3 members
  // (resizable 1–9). Members all run mongod in one replica set; an admin user is
  // created on the elected primary.
  function addMongoRSCluster(dist = '') {
    if (!nodes.some((n) => n.type === 'intranet')) return
    dist = typeof dist === 'string' ? dist : ''
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'psmrs', label: nextNamedCluster(frames, distNamePrefix('frame_psmrs', dist, 'psmrs')), x: fx, y: fy, w: 0, h: 0,
      ...(dist ? { distribution: dist } : {}),
      os: 'oraclelinux', osVersion: '9', psmdbMajor: '8.0', psmdbVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      enablePBM: false, seaweedfsNodeId: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'psmrs').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, distNamePrefix('psmrs', dist, 'psmrs'))
      used.add(name)
      newNodes.push({ id: uid('psmrs'), type: 'psmrs', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newPatroniMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'patroni').map((n) => n.label))
    return { id: uid('patroni'), type: 'patroni', label: nextMemberName(used, memberPrefix(frameId, 'patroni')), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addPatroniCluster builds a Patroni PostgreSQL cluster frame with 3 members
  // (resizable 3–7). Each member co-locates PostgreSQL + Patroni + an etcd member;
  // one node is elected leader and the rest stream as replicas.
  function addPatroniCluster(dist = '') {
    if (!nodes.some((n) => n.type === 'intranet')) return
    dist = typeof dist === 'string' ? dist : ''
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'patroni', label: nextNamedCluster(frames, distNamePrefix('frame_patroni', dist, 'patroni-cluster')), x: fx, y: fy, w: 0, h: 0,
      ...(dist ? { distribution: dist } : {}),
      os: 'oraclelinux', osVersion: '9', pgMajor: '16', pgVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      usePgBackRest: false, seaweedfsNodeId: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'patroni').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, distNamePrefix('patroni', dist, 'patroni'))
      used.add(name)
      newNodes.push({ id: uid('patroni'), type: 'patroni', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newRepmgrMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'repmgr').map((n) => n.label))
    return { id: uid('repmgr'), type: 'repmgr', label: nextMemberName(used, 'repmgr'), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addRepmgrCluster builds a repmgr PostgreSQL cluster frame with 3 members
  // (resizable 3–7). Streaming replication managed by repmgr; repmgrd does failover.
  function addRepmgrCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'repmgr', label: nextNamedCluster(frames, 'repmgr-cluster'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', pgMajor: '16', pgVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false,
      useBarman: false, usePgBackRest: false, seaweedfsNodeId: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'repmgr').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'repmgr')
      used.add(name)
      newNodes.push({ id: uid('repmgr'), type: 'repmgr', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newPGStreamMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'pgstream').map((n) => n.label))
    return { id: uid('pgstream'), type: 'pgstream', label: nextMemberName(used, memberPrefix(frameId, 'pgstream')), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addPGStreamCluster builds a streaming replication frame: a primary and two hot standbys
  // (resizable 2–9), PostgreSQL's own physical replication with no failover manager.
  function addPGStreamCluster(dist = '') {
    if (!nodes.some((n) => n.type === 'intranet')) return
    dist = typeof dist === 'string' ? dist : ''
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'pgstream', label: nextNamedCluster(frames, distNamePrefix('frame_pgstream', dist, 'pg-stream')), x: fx, y: fy, w: 0, h: 0,
      ...(dist ? { distribution: dist } : {}),
      os: 'oraclelinux', osVersion: '9', pgMajor: '17', pgVersion: '',
      pmmNodeId: '', useProxy: false,
      pgSyncStandbys: 0, pgSyncCommit: '', pgNoSlots: false,
      usePgBackRest: false, seaweedfsNodeId: '', seaweedfsBucket: '',
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'pgstream').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, distNamePrefix('pgstream', dist, 'pgstream'))
      used.add(name)
      newNodes.push({ id: uid('pgstream'), type: 'pgstream', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newSpockMember(frameId) {
    const used = new Set(nodes.filter((n) => n.type === 'spock').map((n) => n.label))
    return { id: uid('spock'), type: 'spock', label: nextMemberName(used, 'spock'), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addSpockCluster builds a Spock PostgreSQL cluster frame with 3 members (resizable
  // 2–7). Every member is writable — full-mesh active-active via pgEdge Spock.
  function addSpockCluster() {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'spock', label: nextNamedCluster(frames, 'spock-cluster'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', pgMajor: '16', pgVersion: '',
      pmmNodeId: '', useProxy: false,
      generateCert: false, certTtlValue: 365, certTtlUnit: 'days',
    }
    const used = new Set(nodes.filter((n) => n.type === 'spock').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'spock')
      used.add(name)
      newNodes.push({ id: uid('spock'), type: 'spock', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  function newValkeyMember(frameId) {
    return newValkeyMemberFrom(nodes, frameId)
  }
  function newValkeyMemberFrom(list, frameId) {
    const used = new Set(list.filter((n) => n.type === 'valkeycluster').map((n) => n.label))
    return { id: uid('valkey'), type: 'valkeycluster', label: nextMemberName(used, 'valkey'), frameId, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 }
  }
  // addValkeyCluster builds a Valkey Cluster frame with 3 members (resizable 3–7,
  // all-master shards via valkey-cli --cluster create).
  // mode 'sentinel' builds Valkey with Sentinel instead: the same frame type,
  // one primary and its replicas, with Sentinel on every member.
  function addValkeyCluster(mode = '') {
    if (!nodes.some((n) => n.type === 'intranet')) return
    const fid = uid('frame')
    const { x: fx, y: fy } = placeAt(200, 200)
    const frame = {
      id: fid, type: 'valkeycluster', label: nextNamedCluster(frames, mode === 'sentinel' ? 'valkey-sentinel' : 'valkey-cluster'), x: fx, y: fy, w: 0, h: 0,
      os: 'oraclelinux', osVersion: '9', valkeyMajor: '9.1', valkeyVersion: '',
      rootPassword: '', pmmNodeId: '', useProxy: false, useLdap: false, valkeyReplicas: 0, valkeyMode: mode,
    }
    const used = new Set(nodes.filter((n) => n.type === 'valkeycluster').map((n) => n.label))
    const newNodes = []
    for (let i = 0; i < 3; i++) {
      const name = nextMemberName(used, 'valkey')
      used.add(name)
      newNodes.push({ id: uid('valkey'), type: 'valkeycluster', label: name, frameId: fid, exportEnabled: false, exportHostPort: 0, x: 0, y: 0 })
    }
    const r = relayout(fid, [...frames, frame], [...nodes, ...newNodes])
    setFrames(r.frames)
    setNodes(r.nodes)
    setSelected({ kind: 'frame', id: fid })
  }
  // Frame +/- buttons dispatch by frame type.
  function addFrameMember(frame) {
    if (deploying) return
    if (frame.type === 'proxysql') {
      const r = relayout(frame.id, frames, [...nodes, newProxySQLMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'mysql') {
      // Added members are secondaries (the single primary is kept).
      const r = relayout(frame.id, frames, [...nodes, newMySQLMember(frame.id, 'secondary')])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'innodb') {
      const r = relayout(frame.id, frames, [...nodes, newInnoDBMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'psmrs') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 9) return // max 9 members
      const r = relayout(frame.id, frames, [...nodes, newPSMRSMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'patroni') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 7) return // max 7 (etcd quorum)
      const r = relayout(frame.id, frames, [...nodes, newPatroniMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'repmgr') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 7) return // max 7
      const r = relayout(frame.id, frames, [...nodes, newRepmgrMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'pgstream') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 9) return // max 9: a primary + 8 standbys
      const r = relayout(frame.id, frames, [...nodes, newPGStreamMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'spock') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 7) return // max 7
      const r = relayout(frame.id, frames, [...nodes, newSpockMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'kubeadm') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 4) return // a control plane + 3 workers
      const r = relayout(frame.id, frames, [...nodes, newKubeadmMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'k3d') {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 3) return // max 3 k3s nodes
      const r = relayout(frame.id, frames, [...nodes, newK3DMember(frame.id)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (frame.type === 'valkeycluster') {
      // With replicas, + adds a whole shard (a primary and its replicas), so the
      // count stays one valkey-cli --cluster create can split; at most 9 nodes.
      const per = frame.valkeyMode === 'sentinel' ? 1 : (frame.valkeyReplicas || 0) + 1
      if (nodes.filter((n) => n.frameId === frame.id).length + per > 9) return
      let added = [...nodes]
      for (let i = 0; i < per; i++) added = [...added, newValkeyMemberFrom(added, frame.id)]
      const r = relayout(frame.id, frames, added)
      setFrames(r.frames)
      setNodes(r.nodes)
    } else if (UPSTREAM_FRAME_PREFIX[frame.type]) {
      if (nodes.filter((n) => n.frameId === frame.id).length >= 9) return // max 9
      const r = relayout(frame.id, frames, [...nodes, newUpstreamMember(frame.id, frame.type)])
      setFrames(r.frames)
      setNodes(r.nodes)
    } else {
      addPXCNode(frame.id)
    }
  }
  function removePXCNode(frameId) {
    if (deploying) return
    const mine = nodes.filter((n) => n.frameId === frameId)
    if (mine.length <= 1) return // keep at least one node
    // Patroni/repmgr need ≥3 members: never drop below 3.
    const frame = frames.find((f) => f.id === frameId)
    if ((frame?.type === 'patroni' || frame?.type === 'repmgr' || frame?.type === 'valkeycluster' || frame?.type === 'mariadbgalera' || frame?.type === 'mysqlceinnodb') && mine.length <= 3) return
    if ((frame?.type === 'spock' || frame?.type === 'pgstream') && mine.length <= 2) return // Spock and streaming replication keep ≥2 members
    // A Valkey Cluster with replicas loses a whole shard at a time, never below 3.
    if (frame?.type === 'valkeycluster' && frame.valkeyMode !== 'sentinel' && (frame.valkeyReplicas || 0) > 0) {
      const per = frame.valkeyReplicas + 1
      if (mine.length - per < 3 * per) return
      const drop = mine.slice(mine.length - per)
      const go = () => resizeFrameMembers(frameId, mine.length - per)
      if (drop.some((n) => depByNode[n.id])) { askDelete('node', drop.map((n) => n.label).join(', '), go); return }
      go()
      return
    }
    const target = mine[mine.length - 1]
    // Confirm when the member being dropped is deployed (its container + volume go).
    if (depByNode[target.id]) { askDelete('node', target.label || 'node', () => removePXCNodeById(frameId, target.id)); return }
    removePXCNodeById(frameId, target.id)
  }
  // resizeFrameMembers sets a Valkey Cluster frame to n members, adding new ones
  // or dropping the last ones (and their lines).
  function resizeFrameMembers(frameId, n) {
    if (deploying) return
    const mine = nodes.filter((x) => x.frameId === frameId)
    let next = [...nodes]
    if (mine.length > n) {
      const drop = new Set(mine.slice(n).map((x) => x.id))
      next = next.filter((x) => !drop.has(x.id))
      setEdges((es) => es.filter((e) => !drop.has(e.from.node) && !drop.has(e.to.node)))
    } else {
      for (let i = mine.length; i < n; i++) next = [...next, newValkeyMemberFrom(next, frameId)]
    }
    const r = relayout(frameId, frames, next)
    setFrames(r.frames)
    setNodes(r.nodes)
  }
  function removePXCNodeById(frameId, id) {
    if (deploying) return
    const mine = nodes.filter((n) => n.frameId === frameId)
    if (mine.length <= 1) return // keep at least one node
    const r = relayout(frameId, frames, nodes.filter((n) => n.id !== id))
    setFrames(r.frames)
    setNodes(r.nodes)
    setEdges((es) => es.filter((e) => e.from.node !== id && e.to.node !== id))
    setSelected((s) => (s?.kind === 'node' && s.id === id ? { kind: 'frame', id: frameId } : s))
  }
  // placeAt returns where to drop a new node or cluster: the point the add menu
  // was opened at, or the fixed offset from the top-left of the viewport that the
  // palette has always used. dx/dy are that fallback, in screen pixels.
  function placeAt(dx, dy) {
    const at = dropAt.current
    if (at) return at
    return { x: (-refs.current.view.x + dx) / refs.current.view.z, y: (-refs.current.view.y + dy) / refs.current.view.z }
  }
  // extra is merged over the type's defaults: the library's MDB and (PGDG) entries add
  // a psm or pg node with its distribution set (lib/distribution.js).
  function addNode(type, extra = {}) {
    const def = NODE_TYPES[type]
    if (def.singleton && nodes.some((n) => n.type === type)) return
    // The Intranet is required first — it provides DNS/mail/LDAP/CA for the stack.
    if (type !== 'intranet' && !nodes.some((n) => n.type === 'intranet')) return
    const id = uid(type)
    const { x, y } = placeAt(220, 160)
    // No arch is stamped, here or in any type's defaults: an installation targets one
    // Docker platform (DOCKER_PLATFORM) and `make images` builds only that, so the
    // server resolves it — see archOr. A value saved here would override that.
    setNodes((ns) => [...ns, {
      id, type, x, y, label: nextLabel(type, ns, distNamePrefix(type, extra.distribution || '', '')), os: def.osOptions[0].id, ...(def.defaults || {}), ...extra,
    }])
    setSelected({ kind: 'node', id })
  }

  const upsertDep = (ds, d) => {
    const next = ds.filter((x) => x.nodeId !== d.nodeId)
    next.push(d)
    return next
  }

  // Flush the debounced design save so validate/deploy act on exactly what's on
  // the canvas (otherwise a just-toggled option — e.g. the cert checkbox — may not
  // have hit the server yet and a stale design gets deployed).
  async function saveNow() {
    if (!stackRef.current || lockedRef.current) return
    const cur = JSON.stringify({ nodes, edges, frames, view })
    if (cur === lastSaved.current) return
    await stackApi.update(stackRef.current.id, stackRef.current.name, { nodes, edges, frames, view })
    lastSaved.current = cur
    setSaveState('saved')
  }

  // applyTemplate merges a template into the canvas. The heavy lifting is in
  // insertTemplateDesign; this fetches the design, applies the result to state
  // (autosave persists it) and reports what had to be adjusted, because a silent
  // rename or a skipped singleton is exactly the kind of surprise that shows up
  // much later as a deploy error nobody can trace.
  async function applyTemplate(templateId) {
    const t = await templateApi.get(templateId)
    const merged = insertTemplateDesign(t.design || {}, { nodes, frames, edges }, uid)
    setNodes(merged.nodes)
    setFrames(merged.frames)
    setEdges(merged.edges)
    const notes = []
    if (merged.skipped.length) notes.push(`kept the existing ${[...new Set(merged.skipped)].join(', ')}`)
    if (merged.renamed.length) notes.push(`renamed ${merged.renamed.map((r) => `${r.from}→${r.to}`).join(', ')}`)
    setFlash({
      tone: 'success',
      text: `Inserted ${t.name}: ${merged.added} node${merged.added === 1 ? '' : 's'}${notes.length ? ` (${notes.join('; ')})` : ''}`,
    })
  }

  async function runValidate() {
    setBusy('validate')
    try {
      await saveNow()
      const r = await stackApi.validate(stack.id)
      setIssues(r.issues || [])
      setLiveIssues(r.issues || [])
    } catch (err) {
      setIssues([{ level: 'error', message: err.message }])
    } finally {
      setBusy('')
    }
  }

  // runDeploy validates, and on a stack that is already deployed shows what the deploy would do
  // first (app/deploypreview.go) — a redeploy removes, recreates and rebuilds as well as adds.
  async function runDeploy(confirmed) {
    if (refuseLocked()) return
    setBusy('deploy')
    setIssues(null)
    try {
      await saveNow()
      const v = await stackApi.validate(stack.id)
      if (!v.ok) {
        setIssues(v.issues)
        return
      }
      if (!confirmed && deployments.length > 0) {
        setDeployPreview(await stackApi.deployPreview(stack.id))
        return
      }
      setDeployPreview(null)
      const r = await stackApi.deploy(stack.id)
      setDeployments(r.deployments || [])
      // An expired stack's lifetime starts over with the deploy (app/intranet.go renewExpiredStack).
      setStack((p) => ({ ...p, status: 'deployed', ...(r.ttl ? { ttl: r.ttl, expiresAt: r.expiresAt ?? null } : {}) }))
      setDeployPanel('open')
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy('')
    }
  }

  async function runDestroy() {
    if (refuseLocked()) return
    setBusy('destroy')
    setIssues(null)
    try {
      await stackApi.destroy(stack.id)
      setDeployments([])
      setStack((p) => ({ ...p, status: 'draft' }))
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy('')
    }
  }

  // Live replication on the canvas. endpointIds is a line end's database nodes: the node, or a
  // cluster frame's members. replLive is a designed replication line's health from the channel at
  // its replica end (both ends for a bidirectional line): ok, lagging, broken, or missing.
  const endpointIds = (id) => {
    if (nodes.some((n) => n.id === id)) return [id]
    return nodes.filter((n) => n.frameId === id).map((n) => n.id)
  }
  function channelFrom(replicaEnd, sourceEnd) {
    const srcs = new Set(endpointIds(sourceEnd))
    for (const id of endpointIds(replicaEnd)) {
      const r = live[id]?.role
      for (const ch of r?.channels || []) if (srcs.has(ch.sourceNode)) return ch
      if (r?.sourceNode && srcs.has(r.sourceNode)) return { running: !(r.problems?.length), lagSec: r.lagSec, problem: r.problems?.[0] }
    }
    return null
  }
  function replLive(ed) {
    const ends = ed.type === 'bidir' ? [[ed.to.node, ed.from.node], [ed.from.node, ed.to.node]] : [[ed.to.node, ed.from.node]]
    const anyLive = ends.some(([rep]) => endpointIds(rep).some((id) => live[id]?.role))
    if (!anyLive) return null
    let worst = { tone: 'success', text: '' }
    const rank = { success: 0, warning: 1, danger: 2 }
    for (const [rep, src] of ends) {
      const ch = channelFrom(rep, src)
      let v
      if (!ch) v = { tone: 'danger', text: 'not replicating', title: 'The replica end has no channel from this source.' }
      else if (!ch.running) v = { tone: 'danger', text: 'stopped', title: ch.problem || 'The channel is not running.' }
      else if (ch.problem || (ch.lagSec ?? 0) > 30) v = { tone: 'warning', text: ch.lagSec != null ? `lag ${Math.round(ch.lagSec)}s` : 'problem', title: ch.problem }
      else v = { tone: 'success', text: ch.lagSec != null ? `lag ${ch.lagSec < 10 ? ch.lagSec.toFixed(1) : Math.round(ch.lagSec)}s` : 'replicating' }
      if (rank[v.tone] >= rank[worst.tone]) worst = v
    }
    return worst
  }
  // replDeviations are the replication streams Live sees that the design does not draw: a replica
  // following another member than its cluster's designed primary (a failover, a re-point by hand),
  // or a source no designed line covers. As designed, nothing extra is drawn.
  function replDeviations() {
    const out = []
    const covered = (src, dst) => edges.some((ed) => isReplEdge(ed) && (
      (endpointIds(ed.from.node).includes(src) && endpointIds(ed.to.node).includes(dst)) ||
      (ed.type === 'bidir' && endpointIds(ed.to.node).includes(src) && endpointIds(ed.from.node).includes(dst))))
    for (const n of nodes) {
      const r = live[n.id]?.role
      if (!r) continue
      const srcs = r.channels?.length ? r.channels.map((c) => c.sourceNode).filter(Boolean) : r.sourceNode ? [r.sourceNode] : []
      for (const src of srcs) {
        const s = nodes.find((m) => m.id === src)
        if (!s || covered(src, n.id)) continue
        if (n.frameId && s.frameId === n.frameId) {
          const designPrimary = nodes.find((m) => m.frameId === n.frameId && m.role === 'primary')
          if (!designPrimary || designPrimary.id === src) continue
        }
        out.push({ src, dst: n.id, why: n.frameId && s.frameId === n.frameId
          ? `${n.label} replicates from ${s.label}; the design marks ${nodes.find((m) => m.frameId === n.frameId && m.role === 'primary')?.label} primary`
          : `${n.label} replicates from ${s.label}, which no replication line on the canvas draws` })
      }
    }
    return out
  }

  // focusNode selects a node and brings it to the middle of the canvas — where an alert or a
  // timeline entry sends you.
  // A node named by ⌘K search is selected and centred once the design has loaded it.
  const focusedFor = useRef(null)
  useEffect(() => {
    if (!focusNodeId || focusedFor.current === focusNodeId || !nodes.some((n) => n.id === focusNodeId)) return
    focusedFor.current = focusNodeId
    focusNode(focusNodeId)
  }, [focusNodeId, nodes]) // eslint-disable-line react-hooks/exhaustive-deps
  function focusNode(nid) {
    const n = nodes.find((x) => x.id === nid)
    if (!n) return
    setSelected({ kind: 'node', id: nid })
    const r = wrapRef.current?.getBoundingClientRect()
    if (!r) return
    const f = n.frameId ? frames.find((x) => x.id === n.frameId) : null
    const wx = (f ? f.x + f.w / 2 : n.x + NODE_W / 2), wy = (f ? f.y + f.h / 2 : n.y + NODE_H / 2)
    setView((v) => ({ ...v, x: r.width / 2 - wx * v.z, y: r.height / 2 - wy * v.z }))
  }

  // findHits are the nodes a find matches: by name, hostname-ish label, type, or their cluster's
  // name — the order they sit on the canvas, top to bottom.
  const findHits = useMemo(() => {
    const q = (findQ || '').trim().toLowerCase()
    if (!q) return []
    const frameName = Object.fromEntries(frames.map((f) => [f.id, (f.label || '').toLowerCase()]))
    return nodes
      .filter((n) => (n.label || '').toLowerCase().includes(q) || (n.type || '').toLowerCase().includes(q) || (n.frameId && frameName[n.frameId]?.includes(q)))
      .sort((a, b) => {
        const fa = a.frameId ? frames.find((f) => f.id === a.frameId) : a
        const fb = b.frameId ? frames.find((f) => f.id === b.frameId) : b
        return (fa?.y ?? 0) - (fb?.y ?? 0) || (fa?.x ?? 0) - (fb?.x ?? 0) || (a.label || '').localeCompare(b.label || '')
      })
      .map((n) => n.id)
  }, [findQ, nodes, frames])
  const findSet = new Set(findHits)
  const findGo = (dir) => {
    if (!findHits.length) return
    const i = (findAt + dir + findHits.length) % findHits.length
    setFindAt(i)
    focusNode(findHits[i])
  }

  async function nodeAction(nid, action) {
    try {
      const d = await stackApi.nodeAction(stack.id, nid, action)
      setDeployments((ds) => upsertDep(ds, d))
    } catch (err) {
      setError(err.message)
    }
  }

  // switchoverMenu is the "Replication role" submenu: Promote on a replica; on the primary, the
  // replicas it can hand over to, with their lag. A member that cannot take over is shown greyed,
  // with the reason as its tooltip.
  async function switchoverMenu(id) {
    const info = await stackApi.switchoverInfo(stack.id, id)
    if (!info.supported) return [{ label: info.reason || 'Not supported here', disabled: true, fn: () => {} }]
    const label = (nid) => info.members.find((m) => m.nodeId === nid)?.label || nid
    const lag = (m) => (m.lagSec != null ? ` · lag ${m.lagSec < 10 ? m.lagSec.toFixed(1) : Math.round(m.lagSec)}s` : '')
    if (info.primary === id) {
      const others = info.members.filter((m) => m.nodeId !== id)
      return [
        { heading: 'Demote — hand primary to' },
        ...others.map((m) => ({
          label: `${m.label}${lag(m)}`,
          disabled: !m.eligible,
          help: m.eligible ? `Make ${m.label} the primary; ${label(id)} becomes a replica of it.` : m.why,
          fn: () => setSwitchDlg({ targetId: m.nodeId, target: m.label, from: label(id), phase: 'confirm' }),
        })),
      ]
    }
    const me = info.members.find((m) => m.nodeId === id)
    return [{
      label: 'Promote to primary',
      disabled: !me?.eligible,
      help: me?.eligible ? `Make ${me.label} the primary; ${label(info.primary)} becomes a replica of it.` : me?.why,
      fn: () => setSwitchDlg({ targetId: id, target: me.label, from: label(info.primary), phase: 'confirm' }),
    }]
  }

  async function runSwitch() {
    const d = switchDlg
    setSwitchDlg({ ...d, phase: 'running' })
    try {
      const r = await stackApi.promote(stack.id, d.targetId)
      setSwitchDlg({ ...d, phase: 'done', steps: r.steps || [] })
    } catch (err) {
      setSwitchDlg({ ...d, phase: 'failed', error: err.message, steps: err.data?.steps || [] })
    }
    // The server rewrote the design's roles: read it back rather than let a later save of the
    // copy in this page put the old primary back.
    setReloadKey((k) => k + 1)
  }

  // podConsoleMenu asks the cluster what is running and hands back the menu for it.
  // Called by the context menu when the "Enter pod console" submenu opens, once per
  // open of that menu — errors included, which arrive as the submenu's own row rather
  // than as the page-level error banner: a cluster that cannot answer should not
  // replace the canvas with a message.
  async function podConsoleMenu(nid) {
    const r = await k8sPods(stack.id, nid)
    return podMenuEntries(r.pods || [], (pod) => openTerminal({
      stackId: stack.id,
      nodeId: nid,
      title: `${pod.name} · ${pod.container}`,
      pod,
    }))
  }

  async function showConfig(nid) {
    try {
      setConfigNode(await stackApi.getNode(stack.id, nid))
    } catch (err) {
      setError(err.message)
    }
  }

  function nodeMenuActions(id) {
    const dep = depByNode[id]
    const actions = []
    // Pager Panic is a game, not a server: its image has no shell or files worth opening,
    // no Live figures, and its terminals work only inside a DBCanvas window. So its menu
    // is Play, and starting and stopping it.
    if (dep && nodes.find((n) => n.id === id)?.type === 'pagerpanic') {
      if (dep.state === 'running') {
        const link = nodeWebLinks('pagerpanic', dep)[0]
        if (link) actions.push({ label: 'Play', help: MENU_HELP.playPagerPanic, fn: () => openBrowser(link.url) })
        actions.push({ label: 'Stop', help: MENU_HELP.stop, fn: () => nodeAction(id, 'stop') })
        actions.push({ label: 'Restart', help: MENU_HELP.restart, fn: () => nodeAction(id, 'restart') })
      } else if (dep.state === 'stopped' || dep.state === 'error') {
        actions.push({ label: 'Start', help: MENU_HELP.start, fn: () => nodeAction(id, 'start') })
      }
      actions.push({ sep: true })
    } else if (dep) {
      actions.push({ label: 'View config / profile', help: MENU_HELP.config, fn: () => showConfig(id) })
      // The Live view's details, from the node: pin them so they stay open while other cards are
      // selected. Pinning switches Live on if it was off.
      const pinned = liveOn && livePinned.has(id)
      actions.push({
        label: 'Live view',
        help: MENU_HELP.liveMenu,
        items: [
          pinned
            ? { label: 'Unpin details', fn: () => togglePin(id) }
            : { label: 'Pin details', fn: () => { setLivePinned((ps) => new Set(ps).add(id)); setLiveOn(true) } },
          { label: 'Unpin all', disabled: !livePinned.size, fn: () => setLivePinned(new Set()) },
          { label: liveTables ? 'Hide cluster tables' : 'Show cluster tables', fn: () => { setLiveTables(!liveTables); setLiveOn(true) } },
        ],
      })
      if (dep.state === 'running') {
        const node = nodes.find((n) => n.id === id)
        if (node?.type === 'pmm') {
          // The PMM image runs as the unprivileged pmm user, so a plain exec is the pmm
          // console; root needs -u 0.
          actions.push({ label: 'Enter root console', help: MENU_HELP.rootConsole, fn: () => openTerminal({ stackId: stack.id, nodeId: id, title: `${node.label} · root`, user: '0' }) })
          actions.push({ label: 'Enter PMM console', help: MENU_HELP.pmmConsole, fn: () => openTerminal({ stackId: stack.id, nodeId: id, title: `${node.label} · pmm` }) })
        } else {
          actions.push({ label: 'Enter root console', help: MENU_HELP.rootConsole, fn: () => openTerminal({ stackId: stack.id, nodeId: id, title: `${node?.label || 'node'} · root` }) })
        }
        // A Kubernetes server node has a second console, one layer in: a shell inside
        // a container of a pod. The tree under it is fetched when the submenu opens
        // rather than built from anything on the canvas (see MenuPanel's async items
        // and podMenuEntries) — the canvas knows the cluster's shape, and the pods are
        // the operator's business, changing without it.
        if (node?.type === 'k3d' && dep.config?.role === 'server') {
          actions.push({
            label: 'Enter pod console',
            help: MENU_HELP.podConsole,
            key: `pods:${id}`,
            empty: 'No pods',
            items: () => podConsoleMenu(id),
          })
        }
        // A node with a web UI opens it from here too, the two ways its properties
        // panel's links do. A guest cannot reach the raw port, so no new tab for them
        // (the panel's links open a browser window instead), and a VNC node is the
        // desktop itself. A page only the stack network reaches (Keycloak's console)
        // has no tab to open, only the desktop.
        const links = nodeWebLinks(node?.type, dep)
        const pages = nodeDesktopPages(node?.type, dep)
        if (links.length && !guest) {
          const tab = (l) => () => window.open(l.url, '_blank', 'noreferrer')
          actions.push(links.length === 1
            ? { label: 'Open in new tab', help: MENU_HELP.openNewTab, fn: tab(links[0]) }
            : { label: 'Open in new tab', help: MENU_HELP.openNewTab, items: links.map((l) => ({ label: l.label, fn: tab(l) })) })
        }
        const onDesk = [...links.map((l) => ({ label: l.label, target: l.url })), ...pages.map((p) => ({ label: p.label, target: p.page }))]
        if (onDesk.length && node?.type !== 'vnc' && !(session.active && session.isGuest && !session.isDriver)) {
          const vncUp = nodes.some((v) => v.type === 'vnc' && depByNode[v.id]?.state === 'running')
          const desk = (d) => () => openInDesktop(d.target)
          const help = vncUp ? MENU_HELP.openVncBrowser : 'Add and deploy a VNC node in this stack first.'
          actions.push(onDesk.length === 1 || !vncUp
            ? { label: 'Open in VNC Browser', help, disabled: !vncUp, fn: desk(onDesk[0]) }
            : { label: 'Open in VNC Browser', help, items: onDesk.map((d) => ({ label: d.label, fn: desk(d) })) })
        }
        // A replicated cluster's member can take over as primary, or — on the primary — hand the
        // role to a replica the user picks. Who is primary is asked of the servers when the submenu
        // opens (app/switchover.go), not read from the design.
        const frameType = node?.frameId ? frames.find((f) => f.id === node.frameId)?.type : ''
        if (REBUILDABLE.has(frameType) && node?.role !== 'mongos' && node?.role !== 'arbiter' && deployments.some((d) => d.nodeId === id && d.state === 'running')) {
          actions.push({
            label: frameType === 'pxc' || frameType === 'mariadbgalera' ? 'Rebuild (full state transfer)…' : 'Rebuild from primary…',
            help: MENU_HELP.rebuild,
            fn: () => setRebuildDlg({ nodeId: id, label: node?.label || id }),
          })
        }
        if (ACTIVITY_TYPES.has(node?.type) && node?.role !== 'arbiter' && deployments.some((d) => d.nodeId === id && d.state === 'running')) {
          actions.push({ label: 'Activity…', help: MENU_HELP.activity, fn: () => setActivityDlg({ nodeId: id }) })
        }
        if (DRIFT_FRAMES.has(frameType) && node?.role !== 'mongos') {
          actions.push({ label: 'Compare configuration…', help: MENU_HELP.configDrift, fn: () => setDriftDlg(id) })
        }
        if (REBUILDABLE.has(frameType) && frameType !== 'psmdb' && node?.role !== 'mongos') {
          actions.push({ label: 'Database users…', help: MENU_HELP.dbUsers, fn: () => setUsersDlg(id) })
        }
        if (['patroni', 'psmrs', 'innodb', 'mysqlceinnodb', 'pxc', 'mariadbgalera', 'mysql', 'mysqlcerepl', 'mariadbrepl'].includes(frameType)) {
          actions.push({ label: 'Failure drill…', help: MENU_HELP.drill, fn: () => setDrillDlg(id) })
        }
        if (REBUILDABLE.has(frameType) && node?.role !== 'mongos') {
          actions.push({ label: 'Rolling restart of the cluster…', help: MENU_HELP.rollingRestart, fn: () => setRollingDlg(id) })
        }
        if (SWITCHABLE.has(frameType) && node?.role !== 'mongos') {
          actions.push({
            label: 'Replication role',
            help: MENU_HELP.replicationRole,
            key: `switch:${id}`,
            empty: 'Nothing to switch',
            items: () => switchoverMenu(id),
          })
        }
        actions.push({ label: 'File manager', help: MENU_HELP.fileManager, fn: () => openFiles({ stackId: stack.id, nodeId: id, nodeLabel: node?.label || 'node' }) })
        // Sample Client Code is a Linux Client action: it writes a project onto the node and
        // installs runtimes on it, which is a thing to do to a disposable jump box and
        // not to a database server. The page itself is where the choosing happens, so
        // this hands it the node and switches to it — the same handoff the Core Dump
        // Analyzer's button uses.
        if (node?.type === 'linuxclient') {
          actions.push({
            label: 'Sample Client Code',
            help: MENU_HELP.sampleCode,
            fn: () => {
              sendHandoff('dbcanvas.sampleCodeNode', `${stack.id}/${id}`)
              location.hash = 'sample-code'
            },
          })
        }
        // A SeaweedFS node has a second one, a layer up: its buckets are an object store,
        // not a filesystem, so the node's own files (volume needles) are never what you
        // want from it. The buckets are.
        if (node?.type === 'seaweedfs') {
          const bk = dep.config?.buckets?.length ? dep.config.buckets : [dep.config?.bucket].filter(Boolean)
          actions.push({
            label: 'Bucket file manager',
            help: MENU_HELP.bucketManager,
            fn: () => openFiles({ kind: 'buckets', stackId: stack.id, nodeId: id, nodeLabel: node?.label || 'SeaweedFS', buckets: bk }),
          })
        }
        // The thing you always end up wanting off a MongoDB node: its FTDC and the
        // log that explains it, in one archive. Both are reachable through the File
        // manager, but only if you know where mongod keeps them — and the server
        // knows (app/mongodl.go), so this asks it.
        if (node && ['psm', 'psmrs', 'psmdb'].includes(node.type)) {
          const isMongos = node.role === 'mongos'
          actions.push({
            label: `Download diagnostic.data with ${isMongos ? 'mongos' : 'mongod'}.log`,
            help: MENU_HELP.downloadMongoDiag,
            // A plain navigation, so the browser's own download machinery takes a
            // multi-gigabyte archive rather than a fetch buffering it.
            fn: () => { window.location.href = mongoDownloadURL(stack.id, id) },
          })
        }
        // The same shell, but from the operator's own terminal: hand them the
        // exact `docker exec` line for this node's container.
        if (isVMNode(dep)) {
          actions.push({ label: 'Copy limactl shell command', help: MENU_HELP.copyLimaShell, fn: () => copyLimaShellCommand(dep.containerId) })
        } else if (dep.containerName) {
          actions.push({ label: 'Copy docker exec command', help: MENU_HELP.copyExec, fn: () => copyExecCommand(dep.containerName) })
        }
        // Only when this installation says where it is reachable over SSH; on a
        // laptop install the ports are already local and a tunnel is noise.
        if (system.sshForwarding?.enabled) {
          actions.push({ label: 'Copy SSH tunnel command', help: MENU_HELP.sshTunnel, fn: () => copySSHTunnelCommand(id) })
        }
        actions.push({ label: 'Stop', help: MENU_HELP.stop, fn: () => nodeAction(id, 'stop') })
        actions.push({ label: 'Restart', help: MENU_HELP.restart, fn: () => nodeAction(id, 'restart') })
      } else if (dep.state === 'stopped' || dep.state === 'error') {
        actions.push({ label: 'Start', help: MENU_HELP.start, fn: () => nodeAction(id, 'start') })
      }
      actions.push({ sep: true })
    }
    // PS MongoDB members are part of a fixed topology — no individual delete.
    if (nodes.find((n) => n.id === id)?.type !== 'psmdb') {
      actions.push({ label: 'Delete node', danger: true, help: MENU_HELP.deleteNode, fn: () => deleteNode(id) })
    }
    return actions
  }

  if (error) {
    return (
      <div className="space-y-3">
        <Button variant="ghost" onClick={onBack}><Icon.ArrowLeft size={16} /> Back</Button>
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{error}</div>
      </div>
    )
  }
  if (!stack) return <div className="py-10 text-center text-muted">Loading…</div>

  const hasIntranet = nodes.some((n) => n.type === 'intranet')

  // Node palette: categorized add-buttons (vertical). Used both docked-left and floating.
  const has = (t) => nodes.some((n) => n.type === t)
  // visibleGroups drops whatever this installation has not switched on (see
  // lib/experimental.js), before anything reads the catalog: the docked library,
  // its search, and the canvas right-click menu all build from paletteGroups, so
  // filtering here is what makes one flag cover all three. A group left with no
  // items goes too, rather than leaving an empty heading.
  const paletteGroups = visibleGroups([
    { title: 'Core', items: [
      { label: 'Intranet', role: 'DNS · CA · LDAP · proxy', type: 'intranet', onClick: () => addNode('intranet'), off: hasIntranet },
    ] },
    { title: 'All in One', items: [
      { label: 'All in One', role: 'many servers, one container', type: 'aio', onClick: () => addNode('aio') },
    ] },
    { title: 'MySQL (Percona)', items: [
      { label: 'PXC', role: 'Galera · synchronous', type: 'pxc', onClick: addPXCCluster },
      { label: 'Percona Server', role: 'standalone server', type: 'ps', onClick: () => addNode('ps') },
      { label: 'Percona Server Replication', role: 'async or semi-sync', type: 'mysql', onClick: addMySQLCluster },
      { label: 'Percona Server InnoDB / GR', role: 'InnoDB Cluster · Group Replication · Router', type: 'innodb', onClick: addInnoDBCluster },
    ] },
    { title: 'MySQL (Community)', items: [
      { label: 'MySQL', role: 'standalone server', type: 'mysqlce', onClick: () => addNode('mysqlce') },
      { label: 'MySQL Replication', role: 'async or semi-sync', type: 'mysqlcerepl', onClick: addMySQLCECluster },
      { label: 'MySQL InnoDB / GR', role: 'InnoDB Cluster · Group Replication · Router', type: 'mysqlceinnodb', onClick: addMySQLCEInnoDBCluster },
    ] },
    { title: 'MariaDB', items: [
      { label: 'MariaDB', role: 'standalone server', type: 'mariadb', onClick: () => addNode('mariadb') },
      { label: 'MariaDB Replication', role: 'async · MariaDB GTID', type: 'mariadbrepl', onClick: addMariaDBCluster },
      { label: 'MariaDB Galera', role: 'synchronous multi-primary', type: 'mariadbgalera', onClick: addMariaDBGaleraCluster },
    ] },
    // Who built the server is in the group title, as for MySQL: Percona's MongoDB is PSMDB,
    // MongoDB Inc.'s Community Server is MDB. Same node types underneath; the entry sets
    // the distribution (lib/distribution.js).
    { title: 'MongoDB (Percona)', items: [
      { label: 'PSMDB Sharded', role: 'mongos + config + shards', type: 'psmdb', onClick: () => addMongoDBCluster() },
      { label: 'PSMDB Replica Set', role: 'automatic elections', type: 'psmrs', onClick: () => addMongoRSCluster() },
      { label: 'PSMDB', role: 'standalone server', type: 'psm', onClick: () => addNode('psm') },
    ] },
    { title: 'MongoDB (Community)', items: [
      { blurb: 'A sharded MongoDB Community Server cluster (repo.mongodb.org): shards, config servers and a mongos router.', label: 'MDB Sharded', role: 'Community Server · mongos + config + shards', type: 'psmdb', onClick: () => addMongoDBCluster('standard', DIST_MDB) },
      { blurb: 'A MongoDB Community Server replica set (repo.mongodb.org) — mongod members with automatic elections. PBM backups work with it too.', label: 'MDB Replica Set', role: 'Community Server · automatic elections', type: 'psmrs', onClick: () => addMongoRSCluster(DIST_MDB) },
      { blurb: 'A standalone MongoDB Community Server, from repo.mongodb.org — for comparing behaviour against PSMDB.', label: 'MDB', role: 'Community Server · standalone', type: 'psm', onClick: () => addNode('psm', { distribution: DIST_MDB }) },
    ] },
    { title: 'MongoDB Tools', items: [
      { label: 'MClusterAdmin', role: 'MongoDB admin panel', type: 'mclusteradmin', onClick: () => addNode('mclusteradmin') },
    ] },
    { title: 'PostgreSQL (Percona)', items: [
      { label: 'PostgreSQL', role: 'standalone server', type: 'pg', onClick: () => addNode('pg') },
      { label: 'Patroni Cluster', role: 'automatic failover · etcd', type: 'patroni', onClick: () => addPatroniCluster() },
      { label: 'PostgreSQL Replication', role: 'streaming · no failover manager', type: 'pgstream', onClick: () => addPGStreamCluster() },
    ] },
    // repmgr has always installed PGDG's packages (repmgr is not in Percona's repository);
    // Spock builds its own patched PostgreSQL from source, so it sits here as the other
    // non-Percona cluster rather than in a group of one.
    { title: 'PostgreSQL (PGDG)', items: [
      { blurb: "A standalone PostgreSQL from the PostgreSQL Global Development Group's packages (PGDG), rather than Percona's.", label: 'PostgreSQL (PGDG)', role: 'standalone server', type: 'pg', onClick: () => addNode('pg', { distribution: DIST_PGDG }) },
      { blurb: "A Patroni cluster on PGDG's PostgreSQL and Patroni, with etcd from PGDG (Oracle Linux) or the distribution (Ubuntu).", label: 'Patroni Cluster (PGDG)', role: 'automatic failover · etcd', type: 'patroni', onClick: () => addPatroniCluster(DIST_PGDG) },
      { blurb: "PostgreSQL's own streaming replication on PGDG's packages, with no failover manager.", label: 'PostgreSQL Replication (PGDG)', role: 'streaming · no failover manager', type: 'pgstream', onClick: () => addPGStreamCluster(DIST_PGDG) },
      { label: 'repmgr Cluster', role: 'automatic failover · repmgrd', type: 'repmgr', onClick: addRepmgrCluster },
      { label: 'Spock Cluster', role: 'multi-master · built from source', type: 'spock', onClick: addSpockCluster },
    ] },
    { title: 'Valkey', items: [
      { label: 'Valkey Cluster', role: 'sharded · replicas', type: 'valkeycluster', onClick: () => addValkeyCluster() },
      { label: 'Valkey Sentinel', role: 'replicas · Sentinel failover', type: 'valkeycluster', onClick: () => addValkeyCluster('sentinel') },
      { label: 'Valkey', role: 'standalone server', type: 'valkey', onClick: () => addNode('valkey') },
    ] },
    { title: 'Kubernetes', items: [
      { label: 'K3D Cluster', role: 'k3s · Percona operators', type: 'k3d', onClick: addK3DCluster },
      { label: 'Kubeadm Cluster', role: 'kubeadm · control plane + workers', type: 'kubeadm', onClick: addKubeadmCluster },
    ] },
    { title: 'Proxies & HA', items: [
      { label: 'ProxySQL', role: 'MySQL routing · pooling', type: 'proxysql', onClick: () => addNode('proxysql') },
      { label: 'ProxySQL Cluster', role: 'ProxySQL with shared config', type: 'proxysql', onClick: addProxySQLCluster },
      { label: 'HAProxy', role: 'TCP balancer · health checks', type: 'haproxy', onClick: () => addNode('haproxy') },
      { label: 'PgBouncer', role: 'PostgreSQL connection pooler', type: 'pgbouncer', onClick: () => addNode('pgbouncer') },
      { label: 'Orchestrator', role: 'MySQL topology & failover', type: 'orchestrator', onClick: () => addNode('orchestrator') },
    ] },
    { title: 'Monitoring', items: [
      { label: 'PMM 3', role: 'monitoring · Query Analytics', type: 'pmm', onClick: () => addNode('pmm') },
      // End of life: in the library only where EOL is on (lib/experimental.js).
      { label: 'PMM 2', role: 'monitoring · Query Analytics · end of life', type: 'pmm2', onClick: () => addNode('pmm2'), eol: true },
    ] },
    { title: 'Identity & Secrets', items: [
      { label: 'Samba AD DC', role: 'LDAP · Kerberos', type: 'sambaad', onClick: () => addNode('sambaad'), off: has('sambaad') },
      { label: 'Keycloak', role: 'SSO · OIDC', type: 'keycloak', onClick: () => addNode('keycloak'), off: has('keycloak') },
      { label: 'OpenBao', role: 'keys for encryption at rest', type: 'openbao', onClick: () => addNode('openbao'), off: has('openbao') },
    ] },
    { title: 'Storage & Clients', items: [
      { label: 'SeaweedFS', role: 'S3 store for backups', type: 'seaweedfs', onClick: () => addNode('seaweedfs') },
      { label: 'Ceph', role: 'block volumes for Kubernetes', type: 'ceph', onClick: () => addNode('ceph') },
      { label: 'VNC', role: 'Ubuntu desktop with a browser', type: 'vnc', onClick: () => addNode('vnc'), off: has('vnc') },
      { label: 'Linux Client', role: 'database clients & tools', type: 'linuxclient', onClick: () => addNode('linuxclient') },
      { label: 'Repository', role: 'yum/apt mirror · registry', type: 'repository', onClick: () => addNode('repository') },
    ] },
    { title: 'App Simulators', items: [
      { label: 'Support Sim (Vector Search)', role: 'MongoDB vector search demo', type: 'supportsim', onClick: () => addNode('supportsim') },
      { label: 'pgvector Support Sim', role: 'pgvector search demo', type: 'pgvectorsim', onClick: () => addNode('pgvectorsim') },
      { label: 'Stock Market Sim', role: 'trading workload', type: 'stocksim', onClick: () => addNode('stocksim') },
      { label: 'Ledger Sim', role: 'banking workload over JDBC', type: 'ledgersim', onClick: () => addNode('ledgersim') },
      { label: 'Performance Sim', role: 'stressors · live timeline', type: 'perfsim', onClick: () => addNode('perfsim') },
      { label: 'Pager Panic', role: 'on-call game on a Kubeadm Cluster', type: 'pagerpanic', onClick: () => addNode('pagerpanic') },
    ] },
  ], showExperimental(system), showEOL(system))

  // addMenuActions builds the canvas right-click menu from the same paletteGroups
  // the docked library renders, so the two can never drift. Shape: recents first
  // (the reason recents exist is to be one click away), then one entry per
  // category — flattened to a direct action when the category holds a single item,
  // since a submenu with one row in it is a wasted hop.
  const addMenuActions = (at) => {
    const add = (it) => {
      const { disabled, reason } = entryState(it)
      return {
        label: it.label,
        note: it.role,
        help: reason,
        disabled,
        // dropAt is what turns "add" into "add here" — placeAt reads it, every
        // builder goes through placeAt, and it is cleared straight after so a
        // later add from the palette lands at the usual offset.
        fn: () => {
          dropAt.current = at
          // The menu shows no recents, but it still feeds them: the list belongs to
          // the library, not to one front end, so switching to the docked column
          // finds a recents list of what this account has actually been adding.
          remember(it.label)
          try { it.onClick() } finally { dropAt.current = null }
        },
      }
    }
    return menuEntriesFor(paletteGroups, add)
  }

  // Flat index for the search box and the recents lookup. Labels are unique across
  // groups, so a label doubles as an entry's stable id in the persisted recents.
  const paletteItems = paletteGroups.flatMap((g) => g.items.map((it) => ({ ...it, group: g.title })))
  // Search matches label + role + category + node type, so "mongo" finds every PSMDB entry via
  // its category. Aliases cover the names people type that appear nowhere in the UI.
  const q = paletteQuery.trim().toLowerCase()
  const matches = (it, group) =>
    !q || `${it.label} ${it.role || ''} ${group} ${it.type} ${PALETTE_ALIASES[it.type] || ''}`.toLowerCase().includes(q)

  const remember = (label) => setRecent((r) => [label, ...r.filter((l) => l !== label)].slice(0, RECENT_MAX))
  const toggleGroup = (title) =>
    setCollapsed((c) => (c.includes(title) ? c.filter((t) => t !== title) : [...c, title]))

  // Whether a library entry can be used right now, and the one line that explains
  // it either way. Shared by the two front ends onto the same catalog — the docked
  // palette and the canvas add menu — so an entry can never be offered by one and
  // refused by the other.
  const entryState = (it) => ({
    disabled: it.off || (it.type !== 'intranet' && !hasIntranet) || deploying,
    reason: deploying
      ? 'Locked while deploying'
      : it.off ? `${it.label} is already on the canvas`
      : !hasIntranet && it.type !== 'intranet' ? 'Add an Intranet node first'
      : it.blurb || nodeHelp(it.type) || NODE_TYPES[it.type]?.sub || it.label,
  })
  const paletteButton = (it, key) => {
    const { disabled, reason } = entryState(it)
    return (
      <Hint key={key} text={reason} placement="right" className="w-full" display="block">
        <button disabled={disabled}
          onClick={() => { remember(it.label); it.onClick() }}
          style={addBtnStyle(it.type)}
          className="flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs font-medium shadow-sm disabled:opacity-40">
          <PaletteEntry label={it.label} role={it.role} />
        </button>
      </Hint>
    )
  }

  // Searching flattens the tree: every match is shown regardless of its category's
  // collapsed state, since a hidden match reads as "no result".
  const recentItems = q ? [] : recent.map((l) => paletteItems.find((it) => it.label === l)).filter(Boolean)
  const hits = q ? paletteItems.filter((it) => matches(it, it.group)) : []

  const paletteBody = (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="shrink-0 px-2 pt-2">
        <div className="relative">
          <Icon.Search size={12} className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-muted" />
          <input
            value={paletteQuery}
            onChange={(e) => setPaletteQuery(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Escape') setPaletteQuery('') }}
            placeholder="Search…"
            aria-label="Search the Infrastructure Library"
            className={`${inputCls} py-1 pl-6 pr-6 text-xs`} />
          {q && (
            <button onClick={() => setPaletteQuery('')} title="Clear search"
              className="absolute right-1.5 top-1/2 -translate-y-1/2 px-1 text-[10px] text-muted hover:text-fg">✕</button>
          )}
        </div>
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-2 py-2">
        {deploying && (
          <div className="rounded-md border border-warning/30 bg-warning/10 px-2 py-1.5 text-[11px] leading-snug text-warning">
            Deployment in progress — adding and removing nodes is locked until it finishes.
          </div>
        )}

        {q && (
          hits.length === 0
            ? <div className="px-1 py-3 text-center text-[11px] text-muted">No match for “{paletteQuery.trim()}”</div>
            : paletteGroups.map((g) => {
              const found = g.items.filter((it) => matches(it, g.title))
              if (found.length === 0) return null
              return (
                <div key={g.title}>
                  <div className="px-1 pb-1 text-[10px] font-semibold uppercase tracking-wide text-muted">{g.title}</div>
                  <div className="space-y-1">{found.map((it) => paletteButton(it, it.label))}</div>
                </div>
              )
            })
        )}

        {recentItems.length > 0 && (
          <div>
            <div className="flex items-center justify-between px-1 pb-1">
              <span className="text-[10px] font-semibold uppercase tracking-wide text-muted">Recently used</span>
              <button onClick={() => setRecent([])} title="Clear recently used"
                className="text-[10px] text-muted hover:text-fg">clear</button>
            </div>
            <div className="space-y-1">{recentItems.map((it) => paletteButton(it, `recent-${it.label}`))}</div>
          </div>
        )}

        {!q && paletteGroups.map((g) => {
          const shut = collapsed.includes(g.title)
          return (
            <div key={g.title}>
              <button onClick={() => toggleGroup(g.title)} aria-expanded={!shut}
                className="flex w-full items-center gap-1 px-1 pb-1 text-[10px] font-semibold uppercase tracking-wide text-muted hover:text-fg">
                <Icon.Chevron size={12} className={`shrink-0 transition-transform ${shut ? '-rotate-90' : ''}`} />
                <span className="truncate">{g.title}</span>
                {shut && <span className="ml-auto tabular-nums opacity-70">{g.items.length}</span>}
              </button>
              {!shut && <div className="space-y-1">{g.items.map((it) => paletteButton(it, it.label))}</div>}
            </div>
          )
        })}
      </div>
    </div>
  )
  // popOutPalette lifts the library off its dock where it stands — same size, nudged
  // down-right like a sheet picked up — instead of starting it at a fixed spot, which was
  // under the toolbar with its title bar (the only drag handle) hidden.
  const popOutPalette = () => {
    const d = paletteDockRef.current?.getBoundingClientRect(), c = wrapRef.current?.getBoundingClientRect()
    if (d && c) {
      const y = Math.max(topInset, d.top - c.top) + 12
      setPalettePos({ x: Math.max(0, d.left - c.left) + 12, y, w: d.width, h: Math.max(220, Math.min(d.height, c.height - y - 12)) })
    }
    setPaletteDocked(false)
  }
  const paletteHeader = (onToggle, dockHelp, dockIcon, onDrag) => (
    <div className={`flex shrink-0 items-center justify-between border-b px-2 py-1.5 pl-3 ${onDrag ? 'cursor-move' : ''}`}
      onPointerDown={onDrag ? (e) => { if (!e.target.closest('button')) onDrag(e) } : undefined}>
      <span className="text-xs font-semibold">Infrastructure Library</span>
      <button title={dockHelp} onClick={onToggle} className="text-muted hover:text-fg">{dockIcon}</button>
    </div>
  )

  // drawEdges draws the relationship and link lines (part 'lines') or their labels (part
  // 'labels'). The two are separate layers: the lines go under the cluster frames, and the
  // labels over them, because a frame's tinted fill and title bar would otherwise cut a label
  // that crosses its border. The labels stay under the unframed cards.
  const drawEdges = (part) => (
    <>
              {showRelations && relations.map((rl) => {
                const r0 = rectOf(rl.from)
                const r1 = rectOf(rl.to)
                if (!r0 || !r1) return null
                const [s0, s1] = relationPorts(r0, r1)
                const p0 = portPoint(r0, s0)
                const p1 = portPoint(r1, s1)
                const mid = bezierMid(p0, s0, p1, s1)
                const col = RELATION_KINDS[rl.kind]?.color || 'var(--muted)'
                return (
                  <g key={rl.id} opacity={0.9}>
                    {part === 'lines' && <path d={edgePath(p0, s0, p1, s1)} fill="none" stroke={col} strokeWidth="1.5"
                      strokeDasharray="2 4" strokeLinecap="round" markerEnd="url(#stk-rel-arrow)" />}
                    {part === 'labels' && <text x={mid.x} y={mid.y - 4} textAnchor="middle" className="pointer-events-auto cursor-help"
                      style={{ fill: col, fontSize: '11px', fontWeight: 600, paintOrder: 'stroke', stroke: 'var(--bg)', strokeWidth: 4, strokeLinejoin: 'round' }}>
                      <title>{rl.detail}</title>
                      {rl.label}
                    </text>}
                  </g>
                )
              })}
              {edges.map((ed) => {
                const r0 = rectOf(ed.from.node)
                const r1 = rectOf(ed.to.node)
                if (!r0 || !r1) return null
                const p0 = portPoint(r0, ed.from.port)
                const p1 = portPoint(r1, ed.to.port)
                const d = edgePath(p0, ed.from.port, p1, ed.to.port)
                const on = selected?.kind === 'edge' && selected.id === ed.id
                const repl = isReplEdge(ed)
                // Caption: a cross-cluster replication link, or an association line
                // (any link involving a ProxySQL, HAProxy or PgBouncer node, or a ProxySQL cluster frame).
                // The association caption names what crosses the line, not who initiates:
                // these edges are read undirected everywhere that consumes them, so a verb
                // with a direction in it ("forwards SQL traffic to") had no true reading —
                // the proxy sits at the arrowhead against a cluster and at the tail against
                // a simulator, so the same phrase pointed both ways.
                const proxyNodeEnd = nodes.some((n) => (n.id === ed.from.node || n.id === ed.to.node) && (n.type === 'proxysql' || n.type === 'haproxy' || n.type === 'pgbouncer'))
                const proxyFrameEnd = frames.some((fr) => (fr.id === ed.from.node || fr.id === ed.to.node) && fr.type === 'proxysql')
                // An application simulator's line was the one association line with no
                // caption at all, which left the longest line on most canvases unlabelled.
                // "app connection" and not "SQL traffic": these applications drive MongoDB
                // and Valkey as readily as MySQL, and the sim end is checked first so a
                // sim → proxy line reads as the application's connection rather than as
                // the proxy's SQL — which is the same traffic, named from the wrong end.
                const simEnd = nodes.some((n) => (n.id === ed.from.node || n.id === ed.to.node) && SIM_NODE_TYPES.has(n.type))
                const rl = repl && liveOn ? replLive(ed) : null
                const caption = repl
                  ? (ed.type === 'bidir' ? 'bidirectional replication' : 'async replication') + (rl?.text ? ` · ${rl.text}` : '')
                  : simEnd ? 'app connection'
                  : (proxyNodeEnd || proxyFrameEnd ? 'SQL traffic' : null)
                const replColor = rl ? `var(--${rl.tone})` : 'var(--success)'
                return (
                  <g key={ed.id}>
                    {part === 'lines' && <>
                    <path d={d} fill="none" stroke="transparent" strokeWidth="16" className="pointer-events-auto cursor-pointer"
                      onPointerDown={(e) => { e.stopPropagation(); setSelected({ kind: 'edge', id: ed.id }) }} />
                    <path d={d} fill="none" stroke={on ? 'var(--primary)' : repl ? replColor : 'var(--muted)'} strokeWidth={on ? 3.5 : 2.5}
                      strokeDasharray={repl && (!rl || rl.tone !== 'success') ? '7 4' : undefined}
                      markerEnd={repl ? 'url(#stk-arrow)' : undefined}
                      markerStart={ed.type === 'bidir' ? 'url(#stk-arrow)' : undefined} />
                    {/* Live and healthy: traffic travelling the line (index.css .stk-flow).
                        Not on a replication link Live has found lagging or broken — that
                        one stays dashed and coloured, and motion would make it look fine. */}
                    {liveOn && (!repl || rl?.tone === 'success') && (
                      <path d={d} fill="none" className="stk-flow" strokeLinecap="round" strokeWidth={2.5}
                        stroke={repl ? 'var(--bg)' : 'var(--surface)'} opacity={0.9} />
                    )}
                    </>}
                    {part === 'labels' && caption && (
                      <text x={(p0.x + p1.x) / 2} y={(p0.y + p1.y) / 2 - 5} textAnchor="middle" className={rl?.title ? 'pointer-events-auto cursor-help' : undefined}
                        style={{ fill: rl && rl.tone !== 'success' ? `var(--${rl.tone})` : 'var(--muted)', fontSize: '11px', fontWeight: rl && rl.tone !== 'success' ? 600 : 500, paintOrder: 'stroke', stroke: 'var(--bg)', strokeWidth: 4, strokeLinejoin: 'round' }}>
                        {rl?.title && <title>{rl.title}</title>}
                        {caption}
                      </text>
                    )}
                  </g>
                )
              })}
    </>
  )

  return (
    <div ref={designerRoot} className="relative h-full min-h-[520px] overflow-hidden">
      <div className="absolute inset-0 flex min-w-0 flex-col">
        {/* toolbar — a container: narrow (a small window, or the browser zoomed in), the secondary
            buttons drop their labels so Validate and Deploy stay on the first rows instead of
            being wrapped out of sight. */}
        <div ref={barRef} data-tip-avoid className={`ui-card @container flex flex-wrap items-center gap-2 border bg-surface px-3 py-2 absolute left-3 right-3 top-3 z-30 rounded-2xl`}>
          {/* No back link and no Share here: the top bar's breadcrumb goes back to the list, and
              its Share starts a session on this stack (useCrumbs below). */}
          <span className="text-sm font-semibold">{stack.name}</span>
          <BarHint text={HELP.uiTTL}><span><ExpiryChip stack={stack} onExtended={(r) => setStack((p) => ({ ...p, ttl: r.ttl, expiresAt: r.expiresAt }))} /></span></BarHint>
          {locked && <Badge tone="muted">Following {session.controllerName || 'the driver'} — view only</Badge>}
          <BarHint text={HELP.uiStackStatus}><Badge tone={statusChip.tone}>{statusChip.label}</Badge></BarHint>
          <div role="group" aria-label="Show the stack as" className="inline-flex overflow-hidden rounded-full border text-xs">
            {[['canvas', 'Canvas', Icon.Nodes, HELP.uiLayoutCanvas], ['table', 'Table', Icon.Table, HELP.uiLayoutTable]].map(([id, label, Ico, help], i) => (
              <BarHint key={id} text={help}>
                <button type="button" aria-pressed={layout === id} onClick={() => setLayout(id)}
                  className={`flex items-center gap-1 px-2.5 py-1 ${i ? 'border-l' : ''} ${layout === id ? 'bg-primary text-primary-fg' : 'bg-surface text-fg hover:bg-surface2'}`}>
                  <Ico size={13} /> <span className="@max-3xl:hidden">{label}</span>
                </button>
              </BarHint>
            ))}
          </div>
          <div className="mx-1 h-5 w-px bg-border @max-3xl:hidden" />
          {/* How to add a node is said while there is nothing on the canvas — after the
              first node it is known, and the line only pushed the actions onto a third row. */}
          {nodes.length === 0 && !libraryColumn && <span className="text-xs text-muted @max-3xl:hidden">Right-click the canvas to add a node</span>}
          {nodes.length === 0 && libraryColumn && paletteDocked && <span className="text-xs text-muted @max-3xl:hidden">Add nodes from the Infrastructure Library →</span>}
          {/* No Palette button here: one appearing shifted every control after it, and the
              floating library, kept on the canvas, docks from its own title bar. */}
          <div className="mx-1 h-5 w-px bg-border @max-3xl:hidden" />
          <BarHint text={HELP.uiValidate}>
            <Button size="sm" variant="outline" disabled={!!busy} onClick={runValidate}>
              <Icon.Check size={15} /> {busy === 'validate' ? 'Validating…' : 'Validate'}
            </Button>
          </BarHint>
          {/* deploying, not just busy: a deploy started from the CLI or another tab, or one whose
              POST has returned, is still provisioning — and the server refuses a second with a 409. */}
          {/* An expired stack was torn down at the end of its lifetime; deploying it builds it afresh and
              starts that lifetime over (app/intranet.go renewExpiredStack). The poll flips this when it is reaped. */}
          <BarHint text={expired ? `Expired and torn down. Deploying rebuilds it, without its old data, for a new ${ttlLabel(stack.ttl).toLowerCase()}.` : deploying ? 'Locked while deploying' : pendingChanges === 0 ? HELP.uiDeployUpToDate : HELP.uiDeploy}>
            <Button size="sm" variant={pendingChanges === 0 && !expired ? 'outline' : undefined} disabled={!!busy || deploying || nodes.length === 0 || locked || (pendingChanges === 0 && !expired)} onClick={() => runDeploy(false)}>
              <Icon.Arrow size={15} /> {expired ? `Redeploy (restarts ${ttlLabel(stack.ttl)})` : deploying ? 'Deploying…' : pendingChanges === 0 ? 'Up to date' : pendingChanges > 0 ? `Deploy ${pendingChanges} change${pendingChanges === 1 ? '' : 's'}` : 'Deploy'}
            </Button>
          </BarHint>
          {(deployments.length > 0 || stack.status === 'deployed') && (
            <BarHint text={HELP.uiDestroy}>
              <ConfirmButton size="sm" variant="outline" disabled={!!busy || locked} confirmLabel="Destroy — sure?" onConfirm={runDestroy}>
                <Icon.Trash size={15} /> <span className="@max-3xl:hidden">{busy === 'destroy' ? 'Destroying…' : 'Destroy'}</span>
              </ConfirmButton>
            </BarHint>
          )}
          <div className="ml-auto flex items-center gap-3">
            <span className="flex items-center gap-1 whitespace-nowrap text-xs text-muted">
              <BarHint text={HELP.uiSaveState}><span>{saveState === 'saving' ? 'Saving…' : 'Saved'}</span></BarHint>
              <BarHint text={HELP.uiCounts}><span className="@max-3xl:hidden">· {nodes.length} nodes · {edges.length} links</span></BarHint>
            </span>
            {!tableView && <BarHint text={HELP.uiRelations}>
              <Button size="sm" variant={showRelations ? 'subtle' : 'ghost'} aria-pressed={showRelations}
                className={showRelations ? 'text-primary' : ''} onClick={() => setShowRelations((v) => !v)}>
                <Icon.Link size={15} /> <span className="@max-3xl:hidden">Relationships</span>{showRelations && relations.length ? ` (${relations.length})` : ''}
              </Button>
            </BarHint>}
            {stack.status === 'deployed' && (
              <BarHint text={HELP.uiHealth}>
                <HealthButton alerts={stackAlerts} watching={watchSec > 0}
                  onClick={() => setHealthTab((t) => (t ? null : stackAlerts.length ? 'alerts' : 'timeline'))} />
              </BarHint>
            )}
            <BarHint text={liveError ? `${HELP.uiLive} ${liveError}` : HELP.uiLive}>
              <Button size="sm" variant={liveOn ? 'subtle' : 'ghost'} aria-pressed={liveOn}
                className={liveOn ? 'text-primary' : ''} onClick={toggleLive}>
                <Icon.Pulse size={15} /> <span className="@max-3xl:hidden">Live view</span>
              </Button>
            </BarHint>
            {liveOn && (
              <select aria-label="Live refresh interval" value={liveMs} onChange={(e) => setLiveMs(Number(e.target.value))}
                className="rounded-md border bg-surface px-1.5 py-1 text-xs text-fg">
                {LIVE_INTERVALS.map((ms) => <option key={ms} value={ms}>{ms / 1000}s</option>)}
              </select>
            )}
            {liveOn && !tableView && (
              <div role="group" aria-label="What Live shows" className="inline-flex overflow-hidden rounded-md border text-xs">
                <BarHint text={HELP.uiLiveStrips}>
                  <button type="button" aria-pressed={!liveTables} onClick={() => setLiveTables(false)}
                    className={`px-2 py-1 ${!liveTables ? 'bg-primary text-primary-fg' : 'bg-surface text-fg hover:bg-surface2'}`}>Strips</button>
                </BarHint>
                <BarHint text={HELP.uiLiveTables}>
                  <button type="button" aria-pressed={liveTables} onClick={() => setLiveTables(true)}
                    className={`border-l px-2 py-1 ${liveTables ? 'bg-primary text-primary-fg' : 'bg-surface text-fg hover:bg-surface2'}`}>+ Tables</button>
                </BarHint>
              </div>
            )}
            {liveOn && !tableView && (
              <BarHint text={HELP.uiFixLayout}>
                <Button size="sm" variant="ghost" onClick={() => runFixLayout()} disabled={locked}>
                  <Icon.Grid size={15} /> <span className="@max-3xl:hidden">Fix layout</span>
                  {liveOverlaps > 0 && <span className="rounded bg-warning/20 px-1 text-[10px] font-bold text-warning">{liveOverlaps}</span>}
                </Button>
              </BarHint>
            )}
            <BarHint text={HELP.uiUndo}>
              <span className="inline-flex">
                <Button size="sm" variant="ghost" aria-label="Undo" disabled={!hist.current.undo.length && !hist.current.timer} onClick={undo}>↶</Button>
                <Button size="sm" variant="ghost" aria-label="Redo" disabled={!hist.current.redo.length} onClick={redo}>↷</Button>
              </span>
            </BarHint>
            {/* The occasional actions, behind one button: templates are a once-a-stack
                thing and Reset view a recovery, and as three more buttons they were what
                wrapped the toolbar onto a third row. Each keeps its explanation as the
                entry's tooltip. */}
            <div ref={moreRef} className="relative">
              <Button size="sm" variant={moreOpen ? 'subtle' : 'ghost'} aria-haspopup="menu" aria-expanded={moreOpen} onClick={() => setMoreOpen((v) => !v)}>
                <span className="@max-3xl:hidden">More</span> <Icon.Chevron size={14} />
              </Button>
              {moreOpen && (
                // Portalled to <body> at the button's place: inside the toolbar its z-index only
                // ranks it within the toolbar (z-30 on the Glass look), and the Properties panel
                // (z-40) and the desktop's window layer (z-45) are drawn over that. Above them,
                // below the app's own context menus (z-80).
                createPortal(
                  <div ref={moreMenuRef} role="menu" style={moreMenuPos(moreRef.current)}
                    className="fixed z-[70] min-w-[200px] rounded-lg border bg-surface py-1 text-sm shadow-xl">
                    {[
                      { label: 'Insert template', icon: Icon.Copy, help: HELP.uiInsertTemplate, disabled: !!busy || deploying || locked, onClick: () => setInsertTpl(true) },
                      { label: 'Save as template', icon: Icon.File, help: HELP.uiSaveTemplate, disabled: !!busy || nodes.length === 0, onClick: () => setSaveTpl(true) },
                      { label: 'Reset view', icon: Icon.Move, help: HELP.uiResetView, onClick: resetView },
                    ].map((it) => (
                      <button key={it.label} role="menuitem" type="button" disabled={it.disabled}
                        onClick={() => { setMoreOpen(false); it.onClick() }}
                        className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-fg hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-40">
                        <it.icon size={15} className="text-muted" /> {it.label}
                      </button>
                    ))}
                  </div>,
                  document.body,
                )
              )}
            </div>
          </div>
        </div>

        {issues && (
          <div className="ui-card absolute left-3 z-30 max-h-[45%] w-[min(560px,calc(100%-24px))] overflow-auto rounded-xl border bg-surface p-3"
            style={{ top: topInset }}>
            <div className="mb-2 flex items-center justify-between">
              <span className="text-xs font-semibold text-muted">Validation</span>
              <button onClick={() => setIssues(null)} className="text-xs text-muted hover:text-fg">dismiss</button>
            </div>
            <ul className="space-y-1.5">
              {issues.map((it, i) => (
                <li key={i} className="flex items-start gap-2 text-sm">
                  <Badge tone={it.level === 'error' ? 'danger' : it.level === 'warning' ? 'warning' : 'success'}>{it.level}</Badge>
                  <span className="min-w-0 flex-1 text-fg">
                    {it.message}
                    {/* A missing image DBCanvas can build itself. The server put the
                        catalogue id on the issue (see missingImageIssue), so this is
                        not the front end guessing from the message. */}
                    {it.image && <BuildImageRow id={it.image} onBuilt={runValidate} />}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}

        {/* canvas + node palette (docked left, or floating) — never squeezed to nothing by a
            wrapped toolbar; the window scrolls instead. */}
        <div className="relative flex min-h-0 flex-1">
        {tableView && (
          <div className="absolute inset-0 z-20 flex flex-col px-3 pb-3"
            style={{ paddingTop: topInset || 12, paddingRight: propsW ? propsW + 24 : 12 }}>
            <NodeTable
              nodes={nodes} frames={frames} edges={edges} depByNode={depByNode}
              live={liveOn ? live : null} lbs={liveOn ? liveLbs : null} liveOn={liveOn} onLiveOn={() => setLiveOn(true)}
              selectedId={selected?.kind === 'node' ? selected.id : null}
              typeLabel={(t) => NODE_TYPES[t]?.label || t}
              versionOf={(n) => deployedLabel(n.type, depByNode[n.id])}
              memberSub={(f, n) => frameMemberSub(f, n, nodes.filter((x) => x.frameId === f.id))}
              frameSub={(f, members) => frameSubLabel(f, members, depByNode)}
              onSelect={(id, kind = 'node') => setSelected({ kind, id })}
              onMenu={(e, id) => setMenu({ x: e.clientX, y: e.clientY, id })}
              onConsole={(id) => {
                const n = nodes.find((x) => x.id === id)
                openTerminal({ stackId: stack.id, nodeId: id, title: `${n?.label || 'node'} · root`, user: n?.type === 'pmm' ? '0' : undefined })
              }}
              webLinks={(n) => nodeWebLinks(n.type, depByNode[n.id])}
              onOpenWeb={(l) => (guest ? openInDesktop(l.url) : window.open(l.url, '_blank', 'noreferrer'))}
              onShowOnCanvas={(id) => { setLayout('canvas'); setTimeout(() => focusNode(id), 0) }}
            />
          </div>
        )}
        {libraryColumn && paletteDocked && !tableView && (
          <div ref={paletteDockRef} className={`flex w-[200px] shrink-0 flex-col overflow-hidden border bg-surface ui-card absolute left-3 z-30 rounded-2xl shadow-xl`}
            style={{ top: topInset, bottom: MINI_H + 24 }}>
            {paletteHeader(popOutPalette, HELP.uiDetachPanel, <Icon.PopOut size={14} />, null)}
            {paletteBody}
          </div>
        )}
        <div
          ref={wrapRef}
          onPointerDown={startPan}
          onPointerMove={(e) => { if (session.active && session.isDriver && wrapRef.current) session.publishCursor({ stackId, ...getWorld(e.clientX, e.clientY) }) }}
          onContextMenu={openAddMenu}
          // Claim file drags for the canvas so a miss lands nowhere instead of
          // making the browser navigate away from the designer to the file.
          onDragOver={(e) => { if (isFileDrag(e)) { e.preventDefault(); e.dataTransfer.dropEffect = 'none'; if (!fileDrag) setFileDrag(true) } }}
          onDragLeave={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) { setFileDrag(false); setDropNode(null) } }}
          onDrop={(e) => { if (isFileDrag(e)) { e.preventDefault(); setFileDrag(false); setDropNode(null) } }}
          className={`relative flex-1 overflow-hidden bg-bg ${tableView ? 'hidden' : ''}`}
          style={{ touchAction: 'none' }}
        >
          {multi.size > 0 && (
            <div className={`absolute bottom-20 left-1/2 z-30 flex -translate-x-1/2 items-center gap-2 rounded-lg border bg-surface px-3 py-1.5 text-sm shadow-lg`}
              onPointerDown={(e) => e.stopPropagation()} onContextMenu={(e) => e.stopPropagation()}>
              <span className="font-semibold">{multi.size} selected</span>
              <span className="max-w-[260px] truncate text-xs text-muted">{nodes.filter((n) => multi.has(n.id)).map((n) => n.label).join(', ')}</span>
              {['start', 'stop', 'restart'].map((act) => (
                <Button key={act} size="sm" variant="outline" disabled={!!multiBusy || locked || ![...multi].some((id) => depByNode[id])}
                  onClick={async () => {
                    setMultiBusy(act)
                    // One at a time, in canvas order: a cluster restarted all at once has no quorum.
                    for (const n of nodes.filter((x) => multi.has(x.id) && depByNode[x.id])) await nodeAction(n.id, act)
                    setMultiBusy('')
                  }}>
                  {multiBusy === act ? `${act[0].toUpperCase() + act.slice(1)}ing…` : act[0].toUpperCase() + act.slice(1)}
                </Button>
              ))}
              <Button size="sm" variant="ghost" onClick={() => setMulti(new Set())}>Clear</Button>
            </div>
          )}
          {findQ != null && (
            <div className="absolute left-1/2 top-3 z-30 flex -translate-x-1/2 items-center gap-1 rounded-lg border bg-surface px-2 py-1 shadow-lg"
              onPointerDown={(e) => e.stopPropagation()} onContextMenu={(e) => e.stopPropagation()}>
              <Icon.Search size={14} />
              <input autoFocus aria-label="Find on canvas" placeholder="Find a node, type or cluster" value={findQ}
                onChange={(e) => { setFindQ(e.target.value); setFindAt(-1) }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') { e.preventDefault(); findGo(e.shiftKey ? -1 : 1) }
                  if (e.key === 'Escape') { e.stopPropagation(); setFindQ(null) }
                }}
                className="w-56 bg-transparent px-1 py-0.5 text-sm outline-none" />
              <span className="min-w-[44px] text-right text-xs tabular-nums text-muted">
                {findQ.trim() ? (findHits.length ? `${Math.max(0, findAt) + 1} / ${findHits.length}` : 'none') : ''}
              </span>
              <button type="button" aria-label="Previous match" disabled={!findHits.length} onClick={() => findGo(-1)} className="rounded px-1 text-muted hover:bg-surface2">↑</button>
              <button type="button" aria-label="Next match" disabled={!findHits.length} onClick={() => findGo(1)} className="rounded px-1 text-muted hover:bg-surface2">↓</button>
              <button type="button" aria-label="Close find" onClick={() => setFindQ(null)} className="rounded p-0.5 text-muted hover:bg-surface2"><Icon.Close size={13} /></button>
            </div>
          )}
          {libraryColumn && !paletteDocked && (
            <div className={`absolute z-20 flex flex-col border bg-surface ui-card rounded-2xl shadow-2xl`}
              onPointerDown={(e) => e.stopPropagation()}
              onContextMenu={(e) => e.stopPropagation()}
              style={{ left: palettePos.x, top: palettePos.y, width: palettePos.w, height: palettePos.h, minWidth: 170, minHeight: 220, resize: 'both', overflow: 'hidden' }}>
              {paletteHeader(() => setPaletteDocked(true), HELP.uiDockPanel, <Icon.DockIn side="left" size={14} />, (e) => { e.stopPropagation(); e.preventDefault(); dragRef.current = { kind: 'palette', sx: e.clientX, sy: e.clientY, ox: palettePos.x, oy: palettePos.y, minY: topInset } })}
              {paletteBody}
            </div>
          )}
          {/* The canvas's ambient light — drawn only by a look that has one (Glass, index.css). */}
          <div className="stk-ambient pointer-events-none absolute inset-0" />
          <div
            className="pointer-events-none absolute inset-0"
            style={{
              backgroundImage: 'radial-gradient(var(--grid) 1.4px, transparent 1.4px)',
              backgroundSize: `${24 * view.z}px ${24 * view.z}px`,
              backgroundPosition: `${view.x}px ${view.y}px`,
            }}
          />
          <div className="absolute left-0 top-0 origin-top-left" style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.z})` }}>
            {session.active && !session.isDriver && session.cursor?.stackId === stackId && (
              // The driver's pointer, drawn at their canvas position and kept the same
              // size whatever the zoom.
              <div className="pointer-events-none absolute z-30 flex items-start gap-1 origin-top-left"
                style={{ left: session.cursor.x, top: session.cursor.y, transform: `scale(${1 / view.z})` }}>
                <Icon.Pointer size={18} className="text-primary" fill="currentColor" />
                <span className="mt-3 rounded bg-primary px-1.5 py-0.5 text-[11px] font-medium text-primary-fg shadow">{session.controllerName}</span>
              </div>
            )}
            <svg className="pointer-events-none absolute left-0 top-0 overflow-visible" width="1" height="1">
              <defs>
                <marker id="stk-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
                  <path d="M0,0 L10,5 L0,10 z" fill="context-stroke" />
                </marker>
                <marker id="stk-rel-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto">
                  <path d="M0,1 L9,5 L0,9" fill="none" stroke="context-stroke" strokeWidth="1.6" />
                </marker>
              </defs>
              {drawEdges('lines')}
              {connect && (
                <path d={edgePath(connect.from, 'right', connect.to, 'left')} fill="none" stroke="var(--primary)" strokeWidth="2" strokeDasharray="6 5" />
              )}
            </svg>

            {/* Cluster frames (PXC / ProxySQL), rendered behind nodes with their members */}
            {frames.map((f) => {
              const fdef = NODE_TYPES[f.type] || {}
              const on = selected?.kind === 'frame' && selected.id === f.id
              const kids = nodes.filter((n) => n.frameId === f.id)
              const col = frameColor(f)
              return (
                <div key={f.id} className="group absolute" style={{ left: f.x, top: f.y, width: f.w, height: f.h }}>
                  <div className="absolute inset-0 rounded-xl border-2 border-dashed"
                    style={{ borderColor: on ? 'var(--primary)' : col, background: `color-mix(in srgb, ${col} 7%, transparent)` }} />
                  <div
                    onPointerDown={(e) => startFrame(e, f.id)}
                    onContextMenu={(e) => { e.preventDefault(); e.stopPropagation(); setSelected({ kind: 'frame', id: f.id }) }}
                    className="absolute inset-x-0 top-0 flex cursor-grab items-center gap-2 rounded-t-xl px-2 active:cursor-grabbing"
                    style={{ height: FRAME_TITLE, background: `color-mix(in srgb, ${col} 18%, transparent)` }}
                  >
                    {/* The frame spins while any of its members is still being configured. A
                        Kubernetes cluster is configured as a whole — the seed restore is the
                        cluster's, not one pod's — so the cluster's own header is where that
                        belongs, and it stays visible when the frame is collapsed behind others. */}
                    {kids.some((n) => nodeConfiguring(depByNode[n.id]))
                      ? <Spinner size={15} />
                      : (
                        // The cluster's code, in the frame's colour, like its members' tiles.
                        <span role="img" aria-label={fdef.label || f.type}
                          className="flex h-5 min-w-[24px] shrink-0 items-center justify-center rounded-md px-1"
                          style={{ color: col, background: `color-mix(in srgb, ${col} 18%, transparent)` }}>
                          <NodeCode type={f.type} label={fdef.label} size={20} />
                        </span>
                      )}
                    <div className="min-w-0 flex-1 leading-tight">
                      {/* The frame is sized to fit both these lines (frameHeaderW), so the
                          name is never abbreviated: a name is what you are looking for, and
                          "clust…" answers nothing. Only the description truncates, and only
                          past FRAME_MAX_W — it is also in the frame's own form. */}
                      <div className="flex items-center gap-1 whitespace-nowrap text-xs font-semibold text-fg">{f.label}{errorSubjects.has(f.id) && <IssueDot />}</div>
                      <div className="truncate text-[10px] text-muted">{frameSubLabel(f, kids, depByNode)}</div>
                    </div>
                    {kids.some((n) => depByNode[n.id]?.state === 'running') && <BackupChip stackId={stackId} frame={f} />}
                    {liveOn && (() => {
                      const sick = kids.filter((n) => problemCount(live[n.id]) > 0)
                      const count = sick.reduce((t, n) => t + problemCount(live[n.id]), 0)
                      return <ProblemBadge count={count} title={sick.map((n) => n.label).join(', ')} />
                    })()}
                    {/* PS MongoDB has a fixed topology — no add/remove controls. */}
                    {f.type !== 'psmdb' && (
                      <div className="ml-auto flex items-center gap-0.5">
                        <button title={deploying ? 'Locked while deploying' : HELP.uiAddMember} disabled={deploying} onPointerDown={(e) => e.stopPropagation()} onClick={() => addFrameMember(f)}
                          className="rounded px-1.5 text-sm leading-none text-muted hover:bg-surface hover:text-fg disabled:opacity-30 disabled:hover:bg-transparent">+</button>
                        <button title={deploying ? 'Locked while deploying' : HELP.uiRemoveMember} disabled={deploying} onPointerDown={(e) => e.stopPropagation()} onClick={() => removePXCNode(f.id)}
                          className="rounded px-1.5 text-sm leading-none text-muted hover:bg-surface hover:text-fg disabled:opacity-30 disabled:hover:bg-transparent">−</button>
                      </div>
                    )}
                  </div>
                  {kids.map((n) => {
                    const non = selected?.kind === 'node' && selected.id === n.id
                    const dep = depByNode[n.id]
                    const arb = n.role === 'arbitrator'
                    const isPrimary = n.role === 'primary'
                    const sub = frameMemberSub(f, n, kids)
                    // Replicas are greyed so a read-only member reads as subordinate.
                    const barCol = (f.type === 'pxc' && arb) || (REPL_FRAME_TYPES.has(f.type) && !isPrimary) ? '#64748b' : col
                    // PXC and Percona Server replication members expose ports for
                    // cross-cluster replication links (the wrapper, not the clipped
                    // card, carries them so they sit outside the rounded border).
                    const canRepl = f.type === 'pxc' || f.type === 'mysql'
                    return (
                      <div key={n.id} className="group absolute"
                        style={{ left: n.x - f.x, top: n.y - f.y, width: PXC_NODE_W, height: memberH }}>
                        <div
                          onPointerDown={(e) => selectFrameNode(e, n.id)}
                          onContextMenu={(e) => openMenu(e, n.id)}
                          onDragOver={(e) => nodeDragOver(e, n.id)}
                          onDragLeave={(e) => nodeDragLeave(e, n.id)}
                          onDrop={(e) => nodeDrop(e, n.id)}
                          className={`stk-node absolute inset-0 flex cursor-pointer flex-col overflow-hidden rounded-lg border shadow-sm ${non ? 'ring-2 ring-primary' : ''} ${dropNode === n.id ? 'ring-2 ring-success' : ''}`}
                          style={{
                            // A faint wash of the member's engine (lib/engines.js), so a cluster
                            // reads as MySQL or MongoDB before any name is read.
                            background: `color-mix(in srgb, ${engineTone(n.type)} 6%, var(--surface))`,
                            ...(multi.has(n.id) ? { boxShadow: '0 0 0 3px var(--primary)' } : findSet.has(n.id) && !non ? { boxShadow: '0 0 0 3px color-mix(in srgb, var(--primary) 60%, transparent)' } : liveOn && !non ? { boxShadow: healthRing(live[n.id]) || undefined } : {}),
                          }}
                        >
                          <div className="h-1 w-full shrink-0" style={{ background: barCol }} />
                          {/* Name and status. The role and the version are in the
                              tooltip (memberCardTip): they were 9 and 10px here,
                              which is small enough to be decoration rather than
                              information. */}
                          <Hint
                            text={memberCardTip(f, n, dep, sub,
                              deployedLabel(n.type, dep) || (f.type === 'k3d' ? 'rancher/k3s' : ''),
                              archCardLabel(archFacts(n, system, f.arch || '')) || platform)}
                            placement="bottom" delay={CARD_TIP_DELAY} avoid={CARD_TIP_AVOID} display="flex" className={liveOn ? 'shrink-0' : 'min-h-0 flex-1'}
                          >
                            <div className="flex w-full items-center gap-1.5 px-2" style={liveOn ? { height: PXC_NODE_H - 4 } : undefined}>
                              <span data-engine-tile={tileGradient(n.type) ? '' : undefined} role="img" aria-label={NODE_TYPES[n.type]?.label || n.type}
                                className="flex h-5 min-w-[22px] shrink-0 items-center justify-center rounded-md border px-1" style={tileStyle(n.type)}>
                                <NodeCode type={n.type} label={NODE_TYPES[n.type]?.label} size={20} />
                              </span>
                              <span className="min-w-0 flex-1 truncate text-xs font-semibold text-fg">{n.label}</span>
                              {liveOn && <ProblemBadge count={problemCount(live[n.id])} title={(live[n.id]?.role?.problems || []).join('\n')} />}
                              {dep?.state === 'provisioning' ? (
                                <ProgressRing percent={dep.progress?.percent || 0} size={15} />
                              ) : nodeConfiguring(dep) ? (
                                // Container up, cluster not finished: a Kubernetes member spends
                                // minutes here while its operator builds the cluster, and a
                                // replica the whole of its seed restore.
                                <Spinner size={13} />
                              ) : dep ? (
                                <span className="h-2 w-2 shrink-0 rounded-full"
                                  style={{ background: (liveOn && healthDot(live[n.id])) || `var(--${DEPLOY_TONE[dep.state] === 'success' ? 'success' : dep.state === 'error' ? 'danger' : 'warning'})` }} />
                              ) : null}
                            </div>
                          </Hint>
                          {liveOn && !liveTables && <LiveStrip member data={live[n.id]} node={n} frame={f} />}
                        </div>
                        {canRepl && (
                          <PortHandles ownerId={n.id} connecting={!!connect} snapPort={connect?.targetId === n.id ? connect.targetPort : null} onStart={startConnect} />
                        )}
                      </div>
                    )
                  })}
                  {/* Association endpoints. Driven by the same set hitPort uses:
                      these two disagreed, so repmgr and Valkey cluster frames
                      were droppable but drew no handles — you could finish a
                      line onto them but never start one, and nothing on screen
                      said they were connectable at all. */}
                  {CONNECTABLE_FRAMES.has(f.type) && (
                    <PortHandles ownerId={f.id} connecting={!!connect} snapPort={connect?.targetId === f.id ? connect.targetPort : null} onStart={startConnect} />
                  )}
                  {tableMembers(f) > 0 && (
                    <div className="absolute left-0" style={{ top: f.h + TABLE_GAP }}>
                      <ClusterTable frame={f} members={kids} live={live}
                        selectedId={selected?.kind === 'node' ? selected.id : null}
                        onSelect={(id) => setSelected({ kind: 'node', id })} />
                    </div>
                  )}
                  {lbCount(f) > 0 && (
                    <div className="absolute left-0" style={{ top: f.h + TABLE_GAP }}>
                      <LBList lbs={liveLbs[f.id]} frame={f} />
                    </div>
                  )}
                </div>
              )
            })}

            <svg className="pointer-events-none absolute left-0 top-0 overflow-visible" width="1" height="1">
              {drawEdges('labels')}
            </svg>

            {nodes.filter((n) => !n.frameId).map((n) => {
              const def = NODE_TYPES[n.type] || NODE_TYPES.intranet
              const on = selected?.kind === 'node' && selected.id === n.id
              return (
                <div
                  key={n.id}
                  onPointerDown={(e) => startNode(e, n.id)}
                  onContextMenu={(e) => openMenu(e, n.id)}
                  onDragOver={(e) => nodeDragOver(e, n.id)}
                  onDragLeave={(e) => nodeDragLeave(e, n.id)}
                  onDrop={(e) => nodeDrop(e, n.id)}
                  className={`stk-node group absolute flex cursor-grab flex-col overflow-hidden rounded-xl border bg-surface shadow-sm active:cursor-grabbing ${on ? 'ring-2 ring-primary' : ''} ${dropNode === n.id ? 'ring-2 ring-success' : ''}`}
                  style={{ left: n.x, top: n.y, width: NODE_W, height: nodeH, boxShadow: multi.has(n.id) ? '0 0 0 3px var(--primary)' : findSet.has(n.id) && !on ? '0 0 0 3px color-mix(in srgb, var(--primary) 60%, transparent)' : liveOn && !on ? healthRing(live[n.id]) || undefined : undefined }}
                >
                  <div className="h-1 w-full shrink-0" style={{ background: def.color }} />
                  {/* One row: icon, name (and its type), status. Everything else is in the tooltip
                      — see nodeCardTip. A card is a thing on a diagram, and the
                      moment it carries three lines of prose it stops being one. */}
                  <Hint text={nodeCardTip(n, def, depByNode[n.id], archCardLabel(archFacts(n, system)) || platform)} placement="bottom" delay={CARD_TIP_DELAY} avoid={CARD_TIP_AVOID} display="flex" className={liveOn ? 'shrink-0' : 'min-h-0 flex-1'}>
                    <div className="flex w-full items-center gap-2.5 px-3" style={liveOn ? { height: NODE_H - 6 } : undefined}>
                      {/* The tile says which ENGINE (lib/engines.js, a validated set);
                          the stripe above keeps the catalogue's per-type colour. */}
                      <span data-engine-tile={tileGradient(n.type) ? '' : undefined} role="img" aria-label={def.label}
                        className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border" style={tileStyle(n.type)}>
                        <NodeCode type={n.type} label={def.label} size={32} />
                      </span>
                      <span className="min-w-0 flex-1 leading-tight">
                        <span className="flex items-center gap-1 truncate text-sm font-semibold text-fg"><span className="truncate">{n.label}</span>{errorSubjects.has(n.id) && <IssueDot />}</span>
                        <span className="block truncate text-[11px] text-muted">{deployedLabel(n.type, depByNode[n.id]) || distTypeLabel(n.type, n.distribution) || def.label}</span>
                      </span>
                      {liveOn && <ProblemBadge count={problemCount(live[n.id])} title={(live[n.id]?.role?.problems || []).join('\n')} />}
                      <span className="shrink-0"><NodeStatus dep={depByNode[n.id]} /></span>
                    </div>
                  </Hint>
                  {liveOn && <LiveStrip data={live[n.id]} node={n} frame={null} />}
                  {def.ports && (
                    <PortHandles ownerId={n.id} connecting={!!connect} snapPort={connect?.targetId === n.id ? connect.targetPort : null} onStart={startConnect} />
                  )}
                </div>
              )
            })}

            {/* Live replication that is not as designed: a replica following another member than
                its cluster's designed primary, or a source no replication line draws. What matches
                the design is shown on the design's own lines (their colour and lag), so the canvas
                stays quiet while everything is where it was put. Each arc gets its own depth under
                the cards, so two of them never sit on top of each other. */}
            {liveOn && (
              <svg className="pointer-events-none absolute left-0 top-0 overflow-visible" width="1" height="1">
                <defs>
                  <marker id="stk-live-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
                    <path d="M0,0 L10,5 L0,10 z" fill="context-stroke" />
                  </marker>
                </defs>
                {replDeviations().map((dv, i) => {
                  const a = rectOf(dv.src)
                  const b = rectOf(dv.dst)
                  if (!a || !b) return null
                  const x0 = a.x + a.w / 2, x1 = b.x + b.w / 2
                  const y0 = a.y + a.h, y1 = b.y + b.h
                  const dip = 22 + 16 * i + Math.min(40, Math.abs(x1 - x0) / 10)
                  const d = `M${x0},${y0} C${x0},${Math.max(y0, y1) + dip} ${x1},${Math.max(y0, y1) + dip} ${x1},${y1 + 2}`
                  return (
                    <path key={`live-${dv.src}-${dv.dst}`} d={d} fill="none" stroke="var(--warning)" strokeWidth="2" strokeLinecap="round"
                      strokeDasharray="5 4" markerEnd="url(#stk-live-arrow)" style={{ pointerEvents: 'stroke' }}>
                      <title>{dv.why}</title>
                    </path>
                  )
                })}
              </svg>
            )}
          </div>

          {liveOn && (
            <LiveOverlay nodes={nodes} frames={frames} view={view} live={live}
              sizes={{ node: [NODE_W, nodeH], member: [PXC_NODE_W, memberH] }}
              show={liveShow} pinned={livePinned} blocks={tableBlocks} offsets={liveOffsets}
              onClose={(id) => { if (livePinned.has(id)) togglePin(id); else setLiveDismissed(id) }}
              onPin={togglePin}
              onMove={(id, off) => setLiveOffsets((o) => ({ ...o, [id]: off }))} />
          )}

          {/* What Live made overlap, and the way out of it. */}
          {liveOn && liveOverlaps > 0 && (
            <div className="absolute left-1/2 top-3 z-20 flex -translate-x-1/2 items-center gap-2 rounded-lg border bg-surface/95 px-3 py-1.5 text-xs shadow-lg backdrop-blur"
              style={{ top: topInset }}
              onPointerDown={(e) => e.stopPropagation()}>
              <span className="text-warning">⚠</span>
              <span className="text-fg">With Live on, {liveOverlaps} {liveOverlaps === 1 ? 'pair of things overlaps' : 'pairs of things overlap'}.</span>
              <Button size="sm" variant="primary" disabled={locked} onClick={() => runFixLayout()}>Fix layout</Button>
            </div>
          )}

          {/* The legend swaps to the drop hint while files are being dragged over
              the canvas — saying it permanently pushes the line under the minimap. */}
          {fileDrag && (
            <div className="pointer-events-none absolute bottom-20 left-1/2 -translate-x-1/2 rounded-lg border bg-surface/80 px-3 py-2 text-xs text-muted backdrop-blur">
              {fileDrag
                ? 'Drop on a running node to copy the files into it'
                : 'Drag canvas to pan · scroll to zoom · drag a port to connect · right-click for actions'}
            </div>
          )}

          {/* The canvas's own tools as one floating pill, bottom centre — add a node,
              Live, zoom and reset. The legend is this pill's ? tooltip. */}
          {(
            <div role="toolbar" aria-label="Canvas tools"
              className="ui-card absolute bottom-3 left-1/2 z-30 flex -translate-x-1/2 items-center gap-0.5 rounded-full border bg-surface p-1 shadow-xl"
              onPointerDown={(e) => e.stopPropagation()} onContextMenu={(e) => e.stopPropagation()}>
              <button type="button" aria-label="Add a node" title="Add a node here (or right-click the canvas)"
                disabled={locked || deploying}
                onClick={() => { const r = wrapRef.current?.getBoundingClientRect(); if (r) openAddMenuAt(r.left + r.width / 2, r.top + r.height / 2) }}
                className="flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40">
                <Icon.Plus size={17} />
              </button>
              <span className="mx-1 h-5 w-px bg-border" />
              <button type="button" aria-pressed={liveOn} onClick={toggleLive} title={liveError ? `${HELP.uiLive} — ${liveError}` : HELP.uiLive}
                className={`flex h-9 items-center gap-2 rounded-full px-3 text-sm font-medium ${liveOn ? 'bg-success/15 text-success' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
                <span className={`h-1.5 w-1.5 rounded-full ${liveOn ? 'bg-success' : 'bg-muted'}`} style={liveOn ? { boxShadow: '0 0 8px var(--success)' } : undefined} />
                Live
              </button>
              <span className="mx-1 h-5 w-px bg-border" />
              <button type="button" aria-label="Zoom out" onClick={() => zoomBy(-1)}
                className="flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-surface2 hover:text-fg"><Icon.Minus size={16} /></button>
              <span className="w-12 text-center font-mono text-xs tabular-nums text-fg">{Math.round(view.z * 100)}%</span>
              <button type="button" aria-label="Zoom in" onClick={() => zoomBy(1)}
                className="flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-surface2 hover:text-fg"><Icon.Plus size={16} /></button>
              <button type="button" aria-label="Reset view" title={HELP.uiResetView} onClick={resetView}
                className="flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-surface2 hover:text-fg"><Icon.Move size={16} /></button>
              <span className="mx-1 h-5 w-px bg-border" />
              <span title="Drag canvas to pan · scroll to zoom · drag a port to connect · right-click for actions"
                className="flex h-9 w-9 cursor-help items-center justify-center rounded-full text-muted"><Icon.Help size={16} /></span>
            </div>
          )}

          {/* Top-centre: the bottom of the canvas already holds the legend on
              the left and the minimap on the right, and they collide there. */}
          {flash && (
            <div className={`pointer-events-none absolute top-3 left-1/2 max-w-[80%] -translate-x-1/2 rounded-lg border px-3 py-2 text-xs backdrop-blur ${flash.tone === 'err' ? 'border-danger/30 bg-danger/15 text-danger' : 'bg-surface/90 text-fg'}`}
              style={{ top: topInset + (liveOn && liveOverlaps > 0 ? 44 : 0) }}>
              {flash.text}
            </div>
          )}

          <Minimap nodes={nodes} view={view} setView={setView} wrapRef={wrapRef} selectedId={selected?.kind === 'node' ? selected.id : null} corner="left" />
        </div>
        </div>
      </div>

      <StackProperties
        liveIssues={liveIssues}
        overlay
        top={topInset}
        host={deployHost}
        locked={locked}
        lockedBy={session.controllerName}
        selected={selected}
        stackId={stack.id}
        nodes={nodes}
        edges={edges}
        frames={frames}
        depByNode={depByNode}
        patchNode={patchNode}
        patchFrame={patchFrame}
        patchEdge={patchEdge}
        deleteNode={deleteNode}
        deleteEdge={deleteEdge}
        deleteFrame={deleteFrame}
        resizeFrameMembers={resizeFrameMembers}
        rebuildMongoCluster={rebuildMongoCluster}
        live={liveOn ? live : null}
        deployOpen={deployPanel === 'open'}
        deployments={deployments}
        onDeployMinimize={() => setDeployPanel('min')}
        onWidth={setPropsW}
      />

      {menu && (
        <ContextMenu menu={menu} onClose={() => setMenu(null)} actions={nodeMenuActions(menu.id)} />
      )}

      {addMenu && (
        <ContextMenu menu={addMenu} onClose={() => setAddMenu(null)} actions={addMenuActions(addMenu.at)} />
      )}

      {drop && (
        <NodeDropMenu
          drop={drop}
          node={nodes.find((n) => n.id === drop.id)}
          onPick={runUpload}
          onClose={() => setDrop(null)}
        />
      )}

      {xfer && <UploadDialog xfer={xfer} onCancel={cancelUpload} onClose={() => setXfer(null)} />}

      {saveTpl && (
        <SaveTemplateModal
          defaultName={stack.name}
          design={{ nodes, edges, frames, view }}
          onClose={() => setSaveTpl(false)}
          onSaved={(t) => {
            setSaveTpl(false)
            onTemplatesChanged?.()
            setFlash({ tone: 'success', text: `Saved "${t.name}" as a template.` })
          }}
        />
      )}

      {insertTpl && (
        <InsertTemplateModal
          templates={templates}
          onClose={() => setInsertTpl(false)}
          onInsert={async (id) => { setInsertTpl(false); await applyTemplate(id) }}
        />
      )}

      {configNode && <ConfigModal dep={configNode} onClose={() => setConfigNode(null)} />}

      {replPrompt && (
        <ReplicationLinkModal
          prompt={replPrompt} nodes={nodes} frames={frames}
          onClose={() => setReplPrompt(null)}
          onChoose={(fromEnd, toEnd, mode) => { createReplEdge(fromEnd, toEnd, mode); setReplPrompt(null) }}
        />
      )}

      {healthTab && (
        <StackHistoryPanel stackId={stackId} nodes={nodes} alerts={stackAlerts} rules={alertRules} intervalSec={watchSec}
          tab={healthTab} setTab={setHealthTab} onClose={() => setHealthTab(null)} onRulesSaved={reloadAlerts}
          onSelectNode={focusNode}
          actions={{
            restart: (nid) => nodeAction(nid, 'restart'),
            rebuild: (nid) => setRebuildDlg({ nodeId: nid, label: nodes.find((n) => n.id === nid)?.label || nid }),
            activity: (nid) => { setHealthTab(null); setActivityDlg({ nodeId: nid }) },
            inspect: focusNode,
          }} />
      )}

      {rollingDlg && <RollingModal stackId={stack.id} nodeId={rollingDlg} onClose={() => setRollingDlg(null)} />}
      {activityDlg && (() => {
        const an = nodes.find((n) => n.id === activityDlg.nodeId)
        if (!an) return null
        const members = an.frameId ? nodes.filter((n) => n.frameId === an.frameId && n.type === an.type && n.role !== 'mongos') : [an]
        return (
          <ActivityPanel key={activityDlg.nodeId + (activityDlg.focus || '')} stackId={stack.id} node={an} members={members}
            focusSession={activityDlg.focus} nodeLabel={(id) => nodes.find((n) => n.id === id)?.label || id}
            onOpenNode={(nid, focus) => setActivityDlg({ nodeId: nid, focus })} onClose={() => setActivityDlg(null)} />
        )
      })()}
      {drillDlg && <DrillModal stackId={stack.id} nodeId={drillDlg} onClose={() => setDrillDlg(null)} />}
      {usersDlg && <DBUsersModal stackId={stack.id} nodeId={usersDlg} onClose={() => setUsersDlg(null)} />}
      {driftDlg && <DriftModal stackId={stack.id} nodeId={driftDlg} onClose={() => setDriftDlg(null)} />}

      {deployPreview && (
        <DeployPreviewModal p={deployPreview} busy={busy === 'deploy'} onConfirm={() => runDeploy(true)} onClose={() => setDeployPreview(null)} />
      )}

      {rebuildDlg && (
        <RebuildModal stackId={stack.id} nodeId={rebuildDlg.nodeId} label={rebuildDlg.label} onClose={() => setRebuildDlg(null)} />
      )}

      {switchDlg && (
        <SwitchoverModal dlg={switchDlg} onConfirm={runSwitch}
          onClose={() => { if (switchDlg.phase !== 'running') setSwitchDlg(null) }} />
      )}

      {confirmDel && (
        <DeleteConfirmModal
          info={confirmDel}
          onCancel={() => setConfirmDel(null)}
          onConfirm={() => { const fn = confirmDel.onConfirm; setConfirmDel(null); if (fn) fn() }}
        />
      )}

      {deployPanel === 'min' && createPortal(
        <button
          onClick={() => setDeployPanel('open')}
          className={`${deployHost ? 'absolute bottom-3 left-3' : 'fixed bottom-3'} z-40 flex items-center gap-2 rounded-lg border bg-surface px-3 py-2 text-sm shadow-lg hover:bg-surface2`}
          // Outside a window it is the page's corner, right of the icon rail.
          style={deployHost ? undefined : { left: 'calc(var(--rail-w, 0px) + 0.75rem)' }}
        >
          <Icon.Arrow size={16} /> Deployment
          {deployments.some((d) => d.state === 'pending' || d.state === 'provisioning') && (
            <span className="h-2 w-2 animate-pulse rounded-full bg-warning" />
          )}
        </button>,
        deployHost || document.body,
      )}
    </div>
  )
}

// onScreen keeps a floating panel's title bar reachable — its only handle, so once it is
// covered the panel cannot be dragged back. Not merely inside the viewport: the app header
// (z-50) and the icon rail are drawn over these panels (z-40), so the title bar stays below
// the one and right of the other, with a grab-width inside the right edge. Applied while
// dragging and again when drawing, so a position saved on a larger screen — or a window
// since made smaller — comes back into view instead of staying lost.
function onScreen(f) {
  const grab = 80
  const header = document.querySelector('[data-app-header]')?.getBoundingClientRect()
  const rail = document.querySelector('nav[aria-label="Main"]')?.getBoundingClientRect()
  const top = header && header.height ? Math.max(0, header.bottom) : 0
  const left = rail && rail.width ? rail.right : 0
  return {
    ...f,
    x: Math.min(Math.max(f.x, left), window.innerWidth - grab),
    y: Math.min(Math.max(f.y, top), Math.max(top, window.innerHeight - 40)),
  }
}

const DEPLOY_KEY = 'dbcanvas-deploy-layout'
function loadDeployLayout() {
  try { return { docked: true, height: 280, float: { x: 120, y: 120, w: 640, h: 360 }, ...JSON.parse(localStorage.getItem(DEPLOY_KEY) || '{}') } }
  catch { return { docked: true, height: 280, float: { x: 120, y: 120, w: 640, h: 360 } } }
}

// When docked (the default) the console lives at the bottom of the rightmost
// Properties column: `inline` renders it as an in-flow flex child of that column;
// if Properties is detached it falls back to a fixed panel pinned to the right
// edge bottom (`columnWidth` wide). Detached, it floats freely via a portal.
function DeploymentConsole({ deployments, nodes, onMinimize, inline = false, columnWidth = 320, host = null }) {
  const [layout, setLayout] = useState(loadDeployLayout)
  const drag = useRef(null)
  useEffect(() => { try { localStorage.setItem(DEPLOY_KEY, JSON.stringify(layout)) } catch { /* */ } }, [layout])

  useEffect(() => {
    const onMove = (e) => {
      const d = drag.current
      if (!d) return
      if (d.kind === 'height') setLayout((l) => ({ ...l, height: Math.min(Math.max(160, d.h0 + (d.y0 - e.clientY)), window.innerHeight - 80) }))
      else if (d.kind === 'move') setLayout((l) => ({ ...l, float: onScreen({ ...l.float, x: d.fx + (e.clientX - d.x0), y: d.fy + (e.clientY - d.y0) }) }))
      else if (d.kind === 'wh') setLayout((l) => ({ ...l, float: { ...l.float, w: Math.max(360, d.w0 + (e.clientX - d.x0)), h: Math.max(200, d.h0 + (e.clientY - d.y0)) } }))
    }
    const onUp = () => { drag.current = null }
    addEventListener('pointermove', onMove)
    addEventListener('pointerup', onUp)
    return () => { removeEventListener('pointermove', onMove); removeEventListener('pointerup', onUp) }
  }, [])

  const provisioning = deployments.some((d) => d.state === 'pending' || d.state === 'provisioning')
  const failed = deployments.filter((d) => d.state === 'error')
  const done = !provisioning && deployments.length > 0
  const label = (nid) => nodes.find((n) => n.id === nid)?.label || nid

  const detached = !layout.docked
  const float = onScreen(layout.float)
  let style, cls = 'z-40 flex flex-col border bg-surface shadow-2xl'
  if (detached) {
    style = { position: 'fixed', left: float.x, top: float.y, width: float.w, height: float.h }
  } else if (inline) {
    // in-flow child at the bottom of the Properties column
    style = { height: layout.height }
    cls += ' shrink-0 overflow-hidden rounded-xl'
  } else {
    // docked but Properties is detached: pin to the right-column bottom
    style = { position: 'fixed', right: 0, bottom: 0, width: columnWidth, height: layout.height }
    cls += ' overflow-hidden rounded-xl'
  }

  const node = (
    <div className={cls} style={style}>
      {!detached && (
        <div onPointerDown={(e) => { drag.current = { kind: 'height', y0: e.clientY, h0: layout.height } }}
          className="h-1.5 w-full cursor-ns-resize bg-border/60 hover:bg-primary" />
      )}
      <div
        className="flex items-center gap-2 border-b bg-surface2 px-3 py-1.5"
        onPointerDown={detached ? (e) => { if (e.target.closest('button')) return; drag.current = { kind: 'move', x0: e.clientX, y0: e.clientY, fx: float.x, fy: float.y } } : undefined}
        style={detached ? { cursor: 'move' } : undefined}
      >
        <span className="text-sm font-semibold">Deployment</span>
        {provisioning ? (
          <Badge tone="warning">provisioning…</Badge>
        ) : done ? (
          failed.length
            ? <Badge tone="danger">completed with errors — {failed.length} of {deployments.length} failed</Badge>
            : <Badge tone="success">deployment complete</Badge>
        ) : null}
        <div className="ml-auto flex items-center gap-1">
          <button title={detached ? HELP.uiDockPanel : HELP.uiDetachPanel} onClick={() => setLayout((l) => ({ ...l, docked: !l.docked }))}
            className="rounded p-1 text-muted hover:bg-surface hover:text-fg">{detached ? <Icon.DockIn size={14} /> : <Icon.PopOut size={14} />}</button>
          <button title="Minimize" onClick={onMinimize} className="rounded px-1.5 text-muted hover:bg-surface hover:text-fg">—</button>
        </div>
      </div>
      <div className="flex-1 space-y-3 overflow-auto p-3">
        {deployments.length === 0 && <div className="text-sm text-muted">No nodes deployed.</div>}
        {deployments.map((d) => {
          const p = d.progress || {}
          return (
            <div key={d.nodeId} className="rounded-lg border bg-bg p-2">
              <div className="mb-1 flex items-center gap-2 text-sm">
                <span className="font-medium">{label(d.nodeId)}</span>
                <Badge tone={DEPLOY_TONE[d.state] || 'muted'}>{d.state}</Badge>
                <span className="ml-auto text-xs text-muted">{p.phase || ''}</span>
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface2">
                <div className={`h-full transition-all ${d.state === 'error' ? 'bg-danger' : d.state === 'running' ? 'bg-success' : 'bg-warning'}`} style={{ width: `${p.percent || 0}%` }} />
              </div>
              {p.message && <div className={`mt-1 text-xs ${d.state === 'error' ? 'text-danger' : 'text-muted'}`}>{p.message}</div>}
              {Array.isArray(p.log) && p.log.length > 0 && (
                <pre className="mt-1.5 max-h-32 overflow-auto whitespace-pre-wrap wrap-anywhere rounded bg-surface2 p-1.5 text-[11px] leading-tight text-muted">{p.log.slice(-12).join('\n')}</pre>
              )}
            </div>
          )
        })}
      </div>
      {detached && (
        <div onPointerDown={(e) => { drag.current = { kind: 'wh', x0: e.clientX, y0: e.clientY, w0: layout.float.w, h0: layout.float.h } }}
          className="absolute bottom-0 right-0 h-4 w-4 cursor-nwse-resize text-muted">
          <svg viewBox="0 0 10 10" className="h-full w-full"><path d="M9 1 L1 9 M9 5 L5 9" stroke="currentColor" fill="none" /></svg>
        </div>
      )}
    </div>
  )

  // Inline docked → render in flow (the column positions it); otherwise (detached
  // float, or docked-while-Properties-detached) it's fixed, so it is portalled out.
  // Into the designer's window on the desktop (`host`), not <body>: the window layer
  // stacks above z-40, so from <body> the console sat behind its own window — and
  // behind it for good once that was maximized. Inside the window it rises and falls
  // with it; position: fixed still places it against the viewport, since the window
  // has no transform to become its containing block.
  return inline && !detached ? node : createPortal(node, host || document.body)
}

// DeleteConfirmModal guards deletion of a *deployed* node or cluster, whose containers
// and volumes are torn down in real time (and can't be undone).
// SWITCHABLE are the cluster types whose primary can be switched from the canvas
// (app/switchover.go switchKinds).
const SWITCHABLE = new Set(['mysql', 'mysqlcerepl', 'mariadbrepl', 'innodb', 'mysqlceinnodb', 'patroni', 'repmgr', 'pgstream', 'psmrs', 'psmdb'])
// REBUILDABLE are the clusters whose members can be re-copied from the primary (app/rebuild.go):
// every switchable one, and Galera, whose members rejoin with a full state transfer.
const REBUILDABLE = new Set([...SWITCHABLE, 'pxc', 'mariadbgalera'])
// ACTIVITY_TYPES are the nodes whose running sessions the Activity view reads (app/activity.go):
// every MySQL-family, PostgreSQL and MongoDB node, and the two proxies.
const ACTIVITY_TYPES = new Set(['ps', 'mysql', 'mysqlce', 'mysqlcerepl', 'mariadb', 'mariadbrepl', 'mariadbgalera', 'pxc', 'innodb', 'mysqlceinnodb',
  'pg', 'patroni', 'repmgr', 'pgstream', 'spock', 'psm', 'psmrs', 'psmdb', 'proxysql', 'pgbouncer'])

// DRIFT_FRAMES are the clusters whose members' settings can be compared (app/drift.go).
const DRIFT_FRAMES = new Set([...REBUILDABLE, 'spock', 'valkeycluster', 'valkey'])

// pmmFamily is which PMM service type a database node registers as.
function pmmFamily(type) {
  if (/valkey/.test(type)) return ''
  if (/^(pg|patroni|repmgr|spock)/.test(type)) return 'postgresql' // pg… covers pgstream
  if (/^psm|mongo/.test(type)) return 'mongodb'
  return 'mysql'
}

// PMMLinks opens this node's dashboards in the PMM server that monitors it — the node's or its
// cluster's PMM node — straight on its service (PMM registers each one under the node's name).
function PMMLinks({ node, frame, nodes, depByNode }) {
  const pmmId = node.pmmNodeId || frame?.pmmNodeId
  const fam = pmmFamily(node.type)
  const pmm = pmmId && nodes.find((n) => n.id === pmmId)
  const cfg = pmm && depByNode[pmm.id]?.state === 'running' ? depByNode[pmm.id]?.config || {} : null
  if (!fam || !cfg) return null
  const host = location.hostname
  const base = cfg.httpsPort ? `https://${host}:${cfg.httpsPort}` : cfg.httpPort ? `http://${host}:${cfg.httpPort}` : ''
  if (!base) return null
  const svc = encodeURIComponent(node.label)
  const links = [
    [`${fam === 'mysql' ? 'MySQL' : fam === 'postgresql' ? 'PostgreSQL' : 'MongoDB'} summary`, `${base}/graph/d/${fam}-instance-summary/${fam}-instance-summary?var-service_name=${svc}`],
    ['Query Analytics', `${base}/graph/d/pmm-qan/pmm-query-analytics?var-service_name=${svc}`],
  ]
  return (
    <div className="flex flex-wrap items-center gap-2 border-t pt-2 text-[11px]">
      <span className="text-[10px] font-semibold tracking-wide text-muted">PMM · {pmm.label}</span>
      {links.map(([label, url]) => (
        <a key={label} href={url} target="_blank" rel="noreferrer" className="text-primary underline-offset-2 hover:underline">{label} ↗</a>
      ))}
    </div>
  )
}

// genPassword makes a password the accounts dialog can paste anywhere: letters and digits only.
function genPassword() {
  const a = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
  const b = new Uint32Array(20)
  crypto.getRandomValues(b)
  return [...b].map((x) => a[x % a.length]).join('')
}

// DBUsersModal is a cluster's database accounts (app/dbusers.go): each one with the members
// that have it, and whether its password is the same on all of them; creating, rotating and
// dropping one happens on the primary, and the answer says which members it reached.
function DBUsersModal({ stackId, nodeId, onClose }) {
  const [dialog, ask] = useDialog()
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [form, setForm] = useState({ name: '', host: '%', database: '', privilege: 'readwrite', password: genPassword() })
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState(null)
  const [showInternal, setShowInternal] = useState(false)
  const load = useCallback(async () => {
    try { setData(await stackApi.dbUsers(stackId, nodeId)); setErr('') } catch (e) { setErr(e.message) }
  }, [stackId, nodeId])
  useEffect(() => { load() }, [load])
  const run = async (body, label) => {
    setBusy(true); setResult(null); setErr('')
    try {
      const r = await stackApi.dbUsersChange(stackId, nodeId, body)
      setResult({ label, ...r })
      await load()
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const mysql = data && !['patroni', 'repmgr', 'pgstream', 'mongo'].includes(data.kind)
  const members = data?.members || []
  const users = (data?.users || []).filter((u) => showInternal || !u.internal)
  const who = (u) => (data?.kind === 'mongo' ? `${u.db}.${u.name}` : u.host ? `${u.name}@${u.host}` : u.name)
  const set = (k, v) => setForm((f) => ({ ...f, [k]: v }))
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="flex max-h-[88vh] w-full max-w-4xl flex-col rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <div className="mb-2 flex items-center gap-2">
          <h3 className="text-sm font-semibold">Database users</h3>
          {data && <span className="text-xs text-muted">changes are made on {members.find((m) => m.nodeId === data.primary)?.label} and replicated</span>}
          <span className="flex-1" />
          <label className="flex items-center gap-1 text-xs text-muted"><input type="checkbox" checked={showInternal} onChange={(e) => setShowInternal(e.target.checked)} /> show DBCanvas&apos;s own</label>
        </div>
        {!data && !err && <div className="text-xs text-muted">Asking every member…</div>}
        {err && <div className="mb-2 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger">{err}</div>}
        {result && (
          <div className="mb-2 rounded-lg border px-3 py-2 text-xs" style={{ borderColor: `color-mix(in srgb, var(--${result.missing?.length ? 'warning' : 'success'}) 40%, transparent)` }}>
            {result.label} on {result.on}. {result.missing?.length ? <span style={{ color: 'var(--warning)' }}>Not yet on {result.missing.join(', ')} — is replication running there?</span> : <span style={{ color: 'var(--success)' }}>Confirmed on every member: {result.confirmed.join(', ')}.</span>}
          </div>
        )}
        {data && (
          <div className="min-h-0 flex-1 space-y-3 overflow-auto">
            <div className="overflow-hidden rounded-lg border">
              <table className="w-full border-collapse text-[11px]">
                <thead><tr className="bg-surface2 text-left text-muted">
                  <th className="px-2 py-1 font-semibold">ACCOUNT</th><th className="px-2 py-1 font-semibold">MAY</th>
                  {members.map((m) => <th key={m.nodeId} className="px-2 py-1 text-center font-semibold" title={m.error || undefined}>{m.label}{m.error ? ' ⚠' : ''}</th>)}
                  <th />
                </tr></thead>
                <tbody>
                  {users.map((u) => (
                    <tr key={who(u)} className="border-t">
                      <td className="px-2 py-1 font-mono">{who(u)}</td>
                      <td className="max-w-[200px] truncate px-2 py-1 text-muted" title={u.roles}>{u.roles || '—'}</td>
                      {members.map((m) => {
                        const has = u.on.includes(m.nodeId)
                        const diff = u.differs?.includes(m.nodeId)
                        return (
                          <td key={m.nodeId} className="px-2 py-1 text-center"
                            title={m.error ? m.error : !has ? 'Not on this member' : diff ? 'Its password differs from the primary\'s' : 'Present, same password'}
                            style={{ color: m.error ? 'var(--muted)' : !has ? 'var(--danger)' : diff ? 'var(--warning)' : 'var(--success)' }}>
                            {m.error ? '?' : !has ? '✕' : diff ? '≠' : '✓'}
                          </td>
                        )
                      })}
                      <td className="whitespace-nowrap px-2 py-1 text-right">
                        <button type="button" disabled={busy} className="rounded px-1.5 text-primary hover:underline"
                          onClick={async () => {
                            const pw = await ask.prompt({ title: `New password for ${who(u)}`, label: 'Copy it now — it is not shown again', defaultValue: genPassword(), confirmLabel: 'Set password' })
                            if (pw) run({ action: 'password', name: u.name, host: u.host, database: u.db === 'admin' ? '' : u.db, password: pw }, `Password changed for ${who(u)}`)
                          }}>Rotate</button>
                        <button type="button" disabled={busy || u.internal} className="rounded px-1.5 text-danger hover:underline disabled:opacity-30"
                          onClick={async () => {
                            if (await ask.confirm({ title: `Drop ${who(u)}?`, body: 'It is dropped on the primary, and replication drops it on every member.', confirmLabel: 'Drop', danger: true }))
                              run({ action: 'drop', name: u.name, host: u.host, database: u.db === 'admin' ? '' : u.db }, `Dropped ${who(u)}`)
                          }}>Drop</button>
                      </td>
                    </tr>
                  ))}
                  {!users.length && <tr><td colSpan={members.length + 3} className="px-2 py-3 text-center text-muted">No accounts besides the server&apos;s and DBCanvas&apos;s own.</td></tr>}
                </tbody>
              </table>
            </div>
            <div className="rounded-lg border p-3">
              <div className="mb-2 text-xs font-semibold">New account</div>
              <div className="flex flex-wrap items-end gap-2 text-xs">
                <label className="flex flex-col gap-0.5"><span className="text-muted">Name</span>
                  <input value={form.name} onChange={(e) => set('name', e.target.value)} className="w-32 rounded border bg-bg px-2 py-1" /></label>
                {mysql && <label className="flex flex-col gap-0.5"><span className="text-muted">From host</span>
                  <input value={form.host} onChange={(e) => set('host', e.target.value)} className="w-28 rounded border bg-bg px-2 py-1" /></label>}
                {data.kind !== 'patroni' && data.kind !== 'repmgr' && data.kind !== 'pgstream' && <label className="flex flex-col gap-0.5"><span className="text-muted">Database (empty: all)</span>
                  <input value={form.database} onChange={(e) => set('database', e.target.value)} className="w-32 rounded border bg-bg px-2 py-1" /></label>}
                <label className="flex flex-col gap-0.5"><span className="text-muted">May</span>
                  <select value={form.privilege} onChange={(e) => set('privilege', e.target.value)} className="rounded border bg-bg px-2 py-1">
                    <option value="readonly">read</option><option value="readwrite">read and write</option><option value="admin">administer</option>
                  </select></label>
                <label className="flex flex-col gap-0.5"><span className="text-muted">Password</span>
                  <input value={form.password} onChange={(e) => set('password', e.target.value)} className="w-48 rounded border bg-bg px-2 py-1 font-mono" /></label>
                <Button size="sm" disabled={busy || !form.name} onClick={() => run({ action: 'create', ...form }, `Created ${form.name}`)}>{busy ? 'Working…' : 'Create'}</Button>
              </div>
            </div>
          </div>
        )}
        <div className="mt-3 flex justify-end"><Button size="sm" variant="ghost" onClick={onClose}>Close</Button></div>
        {dialog}
      </div>
    </div>,
    document.body,
  )
}

// DrillModal runs a failure drill (app/drills.go): which ones this cluster offers, and once one is
// running, its checklist — each step ticked off by what the watcher saw happen.
function DrillModal({ stackId, nodeId, onClose, onChanged }) {
  const [info, setInfo] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const load = useCallback(async () => {
    try { setInfo(await stackApi.drillInfo(stackId, nodeId)); setErr('') } catch (e) { setErr(e.message) }
  }, [stackId, nodeId])
  useEffect(() => { load() }, [load])
  const d = info?.drill
  useEffect(() => {
    if (!d || d.endedAt) return undefined
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  }, [d, load])
  const start = async (kind) => {
    setBusy(true); setErr('')
    try { await stackApi.drillStart(stackId, nodeId, kind); await load(); onChanged?.() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const finish = async () => {
    setBusy(true)
    try { await stackApi.drillEnd(stackId); onChanged?.(); onClose() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const done = d ? d.steps.filter((x) => x.done).length : 0
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-lg rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-2 text-sm font-semibold">{d ? `Drill: ${d.cluster} — ${done} of ${d.steps.length}` : 'Failure drill'}</h3>
        {!info && !err && <div className="text-xs text-muted">Asking the cluster…</div>}
        {err && <p className="mb-2 text-xs text-danger">{err}</p>}
        {info && !d && (
          <div className="space-y-2">
            <p className="text-xs text-muted">The fault is real: nothing is simulated, and the alerts, the failover and the recovery are the cluster&apos;s own. Do it where losing a few seconds of writes is fine.</p>
            {(info.offered || []).map((k) => (
              <div key={k.kind} className="rounded-lg border p-3">
                <div className="text-sm font-medium">{k.title}</div>
                <div className="mb-2 text-xs text-muted">{k.about}</div>
                <Button size="sm" variant="danger" disabled={busy} onClick={() => start(k.kind)}>{busy ? 'Starting…' : 'Start the drill'}</Button>
              </div>
            ))}
            {!info.offered?.length && <p className="text-xs text-muted">{info.reason || 'No drill is offered for this cluster yet.'}</p>}
          </div>
        )}
        {d && (
          <ol className="mb-3 space-y-2">
            {d.steps.map((x, i) => (
              <li key={i} className="flex gap-2 text-sm">
                <span className="mt-0.5 shrink-0 text-base leading-none" style={{ color: x.done ? 'var(--success)' : 'var(--muted)' }}>{x.done ? '☑' : '☐'}</span>
                <div>
                  <div className={x.done ? '' : 'text-fg'}>{x.text}{x.done && x.at ? <span className="ml-2 text-xs text-muted">after {Math.max(0, x.at - d.startedAt)}s</span> : null}</div>
                  {!x.done && x.hint && <div className="text-xs text-muted">{x.hint}</div>}
                </div>
              </li>
            ))}
          </ol>
        )}
        {d?.endedAt ? <p className="mb-2 text-xs" style={{ color: 'var(--success)' }}>Every step done in {d.endedAt - d.startedAt}s.</p> : null}
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>
          {d && <Button size="sm" variant="outline" disabled={busy} onClick={finish}>Finish drill</Button>}
        </div>
      </div>
    </div>,
    document.body,
  )
}

// DeployPreviewModal is what Deploy would do to a stack that is already deployed, before it does
// it: the destructive parts first and in colour, then what is only added.
function DeployPreviewModal({ p, busy, onConfirm, onClose }) {
  const nothing = !p.remove.length && !p.create.length && !p.recreate.length && !p.rebuild.length && !p.join?.length && !p.refused?.length
  const refused = p.refused || []
  const destructive = p.remove.length + p.recreate.length
  const group = (title, items, tone) => items.length > 0 && (
    <div>
      <div className="mb-1 text-xs font-semibold" style={tone ? { color: `var(--${tone})` } : undefined}>{title} ({items.length})</div>
      <ul className="space-y-1 rounded-lg border bg-bg p-2 text-xs">
        {items.map((it) => (
          <li key={it.nodeId}>
            <span className="font-semibold">{it.label}</span>
            {it.cluster && <span className="text-muted"> · {it.cluster}</span>}
            <div className="text-[11px] text-muted">{it.why}</div>
          </li>
        ))}
      </ul>
    </div>
  )
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="flex max-h-[85vh] w-full max-w-lg flex-col rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-1 text-sm font-semibold">{nothing ? 'Nothing to deploy' : 'What this deploy will do'}</h3>
        <p className="mb-3 text-xs text-muted">
          {nothing
            ? `Every node is built, and a deploy leaves running and stopped nodes alone — settings changed on them since are not applied by it.`
            : `${p.unchanged} running or stopped node${p.unchanged === 1 ? ' is' : 's are'} left alone. Settings changed on them are not applied by a deploy.`}
        </p>
        <div className="min-h-0 flex-1 space-y-3 overflow-auto">
          {refused.map((r) => (
            <div key={r} className="rounded-lg border px-3 py-2 text-xs" style={{ borderColor: 'color-mix(in srgb, var(--danger) 40%, transparent)', color: 'var(--danger)' }}>{r}</div>
          ))}
          {group('Joins its running cluster', p.join || [], 'primary')}
          {group('Rebuilt — holds only configuration', p.rebuild, 'warning')}
          {group('Removed', p.remove, 'danger')}
          {group('Provisioned again from scratch', p.recreate, 'warning')}
          {group('Created', p.create, '')}
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onClose}>{nothing ? 'Close' : 'Cancel'}</Button>
          {!nothing && !refused.length && (
            <Button size="sm" variant={destructive ? 'danger' : 'primary'} disabled={busy} onClick={onConfirm}>
              {busy ? 'Deploying…' : destructive ? `Deploy — ${destructive} node${destructive === 1 ? '' : 's'} rebuilt or removed` : 'Deploy'}
            </Button>
          )}
        </div>
      </div>
    </div>,
    document.body,
  )
}

// RollingModal restarts a whole cluster one member at a time (app/rolling.go) and follows it.
function RollingModal({ stackId, nodeId, onClose }) {
  const [info, setInfo] = useState(null)
  const [err, setErr] = useState('')
  const [switchover, setSwitchover] = useState(true)
  const [starting, setStarting] = useState(false)
  const load = useCallback(async () => {
    try { setInfo(await stackApi.rollingInfo(stackId, nodeId)) } catch (e) { setErr(e.message) }
  }, [stackId, nodeId])
  useEffect(() => { load() }, [load])
  const job = info?.job
  const running = job?.state === 'running'
  useEffect(() => {
    if (!running) return undefined
    const t = setInterval(load, 2000)
    return () => clearInterval(t)
  }, [running, load])
  const start = async () => {
    setStarting(true); setErr('')
    try { const r = await stackApi.rollingRestart(stackId, nodeId, info.canSwitch && switchover); setInfo((p) => ({ ...p, job: r.job })) } catch (e) { setErr(e.message) } finally { setStarting(false) }
  }
  const recent = job && (running || job.endedAt > Date.now() / 1000 - 3600)
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-lg rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-2 text-sm font-semibold">
          {running ? `Restarting ${info.cluster} member by member…` : recent && job.state === 'done' ? `${info.cluster} was restarted` : recent && job.state === 'failed' ? 'Rolling restart stopped' : `Rolling restart of ${info?.cluster || 'the cluster'}?`}
        </h3>
        {!info && !err && <div className="text-xs text-muted">Asking the cluster…</div>}
        {info && !info.supported && <p className="mb-3 text-xs text-muted">{info.reason}</p>}
        {info?.supported && !running && (
          <div className="mb-3 space-y-2 text-xs">
            <p className="text-muted">
              {info.kind === 'galera'
                ? `Each of the ${info.members} members is restarted in turn, and the next waits until it is Synced again.`
                : `The replicas are restarted first, one at a time, each back and caught up before the next. Then the primary.`}
              {' '}It stops at the first member that does not come back, leaving the rest untouched.
            </p>
            {info.canSwitch && (
              <label className="flex items-start gap-2">
                <input type="checkbox" checked={switchover} onChange={(e) => setSwitchover(e.target.checked)} className="mt-0.5" />
                <span>Hand the primary to a restarted replica first, so writes pause for seconds instead of a restart. The old primary comes back as a replica.</span>
              </label>
            )}
          </div>
        )}
        {running && (
          <div className="mb-2 flex items-center gap-2 text-xs text-muted">
            <span className="h-3 w-3 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
            Closing this does not stop it — the notification bell says when it ends.
          </div>
        )}
        {recent && job.error && <p className="mb-2 text-xs text-danger">{job.error}</p>}
        {recent && job.steps?.length > 0 && (
          <ol className="mb-4 max-h-64 space-y-0.5 overflow-auto rounded-lg border bg-bg px-3 py-2 font-mono text-[11px] leading-snug">
            {job.steps.map((s, i) => <li key={i} className="whitespace-pre-wrap">{s}</li>)}
          </ol>
        )}
        {err && <p className="mb-2 text-xs text-danger">{err}</p>}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onClose}>{running || recent ? 'Close' : 'Cancel'}</Button>
          {info?.supported && !running && <Button size="sm" disabled={starting} onClick={start}>{starting ? 'Starting…' : 'Restart member by member'}</Button>}
        </div>
      </div>
    </div>,
    document.body,
  )
}

// DriftModal lays the settings that differ across a cluster's members side by side
// (app/drift.go): what is meant to be alike and is not first, then what differs by role.
function DriftModal({ stackId, nodeId, onClose }) {
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [q, setQ] = useState('')
  useEffect(() => { stackApi.configDrift(stackId, nodeId).then(setData).catch((e) => setErr(e.message)) }, [stackId, nodeId])
  const members = data?.members || []
  const rows = (data?.diffs || []).filter((r) => !q || r.name.toLowerCase().includes(q.toLowerCase()))
  const drift = rows.filter((r) => !r.expected)
  const role = rows.filter((r) => r.expected)
  const table = (list) => (
    <table className="w-full border-collapse text-[11px]">
      <thead><tr className="bg-surface2 text-left text-muted">
        <th className="px-2 py-1 font-semibold">SETTING</th>
        {members.map((m) => <th key={m.nodeId} className="px-2 py-1 font-semibold">{m.label}</th>)}
      </tr></thead>
      <tbody>
        {list.map((r) => {
          const counts = {}
          for (const v of Object.values(r.values)) counts[v] = (counts[v] || 0) + 1
          const common = Object.entries(counts).sort((a, b) => b[1] - a[1])[0]?.[0]
          return (
            <tr key={r.name} className="border-t align-top">
              <td className="px-2 py-1 font-mono">{r.name}</td>
              {members.map((m) => {
                const v = r.values[m.nodeId]
                const odd = v != null && v !== common && !r.expected
                return <td key={m.nodeId} className="max-w-[220px] break-all px-2 py-1 font-mono" style={odd ? { color: 'var(--warning)', fontWeight: 600 } : undefined}>{v ?? '—'}</td>
              })}
            </tr>
          )
        })}
      </tbody>
    </table>
  )
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="flex max-h-[85vh] w-full max-w-4xl flex-col rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <div className="mb-2 flex items-center gap-2">
          <h3 className="text-sm font-semibold">Configuration across the cluster</h3>
          <span className="flex-1" />
          <input aria-label="Filter settings" placeholder="Filter settings" value={q} onChange={(e) => setQ(e.target.value)} className="w-48 rounded-md border bg-bg px-2 py-1 text-xs" />
        </div>
        {!data && !err && <div className="text-xs text-muted">Asking every member…</div>}
        {err && <div className="text-xs text-danger">{err}</div>}
        {data && (
          <div className="min-h-0 flex-1 space-y-4 overflow-auto">
            <p className="text-xs text-muted">
              {members.map((m) => `${m.label}: ${m.error ? 'did not answer — ' + m.error : m.count + ' settings'}`).join(' · ')}.
              {' '}Identity settings (server ids, UUIDs, host names) are left out; a member's own host name inside a value reads &lt;host&gt;.
            </p>
            <div>
              <div className="mb-1 text-xs font-semibold">{drift.length ? `${drift.length} setting${drift.length === 1 ? '' : 's'} differ` : 'No drift: every compared setting is the same on every member.'}</div>
              {drift.length > 0 && <div className="overflow-hidden rounded-lg border">{table(drift)}</div>}
            </div>
            {role.length > 0 && (
              <div>
                <div className="mb-1 text-xs font-semibold text-muted">Different by role, as expected</div>
                <div className="overflow-hidden rounded-lg border opacity-80">{table(role)}</div>
              </div>
            )}
          </div>
        )}
        <div className="mt-3 flex justify-end"><Button size="sm" variant="ghost" onClick={onClose}>Close</Button></div>
      </div>
    </div>,
    document.body,
  )
}

// RebuildModal shows how a member would be rebuilt and from which node, asks, then follows the
// background job step by step until it ends. Closing it does not stop the rebuild; opening it
// again on the same node picks the job up.
function RebuildModal({ stackId, nodeId, label, onClose }) {
  const [info, setInfo] = useState(null)
  const [err, setErr] = useState('')
  const [starting, setStarting] = useState(false)
  const load = useCallback(async (jobOnly) => {
    try { setInfo(await stackApi.rebuildInfo(stackId, nodeId, jobOnly)) } catch (e) { setErr(e.message) }
  }, [stackId, nodeId])
  useEffect(() => { load(false) }, [load])
  const job = info?.job
  const running = job?.state === 'running'
  useEffect(() => {
    if (!running) return undefined
    const t = setInterval(() => load(true), 2000)
    return () => clearInterval(t)
  }, [running, load])
  const plan = info?.plan
  const start = async () => {
    setStarting(true); setErr('')
    try { const r = await stackApi.rebuild(stackId, nodeId); setInfo((p) => ({ ...p, job: r.job })) } catch (e) { setErr(e.message) } finally { setStarting(false) }
  }
  const showJob = job && (running || !plan || job.endedAt > Date.now() / 1000 - 3600)
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-lg rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-2 text-sm font-semibold">
          {running ? `Rebuilding ${label}…` : job?.state === 'done' && showJob ? `${label} was rebuilt` : job?.state === 'failed' && showJob ? `Rebuilding ${label} failed` : `Rebuild ${label} from the primary?`}
        </h3>
        {!info && !err && <div className="text-xs text-muted">Asking the cluster…</div>}
        {plan && !running && (
          plan.supported ? (
            <div className="mb-3 space-y-2 text-xs">
              <p><span className="text-muted">Copies from </span><span className="font-semibold">{plan.from}</span></p>
              <p className="text-muted">{plan.method}</p>
              {plan.warning && <p style={{ color: 'var(--warning)' }}>{plan.warning}</p>}
              <p className="rounded-lg border px-2 py-1.5" style={{ borderColor: 'color-mix(in srgb, var(--danger) 35%, transparent)', color: 'var(--danger)' }}>
                Everything on {label} is replaced by the copy. It does not serve reads until it has caught up.
              </p>
            </div>
          ) : <p className="mb-3 text-xs text-muted">{plan.reason}</p>
        )}
        {running && (
          <div className="mb-2 flex items-center gap-2 text-xs text-muted">
            <span className="h-3 w-3 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
            Copying from {job.from}. Closing this does not stop it — the notification bell says when it ends.
          </div>
        )}
        {showJob && job.error && <p className="mb-2 text-xs text-danger">{job.error}</p>}
        {showJob && job.steps?.length > 0 && (
          <ol className="mb-4 max-h-64 space-y-0.5 overflow-auto rounded-lg border bg-bg px-3 py-2 font-mono text-[11px] leading-snug">
            {job.steps.map((s, i) => <li key={i}>{s}</li>)}
          </ol>
        )}
        {err && <p className="mb-2 text-xs text-danger">{err}</p>}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onClose}>{running || (showJob && job.state !== 'running') ? 'Close' : 'Cancel'}</Button>
          {plan?.supported && !running && (
            <Button size="sm" disabled={starting} onClick={start}>{starting ? 'Starting…' : `Rebuild ${label}`}</Button>
          )}
        </div>
      </div>
    </div>,
    document.body,
  )
}

// SwitchoverModal asks before switching a primary, waits through it (it can take a minute — a
// repmgr switchover restarts the old primary), and shows what was done, step by step.
function SwitchoverModal({ dlg, onConfirm, onClose }) {
  const { phase, target, from, steps = [], error } = dlg
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-md rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-1 text-sm font-semibold">
          {phase === 'done' ? `${target} is the primary` : phase === 'failed' ? 'Switchover failed' : `Make ${target} the primary?`}
        </h3>
        {phase === 'confirm' && (
          <p className="mb-4 text-xs text-muted">
            <span className="font-semibold text-fg">{from}</span> stops taking writes and becomes a replica of{' '}
            <span className="font-semibold text-fg">{target}</span>. Writes pause for a few seconds while every replica
            catches up; nothing is switched until they have. Proxies follow the new primary by themselves, and the
            design is updated to match.
          </p>
        )}
        {phase === 'running' && (
          <div className="mb-2 flex items-center gap-2 text-xs text-muted">
            <span className="h-3 w-3 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
            Switching — this can take up to a minute. Leaving the page does not stop it.
          </div>
        )}
        {phase === 'failed' && <p className="mb-2 text-xs text-danger">{error}</p>}
        {steps.length > 0 && (
          <ol className="mb-4 max-h-64 list-decimal space-y-0.5 overflow-auto rounded-lg border bg-bg py-2 pl-7 pr-3 text-[11px] leading-snug">
            {steps.map((s, i) => <li key={i}>{s}</li>)}
          </ol>
        )}
        <div className="flex justify-end gap-2">
          {phase === 'confirm' && <Button variant="ghost" size="sm" onClick={onClose}>Cancel</Button>}
          {phase === 'confirm' && <Button size="sm" onClick={onConfirm}>Make {target} primary</Button>}
          {(phase === 'done' || phase === 'failed') && <Button size="sm" onClick={onClose}>Close</Button>}
        </div>
      </div>
    </div>,
    document.body,
  )
}

function DeleteConfirmModal({ info, onCancel, onConfirm }) {
  const isFrame = info.kind === 'frame'
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onCancel}>
      <div className="w-full max-w-sm rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <h3 className="mb-1 text-sm font-semibold">Delete {isFrame ? 'cluster' : 'node'} “{info.label}”?</h3>
        <p className="mb-4 text-xs text-muted">
          {isFrame
            ? <>This cluster has {info.count} deployed node{info.count === 1 ? '' : 's'}. Deleting it will <span className="font-semibold text-danger">permanently remove</span> their containers and volumes.</>
            : <>This node is deployed. Deleting it will <span className="font-semibold text-danger">permanently remove</span> its container and volumes.</>}
          {' '}This can’t be undone.
        </p>
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onCancel}>Cancel</Button>
          <Button variant="danger" size="sm" onClick={onConfirm}>Delete</Button>
        </div>
      </div>
    </div>,
    document.body,
  )
}

function ConfigModal({ dep, onClose }) {
  let cfg = {}
  try { cfg = typeof dep.config === 'string' ? JSON.parse(dep.config) : dep.config || {} } catch { cfg = {} }
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-md rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-sm font-semibold">Node profile</h3>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
        <dl className="space-y-1.5 text-sm">
          <Row k="FQDN" v={cfg.fqdn} />
          <Row k="Domain" v={cfg.domain} />
          <Row k="Base DN" v={cfg.baseDN} />
          <Row k="LDAP admin" v={cfg.ldapAdminDN} />
          <Row k="OS / arch" v={cfg.os ? `${cfg.os} · ${cfg.arch || ''}` : ''} />
          <Row k="Network alias" v={cfg.alias} />
          <Row k={nodeHandleLabel(dep)} v={nodeHandle(dep)} />
        </dl>
        {Array.isArray(cfg.services) && (
          <div className="mt-3">
            <div className="mb-1 text-xs font-medium text-muted">Services</div>
            <div className="flex flex-wrap gap-1">
              {cfg.services.map((s) => <Badge key={s} tone="primary">{s}</Badge>)}
            </div>
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}

function Row({ k, v }) {
  return (
    <div className="flex justify-between gap-3">
      <dt className="text-muted">{k}</dt>
      <dd className="truncate font-mono text-xs text-fg">{v || '—'}</dd>
    </div>
  )
}

// PMMOptions renders the PMM-only node settings: minor-version picker (from the
// version catalogue), admin password (auto-generated when
// empty), and the Intranet-CA certificate toggle.
function PMMOptions({ n, nodes = [], patchNode, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.pmmCatalog().then((c) => { if (alive) setCat(c) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [])
  const versions = cat?.versions || []
  const defaultTag = cat?.defaultTag || '3'
  return (
    <>
      <Field
        label="PMM version"
        hint={deployed ? 'Locked — the node is deployed.' : `Default is the rolling latest (percona/pmm-server:${defaultTag}). Pick a minor version to pin it.`}
      >
        <select
          className={`${inputCls} ${deployed ? 'opacity-70' : ''}`}
          value={n.version || ''}
          disabled={deployed}
          onChange={(e) => patchNode(n.id, { version: e.target.value })}
        >
          <option value="">latest ({defaultTag})</option>
          {versions.map((v) => (
            <option key={v} value={v}>{v}</option>
          ))}
        </select>
      </Field>
      <Field
        label="Admin password"
        hint={deployed ? 'Set at deploy time.' : 'Leave empty to use PMM_ADMIN_PASSWORD (dbcanvas passwords).'}
      >
        <input
          className={`${inputCls} ${deployed ? 'opacity-70' : ''}`}
          value={n.adminPassword || ''}
          disabled={deployed}
          placeholder="(PMM_ADMIN_PASSWORD)"
          onChange={(e) => patchNode(n.id, { adminPassword: e.target.value })}
        />
      </Field>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input
          type="checkbox"
          checked={!!n.generateCert}
          disabled={deployed}
          onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })}
        />
        <span>Generate nginx certificate from Intranet CA</span><Help text={HELP.generateCert} />
      </label>
      {n.generateCert && !deployed && (
        <p className="text-xs text-muted">
          Requires an Intranet node in the stack. New certs are written to <span className="font-mono">/srv/nginx</span> at deploy.
        </p>
      )}
      <DirectoryAuthFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} kerberos={false} />
      <KeycloakOidcFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} label="Single sign-on with Keycloak (Grafana OAuth)" />
    </>
  )
}

// ------------------------------------------------------------- PXC cluster forms

// PXCFrameForm edits a PXC cluster frame: version/OS/platform, credentials,
// monitoring/proxy/GTID/TLS options, and shows quorum guidance.
function PXCFrameForm({ frame: f, stackId, nodes, frameNodes, patchFrame, deleteFrame, deployed, running }) {
  const [cat, setCat] = useState(null)
  const [monBusy, setMonBusy] = useState(false)
  const [monMsg, setMonMsg] = useState('')
  const [monErr, setMonErr] = useState('')
  useEffect(() => {
    let alive = true
    stackApi.pxcCatalog(f.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [f.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.pxcMajor]) || []

  // Cascade-normalize the selection: when OS (or a higher-level field) changes, the
  // dependent fields may become invalid for the new OS (e.g. osVersion stays "9"
  // under ubuntu), leaving major/minor empty. Snap each invalid field to the first
  // valid option for the current catalog, in one pass, until everything is valid.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(f.osVersion) ? f.osVersion : (osVersions[0] ?? f.osVersion)
    if (osVer !== f.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === f.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(f.pxcMajor) ? f.pxcMajor : (majorList[0] ?? f.pxcMajor)
    if (major !== f.pxcMajor) patch.pxcMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (f.pxcVersion && !minorList.includes(f.pxcVersion)) patch.pxcVersion = ''
    if (Object.keys(patch).length) patchFrame(f.id, patch)
  }, [imgs, f.id, f.os, f.osVersion, f.pxcMajor, f.pxcVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const regulars = frameNodes.filter((n) => n.role !== 'arbitrator').length
  const total = frameNodes.length

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">PXC</span>
        <Badge tone="primary">{total} node{total === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PXC major" help={HELP.major('PXC')}>
          <select className={`${inputCls} ${lock}`} value={f.pxcMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { pxcMajor: e.target.value, pxcVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="PXC minor version" help={HELP.minor('PXC')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.pxcVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { pxcVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint={running ? 'Pick a PMM node (or none), then apply to the running cluster.' : 'Optional — registers the cluster with a PMM node.'}>
        <select className={inputCls} value={f.pmmNodeId || ''} onChange={(e) => { patchFrame(f.id, { pmmNodeId: e.target.value }); setMonMsg(''); setMonErr('') }}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      {running && (
        <div className="space-y-1.5 rounded-lg border border-dashed p-2">
          <div className="text-xs text-muted">Applies PMM monitoring to the running data nodes now (installs pmm-client and registers, or deregisters when set to none).</div>
          {monErr && <div className="rounded border border-danger/30 bg-danger/15 px-2 py-1 text-xs text-danger">{monErr}</div>}
          {monMsg && <div className="rounded border border-success/30 bg-success/15 px-2 py-1 text-xs text-success">{monMsg}</div>}
          <Button size="sm" className="w-full" disabled={monBusy}
            onClick={async () => {
              setMonBusy(true); setMonErr(''); setMonMsg('')
              try {
                const r = await frameApi(stackId, f.id).setMonitoring(f.pmmNodeId || '')
                setMonMsg(f.pmmNodeId ? `Monitoring enabled (${r.updated} node${r.updated === 1 ? '' : 's'}).` : `Monitoring disabled (${r.updated} node${r.updated === 1 ? '' : 's'}).`)
              } catch (e) { setMonErr(e.message) } finally { setMonBusy(false) }
            }}>
            {monBusy ? 'Applying…' : (f.pmmNodeId ? 'Apply PMM monitoring' : 'Disable PMM monitoring')}
          </Button>
        </div>
      )}

      {/* No "Monitored by (Orchestrator)" picker here, unlike the replication frames.
          Orchestrator discovers a replication tree and fails it over; a PXC cluster
          elects its own primary, so it had nothing to manage — see orchestratableFrame
          in app/orchestrator.go, which no longer accepts this frame type. */}

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for egress</span><Help text={HELP.proxy} />
      </label>
      <DBFileToolChecks obj={f} onPatch={(p) => patchFrame(f.id, p)} galera cluster deployed={deployed} />
      <MySQLTuningFields obj={f} onPatch={(p) => patchFrame(f.id, p)} deployed={deployed} cluster />
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={f.gtid !== false} disabled={deployed} onChange={(e) => patchFrame(f.id, { gtid: e.target.checked })} />
        <span>Enable GTID</span><Help text={HELP.gtid} />
      </label>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      {/* Logins are a cluster setting: every member gets the plugins (clusterauth.go). */}
      <DirectoryAuthFields node={f} nodes={nodes} patchNode={patchFrame} deployed={deployed} kerberos={false} />
      <KeycloakOidcFields node={f} nodes={nodes} patchNode={patchFrame} deployed={deployed}
        label="Token login with Keycloak (auth_openid_connect)" pin={PXC_OIDC_PIN} />

      <XtraBackupOptions v={f} nodes={nodes} patch={(p) => patchFrame(f.id, p)} />
      <FrameVaultFields frame={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} />

      {(regulars < 3 || total % 2 === 0) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {regulars < 3 && <div>For HA, use at least 3 regular nodes ({regulars} now).</div>}
          {total % 2 === 0 && <div>An odd number of nodes keeps quorum on a split network ({total} now).</div>}
        </div>
      )}
      {regulars === 0 && (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">At least one regular (data) node is required.</div>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// PXCNodeForm edits a single PXC cluster member: role and host port export.
function PXCNodeForm({ node: n, frame, nodes, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack.">
        <input className={`${inputCls} opacity-70`} value={n.label} readOnly />
      </Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <Field label="Role" help={HELP.role} hint={deployed ? 'Locked — the node is deployed.' : 'Arbitrator (garbd) votes for quorum but stores no data.'}>
        <select className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.role || 'regular'} disabled={deployed} onChange={(e) => patchNode(n.id, { role: e.target.value })}>
          <option value="regular">regular (data node)</option>
          <option value="arbitrator">arbitrator (garbd)</option>
        </select>
      </Field>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export DB port to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={inputCls} value={n.exportHostPort || 0}
            disabled={deployed} onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// MySQLFrameForm edits a MySQL replication frame: catalog-driven OS/version +
// Percona Server major/minor, replication mode, root password, PMM/proxy/GTID/cert.
function MySQLFrameForm({ frame: f, stackId, nodes, frames, edges, patchFrame, deleteFrame, deployed, running }) {
  const [cat, setCat] = useState(null)
  const [orchBusy, setOrchBusy] = useState(false)
  const [orchMsg, setOrchMsg] = useState('')
  const [orchErr, setOrchErr] = useState('')
  useEffect(() => {
    let alive = true
    stackApi.psCatalog(f.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [f.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.psMajor]) || []

  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(f.osVersion) ? f.osVersion : (osVersions[0] ?? f.osVersion)
    if (osVer !== f.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === f.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(f.psMajor) ? f.psMajor : (majorList[0] ?? f.psMajor)
    if (major !== f.psMajor) patch.psMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (f.psVersion && !minorList.includes(f.psVersion)) patch.psVersion = ''
    if (Object.keys(patch).length) patchFrame(f.id, patch)
  }, [imgs, f.id, f.os, f.osVersion, f.psMajor, f.psVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const orchestratorNodes = nodes.filter((x) => x.type === 'orchestrator')
  const members = nodes.filter((x) => x.frameId === f.id)
  const primaries = members.filter((x) => x.role === 'primary').length
  const secondaries = members.length - primaries

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Percona Server Replication</span>
        <Badge tone="primary">{members.length} node{members.length === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="Percona Server major" help={HELP.major('Percona Server')}>
          <select className={`${inputCls} ${lock}`} value={f.psMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { psMajor: e.target.value, psVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Percona Server minor version" help={HELP.minor('Percona Server')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.psVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { psVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Replication mode" help={HELP.replMode} hint={deployed ? 'Locked.' : 'Semi-sync waits for a replica ack on commit.'}>
        <select className={`${inputCls} ${lock}`} value={f.replMode || 'async'} disabled={deployed} onChange={(e) => patchFrame(f.id, { replMode: e.target.value })}>
          <option value="async">normal (asynchronous)</option>
          <option value="semisync">semi-synchronous</option>
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each node with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (Orchestrator)" help={HELP.orchestrator} hint={running ? 'Pick an Orchestrator node (or none), then apply to the running cluster.' : 'Optional — seeds topology discovery on an Orchestrator node.'}>
        <select className={inputCls} value={f.orchestratorNodeId || ''} onChange={(e) => { patchFrame(f.id, { orchestratorNodeId: e.target.value }); setOrchMsg(''); setOrchErr('') }}>
          <option value="">none</option>
          {orchestratorNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      {running && (
        <div className="space-y-1.5 rounded-lg border border-dashed p-2">
          <div className="text-xs text-muted">Seeds/refreshes topology discovery on the Orchestrator node now (clearing it just stops re-seeding — Orchestrator itself isn't asked to forget the cluster).</div>
          {orchErr && <div className="rounded border border-danger/30 bg-danger/15 px-2 py-1 text-xs text-danger">{orchErr}</div>}
          {orchMsg && <div className="rounded border border-success/30 bg-success/15 px-2 py-1 text-xs text-success">{orchMsg}</div>}
          <Button size="sm" className="w-full" disabled={orchBusy}
            onClick={async () => {
              setOrchBusy(true); setOrchErr(''); setOrchMsg('')
              try {
                const r = await frameApi(stackId, f.id).setOrchestrator(f.orchestratorNodeId || '')
                setOrchMsg(f.orchestratorNodeId ? `Discovery seeded (${r.updated} node${r.updated === 1 ? '' : 's'}).` : `Link cleared (${r.updated} node${r.updated === 1 ? '' : 's'}).`)
              } catch (e) { setOrchErr(e.message) } finally { setOrchBusy(false) }
            }}>
            {orchBusy ? 'Applying…' : (f.orchestratorNodeId ? 'Apply Orchestrator discovery' : 'Clear Orchestrator link')}
          </Button>
        </div>
      )}

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <DBFileToolChecks obj={f} onPatch={(p) => patchFrame(f.id, p)} cluster deployed={deployed} />
      <MySQLTuningFields obj={f} onPatch={(p) => patchFrame(f.id, p)} deployed={deployed} cluster />
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={f.gtid !== false} disabled={deployed} onChange={(e) => patchFrame(f.id, { gtid: e.target.checked })} />
        <span>Enable GTID (required for auto-positioning)</span><Help text={HELP.gtid} />
      </label>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      {/* Logins are a cluster setting: every member gets the plugins (clusterauth.go). */}
      <DirectoryAuthFields node={f} nodes={nodes} patchNode={patchFrame} deployed={deployed} kerberos={false}
        ldapBlocked={(f.psMajor || '8.0') === '5.7' ? 'Percona Server 5.7 has no authentication_ldap_simple — choose 8.0 or newer for LDAP.' : ''} />
      <KeycloakOidcFields node={f} nodes={nodes} patchNode={patchFrame} deployed={deployed}
        label="Token login with Keycloak (auth_openid_connect)" pin={PS_REPL_OIDC_PIN} />

      <XtraBackupOptions v={f} nodes={nodes} patch={(p) => patchFrame(f.id, p)} />
      <FrameVaultFields frame={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} />

      {(primaries !== 1 || secondaries === 0) && (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          {primaries !== 1 && <div>Exactly one node must be the primary ({primaries} now).</div>}
          {secondaries === 0 && <div>At least one secondary is required.</div>}
        </div>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// MySQLMemberForm edits a MySQL replication member: its role (choosing primary
// auto-demotes the current primary) and host-port export.
function MySQLMemberForm({ node: n, frame, nodes, patchNode, dep, deployed }) {
  const setRole = (role) => {
    if (role === 'primary') {
      // Exactly one primary: demote any other primary in this frame.
      for (const m of nodes) {
        if (m.frameId === n.frameId && m.id !== n.id && m.role === 'primary') patchNode(m.id, { role: 'secondary' })
      }
    }
    patchNode(n.id, { role })
  }
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <Field label="Role" help={HELP.role} hint={deployed ? 'Locked — the node is deployed.' : 'There is always exactly one primary; the rest are read-only secondaries.'}>
        <select className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.role || 'secondary'} disabled={deployed} onChange={(e) => setRole(e.target.value)}>
          <option value="primary">primary (read/write)</option>
          <option value="secondary">secondary (read-only)</option>
        </select>
      </Field>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export DB port (3306) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// DirectoryAuthFields renders the "Directory authentication" design block shared by the
// standalone Percona Server / PostgreSQL / PSMDB forms: an LDAP toggle, a directory picker
// (Intranet OpenLDAP or Samba AD DC nodes in the stack), and — when kerberos is allowed and
// a Samba directory is chosen — a Kerberos (GSSAPI) toggle. `ldapBlocked` / `kerberosBlocked`
// (messages) grey out the matching toggle when another feature on the node rules it out.
function DirectoryAuthFields({ node: n, nodes, patchNode, deployed, kerberos, ldapBlocked, kerberosBlocked }) {
  const dirs = nodes.filter((x) => x.type === 'intranet' || x.type === 'sambaad')
  const hasSamba = nodes.some((x) => x.type === 'sambaad')
  const noLdap = deployed || dirs.length === 0 || !!ldapBlocked
  const noKerberos = deployed || !hasSamba || !!kerberosBlocked
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Directory authentication</div>
      {/* LDAP — against a chosen Intranet or Samba directory */}
      <label className={`flex items-center gap-2 text-sm ${noLdap ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.ldapAuth} disabled={noLdap}
          onChange={(e) => patchNode(n.id, { ldapAuth: e.target.checked })} />
        <span>Integrate with LDAP</span><Help text={HELP.ldap} />
      </label>
      {ldapBlocked && <p className="text-xs text-muted">{ldapBlocked}</p>}
      {dirs.length === 0 && <p className="text-xs text-muted">Add an Intranet or Samba AD DC node to enable LDAP login.</p>}
      {n.ldapAuth && dirs.length > 0 && (
        <Field label="Directory" help={HELP.ldapDirectory}>
          <select className={inputCls} value={n.ldapDirNodeId || ''} disabled={deployed}
            onChange={(e) => patchNode(n.id, { ldapDirNodeId: e.target.value })}>
            <option value="">— select —</option>
            {dirs.map((d) => <option key={d.id} value={d.id}>{d.label} ({d.type === 'sambaad' ? 'Samba AD' : 'Intranet LDAP'})</option>)}
          </select>
        </Field>
      )}
      {/* Kerberos — independent of LDAP; requires a Samba AD DC node in the stack */}
      {kerberos && (
        <>
          <label className={`flex items-center gap-2 text-sm ${noKerberos ? 'opacity-70' : ''}`}>
            <input type="checkbox" checked={!!n.kerberosAuth} disabled={noKerberos}
              onChange={(e) => patchNode(n.id, { kerberosAuth: e.target.checked })} />
            <span>Kerberos (GSSAPI) single sign-on</span><Help text={HELP.kerberos} />
          </label>
          {kerberosBlocked && <p className="text-xs text-muted">{kerberosBlocked}</p>}
          {!hasSamba && <p className="text-xs text-muted">Add a Samba AD DC node to enable Kerberos SSO.</p>}
        </>
      )}
    </div>
  )
}

// pg_tde's majors, minors and package come from the PPG component table (lib/ppgComponents.js,
// app/ppgcomponents.go). Unlike the Keycloak pins above, ticking encryption does NOT move the node
// onto a supported version — the PostgreSQL version is usually the point of the node, so the
// toggle stays off until the version agrees rather than quietly changing it underneath.

// KeyringFileOption is data-at-rest encryption with a keyring FILE on the server itself
// (app/keyringfile.go) — Percona Server, PXC and MySQL Community. It needs no OpenBao node, and it
// is exclusive with one: ticking it clears the OpenBao link, and ticking OpenBao clears it. The
// series decides the keyring: the keyring_file plugin on 5.7 / 8.0, component_keyring_file on
// 8.4 / 9.7, where the plugin no longer exists. `patch` takes a partial object.
export function KeyringFileOption({ obj, patch, deployed, major, version = '', cluster = false, pxc = false }) {
  const features = useMySQLFeatures()
  const modern = mysqlHas(features, 'keyring_components', major, '').ok
  const dte = mysqlHas(features, 'default_table_encryption', major, version).ok
  const where = modern ? '/var/lib/mysql-keyring/component_keyring_file' : '/var/lib/mysql-keyring/keyring'
  return (
    <>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!obj.keyringFile} disabled={deployed}
          onChange={(e) => patch(e.target.checked
            ? { keyringFile: true, enableVault: false, openbaoNodeId: '' }
            : { keyringFile: false })} />
        <span>Encrypt with a keyring file</span><Help text={HELP.keyringFile} />
      </label>
      {obj.keyringFile && (
        <>
          <p className="text-xs text-muted">
            {cluster ? 'Every member gets ' : 'The server gets '}
            <span className="font-mono">{modern ? 'component_keyring_file' : 'the keyring_file plugin'}</span>
            {modern ? ' (declared by the global manifest beside mysqld)' : ' (loaded with early-plugin-load)'}, staged
            before mysqld first starts, with its master keys in <span className="font-mono">{where}</span>
            {cluster ? ' — a keyring of its own, since keys never travel between members' : ''}.{' '}
            {!dte
              ? <>This release has no <span className="font-mono">default_table_encryption</span>, so tables are encrypted with an explicit <span className="font-mono">ENCRYPTION=&apos;Y&apos;</span>.</>
              : <><span className="font-mono">default_table_encryption=ON</span> is set, so new tables are encrypted without asking.</>}
          </p>
          {pxc && (
            <p className="text-xs text-muted">
              Cluster traffic is encrypted too, as with OpenBao: PXC&apos;s SST refuses an unencrypted channel once a
              keyring is configured. The cluster gets one shared Intranet-CA certificate and{' '}
              <span className="font-mono">pxc_encrypt_cluster_traffic=ON</span>; per-node certificates are skipped.
            </p>
          )}
          <p className="text-xs text-muted">
            The key file lives on the same disk as the data: it protects a copied data directory, not the host.
            XtraBackup backups work with it: a backup carries its tablespace keys under a transition key DBCanvas keeps,
            and a restore writes a new master key into each member&apos;s own keyring.
          </p>
        </>
      )}
    </>
  )
}

// MYSQL_ENCRYPTION_EXTRAS are what a keyring-encrypted server can encrypt besides tables
// (app/mysqlencryption.go). `features` are the mysql-features keys each option needs.
const MYSQL_ENCRYPTION_EXTRAS = [
  { field: 'encryptBinlog', label: 'Encrypt binary and relay logs', vars: 'binlog_encryption', features: ['binlog_encryption'] },
  { field: 'encryptRedoUndo', label: 'Encrypt redo and undo logs', vars: 'innodb_redo_log_encrypt, innodb_undo_log_encrypt', features: ['innodb_redo_log_encrypt', 'innodb_undo_log_encrypt'] },
  { field: 'encryptTemp', label: 'Encrypt temporary tablespaces', vars: 'innodb_temp_tablespace_encrypt', features: ['innodb_temp_tablespace_encrypt'] },
]

// EncryptionExtras offers them under a keyring, each greyed out (with the reason) where the
// release lacks the option, from the server's feature table. Binary log encryption is also
// refused with XtraBackup point-in-time restore, whose replay reads binary log files with
// mysqlbinlog; the validator has the last word on both.
export function EncryptionExtras({ obj, patch, deployed, major, version = '', community = false }) {
  const features = useMySQLFeatures()
  const pitr = !!(obj.useXtraBackup && obj.xbPitr)
  return (
    <div className="space-y-1">
      <div className="text-xs text-muted">Also encrypt, with the same keyring:</div>
      {MYSQL_ENCRYPTION_EXTRAS.map((x) => {
        const why = x.features.map((k) => mysqlHas(features, k, major, version, community)).find((r) => !r.ok)?.why || ''
        const clash = x.field === 'encryptBinlog' && pitr
          ? 'Not with XtraBackup point-in-time restore: its replay cannot read an encrypted binary log file.'
          : ''
        const off = deployed || (!!why && !obj[x.field])
        return (
          <div key={x.field}>
            <label className={`flex items-center gap-2 text-sm ${off ? 'opacity-70' : ''}`}>
              <input type="checkbox" checked={!!obj[x.field]} disabled={off}
                onChange={(e) => patch({ [x.field]: e.target.checked })} />
              <span>{x.label}</span>
              <span className="font-mono text-xs text-muted">{x.vars}</span>
            </label>
            {why && <p className="text-xs text-muted">{why}.</p>}
            {obj[x.field] && clash && <p className="text-xs text-danger">{clash}</p>}
          </div>
        )
      })}
    </div>
  )
}

// KeyringFileFields is KeyringFileOption in the form's encryption box, for the MySQL Community
// forms, which have no OpenBao option (Oracle's packages ship no vault keyring).
export function KeyringFileFields(props) {
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Data-at-rest encryption</div>
      <KeyringFileOption {...props} />
      {props.obj.keyringFile && (
        <EncryptionExtras obj={props.obj} patch={props.patch} deployed={props.deployed} major={props.major} version={props.version} community />
      )}
    </div>
  )
}

// VaultFields renders the "Data-at-rest encryption" block shared by the standalone Percona
// Server, PSMDB and PostgreSQL forms: a toggle + an OpenBao-node picker. How the engine is wired
// depends on its version, which is worth saying out loud here — the keyring_vault *component*
// only exists from Percona Server 8.4; 5.7 and 8.0 use the keyring_vault *plugin*; and
// PostgreSQL uses pg_tde, which is not a config file at all but a SQL-registered key provider.
// OpenBao is a per-stack singleton, so there is nothing to pick: the toggle links the node to
// the one OpenBao on the canvas (and clears the link when turned off).
function VaultFields({ node: n, nodes, patchNode, deployed }) {
  const bao = nodes.find((x) => x.type === 'openbao')
  const isPg = n.type === 'pg'
  const tde = ppgAvailable(usePPGComponents(), 'pg_tde', n)
  const pgOk = !isPg || tde.ok
  const none = deployed || !bao || !pgOk
  const maj = n.psMajor || '8.0'
  const features = useMySQLFeatures()
  const method = isPg
    ? 'pg_tde, as a global key provider (vault_v2, KV v2)'
    : n.type === 'psm'
      ? 'mongod security.vault (KV v2)'
      : mysqlHas(features, 'keyring_components', maj, '').ok
        ? 'component_keyring_vault (KV v2)'
        : maj === '5.7'
          ? 'keyring_vault plugin (KV v1 — 5.7 predates the v2 API)'
          : 'keyring_vault plugin (KV v2)'
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Data-at-rest encryption</div>
      <label className={`flex items-center gap-2 text-sm ${none ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.enableVault} disabled={none}
          onChange={(e) => patchNode(n.id, {
            enableVault: e.target.checked,
            openbaoNodeId: e.target.checked ? (bao?.id ?? '') : '',
            ...(e.target.checked && n.keyringFile ? { keyringFile: false } : {}),
          })} />
        <span>Encrypt with OpenBao</span><Help text={HELP.vault} />
      </label>
      {!bao && <p className="text-xs text-muted">Add the OpenBao node to key encryption to it.</p>}
      {n.type === 'ps' && (
        <KeyringFileOption obj={n} patch={(p) => patchNode(n.id, p)} deployed={deployed} major={maj} version={n.psVersion || ''} />
      )}
      {n.type === 'ps' && (n.keyringFile || (n.enableVault && bao)) && (
        <EncryptionExtras obj={n} patch={(p) => patchNode(n.id, p)} deployed={deployed} major={maj} version={n.psVersion || ''} />
      )}
      {isPg && !pgOk && (
        <p className="text-xs text-muted">
          Encryption at rest for PostgreSQL is <span className="font-mono">pg_tde</span>: {tde.why}. Change the
          PostgreSQL version above to turn it on.
        </p>
      )}
      {n.enableVault && bao && isPg && pgOk && <TDEWalOption obj={n} patch={patchNode} deployed={deployed} />}
      {n.enableVault && bao && isPg && (
        <p className="text-xs text-muted">
          At deploy DBCanvas finds the <span className="font-mono">pg_tde</span> build this server can load — the one
          bundled with it up to 17.6, otherwise the newest <span className="font-mono">{tde.pkg}</span> that loads, tried
          in a scratch cluster first, since each server build accepts only some of them — preloads{' '}
          <span className="font-mono">pg_tde</span>, writes the OpenBao token to a postgres-owned file, registers the
          provider with <span className="font-mono">pg_tde_add_global_key_provider_vault_v2()</span> and sets a
          default principal key. The extension is created in <span className="font-mono">template1</span> as well as{' '}
          <span className="font-mono">postgres</span>, and{' '}
          <span className="font-mono">default_table_access_method</span> becomes{' '}
          <span className="font-mono">tde_heap</span> — so tables created here are encrypted without asking. A
          database made from <span className="font-mono">template0</span> still needs its own{' '}
          <span className="font-mono">CREATE EXTENSION pg_tde</span>.
        </p>
      )}
      {n.enableVault && bao && isPg && (
        <p className="text-xs text-muted">
          WAL encryption (<span className="font-mono">pg_tde.wal_encrypt</span>) is not turned on: it needs{' '}
          <span className="font-mono">pg_tde_archive_decrypt</span> in{' '}
          <span className="font-mono">archive_command</span>, which conflicts with the pgBackRest archiving this
          node sets up. Table data is encrypted either way.
        </p>
      )}
      {n.enableVault && bao && (
        <>
          <p className="text-xs text-muted">
            Keyed to <span className="font-mono">{bao.label}</span> (one OpenBao per stack), wired at deploy with
            <span className="font-mono"> {method}</span>. The node gets its own KV mount and a token scoped to it,
            and verifies OpenBao with the Intranet CA it already trusts.
          </p>
          {n.type === 'psm' && (
            <p className="text-xs text-muted">
              MongoDB writes its master key at first start, so encryption is established as the node is deployed —
              it cannot be turned on later without re-creating the data.
            </p>
          )}
        </>
      )}
    </div>
  )
}

// TDEWalOption is pg_tde's WAL encryption (app/pgtdewal.go), offered under table encryption on the
// standalone node and on Patroni. A deploy-time choice: it changes how archiving and every
// restore are wired, not just a setting.
function TDEWalOption({ obj, patch, deployed }) {
  return (
    <>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!obj.pgTdeWal} disabled={deployed}
          onChange={(e) => patch(obj.id, { pgTdeWal: e.target.checked })} />
        <span>Encrypt WAL too</span>
      </label>
      {obj.pgTdeWal && (
        <p className="text-xs text-muted">
          <span className="font-mono">pg_tde.wal_encrypt</span> with the server key. With pgBackRest, archiving goes
          through <span className="font-mono">pg_tde_archive_decrypt</span> and every restore through{' '}
          <span className="font-mono">pg_tde_restore_encrypt</span>, and pgBackRest&apos;s header and page checks are
          off — Percona&apos;s conditions for supporting it.
        </p>
      )}
    </>
  )
}

// PatroniVaultFields is encryption at rest for a Patroni cluster: pg_tde, keyed to the stack's
// OpenBao (app/patronitde.go). It says the opposite of FrameVaultFields about mounts, on purpose:
// Patroni members are physical copies of one another, so they share ONE principal key — a member
// with its own could not read a page it was given. Greys out where pg_tde does not exist for the
// cluster's version (the PPG component table), with the reason.
export function PatroniVaultFields({ frame: f, nodes, patchFrame, deployed }) {
  const bao = nodes.find((x) => x.type === 'openbao')
  const tde = ppgAvailable(usePPGComponents(), 'pg_tde', f)
  const none = deployed || !bao || (!tde.ok && !f.enableVault)
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Data-at-rest encryption</div>
      <label className={`flex items-center gap-2 text-sm ${none ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.enableVault} disabled={none}
          onChange={(e) => patchFrame(f.id, {
            enableVault: e.target.checked,
            openbaoNodeId: e.target.checked ? (bao?.id ?? '') : '',
          })} />
        <span>Encrypt with OpenBao (pg_tde)</span><Help text={HELP.vault} />
      </label>
      {!bao && <p className="text-xs text-muted">Add the OpenBao node to key encryption to it.</p>}
      {!tde.ok && <p className={`text-xs ${f.enableVault ? 'text-danger' : 'text-muted'}`}>{tde.why}.</p>}
      {f.enableVault && bao && tde.ok && <TDEWalOption obj={f} patch={patchFrame} deployed={deployed} />}
      {f.enableVault && bao && tde.ok && (
        <p className="text-xs text-muted">
          Every member gets <span className="font-mono">pg_tde</span> (the build its server loads), preloaded from
          bootstrap, and the cluster gets <span className="font-medium text-fg">one</span> KV mount
          (<span className="font-mono">postgresql-{f.label}</span>) and one principal key on{' '}
          <span className="font-mono">{bao.label}</span> — replicas are physical copies of the leader&apos;s encrypted
          files, so they need its key, and the key provider&apos;s settings replicate with the data. Once there is a
          leader, <span className="font-mono">tde_heap</span> becomes the default through Patroni&apos;s configuration,
          so a member promoted later has it too. WAL is not encrypted: that needs{' '}
          <span className="font-mono">pg_tde_basebackup</span> for every replica Patroni builds.
        </p>
      )}
    </div>
  )
}

// FrameVaultFields is VaultFields for a CLUSTER — the PXC and Percona Server replication frames.
//
// The question is the same one a standalone node answers, but two things about the answer are
// not, and both are worth saying on the form rather than in a document nobody opens:
//
//   - **Every member is encrypted, and every member gets its own KV mount.** That is Percona's
//     rule, not a preference — "each secret_mount_point must serve only one Percona Server
//     instance" — and it holds inside a cluster, because members keep their own master keys and a
//     joiner re-encrypts what it receives under a key it generates for itself.
//   - **It is a deploy-time decision.** The keyring is staged before each server's first start, so
//     that a member is never restarted into one: restarting a PXC member means leaving the
//     cluster and rejoining it.
export function FrameVaultFields({ frame: f, nodes, patchFrame, deployed }) {
  const bao = nodes.find((x) => x.type === 'openbao')
  const none = deployed || !bao
  const isPXC = f.type === 'pxc'
  const maj = (isPXC ? f.pxcMajor : f.psMajor) || '8.0'
  const ver = (isPXC ? f.pxcVersion : f.psVersion) || ''
  const features = useMySQLFeatures()
  const method = mysqlHas(features, 'keyring_components', maj, '').ok
    ? 'component_keyring_vault (KV v2)'
    : 'the keyring_vault plugin (KV v2)'
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Data-at-rest encryption</div>
      <label className={`flex items-center gap-2 text-sm ${none ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.enableVault} disabled={none}
          onChange={(e) => patchFrame(f.id, {
            enableVault: e.target.checked,
            openbaoNodeId: e.target.checked ? (bao?.id ?? '') : '',
            ...(e.target.checked && f.keyringFile ? { keyringFile: false } : {}),
          })} />
        <span>Encrypt with OpenBao</span><Help text={HELP.vault} />
      </label>
      {!bao && <p className="text-xs text-muted">Add the OpenBao node to key encryption to it.</p>}
      <KeyringFileOption obj={f} patch={(p) => patchFrame(f.id, p)} deployed={deployed} major={maj} version={ver} cluster pxc={isPXC} />
      {(f.keyringFile || (f.enableVault && bao)) && (
        <EncryptionExtras obj={f} patch={(p) => patchFrame(f.id, p)} deployed={deployed} major={maj} version={ver} />
      )}
      {f.enableVault && bao && (
        <>
          <p className="text-xs text-muted">
            Every {isPXC ? 'data node' : 'member'} is wired to <span className="font-mono">{bao.label}</span> with{' '}
            <span className="font-mono">{method}</span>, each with its own KV mount
            (<span className="font-mono">mysql-&lt;host&gt;</span>) and a token scoped to it — Percona requires a
            mount to serve one server, inside a cluster as much as outside one.
            {isPXC && ' An arbitrator runs garbd, which stores no data and needs no keyring.'}
          </p>
          {isPXC && (
            <p className="text-xs text-muted">
              Cluster traffic is encrypted too, which PXC does not leave optional: with a keyring configured its SST
              script refuses an unencrypted channel outright, so a cluster without it would bootstrap one member and
              never add a second. The cluster gets <span className="font-medium text-fg">one certificate</span> from
              the Intranet CA — identical on every member, as PXC requires — staged before the first member starts,
              and <span className="font-mono">pxc_encrypt_cluster_traffic</span> comes on with it. Per-node
              certificates are skipped for the same reason: PXC cannot use a different one per member.
            </p>
          )}
          <p className="text-xs text-muted">
            The keyring is staged before each server first starts, so no member is restarted to get one, and{' '}
            <span className="font-mono">default_table_encryption=ON</span> is set — tables created here are
            encrypted without asking for it. {isPXC
              ? 'SST stays on xtrabackup-v2, which re-encrypts a joiner\'s copy under its own master key (rsync SST refuses to run at all with a vault keyring).'
              : 'A replica holds the same rows as its source, so it is encrypted with a key of its own rather than sharing one.'}
          </p>
        </>
      )}
    </div>
  )
}

// Version pins for KeycloakOidcFields: each engine's OIDC validator exists only from a given
// version, so turning SSO on moves the node onto one rather than letting validation reject
// the design later. Percona Server's auth_openid_connect plugin arrived in 8.4.11-11 and
// 9.7.2-2, so a 9.7 node stays on 9.7 and anything else moves to 8.4, with the minor cleared
// to "latest" either way — a minor pinned before the plugin has no plugin.
// The version stays editable after the pin, so `warn` re-flags a drift inline instead of
// leaving it to the server's oidcIssues at deploy time. For pg the rule is the PPG component
// table's (pg_oidc_validator: which majors, which OS), so the warning is the validator's words.
// psOidcMin mirrors mysqlOIDCMinFor (mysqloidc.go): a series newer than 9.7 inherits it.
const pgOidcOk = (n) => ppgAvailable(ppgComponents(), 'pg_oidc_validator', n)
const PG_OIDC_PIN = {
  // 18 is the first major with OAuth validator modules; a node already on a later one keeps it.
  patch: (n) => (Number(n.pgMajor) >= 18 ? { pgMajor: n.pgMajor, pgVersion: '' } : { pgMajor: '18', pgVersion: '' }),
  note: <>Uses PostgreSQL 18 or later + <span className="font-mono">pg_oidc_validator</span> (set automatically).</>,
  warn: (n) => { const v = pgOidcOk(n); return v.ok ? null : <>{v.why} — change it above, or turn this off.</> },
}
const verFields = (v) => {
  const out = []
  for (const f of String(v || '').split(/[.-]/)) {
    if (!/^\d+$/.test(f)) break
    out.push(Number(f))
  }
  return out
}
const verAtLeast = (v, min) => {
  const got = verFields(v); const want = verFields(min)
  for (let i = 0; i < want.length; i++) {
    if (i >= got.length) return false
    if (got[i] !== want[i]) return got[i] > want[i]
  }
  return true
}
const psOidcMin = (major) => {
  const [a, b] = verFields(major)
  if (a === 8 && b === 4) return '8.4.11-11'
  if (a === 9 && b === 7) return '9.7.2-2'
  return a > 9 || (a === 9 && b > 7) ? `${a}.${b}` : null
}
const PS_OIDC_PIN = {
  patch: (n) => ({ psMajor: psOidcMin(n.psMajor || '8.0') ? n.psMajor : '8.4', psVersion: '' }),
  note: <>Uses the <span className="font-mono">auth_openid_connect</span> plugin, which Percona added in 8.4.11-11 and 9.7.2-2 (minor reset to latest).</>,
  warn: (n) => {
    const major = n.psMajor || '8.0'
    const min = psOidcMin(major)
    if (!min) return <>Percona Server {major} has no <span className="font-mono">auth_openid_connect</span> — set the major to 8.4 or 9.7 above, or turn this off.</>
    if (n.psVersion && !verAtLeast(n.psVersion, min)) return <>Percona Server {n.psVersion} predates <span className="font-mono">auth_openid_connect</span> — pick {min} or newer, or leave the minor at latest.</>
    return null
  },
}

// PXC_OIDC_PIN is PS_OIDC_PIN for a PXC frame, whose series and minor are pxcMajor/pxcVersion.
// PXC builds trail Percona Server's, so a series can have the plugin on paper while its newest
// PXC build still predates it (9.7 did) — the note says so, and validation checks the catalog.
const PXC_OIDC_PIN = {
  patch: (f) => ({ pxcMajor: psOidcMin(f.pxcMajor || '8.0') ? f.pxcMajor : '8.4', pxcVersion: '' }),
  note: <>Every member loads <span className="font-mono">auth_openid_connect</span> (PXC 8.4.11-11 / 9.7.2-2 and newer); the bootstrap member creates the accounts and the joiners receive them with their SST.</>,
  warn: (f) => {
    const major = f.pxcMajor || '8.0'
    const min = psOidcMin(major)
    if (!min) return <>PXC {major} has no <span className="font-mono">auth_openid_connect</span> — set the major to 8.4 above, or turn this off.</>
    if (f.pxcVersion && !verAtLeast(f.pxcVersion, min)) return <>PXC {f.pxcVersion} predates <span className="font-mono">auth_openid_connect</span> — pick {min} or newer, or leave the minor at latest.</>
    return null
  },
}

// PS_REPL_OIDC_PIN is PS_OIDC_PIN worded for a replication frame.
const PS_REPL_OIDC_PIN = {
  ...PS_OIDC_PIN,
  note: <>Every member loads <span className="font-mono">auth_openid_connect</span> (Percona Server 8.4.11-11 / 9.7.2-2 and newer); the primary creates the accounts and they replicate.</>,
}

// KeycloakOidcFields renders the shared "Keycloak SSO" design block for the PMM, PostgreSQL
// and Percona Server forms: an enable toggle + a Keycloak-node picker + realm. `pin` (see
// above) moves the node onto the version that engine's OIDC support needs and explains why.
// `blocked` (a message) greys out the toggle when another feature on the node rules OIDC out.
function KeycloakOidcFields({ node: n, nodes, patchNode, deployed, label, pin, blocked }) {
  const kcNodes = nodes.filter((x) => x.type === 'keycloak')
  const sel = kcNodes.find((k) => k.id === n.keycloakNodeId)
  const selSSL = sel ? sel.generateCert !== false : true
  const noOidc = deployed || kcNodes.length === 0 || !!blocked
  // A deployed node's version is locked, so the pin can no longer be off; only an
  // in-design node can have drifted away from the version its validator needs.
  const pinWarn = !deployed && pin?.warn ? pin.warn(n) : null
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Keycloak SSO</div>
      <label className={`flex items-center gap-2 text-sm ${noOidc ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.enableOIDC} disabled={noOidc}
          onChange={(e) => patchNode(n.id, { enableOIDC: e.target.checked, ...(pin && e.target.checked ? (typeof pin.patch === 'function' ? pin.patch(n) : pin.patch) : {}) })} />
        <span>{label}</span><Help text={HELP.oidc} />
      </label>
      {blocked && <p className="text-xs text-muted">{blocked}</p>}
      {kcNodes.length === 0 && <p className="text-xs text-muted">Add a Keycloak node (with Intranet CA SSL) to enable SSO.</p>}
      {n.enableOIDC && kcNodes.length > 0 && (
        <>
          <Field label="Keycloak node" help={HELP.oidc}>
            <select className={inputCls} value={n.keycloakNodeId || ''} disabled={deployed}
              onChange={(e) => patchNode(n.id, { keycloakNodeId: e.target.value })}>
              <option value="">— select —</option>
              {kcNodes.map((k) => <option key={k.id} value={k.id}>{k.label}</option>)}
            </select>
          </Field>
          <Field label="Realm" help={HELP.oidcRealm} hint="Keycloak realm holding the OIDC client.">
            <input className={inputCls} value={n.oidcRealm ?? 'dbcanvas'} disabled={deployed} onChange={(e) => patchNode(n.id, { oidcRealm: e.target.value })} />
          </Field>
          {n.keycloakNodeId && !selSSL && <p className="text-xs text-warning">Enable “Use Intranet CA SSL” on the selected Keycloak — OIDC needs an HTTPS issuer.</p>}
          {pin && (pinWarn
            ? <p className="text-xs text-danger">{pinWarn}</p>
            : <p className="text-xs text-muted">{pin.note}</p>)}
        </>
      )}
    </div>
  )
}

// VMSizeFields edits a node's per-node sizing: CPUs and memory in GiB, passed as --cpus/--memory
// on its container, where a blank field means no limit. Locked once the node is deployed,
// matching the OS/version fields.
//
// The disk rate limits (--device-read-bps/--device-write-bps) need a host block device, which the
// server auto-detects from Docker's data root; the override field is revealed once a limit is
// set, for hosts where that detection picks the wrong disk.
function VMSizeFields({ node: n, patchNode, deployed }) {
  // A node that runs as a VM (Body provides it) is sized when its VM is created: blank is Lima's
  // default for DBCanvas (2 CPUs, 2 GiB), and disk limits have no counterpart there. Network
  // conditions apply to both.
  const docker = !useContext(RunsAsVMCtx)
  const lock = deployed ? 'opacity-70' : ''
  // Blank clears the limit (0), so Docker users can go back to unlimited after typing a value.
  const size = (v) => (v === '' ? 0 : Number(v))
  // The device override only matters once a disk limit is actually set.
  const throttled = !!(n.deviceReadMbps || n.deviceWriteMbps)
  return (
    <div className="grid grid-cols-2 gap-2">
      <Field label="CPUs" help={docker ? HELP.cpuLimit : HELP.cpuVM} hint={docker ? 'Container --cpus limit; blank = unlimited.' : 'The VM\u2019s CPUs, set when it is created; blank = 2.'}>
        <input type="number" min="1" max="64" className={`${inputCls} ${lock}`} disabled={deployed}
          placeholder={docker ? 'unlimited' : '2'}
          value={n.cpus || ''} onChange={(e) => patchNode(n.id, { cpus: size(e.target.value) })} />
      </Field>
      <Field label="Memory (GiB)" help={docker ? HELP.memLimit : HELP.memVM} hint={docker ? 'Container --memory limit; blank = unlimited.' : 'The VM\u2019s memory, reserved when it is created; blank = 2 GiB.'}>
        <input type="number" min="1" max="256" className={`${inputCls} ${lock}`} disabled={deployed}
          placeholder={docker ? 'unlimited' : '2'}
          value={n.memoryGb || ''} onChange={(e) => patchNode(n.id, { memoryGb: size(e.target.value) })} />
      </Field>
      {docker && (
        <>
          <Field label="Disk read (MB/s)" help={HELP.diskBps} hint="Container --device-read-bps; blank = unlimited.">
            <input type="number" min="1" max="16384" className={`${inputCls} ${lock}`} disabled={deployed}
              placeholder="unlimited"
              value={n.deviceReadMbps || ''} onChange={(e) => patchNode(n.id, { deviceReadMbps: size(e.target.value) })} />
          </Field>
          <Field label="Disk write (MB/s)" help={HELP.diskBps} hint="Container --device-write-bps; blank = unlimited.">
            <input type="number" min="1" max="16384" className={`${inputCls} ${lock}`} disabled={deployed}
              placeholder="unlimited"
              value={n.deviceWriteMbps || ''} onChange={(e) => patchNode(n.id, { deviceWriteMbps: size(e.target.value) })} />
          </Field>
          {throttled && (
            <div className="col-span-2 space-y-1">
              <Field label="Block device" help={HELP.blockDevice} hint="Host device the disk limits apply to. Blank = auto-detect the disk backing Docker's data root.">
                <input className={`${inputCls} ${lock}`} disabled={deployed} placeholder="auto-detect (e.g. /dev/sda)"
                  value={n.devicePath ?? ''} onChange={(e) => patchNode(n.id, { devicePath: e.target.value })} />
              </Field>
              <p className="text-xs text-muted">
                Read limits apply only to reads that reach the disk — cached reads are unaffected.
                Write limits also cover buffered writes, but bite at flush, so a workload that never syncs won’t feel them.
              </p>
            </div>
          )}
        </>
      )}
      {/* A VM's conditions go on its link to the stack network (applyNetem, vmNetemAgain). */}
      <NetworkConditionFields node={n} patchNode={patchNode} />
    </div>
  )
}

// NET_SHAPEABLE mirrors netemSupported() in netem.go: the node types that run an
// image carrying tc and have cluster traffic worth impairing. A control that
// silently does nothing is worse than one that is absent, so the section does
// not render for anything else.
const NET_SHAPEABLE = new Set([
  'pxc', 'mariadbgalera', 'ps', 'mysql', 'innodb', 'mysqlce', 'mysqlcerepl',
  'mysqlceinnodb', 'mariadb', 'mariadbrepl', 'patroni', 'pg', 'repmgr', 'pgstream', 'spock',
  'psm', 'psmdb', 'psmrs', 'valkey', 'valkeycluster', 'proxysql', 'haproxy',
  'pgbouncer',
])

// NetworkConditionFields edits the per-node network impairment: latency, jitter,
// loss and a bandwidth cap, applied with tc after the cluster forms.
//
// Unlike the CPU/memory/disk limits above these are NOT locked once deployed. A
// tc qdisc is a runtime change on a live node, so redeploying a stack re-applies
// them without recreating anything — which is the whole point for a cluster you
// want to break and then repair while watching it.
function NetworkConditionFields({ node: n, patchNode }) {
  const [open, setOpen] = useState(false)
  if (!NET_SHAPEABLE.has(n.type)) return null
  const size = (v) => (v === '' ? 0 : Number(v))
  const on = !!(n.netLatencyMs || n.netJitterMs || n.netLossPct || n.netRateMbit)
  return (
    <details className="col-span-2 rounded-lg border border-border/60 p-2 text-xs" open={open || on}
      onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer text-muted hover:text-fg">
        Network conditions (lab){on && <span className="ml-2 text-status-warn">● impaired</span>}
      </summary>
      <div className="mt-2 space-y-2">
        <p className="text-[11px] leading-relaxed text-muted">
          Degrades this node’s link on purpose, with tc. Applied <em>after</em> the node is
          provisioned (for a cluster member, after the cluster forms) — a lossy link fails
          state transfer, so shaping during provisioning would break the stack instead of
          degrading it. Only the node’s database and cluster
          ports are shaped, so DNS and health checks stay clean.
        </p>
        <div className="grid grid-cols-2 gap-2">
          <Field label="Latency (ms)" help={HELP.netLatency}
            hint="One-way delay added to cluster traffic. This is what drives Galera flow control and, past evs.suspect_timeout, eviction. Max 1000.">
            <input type="number" min="0" max="1000" className={inputCls} placeholder="none"
              value={n.netLatencyMs || ''} onChange={(e) => patchNode(n.id, { netLatencyMs: size(e.target.value) })} />
          </Field>
          <Field label="Jitter (±ms)" help={HELP.netJitter}
            hint="Spread around that delay, normally distributed. Capped at the latency: a larger jitter reorders packets instead of delaying them, and TCP reads reordering as loss.">
            <input type="number" min="0" max="500" className={inputCls} placeholder="none"
              value={n.netJitterMs || ''} onChange={(e) => patchNode(n.id, { netJitterMs: size(e.target.value) })} />
          </Field>
          <Field label="Packet loss (%)" help={HELP.netLoss}
            hint="Dropped outbound packets. A few percent is enough to make a synchronous cluster stall; 100% severs the link while leaving the node up, which models a partition rather than a crash.">
            <input type="number" min="0" max="100" step="0.1" className={inputCls} placeholder="none"
              value={n.netLossPct || ''} onChange={(e) => patchNode(n.id, { netLossPct: size(e.target.value) })} />
          </Field>
          <Field label="Bandwidth (Mbit/s)" help={HELP.netBandwidth}
            hint="Cap on outbound cluster traffic. Mostly slows state transfer — latency and loss are what actually break a cluster.">
            <input type="number" min="1" max="10000" className={inputCls} placeholder="unlimited"
              value={n.netRateMbit || ''} onChange={(e) => patchNode(n.id, { netRateMbit: size(e.target.value) })} />
          </Field>
        </div>
        <label className="flex items-start gap-2">
          <input type="checkbox" className="mt-0.5" checked={!!n.netAllTraffic}
            onChange={(e) => patchNode(n.id, { netAllTraffic: e.target.checked })} />
          <span className="text-[11px] leading-relaxed text-muted">
            Shape <strong>all</strong> traffic, not just database and cluster ports — models a bad
            NIC rather than a bad link between members. DNS, LDAP and health checks are impaired
            too, so the node may look broken rather than slow.
          </span>
        </label>
      </div>
    </details>
  )
}

// PerconaServerForm edits a standalone Percona Server node: catalog-driven OS/version
// + Percona Server major/minor, root password, PMM/proxy/GTID/cert and host export.
// (Same options as the replication frame, minus the replication mode and role.)
function PerconaServerForm({ node: n, nodes, patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.psCatalog(n.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[n.psMajor]) || []

  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === n.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(n.psMajor) ? n.psMajor : (majorList[0] ?? n.psMajor)
    if (major !== n.psMajor) patch.psMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (n.psVersion && !minorList.includes(n.psVersion)) patch.psVersion = ''
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, n.psMajor, n.psVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((x) => x.type === 'pmm')

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Percona Server</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="Percona Server major" help={HELP.major('Percona Server')}>
          <select className={`${inputCls} ${lock}`} value={n.psMajor} disabled={deployed} onChange={(e) => patchNode(n.id, { psMajor: e.target.value, psVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Percona Server minor version" help={HELP.minor('Percona Server')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={n.psVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { psVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers this server with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <DBFileToolChecks obj={n} onPatch={(p) => patchNode(n.id, p)} deployed={deployed} />
      <MySQLTuningFields obj={n} onPatch={(p) => patchNode(n.id, p)} deployed={deployed} />
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={n.gtid !== false} disabled={deployed} onChange={(e) => patchNode(n.id, { gtid: e.target.checked })} />
        <span>Enable GTID</span><Help text={HELP.gtid} />
      </label>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Generate certificate from Intranet CA</span><Help text={HELP.generateCert} />
      </label>
      {n.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export DB port (3306) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      <DirectoryAuthFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} kerberos={false} />

      {/* Unlike PostgreSQL, MySQL picks its auth plugin per account, so LDAP and OIDC
          accounts coexist happily on one server — neither blocks the other. */}
      <KeycloakOidcFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed}
        label="Token login with Keycloak (auth_openid_connect)" pin={PS_OIDC_PIN} />

      <XtraBackupOptions v={n} nodes={nodes} patch={(p) => patchNode(n.id, p)} />
      <VaultFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} />

      {!deployed && <p className="text-xs text-muted">Access links and credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PostgreSQLForm edits a standalone PostgreSQL node: catalog-driven OS/version +
// PostgreSQL major/minor, superuser password, an optional pgBackRest → SeaweedFS S3
// backup (like the Patroni frame), PMM/proxy/cert and host export. A single
// read/write instance — no Patroni/etcd/replication.
function PostgreSQLForm({ node: n, nodes, patchNode, deleteNode, dep, deployed }) {
  const imgs = usePPGCatalog(n, deployed, patchNode)
  usePPGComponents() // the OIDC pin's warning reads the table; re-render once it is here
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const seaweedNodes = nodes.filter((x) => x.type === 'seaweedfs')

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[n.pgMajor]) || []

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isPGDG(n) ? 'PostgreSQL (PGDG)' : 'PostgreSQL'}</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')}>
          <select className={`${inputCls} ${lock}`} value={n.pgMajor} disabled={deployed} onChange={(e) => patchNode(n.id, { pgMajor: e.target.value, pgVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="PostgreSQL minor version" help={HELP.minor('PostgreSQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={n.pgVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { pgVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>
      {/* Enabling Keycloak SSO pins the major to 18, but the selector above stays open
          afterwards — say so here, where the version is actually chosen. */}
      {!deployed && n.enableOIDC && !pgOidcOk(n).ok && (
        <p className="text-xs text-danger">
          Keycloak SSO is on, and {pgOidcOk(n).why} — change it here, or turn Keycloak SSO off below.
        </p>
      )}

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.usePgBackRest} disabled={deployed} onChange={(e) => patchNode(n.id, { usePgBackRest: e.target.checked })} />
        <span>Use pgBackRest (SeaweedFS S3) for backup</span><Help text={HELP.seaweedfsBackup} />
      </label>
      {n.usePgBackRest && (
        <Field label="SeaweedFS node (S3 repository)" help={HELP.seaweedfsBackup} hint={seaweedNodes.length ? 'WAL archive + an initial full backup land here. The node must have S3 TLS enabled (pgBackRest needs HTTPS).' : 'Add a SeaweedFS node (with S3 TLS enabled) to the stack first.'}>
          <select className={`${inputCls} ${lock}`} value={n.seaweedfsNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { seaweedfsNodeId: e.target.value })}>
            <option value="">select a SeaweedFS node…</option>
            {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}{s.tls ? '' : ' — needs S3 TLS'}</option>)}
          </select>
        </Field>
      )}
      {n.usePgBackRest && (
        <SeaweedBucketField nodes={nodes} nodeId={n.seaweedfsNodeId} value={n.seaweedfsBucket} deployed={deployed}
          onChange={(v) => patchNode(n.id, { seaweedfsBucket: v })} />
      )}

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers this server with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      <PGQuerySourceField obj={n} patch={patchNode} deployed={deployed} />
      <PGVectorOption obj={n} patch={patchNode} deployed={deployed} />
      <PGSecurityOptions obj={n} patch={patchNode} deployed={deployed} />
      <PGBenchOption obj={n} patch={patchNode} deployed={deployed} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Generate certificate from Intranet CA (PostgreSQL TLS)</span><Help text={HELP.generateCert} />
      </label>
      {n.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <PGHostAuthFields obj={n} patch={patchNode} deployed={deployed} tls={!!n.generateCert} />

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export DB port (5432) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      {/* LDAP and OIDC are mutually exclusive on PostgreSQL: both need the same pg_hba
          `host all all` catch-all, so only one can ever be live. Kerberos coexists with either. */}
      <DirectoryAuthFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} kerberos={true}
        ldapBlocked={n.enableOIDC ? 'PostgreSQL cannot do LDAP and Keycloak OIDC at once — turn off Keycloak SSO below to use LDAP.' : ''} />

      {isPGDG(n)
        ? <CommunityNote what="Keycloak OAuth login and pg_tde encryption" why="they use Percona's pg_oidc_validator and Percona's server" />
        : <>
          <KeycloakOidcFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} label="OAuth login with Keycloak (pg_oidc_validator)" pin={PG_OIDC_PIN}
            blocked={n.ldapAuth ? 'PostgreSQL cannot do LDAP and Keycloak OIDC at once — turn off LDAP above to use Keycloak SSO.' : ''} />

          <VaultFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} />
        </>}

      {!deployed && <p className="text-xs text-muted">A single read/write PostgreSQL instance (no replication). Access links and credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// SeaweedBucketField lets a backup consumer pick which of a SeaweedFS node's buckets it uses.
//
// It shows even when there is nothing to pick. Hiding it on a one-bucket node did save a dead
// control, but it also meant the design never said where the backups went — and "which bucket is
// this cluster writing to?" is a question people have about a store holding several clusters'
// backups, not only about one with several buckets. With one bucket the field names it and is
// disabled; the choice appears as soon as the node has a second.
function SeaweedBucketField({ nodes, nodeId, value, onChange, deployed }) {
  const sw = nodes.find((x) => x.id === nodeId && x.type === 'seaweedfs')
  const buckets = sw ? seaweedBucketsOf(sw, false) : []
  if (buckets.length === 0) return null
  if (buckets.length === 1) {
    return (
      <Field label="Bucket" help={HELP.s3Bucket} hint="The only bucket on that node — add another to it to have a choice here.">
        <input className={`${inputCls} opacity-70`} value={buckets[0]} disabled readOnly />
      </Field>
    )
  }
  return (
    <Field label="Bucket" help={HELP.s3Bucket} hint="Which of that node's buckets this cluster backs up to.">
      <select className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={value || ''} disabled={deployed}
        onChange={(e) => onChange(e.target.value)}>
        <option value="">{buckets[0]} (default)</option>
        {buckets.slice(1).map((b) => <option key={b} value={b}>{b}</option>)}
      </select>
    </Field>
  )
}

// PITRFields is point-in-time recovery on a PXC-operator Kubernetes frame: the binlog
// collector, the bucket its binary logs go to, and how often it uploads.
//
// The bucket is a separate choice from the backup bucket, and gets its own picker rather
// than reusing SeaweedBucketField, because the default is different and the reason is
// specific: two clusters uploading binary logs into one bucket interleave two streams, and
// neither of them can then be replayed. Backups are self-contained objects and do not care.
// So when the node has a spare bucket, the binlogs are offered one.
//
// It can also be on and *not running*: a cluster that is the replica end of a replication
// link deploys with the collector off, because it is about to be restored from the source —
// which replaces the very history the collector would be uploading. The panel says so here
// rather than leaving it to be discovered in a deployment log.
export function PITRFields({ f, nodes, patchFrame, deployed, replRole = '' }) {
  const sw = nodes.find((x) => x.id === f.seaweedfsNodeId && x.type === 'seaweedfs')
  const buckets = sw ? seaweedBucketsOf(sw, false) : []
  const backupBucket = (f.seaweedfsBucket && buckets.includes(f.seaweedfsBucket)) ? f.seaweedfsBucket : (buckets[0] || '')
  const spare = buckets.filter((b) => b !== backupBucket)
  const lock = deployed ? 'opacity-70' : ''
  return (
    <>
      <label className={`flex items-start gap-2 text-sm ${lock} ${f.seaweedfsNodeId ? '' : 'opacity-60'}`}>
        <input type="checkbox" className="mt-1" checked={!!f.k3dPitr} disabled={deployed || !f.seaweedfsNodeId}
          onChange={(e) => patchFrame(f.id, { k3dPitr: e.target.checked })} />
        <span>
          Point-in-time recovery
          <span className="block text-xs text-muted">
            {f.seaweedfsNodeId
              ? 'Runs the operator\'s binlog collector (spec.backup.pitr): binary logs are uploaded continuously, so a restore can land at any moment between backups rather than only on a backup.'
              : 'Needs a SeaweedFS backup store — the collector uploads binary logs to S3. Select one above.'}
          </span>
        </span>
      </label>
      {!!f.k3dPitr && !!f.seaweedfsNodeId && (
        <>
          <Field label="Binlog bucket" help={HELP.s3Bucket}
            hint={spare.length
              ? 'Give the binary logs their own bucket: two clusters writing binlogs into one bucket produce a stream that cannot be replayed.'
              : 'This node has one bucket, so the binary logs share it with the backups. Add a second bucket to the SeaweedFS node to separate them.'}>
            <select className={`${inputCls} ${lock}`} value={f.k3dPitrBucket || ''} disabled={deployed}
              onChange={(e) => patchFrame(f.id, { k3dPitrBucket: e.target.value })}>
              <option value="">{backupBucket ? `same as backups (${backupBucket})` : 'the backup bucket'}</option>
              {spare.map((b) => <option key={b} value={b}>{b}</option>)}
            </select>
          </Field>
          <Field label="Upload every" help={HELP.s3Bucket}
            hint="timeBetweenUploads — how much of the most recent history a restore can be missing at worst.">
            <div className="flex items-center gap-2">
              <input type="number" min="10" max="3600" className={`${inputCls} w-24 ${lock}`}
                value={f.k3dPitrSeconds || 60} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dPitrSeconds: Number(e.target.value) })} />
              <span className="text-xs text-muted">seconds</span>
            </div>
          </Field>
          {replRole === 'replica' && (
            <p className="rounded-md border border-warning/30 bg-warning/10 px-2 py-1.5 text-[11px] leading-snug text-warning">
              This cluster is the replica end of a replication link, so it deploys with the collector
              <span className="font-medium"> off</span>: the seed restore replaces its data and its whole GTID
              history, and binary logs uploaded across that belong to two histories in one stream. DBCanvas
              turns it on once replication is running.
            </p>
          )}
        </>
      )}
    </>
  )
}

// K3DIssuerField — which CA cert-manager issues the database certificates from (app/k3dissuer.go).
// Offered for the four operators that read tls.issuerConf; PSMDB only from 1.23.0, because older
// releases overwrite an Issuer of the configured name with their own CA, and PG only from 3.1.0,
// the first CRD with the field. Hidden rather than disabled below that, the way the other
// version-gated options are; the backend refuses it too.
export const K3D_ISSUER_OPERATORS = new Set(['pxc', 'ps', 'psmdb', 'pg'])
export function K3DIssuerField({ f, op, ver, baoNode, patchFrame, deployed, lock = '' }) {
  if (!K3D_ISSUER_OPERATORS.has(op)) return null
  if (op === 'psmdb' && !(ver && cmpDottedVersions(ver, '1.23.0') >= 0)) {
    return <p className="text-xs text-muted">The MongoDB operator issues from its own CA here: a named issuer needs operator 1.23.0 or newer.</p>
  }
  if (op === 'pg' && !(ver && cmpDottedVersions(ver, '3.1.0') >= 0)) {
    return <p className="text-xs text-muted">The PostgreSQL operator issues from its own CA here: a named issuer needs operator 3.1.0 or newer.</p>
  }
  const v = f.k3dCertIssuer || ''
  return (
    <Field label="Certificate issuer" help={HELP.k8sCertIssuer}>
      <select className={`${inputCls} ${lock}`} value={v} disabled={deployed}
        onChange={(e) => patchFrame(f.id, { k3dCertIssuer: e.target.value })}>
        <option value="">The operator&rsquo;s own self-signed CA</option>
        <option value="intranet">Intranet CA (cert-manager CA Issuer)</option>
        <option value="openbao" disabled={!baoNode && v !== 'openbao'}>OpenBao PKI — the Intranet CA, signing through OpenBao{baoNode ? '' : ' (add an OpenBao node)'}</option>
      </select>
      <span className="mt-1 block text-xs text-muted">
        {v === '' && <>Each cluster gets a CA of its own, which nothing else in the stack trusts.</>}
        {v === 'intranet' && <>A CA Issuer holding the Intranet CA, named in <span className="font-mono">tls.issuerConf</span>. Every node, pod and the VNC desktop already trust it.</>}
        {v === 'openbao' && <>A Vault Issuer signing through <span className="font-mono">pki/sign/{op === 'psmdb' ? 'psmdb' : 'dbcanvas'}</span> on {baoNode ? <span className="font-mono">{baoNode.label}</span> : 'the OpenBao node'}, logging in with an AppRole of this cluster&rsquo;s own. The mount holds the Intranet CA itself, so <span className="font-mono">ca.crt</span> is the Intranet CA and <span className="font-mono">tls.crt</span> is just the leaf. Certificates stop renewing while OpenBao is sealed.</>}
      </span>
    </Field>
  )
}

// K3DTLSHostsField — the cluster's endpoint host names in its certificates and in the Intranet DNS
// (app/k3dtlshosts.go), for clients that verify the host name. The names are <service>.<domain>:
// which Services those are depends on the operator, so the hint lists them.
export function K3DTLSHostsField({ f, op, ver, patchFrame, deployed }) {
  if (!K3D_ISSUER_OPERATORS.has(op)) return null
  const c = (f.label || 'cluster1').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 22)
  const which = {
    pxc: <><span className="font-mono">{c}-haproxy</span>, <span className="font-mono">{c}-proxysql</span> and the per-pod <span className="font-mono">{c}-pxc-N</span>, added as <span className="font-mono">tls.SANs</span></>,
    ps: <><span className="font-mono">{c}-mysql-primary</span>, <span className="font-mono">{c}-haproxy</span>, <span className="font-mono">{c}-router</span>, added as <span className="font-mono">tls.SANs</span></>,
    psmdb: <>the replica set&rsquo;s <span className="font-mono">{c}-rs0-N</span>, added as split horizons (operator 1.22.0+, replica set on a LoadBalancer; mongos names are published but no setting puts them in its certificate)</>,
    pg: <><span className="font-mono">{c}-ha</span>, <span className="font-mono">{c}-replicas</span> and <span className="font-mono">{c}-pgbouncer</span>, in server, replication and pgBouncer certificates DBCanvas issues from the certificate issuer (<span className="font-mono">spec.secrets.customTLSSecret</span>)</>,
  }[op]
  const pgNoIssuer = op === 'pg' && (!f.k3dCertIssuer || !(ver && cmpDottedVersions(ver, '3.1.0') >= 0))
  return (
    <label className="flex items-start gap-2 text-sm">
      <input type="checkbox" className="mt-1" disabled={deployed} checked={!!f.k3dTlsHosts}
        onChange={(e) => patchFrame(f.id, { k3dTlsHosts: e.target.checked })} />
      <span>
        Host names in the certificates and the Intranet DNS <Help text={HELP.k8sTlsHosts} />
        <span className="block text-xs text-muted">
          For clients that verify the host name. Names {which}. Once the cluster is ready, every LoadBalancer
          Service it has is published as <span className="font-mono">&lt;service&gt;.&lt;domain&gt;</span> with its reverse record.
          {op === 'psmdb' && ver && cmpDottedVersions(ver, '1.22.0') < 0 && <> This operator release is older than 1.22.0, so the names reach DNS but not the certificate.</>}
          {pgNoIssuer && <> Without the Intranet CA or OpenBao as the certificate issuer (operator 3.1.0+), the names reach DNS but not the certificates.</>}
        </span>
      </span>
    </label>
  )
}

// ReplSSLFields — SSL on a Kubernetes replication link, chosen on the replica's frame because the
// channel's `configuration` is the replica's. Mirrors app/k3dreplssl.go: both clusters then take
// their certificates from the Intranet CA, made before cr.yaml (through a cert-manager CA Issuer
// on a frame that installs cert-manager, by hand otherwise), and with verification on the source's
// also name its LoadBalancer addresses and the per-pod DNS names the replica dials.
export function ReplSSLFields({ f, source, sslReplicas = [], patchFrame, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const how = (fr) => fr.k3dCertManager ? 'through a cert-manager CA Issuer' : 'by hand, as the operator\'s manual-certificate procedure does'
  if (!source && !sslReplicas.length) return null
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Replication over SSL</div>
      {source && (
        <>
          <label className={`flex items-start gap-2 text-sm ${lock}`}>
            <input type="checkbox" className="mt-1" checked={!!f.k3dReplSsl} disabled={deployed}
              onChange={(e) => patchFrame(f.id, { k3dReplSsl: e.target.checked, ...(e.target.checked ? {} : { k3dReplSslSkipVerify: false }) })} />
            <span>
              Replicate from {source.label} over SSL
              <span className="block text-xs text-muted">
                Sets <span className="font-mono">ssl: true</span> on the channel, with the CA at{' '}
                <span className="font-mono">/etc/mysql/ssl-internal/ca.crt</span> — the internal CA, because the source
                serves its internal certificate on 3306. Both clusters' certificates then come from
                the stack's Intranet CA, so each trusts the other's — this one {how(f)}, {source.label} {how(source)}.
              </span>
            </span>
          </label>
          {!!f.k3dReplSsl && (
            <label className={`ml-6 flex items-start gap-2 text-sm ${lock}`}>
              <input type="checkbox" className="mt-1" checked={!!f.k3dReplSslSkipVerify} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dReplSslSkipVerify: e.target.checked })} />
              <span>
                Skip certificate verification (<span className="font-mono">sslSkipVerify</span>)
                <span className="block text-xs text-muted">
                  {f.k3dReplSslSkipVerify
                    ? 'Encrypted, and the chain is still checked against the shared CA, but not whether the certificate names the host dialled.'
                    : <>Off: the replica checks the source's certificate names the host it dials. {source.label}'s certificates
                      also carry every address of its LoadBalancer block and DNS names for its three database pods
                      (<span className="font-mono">&lt;cluster&gt;-pxc-0…2</span> in the stack domain), and the replica dials those names.</>}
                </span>
              </span>
            </label>
          )}
        </>
      )}
      {!!sslReplicas.length && (
        <p className="text-[11px] leading-snug text-muted">
          {sslReplicas.map((r) => r.label).join(', ')} {sslReplicas.length === 1 ? 'replicates' : 'replicate'} from this cluster
          over SSL, so its certificates are made from the Intranet CA, {how(f)}
          {sslReplicas.some((r) => !r.k3dReplSslSkipVerify)
            ? ', naming its LoadBalancer addresses and per-pod DNS names for the replica to verify.'
            : '.'}
        </p>
      )}
    </div>
  )
}

// CephForm edits a (not-yet-running) Ceph node: its label and how large its one OSD is. The
// clusters that use it are listed, since the choice is made on them (a K3D frame's Volumes).
function CephForm({ node: n, frames = [], patchNode, dep, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const users = frames.filter((f) => f.type === 'k3d' && f.k3dStorage === 'ceph' && f.cephNodeId === n.id)
  const size = n.cephOsdSizeGb ?? 20
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Ceph</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        Block storage for K3D clusters: a monitor, a manager and one OSD in a container
        (<span className="font-mono">quay.io/ceph/ceph</span>, Squid). A cluster that keeps its volumes here gets them as RBD
        images through Ceph CSI — and, unlike local-path, they can grow. One copy of everything: a backend to test against,
        not a store to trust.
      </p>
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Field label="Capacity (GB)" help={HELP.cephOsdSize} hint="The OSD is a sparse file: it takes host disk only as volumes fill it. 5 to 1000.">
        <input type="number" min="5" max="1000" className={`${inputCls} ${lock}`} disabled={deployed} value={size}
          onChange={(e) => patchNode(n.id, { cephOsdSizeGb: Math.round(Number(e.target.value) || 0) })} />
      </Field>
      {(size < 5 || size > 1000) && <p className="text-xs text-danger">The capacity is 5 to 1000 GB.</p>}
      <div className="text-xs">
        <div className="mb-0.5 text-muted">Clusters with volumes here</div>
        {users.length
          ? users.map((f) => <div key={f.id} className="font-medium">{f.label}</div>)
          : <div className="text-muted">None yet — pick this node under a K3D cluster&apos;s Volumes.</div>}
      </div>
    </div>
  )
}

// SeaweedFSForm edits a (not-yet-running) SeaweedFS node: the S3 access key
// (AWS_ACCESS_KEY_ID, defaults to "seaweedfs"), the secret key (left empty to
// auto-generate), and the bucket to create. The region is fixed at us-east-1.
function SeaweedFSForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const buckets = seaweedBucketsOf(n, true)
  const badBuckets = buckets.filter((b) => b.trim() && !validBucketName(b))
  const dupBuckets = buckets.filter((b, i) => b.trim() && buckets.findIndex((x) => x.trim() === b.trim()) !== i)
  // The design keeps `bucket` (the first, and what an older design carried) alongside `buckets`, so
  // a stack saved before multi-bucket still deploys and still names its default.
  const writeBuckets = (list) => patchNode(n.id, { buckets: list, bucket: (list[0] || '').trim() })
  const setBucket = (i, v) => writeBuckets(buckets.map((b, j) => (j === i ? v : b)))
  const addBucket = () => writeBuckets([...buckets, ''])
  const removeBucket = (i) => writeBuckets(buckets.filter((_, j) => j !== i))
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">SeaweedFS</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        S3-compatible object storage (<span className="font-mono">chrislusf/seaweedfs</span>),
        used as a backup target for xtrabackup/xbcloud, Percona Backup for MongoDB and pgBackRest.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <Field label="AWS_ACCESS_KEY_ID" help={HELP.s3AccessKey} hint={deployed ? 'Set at deploy.' : 'Defaults to "seaweedfs".'}>
        <input className={`${inputCls} ${lock}`} value={n.accessKey ?? 'seaweedfs'} disabled={deployed} placeholder="seaweedfs"
          onChange={(e) => patchNode(n.id, { accessKey: e.target.value })} />
      </Field>

      <Field label="AWS_SECRET_ACCESS_KEY" help={HELP.s3SecretKey} hint={deployed ? 'Generated at deploy — see Access tab.' : 'Leave empty to auto-generate.'}>
        <input className={`${inputCls} ${lock}`} value={n.secretKey || ''} disabled={deployed} placeholder="(auto-generate if empty)"
          onChange={(e) => patchNode(n.id, { secretKey: e.target.value })} />
      </Field>

      <Field label="Buckets" help={HELP.s3Buckets} hint={`Created at deploy — up to ${MAX_SEAWEED_BUCKETS}. The first one is the default for any node that does not pick.`}>
        <div className="space-y-1">
          {buckets.map((b, i) => (
            <div key={i} className="flex items-center gap-1">
              <input className={`${inputCls} ${lock}`} value={b} disabled={deployed} placeholder="db-backups"
                onChange={(e) => setBucket(i, e.target.value)} />
              {!deployed && buckets.length > 1 && (
                <button title="Remove" onClick={() => removeBucket(i)}
                  className="rounded p-1.5 text-muted hover:bg-surface2 hover:text-danger">
                  <Icon.Trash size={14} />
                </button>
              )}
            </div>
          ))}
        </div>
      </Field>
      {!deployed && buckets.length < MAX_SEAWEED_BUCKETS && (
        <Button variant="outline" size="sm" className="w-full" onClick={addBucket}>
          <Icon.Plus size={14} /> Add bucket
        </Button>
      )}
      {!deployed && badBuckets.length > 0 && (
        <p className="text-xs text-danger">
          Invalid bucket name{badBuckets.length > 1 ? 's' : ''}: {badBuckets.join(', ')} — 3–63 chars, lowercase letters,
          digits, dots and hyphens, starting and ending with a letter or digit.
        </p>
      )}
      {!deployed && dupBuckets.length > 0 && (
        <p className="text-xs text-danger">Duplicate bucket{dupBuckets.length > 1 ? 's' : ''}: {dupBuckets.join(', ')}.</p>
      )}

      <div className="rounded-lg bg-surface2 px-3 py-2 text-xs text-muted">
        <span className="font-medium text-fg/80">AWS_DEFAULT_REGION</span> is <span className="font-mono">us-east-1</span>.
        The S3 endpoint stays on <span className="font-mono">:8333</span> (used in-network by the database
        nodes); the <span className="font-mono">:8080</span> web interface is published to the host.
      </div>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.tls} disabled={deployed} onChange={(e) => patchNode(n.id, { tls: e.target.checked })} />
        <span>Serve the S3 endpoint over TLS (HTTPS on :8333)</span><Help text={HELP.generateCert} />
      </label>
      {n.tls && (
        <>
          <label className={`flex items-center gap-2 pl-5 text-sm ${deployed ? 'opacity-70' : ''}`}>
            <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
            <span>Sign the certificate with the Intranet CA</span><Help text={HELP.generateCert} />
          </label>
          {n.generateCert ? (
            <div className="flex items-center gap-2 pl-5">
              <span className="text-xs text-muted">Cert TTL</span>
              <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20 ${lock}`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
              <select aria-label="Certificate lifetime unit" className={`${inputCls} ${lock}`} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
                <option value="minutes">minutes</option>
                <option value="hours">hours</option>
                <option value="days">days</option>
              </select>
            </div>
          ) : (
            <p className="pl-5 text-xs text-muted">Self-signed — clients must skip TLS verification (the snippets set this).</p>
          )}
        </>
      )}

      {!deployed && <p className="text-xs text-muted">The endpoint URL and copy-paste backup snippets appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// KeycloakForm edits a (not-yet-running) Keycloak node. Per-stack singleton, no
// tunables — it runs the keycloak image in dev mode; a PSMDB node references it to
// enable MONGODB-OIDC. The realm/client/users are set up in the console after deploy.
// OpenBaoForm edits an OpenBao node before deploy. OpenBao installs from EPEL on the systemd
// Oracle Linux 9 image, so the only image choice is the architecture. SSL (an Intranet-CA cert
// staged into /etc/openbao.d/tls) is the default — the Percona engines verify the listener with
// that same CA, and PSMDB refuses a plain-HTTP Vault outside of testing mode.
function OpenBaoForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const ssl = n.generateCert !== false
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">OpenBao</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        Vault-compatible secrets manager (<span className="font-mono">dnf install openbao</span> from EPEL),
        used as the KMS for Percona data-at-rest encryption: Percona Server for MySQL via
        <span className="font-mono"> component_keyring_vault</span> (8.4) or the
        <span className="font-mono"> keyring_vault</span> plugin (5.7/8.0), PSMDB via
        <span className="font-mono"> security.vault</span>. Oracle Linux 9 only; one OpenBao per stack.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname and VAULT_ADDR; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>


      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={ssl} disabled={deployed}
          onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Use Intranet CA SSL (default)</span><Help text={HELP.generateCert} />
      </label>
      <p className="text-xs text-muted">
        {ssl
          ? 'Serves HTTPS on 8200. The server cert, key and the CA cert go in /etc/openbao.d/tls and are named in /etc/openbao.d/openbao.hcl; VAULT_CACERT points at the CA.'
          : 'HTTP only — PSMDB then needs security.vault.disableTLSForTesting, and MySQL a plain-http vault_url. Enable SSL unless you are testing.'}
      </p>
      {ssl && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed}
            onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={`${inputCls} ${lock}`} value={n.certTtlUnit || 'days'} disabled={deployed}
            onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      <label className={`flex items-start gap-2 text-sm ${lock}`}>
        <input type="checkbox" className="mt-1" checked={!!n.pki} disabled={deployed}
          onChange={(e) => patchNode(n.id, { pki: e.target.checked })} />
        <span>
          PKI, signing as the Intranet CA <Help text={HELP.openbaoPKI} />
          <span className="block text-xs text-muted">
            Mounts <span className="font-mono">pki</span> holding the Intranet CA, so what it signs is trusted stack-wide.
            Role <span className="font-mono">dbcanvas</span> signs through <span className="font-mono">pki/sign/dbcanvas</span>.
            A K3D frame that issues through OpenBao sets this up by itself.</span>
        </span>
      </label>

      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed}
          onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>

      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        At deploy the node is initialized (<span className="font-mono">bao operator init</span>, 5 unseal keys,
        3 to unseal) and unsealed. The keys + root token appear here afterwards — they are shown once by
        OpenBao and nowhere else. KV mounts + policies are created too: <span className="font-mono">mysql-v1</span>,
        <span className="font-mono"> mysql-v2</span> and <span className="font-mono">mongodb-v2</span> (PSMDB
        supports KV v2 only).
      </div>

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

function KeycloakForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Keycloak</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        OpenID Connect identity provider (<span className="font-mono">quay.io/keycloak/keycloak</span>, dev
        mode). Enable Keycloak OIDC on a PSMDB node to authenticate with it. One Keycloak per stack.
      </p>
      <p className="text-xs text-muted">
        The admin console is not published to this machine — it is served on the stack network only.
        Add a <span className="font-semibold">VNC</span> node (required) and browse to the console
        from its desktop.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname (also the OIDC issuer host); must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={n.generateCert !== false} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Use Intranet CA SSL (HTTPS issuer)</span><Help text={HELP.generateCert} />
      </label>
      <p className="text-xs text-muted">
        {n.generateCert !== false
          ? 'Serves HTTPS on 8443 with an Intranet-CA cert; the OIDC issuer is https://<host>:8443. Required for MongoDB OIDC.'
          : 'HTTP only — MongoDB OIDC will not work (it requires an HTTPS issuer). Enable SSL to use it with PSMDB.'}
      </p>
      {n.generateCert !== false && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      <div className="rounded-lg bg-surface2 px-3 py-2 text-xs text-muted">
        Admin console is published to the host on auto-assigned ports (8080 http / 8443 https). The bootstrap
        admin user + password appear here after deploy. When a PSMDB node enables OIDC, its realm, client,
        groups and sample users are created automatically.
      </div>

      {!deployed && <p className="text-xs text-muted">Console URL + admin credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// SambaForm — draft config for the Samba AD DC singleton (Ubuntu 24.04 only).
function SambaForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Samba AD DC</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        An Active Directory Domain Controller — realm from <span className="font-mono">DOMAIN</span>, Administrator
        password from <span className="font-mono">SAMBA_PASSWORD</span>. Manage LDAP users/groups, download
        <span className="font-mono"> krb5.conf</span>, and mint per-service Kerberos principals + keytabs. One per stack.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Field label="Operating system" help={HELP.os} hint="Samba AD DC deploys on Ubuntu 24.04 only (complete packages).">
        <input className={`${inputCls} opacity-70`} value="Ubuntu 24.04" readOnly />
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Use Intranet CA certificate for LDAPS (TLS)</span><Help text={HELP.generateCert} />
      </label>
      {n.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>

      <div className="rounded-lg bg-surface2 px-3 py-2 text-xs text-muted">
        Plain <span className="font-mono">ldap://</span> binds are allowed (<span className="font-mono">ldap server
        require strong auth = no</span>). After deploy, use the LDAP, Kerberos and DB-Auth tabs to manage the
        directory and configure MongoDB / Percona Server / PostgreSQL authentication.
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// KeycloakManager shows a deployed Keycloak's console URL + bootstrap admin creds.
// No host ports are published: because Keycloak issues tokens for its in-network
// FQDN, a forwarded port never gave a working console from the host machine. The
// console is opened from the VNC desktop instead (validateStack requires one).
function KeycloakManager({ dep, onDeleteNode }) {
  const { openInDesktop } = useBrowser()
  const cfg = dep?.config || {}
  const sec = dep?.secrets || {}
  const consoleURL = cfg.ssl
    ? `https://${cfg.fqdn || cfg.hostname}:8443`
    : `http://${cfg.fqdn || cfg.hostname || 'keycloak'}:8080`
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Keycloak</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <p className="text-xs text-muted">OIDC identity provider. Set up the realm/client/groups/users in the console.</p>
      <div className="rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-xs text-primary">
        The admin console is not published to this machine. It opens in the browser on the stack&apos;s{' '}
        <span className="font-semibold">VNC</span> desktop, which resolves the stack&apos;s DNS names and
        trusts the Intranet CA: <span className="break-all font-mono">{consoleURL}</span>
        {dep.state === 'running' && (
          <div className="mt-2">
            <Button size="sm" onClick={() => openInDesktop({ stackId: dep.stackId, nodeId: dep.nodeId })}>Open in VNC Browser</Button>
          </div>
        )}
      </div>
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Image" help={HELP.depImage}><span className="font-mono text-xs">{cfg.image || 'quay.io/keycloak/keycloak'}</span></InfoRow>
        <InfoRow label="Console" help={HELP.depConsole}><span className="break-all font-mono text-xs">{consoleURL}</span></InfoRow>
        <InfoRow label="Issuer base" help={HELP.depInternalURL}><span className="font-mono text-xs">{cfg.ssl ? `https://${cfg.fqdn || cfg.hostname}:8443` : `http://${cfg.hostname || 'keycloak'}:8080`}</span></InfoRow>
        <InfoRow label="TLS" help={HELP.depTLS}><span className="font-mono text-xs">{cfg.ssl ? 'Intranet CA' : 'none (HTTP)'}</span></InfoRow>
        <InfoRow label="Admin user" help={HELP.depUser}><span className="font-mono text-xs">{cfg.adminUser || 'admin'}</span></InfoRow>
        {sec.adminPassword && (
          <InfoRow label="Admin password" help={HELP.depPassword}><SecretInline value={sec.adminPassword} /></InfoRow>
        )}
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// VNCForm edits a (not-yet-running) VNC node: the desktop login user + VNC
// password and whether to route apt through the Intranet proxy.
function VNCForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  // The desktop image is pinned to one Ubuntu release (vncImage in app/vnc.go), so a
  // design saved when the node still had a version picker would deploy on 24.04 while
  // its canvas card claimed 22.04. Snap it, the way the catalog-driven forms snap a
  // version that is no longer offered.
  useEffect(() => {
    if (deployed) return
    if (n.os !== 'ubuntu' || n.osVersion !== '24.04') patchNode(n.id, { os: 'ubuntu', osVersion: '24.04' })
  }, [n.id, n.os, n.osVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">VNC</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        XFCE desktop over a browser-based VNC client, with Firefox, the OpenSSH client, the Percona clients
        (MySQL 8.4 with the OpenID Connect plugin, plus PSMDB/Valkey/PostgreSQL), percona-toolkit + ldap-utils
        already in the image (<code>dbcanvas-vnc:ubuntu-24.04</code>).
        The login user has sudo for installing more tools.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <Field label="Desktop user" help={HELP.vncUser} hint="Linux login user (has passwordless sudo).">
        <input className={`${inputCls} ${lock}`} value={n.vncUser ?? 'dbadmin'} disabled={deployed} onChange={(e) => patchNode(n.id, { vncUser: e.target.value })} />
      </Field>

      <Field label="Password" help={HELP.benchPassword} hint={deployed ? 'Set at deploy.' : 'Desktop + VNC password. Empty = VNC_PASSWORD (dbcanvas passwords). VNC uses the first 8 characters.'}>
        <input className={`${inputCls} ${lock}`} value={n.vncPassword || ''} disabled={deployed} placeholder="(VNC_PASSWORD)" onChange={(e) => patchNode(n.id, { vncPassword: e.target.value })} />
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>

      {!deployed && <p className="text-xs text-muted">The web desktop URL + credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// VNCManager shows a deployed VNC node's web desktop URL + credentials.
function VNCManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const sec = dep?.secrets || {}
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const url = cfg.webPort ? `http://${host}:${cfg.webPort}/vnc.html` : null
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">VNC</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <p className="text-xs text-muted">XFCE desktop with Percona clients. Open the web desktop and enter the VNC password.</p>
      {url && (
        <a href={url} target="_blank" rel="noreferrer"
          className="flex items-center justify-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm font-medium text-primary hover:bg-primary/15">
          <Icon.External size={15} /> Open web desktop
        </a>
      )}
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Image" help={HELP.depImage}><span className="font-mono text-xs">{cfg.image || 'ubuntu:24.04'}</span></InfoRow>
        <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname}</span></InfoRow>
        {cfg.webPort ? <InfoRow label="Web desktop" help={HELP.depConsole}><span className="font-mono text-xs">{host}:{cfg.webPort}/vnc.html</span></InfoRow> : null}
        <InfoRow label="Desktop user" help={HELP.vncUser}><span className="font-mono text-xs">{cfg.vncUser || 'dbadmin'} (sudo)</span></InfoRow>
        {sec.vncPassword && (
          <InfoRow label="VNC password" help={HELP.vncPassword}><SecretInline value={sec.vncPassword} /></InfoRow>
        )}
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PMM2Form edits a (not-yet-running) PMM 2 node, and the only thing to edit is the release.
// That is the whole design (app/pmm2.go): PMM 2 is end of life, and this node exists to stand one
// up at a customer's exact version — not to be wired into the stack, so there are no options for
// that. The list is fixed, served by the server so the two cannot disagree.
function PMM2Form({ node: n, patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.pmm2Catalog().then((c) => { if (alive) setCat(c) }).catch(() => { /* keep the saved value */ })
    return () => { alive = false }
  }, [])
  const versions = cat?.versions || (n.version ? [n.version] : [])
  const lock = deployed ? 'opacity-70' : ''
  useEffect(() => {
    if (deployed || !cat?.versions?.length) return
    if (!cat.versions.includes(n.version)) patchNode(n.id, { version: cat.default || cat.versions[0] })
  }, [cat, n.id, n.version, deployed]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">PMM 2</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        A PMM 2 server, which is end of life (the last release was 2.44.1). It is deployed on its own:
        no node on the canvas can be pointed at it, and it gets no certificate, SMTP or single sign-on.
        The admin login is <span className="font-mono">admin</span> / <span className="font-mono">PMM_ADMIN_PASSWORD</span> (dbcanvas passwords).
      </p>
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Field label="Version" help={HELP.pmm2Version} hint={deployed ? 'Locked — the node is deployed.' : 'percona/pmm-server tag. amd64 only.'}>
        <select className={`${inputCls} ${lock}`} value={n.version || ''} disabled={deployed}
          onChange={(e) => patchNode(n.id, { version: e.target.value })}>
          {versions.map((v) => <option key={v} value={v}>{v}{v === cat?.default ? ' (last release)' : ''}</option>)}
        </select>
      </Field>
      {!deployed && <p className="text-xs text-muted">The console URL appears here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PMM2Manager shows a deployed PMM 2 node: where its console is and how to log in. There is
// nothing to manage past that, by design.
function PMM2Manager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const sec = dep?.secrets || {}
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const httpsUrl = cfg.httpsPort ? `https://${host}:${cfg.httpsPort}/` : null
  const httpUrl = cfg.httpPort ? `http://${host}:${cfg.httpPort}/` : null
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">PMM 2</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <p className="text-xs text-muted">
        PMM {cfg.serverVersion || cfg.version} — end of life, and not wired to any other node. To monitor
        something with it, install a PMM 2 client there and register it by hand.
      </p>
      {httpsUrl && (
        <a href={httpsUrl} target="_blank" rel="noreferrer"
          className="flex items-center justify-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm font-medium text-primary hover:bg-primary/15">
          <Icon.External size={15} /> Open PMM 2
        </a>
      )}
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Image" help={HELP.depImage}><span className="font-mono text-xs">{cfg.image}</span></InfoRow>
        <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname}</span></InfoRow>
        {httpsUrl && <InfoRow label="HTTPS · 443" help={HELP.depConsole}><span className="font-mono text-xs">{httpsUrl}</span></InfoRow>}
        {httpUrl && <InfoRow label="HTTP · 80" help={HELP.depConsole}><span className="font-mono text-xs">{httpUrl}</span></InfoRow>}
        <InfoRow label="Login" help={HELP.depPassword}><span className="font-mono text-xs">{cfg.adminUser || 'admin'}</span></InfoRow>
        {sec.adminPassword && <InfoRow label="Password" help={HELP.depPassword}><SecretInline value={sec.adminPassword} /></InfoRow>}
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// LinuxClientForm edits a (not-yet-running) Linux Client node: any OS/version/arch from
// the generic images catalog (the same dbcanvas-systemd:* base images every other
// systemd node type uses), an optional package-manager proxy — and nothing else. No
// product gets installed and there's no PMM monitoring; it's a bare jump box for
// reaching the stack's other nodes from its terminal.
function LinuxClientForm({ node: n, nodes = [], patchNode, deleteNode, dep, deployed, frames = [] }) {
  const { system } = useSettings()
  const [cat, setCat] = useState(null)
  const [eolImgs, setEolImgs] = useState([])
  useEffect(() => {
    let alive = true
    stackApi.imagesCatalog(n.arch).then((c) => {
      if (!alive) return
      setCat(c.images || [])
      setEolImgs(c.eol || [])
    }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  // CentOS 7 comes from the catalogue's separate `eol` list, which the server fills only when EOL
  // is on (app/linuxclient_el7.go). A node that already says CentOS keeps it in the picker even with
  // EOL off — the switch decides what is offered, and must not rewrite a design built while it was on.
  const el7 = n.os === 'centos'
  const eolOn = showEOL(system)
  const imgs = useMemo(() => {
    if (!cat) return []
    const eol = eolOn ? eolImgs : []
    const keep = el7 && !eol.some((i) => i.os === 'centos') ? [{ os: 'centos', osVersion: n.osVersion || '7' }] : []
    return [...cat, ...eol, ...keep]
  }, [cat, eolImgs, eolOn, el7, n.osVersion])
  const lock = deployed ? 'opacity-70' : ''
  const OS_NAMES = { centos: 'centos (end of life)' }

  const osFamilies = [...new Set(imgs.map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]

  // Snap invalid dependent selects once the catalog loads.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Linux Client</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        A bare systemd host with nothing installed — any OS image dbcanvas supports, joined to the
        Intranet DNS/CA. Not monitored by PMM. Install and run whatever clients you need from its terminal.
      </p>

      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{OS_NAMES[o] || o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      {el7 && (
        <p className="rounded-md border border-warning/30 bg-warning/10 px-2 py-1.5 text-[11px] leading-snug text-muted">
          <span className="font-medium text-fg">CentOS 7 is end of life.</span> The stock{' '}
          <span className="font-mono">centos:7</span> image, with yum pointed at vault.centos.org and
          percona-release installed. It runs <span className="font-medium text-fg">without systemd</span> — CentOS 7's
          cannot start on a cgroup v2 Docker host — so there are no services, just the shell. Sample Client
          Code works in every language but C#, and not for Valkey's shell client.
        </p>
      )}

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />

      <DBClientFields node={n} patchNode={patchNode} deployed={deployed} />

      <FileToolFields node={n} patchNode={patchNode} deployed={deployed} />

      <K8sToolFields node={n} patchNode={patchNode} deployed={deployed} frames={frames} />

      {/* Core-dump analysis matches debug symbols to the crashed server's own OS; it is not
          offered on CentOS 7 (validateStack refuses the combination). */}
      {!el7 && <GDBFields node={n} patchNode={patchNode} deployed={deployed} />}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// lcMysqlSeries / lcPsqlSeries / lcClusterSyncOn mirror app/linuxclient_db.go: what Percona
// publishes for each Linux Client release, probed rather than assumed. Debian 13 has no 8.0
// client; CentOS 7 stops at MySQL 8.0 and psql 13, and has no ClusterSync.
export function lcMysqlSeries(os, osVersion) {
  if (os === 'centos') return ['8.0']
  if (os === 'debian' && osVersion === '13') return ['8.4', '9.7']
  return ['8.0', '8.4', '9.7']
}
export function lcPsqlSeries(os) {
  return os === 'centos' ? ['13'] : ['13', '14', '15', '16', '17', '18', '19']
}
export const lcClusterSyncOn = (os) => os !== 'centos'
// The series a node installs when it picked none — mirrors lcMySQLMajor / lcPsqlMajor.
const lcDefault = (list, want) => (list.includes(want) ? want : list[list.length - 1])

// DBClientFields — Percona's database clients on a Linux Client, chosen at design time.
//
// All five come from Percona's own repositories through percona-release. The series pickers offer
// only what the node's release carries; a design saved before the OS changed is refused at
// Validate rather than left to fail inside apt or dnf.
export function DBClientFields({ node: n, patchNode, deployed }) {
  const mySeries = lcMysqlSeries(n.os, n.osVersion)
  const pgSeries = lcPsqlSeries(n.os)
  const myMajor = n.lcMysqlMajor || lcDefault(mySeries, '8.4')
  const pgMajor = n.lcPsqlMajor || lcDefault(pgSeries, '17')
  const pcsm = lcClusterSyncOn(n.os)
  const box = (key, label, note, extra) => (
    <label className="flex items-start gap-2 text-sm">
      <input type="checkbox" className="mt-1" disabled={deployed} checked={!!n[key]}
        onChange={(e) => patchNode(n.id, { [key]: e.target.checked })} />
      <span className="min-w-0 flex-1">
        {label}
        {note && <span className="block text-xs text-muted">{note}</span>}
        {extra}
      </span>
    </label>
  )
  const series = (key, value, list, label) => {
    const ok = list.includes(value)
    return (
      <select className={`${inputCls} mt-1 ${deployed ? 'opacity-70' : ''}`} disabled={deployed} value={ok ? value : ''}
        onChange={(e) => patchNode(n.id, { [key]: e.target.value })} aria-label={label}>
        {!ok && <option value="" disabled>{`${value} is not published for this release — pick one`}</option>}
        {list.map((v) => <option key={v} value={v}>{`${label} ${v}`}</option>)}
      </select>
    )
  }
  return (
    <div className="space-y-2 rounded-lg bg-surface2 p-2">
      <span className="text-xs font-medium text-muted">Database client tools</span>
      {box('lcMysqlClient', 'Percona Server MySQL client', <>The <span className="font-mono">mysql</span> command line client.</>)}
      {box('lcMysqlShell', 'MySQL Shell', <><span className="font-mono">mysqlsh</span>, from the same series as the client.</>)}
      {(n.lcMysqlClient || n.lcMysqlShell) && series('lcMysqlMajor', myMajor, mySeries, 'MySQL')}
      {(n.lcMysqlClient || n.lcMysqlShell) && n.os === 'debian' && n.osVersion === '13' && (
        <p className="text-[11px] text-muted">Percona publishes no 8.0 client for Debian 13.</p>
      )}
      {box('lcMongosh', 'mongosh', 'The MongoDB Shell, from Percona Server for MongoDB.')}
      {box('lcPsql', 'psql', 'The Percona Distribution for PostgreSQL client, put on PATH.',
        n.lcPsql && series('lcPsqlMajor', pgMajor, pgSeries, 'PostgreSQL'))}
      {pcsm
        ? box('lcClusterSync', 'Percona ClusterSync for MongoDB',
          <><span className="font-mono">pcsm</span>. Once deployed, the node's panel syncs one of this stack's MongoDB replica sets or sharded clusters into another, with live progress.</>)
        : <p className="text-[11px] text-muted">Percona ClusterSync for MongoDB is not published for CentOS 7.</p>}
      {n.os === 'centos' && (n.lcMysqlClient || n.lcMysqlShell || n.lcPsql || n.lcMongosh) && (
        <p className="text-[11px] text-muted">CentOS 7 gets Percona's last el7 builds: MySQL 8.0.37, mongosh 2.1.5 and psql 13.</p>
      )}
    </div>
  )
}

// FileToolFields — innodump, binlogsum, gcache-inspector and mydumper on a Linux Client, chosen at
// design time. The first three are static binaries, so every release offers them; mydumper is a
// per-release package, which every release but arm64 Ubuntu 22.04 and CentOS 7 has
// (app/linuxclient_files.go).
export function FileToolFields({ node: n, patchNode, deployed }) {
  return (
    <FileToolChecks obj={n} deployed={deployed} onPatch={(p) => patchNode(n.id, p)}
      fields={[{ key: 'lcInnodump', tool: 'innodump' }, { key: 'lcBinlogsum', tool: 'binlogsum' }, { key: 'lcGcacheInspector', tool: 'gcache' }, { key: 'lcMydumper', tool: 'mydumper' }]}
      footer={<>The latest GitHub release, checksum-verified: the file readers in <span className="font-mono">/usr/local/bin</span>, mydumper in <span className="font-mono">/usr/bin</span>.</>} />
  )
}

// K8sToolFields — kubectl and Helm on a Linux Client, chosen at design time.
//
// Design time rather than "install it from the terminal" for one reason worth stating on the form:
// the kubectl version is not a matter of taste. kubectl supports one minor version either side of
// the API server, and a K3D frame on this canvas pins its k3s — so DBCanvas installs the version
// that matches the cluster in the stack rather than whatever is newest today. The form says which
// version that will be, because the answer changes when a cluster is added or its k3s pinned.
export function K8sToolFields({ node: n, patchNode, deployed, frames = [] }) {
  const k3d = frames.filter((f) => f.type === 'k3d')
  // Mirrors lcKubectlVersion in app/linuxclient_k8s.go: the first Kubernetes frame decides.
  const pinned = k3d.map((f) => f.k3dK3sVersion).find(Boolean)
  const version = (pinned || '').replace(/[-+]k3s.*$/, '')
  const on = !!n.lcKubectl || !!n.lcHelm || !!n.lcCmctl
  return (
    <div className="space-y-2 rounded-lg bg-surface2 p-2">
      <span className="text-xs font-medium text-muted">Kubernetes client tools</span>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed} checked={!!n.lcKubectl}
          onChange={(e) => patchNode(n.id, { lcKubectl: e.target.checked })} />
        <span>
          Install kubectl
          <span className="block text-xs text-muted">
            {k3d.length
              ? <>Version matched to <span className="font-medium text-fg">{k3d[0].label}</span>
                {version ? <> (<span className="font-mono">{version}</span>)</> : ' (the k3s release it deploys)'} —
                kubectl supports one minor either side of the API server.</>
              : 'No Kubernetes cluster on this canvas yet, so the newest k3s release in the catalog is used. Add a K3D frame and it follows that cluster instead.'}
            {' '}Lands on PATH with bash completion and the <span className="font-mono">k</span> alias.
          </span>
        </span>
      </label>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed} checked={!!n.lcHelm}
          onChange={(e) => patchNode(n.id, { lcHelm: e.target.checked })} />
        <span>
          Install Helm
          <span className="block text-xs text-muted">
            Helm 3 from its own installer, which resolves the current release and verifies its
            checksum. It speaks the API server's REST, so no version has to be matched.
          </span>
        </span>
      </label>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed} checked={!!n.lcCmctl}
          onChange={(e) => patchNode(n.id, { lcCmctl: e.target.checked })} />
        <span>
          Install cmctl
          <span className="block text-xs text-muted">
            cert-manager's CLI — <span className="font-mono">cmctl check api</span>, <span className="font-mono">status certificate</span>,{' '}
            <span className="font-mono">renew</span> — for the cert-manager a Kubernetes frame installs. The current
            release, checksum-verified, with bash completion.
          </span>
        </span>
      </label>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed} checked={!!n.lcCfssl}
          onChange={(e) => patchNode(n.id, { lcCfssl: e.target.checked })} />
        <span>
          Install cfssl and cfssljson
          <span className="block text-xs text-muted">
            CloudFlare's PKI toolkit, for making a CA and server certificates by hand —{' '}
            <span className="font-mono">cfssl gencert … | cfssljson -bare server</span>, as the operator TLS docs do.
            Both from the current release, checksum-verified.
          </span>
        </span>
      </label>
      <BigHoleOption value={n.bigHole} deployed={deployed} where="this node"
        disabledReason={n.os === 'centos' ? 'Not on CentOS 7: nginx runs as a service, and this image has no systemd.' : ''}
        onChange={(v) => patchNode(n.id, { bigHole: v })} />
      {on && (
        <p className="rounded-md border border-accent/30 bg-accent/10 px-2 py-1.5 text-[11px] leading-snug text-muted">
          They need a kubeconfig, which this node is not given: the clusters deploy at the same time as
          it does. Take one from the Kubernetes frame's server node — <span className="font-medium text-fg">Kubeconfig</span> for
          admin, <span className="font-medium text-fg">Users</span> for a role-scoped one, which is the more interesting test.
          {!deployed && n.useProxy === false && ' Downloads go direct; tick the Intranet proxy above to send them through Squid.'}
        </p>
      )}
    </div>
  )
}

// GDBFields — turn a Linux Client into a core-dump analysis host.
//
// Both directories live on the *Docker host* and are bind-mounted read-only, so a core the size of
// a server's memory is read where it lies instead of copied. The library directory is the one
// people get wrong: it wants the crashed host's `mysqld` **and** everything `ldd $(which mysqld)`
// printed, together in one place. gdb is then pointed at it twice over — `sysroot` for a copied
// tree, `solib-search-path` for a flat dump — and the copied `mysqld` becomes the binary it reads,
// which is the only way to be certain the code matches the core.
//
// The version picker is not about the binary, then; it is about the *symbols*. A released mysqld
// carries no debug information, and gdb finds it by build-id under /usr/lib/debug — which is what
// the debuginfo packages put there. That is why the node's OS has to be the crashed server's too:
// an el8 build and an el9 build of one version have different build-ids and do not share symbols.
function GDBFields({ node: n, patchNode, deployed }) {
  const [cat, setCat] = useState(null)
  const product = n.gdbProduct || 'ps'
  useEffect(() => {
    if (!n.gdbEnabled) return
    const load = product === 'pxc' ? stackApi.pxcCatalog(n.arch) : stackApi.psCatalog(n.arch)
    load.then((r) => setCat(r?.images || r || [])).catch(() => setCat([]))
  }, [n.gdbEnabled, product, n.arch])

  const imgs = cat || []
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[n.gdbMajor]) || []
  const lock = deployed ? 'opacity-70' : ''

  // Snap the dependent selects once the catalog lands, the same way every other version picker
  // does — a major that this OS has no builds of would otherwise sit there un-deployable.
  useEffect(() => {
    if (deployed || !n.gdbEnabled || !majors.length) return
    const patch = {}
    if (!majors.includes(n.gdbMajor)) { patch.gdbMajor = majors[0]; patch.gdbVersion = '' }
    else if (n.gdbVersion && !minors.includes(n.gdbVersion)) patch.gdbVersion = ''
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.gdbEnabled, n.gdbMajor, n.gdbVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="space-y-2 rounded-lg bg-surface2 p-2">
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed}
          checked={!!n.gdbEnabled}
          onChange={(e) => patchNode(n.id, { gdbEnabled: e.target.checked, gdbProduct: n.gdbProduct || 'ps' })} />
        <span>
          Use this client for core-dump analysis
          <span className="block text-xs text-muted">
            Mounts a core dump and the crashed host's libraries read-only, installs gdb and the
            matching debug symbols, and opens in the <span className="font-medium text-fg">Core Dump
            Analyzer</span> — threads, stack and arguments, without touching the server that crashed.
          </span>
        </span>
      </label>

      {n.gdbEnabled && (
        <>
          <Field label="Core dump directory (on the Docker host)" help={HELP.gdbCoreDir}
            hint="Mounted read-only at /coredumps. Every core file in it is offered.">
            <input className={`${inputCls} font-mono ${lock}`} disabled={deployed}
              placeholder="/srv/coredumps/db7/cores"
              value={n.gdbCoreDir || ''} onChange={(e) => patchNode(n.id, { gdbCoreDir: e.target.value })} />
          </Field>
          <Field label="Library directory (on the Docker host)" help={HELP.gdbLibDir}
            hint="Mounted read-only at /sysroot. Put the crashed host's mysqld here together with everything `ldd $(which mysqld)` listed — gdb reads that copy, so the code is guaranteed to match the core.">
            <input className={`${inputCls} font-mono ${lock}`} disabled={deployed}
              placeholder="/srv/coredumps/db7/libs"
              value={n.gdbLibDir || ''} onChange={(e) => patchNode(n.id, { gdbLibDir: e.target.value })} />
          </Field>

          <div className="grid grid-cols-3 gap-2">
            <Field label="Product" help={HELP.gdbProduct}>
              <select className={`${inputCls} ${lock}`} disabled={deployed} value={product}
                onChange={(e) => patchNode(n.id, { gdbProduct: e.target.value, gdbMajor: '', gdbVersion: '' })}>
                <option value="ps">Percona Server</option>
                <option value="pxc">PXC</option>
              </select>
            </Field>
            <Field label="Major" help={HELP.gdbProduct}>
              <select className={`${inputCls} ${lock}`} disabled={deployed} value={n.gdbMajor || ''}
                onChange={(e) => patchNode(n.id, { gdbMajor: e.target.value, gdbVersion: '' })}>
                {majors.length === 0 && <option value="">…</option>}
                {majors.map((m) => <option key={m} value={m}>{m}</option>)}
              </select>
            </Field>
            <Field label="Version" help={HELP.gdbVersion}>
              <select className={`${inputCls} ${lock}`} disabled={deployed} value={n.gdbVersion || ''}
                onChange={(e) => patchNode(n.id, { gdbVersion: e.target.value })}>
                <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
                {minors.map((v) => <option key={v} value={v}>{v}</option>)}
              </select>
            </Field>
          </div>

          <p className="text-xs text-muted">
            Set this node's <span className="font-medium text-fg">OS to the one the crashed server
            ran</span>: debug symbols are matched to a build by its build-id, and an el8 build and an
            el9 build of the same version do not share them. The analyzer says so if they disagree.
            The server package is installed but never started.
          </p>
        </>
      )}
    </div>
  )
}

// LinuxClientManager shows a deployed Linux Client node's basic connection info — there's
// no service running on it to manage, just the host it joined the stack as.
function LinuxClientManager({ dep, onDeleteNode, stackId }) {
  const cfg = dep?.config || {}
  const gdb = !!cfg.gdbEnabled
  const ready = cfg.gdbStatus === 'ready'
  // Read back off the node at deploy, not from what was asked for — see linuxClientConfig.
  const tools = [cfg.kubectlVersion && `kubectl ${cfg.kubectlVersion}`, cfg.helmVersion && `helm ${cfg.helmVersion}`,
    cfg.cmctlVersion && `cmctl ${cfg.cmctlVersion}`].filter(Boolean)
  // cfssl needs no cluster, so it is listed on its own rather than in the kubeconfig note below.
  const cfssl = cfg.cfsslVersion
  // The binaries that landed, for the "… are on PATH" line: "kubectl", "kubectl and helm", "kubectl, helm and cmctl".
  const toolNames = [cfg.kubectlVersion && 'kubectl', cfg.helmVersion && 'helm', cfg.cmctlVersion && 'cmctl'].filter(Boolean)
  const dbClients = cfg.dbClients || []
  const fileTools = cfg.fileTools || []
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Linux Client</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <p className="text-xs text-muted">
        {gdb
          ? "Set up for core-dump analysis. Its terminal is still a plain shell if you want gdb by hand."
          : tools.length
            ? "A jump box with the Kubernetes client tools on it. Open its terminal and point them at a cluster."
            : dbClients.length
              ? "A jump box with database client tools on it. Open its terminal and point them at this stack's databases."
            : fileTools.length
              ? "A jump box with MySQL file tools on it. Copy a table's files or a galera.cache onto it and read them from its terminal."
            : "No product installed — but Sample Client Code will put a runnable client program on it, install whatever that program needs, and run it against any database in this stack."}
      </p>
      <BigHoleLink port={cfg.bigHolePort} />
      {!!tools.length && (
        <div className="rounded-lg border border-accent/30 bg-accent/10 px-3 py-2 text-[11px] leading-snug text-muted">
          {toolNames.map((t, i) => (
            <span key={t}>
              {i > 0 && (i === toolNames.length - 1 ? ' and ' : ', ')}
              <span className="font-mono text-fg">{t}</span>
              {t === 'kubectl' && <> (and the <span className="font-mono">k</span> alias)</>}
            </span>
          ))}
          {toolNames.length === 1 ? ' is' : ' are'} on PATH. Copy the stack's clusters into <span className="font-mono">~/.kube/config</span> below, or
          a role-scoped one from a Kubernetes frame's <span className="font-medium text-fg">Users</span> tab.
        </div>
      )}
      <LinuxClientKubeconfig stackId={stackId} nodeId={dep.nodeId} />
      {dbClients.some((c) => c.tool === 'pcsm') && dep.state === 'running' && <ClusterSyncPanel stackId={stackId} nodeId={dep.nodeId} />}
      <Button size="sm" className="w-full" onClick={() => {
        sendHandoff('dbcanvas.sampleCodeNode', `${stackId}/${dep.nodeId}`)
        location.hash = 'sample-code'
      }}>
        <Icon.Terminal size={15} /> Sample Client Code
      </Button>
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Image" help={HELP.depImage}><span className="font-mono text-xs">{cfg.image || ''}</span></InfoRow>
        <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname}</span></InfoRow>
        {!!dbClients.length && (
          <InfoRow label="Database clients" help={HELP.depDBClients}>
            <span className="font-mono text-xs">{dbClients.map((c) => `${c.tool} ${c.version}`).join(' · ')}</span>
          </InfoRow>
        )}
        {!!fileTools.length && (
          <InfoRow label="MySQL tools" help={HELP.depFileTools}>
            <span className="font-mono text-xs">{fileTools.map((c) => `${c.tool} ${c.version}`).join(' · ')}</span>
          </InfoRow>
        )}
        {!!tools.length && (
          <InfoRow label="Kubernetes tools" help={HELP.depK8sTools}>
            <span className="font-mono text-xs">{tools.join(' · ')}</span>
          </InfoRow>
        )}
        {!!cfssl && (
          <InfoRow label="Certificate tools" help={HELP.depCfssl}>
            <span className="font-mono text-xs">cfssl {cfssl} · cfssljson {cfssl}</span>
          </InfoRow>
        )}
        {gdb && <>
          <InfoRow label="Core dumps" help={HELP.depCoreDumps}><span className="font-mono text-xs">{cfg.gdbCoreDir} ({cfg.gdbCoreCount ?? 0})</span></InfoRow>
          <InfoRow label="Libraries" help={HELP.depLibraries}><span className="font-mono text-xs">{cfg.gdbLibDir}</span></InfoRow>
          <InfoRow label="Debugging" help={HELP.depDebugging}><span className="font-mono text-xs">{cfg.gdbBinary || 'nothing found'}</span></InfoRow>
        </>}
      </div>
      {gdb && (
        <>
          <div className={`rounded-lg px-3 py-2 text-[11px] leading-snug ${ready
            ? 'border border-accent/30 bg-accent/10 text-muted' : 'border border-warning/30 bg-warning/10 text-muted'}`}>
            {ready ? (
              <>
                <span className="font-medium text-fg">Ready.</span> gdb is reading{' '}
                <span className="font-mono">{cfg.gdbBinary}</span>{' '}
                {cfg.gdbBinaryFrom === 'mounted'
                  ? '— the copy taken off the crashed host, so the code matches the core exactly'
                  : '— the installed package, because no mysqld was mounted alongside the libraries'}
                , with separate debug symbols installed.
              </>
            ) : (
              <><span className="font-medium text-fg">Limited.</span> {cfg.gdbStatus}</>
            )}
          </div>
          <Button size="sm" className="w-full" onClick={() => {
            sendHandoff('dbcanvas.gdbTarget', `${stackId}/${dep.nodeId}`)
            location.hash = 'core-dump'
          }}>
            <Icon.CoreDump size={15} /> Open analyzer
          </Button>
        </>
      )}
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// LinuxClientKubeconfig puts the stack's Kubernetes clusters in a Linux Client's
// /root/.kube/config — every running K3D or Kubeadm frame's admin kubeconfig, merged, one context per
// cluster named after its frame — and picks the current context. Hidden when the stack has no
// Kubernetes frame. See app/linuxclient_kubeconfig.go.
function LinuxClientKubeconfig({ stackId, nodeId }) {
  const [state, setState] = useState(null)
  const [busy, setBusy] = useState('')
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')
  useEffect(() => {
    let alive = true
    stackApi.lcKubeconfig(stackId, nodeId).then((s) => { if (alive) setState(s) }).catch((e) => { if (alive) setErr(e.message) })
    return () => { alive = false }
  }, [stackId, nodeId])
  if (!state && !err) return null
  if (state && !state.clusters.length) return null

  const running = (state?.clusters || []).filter((c) => c.running)
  const copy = async () => {
    setBusy('copy'); setErr(''); setMsg('')
    try {
      const r = await stackApi.lcKubeconfigCopy(stackId, nodeId)
      setState(r.state)
      setMsg([
        `${r.copied} cluster${r.copied === 1 ? '' : 's'} in /root/.kube/config.`,
        r.skipped?.length ? `Skipped: ${r.skipped.join('; ')}.` : '',
        r.backup ? `The file that was there could not be read and is kept as ${r.backup}.` : '',
      ].filter(Boolean).join(' '))
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const use = async (context) => {
    setBusy('ctx'); setErr(''); setMsg('')
    try { setState(await stackApi.lcKubeContext(stackId, nodeId, context)) } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  // What a copy would add that the file does not have yet.
  const missing = running.filter((c) => !(state?.contexts || []).some((x) => x.name === c.context))

  return (
    <div className="space-y-2 rounded-lg border p-3 text-sm">
      <div className="flex items-center justify-between">
        <span className="font-medium">Kubeconfig</span>
        <Help text={HELP.lcKubeconfig} />
      </div>
      {state && (
        <div className="space-y-1 text-xs">
          {state.clusters.map((c) => (
            <div key={c.frameId} className="flex items-center justify-between gap-2">
              <span className="truncate font-mono">{c.context}</span>
              {c.running
                ? <Badge tone={(state.contexts || []).some((x) => x.name === c.context) ? 'success' : 'muted'}>
                    {(state.contexts || []).some((x) => x.name === c.context) ? 'in config' : 'not copied'}
                  </Badge>
                : <Badge tone="warning">not running</Badge>}
            </div>
          ))}
        </div>
      )}
      <Button size="sm" className="w-full" disabled={!!busy || !running.length} onClick={copy}>
        <Icon.Copy size={14} /> {busy === 'copy' ? 'Copying…'
          : state?.exists ? (missing.length ? `Copy ${missing.length} more to /root/.kube/config` : 'Copy again to /root/.kube/config')
            : 'Copy to /root/.kube/config'}
      </Button>
      {state?.exists && state.contexts.length > 0 && (
        <Field label="Current context" help={HELP.lcKubeContext}>
          <select className={inputCls} value={state.current || ''} disabled={!!busy} onChange={(e) => use(e.target.value)}>
            {!state.current && <option value="">none</option>}
            {state.contexts.map((c) => (
              <option key={c.name} value={c.name}>{c.name}{c.managed ? '' : ' (added by hand)'}</option>
            ))}
          </select>
        </Field>
      )}
      {state?.note && <div className="text-[11px] text-warning">{state.note}</div>}
      {msg && <div className="text-[11px] text-muted">{msg}</div>}
      {err && <div className="text-[11px] text-danger">{err}</div>}
    </div>
  )
}

// SimDashboardLink is the "Open Dashboard" button shown on every first-party sim
// node's Manager, once deployed — its dashboard port is published to the host
// (like PMM's own HTTP/HTTPS ports; see provisionPMM/each sim's provision* for
// the backend half of this), so it opens directly in the host's own browser
// instead of requiring a VNC desktop.
//
// inWindow makes a plain click open the page in a DBCanvas browser window
// (browser/BrowserProvider.jsx) rather than a new tab: Pager Panic's terminals work
// only there. Ctrl/Cmd-click and the right-click menu still open a tab.
function SimDashboardLink({ port, inWindow, label = 'Open Dashboard' }) {
  if (!port) return null
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const url = `http://${host}:${port}/`
  return (
    <a href={url} target="_blank" rel="noreferrer" data-open-in-window={inWindow ? '1' : undefined}
      className="flex items-center justify-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm font-medium text-primary hover:bg-primary/15">
      <Icon.External size={15} /> {label}
    </a>
  )
}

// Mirrors mcaDefaultPasswords() in app/mongodb.go — shown as the placeholder so an
// empty field says what the password will actually be rather than looking unset.
export const MCA_DEFAULT_ADMIN_PW = 'madmin_password'
export const MCA_DEFAULT_RO_PW = 'madmin_ro_password'

// MClusterAdminForm edits a (not-yet-deployed) MClusterAdmin node.
//
// No association line and nothing to point it at: the panel is configured through
// its own UI, so the connection URI is typed in there by whoever opens it. What this
// form owns is the pair of passwords the accounts get, and whether the panel starts
// read-only.
export function MClusterAdminForm({ node: n, patchNode, deleteNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MClusterAdmin</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        A MongoDB administration panel: topology and replica-set status, sharding and the balancer,
        current operations, slow queries with explain, indexes, profiling, users and roles, oplog
        stats. Its web UI is published to the host once deployed — no VNC desktop needed.
      </p>
      <p className="text-xs text-muted">
        You enter the connection URI in the panel itself, which is why this node draws no
        association lines. Tick <span className="font-medium">Add MClusterAdmin credentials</span>{' '}
        on a MongoDB in this stack and it creates <span className="font-mono">madmin</span> and{' '}
        <span className="font-mono">madmin-ro</span> with the passwords below — then the host is
        the only thing left to type.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      {/* The passwords live on the panel, not on each database: this is the node you
          log in from, so it is the one place to look them up, and every MongoDB in
          the stack that adds the credentials uses this pair. */}
      <Field label="madmin password" help={HELP.mcaAdminPassword}
        hint={`Full administration. Empty = ${MCA_DEFAULT_ADMIN_PW}.`}>
        <input className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} disabled={deployed}
          placeholder={MCA_DEFAULT_ADMIN_PW} value={n.mcaAdminPassword || ''}
          onChange={(e) => patchNode(n.id, { mcaAdminPassword: e.target.value })} />
      </Field>
      <Field label="madmin-ro password" help={HELP.mcaAdminPassword}
        hint={`Read-only. Empty = ${MCA_DEFAULT_RO_PW}.`}>
        <input className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} disabled={deployed}
          placeholder={MCA_DEFAULT_RO_PW} value={n.mcaReadonlyPassword || ''}
          onChange={(e) => patchNode(n.id, { mcaReadonlyPassword: e.target.value })} />
      </Field>

      {/* A checkbox rather than a Toggle: every other option on this canvas is one,
          and Toggle is not even imported here. */}
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.viewOnly} disabled={deployed}
          onChange={(e) => patchNode(n.id, { viewOnly: e.target.checked })} />
        <span>Read-only panel (--view-only)</span><Help text={HELP.mcaViewOnly} />
      </label>
      {!!n.viewOnly && (
        <p className="text-xs text-muted">
          Sign in as <span className="font-mono">madmin-ro</span> to match it, and MongoDB refuses
          the writes the panel is already not offering.
        </p>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// MClusterAdminManager shows a deployed panel: the way in, and the two accounts to
// sign in with. No connection string — the panel takes the URI itself, so what
// DBCanvas can usefully hand over is the credentials, masked, and copyable while
// still masked (which is how they are actually used).
export function MClusterAdminManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const sec = dep?.secrets || {}
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MClusterAdmin</span>
        <div className="flex items-center gap-1.5">
          {cfg.viewOnly && <Badge tone="muted">read-only</Badge>}
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      </div>
      <SimDashboardLink port={cfg.httpPort} />

      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="madmin" help={HELP.mcaAccounts}><SecretInline value={sec.adminPassword} /></InfoRow>
        <InfoRow label="madmin-ro" help={HELP.mcaAccounts}><SecretInline value={sec.readonlyPassword} /></InfoRow>
      </div>
      <p className="text-xs text-muted">
        Connect from the panel with{' '}
        <span className="break-all font-mono">mongodb://madmin:&lt;password&gt;@&lt;host&gt;:27017/?authSource=admin</span>{' '}
        — a MongoDB in this stack has those accounts if you ticked{' '}
        <span className="font-medium">Add MClusterAdmin credentials</span> on it, and{' '}
        <span className="font-mono">&lt;host&gt;</span> is that node&apos;s name on the canvas (a
        replica set takes its members, comma-separated, plus <span className="font-mono">&amp;replicaSet=</span>).
      </p>

      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8787</span></InfoRow>
        <InfoRow label="Version" help={HELP.depVersion}><span className="font-mono text-xs">{cfg.version || '—'}</span></InfoRow>
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// SupportSimForm edits a (not-yet-running) Support Sim node: nothing to
// configure but the link, resolved the way the backend's supportSimTarget does — and a
// note on whether that target actually has mongot, since without it the desk runs on
// an in-app scan and the point of the sim is $vectorSearch.
function SupportSimForm({ node: n, nodes, frames, edges, patchNode, deleteNode, dep, deployed }) {
  const linked = (() => {
    for (const e of edges) {
      const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
      if (!other) continue
      const pnode = nodes.find((x) => x.id === other && x.type === 'psm')
      if (pnode) return { kind: 'psm', label: pnode.label, search: false }
      const f = frames.find((x) => x.id === other && ['psmrs', 'psmdb', 'k3d'].includes(x.type))
      if (f) return { kind: f.type, label: f.label, search: f.type === 'k3d' ? (f.k3dOperator === 'psmdb' && !!f.k3dVectorSearch) : !!f.vectorSearch, frame: f }
    }
    return null
  })()
  const KIND_LABEL = { psm: 'PSMDB', psmrs: 'PSMDB Replica Set', psmdb: 'PSMDB Sharded', k3d: 'Kubernetes (PSMDB operator)' }
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Support Sim</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        A help desk run on MongoDB Vector Search. Tickets arrive continuously; each is embedded in this
        node (all-MiniLM-L6-v2, 384 dimensions, no external API) and searched with <span className="font-mono">$vectorSearch</span> to
        answer it from similar resolved tickets, route it, merge repeats and spot outages, while keyword
        search (<span className="font-mono">$search</span>) is scored on the same tickets. The dashboard also has a Search
        Showdown and a hands-on Vector Lab.
      </p>
      {linked ? (
        <>
          <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
            Linked to {KIND_LABEL[linked.kind]} <span className="font-mono font-medium">{linked.label}</span>
          </div>
          {linked.kind === 'k3d' && linked.frame?.k3dOperator !== 'psmdb' ? (
            <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
              That Kubernetes frame does not run the Percona Operator for MongoDB.
            </div>
          ) : !linked.search && (
            <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
              {linked.kind === 'psm'
                ? 'A standalone node cannot run mongot (it needs a replica set). The desk will work on an in-app scan instead of $vectorSearch: use a PSMDB Replica Set (one member is enough) with Vector search on.'
                : 'Vector search is off on that frame, so the desk will work on an in-app scan instead of $vectorSearch. Tick Vector search on the frame.'}
            </div>
          )}
        </>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked. Draw an association line from a PSMDB Replica Set or Sharded frame (Vector search on), or a K3D frame running the MongoDB operator, to this node.
        </div>
      )}
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// SupportSimManager shows a deployed Support Sim's dashboard link and its target.
function SupportSimManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const KIND_LABEL = { psm: 'PSMDB', psmrs: 'PSMDB Replica Set', psmdb: 'PSMDB Sharded', k3d: 'Kubernetes (PSMDB operator)' }
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Support Sim</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8095</span></InfoRow>
        <InfoRow label="Linked to" help={HELP.depLinkedTo}><span className="font-mono text-xs">{cfg.targetName} ({KIND_LABEL[cfg.targetKind] || cfg.targetKind})</span></InfoRow>
        <InfoRow label="Vector search" help={HELP.vectorSearch}><span className="text-xs">{cfg.vectorSearch ? 'mongot ($vectorSearch)' : 'off: in-app scan'}</span></InfoRow>
      </div>
      <p className="text-xs text-muted">Tabs: Live Desk · Search Showdown · Vector Lab · Under the Hood.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PGV_LINKABLE_KINDS are the endpoint kinds a pgvector Support Sim links to — mirrors
// pgVectorSimTarget in app/pgvectorsim.go.
const PGV_LINKABLE_KINDS = new Set(['pg', 'patroni', 'repmgr', 'pgstream', 'spock', 'haproxy', 'pgbouncer', 'k3d'])
const PGV_KIND_LABEL = {
  pg: 'PostgreSQL', patroni: 'Patroni Cluster', repmgr: 'repmgr Cluster', pgstream: 'PostgreSQL Replication', spock: 'Spock Cluster',
  haproxy: 'HAProxy', pgbouncer: 'PgBouncer', k3d: 'Kubernetes',
}

// pgvLinked resolves a pgvector Support Sim's target the way pgVectorSimTarget does, and
// whether the PostgreSQL behind it has pgvector on (pgVectorSimHasPGVector): for a router,
// its backend's option; for a K3D frame, the Percona operator's.
function pgvLinked(n, nodes, frames, edges) {
  const otherOf = (id) => {
    const out = []
    for (const e of edges) {
      if (e.from.node === id) out.push(e.to.node)
      else if (e.to.node === id) out.push(e.from.node)
    }
    return out
  }
  const backendOf = (id) => {
    for (const o of otherOf(id)) {
      const f = frames.find((x) => x.id === o && ['patroni', 'repmgr', 'pgstream', 'spock', 'pxc', 'mysql'].includes(x.type))
      if (f) return { label: f.label, pgVector: !!f.pgVector, pg: ['patroni', 'repmgr', 'pgstream', 'spock'].includes(f.type) }
      const p = nodes.find((x) => x.id === o && x.type === 'pg' && !x.frameId)
      if (p) return { label: p.label, pgVector: !!p.pgVector, pg: true }
    }
    return null
  }
  for (const other of otherOf(n.id)) {
    const node = nodes.find((x) => x.id === other)
    if (node && ((node.type === 'pg' && !node.frameId) || (node.type === 'haproxy' && !node.frameId) || node.type === 'pgbouncer')) {
      if (node.type === 'pg') return { kind: 'pg', label: node.label, pgVector: !!node.pgVector, ok: true }
      const back = backendOf(node.id)
      return { kind: node.type, label: node.label, back, pgVector: !!back?.pgVector, ok: !!back?.pg }
    }
    const f = frames.find((x) => x.id === other && ['patroni', 'repmgr', 'pgstream', 'spock', 'k3d'].includes(x.type))
    if (f) {
      if (f.type === 'k3d') {
        const ok = ['pg', 'cnpg', 'pgo'].includes(f.k3dOperator)
        return { kind: 'k3d', label: f.label, frame: f, ok, pgVector: ['pg', 'cnpg', 'pgo'].includes(f.k3dOperator) && !!f.k3dPgVector }
      }
      return { kind: f.type, label: f.label, pgVector: !!f.pgVector, ok: true }
    }
  }
  return null
}

// PGVectorSimForm edits a (not-yet-running) pgvector Support Sim node: nothing to configure
// but the link, plus a note when the PostgreSQL behind it has no pgvector — the desk then
// stores embeddings as real[] and scans them in the app.
function PGVectorSimForm({ node: n, nodes, frames, edges, patchNode, deleteNode, dep, deployed }) {
  const linked = pgvLinked(n, nodes, frames, edges)
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">pgvector Support Sim</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        The Support Sim's help desk on PostgreSQL. Tickets arrive continuously; each is embedded in this
        node (all-MiniLM-L6-v2, 384 dimensions, no external API), stored in a pgvector <span className="font-mono">vector</span> column
        and searched through an HNSW index with <span className="font-mono">{'<=>'}</span> to answer it from similar resolved
        tickets, route it, merge repeats and spot outages, while keyword search is scored on the same tickets.
        The sim creates its own <span className="font-mono">supportsim</span> database when it may.
      </p>
      {linked ? (
        <>
          <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
            Linked to {PGV_KIND_LABEL[linked.kind]} <span className="font-mono font-medium">{linked.label}</span>
            {linked.back && <> in front of <span className="font-mono font-medium">{linked.back.label}</span></>}
          </div>
          {!linked.ok ? (
            <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
              {linked.kind === 'k3d'
                ? 'That Kubernetes frame does not run a PostgreSQL operator.'
                : `That ${PGV_KIND_LABEL[linked.kind]} node does not front exactly one PostgreSQL backend.`}
            </div>
          ) : !linked.pgVector && (
            <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
              {linked.kind === 'k3d' && linked.frame?.k3dOperator !== 'pg'
                ? 'Only the Percona Operator for PostgreSQL offers pgvector here. Without it the sim stores embeddings as real[] and scans in the app.'
                : `Turn on pgvector on ${linked.back ? linked.back.label : linked.label} to use HNSW indexes; without it the sim stores embeddings as real[] and scans in the app.`}
            </div>
          )}
        </>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked. Draw an association line from a PostgreSQL node, a Patroni, repmgr or Spock frame,
          an HAProxy or PgBouncer node in front of one, or a K3D frame running a PostgreSQL operator, to this node.
        </div>
      )}
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PGVectorSimManager shows a deployed pgvector Support Sim's dashboard link and its target.
function PGVectorSimManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">pgvector Support Sim</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8095</span></InfoRow>
        <InfoRow label="Linked to" help={HELP.depLinkedTo}><span className="font-mono text-xs">{cfg.targetName} ({cfg.targetKind})</span></InfoRow>
        {cfg.endpoint && <InfoRow label="Endpoint"><span className="font-mono text-xs">{cfg.endpoint}</span></InfoRow>}
        <InfoRow label="pgvector" help={HELP.pgVector}><span className="text-xs">{cfg.pgVector ? 'on (HNSW index, <=>)' : 'off: real[] + in-app scan'}</span></InfoRow>
      </div>
      <p className="text-xs text-muted">Tabs: Live Desk · Search Showdown · Vector Lab · Under the Hood.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// SS_ENGINES mirrors stockSimImplementedEngines in app/stocksim.go, which in
// turn mirrors store.Implemented() inside the sim image. Offering only what the
// binary implements means a user can never configure a target that would be
// refused at startup. `ready` flips as each engine's store lands.
const SS_ENGINES = [
  { id: 'mysql', label: 'MySQL / Percona Server', port: 3306, ready: true },
  { id: 'postgres', label: 'PostgreSQL', port: 5432, ready: true },
  { id: 'mongodb', label: 'MongoDB', port: 27017, ready: true },
  { id: 'valkey', label: 'Valkey', port: 6379, ready: true },
]
// SS_LINK_TYPES mirrors simLinkedTarget in app/simtarget.go: every canvas target
// a Stock Market Sim node can be linked to, node or frame, with the label the
// form shows for it. Keys are node/frame types — which for these are also the
// coarse kinds the backend switches on.
export const SS_LINK_TYPES = {
  // Standalone database nodes.
  ps: 'Percona Server',
  mariadb: 'MariaDB',
  mysqlce: 'MySQL',
  pg: 'PostgreSQL',
  psm: 'PS MongoDB',
  valkey: 'Valkey',
  // Cluster frames.
  pxc: 'PXC cluster',
  mysql: 'MySQL replication',
  innodb: 'InnoDB Cluster / Group Replication',
  mariadbrepl: 'MariaDB replication',
  mariadbgalera: 'MariaDB Galera',
  mysqlcerepl: 'MySQL replication (CE)',
  mysqlceinnodb: 'MySQL InnoDB Cluster (CE)',
  patroni: 'Patroni cluster',
  repmgr: 'repmgr cluster',
  pgstream: 'streaming replication cluster',
  spock: 'Spock cluster',
  k3d: 'Kubernetes operator cluster',
  psmrs: 'PSMDB replica set',
  psmdb: 'PSMDB sharded cluster',
  valkeycluster: 'Valkey cluster',
  // Routers. HAProxy's engine depends on the backend, so SS_LINK_ENGINE leaves it
  // out and the form reads the engine off the deployed node instead; the other two
  // each speak one protocol and front nothing else, so they are in it.
  haproxy: 'HAProxy',
  proxysql: 'ProxySQL',
  pgbouncer: 'PgBouncer',
}

// SS_LINKABLE_KINDS is the same set as endpointKind reports it, for the edge rule.
const SS_LINKABLE_KINDS = new Set(Object.keys(SS_LINK_TYPES))

// CONNECTABLE_FRAMES are the cluster frames that expose connection ports, so a
// line can be drawn to or from the frame itself.
//
// A frame type missing from here has no grab handles at all, which looks
// identical to a rule that refuses the link — the edge simply never starts.
// That is what kept a Stock Market Sim node from reaching any of the MySQL
// frames below: the backend accepted them and endpointKind named them, but
// there was nothing on screen to drag from. The node-side equivalent is the
// `ports` flag in NODE_TYPES, which has to be true for the same reason.
export const CONNECTABLE_FRAMES = new Set([
  'pxc', 'proxysql', 'mysql', 'innodb',
  'mariadbrepl', 'mariadbgalera', 'mysqlcerepl', 'mysqlceinnodb',
  'patroni', 'repmgr', 'pgstream', 'spock', 'k3d',
  'valkeycluster', 'psmrs', 'psmdb',
  // A Kubeadm Cluster takes one line, to the Pager Panic game played against it.
  'kubeadm',
])

// SS_AIO_ENGINE mirrors aioEngineForKind in app/aio_target.go: which All in One
// families are databases this application can drive. The absentees — Valkey,
// the two proxies and Orchestrator — are the same ones every other tool in the
// app declines to treat as a query target.
const SS_AIO_ENGINE = { mysql: 'mysql', postgres: 'postgres', mongodb: 'mongodb' }
// SS_LINK_ENGINE mirrors stockSimEngineForKind in app/stocksim.go. In linked
// mode the engine comes from the target at the other end of the line, not from
// the ssEngine field, which only manual mode fills in.
//
// The two routers and the Kubernetes frame are absent for the same reason they
// are absent there: their engine is a property of something else. ProxySQL is
// always MySQL-family, but HAProxy fronts either family, and working out which
// from the canvas is the backend's job — the form treats an unresolved engine
// as "unknown" and simply keeps the size field, which is the harmless
// direction to be wrong in. A K3D frame resolves through SS_K3D_ENGINE below.
export const SS_LINK_ENGINE = {
  ps: 'mysql', mariadb: 'mysql', mysqlce: 'mysql',
  pxc: 'mysql', mysql: 'mysql', innodb: 'mysql',
  mariadbrepl: 'mysql', mariadbgalera: 'mysql',
  mysqlcerepl: 'mysql', mysqlceinnodb: 'mysql',
  proxysql: 'mysql',
  pg: 'postgres', patroni: 'postgres', repmgr: 'postgres', pgstream: 'postgres', spock: 'postgres',
  pgbouncer: 'postgres',
  psm: 'mongodb', psmrs: 'mongodb', psmdb: 'mongodb',
  valkey: 'valkey', valkeycluster: 'valkey',
}

// SS_K3D_ENGINE mirrors k3dOperatorEngine in app/simtarget_k3d.go: a Kubernetes
// frame's engine is whichever of the six operators it runs, not the frame type,
// so it is absent from SS_LINK_ENGINE for the same reason the routers are.
// A frame with no operator selected has no database in it to drive.
export const SS_K3D_ENGINE = {
  pxc: 'mysql', ps: 'mysql',
  psmdb: 'mongodb',
  pg: 'postgres', cnpg: 'postgres', pgo: 'postgres',
}

// ssLinkEngine resolves one linked target — as SS_LINK_TYPES describes it, plus
// the operator a Kubernetes frame carries — to the engine the sim will speak.
export function ssLinkEngine(target) {
  if (!target) return ''
  if (target.kind === 'k3d') return SS_K3D_ENGINE[target.operator] || ''
  return SS_LINK_ENGINE[target.kind] || ''
}

// SS_CAN_GROW mirrors stockSimGrowable / store.CanGrowToSize: Valkey's tick
// history is a length-capped stream, so no amount of writing makes it bigger.
const SS_CAN_GROW = (engine) => engine !== 'valkey'

// SS_LAB mirrors each store's Capabilities() in the sim image: which of the
// three deliberate-problem knobs an engine can actually turn. MongoDB gets only
// the collection-count one — its transactions need a replica set this node may
// not be pointed at, and a spilling aggregation is a flag rather than a memory
// limit. Valkey gets none: no snapshot, no table handles, no query planner.
const SS_LAB = (engine) => {
  const sql = engine === 'mysql' || engine === 'postgres'
  return {
    idleTxn: sql,
    extraTables: sql || engine === 'mongodb',
    tempTables: sql,
    lockContention: sql,
    // A collection scan is the same pathology as a table scan, and MongoDB
    // reports it honestly in explain's totalDocsExamined.
    scanQueries: sql || engine === 'mongodb',
    writePressure: sql,
  }
}

// SS_LAB_ANY says whether the lab section has anything to show at all, so an
// engine that supports none of it gets no empty disclosure to open.
const SS_LAB_ANY = (engine) => Object.values(SS_LAB(engine)).some(Boolean)

// fmtTargetBytes mirrors stockSimFormatSize, for the deployed node's panel.
function fmtTargetBytes(n) {
  if (!n) return "doesn't grow"
  if (n >= 2 ** 40) return (n / 2 ** 40).toFixed(2) + ' TiB'
  if (n >= 2 ** 30) return (n / 2 ** 30).toFixed(2) + ' GiB'
  if (n >= 2 ** 20) return (n / 2 ** 20).toFixed(1) + ' MiB'
  return (n / 2 ** 10).toFixed(0) + ' KiB'
}

// SS_TARGET_KIND_LABEL names the kind a *deployed* node resolved to. That is a
// superset of SS_LINK_TYPES: waitStockSimTarget rewrites a router's kind to
// name the backend it turned out to be fronting, because "HAProxy" alone does
// not tell you what the application is actually talking to.
const SS_TARGET_KIND_LABEL = {
  ...SS_LINK_TYPES,
  // A Kubernetes frame resolves to the operator that built the database, not to
  // "Kubernetes" — which of the six it was is the whole story of what the
  // application is talking to. Plain 'k3d' stays for nodes deployed before the
  // kind carried the operator.
  'k3d-pxc': 'PXC operator (Kubernetes)',
  'k3d-ps': 'Percona Server operator (Kubernetes)',
  'k3d-psmdb': 'PSMDB operator (Kubernetes)',
  'k3d-pg': 'Percona PostgreSQL operator (Kubernetes)',
  'k3d-cnpg': 'CloudNativePG (Kubernetes)',
  'k3d-pgo': 'Crunchy PGO (Kubernetes)',
  'haproxy-pxc': 'HAProxy → PXC cluster',
  'haproxy-mysql': 'HAProxy → MySQL replication',
  'haproxy-patroni': 'HAProxy → Patroni cluster',
  'haproxy-repmgr': 'HAProxy → repmgr cluster',
  'haproxy-pgstream': 'HAProxy → streaming replication cluster',
  'haproxy-spock': 'HAProxy → Spock cluster',
  'pgbouncer-pg': 'PgBouncer → PostgreSQL',
  'pgbouncer-patroni': 'PgBouncer → Patroni cluster',
  'pgbouncer-repmgr': 'PgBouncer → repmgr cluster',
  'pgbouncer-pgstream': 'PgBouncer → streaming replication cluster',
  'pgbouncer-spock': 'PgBouncer → Spock cluster',
  'proxysql-pxc': 'ProxySQL → PXC cluster',
  'proxysql-mysql': 'ProxySQL → MySQL replication',
  'aio-mysql': 'All in One (MySQL)',
  'aio-postgres': 'All in One (PostgreSQL)',
  'aio-mongodb': 'All in One (MongoDB)',
  'external-mysql': 'External MySQL',
  'external-postgres': 'External PostgreSQL',
  'external-mongodb': 'External MongoDB',
  'external-valkey': 'External Valkey',
}

// StockSimForm edits a (not-yet-running) Stock Market Sim node. It is the only
// app-simulator form with two connection modes: linked to a database node on
// the canvas (resolved from the drawn edge the way every sibling does), or a
// manual connection typed in here — which needs no edge and can reach a
// database outside the stack entirely.
function StockSimForm({ node: n, nodes, frames, edges, stackId, patchNode, deleteNode, dep, deployed }) {
  const mode = n.ssMode === 'manual' || n.ssMode === 'aio' ? n.ssMode : 'linked'
  const engine = n.ssEngine || 'mysql'
  const engineDef = SS_ENGINES.find((e) => e.id === engine) || SS_ENGINES[0]
  const [test, setTest] = useState(null)
  const [testing, setTesting] = useState(false)

  // Mirrors simLinkedTarget's edge walk: a standalone database node, a router,
  // or a cluster frame. Nodes are checked before frames, and a node inside a
  // frame is skipped, exactly as the backend does it — otherwise a line drawn
  // to a cluster member would read as a link to a database this app cannot
  // address on its own.
  const linkedTarget = (() => {
    for (const e of edges) {
      const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
      if (!other) continue
      const db = nodes.find((x) => x.id === other && SS_LINK_TYPES[x.type] && !x.frameId)
      if (db) return { kind: db.type, label: db.label }
      const fr = frames.find((x) => x.id === other && SS_LINK_TYPES[x.type])
      // k3dOperator rides along because a Kubernetes frame's engine is the
      // operator's, not the frame type's — see ssLinkEngine.
      if (fr) return { kind: fr.type, label: fr.label, operator: fr.k3dOperator || '' }
    }
    return null
  })()

  // The All in One nodes in this stack, and the instances declared on the
  // chosen one. Both come from the design rather than from a deployment, so
  // the picker works before anything has been provisioned — which is the point,
  // since this form is what gets filled in first. usable mirrors
  // aioEngineForKind: only the three database families can be driven.
  const aioNodes = nodes.filter((x) => x.type === 'aio')
  const aioInstanceChoices = (() => {
    const node = aioNodes.find((x) => x.id === n.ssAIONode)
    return (node?.aioInstances || []).map((i) => ({
      name: i.name,
      kindLabel: aioKindOf(i.kind)?.label || i.kind,
      engine: SS_AIO_ENGINE[aioFamilyOf(i.kind)] || '',
      usable: !!SS_AIO_ENGINE[aioFamilyOf(i.kind)],
    }))
  })()

  // Whichever of the three modes decided it — the engine the sim will actually
  // run against, and so the one the size target has to make sense for. An
  // unlinked node falls back to the manual field so the form does not flicker
  // between states while a line is being drawn.
  const effectiveEngine =
    mode === 'manual' ? engine
      : mode === 'aio' ? (aioInstanceChoices.find((i) => i.name === n.ssAIOInstance)?.engine || engine)
        : (ssLinkEngine(linkedTarget) || engine)

  async function runTest() {
    setTesting(true)
    setTest(null)
    try {
      setTest(await stackApi.stocksimTest(stackId, n.id, {
        engine, host: n.ssHost || '', port: Number(n.ssPort) || 0,
        user: n.ssUser || '', password: n.ssPassword || '',
        database: n.ssDatabase || 'stocksim', tls: n.ssTLS || 'prefer',
        params: n.ssParams || '', dsn: n.ssDSN || '',
      }))
    } catch (err) {
      setTest({ ok: false, message: err.message || String(err) })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Stock Market Sim</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        A stock exchange application: background agents move prices, place orders and settle
        trades, while you create, edit and delete securities, portfolios and orders from its own
        web interface. It generates a printable report and CSV exports, and can drop everything
        it created when you're done. A live dashboard is served from this node, published to the
        host (like PMM) once deployed — no VNC desktop needed.
      </p>

      <Field label="Database connection" help={HELP.benchTarget} hint="Where this application keeps its data.">
        <div className="flex gap-1.5">
          {[['linked', 'Linked node'], ['aio', 'All in One'], ['manual', 'Manual']].map(([id, label]) => (
            <button key={id} type="button"
              onClick={() => patchNode(n.id, { ssMode: id })}
              className={`flex-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium ${
                mode === id ? 'border-primary bg-primary/10 text-primary' : 'border-border text-muted hover:border-primary/40'}`}>
              {label}
            </button>
          ))}
        </div>
      </Field>

      {mode === 'linked' ? (
        linkedTarget ? (
          linkedTarget.kind === 'k3d' && !SS_K3D_ENGINE[linkedTarget.operator] ? (
            <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
              Linked to Kubernetes frame <span className="font-mono font-medium">{linkedTarget.label}</span>, which
              runs no database operator. Choose one on the frame — PXC, Percona Server, PSMDB, Percona
              PostgreSQL, CloudNativePG or Crunchy PGO — or link this node to a database elsewhere in
              the stack.
            </div>
          ) : (
            <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
              Linked to {linkedTarget.kind === 'k3d'
                ? `${K3D_OPERATOR_LABEL[linkedTarget.operator]} on Kubernetes`
                : SS_LINK_TYPES[linkedTarget.kind]} <span className="font-mono font-medium">{linkedTarget.label}</span>
            </div>
          )
        ) : (
          <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
            Not linked. Draw an association line to this node from any database in the stack — a
            standalone Percona Server, MariaDB, MySQL, PostgreSQL, PS MongoDB or Valkey node, any
            MySQL, PostgreSQL, MongoDB or Valkey cluster, a Kubernetes frame running any of the six
            database operators, or a ProxySQL/HAProxy node fronting one — or switch to a manual
            connection to use a database outside this stack.
          </div>
        )
      ) : mode === 'aio' ? (
        <div className="space-y-2.5 rounded-lg border border-border bg-surface2 p-2.5">
          <p className="text-xs text-muted">
            An All in One node holds many database instances in one container and draws no
            association lines, so its instance is chosen here rather than with a line. The MySQL,
            PostgreSQL and MongoDB instances can be driven; the proxies, Orchestrator and Valkey
            cannot.
          </p>
          {aioNodes.length === 0 ? (
            <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
              There is no All in One node in this stack to point at. Add one, or choose another
              connection mode.
            </div>
          ) : (
            <>
              <Field label="All in One node" help={HELP.benchTarget}>
                <select className={inputCls} value={n.ssAIONode || ''}
                  onChange={(e) => patchNode(n.id, { ssAIONode: e.target.value, ssAIOInstance: '' })}>
                  <option value="">Choose a node…</option>
                  {aioNodes.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
                </select>
              </Field>
              <Field label="Instance" help={HELP.benchTarget}
                hint="Cluster instances resolve to their write endpoint — the primary, the bootstrap member or the mongos.">
                <select className={inputCls} value={n.ssAIOInstance || ''}
                  onChange={(e) => patchNode(n.id, { ssAIOInstance: e.target.value })}
                  disabled={!n.ssAIONode}>
                  <option value="">Choose an instance…</option>
                  {aioInstanceChoices.map((i) => (
                    <option key={i.name} value={i.name} disabled={!i.usable}>
                      {i.name} — {i.kindLabel}{i.usable ? '' : ' (not a database this app can drive)'}
                    </option>
                  ))}
                </select>
              </Field>
            </>
          )}
        </div>
      ) : (
        <div className="space-y-2.5 rounded-lg border border-border bg-surface2 p-2.5">
          <p className="text-xs text-muted">
            Connects to any database this stack can reach — elsewhere on this host, on your network,
            or a managed instance. Use <span className="font-mono">host.docker.internal</span> for a
            database running on the Docker host itself. dbcanvas can't verify it before you deploy,
            so test it here.
          </p>
          <Field label="Engine" help={HELP.benchEngine}>
            <select className={inputCls} value={engine}
              onChange={(e) => patchNode(n.id, { ssEngine: e.target.value })}>
              {SS_ENGINES.map((e) => (
                <option key={e.id} value={e.id} disabled={!e.ready}>
                  {e.label}{e.ready ? '' : ' — not in this build yet'}
                </option>
              ))}
            </select>
          </Field>
          <div className="grid grid-cols-3 gap-2">
            <div className="col-span-2">
              <Field label="Host" help={HELP.benchHost}>
                <input className={inputCls} value={n.ssHost || ''} placeholder="db.example.com"
                  onChange={(e) => patchNode(n.id, { ssHost: e.target.value })} />
              </Field>
            </div>
            <Field label="Port" help={HELP.benchPort}>
              <input className={inputCls} type="number" value={n.ssPort || ''}
                placeholder={String(engineDef.port)}
                onChange={(e) => patchNode(n.id, { ssPort: Number(e.target.value) || 0 })} />
            </Field>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Field label="User" help={HELP.benchUser}>
              <input className={inputCls} value={n.ssUser || ''}
                onChange={(e) => patchNode(n.id, { ssUser: e.target.value })} />
            </Field>
            <Field label="Password" help={HELP.benchPassword}>
              <input className={inputCls} type="password" value={n.ssPassword || ''}
                onChange={(e) => patchNode(n.id, { ssPassword: e.target.value })} />
            </Field>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Field label="Database" help={HELP.benchDatabase} hint="This app's own schema.">
              <input className={inputCls} value={n.ssDatabase || ''} placeholder="stocksim"
                onChange={(e) => patchNode(n.id, { ssDatabase: e.target.value })} />
            </Field>
            <Field label="TLS" help={HELP.benchTLS}>
              <select className={inputCls} value={n.ssTLS || 'prefer'}
                onChange={(e) => patchNode(n.id, { ssTLS: e.target.value })}>
                <option value="prefer">Prefer</option>
                <option value="require">Require</option>
                <option value="disable">Disable</option>
              </select>
            </Field>
          </div>
          <Field label="Display name" help={HELP.benchDisplayName} hint="Optional — shown on the dashboard and report.">
            <input className={inputCls} value={n.ssLabel || ''} placeholder="Production replica"
              onChange={(e) => patchNode(n.id, { ssLabel: e.target.value })} />
          </Field>
          <details className="text-xs">
            <summary className="cursor-pointer text-muted hover:text-fg">Advanced</summary>
            <div className="mt-2 space-y-2">
              <Field label="Extra driver parameters" help={HELP.benchDriverParams}>
                <input className={inputCls} value={n.ssParams || ''} placeholder="readTimeout=30s"
                  onChange={(e) => patchNode(n.id, { ssParams: e.target.value })} />
              </Field>
              <Field label="Full connection string" help={HELP.benchDSN}
                hint="Overrides every field above. For a connection dbcanvas doesn't model.">
                <input className={inputCls} type="password" value={n.ssDSN || ''}
                  onChange={(e) => patchNode(n.id, { ssDSN: e.target.value })} />
              </Field>
            </div>
          </details>

          <Button variant="secondary" size="sm" className="w-full" onClick={runTest} disabled={testing}>
            {testing ? 'Testing…' : 'Test connection'}
          </Button>
          {test && (
            <div className={`rounded-lg border px-2.5 py-1.5 text-xs ${
              test.ok ? 'border-primary/30 bg-primary/10 text-primary' : 'border-danger/30 bg-danger/15 text-danger'}`}>
              {test.message}
            </div>
          )}
        </div>
      )}

      {SS_CAN_GROW(effectiveEngine) ? (
        <>
          <Field label="Dataset size at High load" help={HELP.benchDataset}
            hint="At the High load level the app writes bulk price history until it owns this much, then stops. Blank uses 5Gi; “off” never grows it.">
            <input className={inputCls} value={n.ssTargetSize || ''} placeholder="5Gi"
              onChange={(e) => patchNode(n.id, { ssTargetSize: e.target.value })} />
          </Field>
          {/* A dataset that is only written to is never read back, so the
              database answers every query out of a few hundred kilobytes of hot
              rows and its cache size makes no measurable difference however
              small you set it. The working set is what makes it matter. */}
          <Field label="Working set" help={HELP.benchWorkingSet}
            hint="How much of that dataset is kept under continuous random read. Blank uses 50%; write it as “50%”, “2.5G” or “off”. Set it larger than the target's cache to see cache size in the numbers."
            >
            <input className={inputCls} value={n.ssWorkingSet || ''} placeholder="50%"
              onChange={(e) => patchNode(n.id, { ssWorkingSet: e.target.value })} />
          </Field>
        </>
      ) : (
        <p className="text-xs text-muted">
          No dataset size target or working set: Valkey keeps its tick history in a
          length-capped stream, so writing harder rolls old entries off rather than growing it,
          and there is no cold data to read back. Link this node to MySQL, PostgreSQL or
          MongoDB to drive storage under load.
        </p>
      )}

      {/* The lab knobs. Each is shown only on an engine that can actually do it
          — SS_LAB mirrors each store's Capabilities() — because a control that
          silently does nothing is worse than one that is absent. */}
      {SS_LAB_ANY(effectiveEngine) && (
        <details className="rounded-lg border border-border/60 p-2 text-xs">
          <summary className="cursor-pointer text-muted hover:text-fg">Deliberate problems (lab)</summary>
          <div className="mt-2 space-y-2">
            <p className="text-[11px] leading-relaxed text-muted">
              Each of these makes the target exhibit one condition that is hard to reproduce on
              purpose and easy to hit by accident. They degrade the database they point at —
              which is the point. Leave them off for anything you care about.
            </p>
            {SS_LAB(effectiveEngine).idleTxn && (
              <Field label="Hold an idle transaction" help={HELP.benchIdleTxn}
                hint="Keeps a transaction open with a read snapshot, so purge can't advance and the history list grows. Write it like 30m or 2h; max 24h. Blank is off.">
                <input className={inputCls} value={n.ssIdleTxn || ''} placeholder="off"
                  onChange={(e) => patchNode(n.id, { ssIdleTxn: e.target.value })} />
              </Field>
            )}
            {SS_LAB(effectiveEngine).extraTables && (
              <Field label="Extra tables" help={HELP.benchExtraTables}
                hint="Creates this many small tables and reads them in rotation, so table_open_cache stops holding the working set. 0 is off; max 5000.">
                <input className={inputCls} type="number" min="0" max="5000"
                  value={n.ssExtraTables || ''} placeholder="0"
                  onChange={(e) => patchNode(n.id, { ssExtraTables: Number(e.target.value) || 0 })} />
              </Field>
            )}
            {SS_LAB(effectiveEngine).tempTables && (
              <Field label="Temporary-table queries" help={HELP.benchTempTables}
                hint="Runs an intraday rollup shaped to build a large intermediate result — in memory, or forced to spill to disk.">
                <select className={inputCls} value={n.ssTempTables || 'off'}
                  onChange={(e) => patchNode(n.id, { ssTempTables: e.target.value })}>
                  <option value="off">Off</option>
                  <option value="memory">In memory</option>
                  <option value="disk">Spilled to disk</option>
                </select>
              </Field>
            )}
            {SS_LAB(effectiveEngine).lockContention && (
              <Field label="Lock contention" help={HELP.benchLockContention}
                hint="Concurrent writers competing for a handful of rows this app owns. Light makes them queue, so row lock waits appear. Heavy has them take the same rows in opposite orders, so the server detects and breaks real deadlocks.">
                <select className={inputCls} value={n.ssLockContention || 'off'}
                  onChange={(e) => patchNode(n.id, { ssLockContention: e.target.value })}>
                  <option value="off">Off</option>
                  <option value="light">Light — writers queue</option>
                  <option value="heavy">Heavy — real deadlocks</option>
                </select>
              </Field>
            )}
            {SS_LAB(effectiveEngine).scanQueries && (
              <Field label="Scan queries per minute" help={HELP.benchScanQueries}
                hint="Reads the tick history with a predicate no index can serve, so the server reads every row to return a handful. Cost grows with the size target. 0 is off; max 120.">
                <input className={inputCls} type="number" min="0" max="120"
                  value={n.ssScanQueries || ''} placeholder="0"
                  onChange={(e) => patchNode(n.id, { ssScanQueries: Number(e.target.value) || 0 })} />
              </Field>
            )}
            {SS_LAB(effectiveEngine).writePressure && (
              <Field label="Write pressure" help={HELP.benchWritePressure}
                hint="Two different write costs. Commits runs many tiny transactions, so every one pays for its own log flush — the cost is fsyncs. Redo rewrites wide rows in bulk, filling the write-ahead log — the cost is checkpoint headroom. Neither grows the dataset.">
                <select className={inputCls} value={n.ssWritePressure || 'off'}
                  onChange={(e) => patchNode(n.id, { ssWritePressure: e.target.value })}>
                  <option value="off">Off</option>
                  <option value="commits">Commits — many tiny transactions</option>
                  <option value="redo">Redo — bulk rewrites</option>
                </select>
              </Field>
            )}
          </div>
        </details>
      )}

      {/* Only an HAProxy target has a second port that means "a replica": every
          other shape here is one endpoint, and ProxySQL splits reads inside itself.
          Mirrors the haproxy branches of simMySQLTarget/simPostgresTarget. */}
      {mode === 'linked' && linkedTarget?.kind === 'haproxy' && (
        <label className={`flex items-start gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
          <input type="checkbox" className="mt-0.5" checked={!!n.ssSplitReads} disabled={deployed}
            onChange={(e) => patchNode(n.id, { ssSplitReads: e.target.checked })} />
          <span>
            Send reads to HAProxy's read port
            <span className="block text-[11px] leading-snug text-muted">
              Queries that only display — the dashboard, the lists, the report — go to
              <span className="font-mono"> :5001</span>, which round-robins the replicas; everything else stays on
              <span className="font-mono"> :5000</span>. A read whose answer decides a write (editing a row, placing an
              order) stays on the primary too, so replication lag cannot turn into a failed write. Off by default:
              with it on, a list can briefly lag a row you just created, which is read-splitting working, not a fault.
            </span>
          </span>
        </label>
      )}

      {/* Applies on every engine — even Valkey, where it is still what decides
          how many connections the app opens. */}
      <Field label="Database threads" help={HELP.benchThreads}
        hint="Concurrent workers writing history and reading the working set back, and the size of the connection pool. Blank uses 4; raise it to put more concurrency on the target.">
        <input className={inputCls} type="number" min="1" max="64"
          value={n.ssThreads || ''} placeholder="4"
          onChange={(e) => patchNode(n.id, { ssThreads: Number(e.target.value) || 0 })} />
      </Field>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// StockSimManager shows a deployed Stock Market Sim node's dashboard URL and
// what it is connected to — and is the one node manager that can delete the
// node's *data* as well as the node. Dropping has to happen first: once the
// container is gone its API is unreachable, and the data lives in a database
// dbcanvas may not otherwise have credentials for.
// ---------------------------------------------------------------- Ledger Sim

// LS_ENGINES / LS_DRIVERS mirror ledgerSimEngines and ledgerSimDrivers in
// app/ledgersim.go, which in turn mirror Engine and DriverKind in the image.
// The list is shorter than the Stock Market Sim's because JDBC is: there is no
// driver worth shipping for MongoDB or Valkey, and offering them here would
// promise something the JVM cannot load.
const LS_ENGINES = [
  { id: 'mysql', label: 'MySQL / Percona Server / PXC', port: 3306 },
  { id: 'postgres', label: 'PostgreSQL', port: 5432 },
]

// Two drivers for the MySQL family is the point of this node, not a redundancy:
// pointing each at one server in turn is the only honest way to tell a driver
// problem from a server problem. The licence is shown because dbcanvas is
// GPL-3.0 and which driver ships is a licensing question first — Connector/J is
// GPLv2-only and combinable here only through Oracle's Universal FOSS Exception,
// while MariaDB Connector/J reaches the same servers under plain LGPL.
const LS_DRIVERS = {
  mysql: [
    { id: 'mysql-connector-j', label: 'MySQL Connector/J', scheme: 'jdbc:mysql', license: 'GPL-2.0 WITH Universal-FOSS-Exception-1.0' },
    { id: 'mariadb-connector-j', label: 'MariaDB Connector/J', scheme: 'jdbc:mariadb', license: 'LGPL-2.1-or-later' },
  ],
  postgres: [
    { id: 'pgjdbc', label: 'pgJDBC', scheme: 'jdbc:postgresql', license: 'BSD-2-Clause' },
  ],
}

const LS_ISOLATIONS = [
  { id: '', label: 'Driver default (MySQL: REPEATABLE READ, PostgreSQL: READ COMMITTED)' },
  { id: 'TRANSACTION_READ_UNCOMMITTED', label: 'READ UNCOMMITTED' },
  { id: 'TRANSACTION_READ_COMMITTED', label: 'READ COMMITTED' },
  { id: 'TRANSACTION_REPEATABLE_READ', label: 'REPEATABLE READ' },
  { id: 'TRANSACTION_SERIALIZABLE', label: 'SERIALIZABLE' },
]

// LS_LINK_TYPES is SS_LINK_TYPES minus the targets JDBC cannot speak to. The
// Kubernetes frame stays: which of the six operators it runs is not known until
// deploy, so a MongoDB operator behind a k3d link is refused there, in a
// sentence, rather than being un-drawable here for a reason nobody can see.
export const LS_LINK_TYPES = Object.fromEntries(
  Object.entries(SS_LINK_TYPES).filter(([k]) => !['psm', 'valkey', 'psmrs', 'psmdb', 'valkeycluster'].includes(k)),
)
const LS_LINKABLE_KINDS = new Set(Object.keys(LS_LINK_TYPES))

// lsDriverFor mirrors ledgerSimDriverFor: a driver that cannot speak the engine
// is a stale form value, so agree with what the backend will actually use.
// Mirrors ledgerSimThreads: the default has to be the same number the warning
// above quotes, or the sentence is wrong for anyone who left the field blank.
function ledgerSimThreadsOf (n) {
  return n.lsThreads > 0 ? n.lsThreads : 8
}

function lsDriverFor (engine, driver) {
  const list = LS_DRIVERS[engine] || []
  if (!list.length) return ''
  return list.some((d) => d.id === driver) ? driver : list[0].id
}

// lsPreviewUrl is the URL shape only — the driver's auto-derived properties are
// deliberately not reproduced here. They differ per driver and per TLS mode, and
// a second implementation on the canvas is one that drifts from the image; the
// dashboard shows the real URL, with every property and why it is there.
function lsPreviewUrl (engine, driver, host, port, database) {
  const d = (LS_DRIVERS[engine] || []).find((x) => x.id === driver)
  const scheme = d ? d.scheme : 'jdbc:mysql'
  const p = Number(port) || (LS_ENGINES.find((e) => e.id === engine)?.port ?? 3306)
  return `${scheme}://${host || '<host>'}:${p}/${database || 'ledgersim'}`
}

function LedgerSimForm ({ node: n, nodes, frames, edges, stackId, patchNode, deleteNode, dep, deployed }) {
  const mode = n.lsMode === 'manual' ? 'manual' : 'linked'
  const engine = LS_ENGINES.some((e) => e.id === n.lsEngine) ? n.lsEngine : 'mysql'
  const driver = lsDriverFor(engine, n.lsDriver)
  const [test, setTest] = useState(null)
  const [testing, setTesting] = useState(false)

  // The same undirected edge walk simLinkedTarget does, over the JDBC subset.
  const linkedTarget = (() => {
    for (const e of edges) {
      const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
      if (!other) continue
      const db = nodes.find((x) => x.id === other && LS_LINK_TYPES[x.type] && !x.frameId)
      if (db) return { kind: db.type, label: db.label }
      const fr = frames.find((x) => x.id === other && LS_LINK_TYPES[x.type])
      if (fr) return { kind: fr.type, label: fr.label, operator: fr.k3dOperator || '' }
    }
    return null
  })()

  const linkedEngine = ssLinkEngine(linkedTarget)
  const effectiveEngine = mode === 'manual' ? engine : (linkedEngine || engine)
  const effectiveDriver = lsDriverFor(effectiveEngine, n.lsDriver)
  const driverDef = (LS_DRIVERS[effectiveEngine] || []).find((d) => d.id === effectiveDriver)
  // A linked target JDBC has no driver for. Said here as well as at deploy so it
  // is visible while the line is being drawn, not only after Deploy fails.
  const linkUnsupported = mode === 'linked' && linkedTarget && linkedEngine &&
    !LS_ENGINES.some((e) => e.id === linkedEngine)

  async function runTest () {
    setTesting(true)
    setTest(null)
    try {
      setTest(await stackApi.ledgersimTest(stackId, n.id, {
        engine, driver, host: n.lsHost || '', port: Number(n.lsPort) || 0,
        user: n.lsUser || '', password: n.lsPassword || '',
        database: n.lsDatabase || 'ledgersim', tls: n.lsTLS || 'prefer',
        params: n.lsParams || '', jdbcUrl: n.lsJdbcUrl || '',
      }))
    } catch (err) {
      setTest({ ok: false, message: err.message || String(err) })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Ledger Sim</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        An order-and-payment ledger driven over JDBC with a HikariCP pool. The driver, the URL
        properties and the pool are all editable on its dashboard while it runs — this form only
        sets where it starts.
      </p>

      <Field label="Label" help={HELP.label}>
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <Field label="Connection" help={HELP.lsMode}>
        <select className={inputCls} value={mode} onChange={(e) => patchNode(n.id, { lsMode: e.target.value })}>
          <option value="linked">Linked to a database on the canvas</option>
          <option value="manual">Manual — a database anywhere</option>
        </select>
      </Field>

      {mode === 'linked' && (
        <div className="rounded-lg bg-surface2 px-3 py-2 text-xs">
          {linkedTarget
            ? <>Linked to <span className="font-mono">{linkedTarget.label}</span> ({LS_LINK_TYPES[linkedTarget.kind]})</>
            : <span className="text-muted">Draw a line from this node to a MySQL-family or PostgreSQL database, cluster or router.</span>}
          {linkUnsupported && (
            <p className="mt-1 text-warn">
              That target is {linkedEngine}, which has no JDBC driver here. Use a Stock Market Sim node for it.
            </p>
          )}
        </div>
      )}

      {mode === 'manual' && (
        <>
          <Field label="Engine" help={HELP.lsEngine}>
            <select className={inputCls} value={engine}
              onChange={(e) => patchNode(n.id, { lsEngine: e.target.value, lsDriver: lsDriverFor(e.target.value, n.lsDriver) })}>
              {LS_ENGINES.map((e) => <option key={e.id} value={e.id}>{e.label}</option>)}
            </select>
          </Field>
          <div className="grid grid-cols-2 gap-2">
            <Field label="Host" help={HELP.lsHost}>
              <input className={inputCls} value={n.lsHost || ''} placeholder="db.example.net"
                onChange={(e) => patchNode(n.id, { lsHost: e.target.value })} />
            </Field>
            <Field label="Port" help={HELP.lsPort}>
              <input className={inputCls} type="number" value={n.lsPort || ''}
                placeholder={String(LS_ENGINES.find((e) => e.id === engine)?.port ?? 3306)}
                onChange={(e) => patchNode(n.id, { lsPort: Number(e.target.value) || 0 })} />
            </Field>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Field label="User" help={HELP.lsUser}>
              <input className={inputCls} value={n.lsUser || ''} onChange={(e) => patchNode(n.id, { lsUser: e.target.value })} />
            </Field>
            <Field label="Password" help={HELP.lsPassword}>
              <input className={inputCls} type="password" value={n.lsPassword || ''}
                onChange={(e) => patchNode(n.id, { lsPassword: e.target.value })} />
            </Field>
          </div>
        </>
      )}

      <Field label="JDBC driver" help={HELP.lsDriver}>
        <select className={inputCls} value={effectiveDriver}
          onChange={(e) => patchNode(n.id, { lsDriver: e.target.value })}>
          {(LS_DRIVERS[effectiveEngine] || []).map((d) => (
            <option key={d.id} value={d.id}>{d.label}</option>
          ))}
        </select>
      </Field>
      {driverDef && <p className="-mt-1 text-xs text-muted">Licence: {driverDef.license}</p>}

      <div className="grid grid-cols-2 gap-2">
        <Field label="Database" help={HELP.lsDatabase}>
          <input className={inputCls} value={n.lsDatabase || ''} placeholder="ledgersim"
            onChange={(e) => patchNode(n.id, { lsDatabase: e.target.value })} />
        </Field>
        <Field label="TLS" help={HELP.lsTLS}>
          <select className={inputCls} value={n.lsTLS || 'prefer'} onChange={(e) => patchNode(n.id, { lsTLS: e.target.value })}>
            <option value="disable">disable</option>
            <option value="prefer">prefer</option>
            <option value="require">require</option>
          </select>
        </Field>
      </div>

      <div className="rounded-lg bg-surface2 px-3 py-2">
        <div className="text-xs text-muted">URL shape</div>
        <code className="block break-all font-mono text-xs">
          {(n.lsJdbcUrl || '').trim() ||
            lsPreviewUrl(effectiveEngine, effectiveDriver,
              mode === 'manual' ? n.lsHost : (linkedTarget?.label || ''),
              n.lsPort, n.lsDatabase)}
        </code>
        <p className="mt-1 text-xs text-muted">
          The driver's own properties (TLS mode, timezone, key retrieval) are added by the image and
          shown, with the reason for each, on the dashboard.
        </p>
      </div>

      <details className="rounded-lg bg-surface2 px-3 py-2">
        <summary className="cursor-pointer text-xs font-semibold">Advanced</summary>
        <div className="mt-2 space-y-2">
          <Field label="Extra driver properties" help={HELP.lsParams}>
            <input className={inputCls} value={n.lsParams || ''} placeholder="socketTimeout=30000&amp;tcpKeepAlive=true"
              onChange={(e) => patchNode(n.id, { lsParams: e.target.value })} />
          </Field>
          <Field label="JDBC URL override" help={HELP.lsJdbcUrl}>
            <input className={inputCls} value={n.lsJdbcUrl || ''} placeholder="jdbc:mysql://host:3306/ledgersim?…"
              onChange={(e) => patchNode(n.id, { lsJdbcUrl: e.target.value })} />
          </Field>
          <Field label="Connections" help={HELP.lsPoolMode}>
            <select className={inputCls} value={n.lsPoolMode || 'pooled'}
              onChange={(e) => patchNode(n.id, { lsPoolMode: e.target.value })}>
              <option value="pooled">Pooled — HikariCP</option>
              <option value="direct">Direct — a new connection per transaction</option>
            </select>
          </Field>
          {n.lsPoolMode === 'direct' && (
            <p className="-mt-1 text-xs text-muted">
              No pool: every transaction opens a connection and closes it. {ledgerSimThreadsOf(n)} workers
              means up to {ledgerSimThreadsOf(n)} open at once — check the server's max_connections.
              Switchable on the dashboard too, so one node can measure both.
            </p>
          )}
          <div className="grid grid-cols-2 gap-2">
            <Field label="Pool max" help={HELP.lsPoolMax}>
              <input className={`${inputCls} ${n.lsPoolMode === 'direct' ? 'opacity-50' : ''}`} type="number"
                value={n.lsPoolMax || ''} placeholder="10" disabled={n.lsPoolMode === 'direct'}
                onChange={(e) => patchNode(n.id, { lsPoolMax: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="Worker threads" help={HELP.lsThreads}>
              <input className={inputCls} type="number" value={n.lsThreads || ''} placeholder="8"
                onChange={(e) => patchNode(n.id, { lsThreads: Number(e.target.value) || 0 })} />
            </Field>
          </div>
          <Field label="Isolation level" help={HELP.lsIsolation}>
            <select className={inputCls} value={n.lsIsolation || ''} onChange={(e) => patchNode(n.id, { lsIsolation: e.target.value })}>
              {LS_ISOLATIONS.map((i) => <option key={i.id} value={i.id}>{i.label}</option>)}
            </select>
          </Field>
          <div className="grid grid-cols-2 gap-2">
            <Field label="Revenue shards" help={HELP.lsRevenueShards}>
              <input className={inputCls} type="number" min="1" max="8" value={n.lsRevenueShards || ''} placeholder="8"
                onChange={(e) => patchNode(n.id, { lsRevenueShards: Number(e.target.value) || 0 })} />
            </Field>
            <Field label="Deadlock share" help={HELP.lsDeadlockShare}>
              <input className={inputCls} type="number" min="0" max="1" step="0.05" value={n.lsDeadlockShare || ''} placeholder="0"
                onChange={(e) => patchNode(n.id, { lsDeadlockShare: Number(e.target.value) || 0 })} />
            </Field>
          </div>
          <label className="flex items-center gap-2 text-xs">
            <input type="checkbox" checked={!!n.lsStartPaused}
              onChange={(e) => patchNode(n.id, { lsStartPaused: e.target.checked })} />
            Deploy without starting the workload
          </label>
        </div>
      </details>

      {mode === 'manual' && (
        <>
          <Button variant="secondary" size="sm" className="w-full" disabled={testing} onClick={runTest}>
            {testing ? 'Testing…' : 'Test connection'}
          </Button>
          {test && (
            <div className={`rounded-lg px-3 py-2 text-xs ${test.ok ? 'bg-ok/10 text-ok' : 'bg-danger/10 text-danger'}`}>
              <span className="font-mono">{test.ok ? '✓ ' : '✗ '}{test.message}</span>
            </div>
          )}
        </>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PS_LINKABLE_KINDS are the endpoint kinds a Performance Sim links to, as
// endpointKind reports them ('backend' is a PXC or MySQL replication frame);
// mirrors perfSimTargets in app/perfsim.go.
const PS_LINKABLE_KINDS = new Set([
  'ps', 'mariadb', 'mysqlce',
  'backend', 'innodb', 'mariadbrepl', 'mariadbgalera', 'mysqlcerepl', 'mysqlceinnodb',
  'pg', 'patroni', 'repmgr', 'pgstream', 'spock',
  'psm', 'psmrs', 'psmdb',
  'valkey', 'valkeycluster',
  'haproxy', 'proxysql', 'pgbouncer',
  'k3d',
])
const PS_TARGET_LABEL = {
  ps: 'Percona Server', mariadb: 'MariaDB', mysqlce: 'MySQL',
  pxc: 'PXC cluster', mysql: 'MySQL replication', innodb: 'InnoDB Cluster', mariadbrepl: 'MariaDB replication',
  mariadbgalera: 'MariaDB Galera', mysqlcerepl: 'MySQL replication (CE)', mysqlceinnodb: 'MySQL InnoDB Cluster (CE)',
  pg: 'PostgreSQL', patroni: 'Patroni cluster', repmgr: 'repmgr cluster', pgstream: 'streaming replication cluster', spock: 'Spock cluster',
  psm: 'PS MongoDB', psmrs: 'PSMDB replica set', psmdb: 'sharded PSMDB cluster', valkey: 'Valkey', valkeycluster: 'Valkey Cluster',
  k3d: 'Kubernetes cluster',
  haproxy: 'HAProxy', proxysql: 'ProxySQL', pgbouncer: 'PgBouncer',
}

// perfSimLinked is the node's target as perfSimLink resolves it, or null.
function perfSimLinked (n, nodes, frames, edges) {
  for (const e of edges) {
    const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
    if (!other) continue
    const node = nodes.find((x) => x.id === other && !x.frameId)
    if (node && PS_TARGET_LABEL[node.type]) return { type: node.type, label: node.label }
    const f = frames.find((x) => x.id === other)
    if (f && PS_TARGET_LABEL[f.type]) return { type: f.type, label: f.label }
  }
  return null
}

// PerfSimForm is a Performance Sim node before it runs: nothing to set but the
// line, because every stressor is chosen on the dashboard.
// PS_AIO_ENGINE is the engine an All in One instance family speaks, for the
// families Performance Sim can drive (mirrors aioEngineForKind).
const PS_AIO_ENGINE = { mysql: 'mysql', postgres: 'postgres', mongodb: 'mongodb' }
const PS_ENGINES = [
  { id: 'mysql', label: 'MySQL family', port: 3306 },
  { id: 'postgres', label: 'PostgreSQL', port: 5432 },
  { id: 'mongodb', label: 'MongoDB', port: 27017 },
  { id: 'valkey', label: 'Valkey', port: 6379 },
]

function PerfSimForm ({ node: n, nodes, frames, edges, stackId, patchNode, deleteNode, dep, deployed }) {
  const mode = n.psMode === 'manual' || n.psMode === 'aio' ? n.psMode : 'linked'
  const linked = perfSimLinked(n, nodes, frames, edges)
  const engine = PS_ENGINES.find((e) => e.id === n.psEngine) || PS_ENGINES[0]
  const aioNodes = nodes.filter((x) => x.type === 'aio')
  const aioInstances = (aioNodes.find((x) => x.id === n.psAIONode)?.aioInstances || []).map((i) => ({
    name: i.name,
    kindLabel: aioKindOf(i.kind)?.label || i.kind,
    usable: !!PS_AIO_ENGINE[aioFamilyOf(i.kind)],
  }))
  const [testing, setTesting] = useState(false)
  const [test, setTest] = useState(null)
  async function runTest () {
    setTesting(true)
    setTest(null)
    try {
      setTest(await stackApi.perfsimTest(stackId, n.id, {
        engine: engine.id, host: n.psHost || '', port: Number(n.psPort) || 0,
        user: n.psUser || '', password: n.psPassword || '', database: n.psDatabase || '', tls: n.psTLS || 'prefer',
      }))
    } catch (err) {
      setTest({ ok: false, message: err.message || String(err) })
    } finally {
      setTesting(false)
    }
  }
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Performance Sim</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        Stressors that make the server or cluster misbehave on purpose: replication lag (large transactions,
        a no-op ALTER TABLE, FLUSH TABLES WITH READ LOCK, a stopped or delayed applier, a failover), connections,
        locks, commit, redo and CPU load, many tables, temporary tables, full scans, a working set larger than
        memory, and network latency, packet loss and disk caps on chosen members. Its dashboard shows each one's
        effect on the cluster and on a steady application workload, as it happens.
      </p>
      <Field label="Database" help={HELP.benchTarget}>
        <div className="flex gap-1">
          {[['linked', 'Linked node'], ['aio', 'All in One'], ['manual', 'Manual']].map(([id, label]) => (
            <button key={id} type="button" disabled={deployed}
              className={`flex-1 rounded-md border px-2 py-1 text-xs ${mode === id ? 'border-primary bg-primary/10 text-primary' : 'border-border text-muted hover:text-fg'}`}
              onClick={() => patchNode(n.id, { psMode: id })}>{label}</button>
          ))}
        </div>
      </Field>
      {mode === 'linked' ? (
        linked ? (
          <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
            Linked to {PS_TARGET_LABEL[linked.type]} <span className="font-mono font-medium">{linked.label}</span>
          </div>
        ) : (
          <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
            Not linked. Draw an association line from a Percona Server, MySQL, MariaDB, PostgreSQL, MongoDB or Valkey server or cluster (Spock and sharded MongoDB included), from an HAProxy, ProxySQL or PgBouncer in front of one, or from a Kubernetes frame running a database operator, to this node.
          </div>
        )
      ) : mode === 'aio' ? (
        <div className="space-y-2.5 rounded-lg border border-border bg-surface2 p-2.5">
          <p className="text-xs text-muted">
            An instance on an All in One node; every member of a cluster instance is one of the sim's members.
            Network and disk conditions are unavailable here: the instances share one container.
          </p>
          {aioNodes.length === 0 ? (
            <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
              There is no All in One node in this stack. Add one, or choose another connection.
            </div>
          ) : (
            <>
              <Field label="All in One node" help={HELP.benchTarget}>
                <select className={inputCls} value={n.psAIONode || ''} disabled={deployed}
                  onChange={(e) => patchNode(n.id, { psAIONode: e.target.value, psAIOInstance: '' })}>
                  <option value="">Choose a node…</option>
                  {aioNodes.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
                </select>
              </Field>
              <Field label="Instance" help={HELP.benchTarget}>
                <select className={inputCls} value={n.psAIOInstance || ''} disabled={deployed || !n.psAIONode}
                  onChange={(e) => patchNode(n.id, { psAIOInstance: e.target.value })}>
                  <option value="">Choose an instance…</option>
                  {aioInstances.map((i) => (
                    <option key={i.name} value={i.name} disabled={!i.usable}>
                      {i.name} — {i.kindLabel}{i.usable ? '' : ' (not a database the sim can drive)'}
                    </option>
                  ))}
                </select>
              </Field>
            </>
          )}
        </div>
      ) : (
        <div className="space-y-2.5 rounded-lg border border-border bg-surface2 p-2.5">
          <p className="text-xs text-muted">
            One server by address, in this stack or outside it; <span className="font-mono">host.docker.internal</span> is
            the Docker host. The stressors lock, reconfigure and create tables, so an administrative account lets the most of
            them run. Network and disk conditions are unavailable for a server DBCanvas does not run.
          </p>
          <Field label="Engine" help={HELP.benchEngine}>
            <select className={inputCls} value={engine.id} disabled={deployed}
              onChange={(e) => patchNode(n.id, { psEngine: e.target.value })}>
              {PS_ENGINES.map((e) => <option key={e.id} value={e.id}>{e.label}</option>)}
            </select>
          </Field>
          <div className="grid grid-cols-3 gap-2">
            <div className="col-span-2">
              <Field label="Host" help={HELP.benchHost}>
                <input className={inputCls} value={n.psHost || ''} placeholder="db.example.net"
                  onChange={(e) => patchNode(n.id, { psHost: e.target.value })} />
              </Field>
            </div>
            <Field label="Port" help={HELP.benchPort}>
              <input className={inputCls} type="number" value={n.psPort || ''} placeholder={String(engine.port)}
                onChange={(e) => patchNode(n.id, { psPort: Number(e.target.value) || 0 })} />
            </Field>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Field label="User" help={HELP.benchUser}>
              <input className={inputCls} value={n.psUser || ''}
                onChange={(e) => patchNode(n.id, { psUser: e.target.value })} />
            </Field>
            <Field label="Password" help={HELP.benchPassword}>
              <input className={inputCls} type="password" value={n.psPassword || ''}
                onChange={(e) => patchNode(n.id, { psPassword: e.target.value })} />
            </Field>
          </div>
          <div className="grid grid-cols-2 gap-2">
            {engine.id === 'postgres' && (
              <Field label="Database" help={HELP.benchDatabase} hint="Blank lets the sim create its own perfsim database; name one for an account that cannot.">
                <input className={inputCls} value={n.psDatabase || ''} placeholder="perfsim"
                  onChange={(e) => patchNode(n.id, { psDatabase: e.target.value })} />
              </Field>
            )}
            {engine.id !== 'valkey' && (
              <Field label="TLS" help={HELP.benchTLS}>
                <select className={inputCls} value={n.psTLS || 'prefer'}
                  onChange={(e) => patchNode(n.id, { psTLS: e.target.value })}>
                  <option value="prefer">Prefer</option>
                  <option value="require">Require</option>
                  <option value="disable">Disable</option>
                </select>
              </Field>
            )}
          </div>
          <Button variant="secondary" size="sm" className="w-full" onClick={runTest} disabled={testing}>
            {testing ? 'Testing…' : 'Test connection'}
          </Button>
          {test && (
            <div className={`rounded-lg border px-2.5 py-1.5 text-xs ${
              test.ok ? 'border-primary/30 bg-primary/10 text-primary' : 'border-danger/30 bg-danger/15 text-danger'}`}>
              {test.message}
            </div>
          )}
        </div>
      )}
      {mode === 'linked' && linked?.type === 'haproxy' && (
        <label className="flex items-start gap-2 text-xs">
          <input type="checkbox" className="mt-0.5" checked={!!n.psSplitReads} disabled={deployed}
            onChange={(e) => patchNode(n.id, { psSplitReads: e.target.checked })} />
          <span>Send the workload's reads to HAProxy's read port, balanced across the replicas; writes stay on the write port.</span>
        </label>
      )}
      <p className="text-xs text-muted">
        Every stressor, its settings and the members it acts on are chosen on the dashboard once the node is running.
        Each lock, pause and setting releases itself after a maximum hold, and all of them are released when the sim stops.
      </p>
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PerfSimManager is a running Performance Sim: its dashboard and what it found.
function PerfSimManager ({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Performance Sim</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8096</span></InfoRow>
        <InfoRow label="Linked to" help={HELP.depLinkedTo}><span className="font-mono text-xs">{cfg.targetName} ({SS_TARGET_KIND_LABEL[cfg.targetKind] || cfg.targetKind})</span></InfoRow>
        <InfoRow label="Writes through" help={HELP.perfSimWriter}><span className="font-mono text-xs">{cfg.writer}</span></InfoRow>
        <InfoRow label="Members" help={HELP.perfSimMembers}><span className="font-mono text-xs">{(cfg.members || []).join(', ')}</span></InfoRow>
      </div>
      <p className="text-xs text-muted">Choose stressors on the dashboard. Stopping or deleting the node releases every lock, pause and setting it holds.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// pagerPanicFrame is the Kubeadm Cluster a Pager Panic node is linked to (app/pagerpanic.go).
function pagerPanicFrame (n, frames, edges) {
  for (const e of edges) {
    const other = e.from.node === n.id ? e.to.node : e.to.node === n.id ? e.from.node : null
    const f = other && frames.find((x) => x.id === other && x.type === 'kubeadm')
    if (f) return f
  }
  return null
}

function PagerPanicForm ({ node: n, nodes, frames, edges, deleteNode, dep }) {
  const f = pagerPanicFrame(n, frames, edges)
  const members = f ? nodes.filter((x) => x.frameId === f.id && x.type === 'kubeadm').length : 0
  const problems = []
  if (!f) problems.push('Draw a line from a Kubeadm Cluster to this node: that cluster is what the game plays against.')
  else {
    if (members < 3) problems.push(`${f.label} has ${members} node(s); Pager Panic needs 3 or more (a control plane and 2 workers).`)
    if (f.kubeadmStage) problems.push(`${f.label} is set to stop at the ${f.kubeadmStage} stage; Pager Panic needs it Ready.`)
  }
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <div className="rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Plays against" help={HELP.depLinkedTo}><span className="font-mono text-xs">{f ? `${f.label} (${members} nodes)` : 'nothing yet'}</span></InfoRow>
      </div>
      {problems.map((p) => <p key={p} className="rounded-md border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-warning">{p}</p>)}
      <p className="text-xs text-muted">Tickets are real faults: they stop kubelet, edit static pod manifests and scale system Deployments on that cluster, and every one is put back when it closes. Give the game a Kubeadm Cluster of its own. Tasks come from the YAML bank in <span className="font-mono">pagerpanic/banks</span>.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

function PagerPanicManager ({ dep, stackId, nodeId, onDeleteNode }) {
  const cfg = dep?.config || {}
  const [test, setTest] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [dialog, ask] = useDialog()
  useEffect(() => {
    let stop = false
    let t = null
    const load = async () => {
      try {
        const r = await stackApi.pagerpanicSelfTest(stackId, nodeId)
        if (!stop) setTest(r)
        if (!stop && r.running) t = setTimeout(load, 3000)
      } catch { /* none yet */ }
    }
    load()
    return () => { stop = true; clearTimeout(t) }
  }, [stackId, nodeId, busy])
  async function start () {
    const go = await ask.confirm({
      title: 'Run the self-test?',
      body: 'Every task of the bank runs on the cluster now. This takes a while, and the game must have no tickets out.',
      confirmLabel: 'Run self-test',
    })
    if (!go) return
    setErr('')
    setBusy(true)
    try { setTest(await stackApi.pagerpanicSelfTestStart(stackId, nodeId, {})) } catch (e) { setErr(e.message) }
    setBusy(false)
  }
  const tone = { passed: 'text-success', failed: 'text-danger', running: 'text-primary', skipped: 'text-muted', pending: 'text-muted' }
  const tally = (test?.tasks || []).reduce((m, t) => ({ ...m, [t.state]: (m[t.state] || 0) + 1 }), {})
  return (
    <div className="space-y-3">
      {dialog}
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Pager Panic</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} inWindow label="Play" />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8097</span></InfoRow>
        <InfoRow label="Plays against" help={HELP.depLinkedTo}><span className="font-mono text-xs">{cfg.frameLabel}</span></InfoRow>
        <InfoRow label="Task bank" help={HELP.pagerPanicBank}><span className="font-mono text-xs">{cfg.bank}</span></InfoRow>
        <InfoRow label="Tickets on the cluster" help={HELP.pagerPanicActive}><span className="font-mono text-xs">{(cfg.active || []).length}</span></InfoRow>
      </div>
      <div className="space-y-2 rounded-lg border border-border px-3 py-2 text-sm">
        <div className="flex items-center justify-between">
          <span className="font-medium">Self-test</span>
          <Button size="sm" variant="secondary" disabled={busy || test?.running} onClick={start}>{test?.running ? 'Running…' : 'Test every task'}</Button>
        </div>
        <p className="text-xs text-muted">Plays each task for real: setup, the checks must fail, the task's solve script, the checks must pass, cleanup, and the cluster must be healthy again.</p>
        {err && <p className="text-xs text-danger">{err}</p>}
        {test && (
          <>
            <p className="text-xs">{['passed', 'failed', 'skipped', 'running', 'pending'].filter((k) => tally[k]).map((k) => `${tally[k]} ${k}`).join(' · ')}</p>
            <ul className="max-h-64 space-y-1 overflow-auto text-xs">
              {test.tasks.map((t) => (
                <li key={t.task} className="flex flex-col">
                  <span><span className={`font-mono ${tone[t.state] || ''}`}>{t.state}</span> <span className="font-mono">{t.task}</span>{t.stage ? <span className="text-muted"> · {t.stage}</span> : null}{t.seconds ? <span className="text-muted"> · {Math.round(t.seconds)}s</span> : null}</span>
                  {t.error && <span className="pl-3 text-muted">{t.error}</span>}
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
      <p className="text-xs text-muted">Removing the node puts back every ticket still on the cluster.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

function LedgerSimManager ({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Ledger Sim</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}>
          <span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8094</span>
        </InfoRow>
        <InfoRow label="Connected to" help={HELP.depLinkedTo}>
          <span className="font-mono text-xs">{cfg.targetName} ({SS_TARGET_KIND_LABEL[cfg.targetKind] || cfg.targetKind})</span>
        </InfoRow>
        <InfoRow label="Driver" help={HELP.lsDriver}><span className="font-mono text-xs">{cfg.driver}</span></InfoRow>
        <InfoRow label="Driver licence" help={HELP.lsDriver}><span className="font-mono text-xs">{cfg.driverLicense}</span></InfoRow>
        <InfoRow label="Database" help={HELP.benchDatabase}><span className="font-mono text-xs">{cfg.engine} / {cfg.database}</span></InfoRow>
        <InfoRow label="Connections" help={HELP.lsPoolMode}>
          <span className="font-mono text-xs">{cfg.poolMode === 'direct' ? 'direct — no pool' : `HikariCP, max ${cfg.poolMax}`}</span>
        </InfoRow>
        <InfoRow label="Workers" help={HELP.depThreads}><span className="font-mono text-xs">{cfg.threads}</span></InfoRow>
        <InfoRow label="Isolation" help={HELP.lsIsolation}><span className="font-mono text-xs">{cfg.isolation || 'driver default'}</span></InfoRow>
      </div>
      {/* Deliberately labelled as the starting point: the dashboard can change the
          driver, the URL and the pool without redeploying, so this record would
          otherwise read as current truth and quietly stop being it. */}
      <div className="rounded-lg bg-surface2 px-3 py-2">
        <div className="text-xs text-muted">Deployed pointing at</div>
        <code className="block break-all font-mono text-xs">{cfg.jdbcUrl}</code>
        <p className="mt-1 text-xs text-muted">Change it on the dashboard — it applies to the running pool.</p>
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

function StockSimManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const [dropping, setDropping] = useState(false)
  const [alsoDrop, setAlsoDrop] = useState(false)
  const [err, setErr] = useState('')
  const db = cfg.database || 'stocksim'

  async function deleteNodeAndMaybeData() {
    setErr('')
    if (alsoDrop) {
      setDropping(true)
      try {
        const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
        const res = await fetch(`http://${host}:${cfg.httpPort}/api/control/drop`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ confirm: db }),
        })
        if (!res.ok) throw new Error((await res.text()).trim() || res.statusText)
      } catch (e) {
        setDropping(false)
        setErr(`Could not drop the data: ${e.message}. The node has not been deleted.`)
        return
      }
      setDropping(false)
    }
    onDeleteNode()
  }

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Stock Market Sim</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <SimDashboardLink port={cfg.httpPort} />
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Internal URL" help={HELP.depInternalURL}><span className="font-mono text-xs">http://{cfg.fqdn || cfg.hostname}:8093</span></InfoRow>
        <InfoRow label="Connected to" help={HELP.depLinkedTo}><span className="font-mono text-xs">{cfg.targetName} ({SS_TARGET_KIND_LABEL[cfg.targetKind] || cfg.targetKind})</span></InfoRow>
        <InfoRow label="Database" help={HELP.benchDatabase}><span className="font-mono text-xs">{cfg.engine} / {db}</span></InfoRow>
        {cfg.readEndpoint && (
          <InfoRow label="Reads go to" help={HELP.ssSplitReads}>
            <span className="font-mono text-xs">{cfg.readEndpoint}</span>
          </InfoRow>
        )}
        <InfoRow label="Dataset at High" help={HELP.depDataset}><span className="font-mono text-xs">{fmtTargetBytes(cfg.targetBytes)}</span></InfoRow>
        <InfoRow label="Working set" help={HELP.benchWorkingSet}><span className="font-mono text-xs">{cfg.workingSet || '50%'}</span></InfoRow>
        <InfoRow label="Threads" help={HELP.depThreads}><span className="font-mono text-xs">{cfg.threads || 4}</span></InfoRow>
      </div>
      {cfg.httpPort && (
        <a href={`http://${typeof location !== 'undefined' ? location.hostname : 'localhost'}:${cfg.httpPort}/report`}
          target="_blank" rel="noreferrer"
          className="flex items-center justify-center gap-2 rounded-lg border border-border px-3 py-2 text-sm hover:border-primary/40">
          <Icon.External size={15} /> Open report
        </a>
      )}

      <label className="flex items-start gap-2 rounded-lg border border-danger/25 bg-danger/10 px-2.5 py-2 text-xs">
        <input type="checkbox" className="mt-0.5" checked={alsoDrop}
          onChange={(e) => setAlsoDrop(e.target.checked)} />
        <span className="text-muted">
          Also drop this application's tables from <span className="font-mono text-fg">{db}</span> on{' '}
          <span className="font-mono text-fg">{cfg.targetName}</span>. The database itself and anything
          else in it are left alone.
        </span>
      </label>
      {err && <p className="text-xs text-danger">{err}</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={deleteNodeAndMaybeData} disabled={dropping}>
        <Icon.Trash size={16} /> {dropping ? 'Dropping data…' : alsoDrop ? 'Delete node and its data' : 'Delete node'}
      </Button>
    </div>
  )
}

// ValkeyForm edits a (not-yet-running) standalone Valkey node: password (requirepass),
// optional LDAP auth against the Intranet OpenLDAP, PMM monitoring and host-port export.
function ValkeyForm({ node: n, nodes, patchNode, deleteNode, dep, deployed }) {
  const imgs = useValkeyCatalog(n, deployed, patchNode)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[n.valkeyMajor]) || []
  const debian = n.os === 'ubuntu' || n.os === 'debian'

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Valkey (standalone)</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        Installed via percona-release (the <span className="font-mono">valkey-91</span> repo) on a systemd base
        image, like every other Percona product here. pmm-client is installed via percona-release too.
      </p>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="Valkey major" help={HELP.major('Valkey')}>
          <select className={`${inputCls} ${lock}`} value={n.valkeyMajor} disabled={deployed} onChange={(e) => patchNode(n.id, { valkeyMajor: e.target.value, valkeyVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Valkey minor version" help={HELP.minor('Valkey')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={n.valkeyVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { valkeyVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.useLdap} disabled={deployed || debian} onChange={(e) => patchNode(n.id, { useLdap: e.target.checked })} />
        <span>Enable LDAP auth (Intranet OpenLDAP)</span><Help text={HELP.ldap} />
      </label>
      {n.useLdap && !debian && <p className="text-xs text-muted">Wires the valkey-ldap module to <span className="font-mono">ldap://intranet:389</span> (users under <span className="font-mono">ou=People</span>).</p>}
      {debian && <p className="text-xs text-muted">percona-valkey-ldap isn't published for Ubuntu yet — pick Oracle Linux for LDAP auth.</p>}

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — installs/registers pmm-client.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export Valkey port (6379) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      {!deployed && <p className="text-xs text-muted">Connection info + password appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// ValkeyManager shows a deployed standalone Valkey's connection info + credentials.
function ValkeyManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const sec = dep?.secrets || {}
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const isCluster = cfg.role === 'cluster'
  const clusterFlag = isCluster ? '-c ' : ''
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isCluster ? 'Valkey (cluster member)' : 'Valkey (standalone)'}</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Base image" help={HELP.depBaseImage}><span className="font-mono text-xs">{cfg.image || 'dbcanvas-systemd'}</span></InfoRow>
        <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname}</span></InfoRow>
        <InfoRow label="LDAP" help={HELP.ldap}><span className="font-mono text-xs">{cfg.useLdap ? (cfg.ldapServers || 'enabled') : 'disabled'}</span></InfoRow>
        {cfg.exportPort ? <InfoRow label="Exported port" help={HELP.depExportedPort}><span className="font-mono text-xs">{host}:{cfg.exportPort}</span></InfoRow> : null}
        <InfoRow label="Monitored by" help={HELP.depMonitoredBy}><span className="font-mono text-xs">{cfg.monitoredBy || '—'}</span></InfoRow>
        {sec.password && <InfoRow label="Default password" help={HELP.depPassword}><SecretInline value={sec.password} /></InfoRow>}
      </div>
      <div className="rounded-lg bg-surface2 px-3 py-2 text-xs space-y-1">
        <div className="text-muted">Connect as the default user ({clusterFlag ? 'cluster mode' : 'direct'}):</div>
        {/* The password is masked in place — the whole command still copies with it. */}
        {cfg.exportPort ? (
          <div className="flex flex-wrap items-center gap-1 font-mono">
            <span>valkey-cli {clusterFlag}-h {host} -p {cfg.exportPort} -a '</span>
            <SecretInline value={sec.password} /><span>'</span>
            <CopyBtn text={`valkey-cli ${clusterFlag}-h ${host} -p ${cfg.exportPort} -a '${sec.password || ''}'`} />
          </div>
        ) : null}
        <div className="flex flex-wrap items-center gap-1 font-mono">
          <span>valkey-cli {clusterFlag}-h {cfg.fqdn} -p 6379 -a '</span>
          <SecretInline value={sec.password} /><span>'</span>
          <CopyBtn text={`valkey-cli ${clusterFlag}-h ${cfg.fqdn} -p 6379 -a '${sec.password || ''}'`} />
          <span className="text-muted">(in-cluster)</span>
        </div>
      </div>
      {cfg.useLdap && (
        <div className="rounded-lg border border-primary/30 bg-primary/5 px-3 py-2 text-xs space-y-1">
          <div className="font-semibold text-primary">LDAP login (Intranet OpenLDAP)</div>
          <div className="text-muted">The LDAP user must first exist as a Valkey ACL user (passwordless — the password is verified against LDAP). As the default user, create it:</div>
          <div className="break-all font-mono">valkey-cli {clusterFlag}-h {cfg.fqdn} -p 6379 -a '{sec.password || ''}' ACL SETUSER alice on '~*' +@all</div>
          <div className="text-muted">Then connect as the LDAP user (uid=alice,ou=People; password from LDAP):</div>
          <div className="break-all font-mono">valkey-cli {clusterFlag}-h {cfg.fqdn} -p 6379 --user alice -a '&lt;ldap-password&gt;'</div>
          <div className="text-muted">From the host use <span className="font-mono">-h {host} -p {cfg.exportPort || '&lt;export-port&gt;'}</span> (enable export to reach it from outside the stack).</div>
        </div>
      )}
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// The Kubernetes Service types a cr.yaml `expose` section accepts.
const K3D_EXPOSE_OPTIONS = [
  { id: 'clusterip', label: 'ClusterIP (in-cluster only)' },
  { id: 'nodeport', label: 'NodePort' },
  { id: 'loadbalancer', label: 'LoadBalancer (MetalLB)' },
]

// K3DFrameForm edits a K3D cluster frame: size, the CPU/memory budget for the whole cluster, and
// what to install on it. CPU/memory are a *total*, split across the nodes — which is why the hints
// warn in terms of the cluster, not the node.
// cmpDottedVersions orders two dotted numeric versions the way compareVersions does in
// app/version.go: segment by segment as integers, a missing segment counting as zero, any
// non-numeric suffix ignored. String comparison is not good enough for the job it is used for
// here — "3.10.0" < "3.2.0" lexically, which would hide a feature from the release that has it.
function cmpDottedVersions(a, b) {
  const seg = (v, i) => parseInt(String(v).split('.')[i] ?? '0', 10) || 0
  const n = Math.max(String(a).split('.').length, String(b).split('.').length)
  for (let i = 0; i < n; i++) {
    const d = seg(a, i) - seg(b, i)
    if (d !== 0) return d < 0 ? -1 : 1
  }
  return 0
}

// EVEREST_OPERATORS mirrors everestOperators in app/k3deverest.go: what OpenEverest can install
// into its database namespace, by frame key.
const EVEREST_OPERATORS = [
  { key: 'pxc', label: 'MySQL (Percona XtraDB Cluster)', engine: 'percona-xtradb-cluster-operator' },
  { key: 'psmdb', label: 'MongoDB (Percona Server for MongoDB)', engine: 'percona-server-mongodb-operator' },
  { key: 'pg', label: 'PostgreSQL (Percona Distribution for PostgreSQL)', engine: 'percona-postgresql-operator' },
]

// EverestOperatorsField picks which operators OpenEverest installs. Unset means all three — the
// chart's own default — so the boxes read as ticked until one is cleared, and the last one
// cannot be cleared: Everest with no operator can create no database.
function EverestOperatorsField({ f, patchFrame, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const chosen = (f.k3dEverestOperators && f.k3dEverestOperators.length)
    ? f.k3dEverestOperators : EVEREST_OPERATORS.map((o) => o.key)
  const toggle = (key, on) => {
    const next = EVEREST_OPERATORS.map((o) => o.key)
      .filter((k) => (k === key ? on : chosen.includes(k)))
    if (next.length) patchFrame(f.id, { k3dEverestOperators: next })
  }
  return (
    <div className="space-y-2 rounded-lg border border-dashed p-2">
      <div className="text-xs font-medium text-muted">Operators OpenEverest installs</div>
      {EVEREST_OPERATORS.map((o) => {
        const on = chosen.includes(o.key)
        const last = on && chosen.length === 1
        return (
          <label key={o.key} className={`flex items-start gap-2 text-sm ${lock}`}>
            <input type="checkbox" className="mt-1" disabled={deployed || last} checked={on}
              onChange={(e) => toggle(o.key, e.target.checked)} />
            <span>
              {o.label}
              <span className="block font-mono text-xs text-muted">{o.engine}</span>
            </span>
          </label>
        )
      })}
      <p className="text-xs text-muted">
        Installed by OLM from the catalog the chart version pins, so their versions come with it — the
        node's panel shows what landed. The databases themselves are created in the Everest UI; this frame
        creates none. The platform is about ten pods before the first database, so give it 6 CPU / 10 GiB or more.
      </p>
    </div>
  )
}

// The four Percona operators — the ones whose cr.yaml DBCanvas sizes and can grow (app/ceph.go).
const PERCONA_K8S_OPS = new Set(['pxc', 'ps', 'psmdb', 'pg'])
// The first release with enableVolumeExpansion, and with storageScaling, read from every offered
// release's CRD — the same table as app/ceph.go's volScaleSince.
const VOLUME_SCALING_SINCE = { pxc: ['1.16.0', '1.20.0'], psmdb: ['1.18.0', '1.22.0'], ps: ['0.11.0', '1.2.0'] }
// volumeScalingOf is how an operator release grows a volume: 'storageScaling', 'enableVolumeExpansion',
// 'pvc' (the PostgreSQL operator, which has no switch), or '' when it cannot.
function volumeScalingOf(op, ver) {
  if (op === 'pg') return 'pvc'
  const since = VOLUME_SCALING_SINCE[op]
  if (!since || !ver) return ''
  if (cmpDottedVersions(ver, since[1]) >= 0) return 'storageScaling'
  if (cmpDottedVersions(ver, since[0]) >= 0) return 'enableVolumeExpansion'
  return ''
}

function K3DFrameForm({ frame: f, nodes, frames = [], frameNodes, patchFrame, deleteFrame, deployed, replRole = '', replSource = null, replSslReplicas = [] }) {
  const lock = deployed ? 'opacity-70' : ''
  const count = frameNodes.length
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const swNodes = nodes.filter((x) => x.type === 'seaweedfs')
  const cephNodes = nodes.filter((x) => x.type === 'ceph')
  const cpus = f.k3dCpus || 4
  // The device override only matters once a disk limit is actually set.
  const k3dThrottled = !!(f.k3dDiskReadMbps || f.k3dDiskWriteMbps)
  const memGb = f.k3dMemoryGb || 8
  const tooSmall = cpus < 4 || memGb < 6

  const [ops, setOps] = useState(null)
  const [k3s, setK3s] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.operatorsCatalog().then((c) => { if (alive) setOps(c || {}) }).catch(() => { /* keep the defaults */ })
    stackApi.k3sCatalog().then((c) => { if (alive) setK3s(c || null) }).catch(() => { /* keep the defaults */ })
    return () => { alive = false }
  }, [])
  const op = f.k3dOperator || ''
  // The two community PostgreSQL operators are Helm-installed, so their version is a *chart*
  // version and each has its own knobs. Crunchy's chart lives in an OCI registry rather than on
  // a Helm HTTP repo, but the catalog treats both the same way.
  const cnpg = op === 'cnpg'
  const pgo = op === 'pgo'
  // OpenEverest is Helm-installed too, and is a platform rather than one operator: it installs
  // the Percona operators ticked below through OLM, and creates no database of its own.
  const everest = op === 'everest'
  const helmOp = cnpg || pgo || everest
  // The catalog namespaces charts and chart-selected images apart from the Percona operators,
  // because a chart version and an operator version are different kinds of thing.
  const chartKey = pgo ? 'chart:pgo' : everest ? 'chart:openeverest' : 'chart:cloudnative-pg'
  const chartVersions = ops?.[chartKey]?.versions || []
  const chartLatest = ops?.[chartKey]?.latest || ''
  const pgMajors = ops?.[pgo ? 'image:crunchy-postgres' : 'image:cnpg-postgresql']?.versions || []
  // cert-manager is a chart entry too, though what the deploy does with it is fetch that
  // release's manifest — its chart version and its app version are the same tag.
  const cmVersions = ops?.['chart:cert-manager']?.versions || []
  const cmLatest = ops?.['chart:cert-manager']?.latest || ''
  const versions = helmOp ? chartVersions : (ops?.[op]?.versions || [])
  const latest = helmOp ? chartLatest : (ops?.[op]?.latest || '')
  // The Percona Operator for PostgreSQL grew spec.logicalReplicas, spec.logcollector and
  // spec.extensions.pg_tde in 3.1.0. An older CRD has no such field, so the API server would
  // reject the whole cr.yaml and create nothing — which is why these are hidden rather than
  // merely disabled below that release, and why the backend refuses them too (k3dPGFeatureIssues).
  // A blank version means the catalog's latest, the same thing the deploy will resolve.
  const pgVer = op === 'pg' ? (f.k3dOperatorVer || latest) : ''
  const pg310 = op === 'pg' && !!pgVer && cmpDottedVersions(pgVer, '3.1.0') >= 0
  // spec.extensions.builtin.pgvector arrived in 2.6.0 — hidden below it for the same reason
  // (an older CRD rejects the whole cr.yaml), and refused by the backend too (k3dPgVectorIssues).
  const pg260 = op === 'pg' && !!pgVer && cmpDottedVersions(pgVer, '2.6.0') >= 0
  const baoNode = nodes.find((x) => x.type === 'openbao')
  // Data-at-rest encryption for the PXC and MongoDB operators, keyed to the stack's OpenBao node.
  // MongoDB's `spec.secrets.vault` only exists from operator 1.13.0; PXC's `vaultSecretName` is in
  // every version the catalog offers, so only one of the two is version-gated. Hidden rather than
  // disabled below that release, for the reason the pg 3.1.0 options are: on an older CRD the
  // field does not exist, and the cluster would come up unencrypted while the panel said
  // otherwise. The backend refuses it too (k3dVaultIssues).
  const psmdbVer = op === 'psmdb' ? (f.k3dOperatorVer || latest) : ''
  const canEncrypt = op === 'pxc' || (op === 'psmdb' && !!psmdbVer && cmpDottedVersions(psmdbVer, '1.13.0') >= 0)
  const encryptionAtRest = canEncrypt ? (
    <>
      <label className={`flex items-start gap-2 text-sm ${baoNode ? '' : 'opacity-70'}`}>
        <input type="checkbox" className="mt-1" disabled={deployed || !baoNode}
          checked={!!f.k3dVaultEncryption}
          onChange={(e) => patchFrame(f.id, {
            k3dVaultEncryption: e.target.checked,
            openbaoNodeId: e.target.checked ? (baoNode?.id ?? '') : '',
          })} />
        <span>
          Data-at-rest encryption
          <span className="block text-xs text-muted">
            {op === 'pxc'
              ? <><span className="font-mono">spec.vaultSecretName</span> — the keyring_vault plugin, keyed to </>
              : <><span className="font-mono">spec.secrets.vault</span> — mongod&rsquo;s <span className="font-mono">security.vault</span>, keyed to </>}
            {baoNode
              ? <>the <span className="font-mono">{baoNode.label}</span> node</>
              : <>an OpenBao node</>}. The cluster gets its own KV v2 mount and a token scoped to it,
            and verifies OpenBao with the Intranet CA.{' '}
            {op === 'pxc'
              ? <>Tables, undo log and redo log are all encrypted — the PXC image turns them on together.</>
              : <>The replica set and the config servers get separate keys.</>}{' '}
            It cannot be turned on later without re-creating the data.
          </span>
        </span>
      </label>
      {!baoNode && <p className="text-xs text-muted">Add an OpenBao node to key encryption to it.</p>}
    </>
  ) : null
  // A sharded MongoDB cluster is 9 pods (replica set + config servers + mongos), not 3 — and so is an
  // async Percona Server cluster (MySQL + Orchestrator + HAProxy).
  const psAsync = op === 'ps' && f.k3dClusterType === 'async'
  // MySQL Router only speaks group replication, so an async cluster is HAProxy either way.
  const psFrontEnd = psAsync ? 'haproxy' : (f.k3dProxy === 'router' ? 'router' : 'haproxy')
  const shardedTooSmall = ((op === 'psmdb' && f.k3dSharding) || psAsync) && (cpus < 8 || memGb < 12)
  // Vector search is the operator's spec.search, a tech preview from 1.23.0. Hidden below that
  // release for the reason encryption is: the CRD has no such field (k3dSearchIssues refuses it too).
  const canSearch = op === 'psmdb' && !!psmdbVer && cmpDottedVersions(psmdbVer, '1.23.0') >= 0
  // ClusterSync is the operator's PerconaServerMongoDBClusterSync, also from 1.23.0 (k3dclustersync.go).
  const canSync = op === 'psmdb' && !!psmdbVer && cmpDottedVersions(psmdbVer, '1.23.0') >= 0

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">K3D Cluster</span>
        <Badge tone="muted">{count} node{count === 1 ? '' : 's'}</Badge>
      </div>
      <p className="text-xs text-muted">
        A k3s cluster created by <span className="font-mono">k3d</span> on the stack network — so pods reach the
        Intranet DNS, PMM and SeaweedFS like any other node. MetalLB provides LoadBalancer addresses from the
        stack subnet. Use the frame +/- to resize (1–3 nodes; the first is the server).
      </p>

      <Field label="Cluster name" help={HELP.clusterName} hint="Frame label; becomes the k3d cluster name.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <Field label="Kubernetes (k3s)" help={HELP.k3sVersion} hint="The k3s image the nodes run, from the version catalogue.">
        <select className={`${inputCls} ${lock}`} value={f.k3dK3sVersion || ''} disabled={deployed}
          onChange={(e) => patchFrame(f.id, { k3dK3sVersion: e.target.value })}>
          <option value="">latest{k3s?.latest ? ` (${k3s.latest})` : ''}</option>
          {(k3s?.versions || []).map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>
      <RepositoryPicker k3d value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />

      <div className="grid grid-cols-2 gap-2">
        <Field label="CPUs (whole cluster)" help={HELP.cpuLimit}>
          <input type="number" min="1" max="64" className={`${inputCls} ${lock}`} value={cpus} disabled={deployed}
            onChange={(e) => patchFrame(f.id, { k3dCpus: Number(e.target.value) })} />
        </Field>
        <Field label="Memory GiB (whole cluster)" help={HELP.memLimit}>
          <input type="number" min="1" max="256" className={`${inputCls} ${lock}`} value={memGb} disabled={deployed}
            onChange={(e) => patchFrame(f.id, { k3dMemoryGb: Number(e.target.value) })} />
        </Field>
      </div>
      <p className="text-xs text-muted">Split evenly across the {count} node{count === 1 ? '' : 's'} ({Math.max(1, Math.floor(memGb / count))} GiB each).</p>

      <div className="grid grid-cols-2 gap-2">
        <Field label="Disk read (MB/s, per node)" help={HELP.diskBps} hint="Blank = unlimited.">
          <input type="number" min="1" max="16384" className={`${inputCls} ${lock}`} disabled={deployed}
            placeholder="unlimited" value={f.k3dDiskReadMbps || ''}
            onChange={(e) => patchFrame(f.id, { k3dDiskReadMbps: e.target.value === '' ? 0 : Number(e.target.value) })} />
        </Field>
        <Field label="Disk write (MB/s, per node)" help={HELP.diskBps} hint="Blank = unlimited.">
          <input type="number" min="1" max="16384" className={`${inputCls} ${lock}`} disabled={deployed}
            placeholder="unlimited" value={f.k3dDiskWriteMbps || ''}
            onChange={(e) => patchFrame(f.id, { k3dDiskWriteMbps: e.target.value === '' ? 0 : Number(e.target.value) })} />
        </Field>
      </div>
      {k3dThrottled && (
        <>
          <Field label="Block device" help={HELP.blockDevice} hint="Host device the disk limits apply to. Blank = auto-detect the disk backing Docker's data root.">
            <input className={`${inputCls} ${lock}`} disabled={deployed} placeholder="auto-detect (e.g. /dev/sda)"
              value={f.k3dDevicePath ?? ''} onChange={(e) => patchFrame(f.id, { k3dDevicePath: e.target.value })} />
          </Field>
          <p className="text-xs text-muted">
            Unlike CPU and memory these are <em>per node</em>, not a cluster total split up — the kernel throttles
            per cgroup, so a shared cluster-wide ceiling isn’t something it can enforce. Applied to each k3s node’s
            cgroup after k3d creates it, which covers the pods running on it.
          </p>
        </>
      )}
      {tooSmall && (
        <p className="text-xs text-amber-500">
          Below 4 CPU / 6 GiB a database cluster (3 pods plus a proxy or router) is unlikely to schedule. Validation
          warns, it does not block.
        </p>
      )}
      {shardedTooSmall && (
        <p className="text-xs text-amber-500">
          {psAsync
            ? 'An async cluster is 9 pods (3 MySQL + 3 Orchestrator + 3 HAProxy). Below 8 CPU / 12 GiB, use group replication instead.'
            : 'A sharded MongoDB cluster is 9 pods (replica set + config servers + mongos). Below 8 CPU / 12 GiB, deploy it as a replica set instead.'}
        </p>
      )}

      {/* Cluster add-ons — installed before the operator, because what they change is what the
          operator does when it first reconciles. MetalLB is not here: every frame gets it, since
          a LoadBalancer Service with no address is a cluster half the canvas cannot reach. */}
      <div className="space-y-2 rounded-lg border border-dashed p-2">
        <div className="text-xs font-medium text-muted">Cluster add-ons</div>
        <label className="flex items-start gap-2 text-sm">
          <input type="checkbox" className="mt-1" disabled={deployed}
            checked={!!f.k3dCertManager}
            onChange={(e) => patchFrame(f.id, { k3dCertManager: e.target.checked })} />
          <span>
            Install cert-manager
            <span className="block text-xs text-muted">
              Applied and waited for <em>before</em> the operator, which is the only order that works: an
              operator that reconciles first finds no cert-manager and issues its own self-signed
              certificates instead. Adds three pods.
            </span>
          </span>
        </label>
        {/* Only once it is ticked: an untickable version is a control that answers a question
            nobody asked. Same shape as the operator picker below — blank means the catalog's
            newest, resolved at deploy (certManagerResolveVersion in app/k3dcertmanager.go), and
            named here so "latest" is never the only thing you know about a lab. */}
        {f.k3dCertManager && (
          <Field label="cert-manager version" help={HELP.k8sCertManagerVersion}
            hint="From the version catalogue, which lists the releases charts.jetstack.io publishes. Pick one to reproduce a cluster that runs it.">
            {cmVersions.length ? (
              <select className={`${inputCls} ${lock}`} value={f.k3dCertManagerVer || ''} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dCertManagerVer: e.target.value })}>
                <option value="">latest{cmLatest ? ` (${cmLatest})` : ''}</option>
                {cmVersions.map((v) => <option key={v} value={v}>{v}</option>)}
              </select>
            ) : (
              /* No catalogue entry. The deploy still has a fallback, so
                 a blank here installs something rather than failing. */
              <input className={`${inputCls} ${lock}`} value={f.k3dCertManagerVer || ''} disabled={deployed}
                placeholder="latest — dbcanvas versions update lists them"
                onChange={(e) => patchFrame(f.id, { k3dCertManagerVer: e.target.value })} />
            )}
          </Field>
        )}
        {f.k3dCertManager && <K3DIssuerField f={f} op={op} ver={f.k3dOperatorVer || latest} baoNode={baoNode}
          patchFrame={patchFrame} deployed={deployed} lock={lock} />}
        {f.k3dCertManager && <K3DTLSHostsField f={f} op={op} ver={f.k3dOperatorVer || latest}
          patchFrame={patchFrame} deployed={deployed} />}
      </div>

      <div className="space-y-2 rounded-lg border border-dashed p-2">
        <div className="text-xs font-medium text-muted">Database operator</div>
        <Field label="Operator" help={HELP.k8sOperator}>
          <select className={`${inputCls} ${lock}`} value={op} disabled={deployed}
            onChange={(e) => patchFrame(f.id, {
              k3dOperator: e.target.value, k3dOperatorVer: '',
              k3dNamespace: e.target.value || 'default',
            })}>
            <option value="">none (plain Kubernetes)</option>
            <option value="pxc">Percona Operator for MySQL (PXC)</option>
            <option value="ps">Percona Operator for MySQL (Percona Server)</option>
            <option value="psmdb">Percona Operator for MongoDB (PSMDB)</option>
            <option value="pg">Percona Operator for PostgreSQL (PGO)</option>
            <option value="cnpg">CloudNativePG (PostgreSQL)</option>
            <option value="pgo">Crunchy Postgres for Kubernetes (PGO)</option>
            <option value="everest">OpenEverest (installs Percona operators)</option>
          </select>
        </Field>
        {op && (
          <>
            {helmOp ? (
              <Field label="Chart version" help={HELP.k8sChartVersion} hint={pgo
                ? 'PGO Helm chart version, from the version catalogue — the tags Crunchy publishes to their OCI registry. Not the GitHub tags: some of those have no published image.'
                : everest ? 'OpenEverest Helm chart version, from the version catalogue. Each release pins the catalog its operators come from, so the operator versions follow from this one.'
                : 'CloudNativePG Helm chart version, from the version catalogue. Not the operator version it ships \u2014 chart 0.29.0 carries operator 1.30.x.'}>
                {chartVersions.length ? (
                  <select className={`${inputCls} ${lock}`} value={f.k3dOperatorVer || ''} disabled={deployed}
                    onChange={(e) => patchFrame(f.id, { k3dOperatorVer: e.target.value })}>
                    <option value="">latest{chartLatest ? ` (${chartLatest})` : ''}</option>
                    {chartVersions.map((v) => <option key={v} value={v}>{v}</option>)}
                  </select>
                ) : (
                  /* No catalogue entry: helm still resolves a blank to latest. */
                  <input className={`${inputCls} ${lock}`} value={f.k3dOperatorVer || ''} disabled={deployed}
                    placeholder="latest — dbcanvas versions update lists them"
                    onChange={(e) => patchFrame(f.id, { k3dOperatorVer: e.target.value })} />
                )}
              </Field>
            ) : (
              <Field label="Operator version" help={HELP.k8sChartVersion} hint="From the version catalogue. The source is unpacked into /root on the first node.">
                <select className={`${inputCls} ${lock}`} value={f.k3dOperatorVer || ''} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dOperatorVer: e.target.value })}>
                  <option value="">latest{latest ? ` (${latest})` : ''}</option>
                  {versions.map((v) => <option key={v} value={v}>{v}</option>)}
                </select>
              </Field>
            )}
            <Field label="Namespace" help={HELP.k8sNamespace} hint={cnpg ? 'The Cluster CR is created here; the operator itself runs in cnpg-system.'
              : everest ? 'Everest\u2019s database namespace: the operators ticked below, and every database created from the UI, go here. Everest itself runs in everest-system.'
              : pgo ? 'The operator and the PostgresCluster both run here.'
                : 'The operator and its cr.yaml are installed here.'}>
              <input className={`${inputCls} ${lock}`} value={f.k3dNamespace ?? op} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dNamespace: e.target.value })} />
            </Field>
          </>
        )}
        {everest && (
          <EverestOperatorsField f={f} patchFrame={patchFrame} deployed={deployed} />
        )}
        {cnpg && (
          <>
            <div className="grid grid-cols-2 gap-2">
              <Field label="Instances" help={HELP.instances} hint="Postgres pods (1 primary + replicas).">
                <input type="number" min="1" max="5" className={`${inputCls} ${lock}`} disabled={deployed}
                  value={f.k3dCnpgInstances || 3}
                  onChange={(e) => patchFrame(f.id, { k3dCnpgInstances: Number(e.target.value) })} />
              </Field>
              <Field label="Storage (GiB per instance)" help={HELP.storageGiB}>
                <input type="number" min="1" max="512" className={`${inputCls} ${lock}`} disabled={deployed}
                  value={f.k3dCnpgStorageGb || 1}
                  onChange={(e) => patchFrame(f.id, { k3dCnpgStorageGb: Number(e.target.value) })} />
              </Field>
            </div>
            <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')} hint="Blank = the operator's default. Pins imageName to ghcr.io/cloudnative-pg/postgresql:<major>.">
              {pgMajors.length ? (
                <select className={`${inputCls} ${lock}`} value={f.k3dCnpgVersion || ''} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dCnpgVersion: e.target.value })}>
                  <option value="">operator default</option>
                  {pgMajors.map((v) => <option key={v} value={v}>{v}</option>)}
                </select>
              ) : (
                <input className={`${inputCls} ${lock}`} value={f.k3dCnpgVersion ?? ''} disabled={deployed}
                  placeholder="operator default (e.g. 17)"
                  onChange={(e) => patchFrame(f.id, { k3dCnpgVersion: e.target.value })} />
              )}
            </Field>
            <label className={`flex items-center gap-2 text-sm ${lock}`}>
              <input type="checkbox" checked={!!f.k3dPgVector} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dPgVector: e.target.checked })} />
              <span>pgvector (vector similarity search)</span><Help text={HELP.k3dPgVectorCnpg} />
            </label>
            <Field label="Expose · Postgres primary" help={HELP.k8sExpose} hint="CloudNativePG's own services are all ClusterIP. A LoadBalancer address makes the primary reachable from outside the cluster, and follows failover.">
              <select className={`${inputCls} ${lock}`} value={f.k3dCnpgExpose || 'clusterip'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dCnpgExpose: e.target.value })}>
                <option value="clusterip">ClusterIP (in-cluster only)</option>
                <option value="loadbalancer">LoadBalancer (MetalLB address)</option>
              </select>
            </Field>
            {/* PgBouncer is a Pooler CR of CloudNativePG's own, with its own Service — so it is a
                separate toggle with a separate expose, not a section of the Cluster. */}
            <div className="space-y-2 rounded-lg border border-dashed p-2">
              <label className="flex items-start gap-2 text-sm">
                <input type="checkbox" className="mt-1" disabled={deployed}
                  checked={!!f.k3dCnpgPooler}
                  onChange={(e) => patchFrame(f.id, { k3dCnpgPooler: e.target.checked })} />
                <span>
                  Connection pooling with PgBouncer
                  <span className="block text-xs text-muted">
                    Adds a <span className="font-mono">Pooler</span> of type <span className="font-mono">rw</span>, so the
                    pool follows the primary across a failover. CloudNativePG wires it to the cluster's own
                    credentials — the app role connects through it with the same password as direct.
                  </span>
                </span>
              </label>
              {f.k3dCnpgPooler && (
                <>
                  <div className="grid grid-cols-2 gap-2">
                    <Field label="PgBouncer pods" help={HELP.k8sPgBouncerPods}>
                      <input type="number" min="1" max="5" className={`${inputCls} ${lock}`} disabled={deployed}
                        value={f.k3dCnpgPoolerInstances || 2}
                        onChange={(e) => patchFrame(f.id, { k3dCnpgPoolerInstances: Number(e.target.value) })} />
                    </Field>
                    <Field label="Pool mode" help={HELP.k8sPoolMode} hint="Transaction pooling shares a backend between statements — much better reuse, but the client cannot rely on session state.">
                      <select className={`${inputCls} ${lock}`} value={f.k3dCnpgPoolerMode || 'session'} disabled={deployed}
                        onChange={(e) => patchFrame(f.id, { k3dCnpgPoolerMode: e.target.value })}>
                        <option value="session">session (CNPG default)</option>
                        <option value="transaction">transaction</option>
                      </select>
                    </Field>
                  </div>
                  <Field label="Expose · PgBouncer" help={HELP.k8sExpose} hint="Independent of the Postgres setting above — pooling the primary while Postgres itself stays in-cluster is the usual arrangement.">
                    <select className={`${inputCls} ${lock}`} value={f.k3dCnpgPoolerExpose || 'clusterip'} disabled={deployed}
                      onChange={(e) => patchFrame(f.id, { k3dCnpgPoolerExpose: e.target.value })}>
                      <option value="clusterip">ClusterIP (in-cluster only)</option>
                      <option value="loadbalancer">LoadBalancer (MetalLB address)</option>
                    </select>
                  </Field>
                </>
              )}
            </div>
            <label className="flex items-start gap-2 text-sm">
              <input type="checkbox" className="mt-1" disabled={deployed}
                checked={!!f.k3dCnpgMonitoring}
                onChange={(e) => patchFrame(f.id, { k3dCnpgMonitoring: e.target.checked })} />
              <span>
                Monitor with Prometheus + Grafana
                <span className="block text-xs text-muted">
                  Installs kube-prometheus-stack via Helm into <span className="font-mono">monitoring</span>, then a
                  PodMonitor for this cluster and CloudNativePG's alerting rules. Grafana gets a LoadBalancer
                  address; its admin password comes from <span className="font-mono">GRAFANA_PASSWORD</span>.
                </span>
              </span>
            </label>
            {f.seaweedfsNodeId && (
              <p className="text-xs text-muted">
                Backups go to the selected SeaweedFS bucket with barman-cloud, via the CloudNativePG barman-cloud
                plugin (an ObjectStore resource plus a nightly ScheduledBackup, WAL archiving continuous). That
                plugin needs cert-manager, which is installed alongside it. Unlike the Percona PostgreSQL
                operator, barman-cloud does not require S3 over TLS, so a plain-HTTP SeaweedFS node works.
              </p>
            )}
          </>
        )}
        {/* Expose is per cr.yaml section: the database tier and its front end are independent, so the
            pods can stay in-cluster while the proxy/router takes a LoadBalancer address. */}
        {op === 'pxc' && (
          <>
            <Field label="Proxy" help={HELP.k8sPxcProxy} hint="cr.yaml runs one front end — they are mutually exclusive.">
              <select className={`${inputCls} ${lock}`} value={f.k3dProxy || 'haproxy'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dProxy: e.target.value })}>
                <option value="haproxy">HAProxy (default)</option>
                <option value="proxysql">ProxySQL</option>
              </select>
            </Field>
            {/* A replication source's pods are dialled from the other cluster, so the
                choice is not the frame's to make — it is held at LoadBalancer and said
                so, rather than offering two options the deploy would override. */}
            <Field label="Expose · database (pxc)" help={HELP.k8sExpose}
              hint={replRole === 'source'
                ? 'Held at LoadBalancer: this cluster is a replication source, and its replica dials these per-pod addresses from outside Kubernetes.'
                : 'Per-pod Services for the database itself.'}>
              <select className={`${inputCls} ${replRole === 'source' ? 'opacity-70' : lock}`}
                value={replRole === 'source' ? K3D_SOURCE_EXPOSE : (f.k3dExposePxc || 'clusterip')}
                disabled={deployed || replRole === 'source'}
                onChange={(e) => patchFrame(f.id, { k3dExposePxc: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            {(f.k3dProxy || 'haproxy') === 'haproxy' ? (
              <Field label="Expose · HAProxy" help={HELP.k8sExpose} hint="The cluster's front door (primary + replicas).">
                <select className={`${inputCls} ${lock}`} value={f.k3dExposeHaproxy || 'loadbalancer'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dExposeHaproxy: e.target.value })}>
                  {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
                </select>
              </Field>
            ) : (
              <Field label="Expose · ProxySQL" help={HELP.k8sExpose} hint="The cluster's front door.">
                <select className={`${inputCls} ${lock}`} value={f.k3dExposeProxysql || 'loadbalancer'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dExposeProxysql: e.target.value })}>
                  {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
                </select>
              </Field>
            )}
            {encryptionAtRest}
          </>
        )}
        {op === 'ps' && (
          <>
            <Field label="Replication" help={HELP.k8sPsReplication} hint="Async replication is managed by Orchestrator, which adds 3 more pods.">
              <select className={`${inputCls} ${lock}`} value={f.k3dClusterType || 'group-replication'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dClusterType: e.target.value })}>
                <option value="group-replication">Group Replication — 3 MySQL pods (default)</option>
                <option value="async">Async (Orchestrator) — 3 MySQL + 3 Orchestrator pods</option>
              </select>
            </Field>
            <Field label="Proxy" help={HELP.k8sPsProxy} hint="MySQL Router speaks group replication only; HAProxy serves both.">
              <select className={`${inputCls} ${lock}`} value={psFrontEnd} disabled={deployed || psAsync}
                onChange={(e) => patchFrame(f.id, { k3dProxy: e.target.value })}>
                <option value="haproxy">HAProxy (default)</option>
                <option value="router">MySQL Router</option>
              </select>
            </Field>
            <Field label="Expose · database (mysql)" help={HELP.k8sExpose} hint="The primary's Service.">
              <select className={`${inputCls} ${lock}`} value={f.k3dExposeMysql || 'clusterip'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dExposeMysql: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            {psFrontEnd === 'router' ? (
              <Field label="Expose · MySQL Router" help={HELP.k8sExpose} hint="The cluster's front door.">
                <select className={`${inputCls} ${lock}`} value={f.k3dExposeRouter || 'loadbalancer'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dExposeRouter: e.target.value })}>
                  {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
                </select>
              </Field>
            ) : (
              <Field label="Expose · HAProxy" help={HELP.k8sExpose} hint="The cluster's front door.">
                <select className={`${inputCls} ${lock}`} value={f.k3dExposeHaproxy || 'loadbalancer'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dExposeHaproxy: e.target.value })}>
                  {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
                </select>
              </Field>
            )}
          </>
        )}
        {op === 'psmdb' && (
          <>
            <Field label="Topology" help={HELP.k8sTopology} hint="Sharding adds 3 config servers + 3 mongos routers on top of the replica set.">
              <select className={`${inputCls} ${lock}`} value={f.k3dSharding ? 'sharded' : 'replicaset'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dSharding: e.target.value === 'sharded' })}>
                <option value="replicaset">Replica set — rs0, 3 pods (default)</option>
                <option value="sharded">Sharded — rs0 + config servers + mongos, 9 pods</option>
              </select>
            </Field>
            <Field label="Expose · replica set" help={HELP.k8sExpose} hint="Per-pod Services for the mongod pods.">
              <select className={`${inputCls} ${lock}`} value={f.k3dExposeReplset || 'clusterip'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dExposeReplset: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            {f.k3dSharding && (
              <Field label="Expose · mongos" help={HELP.k8sExpose} hint="The routers — a sharded cluster's front door.">
                <select className={`${inputCls} ${lock}`} value={f.k3dExposeMongos || 'loadbalancer'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dExposeMongos: e.target.value })}>
                  {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
                </select>
              </Field>
            )}
            {canSearch && (
              <label className={`flex items-start gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
                <input type="checkbox" className="mt-1" disabled={deployed}
                  checked={!!f.k3dVectorSearch}
                  onChange={(e) => patchFrame(f.id, { k3dVectorSearch: e.target.checked })} />
                <span>
                  Vector search <Help text={HELP.k3dVectorSearch} />
                  <span className="block text-xs text-muted">
                    <span className="font-mono">spec.search</span> — Percona Search for MongoDB (mongot), one pod per replica set,
                    and a PSMDB 8.3 server image. Enables <span className="font-mono">$vectorSearch</span> and{' '}
                    <span className="font-mono">$search</span>. Tech preview.
                  </span>
                </span>
              </label>
            )}
            {canSync && <K3DClusterSyncOption f={f} frames={frames} patchFrame={patchFrame} deployed={deployed} />}
            {encryptionAtRest}
          </>
        )}
        {op === 'pg' && (
          <>
            <Field label="Expose · PostgreSQL" help={HELP.k8sExpose}
              hint={replRole === 'source'
                ? 'Held at LoadBalancer: this cluster is the source of a standby cluster, which dials its primary from another Kubernetes cluster.'
                : replRole === 'replica'
                  ? `A standby cluster of ${replSource?.label || 'its source'}: read-only, streaming from its primary.`
                  : "The primary's Service (the read/write endpoint)."}>
              <select className={`${inputCls} ${replRole === 'source' ? 'opacity-70' : lock}`}
                value={replRole === 'source' ? K3D_SOURCE_EXPOSE : (f.k3dExposePg || 'clusterip')}
                disabled={deployed || replRole === 'source'}
                onChange={(e) => patchFrame(f.id, { k3dExposePg: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            <Field label="Expose · pgBouncer" help={HELP.k8sExpose} hint="The connection pooler — a PGO cluster's front door.">
              <select className={`${inputCls} ${lock}`} value={f.k3dExposePgbouncer || 'loadbalancer'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dExposePgbouncer: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            {pg260 && (
              <label className={`flex items-center gap-2 text-sm ${lock}`}>
                <input type="checkbox" checked={!!f.k3dPgVector} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dPgVector: e.target.checked })} />
                <span>pgvector (vector similarity search)</span><Help text={HELP.k3dPgVector} />
              </label>
            )}
            {/* The three features the operator grew in 3.1.0. Hidden rather than disabled on an
                older release: the CRD has no such field, so writing one makes the API server
                reject the whole cr.yaml and create no cluster at all. */}
            {pg310 ? (
              <div className="space-y-2 rounded-lg border border-dashed p-2">
                <div className="text-xs font-medium text-muted">Operator 3.1.0 features</div>

                {/* The operator mounts the pg_tde credentials into the instance pods but not into
                    the logical-replica bootstrap job, so the restored replica cannot start. Said
                    here as well as in validation because the failure is late and expensive: the
                    cluster comes up healthy and only the replicas are broken. */}
                {(f.k3dPgLogicalReplicas || 0) > 0 && !!f.k3dPgTde && (
                  <p className="text-xs text-danger">
                    Logical replicas and transparent data encryption cannot be used together on this operator: the
                    pg_tde credentials are not mounted into the logical-replica bootstrap job, so the restored replica
                    dies on <span className="font-mono">could not open file &quot;/pgconf/tde/token&quot;</span> and the
                    operator marks it broken. The cluster itself is unaffected — turn one of the two off.
                  </p>
                )}

                <Field label="Logical replicas" help={HELP.k8sLogicalReplicas}
                  hint="spec.logicalReplicas — read-only replicas fed by logical replication rather than by Patroni&rsquo;s streaming, each its own pod and PVC. 0 = none.">
                  <input type="number" min="0" max="3" className={`${inputCls} ${lock}`} disabled={deployed}
                    value={f.k3dPgLogicalReplicas || 0}
                    onChange={(e) => patchFrame(f.id, { k3dPgLogicalReplicas: Number(e.target.value) })} />
                </Field>
                {(f.k3dPgLogicalReplicas || 0) > 0 && (
                  <div className="grid grid-cols-2 gap-2">
                    <Field label="Storage (GiB per replica)" help={HELP.storageGiB}>
                      <input type="number" min="1" max="512" className={`${inputCls} ${lock}`} disabled={deployed}
                        value={f.k3dPgLogicalStorageGb || 1}
                        onChange={(e) => patchFrame(f.id, { k3dPgLogicalStorageGb: Number(e.target.value) })} />
                    </Field>
                    <Field label="Seeded by" help={HELP.k8sLogicalBootstrap}
                      hint="How a replica gets its first copy before it starts streaming.">
                      <select className={`${inputCls} ${lock}`} value={f.k3dPgLogicalBootstrap || 'pgbackrest'} disabled={deployed}
                        onChange={(e) => patchFrame(f.id, { k3dPgLogicalBootstrap: e.target.value })}>
                        <option value="pgbackrest">pgBackRest — from the backup repository (default)</option>
                        <option value="pg_basebackup">pg_basebackup — straight off the primary</option>
                      </select>
                    </Field>
                  </div>
                )}
                {(f.k3dPgLogicalReplicas || 0) > 0 && (
                  <Field label="Databases" help={HELP.k8sLogicalDatabases}
                    hint="Comma-separated. Leave it blank for every non-template database except postgres, resolved when the replica bootstraps.">
                    <input className={`${inputCls} ${lock}`} value={f.k3dPgLogicalDatabases ?? ''} disabled={deployed}
                      placeholder="all databases"
                      onChange={(e) => patchFrame(f.id, { k3dPgLogicalDatabases: e.target.value })} />
                  </Field>
                )}
                {(f.k3dPgLogicalReplicas || 0) > 0 && !!(f.k3dPgLogicalDatabases || '').trim() && (
                  <p className="text-xs text-muted">
                    Every database named here must already exist when the replica bootstraps — the operator does not
                    create one, and a replica pointed at a database that is not there stays unready. Blank is safer on
                    a frame you are designing before the application has run.
                  </p>
                )}

                <label className="flex items-start gap-2 text-sm">
                  <input type="checkbox" className="mt-1" disabled={deployed}
                    checked={!f.k3dPgNoLogCollector}
                    onChange={(e) => patchFrame(f.id, { k3dPgNoLogCollector: !e.target.checked })} />
                  <span>
                    Persistent logging
                    <span className="block text-xs text-muted">
                      <span className="font-mono">spec.logcollector</span> — a fluent-bit sidecar and logrotate that
                      keep PostgreSQL&rsquo;s server log and pgBackRest&rsquo;s client log as rotated files on the data
                      volume. Off, the log lives only in the pod&rsquo;s stdout, where a restart loses it. On by
                      default, which is what the operator ships.
                    </span>
                  </span>
                </label>

                <label className={`flex items-start gap-2 text-sm ${baoNode ? '' : 'opacity-70'}`}>
                  <input type="checkbox" className="mt-1" disabled={deployed || !baoNode}
                    checked={!!f.k3dPgTde}
                    onChange={(e) => patchFrame(f.id, {
                      k3dPgTde: e.target.checked,
                      k3dPgTdeWal: e.target.checked ? f.k3dPgTdeWal : false,
                      openbaoNodeId: e.target.checked ? (baoNode?.id ?? '') : '',
                    })} />
                  <span>
                    Transparent data encryption (pg_tde)
                    <span className="block text-xs text-muted">
                      <span className="font-mono">spec.extensions.pg_tde</span>, keyed to{' '}
                      {baoNode
                        ? <>the <span className="font-mono">{baoNode.label}</span> node</>
                        : <>an OpenBao node</>}. The cluster gets its own KV v2 mount and a token scoped to it, and
                      verifies OpenBao with the Intranet CA. pg_tde has no local keyring, so without an OpenBao node
                      the CRD refuses the cluster outright — and it cannot be turned on later without re-creating
                      the data.
                    </span>
                  </span>
                </label>
                {!baoNode && <p className="text-xs text-muted">Add an OpenBao node to key encryption to it.</p>}
                {!!f.k3dPgTde && baoNode && (
                  <label className="flex items-start gap-2 pl-6 text-sm">
                    <input type="checkbox" className="mt-1" disabled={deployed}
                      checked={!!f.k3dPgTdeWal}
                      onChange={(e) => patchFrame(f.id, { k3dPgTdeWal: e.target.checked })} />
                    <span>
                      Encrypt the write-ahead log too
                      <span className="block text-xs text-muted">
                        <span className="font-mono">walEncryption</span>. Without it the tables are encrypted but the
                        WAL that carries their changes — and the pgBackRest archive built from it — is not.
                      </span>
                    </span>
                  </label>
                )}
              </div>
            ) : (
              <p className="text-xs text-muted">
                Logical replicas, persistent logging and transparent data encryption need operator{' '}
                <span className="font-mono">3.1.0</span> or newer{pgVer ? <> — this frame pins <span className="font-mono">{pgVer}</span></> : ''}.
                Their <span className="font-mono">cr.yaml</span> sections do not exist on an older CRD, so asking for
                one there is rejected outright rather than ignored.
              </p>
            )}
            <p className="text-xs text-muted">
              pgBackRest speaks S3 only over TLS, so backups need a SeaweedFS node with <span className="font-medium">TLS
              on</span>. Without one the cluster keeps the operator's own PVC backup repo.
            </p>
          </>
        )}
        {pgo && (
          <>
            <div className="grid grid-cols-2 gap-2">
              <Field label="Instances" help={HELP.instances} hint="Postgres pods (1 primary + replicas). Each is a 4-container pod, on top of a pgBackRest repo host and pgBouncer.">
                <input type="number" min="1" max="5" className={`${inputCls} ${lock}`} disabled={deployed}
                  value={f.k3dPgoInstances || 2}
                  onChange={(e) => patchFrame(f.id, { k3dPgoInstances: Number(e.target.value) })} />
              </Field>
              <Field label="Storage (GiB per instance)" help={HELP.storageGiB}>
                <input type="number" min="1" max="512" className={`${inputCls} ${lock}`} disabled={deployed}
                  value={f.k3dPgoStorageGb || 1}
                  onChange={(e) => patchFrame(f.id, { k3dPgoStorageGb: Number(e.target.value) })} />
              </Field>
            </div>
            <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')} hint={f.k3dPgoMonitoring
              ? 'spec.postgresVersion. Crunchy\'s pgMonitor exporter stops at 17 — on 18 the sidecar runs but the operator never creates its monitoring role, so the dashboards stay empty. Blank takes the newest that still works.'
              : 'spec.postgresVersion. Required by the CRD, so blank takes the newest the chart ships an image for.'}>
              {pgMajors.length ? (
                <select className={`${inputCls} ${lock}`} value={f.k3dPgoVersion || ''} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dPgoVersion: e.target.value })}>
                  <option value="">newest{pgMajors[0] ? ` (${pgMajors[0]})` : ''}</option>
                  {pgMajors.map((v) => <option key={v} value={v}>{v}</option>)}
                </select>
              ) : (
                <input className={`${inputCls} ${lock}`} value={f.k3dPgoVersion ?? ''} disabled={deployed}
                  placeholder="newest (e.g. 18)"
                  onChange={(e) => patchFrame(f.id, { k3dPgoVersion: e.target.value })} />
              )}
            </Field>
            <label className={`flex items-center gap-2 text-sm ${lock}`}>
              <input type="checkbox" checked={!!f.k3dPgVector} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dPgVector: e.target.checked })} />
              <span>pgvector (vector similarity search)</span><Help text={HELP.k3dPgVectorPgo} />
            </label>
            <Field label="Expose · PostgreSQL" help={HELP.k8sExpose} hint="The HA Service in front of the primary (the read/write endpoint).">
              <select className={`${inputCls} ${lock}`} value={f.k3dExposePg || 'clusterip'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dExposePg: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            <Field label="Expose · pgBouncer" help={HELP.k8sExpose} hint="The connection pooler — a PGO cluster's front door.">
              <select className={`${inputCls} ${lock}`} value={f.k3dExposePgbouncer || 'loadbalancer'} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dExposePgbouncer: e.target.value })}>
                {K3D_EXPOSE_OPTIONS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </Field>
            <label className="flex items-start gap-2 text-sm">
              <input type="checkbox" className="mt-1" disabled={deployed}
                checked={!!f.k3dPgoMonitoring}
                onChange={(e) => patchFrame(f.id, { k3dPgoMonitoring: e.target.checked })} />
              <span>
                Monitor with Prometheus + Grafana
                <span className="block text-xs text-muted">
                  Sets <span className="font-mono">spec.monitoring.pgmonitor.exporter</span>, so the operator adds its
                  own crunchy-postgres-exporter sidecar to every instance pod, and installs kube-prometheus-stack
                  into <span className="font-mono">monitoring</span> with a PodMonitor and pgMonitor's PostgreSQL and
                  pgBackRest dashboards. Grafana gets a LoadBalancer address; its admin password comes from{' '}
                  <span className="font-mono">GRAFANA_PASSWORD</span>. Needs PostgreSQL 17 or older — the exporter is
                  not built for 18.
                </span>
              </span>
            </label>
            <p className="text-xs text-muted">
              The cluster gets a <span className="font-mono">postgres</span> superuser and an application user named
              after it, both with <span className="font-mono">POSTGRES_PASSWORD</span> from{' '}
              <span className="font-mono">dbcanvas passwords</span>. Connections need{' '}
              <span className="font-mono">sslmode=require</span> — PGO's PostgreSQL and pgBouncer both refuse
              plaintext. Backups use the same pgBackRest as the Percona operator, so S3 needs a SeaweedFS node with
              TLS on; without one the cluster keeps a PVC repo.
            </p>
          </>
        )}
        {op && !pgo && !everest && (
          <p className="text-xs text-muted">
            Before <span className="font-mono">cr.yaml</span> is applied, every section's CPU/memory requests are
            commented out{op === 'pg'
              ? ' — the shipped requests do not fit a cluster this size (PostgreSQL\u2019s anti-affinity is already soft, so it needs no change).'
              : ' and anti-affinity is set to none — otherwise the pods never schedule on a cluster this size.'}
          </p>
        )}
      </div>

      {/* Volumes. Where the cluster keeps its PVCs is a create-time choice: a Ceph-backed cluster
          is created with the host's /dev and without k3s's local-path provisioner (app/ceph.go). */}
      {op && !everest && (
        <div className="space-y-2 rounded-lg border p-2.5">
          <div className="flex items-center gap-1 text-xs font-semibold uppercase tracking-wide text-muted">
            <Icon.Disk size={13} /> Volumes <Help text={HELP.k8sVolumes} />
          </div>
          <div className="flex gap-1 rounded-lg bg-surface2 p-1 text-sm">
            {[{ id: '', label: 'Local (local-path)' }, { id: 'ceph', label: 'Ceph RBD' }].map((o) => (
              <button key={o.id || 'local'} disabled={deployed}
                onClick={() => patchFrame(f.id, { k3dStorage: o.id, cephNodeId: o.id === 'ceph' ? (f.cephNodeId || cephNodes[0]?.id || '') : '' })}
                className={`flex-1 rounded-md px-2 py-1 ${(f.k3dStorage || '') === o.id ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:text-fg'} ${lock}`}>
                {o.label}
              </button>
            ))}
          </div>
          {f.k3dStorage === 'ceph' ? (
            <Field label="Ceph node" help={HELP.k8sVolumes}
              hint={cephNodes.length ? 'The cluster\u2019s volumes are RBD images on this node.' : 'Add a Ceph node to the stack first (Storage & Clients).'}>
              <select className={`${inputCls} ${lock}`} value={f.cephNodeId || ''} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { cephNodeId: e.target.value })}>
                <option value="">— pick a Ceph node —</option>
                {cephNodes.map((c) => <option key={c.id} value={c.id}>{c.label} ({c.cephOsdSizeGb || 20} GB)</option>)}
              </select>
            </Field>
          ) : (
            <p className="text-xs text-muted">A directory on the node a pod lands on. Kubernetes cannot resize these volumes.</p>
          )}
          {PERCONA_K8S_OPS.has(op) && (
            <Field label="Database volume (GiB per pod)" help={HELP.k8sVolumeSize}
              hint={`Blank = the operator\u2019s default (${{ pxc: '6 GB', ps: '2 GiB', psmdb: '3 GiB', pg: '1 GiB' }[op]}).`}>
              <input type="number" min="1" max="1000" className={`${inputCls} ${lock}`} disabled={deployed}
                value={f.k3dStorageGb || ''} placeholder="default"
                onChange={(e) => patchFrame(f.id, { k3dStorageGb: Math.max(0, Math.round(Number(e.target.value) || 0)) })} />
            </Field>
          )}
          {f.k3dStorage === 'ceph' && PERCONA_K8S_OPS.has(op) && (() => {
            const ver = f.k3dOperatorVer || latest
            const mode = volumeScalingOf(op, ver)
            return mode
              ? <p className="text-xs text-success">Volumes can grow after deploy, from the cluster\u2019s Storage tab — {mode === 'pvc' ? 'the operator resizes when the instance asks for more' : `operator ${ver} has ${mode === 'storageScaling' ? 'storageScaling' : 'enableVolumeExpansion'}, which is switched on`}. They cannot shrink: Kubernetes does not.</p>
              : <p className="text-xs text-warning">Operator {ver || '(unknown)'} cannot grow volumes — that came in {VOLUME_SCALING_SINCE[op]?.[0]}. They will be on Ceph at a fixed size.</p>
          })()}
        </div>
      )}

      {/* Debugging the operator is a deploy-time decision twice over: the debug binary is compiled
          from the operator's own source tarball, and k3d fixes a cluster's published ports when it
          creates it. Both are why this cannot be switched on after the fact. */}
      {K3D_DEBUGGABLE.has(op) && (
        <div className="space-y-2 rounded-lg bg-surface2 p-2">
          <label className="flex items-start gap-2 text-sm">
            <input type="checkbox" className="mt-1" disabled={deployed}
              checked={!!f.k3dDebug}
              onChange={(e) => patchFrame(f.id, { k3dDebug: e.target.checked })} />
            <span>
              Run the operator under Delve
              <span className="block text-xs text-muted">
                Compiles the operator from the tag's source with the optimiser off
                (<span className="font-mono">-gcflags=all=-N -l</span>), runs that binary under
                <span className="font-mono"> dlv</span>, and publishes the debugger's port to the host so an IDE
                can attach — no <span className="font-mono">kubectl port-forward</span> to keep alive. The pod
                keeps the released image; only its command changes. Adds a few minutes for the build.
              </span>
            </span>
          </label>
          {f.k3dDebug && (
            <>
              <label className="flex items-start gap-2 text-sm">
                <input type="checkbox" className="mt-1" disabled={deployed}
                  checked={!f.k3dDebugNoPublish}
                  onChange={(e) => patchFrame(f.id, { k3dDebugNoPublish: !e.target.checked })} />
                <span>
                  Also publish the debugger to the host, for an external IDE
                  <span className="block text-xs text-muted">
                    Only needed for VS Code or another editor outside DBCanvas. The built-in
                    <span className="font-medium text-fg"> Operator Debugger</span> reaches Delve over the stack
                    network and needs no host port — and the port is fixed, so two clusters debugged at once
                    would collide on it.
                  </span>
                </span>
              </label>
              {!f.k3dDebugNoPublish && (
                <Field label="Debugger port (host)" help={HELP.debugPort}
                  hint="Fixed rather than auto-assigned — it goes in your IDE's launch.json, and k3d can only publish it while the cluster is being created.">
                  <input type="number" min="1024" max="65535" className={`${inputCls} w-28`} disabled={deployed}
                    value={f.k3dDebugPort || 40000}
                    onChange={(e) => patchFrame(f.id, { k3dDebugPort: Number(e.target.value) })} />
                </Field>
              )}
              <p className="text-xs text-muted">
                Once the cluster is up, open <span className="font-medium text-fg">Operator Debugger</span> in the
                sidebar — breakpoints, call stack and variables, with no IDE to set up.
                {!f.k3dDebugNoPublish && (
                  <> An IDE can attach to <span className="font-mono">127.0.0.1:{f.k3dDebugPort || 40000}</span>{' '}
                  instead; the server node's panel carries the <span className="font-mono">launch.json</span> and the
                  matching <span className="font-mono">git clone</span>.</>
                )}{' '}
                Delve starts with <span className="font-mono">--continue</span>, so the cluster deploys normally
                whether or not anyone ever attaches.
              </p>
            </>
          )}
        </div>
      )}

      {/* Everest keeps its own backup storages and monitoring endpoints, set up in its UI, so
          neither picker applies. A design saved with one is caught by everestFrameIssues. */}
      {everest ? (
        <p className="text-xs text-muted">
          Backups and monitoring are configured inside OpenEverest — add a SeaweedFS node as a{' '}
          <span className="font-medium">backup storage</span> (its S3 endpoint is{' '}
          <span className="font-mono">&lt;fqdn&gt;:8333</span>) and a PMM node as a{' '}
          <span className="font-medium">monitoring endpoint</span> under Settings in the Everest UI.
        </p>
      ) : (
        <>
          <Field label="Backups (SeaweedFS)" help={HELP.seaweedfsBackup} hint="Optional — sets the operator's S3 backup storage.">
            <select className={`${inputCls} ${lock}`} value={f.seaweedfsNodeId || ''} disabled={deployed}
              onChange={(e) => patchFrame(f.id, { seaweedfsNodeId: e.target.value })}>
              <option value="">none</option>
              {swNodes.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
            </select>
          </Field>
          <SeaweedBucketField nodes={nodes} nodeId={f.seaweedfsNodeId} value={f.seaweedfsBucket} deployed={deployed}
            onChange={(v) => patchFrame(f.id, { seaweedfsBucket: v })} />
        </>
      )}
      {/* Point-in-time recovery is `backup.pitr` in cr.yaml — a binlog collector Deployment
          that uploads binary logs continuously, so a restore can land between backups. PXC
          operator only: it is the only one of the six with this in its custom resource. */}
      {op === 'pxc' && (
        <PITRFields f={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} replRole={replRole} />
      )}
      {op === 'pxc' && (
        <ReplSSLFields f={f} source={replSource} sslReplicas={replSslReplicas} patchFrame={patchFrame} deployed={deployed} />
      )}
      {/* PMM monitors a Percona operator's cluster through a pmm-client sidecar that the
          operator's own CR configures. CloudNativePG is not a Percona product and ships no
          such sidecar, so the picker is hidden for it rather than offering monitoring that
          would never arrive — CNPG's monitoring is the Prometheus/Grafana option above.
          A design saved before this was hidden is caught by k3dFrameIssues. */}
      {everest ? null : helmOp ? (
        <p className="text-xs text-muted">
          {cnpg
            ? "CloudNativePG has no PMM integration — it isn't a Percona product and ships no pmm-client sidecar. Use the Prometheus + Grafana option above, which installs kube-prometheus-stack with a PostgreSQL dashboard."
            : "Crunchy PGO has no PMM integration — it isn't a Percona product and ships no pmm-client sidecar. Use the Prometheus + Grafana option above, which turns on the operator's own crunchy-postgres-exporter and loads pgMonitor's dashboards."}
        </p>
      ) : (
        <>
          <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — sets spec.pmm.serverHost and wires a service token.">
            <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed}
              onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
              <option value="">none</option>
              {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
            </select>
          </Field>
          {f.pmmNodeId && (
            <>
              <div className="flex items-center gap-2">
                <span className="text-xs text-muted">Service token expires in</span>
                <input aria-label="Service token lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.k3dPmmTokenTtlValue || 365} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dPmmTokenTtlValue: Number(e.target.value) })} />
                <select aria-label="Service token lifetime unit" className={`${inputCls} ${lock}`} value={f.k3dPmmTokenTtlUnit || 'days'} disabled={deployed}
                  onChange={(e) => patchFrame(f.id, { k3dPmmTokenTtlUnit: e.target.value })}>
                  <option value="minutes">minutes</option>
                  <option value="hours">hours</option>
                  <option value="days">days</option>
                </select>
              </div>
              <p className="text-xs text-muted">
                PMM 3 authenticates the pmm-client sidecars with a <span className="font-medium">service token</span>, not a
                password. One is minted on the PMM server at deploy and patched into the cluster's secret; when it expires
                the pods stop reporting until a new one is patched in.
              </p>
            </>
          )}
        </>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// K3DMemberForm — a k3s node. Nothing here is per-node: k3d creates the containers, and the
// cluster's settings live on the frame.
function K3DMemberForm({ node: n, frame, frameNodes, patchNode, dep, deployed }) {
  const isServer = frameNodes.length > 0 && frameNodes[0].id === n.id
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">k3s {isServer ? 'server' : 'agent'}</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <p className="text-xs text-muted">
        {isServer
          ? 'The cluster’s server node. kubectl runs here, and the operator source is unpacked into /root.'
          : 'A worker node. It joins the server automatically.'}
        {' '}Cluster-wide settings (size, CPU/memory, operator) live on the frame.
      </p>
      {!deployed && <p className="text-xs text-muted">Created by k3d at deploy.</p>}
    </div>
  )
}

// ValkeyClusterFrameForm edits a Valkey Cluster frame: catalog OS/version/arch +
// Valkey major/minor, shared default-user password, optional LDAP, PMM monitor.
// 3–7 all-master shards (resize with the frame +/-).
function ValkeyClusterFrameForm({ frame: f, nodes, frameNodes, patchFrame, deleteFrame, deployed, resizeTo }) {
  const imgs = useValkeyCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const count = frameNodes.length
  const sentinel = f.valkeyMode === 'sentinel'
  const replicas = f.valkeyReplicas || 0
  const per = replicas + 1
  const shards = Math.floor(count / per)
  const shapeOK = sentinel ? count >= 3 && count <= 9 : count % per === 0 && shards >= 3 && shards <= 7 && count <= 9
  // Changing the replicas re-sizes the cluster to 3 shards of the new shape.
  function setReplicas(r) {
    patchFrame(f.id, { valkeyReplicas: r })
    resizeTo(3 * (r + 1))
  }

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.valkeyMajor]) || []
  const debian = f.os === 'ubuntu' || f.os === 'debian'

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{sentinel ? 'Valkey Sentinel' : 'Valkey Cluster'}</span>
        <Badge tone="muted">{count} node{count === 1 ? '' : 's'}</Badge>
      </div>
      {sentinel ? (
        <p className="text-xs text-muted">
          One primary ({frameNodes[0]?.label || 'the first member'}) and {Math.max(0, count - 1)} replica{count - 1 === 1 ? '' : 's'}, with
          Valkey Sentinel on every member (port 26379). If the primary fails, a majority of the Sentinels
          ({Math.floor(count / 2) + 1} of {count}) agree on it and promote a replica. Use the frame +/- to resize (3–9).
        </p>
      ) : (
      <p className="text-xs text-muted">
        {replicas === 0
          ? <>{count} shards, each a primary,</>
          : <>{shards} shard{shards === 1 ? '' : 's'}, each a primary with {replicas} replica{replicas === 1 ? '' : 's'},</>}
        {' '}Valkey installed via percona-release, formed with
        <span className="font-mono"> valkey-cli --cluster create</span>. Use the frame +/- to resize
        {replicas === 0 ? ' (3–7).' : ' a whole shard at a time (at most 9 nodes).'}
      </p>
      )}

      {!sentinel && <Field label="Replicas per shard" help={HELP.valkeyReplicas} hint={deployed ? 'Locked.' : ''}>
        <select className={`${inputCls} ${lock}`} value={replicas} disabled={deployed} onChange={(e) => setReplicas(Number(e.target.value))}>
          <option value={0}>0 — every member a primary (3–7 nodes)</option>
          <option value={1}>1 — a primary and a replica per shard (6 or 8 nodes)</option>
          <option value={2}>2 — a primary and two replicas per shard (9 nodes)</option>
        </select>
      </Field>}

      <Field label="Cluster name" help={HELP.clusterName} hint="Frame label; must be unique.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="Valkey major" help={HELP.major('Valkey')}>
          <select className={`${inputCls} ${lock}`} value={f.valkeyMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { valkeyMajor: e.target.value, valkeyVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Valkey minor version" help={HELP.minor('Valkey')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.valkeyVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { valkeyVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.useLdap} disabled={deployed || debian} onChange={(e) => patchFrame(f.id, { useLdap: e.target.checked })} />
        <span>Enable LDAP auth (Intranet OpenLDAP)</span><Help text={HELP.ldap} />
      </label>
      {debian && <p className="text-xs text-muted">percona-valkey-ldap isn't published for Ubuntu yet — pick Oracle Linux for LDAP auth.</p>}

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — installs/registers pmm-client on each member.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      {!shapeOK && <p className="text-xs text-amber-500">
        {sentinel ? 'Valkey with Sentinel needs 3 to 9 nodes, so a majority of Sentinels can agree.' : replicas === 0 ? 'A Valkey cluster needs 3 to 7 nodes.' : `With ${replicas} replica${replicas === 1 ? '' : 's'} per shard the node count must be a multiple of ${per}, with at least 3 shards and at most 9 nodes.`}
      </p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// KubeadmFrameForm edits a Kubeadm cluster frame (app/kubeadm.go): the Kubernetes release, how far
// the deploy goes, and the pod network. The members are sized one by one, on their own forms.
export function KubeadmFrameForm({ frame: f, frameNodes, patchFrame, deleteFrame, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.kubernetesCatalog().then((c) => { if (alive) setCat(c || null) }).catch(() => { /* keep the default */ })
    return () => { alive = false }
  }, [])
  const versions = cat?.versions || []
  const count = frameNodes.length
  const cp = kubeadmControlPlane(frameNodes)
  const stage = f.kubeadmStage || ''
  const stageNote = (KUBEADM_STAGES.find((x) => x.value === stage) || KUBEADM_STAGES[0]).note
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Kubeadm Cluster</span>
        <Badge tone="muted">{count} node{count === 1 ? '' : 's'}</Badge>
      </div>
      <p className="text-xs text-muted">
        Kubernetes built with kubeadm on Ubuntu 24.04 nodes. <span className="font-mono">{cp?.label || 'The first node'}</span> is
        the control plane and the console: kubectl, etcdctl and SSH to every worker are set up there.
        {count > 1 ? ` The other ${count - 1} ${count - 1 === 1 ? 'node is a worker' : 'nodes are workers'}.` : ' With no workers, pods run on the control plane.'}
        {' '}Use the frame +/- to resize (1–4).
      </p>

      <Field label="Cluster name" help={HELP.clusterName} hint="Frame label; must be unique.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <Field label="Kubernetes version" help={HELP.kubeadmVersion} hint={deployed ? 'Locked — upgrade it with kubeadm on the nodes.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.kubeadmVersion || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { kubeadmVersion: e.target.value })}>
          <option value="">latest{versions[0] ? ` (${versions[0]})` : ''}</option>
          {versions.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Stage" help={HELP.kubeadmStage} hint={deployed ? 'Locked.' : stageNote}>
        <select className={`${inputCls} ${lock}`} value={stage} disabled={deployed} onChange={(e) => patchFrame(f.id, { kubeadmStage: e.target.value })}>
          {KUBEADM_STAGES.map((x) => <option key={x.value} value={x.value}>{x.label}</option>)}
        </select>
      </Field>

      {stage === '' && (
        <Field label="Pod network" help={HELP.kubeadmCni} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.kubeadmCni || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { kubeadmCni: e.target.value })}>
            <option value="">Calico — enforces NetworkPolicy</option>
            <option value="flannel">Flannel — does not enforce NetworkPolicy</option>
          </select>
        </Field>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// KubeadmMemberForm is one node of a Kubeadm cluster: its sizing before the deploy, and once
// deployed its role, release and the commands that come next at the stage the frame stopped at.
export function KubeadmMemberForm({ stackId, node: n, frame: f, frameNodes, patchNode, dep, deployed, onDeleteNode }) {
  const cfg = dep?.config || {}
  // Null outside the terminal provider (the smoke renderer); the console button then hides.
  const terms = useTerminals()
  const running = dep?.state === 'running'
  const isCP = (cfg.role || (kubeadmControlPlane(frameNodes) === n ? 'control-plane' : 'worker')) === 'control-plane'
  const cmd = (text) => (
    <div className="flex items-start gap-1 font-mono">
      <span className="min-w-0 flex-1 break-all">{text}</span><CopyBtn text={text} />
    </div>
  )
  const next = !dep || dep.state !== 'running' ? null
    : isCP && cfg.stage === 'prepared' ? [
      [`kubeadm init --config ${cfg.configFile || '/root/kubeadm-config.yaml'}`, 'build the control plane; then on each worker run the join command it prints'],
      ['kubeadm token create --print-join-command', 'print a join command again'],
    ]
    : isCP && cfg.stage === 'initialized' ? [
      ['kubectl get nodes', 'NotReady until a pod network is installed'],
    ]
    : isCP ? [
      ['kubectl get nodes -o wide', ''],
      ['kubectl get pods -A', ''],
    ]
    : cfg.stage === 'prepared' ? [
      ['kubeadm join …', `the command kubeadm init printed on ${cfg.controlPlane || 'the control plane'}`],
    ] : null
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isCP ? 'Kubeadm control plane' : 'Kubeadm worker'}</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">
        {isCP
          ? <>The control plane of <span className="font-mono">{f?.label || 'the cluster'}</span>, and its console: open its terminal to administer the cluster.</>
          : <>A worker of <span className="font-mono">{f?.label || 'the cluster'}</span>. The control plane reaches it with <span className="font-mono">{`ssh ${n.label}`}</span>.</>}
      </p>
      {dep && (
        <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
          <InfoRow label="Image" help={HELP.depBaseImage}><span className="font-mono text-xs">{cfg.image || '—'}</span></InfoRow>
          <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname || '—'}</span></InfoRow>
          {cfg.ip && <InfoRow label="Node IP"><span className="font-mono text-xs">{cfg.ip}</span></InfoRow>}
          <InfoRow label="Kubernetes" help={HELP.kubeadmVersion}><span className="font-mono text-xs">{cfg.version || '—'}{cfg.stage ? ` · ${cfg.stage}` : ''}{cfg.cni ? ` · ${cfg.cni}` : ''}</span></InfoRow>
          {!isCP && <InfoRow label="Control plane"><span className="font-mono text-xs">{cfg.controlPlane || '—'}</span></InfoRow>}
          {isCP && <InfoRow label="Pod / Service CIDR"><span className="font-mono text-xs">{cfg.podCidr} · {cfg.serviceCidr}</span></InfoRow>}
        </div>
      )}
      {next && (
        <div className="rounded-lg bg-surface2 px-3 py-2 text-xs space-y-1">
          <div className="text-muted">In this node's terminal:</div>
          {next.map(([c, why]) => (
            <div key={c}>{cmd(c)}{why && <div className="text-muted">{why}</div>}</div>
          ))}
        </div>
      )}
      {running && isCP && f && (
        // Kubernetes States reads the cluster through this node's kubectl, as it does a K3D
        // server's (app/k3dstates.go). A prepared cluster appears there once kubeadm init has run.
        <Button variant="outline" size="sm" className="w-full" title={HELP.k8sStatesWatch}
          onClick={() => {
            sendHandoff('dbcanvas.statesTarget', `${stackId}/${f.id}`)
            location.hash = 'k8s-states'
          }}>
          <Icon.Kubernetes size={16} /> Watch Kubernetes states
        </Button>
      )}
      {running && terms?.openTerminal && (
        <Button variant="outline" size="sm" className="w-full"
          onClick={() => terms.openTerminal({ stackId, nodeId: n.id, title: `${cfg.hostname || n.label} · root`, user: '0' })}>
          <Icon.Nodes size={16} /> Open root console
        </Button>
      )}
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique. The first label in the cluster is the control plane.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      {!deployed && <p className="text-xs text-muted">Use the frame +/- to add or remove nodes (1–4).</p>}
      {dep && onDeleteNode && !isCP && (
        <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
          <Icon.Trash size={16} /> Delete node
        </Button>
      )}
    </div>
  )
}

// ValkeyClusterMemberForm edits one Valkey cluster member (label + host-port export).
function ValkeyClusterMemberForm({ node: n, frame: f, patchNode, dep, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Valkey member</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>
      <p className="text-xs text-muted">Member of <span className="font-mono">{f?.label || 'valkey cluster'}</span>. Auth/LDAP/PMM are set on the cluster frame.</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export Valkey port (6379) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
      {!deployed && <p className="text-xs text-muted">Use the frame +/- to add or remove members (3–7).</p>}
    </div>
  )
}

// PROXYSQL_SOURCES are where ProxySQL comes from and how a PXC backend is then configured
// (app/proxysqlsource.go). A MySQL replication backend is configured the same way for all three.
const PROXYSQL_SOURCES = [
  { id: '', label: 'Percona (proxysql2 / proxysql3)', note: 'Percona\'s package, configured for PXC with the proxysql-admin it bundles.' },
  { id: 'upstream-admin', label: 'Upstream + proxysql-admin', note: 'ProxySQL\'s own package from repo.proxysql.com, with proxysql-admin installed from a percona/proxysql-admin-tool release (v2.7.3 or v3.0.6). Configured for PXC exactly as Percona\'s; no PXC 9.x, which no released proxysql-admin reads.' },
  { id: 'upstream-native', label: 'Upstream, native configuration', note: 'ProxySQL\'s own package, configured for PXC over the admin interface with mysql_galera_hostgroups — the host groups and rules proxysql-admin would set, without it.' },
]

function ProxySQLSourceField({ value, deployed, lock, onChange }) {
  const cur = PROXYSQL_SOURCES.find((s) => s.id === (value || '')) || PROXYSQL_SOURCES[0]
  return (
    <Field label="ProxySQL source" help={HELP.proxysqlSource} hint={deployed ? 'Locked.' : cur.note}>
      <select className={`${inputCls} ${lock}`} value={cur.id} disabled={deployed} onChange={(e) => onChange(e.target.value)}>
        {PROXYSQL_SOURCES.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
      </select>
    </Field>
  )
}

// ProxySQLForm edits a (not-yet-running) ProxySQL node: catalog-driven OS/version
// + ProxySQL major/minor, implementation mode, host-port export and PMM monitor.
// It must be linked to a PXC cluster frame by an association line on the canvas.
function ProxySQLForm({ node: n, nodes, frames, edges, patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  // The version catalogue is the source's: Percona's packages or repo.proxysql.com's.
  const src = n.proxysqlSource || ''
  useEffect(() => {
    let alive = true
    stackApi.proxysqlCatalog(src, n.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [src, n.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[n.proxysqlMajor]) || []

  // Same cascade-normalization as the PXC frame: snap invalid dependent selects.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === n.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(n.proxysqlMajor) ? n.proxysqlMajor : (majorList[0] ?? n.proxysqlMajor)
    if (major !== n.proxysqlMajor) patch.proxysqlMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (n.proxysqlVersion && !minorList.includes(n.proxysqlVersion)) patch.proxysqlVersion = ''
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, n.proxysqlMajor, n.proxysqlVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  // Walk the association graph (a ProxySQL may reach a cluster through another ProxySQL).
  const linkedFrame = (() => {
    const adj = {}
    for (const e of edges) {
      ;(adj[e.from.node] ||= []).push(e.to.node)
      ;(adj[e.to.node] ||= []).push(e.from.node)
    }
    const seen = new Set([n.id])
    const queue = [n.id]
    while (queue.length) {
      const cur = queue.shift()
      for (const nb of adj[cur] || []) {
        const f = frames.find((fr) => fr.id === nb && PROXY_BACKEND_FRAMES.has(fr.type))
        if (f) return f
        if (!seen.has(nb)) { seen.add(nb); queue.push(nb) }
      }
    }
    // Otherwise a PostgreSQL backend, linked directly.
    for (const nb of adj[n.id] || []) {
      const f = frames.find((fr) => fr.id === nb && PROXY_PG_KINDS.has(fr.type))
      if (f) return f
      const pn = nodes.find((x) => x.id === nb && x.type === 'pg' && !x.frameId)
      if (pn) return pn
    }
    return null
  })()
  const pgBackend = !!linkedFrame && PROXY_PG_KINDS.has(linkedFrame.type)
  const modeOpts = proxyModeOpts(linkedFrame?.type)
  // Normalize the mode when the linked backend changes (PXC vs MySQL modes differ).
  useEffect(() => {
    if (deployed || !linkedFrame) return
    if (!modeOpts.some((m) => m.id === n.mode)) patchNode(n.id, { mode: modeOpts[0].id })
  }, [linkedFrame?.type, n.mode, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">ProxySQL</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      {linkedFrame ? (
        <div className="rounded-lg border border-success/30 bg-success/10 px-2.5 py-1.5 text-xs text-success">
          Linked to {PROXY_PG_LABELS[linkedFrame.type] || `${proxyBackendLabel(linkedFrame)} cluster`} <span className="font-semibold">{linkedFrame.label}</span> (data flows {linkedFrame.type === 'pg' ? 'node' : 'cluster'} → ProxySQL).
        </div>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked — drag an association line from a PXC, Percona Server replication or MySQL replication cluster frame to this node (or, with upstream ProxySQL 3, from a PostgreSQL node or cluster).
        </div>
      )}
      {pgBackend && (!(n.proxysqlSource || '').startsWith('upstream') || n.proxysqlMajor !== '3') && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          PostgreSQL is fronted by upstream ProxySQL 3: choose an upstream source and the 3 series. Clients then connect on 6133.
        </div>
      )}

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="ProxySQL major" help={HELP.major('ProxySQL')}>
          <select className={`${inputCls} ${lock}`} value={n.proxysqlMajor} disabled={deployed} onChange={(e) => patchNode(n.id, { proxysqlMajor: e.target.value, proxysqlVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{src ? `ProxySQL ${o}` : `proxysql${o}`}</option>)}
          </select>
        </Field>
      </div>

      <ProxySQLSourceField value={src} deployed={deployed} lock={lock} onChange={(v) => patchNode(n.id, { proxysqlSource: v, proxysqlVersion: '' })} />
      <Field label="ProxySQL minor version" help={HELP.minor('ProxySQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={n.proxysqlVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { proxysqlVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Implementation mode" help={HELP.proxysqlMode} hint={deployed ? 'Locked.' : (modeOpts === PROXY_MODE_OPTS.mysql ? 'How ProxySQL routes traffic to the MySQL primary/replicas.' : 'MODE for proxysql-admin.')}>
        <select className={`${inputCls} ${lock}`} value={modeOpts.some((m) => m.id === n.mode) ? n.mode : modeOpts[0].id} disabled={deployed} onChange={(e) => patchNode(n.id, { mode: e.target.value })}>
          {modeOpts.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers ProxySQL with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for egress</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Expose ProxySQL ports to the host (6033 MySQL, 6032 admin)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="MySQL host port (6033)" help={HELP.hostPort} hint="0 / empty = random unused port; the admin port (6032) is auto-assigned.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      {!deployed && <p className="text-xs text-muted">Access links and credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// frameLinkedCluster walks the association graph from a frame/node id to the PXC
// cluster frame it (transitively) reaches, if any.
function frameLinkedCluster(startId, edges, frames) {
  const adj = {}
  for (const e of edges) {
    ;(adj[e.from.node] ||= []).push(e.to.node)
    ;(adj[e.to.node] ||= []).push(e.from.node)
  }
  const seen = new Set([startId])
  const queue = [startId]
  while (queue.length) {
    const cur = queue.shift()
    for (const nb of adj[cur] || []) {
      const f = frames.find((fr) => fr.id === nb && PROXY_BACKEND_FRAMES.has(fr.type))
      if (f) return f
      if (!seen.has(nb)) { seen.add(nb); queue.push(nb) }
    }
  }
  return null
}

// ProxySQLFrameForm edits a ProxySQL cluster frame: catalog-driven OS/version +
// ProxySQL major/minor, implementation mode, PMM monitor and Intranet-proxy
// options. Per-member host-port export lives on each member node.
function ProxySQLFrameForm({ frame: f, nodes, frames, edges, patchFrame, deleteFrame, deployed }) {
  const [cat, setCat] = useState(null)
  // The version catalogue is the source's: Percona's packages or repo.proxysql.com's.
  const src = f.proxysqlSource || ''
  useEffect(() => {
    let alive = true
    stackApi.proxysqlCatalog(src, f.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [src, f.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.proxysqlMajor]) || []

  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(f.osVersion) ? f.osVersion : (osVersions[0] ?? f.osVersion)
    if (osVer !== f.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === f.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(f.proxysqlMajor) ? f.proxysqlMajor : (majorList[0] ?? f.proxysqlMajor)
    if (major !== f.proxysqlMajor) patch.proxysqlMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (f.proxysqlVersion && !minorList.includes(f.proxysqlVersion)) patch.proxysqlVersion = ''
    if (Object.keys(patch).length) patchFrame(f.id, patch)
  }, [imgs, f.id, f.os, f.osVersion, f.proxysqlMajor, f.proxysqlVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const memberCount = nodes.filter((n) => n.frameId === f.id).length
  const linkedFrame = frameLinkedCluster(f.id, edges, frames)
  const modeOpts = proxyModeOpts(linkedFrame?.type)
  useEffect(() => {
    if (deployed || !linkedFrame) return
    if (!modeOpts.some((m) => m.id === f.mode)) patchFrame(f.id, { mode: modeOpts[0].id })
  }, [linkedFrame?.type, f.mode, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">ProxySQL Cluster</span>
        <Badge tone="primary">{memberCount} node{memberCount === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      {linkedFrame ? (
        <div className="rounded-lg border border-success/30 bg-success/10 px-2.5 py-1.5 text-xs text-success">
          Linked to {proxyBackendLabel(linkedFrame)} cluster <span className="font-semibold">{linkedFrame.label}</span> (data flows cluster → ProxySQL).
        </div>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked — drag an association line from a PXC, Percona Server replication or MySQL replication cluster frame to this cluster.
        </div>
      )}

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="ProxySQL major" help={HELP.major('ProxySQL')}>
          <select className={`${inputCls} ${lock}`} value={f.proxysqlMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { proxysqlMajor: e.target.value, proxysqlVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{src ? `ProxySQL ${o}` : `proxysql${o}`}</option>)}
          </select>
        </Field>
      </div>

      <ProxySQLSourceField value={src} deployed={deployed} lock={lock} onChange={(v) => patchFrame(f.id, { proxysqlSource: v, proxysqlVersion: '' })} />
      <Field label="ProxySQL minor version" help={HELP.minor('ProxySQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.proxysqlVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { proxysqlVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Implementation mode" help={HELP.proxysqlMode} hint={deployed ? 'Locked.' : (modeOpts === PROXY_MODE_OPTS.mysql ? 'How ProxySQL routes traffic to the MySQL primary/replicas.' : 'MODE for proxysql-admin.')}>
        <select className={`${inputCls} ${lock}`} value={modeOpts.some((m) => m.id === f.mode) ? f.mode : modeOpts[0].id} disabled={deployed} onChange={(e) => patchFrame(f.id, { mode: e.target.value })}>
          {modeOpts.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />

      <p className="text-xs text-muted">Add/remove ProxySQL nodes with the +/- on the frame. Per-node host-port export is set on each node.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// ProxySQLFrameMemberForm edits a ProxySQL cluster member: only host-port export
// (OS/version/mode come from the frame).
function ProxySQLFrameMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack.">
        <input className={`${inputCls} opacity-70`} value={n.label} readOnly />
      </Field>
      <Field label="ProxySQL cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Expose ProxySQL ports to the host (6033 MySQL, 6032 admin)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="MySQL host port (6033)" help={HELP.hostPort} hint="0 / empty = random unused port; the admin port (6032) is auto-assigned.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
      {!deployed && <p className="text-xs text-muted">Cluster settings (OS, version, mode, monitoring) are on the frame.</p>}
    </div>
  )
}

// InnoDBFrameForm edits an InnoDB Cluster / GR frame: image OS/version/arch,
// the PDPS repository (which sets the Percona Server version), the replication mode
// (InnoDB Cluster vs raw Group Replication), root password, PMM/proxy/cert, and the
// MySQL Router toggle. It has no association endpoints (Router is built in).
function InnoDBFrameForm({ frame: f, nodes, patchFrame, deleteFrame, deployed }) {
  const [imgs, setImgs] = useState([])
  const [repos, setRepos] = useState([])
  useEffect(() => {
    let alive = true
    stackApi.psCatalog(f.arch).then((c) => { if (alive) setImgs(c.images || []) }).catch(() => { /* */ })
    stackApi.pdpsCatalog().then((c) => { if (alive) setRepos(c.repos || []) }).catch(() => { /* */ })
    return () => { alive = false }
  }, [f.arch])
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]

  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(f.osVersion) ? f.osVersion : (osVersions[0] ?? f.osVersion)
    if (osVer !== f.osVersion) patch.osVersion = osVer
    if (Object.keys(patch).length) patchFrame(f.id, patch)
  }, [imgs, f.id, f.os, f.osVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (deployed || !repos.length) return
    if (!repos.includes(f.pdpsRepo)) patchFrame(f.id, { pdpsRepo: repos[0] })
  }, [repos, f.pdpsRepo, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const members = nodes.filter((x) => x.frameId === f.id).length

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">InnoDB Cluster / GR</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <Field label="Replication mode" help={HELP.replMode} hint={deployed ? 'Locked.' : 'InnoDB Cluster adds MySQL Shell management + Router metadata.'}>
        <select className={`${inputCls} ${lock}`} value={f.replMode || 'innodbcluster'} disabled={deployed} onChange={(e) => patchFrame(f.id, { replMode: e.target.value })}>
          <option value="innodbcluster">InnoDB Cluster</option>
          <option value="groupreplication">Group Replication</option>
        </select>
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PDPS repository" help={HELP.pdpsRepo} hint={deployed ? 'Locked.' : 'Sets the Percona Server version.'}>
          <select className={`${inputCls} ${lock}`} value={f.pdpsRepo} disabled={deployed} onChange={(e) => patchFrame(f.id, { pdpsRepo: e.target.value })}>
            {repos.length === 0 && <option value="">(run dbcanvas versions update)</option>}
            {repos.map((r) => <option key={r} value={r}>{r}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each node with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={f.mysqlRouter !== false} disabled={deployed} onChange={(e) => patchFrame(f.id, { mysqlRouter: e.target.checked })} />
        <span>Install MySQL Router on each node (6446 RW / 6447 RO)</span><Help text={HELP.exportPort} />
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <DBFileToolChecks obj={f} onPatch={(p) => patchFrame(f.id, p)} cluster deployed={deployed} />
      <MySQLTuningFields obj={f} onPatch={(p) => patchFrame(f.id, p)} deployed={deployed} cluster />
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      {members < 3 && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          At least 3 nodes are recommended for Group Replication quorum ({members} now).
        </div>
      )}
      <p className="text-xs text-muted">No association line — MySQL Router is built in. Per-node host-port export is set on each node.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// InnoDBMemberForm edits an InnoDB/GR member: only host-port export of the router
// ports (OS/version/mode come from the frame; GR auto-elects the primary).
function InnoDBMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <p className="text-xs text-muted">Group Replication auto-elects the primary; secondaries are read-only.</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export MySQL Router ports to the host (6446 RW / 6447 RO)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="RW host port (6446)" help={HELP.hostPort} hint="0 / empty = random unused port; the RO port (6447) is auto-assigned.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// PBMOptions renders the "Enable Percona Backup for MongoDB" checkbox + the
// SeaweedFS-node selector, shared by the PSMDB sharded-cluster and replica-set
// frame forms. percona-backup-mongodb is installed on every member regardless;
// XtraBackupOptions turns on Percona XtraBackup → SeaweedFS for a standalone Percona Server or
// MySQL Community node, or a Percona Server / MySQL Community replication or PXC cluster
// (app/mysqlbackup.go). The MySQL Community forms live in UpstreamForms.jsx and take it as
// their `backup` element, which keeps this one implementation. `v` is the node or frame, `patch` applies
// a change to it. Nothing about it happens at deploy — the bucket config and the binary-log
// shipper are written by the first backup — so it stays editable on a deployed cluster.
function XtraBackupOptions({ v, nodes, patch }) {
  const seaweedNodes = nodes.filter((n) => n.type === 'seaweedfs')
  return (
    <>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!v.useXtraBackup}
          onChange={(e) => patch({ useXtraBackup: e.target.checked, ...(e.target.checked && !v.useXtraBackup ? { xbPitr: true } : {}) })} />
        <span>Back up with Percona XtraBackup to SeaweedFS</span><Help text={HELP.xtrabackup} />
      </label>
      {v.useXtraBackup && (
        <>
          <Field label="SeaweedFS node (S3 backup storage)" help={HELP.seaweedfsBackup} hint={seaweedNodes.length ? 'Full and incremental backups land in this node\'s bucket; take them from the Backup tab.' : 'Add a SeaweedFS node to the stack first.'}>
            <select className={inputCls} value={v.seaweedfsNodeId || ''} onChange={(e) => patch({ seaweedfsNodeId: e.target.value })}>
              <option value="">select a SeaweedFS node…</option>
              {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
            </select>
          </Field>
          {!!v.seaweedfsNodeId && (
            <SeaweedBucketField nodes={nodes} nodeId={v.seaweedfsNodeId} value={v.seaweedfsBucket} deployed={false}
              onChange={(b) => patch({ seaweedfsBucket: b })} />
          )}
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={!!v.xbPitr} onChange={(e) => patch({ xbPitr: e.target.checked })} />
            <span>Ship binary logs for point-in-time restore</span><Help text={HELP.xbPitr} />
          </label>
        </>
      )}
    </>
  )
}

// enabling this configures pbm-agent + the S3 store on the selected SeaweedFS node.
function PBMOptions({ f, nodes, patchFrame, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const seaweedNodes = nodes.filter((n) => n.type === 'seaweedfs')
  return (
    <>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.enablePBM} disabled={deployed} onChange={(e) => patchFrame(f.id, { enablePBM: e.target.checked })} />
        <span>Enable backups with Percona Backup for MongoDB (PBM)</span><Help text={HELP.seaweedfsBackup} />
      </label>
      {f.enablePBM && (
        <Field label="SeaweedFS node (S3 backup storage)" help={HELP.seaweedfsBackup} hint={seaweedNodes.length ? 'pbm-agent runs on every member; backups land in this node\'s S3 bucket.' : 'Add a SeaweedFS node to the stack first.'}>
          <select className={`${inputCls} ${lock}`} value={f.seaweedfsNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { seaweedfsNodeId: e.target.value })}>
            <option value="">select a SeaweedFS node…</option>
            {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
          </select>
        </Field>
      )}
      {!!f.seaweedfsNodeId && (
        <SeaweedBucketField nodes={nodes} nodeId={f.seaweedfsNodeId} value={f.seaweedfsBucket} deployed={deployed}
          onChange={(v) => patchFrame(f.id, { seaweedfsBucket: v })} />
      )}
    </>
  )
}

// K3DClusterSyncOption has the PSMDB operator run Percona ClusterSync for MongoDB into this
// cluster from another MongoDB cluster on the canvas (app/k3dclustersync.go). The operator's own
// rules are checked here as you pick, as k3dClusterSyncIssues checks them on validate: matching
// topology, and the same major as the cluster operator 1.23.x deploys (8.0).
function K3DClusterSyncOption({ f, frames, patchFrame, deployed }) {
  const sources = frames.filter((x) => x.type === 'psmrs' || x.type === 'psmdb')
  const src = sources.find((x) => x.id === f.k3dClusterSyncSource)
  const problem = !src ? '' :
    (src.type === 'psmdb') !== !!f.k3dSharding ? `the operator syncs ${f.k3dSharding ? 'a sharded cluster only from a sharded source' : 'a replica set only from a replica set'}` :
      f.k3dVectorSearch ? 'vector search runs PSMDB 8.3, which PCSM does not support' :
        (src.psmdbMajor || '8.0') !== '8.0' ? `this cluster runs PSMDB 8.0 and the operator syncs only from the same major — ${src.label} is ${src.psmdbMajor}` : ''
  return (
    <div className={`space-y-2 rounded-lg border border-dashed p-2 ${deployed ? 'opacity-70' : ''}`}>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" disabled={deployed} checked={!!f.k3dClusterSync}
          onChange={(e) => patchFrame(f.id, { k3dClusterSync: e.target.checked, ...(e.target.checked && !f.k3dClusterSyncSource && sources[0] ? { k3dClusterSyncSource: sources[0].id } : {}) })} />
        <span>
          ClusterSync from another cluster <Help text={HELP.k3dClusterSync} />
          <span className="block text-xs text-muted">
            A <span className="font-mono">PerconaServerMongoDBClusterSync</span>: the operator runs Percona ClusterSync for MongoDB beside this
            cluster and copies a source cluster into it, then keeps it in step until you finalize.
          </span>
        </span>
      </label>
      {f.k3dClusterSync && (sources.length === 0
        ? <p className="text-xs text-muted">Add a PS MongoDB replica set{f.k3dSharding ? ' or sharded cluster' : ''} to the canvas to sync from.</p>
        : (
          <>
            <Field label="Source">
              <select className={inputCls} value={f.k3dClusterSyncSource || ''} disabled={deployed}
                onChange={(e) => patchFrame(f.id, { k3dClusterSyncSource: e.target.value })}>
                <option value="">— select —</option>
                {sources.map((x) => (
                  <option key={x.id} value={x.id}>{x.label} · {x.psmdbMajor || 'latest'} · {x.type === 'psmdb' ? 'sharded' : 'replica set'}</option>
                ))}
              </select>
            </Field>
            {problem
              ? <p className="text-xs text-danger">{problem}.</p>
              : src && <p className="text-xs text-muted">Starts once this cluster is ready; DBCanvas creates a <span className="font-mono">pcsm-source</span> account on {src.label} and the credentials Secret.</p>}
          </>
        ))}
    </div>
  )
}

// VectorSearchOption turns on Percona Search for MongoDB (mongot) for a replica-set or
// sharded frame. Ticking it moves the frame to the 8.3 series when the image offers it,
// because nothing older can talk to mongot — the backend refuses the design otherwise
// (mongoSearchIssues), but a checkbox that fixes its own precondition is kinder than an
// error at Validate.
const SEARCH_OS = new Set(['oraclelinux/8', 'oraclelinux/9', 'ubuntu/22.04', 'ubuntu/24.04', 'debian/12'])
function VectorSearchOption({ f, majors, patchFrame, deployed }) {
  const lock = deployed ? 'opacity-70' : ''
  const has83 = majors.includes('8.3')
  const oldMajor = !!f.psmdbMajor && cmpDottedVersions(f.psmdbMajor, '8.3') < 0
  const osOK = SEARCH_OS.has(`${f.os}/${f.osVersion}`)
  return (
    <div className="space-y-1">
      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={!!f.vectorSearch} disabled={deployed}
          onChange={(e) => {
            const on = e.target.checked
            const p = { vectorSearch: on }
            if (on && oldMajor && has83) { p.psmdbMajor = '8.3'; p.psmdbVersion = '' }
            patchFrame(f.id, p)
          }} />
        <span>Vector search (Percona Search for MongoDB · mongot)</span><Help text={HELP.vectorSearch} />
      </label>
      {!!f.vectorSearch && (
        <div className="space-y-1 pl-6 text-xs text-muted">
          <p>
            {f.type === 'psmdb'
              ? <>One <span className="font-mono">mongot</span> per shard, on each shard&rsquo;s first member; mongos points at shard 0&rsquo;s.</>
              : <>One <span className="font-mono">mongot</span> on the first member; every member&rsquo;s mongod points at it.</>}{' '}
            Enables <span className="font-mono">$vectorSearch</span> and <span className="font-mono">$search</span>. Tech preview.
          </p>
          {oldMajor && <p className="text-danger">Needs PS MongoDB 8.3 or later{has83 ? ' — choose 8.3 above.' : ' — this image offers no 8.3 packages; run `dbcanvas versions update`.'}</p>}
          {!osOK && <p className="text-danger">Vector search needs Oracle Linux 8/9 or Ubuntu 22.04/24.04.</p>}
        </div>
      )}
    </div>
  )
}

// MCACredentialsOption adds the two MClusterAdmin accounts to a MongoDB. Shared by
// all three shapes — the standalone node, the replica set and the sharded cluster —
// because it is the same pair in the same place each time: on the standalone, on the
// replica-set primary, or on the sharded cluster's config replica set, which is
// where its cluster-wide users live.
//
// Takes a value and an onChange rather than a node or a frame, because the three
// callers patch two different things.
//
// The roles are MClusterAdmin's own least-privilege sets, not ours — see mcaRolesJS
// in app/mongodb.go, where they are listed with the panel feature each exists for.
// The passwords are not here either: they belong to the panel node, so a stack with
// three MongoDBs does not end up with three passwords for the same account.
function MCACredentialsOption({ value, onChange, deployed }) {
  return (
    <div className="space-y-1">
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!value} disabled={deployed}
          onChange={(e) => onChange(e.target.checked)} />
        <span>Add MClusterAdmin credentials</span><Help text={HELP.mcaCredentials} />
      </label>
      {!!value && (
        <p className="text-xs text-muted">
          Creates <span className="font-mono">madmin</span> (full administration) and{' '}
          <span className="font-mono">madmin-ro</span> (read-only) with SCRAM-SHA-256, and enables
          that mechanism on this server. Passwords come from the MClusterAdmin node.
        </p>
      )}
    </div>
  )
}

// CommunityNote says, in a form, which options a community build (MDB, PGDG) does not
// offer and why — in place of the controls, so the absence is explained rather than
// silent. lib/distribution.js; app/distribution.go refuses the same options.
function CommunityNote({ what, why }) {
  return (
    <p className="rounded-md border border-dashed px-2.5 py-1.5 text-xs text-muted">
      {what}: not offered here — {why}.
    </p>
  )
}

// MongoDBFrameForm edits a PSMDB Sharded Cluster frame: catalog-driven
// OS/version/arch + PS MongoDB major/minor, admin (root) password, PMM/proxy/cert.
// The 13-node sharded topology is fixed — there are no replication options.
function MongoDBFrameForm({ frame: f, nodes, patchFrame, deleteFrame, rebuildCluster, deployed }) {
  const [cat, setCat] = useState(null)
  const dist = f.distribution || ''
  useEffect(() => {
    let alive = true
    stackApi.psmdbCatalog(dist, f.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [dist, f.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.psmdbMajor]) || []

  // Cascade-normalize the selection when a higher-level field changes (same logic
  // as PXCFrameForm), so major/minor never go stale for the chosen image.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(f.osVersion) ? f.osVersion : (osVersions[0] ?? f.osVersion)
    if (osVer !== f.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === f.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(f.psmdbMajor) ? f.psmdbMajor : (majorList[0] ?? f.psmdbMajor)
    if (major !== f.psmdbMajor) patch.psmdbMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (f.psmdbVersion && !minorList.includes(f.psmdbVersion)) patch.psmdbVersion = ''
    if (Object.keys(patch).length) patchFrame(f.id, patch)
  }, [imgs, f.id, f.os, f.osVersion, f.psmdbMajor, f.psmdbVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const total = nodes.filter((n) => n.frameId === f.id).length

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isMDB(f) ? 'MDB Sharded Cluster' : 'PSMDB Sharded Cluster'}</span>
        <Badge tone="primary">{total} node{total === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <Field label="Setup" help={HELP.psmdbSetup} hint={deployed ? 'Locked.' : 'Standard is HA; minimum is the smallest working sharded cluster.'}>
        <select className={`${inputCls} ${lock}`} value={f.psmdbSetup || 'standard'} disabled={deployed}
          onChange={(e) => rebuildCluster?.(f.id, e.target.value)}>
          <option value="standard">standard — 3 shards × 3-node RS + 3-node config RS (13 nodes)</option>
          <option value="minimum">minimum — 3 single-node shards + 1 config server (5 nodes)</option>
        </select>
      </Field>

      <div className="rounded-lg border border-dashed px-2.5 py-1.5 text-xs text-muted">
        {(f.psmdbSetup || 'standard') === 'minimum'
          ? '3 single-node shards + 1 config server + 1 mongos router. Nodes can\'t be added or removed.'
          : '3 shards × 3-node replica set (9 mongod) + 3-node config-server replica set + 1 mongos router. Nodes can\'t be added or removed.'}
      </div>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label={`${mongoShort(dist)} major`} help={HELP.major(mongoShort(dist))}>
          <select className={`${inputCls} ${lock}`} value={f.psmdbMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { psmdbMajor: e.target.value, psmdbVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label={`${mongoShort(dist)} minor version`} help={HELP.minor(mongoShort(dist))} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.psmdbVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { psmdbVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each node with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <PBMOptions f={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} />

      {isMDB(f)
        ? <CommunityNote what="Vector search" why="it runs Percona's mongot, which needs PSMDB 8.3" />
        : <VectorSearchOption f={f} majors={majors} patchFrame={patchFrame} deployed={deployed} />}

      <MCACredentialsOption value={f.mcaCredentials} deployed={deployed}
        onChange={(v) => patchFrame(f.id, { mcaCredentials: v })} />
      <BigHoleOption value={f.bigHole} deployed={deployed} where="every mongod member (not mongos)"
        onChange={(v) => patchFrame(f.id, { bigHole: v })} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (TLS on)</span><Help text={HELP.mongoTLS} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      <p className="text-xs text-muted">Apps connect through the mongos router; enable host-port export on the mongos node to reach it from the host.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// MongoDBMemberForm edits a PS MongoDB member: read-only role/shard (the topology
// is fixed); only the mongos router can export its 27017 port to the host.
function MongoDBMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  const roleText = n.role === 'mongos' ? 'mongos router' : n.role === 'config' ? 'config server' : `shard ${n.shard} member`
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <Field label="Role" help={HELP.role}><input className={`${inputCls} opacity-70`} value={roleText} readOnly /></Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      {n.role === 'mongos' ? (
        <>
          <p className="text-xs text-muted">The mongos router is the cluster entry point; export 27017 so apps connect from the host.</p>
          <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
            <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
            <span>Export mongos port to the host (27017)</span><Help text={HELP.exportPort} />
          </label>
          {n.exportEnabled && (
            <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
              <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
                onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
            </Field>
          )}
        </>
      ) : (
        <p className="text-xs text-muted">Shard and config-server members are internal to the cluster — connect through the mongos router.</p>
      )}
    </div>
  )
}

// MongoCatalogFields renders the shared catalog-driven OS/version/arch + PS MongoDB
// major/minor selects used by both the PSMDB RS frame form (patch=patchFrame, obj=frame)
// and the standalone PSMDB node form (patch=patchNode, obj=node). `patch(id, {...})`
// applies the change. Cascade-normalizes invalid dependent selects like PXCFrameForm.
function useMongoCatalog(obj, deployed, patch) {
  const [cat, setCat] = useState(null)
  const dist = obj.distribution || ''
  useEffect(() => {
    let alive = true
    stackApi.psmdbCatalog(dist, obj.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [dist, obj.arch])
  const imgs = cat || []
  const osVersions = [...new Set(imgs.filter((i) => i.os === obj.os).map((i) => i.osVersion))]
  useEffect(() => {
    if (deployed || !imgs.length) return
    const p = {}
    const osVer = osVersions.includes(obj.osVersion) ? obj.osVersion : (osVersions[0] ?? obj.osVersion)
    if (osVer !== obj.osVersion) p.osVersion = osVer
    const e2 = imgs.find((i) => i.os === obj.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(obj.psmdbMajor) ? obj.psmdbMajor : (majorList[0] ?? obj.psmdbMajor)
    if (major !== obj.psmdbMajor) p.psmdbMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (obj.psmdbVersion && !minorList.includes(obj.psmdbVersion)) p.psmdbVersion = ''
    if (Object.keys(p).length) patch(obj.id, p)
  }, [imgs, obj.id, obj.os, obj.osVersion, obj.psmdbMajor, obj.psmdbVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps
  return imgs
}

function MongoCatalogFields({ obj, imgs, deployed, patch }) {
  const lock = deployed ? 'opacity-70' : ''
  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === obj.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === obj.os && i.osVersion === obj.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[obj.psmdbMajor]) || []
  return (
    <>
      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={obj.os} disabled={deployed} onChange={(e) => patch(obj.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={obj.osVersion} disabled={deployed} onChange={(e) => patch(obj.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label={`${mongoShort(obj.distribution)} major`} help={HELP.major(mongoShort(obj.distribution))}>
          <select className={`${inputCls} ${lock}`} value={obj.psmdbMajor} disabled={deployed} onChange={(e) => patch(obj.id, { psmdbMajor: e.target.value, psmdbVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>
      <Field label={`${mongoShort(obj.distribution)} minor version`} help={HELP.minor(mongoShort(obj.distribution))} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={obj.psmdbVersion} disabled={deployed} onChange={(e) => patch(obj.id, { psmdbVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>
    </>
  )
}

// PSMRSFrameForm edits a PS MongoDB replica-set frame: catalog OS/version/arch + PS
// MongoDB major/minor, admin password, PMM/proxy/cert. Members are resizable 1–9.
function PSMRSFrameForm({ frame: f, nodes, patchFrame, deleteFrame, deployed }) {
  const imgs = useMongoCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const members = nodes.filter((n) => n.frameId === f.id).length
  const catEntry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = catEntry ? Object.keys(catEntry.versions || {}).filter((m) => (catEntry.versions[m] || []).length) : []
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isMDB(f) ? 'MDB Replica Set' : 'PSMDB RS'}</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Replica-set name" help={HELP.clusterName} hint="Becomes the replica-set name; must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <MongoCatalogFields obj={f} imgs={imgs} deployed={deployed} patch={patchFrame} />

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <PBMOptions f={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} />

      {isMDB(f)
        ? <CommunityNote what="Vector search" why="it runs Percona's mongot, which needs PSMDB 8.3" />
        : <VectorSearchOption f={f} majors={majors} patchFrame={patchFrame} deployed={deployed} />}

      <MCACredentialsOption value={f.mcaCredentials} deployed={deployed}
        onChange={(v) => patchFrame(f.id, { mcaCredentials: v })} />
      <BigHoleOption value={f.bigHole} deployed={deployed} where="every mongod member (not mongos)"
        onChange={(v) => patchFrame(f.id, { bigHole: v })} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (TLS on)</span><Help text={HELP.mongoTLS} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      {(members < 3 || members % 2 === 0) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {members < 3 && <div>At least 3 members are recommended for election quorum ({members} now).</div>}
          {members % 2 === 0 && <div>An odd number of members keeps quorum on a split network ({members} now).</div>}
        </div>
      )}
      <p className="text-xs text-muted">Use the +/− buttons on the frame to resize the replica set (1–9 members).</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete replica set
      </Button>
    </div>
  )
}

// PSMRSMemberForm edits a PS MongoDB replica-set member: only host-port export
// (OS/version come from the frame; the replica set auto-elects the primary).
function PSMRSMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Replica set" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <p className="text-xs text-muted">The replica set auto-elects the primary; secondaries serve reads.</p>
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export mongod port to the host (27017)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// usePPGCatalog loads the Percona PostgreSQL catalog and cascade-normalizes a
// frame's OS/version/arch + PG major/minor selects (same shape as useMongoCatalog).
function usePPGCatalog(obj, deployed, patch, fetchCat = stackApi.ppgCatalog) {
  const [cat, setCat] = useState(null)
  // A PGDG node or frame reads PGDG's catalogue (lib/distribution.js).
  const dist = obj.distribution || ''
  useEffect(() => {
    let alive = true
    fetchCat(dist, obj.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [dist, obj.arch])
  const imgs = cat || []
  const osVersions = [...new Set(imgs.filter((i) => i.os === obj.os).map((i) => i.osVersion))]
  useEffect(() => {
    if (deployed || !imgs.length) return
    const p = {}
    const osVer = osVersions.includes(obj.osVersion) ? obj.osVersion : (osVersions[0] ?? obj.osVersion)
    if (osVer !== obj.osVersion) p.osVersion = osVer
    const e2 = imgs.find((i) => i.os === obj.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(obj.pgMajor) ? obj.pgMajor : (majorList[0] ?? obj.pgMajor)
    if (major !== obj.pgMajor) p.pgMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (obj.pgVersion && !minorList.includes(obj.pgVersion)) p.pgVersion = ''
    if (Object.keys(p).length) patch(obj.id, p)
  }, [imgs, obj.id, obj.os, obj.osVersion, obj.pgMajor, obj.pgVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps
  return imgs
}

// useValkeyCatalog is usePPGCatalog's cascade-normalization shape, but keyed on
// valkeyMajor/valkeyVersion (Valkey's own field names) instead of pgMajor/pgVersion,
// backed by the Valkey package catalog (/api/catalog/valkey). Shared by ValkeyForm
// (a node) and ValkeyClusterFrameForm (a frame).
function useValkeyCatalog(obj, deployed, patch) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.valkeyCatalog(obj.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [obj.arch])
  const imgs = cat || []
  const osVersions = [...new Set(imgs.filter((i) => i.os === obj.os).map((i) => i.osVersion))]
  useEffect(() => {
    if (deployed || !imgs.length) return
    const p = {}
    const osVer = osVersions.includes(obj.osVersion) ? obj.osVersion : (osVersions[0] ?? obj.osVersion)
    if (osVer !== obj.osVersion) p.osVersion = osVer
    const e2 = imgs.find((i) => i.os === obj.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(obj.valkeyMajor) ? obj.valkeyMajor : (majorList[0] ?? obj.valkeyMajor)
    if (major !== obj.valkeyMajor) p.valkeyMajor = major
    const minorList = (e2?.versions?.[major]) || []
    if (obj.valkeyVersion && !minorList.includes(obj.valkeyVersion)) p.valkeyVersion = ''
    if (Object.keys(p).length) patch(obj.id, p)
  }, [imgs, obj.id, obj.os, obj.osVersion, obj.valkeyMajor, obj.valkeyVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps
  return imgs
}

// useSpockCatalog is usePPGCatalog backed by the Spock (source-built) catalog
// (/api/catalog/spock) instead of the Percona PostgreSQL *package* catalog. Spock
// compiles PostgreSQL from source, so its available majors/minors and OS/platforms
// differ from PPG packages (e.g. it is offered on Oracle Linux 8, which has no PPG
// packages). Same cascade-normalization shape.
// spockCatalogFor has ppgCatalog's shape (distribution, arch); Spock has no distribution.
const spockCatalogFor = (_dist, arch) => stackApi.spockCatalog(arch)

function useSpockCatalog(obj, deployed, patch) {
  return usePPGCatalog(obj, deployed, patch, spockCatalogFor)
}

// PatroniFrameForm edits a Patroni PostgreSQL cluster frame: catalog OS/version/arch
// + PG major/minor, superuser password, optional pgBackRest → SeaweedFS S3 backup,
// PMM/proxy/cert. Members are resizable 3–7 (etcd quorum; odd recommended).
// PG_HBA_PW are the password-ish methods, of which a node offers exactly one: a
// plain `host` rule matches every connection, SSL or not, so a second one below the
// first could never be reached. Certificate authentication is the one that composes
// with them, because `hostssl` narrows the match to TLS connections.
const PG_HBA_PW = [
  { id: 'scram-sha-256', label: 'scram-sha-256 — the default, and what every client here expects' },
  { id: 'md5', label: 'md5 — the superseded scheme, for demonstrating the upgrade' },
  { id: 'trust', label: 'trust — no credential at all (lab only)' },
  { id: '', label: 'none — certificate only, nothing else gets in' },
]

// pgHbaParse/pgHbaCompose mirror pgHostAuthMethods and pgHostAuthLines in app/pg.go.
// The form offers the combinations that are reachable; the server parses whatever a
// hand-edited design or the CLI puts there, and pgHostAuthIssues reports the rest.
const pgHbaParse = (spec) => {
  const list = String(spec || 'scram-sha-256').split(',').map((m) => m.trim().toLowerCase()).filter(Boolean)
  return { cert: list.includes('cert'), pw: list.find((m) => m !== 'cert') ?? '' }
}
const pgHbaCompose = ({ cert, pw }) => [...(cert ? ['cert'] : []), ...(pw ? [pw] : [])].join(',') || 'scram-sha-256'
const pgHbaLines = (spec) => pgHbaParse(spec) && String(spec || 'scram-sha-256').split(',')
  .map((m) => m.trim().toLowerCase()).filter(Boolean)
  .map((m) => (m === 'cert' ? 'hostssl all all 0.0.0.0/0 cert' : `host    all all 0.0.0.0/0 ${m}`))

// PGHostAuthFields edits how remote clients authenticate, for a standalone
// PostgreSQL node or any of the three PostgreSQL cluster frames — one control,
// because pg_hba is the same file behind all four.
//
// It shows the rules it will write, in order, because the order is the whole
// subtlety: pg_hba is first-match-wins and does not fall through on failure, so
// `hostssl … cert` has to come above the password rule to be reachable, and a client
// that arrives over TLS is then required to present a certificate.
export function PGHostAuthFields({ obj, patch, deployed, tls }) {
  const cur = pgHbaParse(obj.pgHostAuth)
  const lock = deployed ? 'opacity-70' : ''
  const set = (next) => patch(obj.id, { pgHostAuth: pgHbaCompose({ ...cur, ...next }) })
  const lines = pgHbaLines(pgHbaCompose(cur))
  return (
    <details className="col-span-2 rounded-lg border border-border/60 p-2 text-xs" open={cur.cert || cur.pw !== 'scram-sha-256'}>
      <summary className="cursor-pointer text-muted hover:text-fg">
        Client authentication (pg_hba)
        {cur.cert && <span className="ml-2 text-primary">● certificate</span>}
      </summary>
      <div className="mt-2 space-y-2">
        <Field label="Password method" help={HELP.pgHostAuthPw} hint="The rule for clients that do not present a certificate. One only — a plain host rule matches everything below it.">
          <select className={`${inputCls} ${lock}`} value={cur.pw} disabled={deployed}
            onChange={(e) => set({ pw: e.target.value })}>
            {PG_HBA_PW.filter((m) => m.id !== '' || cur.cert).map((m) => (
              <option key={m.id || 'none'} value={m.id}>{m.label}</option>
            ))}
          </select>
        </Field>
        <label className={`flex items-start gap-2 text-sm ${deployed || !tls ? 'opacity-70' : ''}`}>
          <input type="checkbox" className="mt-0.5" checked={cur.cert} disabled={deployed || !tls}
            onChange={(e) => set({ cert: e.target.checked, pw: e.target.checked ? cur.pw : (cur.pw || 'scram-sha-256') })} />
          <span>
            Also accept client certificates<Help text={HELP.pgHostAuthCert} />
            <span className="block text-[11px] leading-snug text-muted">
              {tls
                ? 'Adds a hostssl rule above the password one, so a client arriving over TLS is authenticated by its certificate — whose CN must be the role name — and one arriving without falls through to the password rule.'
                : 'Needs a certificate to verify against. Tick “Generate certificate from Intranet CA” first.'}
            </span>
          </span>
        </label>
        <div>
          <div className="mb-1 text-[11px] text-muted">Written to pg_hba.conf, in this order:</div>
          <pre className="overflow-x-auto rounded-lg bg-surface2 px-2.5 py-1.5 font-mono text-[11px] leading-relaxed text-fg">{lines.join('\n')}</pre>
        </div>
        {cur.cert && cur.pw === 'trust' && (
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-[11px] text-warning">
            A client that skips TLS gets in with no credential at all, which makes the certificate rule above it
            decorative.
          </div>
        )}
      </div>
    </details>
  )
}

// PGQuerySourceField picks the statement-statistics extension PMM Query Analytics
// reads, for a standalone PostgreSQL node or a Patroni frame — a PMM option, so it
// only appears once a PMM node is selected (the server ignores it without one).
// Mirrors pgQuerySourceFor in app/pgquerysource.go.
export function PGQuerySourceField({ obj, patch, deployed }) {
  // PGDG: pg_stat_statements is the one on offer, as for repmgr (pg_stat_monitor is Percona's).
  if (isPGDG(obj)) return <PGStatStatementsOption obj={obj} patch={patch} deployed={deployed} />
  if (!obj.pmmNodeId) return null
  const lock = deployed ? 'opacity-70' : ''
  return (
    <Field label="Query Analytics extension" help={HELP.pgQuerySource}
      hint={obj.pgQuerySource === 'pgstatmonitor'
        ? 'Installs Percona\'s pg_stat_monitor package, preloads it after pg_stat_statements, and registers with --query-source=pgstatmonitor.'
        : obj.pgQuerySource === 'pgstatements'
          ? 'Preloads pg_stat_statements and registers with --query-source=pgstatements.'
          : 'Without one, PMM shows metrics but Query Analytics stays empty.'}>
      <select className={`${inputCls} ${lock}`} value={obj.pgQuerySource || ''} disabled={deployed}
        onChange={(e) => patch(obj.id, { pgQuerySource: e.target.value })}>
        <option value="">none</option>
        <option value="pgstatements">pg_stat_statements</option>
        <option value="pgstatmonitor">pg_stat_monitor</option>
      </select>
    </Field>
  )
}

// PGStatStatementsOption turns pg_stat_statements on for a repmgr or Spock frame —
// neither runs Percona's packages, so pg_stat_monitor is not on offer, and it is
// useful without PMM, so it is not tied to the PMM picker.
export function PGStatStatementsOption({ obj, patch, deployed }) {
  return (
    <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
      <input type="checkbox" checked={obj.pgQuerySource === 'pgstatements'} disabled={deployed}
        onChange={(e) => patch(obj.id, { pgQuerySource: e.target.checked ? 'pgstatements' : '' })} />
      <span>Enable pg_stat_statements{obj.pmmNodeId ? ' (PMM Query Analytics)' : ''}</span><Help text={HELP.pgStatStatements} />
    </label>
  )
}

// PGVectorOption installs pgvector on every member of a standalone PostgreSQL node or a
// Patroni / repmgr / Spock frame and creates the extension in postgres and template1.
// Not tied to PMM or to a Percona build: each shape installs it from wherever its own
// PostgreSQL came from (see app/pgvector.go).
export function PGVectorOption({ obj, patch, deployed }) {
  return (
    <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
      <input type="checkbox" checked={!!obj.pgVector} disabled={deployed}
        onChange={(e) => patch(obj.id, { pgVector: e.target.checked })} />
      <span>pgvector (vector similarity search)</span><Help text={HELP.pgVector} />
    </label>
  )
}

// PGSecurityOptions is pgAudit + set_user, Percona's audit pair, for the two shapes that run
// Percona's packages (standalone and Patroni). Each checkbox greys out where the PPG component
// table says the package does not exist for this major/OS (see lib/ppgComponents.js), with the
// reason under it — the same words validation would use.
export function PGSecurityOptions({ obj, patch, deployed }) {
  if (isPGDG(obj)) return <CommunityNote what="pgAudit and set_user" why="they are installed from Percona's repository" />
  return <PGSecurityOptionsPercona obj={obj} patch={patch} deployed={deployed} />
}

function PGSecurityOptionsPercona({ obj, patch, deployed }) {
  const comps = usePPGComponents()
  const audit = ppgAvailable(comps, 'pgaudit', obj)
  const setUser = ppgAvailable(comps, 'set_user', obj)
  const row = (key, on, avail, label, help) => (
    <>
      <label className={`flex items-center gap-2 text-sm ${deployed || !avail.ok ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!on} disabled={deployed || (!avail.ok && !on)}
          onChange={(e) => patch(obj.id, { [key]: e.target.checked })} />
        <span>{label}</span><Help text={help} />
      </label>
      {!avail.ok && <p className={`text-xs ${on ? 'text-danger' : 'text-muted'}`}>{avail.why}.</p>}
    </>
  )
  return (
    <div className="space-y-2">
      {row('pgAudit', obj.pgAudit, audit, 'pgAudit (statement audit log)', HELP.pgAudit)}
      {obj.pgAudit && (
        <Field label="Log classes" hint="pgaudit.log — e.g. ddl,role · write,ddl · all,-misc">
          <input className={`${inputCls} font-mono ${deployed ? 'opacity-70' : ''}`} disabled={deployed}
            placeholder="ddl,role" value={obj.pgAuditLog || ''}
            onChange={(e) => patch(obj.id, { pgAuditLog: e.target.value })} />
        </Field>
      )}
      {row('pgSetUser', obj.pgSetUser, setUser, 'set_user (audited privilege escalation)', HELP.pgSetUser)}
    </div>
  )
}

// PGBenchOption is the sample data for a PostgreSQL node or Patroni cluster: `pgbench -i -s N`
// into a database called pgbench at deploy (app/pgbenchdata.go). 0 is none.
export function PGBenchOption({ obj, patch, deployed }) {
  const scale = obj.pgbenchScale || 0
  return (
    <Field label="pgbench data (scale)" help={HELP.pgBenchScale}
      hint={scale > 0 ? `${(scale * 100000).toLocaleString()} accounts, about ${scale * 16 >= 1000 ? `${(scale * 16 / 1000).toFixed(1)} GB` : `${scale * 16} MB`} — in database pgbench` : '0 = none'}>
      <input type="number" min="0" max="1000" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} disabled={deployed}
        value={scale} onChange={(e) => patch(obj.id, { pgbenchScale: Math.max(0, Math.min(1000, Number(e.target.value) || 0)) })} />
    </Field>
  )
}

function PatroniFrameForm({ frame: f, nodes, frameNodes, patchFrame, deleteFrame, deployed, standbyOf, standbys = [] }) {
  const imgs = usePPGCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const seaweedNodes = nodes.filter((n) => n.type === 'seaweedfs')
  const members = frameNodes.length

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.pgMajor]) || []

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isPGDG(f) ? 'Patroni Cluster (PGDG)' : 'Patroni Cluster'}</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      {(standbyOf || standbys.length > 0) && (
        <div className="rounded-lg border border-primary/30 bg-primary/5 px-2.5 py-1.5 text-xs">
          {standbyOf && (
            <p>Standby cluster of <span className="font-semibold">{standbyOf.label}</span>: read-only, following it. Its PostgreSQL
              major and build must match, and it takes no pgBackRest backups of its own.</p>
          )}
          {standbys.length > 0 && (
            <p>Source of the standby cluster{standbys.length === 1 ? '' : 's'} <span className="font-semibold">{standbys.map((x) => x.label).join(', ')}</span>.</p>
          )}
        </div>
      )}

      <Field label="Cluster name" help={HELP.clusterName} hint="Becomes the Patroni scope + pgBackRest stanza; must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')}>
          <select className={`${inputCls} ${lock}`} value={f.pgMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgMajor: e.target.value, pgVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>
      <Field label="PostgreSQL minor version" help={HELP.minor('PostgreSQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.pgVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.usePgBackRest} disabled={deployed} onChange={(e) => patchFrame(f.id, { usePgBackRest: e.target.checked })} />
        <span>Use pgBackRest (SeaweedFS S3) for cloning + backup</span><Help text={HELP.seaweedfsBackup} />
      </label>
      {f.usePgBackRest && (
        <Field label="SeaweedFS node (S3 repository)" help={HELP.seaweedfsBackup} hint={seaweedNodes.length ? 'WAL archive + initial full backup land here; replicas clone via pgBackRest. The node must have S3 TLS enabled (pgBackRest needs HTTPS).' : 'Add a SeaweedFS node (with S3 TLS enabled) to the stack first.'}>
          <select className={`${inputCls} ${lock}`} value={f.seaweedfsNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { seaweedfsNodeId: e.target.value })}>
            <option value="">select a SeaweedFS node…</option>
            {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}{s.tls ? '' : ' — needs S3 TLS'}</option>)}
          </select>
        </Field>
      )}
      {!!f.seaweedfsNodeId && (
        <SeaweedBucketField nodes={nodes} nodeId={f.seaweedfsNodeId} value={f.seaweedfsBucket} deployed={deployed}
          onChange={(v) => patchFrame(f.id, { seaweedfsBucket: v })} />
      )}

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member's PostgreSQL with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      <PGQuerySourceField obj={f} patch={patchFrame} deployed={deployed} />
      <PGVectorOption obj={f} patch={patchFrame} deployed={deployed} />
      <PGSecurityOptions obj={f} patch={patchFrame} deployed={deployed} />
      <PGBenchOption obj={f} patch={patchFrame} deployed={deployed} />
      {isPGDG(f)
        ? <CommunityNote what="pg_tde encryption" why="it needs Percona's server" />
        : <PatroniVaultFields frame={f} nodes={nodes} patchFrame={patchFrame} deployed={deployed} />}

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (PostgreSQL TLS)</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <PGHostAuthFields obj={f} patch={patchFrame} deployed={deployed} tls={!!f.generateCert} />

      {(members < 3 || members > 7 || members % 2 === 0) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {members < 3 && <div>At least 3 members are required for etcd quorum ({members} now).</div>}
          {members > 7 && <div>At most 7 members are allowed ({members} now).</div>}
          {members % 2 === 0 && members >= 3 && members <= 7 && <div>An odd number of members keeps etcd quorum on a split network ({members} now).</div>}
        </div>
      )}
      <p className="text-xs text-muted">Each member runs PostgreSQL + Patroni + an etcd member. Use the +/− buttons on the frame to resize (3–7 members). Link an HAProxy node to route writes → leader and reads → replicas.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// PatroniMemberForm edits a Patroni cluster member: only host-port export of 5432
// (OS/version come from the frame; Patroni auto-elects the leader).
function PatroniMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <p className="text-xs text-muted">Runs PostgreSQL + Patroni + an etcd member. Patroni auto-elects the leader; replicas stream from it.</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export PostgreSQL port to the host (5432)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// RepmgrFrameForm edits a repmgr PostgreSQL cluster frame: catalog OS/version/arch +
// PG major/minor, superuser password, optional Barman cloud → SeaweedFS S3 backup,
// PMM/proxy/cert. Members are resizable 3–7.
function RepmgrFrameForm({ frame: f, nodes, frameNodes, patchFrame, deleteFrame, deployed }) {
  const imgs = usePPGCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const seaweedNodes = nodes.filter((n) => n.type === 'seaweedfs')
  const members = frameNodes.length

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = repmgrMajors(entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : [])
  const minors = (entry?.versions?.[f.pgMajor]) || []

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">repmgr Cluster</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Becomes the Barman server name; must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')}>
          <select className={`${inputCls} ${lock}`} value={f.pgMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgMajor: e.target.value, pgVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>
      <Field label="PostgreSQL minor version" help={HELP.minor('PostgreSQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.pgVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      {/* One engine, not two checkboxes: PostgreSQL has a single archive_command, so the two
          are genuinely exclusive and a select says so better than a pair that can both be on. */}
      <Field label="Backups" help={HELP.repmgrBackupEngine}
        hint="WAL archiving plus base backups to a SeaweedFS S3 node. pgBackRest is what the standalone and Patroni clusters use; barman-cloud is the alternative, and the only one that works over plain HTTP.">
        <select className={`${inputCls} ${lock}`} disabled={deployed}
          value={f.usePgBackRest ? 'pgbackrest' : (f.useBarman ? 'barman' : 'none')}
          onChange={(e) => patchFrame(f.id, {
            usePgBackRest: e.target.value === 'pgbackrest',
            useBarman: e.target.value === 'barman',
            seaweedfsNodeId: e.target.value === 'none' ? '' : f.seaweedfsNodeId,
          })}>
          <option value="none">none</option>
          <option value="pgbackrest">pgBackRest — needs S3 TLS</option>
          <option value="barman">Barman cloud — works over HTTP</option>
        </select>
      </Field>
      {(f.useBarman || f.usePgBackRest) && (
        <Field label="SeaweedFS node (S3 backup storage)" help={HELP.seaweedfsBackup}
          hint={seaweedNodes.length
            ? (f.usePgBackRest
              ? 'WAL archive + base backups land here via pgBackRest. Its S3 client is HTTPS-only, so this node needs S3 TLS on.'
              : 'WAL archive + base backups land here via barman-cloud (works over HTTP or HTTPS).')
            : 'Add a SeaweedFS node to the stack first.'}>
          <select className={`${inputCls} ${lock}`} value={f.seaweedfsNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { seaweedfsNodeId: e.target.value })}>
            <option value="">select a SeaweedFS node…</option>
            {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
          </select>
        </Field>
      )}
      {!!f.seaweedfsNodeId && (
        <SeaweedBucketField nodes={nodes} nodeId={f.seaweedfsNodeId} value={f.seaweedfsBucket} deployed={deployed}
          onChange={(v) => patchFrame(f.id, { seaweedfsBucket: v })} />
      )}

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member's PostgreSQL with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      <PGStatStatementsOption obj={f} patch={patchFrame} deployed={deployed} />
      <PGVectorOption obj={f} patch={patchFrame} deployed={deployed} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (PostgreSQL TLS)</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <PGHostAuthFields obj={f} patch={patchFrame} deployed={deployed} tls={!!f.generateCert} />

      {(members < 3 || members > 7 || members % 2 === 0) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {members < 3 && <div>At least 3 members are required ({members} now).</div>}
          {members > 7 && <div>At most 7 members are allowed ({members} now).</div>}
          {members % 2 === 0 && members >= 3 && members <= 7 && <div>An odd number of members keeps a clear quorum on a split network ({members} now).</div>}
        </div>
      )}
      <p className="text-xs text-muted">Each member runs PostgreSQL + repmgr; member 1 starts as the primary and the rest stream as standbys. repmgrd handles automatic failover. Use the +/− buttons on the frame to resize (3–7 members).</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// RepmgrMemberForm edits a repmgr cluster member: only host-port export of 5432
// (OS/version come from the frame; repmgr manages roles + failover).
// PGStreamFrameForm edits a streaming replication frame: the Percona PostgreSQL catalog cascade,
// synchronous replication (how many standbys confirm, and at which synchronous_commit level),
// replication slots, PMM / query analytics, pgvector, pgbench data, proxy, TLS and pg_hba.
// Members are resizable 2–9; a member added to a running cluster joins it as a standby.
export function PGStreamFrameForm({ frame: f, nodes, frameNodes, patchFrame, deleteFrame, deployed }) {
  const imgs = usePPGCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const seaweedNodes = nodes.filter((n) => n.type === 'seaweedfs')
  const members = frameNodes.length
  const standbys = Math.max(0, members - 1)
  const sync = f.pgSyncStandbys || 0

  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[f.pgMajor]) || []

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isPGDG(f) ? 'PostgreSQL Replication (PGDG)' : 'PostgreSQL Replication'}</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')}>
          <select className={`${inputCls} ${lock}`} value={f.pgMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgMajor: e.target.value, pgVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>
      <Field label="PostgreSQL minor version" help={HELP.minor('PostgreSQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.pgVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Synchronous standbys" help={HELP.pgSyncStandbys}
        hint={sync === 0
          ? 'Asynchronous: a commit returns once the primary has flushed it.'
          : `A commit waits until ${sync} of the ${standbys} standby${standbys === 1 ? '' : 's'} confirm${sync === 1 ? 's' : ''} it (synchronous_standby_names = ANY ${sync} (…)).`}>
        <select className={`${inputCls} ${lock}`} value={sync} disabled={deployed}
          onChange={(e) => patchFrame(f.id, { pgSyncStandbys: Number(e.target.value) })}>
          <option value={0}>none (asynchronous)</option>
          {Array.from({ length: Math.max(standbys, sync) }, (_, i) => i + 1).map((k) => <option key={k} value={k}>{k}</option>)}
        </select>
      </Field>
      {sync > 0 && (
        <Field label="Commit waits until the standby has" help={HELP.pgSyncCommit}>
          <select className={`${inputCls} ${lock}`} value={f.pgSyncCommit || ''} disabled={deployed}
            onChange={(e) => patchFrame(f.id, { pgSyncCommit: e.target.value })}>
            <option value="">flushed the WAL (on)</option>
            <option value="remote_write">written the WAL (remote_write)</option>
            <option value="remote_apply">replayed it (remote_apply)</option>
          </select>
        </Field>
      )}
      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={!f.pgNoSlots} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgNoSlots: !e.target.checked })} />
        <span>A replication slot for every standby</span><Help text={HELP.pgReplicationSlots} />
      </label>

      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={!!f.usePgBackRest} disabled={deployed}
          onChange={(e) => patchFrame(f.id, { usePgBackRest: e.target.checked, seaweedfsNodeId: e.target.checked ? f.seaweedfsNodeId : '' })} />
        <span>Back up with pgBackRest (SeaweedFS S3)</span><Help text={HELP.seaweedfsBackup} />
      </label>
      {f.usePgBackRest && (
        <Field label="SeaweedFS node (S3 repository)" help={HELP.seaweedfsBackup}
          hint={seaweedNodes.length ? 'WAL archive and the initial full backup land here; every member is configured, so the primary archives whichever member it is. The node must serve S3 over TLS (pgBackRest needs HTTPS). Barman is not offered: this frame runs Percona\'s packages.' : 'Add a SeaweedFS node (with S3 TLS enabled) to the stack first.'}>
          <select className={`${inputCls} ${lock}`} value={f.seaweedfsNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { seaweedfsNodeId: e.target.value })}>
            <option value="">select a SeaweedFS node…</option>
            {seaweedNodes.map((s) => <option key={s.id} value={s.id}>{s.label}{s.tls ? '' : ' — needs S3 TLS'}</option>)}
          </select>
        </Field>
      )}
      {f.usePgBackRest && !!f.seaweedfsNodeId && (
        <SeaweedBucketField nodes={nodes} nodeId={f.seaweedfsNodeId} value={f.seaweedfsBucket} deployed={deployed}
          onChange={(v) => patchFrame(f.id, { seaweedfsBucket: v })} />
      )}

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member's PostgreSQL with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      <PGQuerySourceField obj={f} patch={patchFrame} deployed={deployed} />
      <PGVectorOption obj={f} patch={patchFrame} deployed={deployed} />
      <PGBenchOption obj={f} patch={patchFrame} deployed={deployed} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${lock}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (PostgreSQL TLS)</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <PGHostAuthFields obj={f} patch={patchFrame} deployed={deployed} tls={!!f.generateCert} />

      {(members < 2 || members > 9 || sync > standbys || (sync > 0 && sync === standbys)) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {members < 2 && <div>At least 2 members are required: a primary and a standby ({members} now).</div>}
          {members > 9 && <div>At most 9 members are allowed ({members} now).</div>}
          {sync > standbys && <div>Waiting for {sync} synchronous standbys with only {standbys} would hang every commit.</div>}
          {sync > 0 && sync === standbys && <div>Every standby must confirm each commit, so writes stop while any one of them is down.</div>}
        </div>
      )}
      <p className="text-xs text-muted">Member 1 is the primary; the others are hot standbys copied from it with pg_basebackup. There is no failover manager: if the primary stops, nothing is promoted until you switch over from a standby's right-click menu. Use the +/− buttons on the frame to resize (2–9 members); a member added to a running cluster joins it as a standby.</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// PGStreamMemberForm edits a streaming replication member before it is running: sizing and the
// 5432 host export (everything else is the frame's).
function PGStreamMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <p className="text-xs text-muted">Runs Percona PostgreSQL. The cluster's first node is the primary; every other node is a hot standby streaming from it.</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export PostgreSQL port to the host (5432)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

function RepmgrMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <p className="text-xs text-muted">Runs PostgreSQL + repmgr. The cluster's first node bootstraps as primary; this node streams from it (repmgr can fail over to it).</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export PostgreSQL port to the host (5432)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// SpockFrameForm edits a Spock PostgreSQL cluster frame: catalog OS/version/arch + PG
// major/minor, PMM/proxy/cert. Every member is writable (full-mesh active-active). 2–7
// members; no odd-count requirement (no quorum/failover). Spock is compiled from source.
function SpockFrameForm({ frame: f, nodes, frameNodes, patchFrame, deleteFrame, deployed }) {
  const imgs = useSpockCatalog(f, deployed, patchFrame)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((n) => n.type === 'pmm')
  const members = frameNodes.length

  // Spock compiles PostgreSQL from source with its patches — Oracle Linux only for now.
  const osFamilies = [...new Set(imgs.filter((i) => Object.values(i.versions || {}).some((a) => a.length)).map((i) => i.os))].filter((o) => o === 'oraclelinux')
  const osVersions = [...new Set(imgs.filter((i) => i.os === f.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === f.os && i.osVersion === f.osVersion)
  // Spock 5.x supports PG 15/16/17 — restrict the major picker accordingly.
  const majors = (entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []).filter((m) => Number(m) >= 15)
  const minors = (entry?.versions?.[f.pgMajor]) || []

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Spock Cluster</span>
        <Badge tone="primary">{members} node{members === 1 ? '' : 's'}</Badge>
      </div>

      <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
        <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patchFrame(f.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={f.os} disabled={deployed} onChange={(e) => patchFrame(f.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={f.osVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="PostgreSQL major" help={HELP.major('PostgreSQL')} hint="Spock supports 15–18.">
          <select className={`${inputCls} ${lock}`} value={f.pgMajor} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgMajor: e.target.value, pgVersion: '' })}>
            {majors.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>
      <Field label="PostgreSQL minor version" help={HELP.minor('PostgreSQL')} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={f.pgVersion} disabled={deployed} onChange={(e) => patchFrame(f.id, { pgVersion: e.target.value })}>
          <option value="">latest{minors[0] ? ` (${minors[0]})` : ''}</option>
          {minors.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers each member's PostgreSQL with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={f.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchFrame(f.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      <PGStatStatementsOption obj={f} patch={patchFrame} deployed={deployed} />
      <PGVectorOption obj={f} patch={patchFrame} deployed={deployed} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!f.useProxy} disabled={deployed} onChange={(e) => patchFrame(f.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={f.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchFrame(f.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!f.generateCert} disabled={deployed} onChange={(e) => patchFrame(f.id, { generateCert: e.target.checked })} />
        <span>Generate per-node certificates from Intranet CA (PostgreSQL TLS)</span><Help text={HELP.generateCert} />
      </label>
      {f.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={f.certTtlValue || 365} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={f.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchFrame(f.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <PGHostAuthFields obj={f} patch={patchFrame} deployed={deployed} tls={!!f.generateCert} />

      {(members < 2 || members > 7) && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {members < 2 && <div>At least 2 members are required ({members} now).</div>}
          {members > 7 && <div>At most 7 members are allowed ({members} now).</div>}
        </div>
      )}
      <p className="text-xs text-muted">Every member compiles a <span className="text-fg/80">patched PostgreSQL from source</span> (Spock's patches) plus the pgEdge Spock extension — a full-mesh active-active cluster where any node is writable and changes replicate to all others (last-update-wins conflicts). A demo database <span className="font-mono">spockdemo</span> is set up for replication. Oracle Linux only; the source build adds several minutes per node. Use the +/− buttons to resize (2–7 members).</p>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteFrame(f.id)}>
        <Icon.Trash size={16} /> Delete cluster
      </Button>
    </div>
  )
}

// SpockMemberForm edits a Spock cluster member: only host-port export of 5432 (OS/version
// come from the frame; every member is an equal writable node in the mesh).
function SpockMemberForm({ node: n, frame, patchNode, dep, deployed }) {
  return (
    <div className="space-y-3">
      {dep && (
        <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
          <span className="text-muted">Deployment</span>
          <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
        </div>
      )}
      <Field label="Node name" help={HELP.nodeName} hint="Auto-assigned, unique across the stack."><input className={`${inputCls} opacity-70`} value={n.label} readOnly /></Field>
      <Field label="Cluster" help={HELP.clusterReadonly}><input className={`${inputCls} opacity-70`} value={frame?.label || '—'} readOnly /></Field>
      <p className="text-xs text-muted">PostgreSQL + Spock — a writable member of the active-active mesh. Writes here replicate to every peer, and it receives their writes too.</p>
      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export PostgreSQL port to the host (5432)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </div>
  )
}

// HAProxyForm edits a (not-yet-running) HAProxy node: it must be linked to exactly one
// Patroni or PXC cluster frame by an association line (mutually exclusive). Image
// OS/version/arch come from the generic images catalog; host-port export publishes the
// write/read/stats ports.
function HAProxyForm({ node: n, nodes, frames, edges, patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.imagesCatalog(n.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  // HAProxy is a product install, so the Debian bases the matrix builds for the Linux
  // Client are filtered out (see PRODUCT_OS_FAMILIES).
  const osFamilies = [...new Set(imgs.map((i) => i.os))].filter((o) => PRODUCT_OS_FAMILIES.includes(o))
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]

  // Snap invalid dependent selects once the catalog loads.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  // Package source (app/haproxysource.go): the OS repository, Percona's percona-haproxy, or
  // PGDG's extras repository (EL only). The two non-OS sources have a version catalogue.
  const src = n.haproxySource || ''
  const debianOS = n.os === 'ubuntu' || n.os === 'debian'
  const [verCat, setVerCat] = useState({})
  // Kept per source and architecture: a node moved to the other architecture reads that one's.
  const catKey = `${src}/${n.arch || ''}`
  useEffect(() => {
    if (!src || verCat[catKey]) return
    let alive = true
    stackApi.haproxyCatalog(src, n.arch).then((c) => { if (alive) setVerCat((m) => ({ ...m, [catKey]: c.images || [] })) }).catch(() => { /* free text stays possible via the API */ })
    return () => { alive = false }
  }, [src, n.arch]) // eslint-disable-line react-hooks/exhaustive-deps
  const srcImg = (verCat[catKey] || []).find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const srcBranches = srcImg ? Object.keys(srcImg.versions || {}).filter((b) => (srcImg.versions[b] || []).length)
    .sort((a, b) => b.localeCompare(a, undefined, { numeric: true })) : []

  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  // Directly-linked backend cluster frame(s). HAProxy fronts exactly one (mutually
  // exclusive); HAPROXY_BACKENDS mirrors haproxyClusterFrames in app/intranet.go.
  const linkedFrames = (() => {
    const out = []
    const seen = new Set()
    for (const e of edges) {
      const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
      if (!other) continue
      const f = frames.find((fr) => fr.id === other && HAPROXY_BACKENDS[fr.type])
      if (f && !seen.has(f.id)) { seen.add(f.id); out.push(f) }
    }
    return out
  })()
  const linkedFrame = linkedFrames.length === 1 ? linkedFrames[0] : null
  const backend = linkedFrame ? HAPROXY_BACKENDS[linkedFrame.type] : null

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">HAProxy</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      {linkedFrames.length > 1 ? (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          Linked to multiple clusters — HAProxy fronts exactly one. Remove the extra association line.
        </div>
      ) : linkedFrame ? (
        <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
          Routes to {backend.label} cluster <span className="font-mono font-medium">{linkedFrame.label}</span> — {backend.routes}.
        </div>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked. Draw an association line from a Patroni, repmgr, streaming replication, Spock, PXC, Percona Server replication or MySQL replication cluster frame to this HAProxy node.
        </div>
      )}

      <Field label="Label" help={HELP.label}><input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} /></Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <div className="grid grid-cols-2 gap-2">
        <Field label="Package source" help={HELP.haproxySource} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={src} disabled={deployed}
            onChange={(e) => patchNode(n.id, { haproxySource: e.target.value, haproxyVersion: '' })}>
            <option value="">OS repository</option>
            <option value="percona">Percona (percona-haproxy)</option>
            <option value="pgdg" disabled={debianOS}>PGDG extras{debianOS ? ' — EL only' : ''}</option>
          </select>
        </Field>
        <Field label="HAProxy version" help={HELP.haproxyVersion}>
          <select className={`${inputCls} ${lock}`} value={src ? (n.haproxyVersion || '') : ''} disabled={deployed || !src}
            onChange={(e) => patchNode(n.id, { haproxyVersion: e.target.value })}>
            <option value="">{src ? 'Newest' : 'What the OS ships'}</option>
            {srcBranches.map((b) => (
              <optgroup key={b} label={b}>
                {srcImg.versions[b].map((v) => <option key={v} value={v}>{v}</option>)}
              </optgroup>
            ))}
            {n.haproxyVersion && src && !srcBranches.some((b) => srcImg.versions[b].includes(n.haproxyVersion)) && (
              <option value={n.haproxyVersion}>{n.haproxyVersion} (not in the catalogue)</option>
            )}
          </select>
        </Field>
      </div>
      {src === 'pgdg' && debianOS && (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          PGDG publishes HAProxy for EL only — choose Oracle Linux, or the Percona or OS package.
        </div>
      )}

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers the HAProxy service with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export ports to the host (write 5000 / read 5001 / stats 7000)</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Write (leader) host port" help={HELP.hostPort} hint="0 / empty = random unused port. The read + stats ports get random host ports.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${deployed ? 'opacity-70' : ''}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PGB_POOL_MODES / PGB_ROUTING are the two choices that carry the most meaning, so
// each option ships the sentence that explains what it costs. Kept next to the form
// rather than in help.js because they are per-option copy, not per-field help.
const PGB_POOL_MODES = [
  { id: 'transaction', label: 'transaction — a server connection per transaction',
    note: 'The one people mean by "pooling": a backend connection is held only for the length of a transaction, so a few dozen of them serve thousands of clients. Session state does not survive — no session-level SET, no LISTEN/NOTIFY, no plain server-side prepared statements.' },
  { id: 'session', label: 'session — a server connection per client session',
    note: 'Safe for everything, and the least useful: a connection is held until the client disconnects, so the pool is only saving you the cost of *connecting*. Use it when an application needs session state and you are pooling to avoid connection storms rather than to multiplex.' },
  { id: 'statement', label: 'statement — a server connection per statement',
    note: 'Transaction pooling taken further: multi-statement transactions are refused outright. It exists for autocommit-only workloads — the sharding proxies it was written for — and it will break ordinary application code.' },
]
const PGB_ROUTING = {
  rw: { label: 'Writes only — one pool', note: 'A single wildcard pool onto the member that can take writes. Any database name a client asks for lands there.' },
  'rw-ro': { label: 'Read/write split — wildcard pool + a read-only pool', note: 'The wildcard pool on the writable member, plus a named "<database>_ro" pool on a standby. It is read-only because PostgreSQL refuses writes in recovery, not because PgBouncer checks — which is exactly the failure you want an application to hit in a lab.' },
  mesh: { label: 'Mesh — one pool per member', note: 'The wildcard pool on one member, plus a named "<database>_<member>" pool for every member. For Spock, where every node is a writer and aiming at a named one is the whole demonstration.' },
}

// pgbBackendOf resolves what a PgBouncer node is linked to, exactly as
// pgBouncerBackends does on the server: a standalone PostgreSQL node, or a Patroni,
// repmgr or Spock cluster frame, reached by one association line. Returns every
// match, because "linked to two" is a state the form has to be able to describe.
function pgbBackendsOf(n, nodes, frames, edges) {
  const out = []
  const seen = new Set()
  for (const e of edges) {
    const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
    if (!other || seen.has(other)) continue
    const f = frames.find((fr) => fr.id === other && (fr.type === 'patroni' || fr.type === 'repmgr' || fr.type === 'pgstream' || fr.type === 'spock'))
    if (f) { seen.add(other); out.push({ kind: f.type, label: f.label, obj: f }); continue }
    const pg = nodes.find((x) => x.id === other && x.type === 'pg' && !x.frameId)
    if (pg) { seen.add(other); out.push({ kind: 'pg', label: pg.label, obj: pg }) }
  }
  return out
}

const PGB_BACKEND_LABEL = { pg: 'PostgreSQL', patroni: 'Patroni cluster', repmgr: 'repmgr cluster', pgstream: 'streaming replication cluster', spock: 'Spock cluster' }

// pgbDefaults mirrors pgBouncerDefaults in app/pgbouncer.go: the two options whose
// sensible value depends on which PostgreSQL topology is behind the pool. The node
// stores "" for both until somebody chooses, so the form has to resolve them the same
// way the provisioner will — otherwise the summary describes a pool nobody deployed.
const pgbRoutingOf = (n, backend) => n.pgbRouting || (backend === 'spock' ? 'mesh' : backend === 'pg' ? 'rw' : 'rw-ro')
const pgbDatabaseOf = (n, backend) => n.pgbDatabase || (backend === 'spock' ? 'spockdemo' : 'postgres')

// PgBouncerForm edits a (not-yet-running) PgBouncer node. It must be linked to
// exactly one PostgreSQL backend by an association line; everything below the banner
// is the pool itself, in three groups — the pool, how it authenticates, and how it
// relates to the topology behind it (which is the group HAProxy has no equivalent of,
// because HAProxy re-asks who is primary on every health check and a pooler has to be
// told).
export function PgBouncerForm({ node: n, nodes, frames, edges, patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.imagesCatalog(n.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  const [ppg, setPpg] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.ppgCatalog(undefined, n.arch).then((c) => { if (alive) setPpg(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''
  const num = (v) => (v === '' ? 0 : Number(v))

  const osFamilies = [...new Set(imgs.map((i) => i.os))].filter((o) => PRODUCT_OS_FAMILIES.includes(o))
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  // The ppg-NN series percona-pgbouncer is installed from. Left blank it follows the
  // linked backend, which is what you want every time except when the mismatch is the lab.
  const ppgEntry = (ppg || []).find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const pgMajors = ppgEntry ? Object.keys(ppgEntry.versions || {}).filter((m) => (ppgEntry.versions[m] || []).length) : []

  const linked = pgbBackendsOf(n, nodes, frames, edges)
  const backend = linked.length === 1 ? linked[0] : null
  const kind = backend?.kind || ''
  const routing = pgbRoutingOf(n, kind)
  const database = pgbDatabaseOf(n, kind)
  const followable = kind && kind !== 'pg'
  const certAuth = n.pgbAuthType === 'cert'
  const noAuthQuery = certAuth || n.pgbAuthType === 'trust'
  const backendMajor = backend ? (backend.obj.pgMajor || '') : ''
  // Mirrors pgBouncerLinkedSims: the one class of client that cannot be handed a
  // certificate, because each builds its own connection string at deploy.
  const linkedSims = edges.flatMap((e) => {
    const other = e.from.node === n.id ? e.to.node : (e.to.node === n.id ? e.from.node : null)
    const sim = other && nodes.find((x) => x.id === other && SIM_NODE_TYPES.has(x.type))
    return sim ? [sim.label] : []
  })

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">PgBouncer</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      {linked.length > 1 ? (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          Linked to {linked.length} backends — a pool fronts exactly one. Remove the extra association line
          ({linked.map((b) => b.label).join(', ')}).
        </div>
      ) : backend ? (
        <div className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-1.5 text-xs text-primary">
          Pools for {PGB_BACKEND_LABEL[kind]} <span className="font-mono font-medium">{backend.label}</span> on
          port <span className="font-mono">6432</span> — {PGB_ROUTING[routing].label.toLowerCase()}.
        </div>
      ) : (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Not linked. Draw an association line from a PostgreSQL node or a Patroni, repmgr, streaming replication or Spock cluster frame to this PgBouncer node.
        </div>
      )}

      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Percona repository (ppg-NN)" help={HELP.pgbRepo}
        hint={n.pgMajor ? 'Pinned — deploy will install percona-pgbouncer from this series whatever the backend runs.' : 'Follows the backend, which is what keeps the pooler and the server on one series.'}>
        <select className={`${inputCls} ${lock}`} value={n.pgMajor || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pgMajor: e.target.value })}>
          <option value="">follow the backend{backendMajor ? ` (ppg-${backendMajor})` : ''}</option>
          {pgMajors.map((m) => <option key={m} value={m}>ppg-{m}</option>)}
        </select>
      </Field>

      {/* ---- the pool ---- */}
      <div className="pt-1 text-xs font-semibold uppercase tracking-wide text-muted">Pool</div>

      <Field label="Pool mode" help={HELP.pgbPoolMode}>
        <select className={`${inputCls} ${lock}`} value={n.pgbPoolMode || 'transaction'} disabled={deployed}
          onChange={(e) => patchNode(n.id, { pgbPoolMode: e.target.value })}>
          {PGB_POOL_MODES.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
        </select>
      </Field>
      <p className="text-[11px] leading-relaxed text-muted">
        {(PGB_POOL_MODES.find((m) => m.id === (n.pgbPoolMode || 'transaction')) || PGB_POOL_MODES[0]).note}
      </p>

      <div className="grid grid-cols-2 gap-2">
        <Field label="max_client_conn" help={HELP.pgbMaxClientConn} hint="Clients PgBouncer accepts.">
          <input type="number" min="1" max="100000" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbMaxClientConn ?? 500} onChange={(e) => patchNode(n.id, { pgbMaxClientConn: num(e.target.value) })} />
        </Field>
        <Field label="default_pool_size" help={HELP.pgbDefaultPoolSize} hint="Server connections per user/database.">
          <input type="number" min="1" max="10000" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbDefaultPoolSize ?? 20} onChange={(e) => patchNode(n.id, { pgbDefaultPoolSize: num(e.target.value) })} />
        </Field>
        <Field label="min_pool_size" help={HELP.pgbMinPoolSize} hint="0 = open on demand.">
          <input type="number" min="0" max="10000" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbMinPoolSize ?? 0} onChange={(e) => patchNode(n.id, { pgbMinPoolSize: num(e.target.value) })} />
        </Field>
        <Field label="reserve_pool_size" help={HELP.pgbReservePoolSize} hint="0 = no reserve.">
          <input type="number" min="0" max="10000" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbReservePoolSize ?? 0} onChange={(e) => patchNode(n.id, { pgbReservePoolSize: num(e.target.value) })} />
        </Field>
        <Field label="max_db_connections" help={HELP.pgbMaxDbConnections} hint="0 = unlimited.">
          <input type="number" min="0" max="10000" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbMaxDbConnections ?? 0} onChange={(e) => patchNode(n.id, { pgbMaxDbConnections: num(e.target.value) })} />
        </Field>
        <Field label="server_idle_timeout (s)" help={HELP.pgbServerIdleTimeout} hint="0 = PgBouncer's default (600).">
          <input type="number" min="0" max="86400" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbServerIdleTimeout ?? 0} onChange={(e) => patchNode(n.id, { pgbServerIdleTimeout: num(e.target.value) })} />
        </Field>
      </div>
      {(n.pgbMaxClientConn ?? 500) > 0 && (n.pgbDefaultPoolSize ?? 20) > 0 && (
        <p className="text-[11px] leading-relaxed text-muted">
          {`${n.pgbMaxClientConn ?? 500} clients sharing ${n.pgbDefaultPoolSize ?? 20} server connections — a `}
          {`${Math.max(1, Math.round((n.pgbMaxClientConn ?? 500) / (n.pgbDefaultPoolSize ?? 20)))}:1`}
          {' reduction in PostgreSQL backend processes, which is the number this node exists to change.'}
        </p>
      )}

      <Field label="ignore_startup_parameters" help={HELP.pgbIgnoreStartup}
        hint="Comma-separated. PgBouncer rejects any startup parameter not listed, and every default here is a driver that otherwise cannot connect.">
        <input className={`${inputCls} ${lock}`} disabled={deployed}
          value={n.pgbIgnoreStartupParams ?? ''} placeholder="extra_float_digits,options,search_path"
          onChange={(e) => patchNode(n.id, { pgbIgnoreStartupParams: e.target.value })} />
      </Field>

      {/* ---- authentication ---- */}
      <div className="pt-1 text-xs font-semibold uppercase tracking-wide text-muted">Authentication</div>

      <Field label="auth_type" help={HELP.pgbAuthType}
        hint={certAuth ? 'The certificate\u2019s CN is the role name, so a certificate is per role.' : 'How clients authenticate to the pool. Every PostgreSQL node here is deployed with scram-sha-256.'}>
        <select className={`${inputCls} ${lock}`} value={n.pgbAuthType || 'scram-sha-256'} disabled={deployed}
          onChange={(e) => patchNode(n.id, { pgbAuthType: e.target.value })}>
          <option value="scram-sha-256">scram-sha-256 — matches the backend</option>
          <option value="md5">md5 — the old way, for demonstrating the upgrade</option>
          {/* PgBouncer will not start on cert without a certificate to verify against
              ("auth_type=cert requires client_tls_sslmode=SSLMODE_VERIFY_FULL"), so the
              option is only selectable once this node has been given one below. */}
          <option value="cert" disabled={!n.generateCert}>
            cert — a client certificate, no password{n.generateCert ? '' : ' (tick “Generate certificate” first)'}
          </option>
          <option value="trust">trust — no password at all (lab only)</option>
        </select>
      </Field>
      {certAuth && !n.generateCert && (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          Certificate authentication needs a certificate. Tick <span className="font-medium">Generate certificate from
          Intranet CA</span> below, or choose another auth type — PgBouncer refuses to start otherwise.
        </div>
      )}
      {certAuth && n.generateCert && (
        <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-relaxed text-muted">
          Clients must connect over TLS and present a certificate signed by the Intranet CA; PgBouncer takes the user
          name from its <span className="font-mono">CN</span>, and a certificate whose CN does not match the user in
          the connection string is refused. One is minted for <span className="font-mono">postgres</span> at deploy,
          into <span className="font-mono">/etc/pgbouncer/client/</span>. Two consequences worth knowing before you
          pick this: the admin console over the unix socket stops working (no TLS there, so no certificate), and an
          application simulator cannot be driven through this pool at all — it has no way to present one.
        </div>
      )}
      {n.pgbAuthType === 'trust' && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          Any user name is accepted without a password. Fine for watching a pool fill; never past a lab.
        </div>
      )}
      <label className={`flex items-center gap-2 text-sm ${deployed || noAuthQuery ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.pgbAuthQuery && !noAuthQuery} disabled={deployed || noAuthQuery}
          onChange={(e) => patchNode(n.id, { pgbAuthQuery: e.target.checked })} />
        <span>Look roles up in the backend (auth_query)</span><Help text={HELP.pgbAuthQuery} />
      </label>
      <p className="text-[11px] leading-relaxed text-muted">
        {certAuth
          ? 'Not used under certificate authentication: pg_shadow returns a SCRAM verifier, and a verifier cannot be used to authenticate to the server — so a role looked up that way would be let in at the pool and then fail behind it. Only roles with a plain-text secret in userlist.txt can complete both legs.'
          : n.pgbAuthQuery && n.pgbAuthType !== 'trust'
            ? 'Any role that exists in PostgreSQL can connect through the pool, and a password change needs nothing done here — PgBouncer asks pg_shadow.'
            : 'Only the superuser and the replication role are in userlist.txt, so an application role would have to be added to that file by hand before it could connect.'}
      </p>

      {/* ---- the topology behind the pool ---- */}
      <div className="pt-1 text-xs font-semibold uppercase tracking-wide text-muted">Backend topology</div>

      <Field label="Routing" help={HELP.pgbRouting} hint={n.pgbRouting ? '' : `Following the linked backend${kind ? ` (${PGB_BACKEND_LABEL[kind]})` : ''}.`}>
        <select className={`${inputCls} ${lock}`} value={n.pgbRouting || ''} disabled={deployed}
          onChange={(e) => patchNode(n.id, { pgbRouting: e.target.value })}>
          <option value="">follow the backend{kind ? ` — ${routing}` : ''}</option>
          <option value="rw">{PGB_ROUTING.rw.label}</option>
          <option value="rw-ro">{PGB_ROUTING['rw-ro'].label}</option>
          <option value="mesh">{PGB_ROUTING.mesh.label}</option>
        </select>
      </Field>
      <p className="text-[11px] leading-relaxed text-muted">{PGB_ROUTING[routing].note}</p>
      {kind === 'spock' && routing === 'rw-ro' && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          Every Spock member is writable, so a “read-only” pool is not read-only. Mesh is the routing that fits multi-master.
        </div>
      )}
      {certAuth && linkedSims.length > 0 && (
        <div className="rounded-lg border border-danger/30 bg-danger/15 px-2.5 py-1.5 text-xs text-danger">
          {linkedSims.join(', ')} {linkedSims.length > 1 ? 'are' : 'is'} driven through this pool and cannot present a
          certificate — the connection is refused at the TLS handshake. Link {linkedSims.length > 1 ? 'them' : 'it'} to
          the backend directly, or choose another auth type.
        </div>
      )}
      {kind === 'pg' && routing !== 'rw' && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          A standalone PostgreSQL backend is one server, so every pool here points back at the same place.
        </div>
      )}

      <Field label="Pooled database" help={HELP.pgbDatabase}
        hint={`The named pools are built from this: ${routing === 'rw-ro' ? `${database}_ro` : routing === 'mesh' ? `${database}_<member>` : 'no named pools in this routing'}. The wildcard pool takes any database name.`}>
        <input className={`${inputCls} ${lock}`} disabled={deployed} value={n.pgbDatabase ?? ''} placeholder={database}
          onChange={(e) => patchNode(n.id, { pgbDatabase: e.target.value })} />
      </Field>

      <label className={`flex items-center gap-2 text-sm ${deployed || !followable ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.pgbFollowPrimary} disabled={deployed || !followable}
          onChange={(e) => patchNode(n.id, { pgbFollowPrimary: e.target.checked })} />
        <span>Follow the writable member</span><Help text={HELP.pgbFollowPrimary} />
      </label>
      <p className="text-[11px] leading-relaxed text-muted">
        {!kind ? 'Available once this node is linked to a backend.'
          : kind === 'pg' ? 'A standalone PostgreSQL backend has no role that can move, so there is nothing to follow.'
          : kind === 'patroni' ? 'A timer asks each member’s Patroni REST API (:8008 /primary) who holds the leader lease and re-points the pool on failover, reloading with SIGHUP so existing clients are not dropped. Without it, a failover leaves the pool aimed at a server in recovery and every write fails.'
          : kind === 'repmgr' ? 'repmgr has no REST API, so the timer asks each member pg_is_in_recovery() over psql and re-points the pool when the answer changes — the same question repmgr’s own health check asks.'
          : kind === 'pgstream' ? 'The timer asks each member pg_is_in_recovery() over psql and re-points the pool when the answer changes, so a switchover moves the pool with it. Nothing promotes a standby on its own here, so the answer changes only when someone switches over.'
          : 'Every Spock member is a writer, so there is no role to follow: the pool stays pinned to one member and the timer only moves it when that member stops answering. Pinning one writer is how you avoid spending the demo on write conflicts.'}
      </p>
      {n.pgbFollowPrimary && followable && (
        <Field label="Probe interval (s)" help={HELP.pgbWatchInterval} hint="How long a failover can leave the pool pointing at the old member.">
          <input type="number" min="1" max="3600" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.pgbWatchInterval ?? 5} onChange={(e) => patchNode(n.id, { pgbWatchInterval: num(e.target.value) })} />
        </Field>
      )}

      <Field label="server_tls_sslmode" help={HELP.pgbServerTls} hint="How the pool connects to the backend. The PostgreSQL nodes here listen for TLS only when they were deployed with a certificate.">
        <select className={`${inputCls} ${lock}`} value={n.pgbServerTLS || 'prefer'} disabled={deployed}
          onChange={(e) => patchNode(n.id, { pgbServerTLS: e.target.value })}>
          <option value="prefer">prefer — encrypt if the server offers it</option>
          <option value="disable">disable — always plaintext</option>
          <option value="require">require — refuse a plaintext backend</option>
          <option value="verify-full">verify-full — require, and check the certificate</option>
        </select>
      </Field>

      {/* ---- the node ---- */}
      <div className="pt-1 text-xs font-semibold uppercase tracking-wide text-muted">Node</div>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Generate certificate from Intranet CA (terminate TLS at the pool)</span><Help text={HELP.pgbClientTls} />
      </label>
      {certAuth && n.generateCert && (
        <p className="text-[11px] leading-relaxed text-muted">
          Required by the auth type above, and raised from <span className="font-mono">require</span> to
          <span className="font-mono"> verify-full</span> so the client certificate is actually validated.
        </p>
      )}
      {n.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export the pool port (6432) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port. Must not clash with another node.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} disabled={deployed}
            value={n.exportHostPort || 0} onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      {!deployed && <p className="text-xs text-muted">Pool endpoints and the admin-console command appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// OrchestratorForm edits a (not-yet-running) Percona Orchestrator node: catalog
// OS/version/arch, an optional alert-email mailbox, and the export toggle for its
// web UI (:3000). Unlike HAProxy it carries no canvas association — a PXC or MySQL
// replication frame optionally points at it via its own "Monitored by
// (Orchestrator)" picker (see PXCFrameForm / MySQLFrameForm), so there is no
// linked-cluster banner here.
function OrchestratorForm({ node: n, nodes = [], patchNode, deleteNode, dep, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    stackApi.orchestratorCatalog(n.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [n.arch])
  const imgs = cat || []
  const lock = deployed ? 'opacity-70' : ''

  const osFamilies = [...new Set(imgs.map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === n.os).map((i) => i.osVersion))]
  // No "major" split (Orchestrator isn't versioned per MySQL series) — a single
  // catalog key (currently "3") carries the installable minors.
  const entry = imgs.find((i) => i.os === n.os && i.osVersion === n.osVersion)
  const versionKey = entry ? Object.keys(entry.versions || {})[0] : null
  const versions = (versionKey && entry.versions[versionKey]) || []

  // Snap invalid dependent selects once the catalog loads.
  useEffect(() => {
    if (deployed || !imgs.length) return
    const patch = {}
    const osVer = osVersions.includes(n.osVersion) ? n.osVersion : (osVersions[0] ?? n.osVersion)
    if (osVer !== n.osVersion) patch.osVersion = osVer
    const e2 = imgs.find((i) => i.os === n.os && i.osVersion === osVer)
    const vk = e2 ? Object.keys(e2.versions || {})[0] : null
    const vList = (vk && e2.versions[vk]) || []
    if (n.orchestratorVersion && !vList.includes(n.orchestratorVersion)) patch.orchestratorVersion = ''
    if (Object.keys(patch).length) patchNode(n.id, patch)
  }, [imgs, n.id, n.os, n.osVersion, n.orchestratorVersion, deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Orchestrator</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />

      <Field label="Label" help={HELP.label}><input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} /></Field>

      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Locked.' : ''}>
          <select className={`${inputCls} ${lock}`} value={n.os} disabled={deployed} onChange={(e) => patchNode(n.id, { os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={n.osVersion} disabled={deployed} onChange={(e) => patchNode(n.id, { osVersion: e.target.value })}>
            {osVersions.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
      </div>

      <Field label="Orchestrator version" help={HELP.orchestratorVersion} hint={deployed ? 'Locked.' : 'Newest first; default is the latest.'}>
        <select className={`${inputCls} ${lock}`} value={n.orchestratorVersion || ''} disabled={deployed}
          onChange={(e) => patchNode(n.id, { orchestratorVersion: e.target.value })}>
          <option value="">latest{versions[0] ? ` (${versions[0]})` : ''}</option>
          {versions.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </Field>

      <Field label="Alert email" help={HELP.alertEmail} hint="A mailbox on the stack's Intranet domain (or a full address) that failure-detection alerts are emailed to. Defaults to admin, which the Intranet always provisions; clear it to disable alerts.">
        <input className={`${inputCls} ${lock}`} placeholder="admin" value={n.alertEmail || ''} disabled={deployed}
          onChange={(e) => patchNode(n.id, { alertEmail: e.target.value })} />
      </Field>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <p className="text-xs text-muted">The web UI (:3000) is always published to the host, like PMM.</p>

      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// OrchestratorManager is the running-node detail view: a link to Orchestrator's web
// UI (published host port), same "location.hostname + cfg port" idiom as VNCManager.
function OrchestratorManager({ dep, onDeleteNode }) {
  const cfg = dep?.config || {}
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const url = cfg.exportPort ? `http://${host}:${cfg.exportPort}/` : null
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Orchestrator</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>
      <p className="text-xs text-muted">MySQL replication topology visualization and failure detection.</p>
      {url ? (
        <a href={url} target="_blank" rel="noreferrer"
          className="flex items-center justify-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm font-medium text-primary hover:bg-primary/15">
          <Icon.External size={15} /> Open Orchestrator
        </a>
      ) : (
        <div className="rounded-lg border border-dashed px-2.5 py-1.5 text-xs text-muted">
          Host port not recorded yet — refresh once the node finishes provisioning.
        </div>
      )}
      <div className="space-y-2 rounded-lg bg-surface2 px-3 py-2 text-sm">
        <InfoRow label="Host" help={HELP.depHost}><span className="font-mono text-xs">{cfg.fqdn || cfg.hostname}</span></InfoRow>
        <InfoRow label="Version" help={HELP.depVersion}><span className="font-mono text-xs">{cfg.version || 'latest'}</span></InfoRow>
        <InfoRow label="Alert email" help={HELP.depAlertEmail}><span className="font-mono text-xs">{cfg.alertEmail || 'none'}</span></InfoRow>
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={onDeleteNode}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// PSMStandaloneForm edits a standalone PS MongoDB node: catalog OS/version/arch + PS
// MongoDB major/minor, admin password, PMM/proxy/cert and host export. (Same options
// as the replica-set frame, minus replication.)
function PSMStandaloneForm({ node: n, nodes, patchNode, deleteNode, dep, deployed }) {
  const imgs = useMongoCatalog(n, deployed, patchNode)
  const lock = deployed ? 'opacity-70' : ''
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const keycloakNodes = nodes.filter((x) => x.type === 'keycloak')
  const dirAuthOn = !!n.ldapAuth || !!n.kerberosAuth
  const dirAuthLabel = n.ldapAuth && n.kerberosAuth ? 'LDAP and Kerberos' : n.ldapAuth ? 'LDAP' : 'Kerberos'
  const oidcBlocks = n.enableOIDC ? 'MongoDB cannot do directory authentication and Keycloak OIDC at once — turn off Keycloak SSO above to use LDAP or Kerberos.' : ''
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{isMDB(n) ? 'MDB (standalone)' : 'PSMDB (standalone)'}</span>
        {dep && <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>}
      </div>

      <VMSizeFields node={n} patchNode={patchNode} deployed={deployed} />
      <Field label="Label" help={HELP.label} hint="Becomes the node hostname; must be unique.">
        <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
      </Field>

      <MongoCatalogFields obj={n} imgs={imgs} deployed={deployed} patch={patchNode} />

      <Field label="Monitored by (PMM)" help={HELP.pmm} hint="Optional — registers this server with a PMM node.">
        <select className={`${inputCls} ${lock}`} value={n.pmmNodeId || ''} disabled={deployed} onChange={(e) => patchNode(n.id, { pmmNodeId: e.target.value })}>
          <option value="">none</option>
          {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>

      <MCACredentialsOption value={n.mcaCredentials} deployed={deployed}
        onChange={(v) => patchNode(n.id, { mcaCredentials: v })} />
      <BigHoleOption value={n.bigHole} deployed={deployed} where="this node"
        onChange={(v) => patchNode(n.id, { bigHole: v })} />

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={!!n.useProxy} disabled={deployed} onChange={(e) => patchNode(n.id, { useProxy: e.target.checked })} />
        <span>Use Intranet proxy (Squid) for downloads</span><Help text={HELP.proxy} />
      </label>
      <RepositoryPicker value={n.repositoryNodeId} nodes={nodes} deployed={deployed}
        onChange={(id) => patchNode(n.id, { repositoryNodeId: id })} />
      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.generateCert} disabled={deployed} onChange={(e) => patchNode(n.id, { generateCert: e.target.checked })} />
        <span>Generate certificate from Intranet CA (TLS on)</span><Help text={HELP.mongoTLS} />
      </label>
      {n.generateCert && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted">Cert TTL</span>
          <input aria-label="Certificate lifetime" type="number" min="1" className={`${inputCls} w-20`} value={n.certTtlValue || 365} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlValue: Number(e.target.value) })} />
          <select aria-label="Certificate lifetime unit" className={inputCls} value={n.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patchNode(n.id, { certTtlUnit: e.target.value })}>
            <option value="minutes">minutes</option>
            <option value="hours">hours</option>
            <option value="days">days</option>
          </select>
        </div>
      )}

      <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
        <input type="checkbox" checked={!!n.exportEnabled} disabled={deployed} onChange={(e) => patchNode(n.id, { exportEnabled: e.target.checked })} />
        <span>Export mongod port (27017) to the host</span><Help text={HELP.exportPort} />
      </label>
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint="0 / empty = random unused port.">
          <input type="number" min="0" max="65535" className={`${inputCls} ${lock}`} value={n.exportHostPort || 0} disabled={deployed}
            onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}

      {/* MongoDB Community Server has none of these: OIDC, LDAP and Kerberos sign-in and
          encryption at rest are Enterprise features upstream that PSMDB ships in its free
          build. Validation refuses them too (app/distribution.go). */}
      {isMDB(n) && <CommunityNote what="Keycloak OIDC, LDAP and Kerberos sign-in and encryption at rest"
        why="MongoDB Community Server does not have them (they are MongoDB Enterprise features that PSMDB includes)" />}
      {/* Keycloak OIDC excludes LDAP/Kerberos on MongoDB: OIDC and directory auth each render
          their own mongod.conf setParameter block, and mongod.conf can only carry one. LDAP and
          Kerberos share a block, so those two coexist. */}
      {!isMDB(n) && <>
      <div className="rounded-md border border-border/60 p-2 space-y-2">
        <label className={`flex items-center gap-2 text-sm ${deployed || dirAuthOn ? 'opacity-70' : ''}`}>
          <input type="checkbox" checked={!!n.enableOIDC} disabled={deployed || dirAuthOn} onChange={(e) => patchNode(n.id, { enableOIDC: e.target.checked })} />
          <span>Keycloak OIDC authentication (MONGODB-OIDC)</span><Help text={HELP.oidc} />
        </label>
        {dirAuthOn && <p className="text-xs text-muted">MongoDB cannot do directory authentication and Keycloak OIDC at once — turn off {dirAuthLabel} below to use Keycloak SSO.</p>}
        {n.enableOIDC && (
          <div className="space-y-2 pl-1">
            <Field label="Keycloak node" help={HELP.oidc} hint={keycloakNodes.length ? 'OIDC identity provider for this MongoDB.' : 'Add a Keycloak node first.'}>
              <select className={`${inputCls} ${lock}`} value={n.keycloakNodeId || ''} disabled={deployed || keycloakNodes.length === 0} onChange={(e) => patchNode(n.id, { keycloakNodeId: e.target.value })}>
                <option value="">none</option>
                {keycloakNodes.map((k) => <option key={k.id} value={k.id}>{k.label}</option>)}
              </select>
            </Field>
            <Field label="Realm" help={HELP.oidcRealm} hint="Keycloak realm holding the OIDC client.">
              <input className={`${inputCls} ${lock}`} value={n.oidcRealm ?? 'mongodb'} disabled={deployed} onChange={(e) => patchNode(n.id, { oidcRealm: e.target.value })} />
            </Field>
            <Field label="Client ID" help={HELP.oidcClientId} hint="OIDC client id; also used as the token audience.">
              <input className={`${inputCls} ${lock}`} value={n.oidcClientId ?? 'mongodb-client'} disabled={deployed} onChange={(e) => patchNode(n.id, { oidcClientId: e.target.value })} />
            </Field>
            <label className={`flex items-center gap-2 text-sm ${deployed ? 'opacity-70' : ''}`}>
              <input type="checkbox" checked={n.oidcUseAuthClaim !== false} disabled={deployed} onChange={(e) => patchNode(n.id, { oidcUseAuthClaim: e.target.checked })} />
              <span>Authorize by group claim</span><Help text={HELP.oidc} />
            </label>
            {n.oidcUseAuthClaim !== false ? (
              <Field label="Authorization claim" help={HELP.oidcClaim} hint="Token claim with the user's groups. Creates keycloak/developers + keycloak/dbadmins roles.">
                <input className={`${inputCls} ${lock}`} value={n.oidcAuthClaim ?? 'MyClaim'} disabled={deployed} onChange={(e) => patchNode(n.id, { oidcAuthClaim: e.target.value })} />
              </Field>
            ) : (
              <p className="text-xs text-muted">Users are authorized by username — create them in the <span className="font-mono">$external</span> database after deploy.</p>
            )}
          </div>
        )}
      </div>

      <DirectoryAuthFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} kerberos={true}
        ldapBlocked={oidcBlocks} kerberosBlocked={oidcBlocks} />

      <VaultFields node={n} nodes={nodes} patchNode={patchNode} deployed={deployed} />
      </>}

      {!deployed && <p className="text-xs text-muted">Access links and credentials appear here after deploy.</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
        <Icon.Trash size={16} /> Delete node
      </Button>
    </div>
  )
}

// Minimap: a scaled overview of the canvas in the bottom-right corner showing
// every node (colored by type) and the current viewport. Click or drag inside it
// to recenter the main view on that point.
const MINI_W = 184
const MINI_H = 124
const MINI_PAD = 8

function Minimap({ nodes, view, setView, wrapRef, selectedId, corner = 'right' }) {
  const drag = useRef(false)
  const rect = wrapRef.current?.getBoundingClientRect()
  const vw = rect?.width || 800
  const vh = rect?.height || 600

  // Current viewport expressed in world coordinates.
  const viewWorld = { x: -view.x / view.z, y: -view.y / view.z, w: vw / view.z, h: vh / view.z }

  // Bounds over all nodes plus the viewport, so both are always visible.
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
  for (const n of nodes) {
    minX = Math.min(minX, n.x); minY = Math.min(minY, n.y)
    maxX = Math.max(maxX, n.x + NODE_W); maxY = Math.max(maxY, n.y + NODE_H)
  }
  minX = Math.min(minX, viewWorld.x); minY = Math.min(minY, viewWorld.y)
  maxX = Math.max(maxX, viewWorld.x + viewWorld.w); maxY = Math.max(maxY, viewWorld.y + viewWorld.h)
  if (!isFinite(minX)) { minX = 0; minY = 0; maxX = 1; maxY = 1 }

  const bw = (maxX - minX) || 1
  const bh = (maxY - minY) || 1
  const scale = Math.min((MINI_W - 2 * MINI_PAD) / bw, (MINI_H - 2 * MINI_PAD) / bh)
  const ox = MINI_PAD + ((MINI_W - 2 * MINI_PAD) - bw * scale) / 2 - minX * scale
  const oy = MINI_PAD + ((MINI_H - 2 * MINI_PAD) - bh * scale) / 2 - minY * scale
  const tx = (x) => ox + x * scale
  const ty = (y) => oy + y * scale

  function recenter(e) {
    const r = e.currentTarget.getBoundingClientRect()
    const wx = (e.clientX - r.left - ox) / scale
    const wy = (e.clientY - r.top - oy) / scale
    setView((v) => ({ ...v, x: vw / 2 - wx * v.z, y: vh / 2 - wy * v.z }))
  }

  return (
    <div
      className={`absolute bottom-3 ${corner === 'left' ? 'left-3' : 'right-3'} z-20 overflow-hidden rounded-lg border bg-surface/90 shadow backdrop-blur`}
      style={{ width: MINI_W, height: MINI_H }}
      title={HELP.uiMinimap}
    >
      <svg
        width={MINI_W}
        height={MINI_H}
        className="cursor-pointer"
        style={{ touchAction: 'none' }}
        onPointerDown={(e) => { e.stopPropagation(); drag.current = true; recenter(e) }}
        onPointerMove={(e) => { if (drag.current) recenter(e) }}
        onPointerUp={() => { drag.current = false }}
        onPointerLeave={() => { drag.current = false }}
      >
        <rect
          x={tx(viewWorld.x)} y={ty(viewWorld.y)}
          width={viewWorld.w * scale} height={viewWorld.h * scale}
          fill="var(--primary)" fillOpacity="0.12" stroke="var(--primary)" strokeWidth="1"
        />
        {nodes.map((n) => {
          const def = NODE_TYPES[n.type] || {}
          const on = selectedId === n.id
          return (
            <rect
              key={n.id}
              x={tx(n.x)} y={ty(n.y)}
              width={Math.max(2, NODE_W * scale)} height={Math.max(2, NODE_H * scale)}
              rx="1"
              fill={def.color || 'var(--muted)'} fillOpacity={on ? 1 : 0.8}
              stroke={on ? 'var(--fg)' : 'none'} strokeWidth="1"
            />
          )
        })}
      </svg>
    </div>
  )
}

function PortHandles({ ownerId, connecting, snapPort, onStart }) {
  const pos = {
    top: '-top-2 left-1/2 -translate-x-1/2',
    right: '-right-2 top-1/2 -translate-y-1/2',
    bottom: '-bottom-2 left-1/2 -translate-x-1/2',
    left: '-left-2 top-1/2 -translate-y-1/2',
  }
  return (
    <>
      {PORTS.map((port) => {
        const snap = snapPort === port
        return (
          // Drag-only: named for assistive technology, and left out of the Tab order, because a
          // port does nothing on its own — the link is made by dragging it onto another node.
          <button
            key={port}
            type="button"
            tabIndex={-1}
            aria-label={`Link from the ${port} side`}
            onPointerDown={(e) => onStart(e, ownerId, port)}
            className={`absolute h-3 w-3 rounded-full border-2 border-primary bg-surface transition ${pos[port]} ${connecting ? 'opacity-100' : 'opacity-0 group-hover:opacity-100'} ${snap ? 'pulse-ring scale-150 bg-primary' : ''}`}
          />
        )
      })}
    </>
  )
}

// fmtBytes mirrors humanLimit() in app/syssettings.go: exact binary multiples
// read as whole numbers ("4 GiB"), so the limit the settings page shows and the
// limit a refusal quotes are written the same way.
function fmtBytes(n) {
  const U = [[1024 ** 4, 'TiB'], [1024 ** 3, 'GiB'], [1024 ** 2, 'MiB'], [1024, 'KiB']]
  for (const [size, label] of U) {
    if (n >= size) {
      const v = n / size
      return `${Number.isInteger(v) ? v : v.toFixed(1)} ${label}`
    }
  }
  return `${n} bytes`
}

// copyText writes to the clipboard, returning whether it landed. The async
// Clipboard API needs a secure context, and DBCanvas is routinely reached over
// plain http on a lab host's LAN address — so fall back to the old
// select-a-textarea trick there rather than failing.
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch { /* fall through */ }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

// collectDroppedFiles flattens a drop into [{ path, file }], where path is
// relative to the destination the user will pick. Dropping a folder is worth
// supporting — people drag a whole config or dump directory — so the entries
// API is walked recursively when the browser offers it, with dataTransfer.files
// as the flat fallback. The entries must be taken *synchronously* off the
// DataTransfer (they are invalidated once the drop event finishes), which is
// why the sync sweep happens before the first await.
async function collectDroppedFiles(dt) {
  const entries = []
  for (const item of Array.from(dt.items || [])) {
    if (item.kind !== 'file') continue
    const entry = item.webkitGetAsEntry?.()
    if (entry) entries.push(entry)
  }
  if (entries.length === 0) {
    return Array.from(dt.files || []).map((file) => ({ path: file.name, file }))
  }
  const out = []
  const walk = async (entry, prefix) => {
    const p = prefix ? `${prefix}/${entry.name}` : entry.name
    if (entry.isFile) {
      const file = await new Promise((res, rej) => entry.file(res, rej))
      out.push({ path: p, file })
      return
    }
    if (!entry.isDirectory) return
    // readEntries returns at most ~100 per call and signals the end with an
    // empty batch, so it has to be drained in a loop.
    const reader = entry.createReader()
    for (;;) {
      const batch = await new Promise((res, rej) => reader.readEntries(res, rej))
      if (batch.length === 0) break
      for (const child of batch) await walk(child, p)
    }
  }
  for (const entry of entries) await walk(entry, '')
  // Empty directories carry nothing to copy and tar-ing them alone would be a
  // surprise; the server only ever sees files.
  return out
}

// NodeDropMenu is the destination picker that opens where the files landed, and
// then reports the result in place.
function NodeDropMenu({ drop, node, onPick, onClose }) {
  const x = Math.max(8, Math.min(drop.x, window.innerWidth - 248))
  const y = Math.max(8, Math.min(drop.y, window.innerHeight - 228))
  const label = node?.label || 'node'
  const n = drop.files?.length || 0
  return createPortal(
    <div className="fixed inset-0 z-50" onClick={onClose} onContextMenu={(e) => { e.preventDefault(); onClose() }}>
      <div className="absolute w-60 rounded-lg border bg-surface p-1 shadow-xl" style={{ left: x, top: y }} onClick={(e) => e.stopPropagation()}>
        {drop.phase === 'choose' && (
          <>
            <div className="px-2.5 pb-1 pt-1.5 text-[11px] leading-snug text-muted">
              Copy {n} file{n === 1 ? '' : 's'}{drop.total ? ` (${fmtBytes(drop.total)})` : ''} to{' '}
              <span className="font-medium text-fg">{label}</span> at:
            </div>
            {NODE_UPLOAD_DESTS.map((d) => (
              <button key={d} onClick={() => onPick(d)}
                className="block w-full rounded-md px-2.5 py-1.5 text-left font-mono text-sm text-fg hover:bg-surface2">
                {d}
              </button>
            ))}
            <div className="my-1 h-px bg-border" />
            <button onClick={onClose} className="block w-full rounded-md px-2.5 py-1.5 text-left text-sm text-muted hover:bg-surface2">Cancel</button>
          </>
        )}
        {drop.phase === 'error' && (
          <div className="px-2.5 py-2 text-sm text-danger">{drop.message}</div>
        )}
      </div>
    </div>,
    document.body,
  )
}

// UploadDialog is the modal that owns a transfer once a destination is picked.
//
// It is deliberately not dismissible by clicking away or pressing Escape: a
// copy that can run for minutes should not vanish because the pointer slipped,
// and the outcome — however it ended — has to be acknowledged.
//
// The two live phases are different in kind, not just in degree:
//   uploading  — bytes on the wire, a real percentage, safely cancellable
//                (the server has not finished parsing the body, so nothing has
//                been written into the container yet).
//   extracting — the body is in; the server is streaming the tar into the
//                container. No percentage to report, and cancelling now would
//                cut the extract halfway and leave a partial destination, so
//                Cancel is withdrawn rather than offered and quietly ignored.
function UploadDialog({ xfer, onCancel, onClose }) {
  const { phase, count, dest, label } = xfer
  const files = `${count} file${count === 1 ? '' : 's'}`
  const pct = xfer.wire > 0 ? Math.min(100, Math.round((xfer.sent / xfer.wire) * 100)) : 0
  const live = phase === 'uploading' || phase === 'extracting'

  const TITLE = {
    uploading: `Copying to ${label}`,
    extracting: `Copying to ${label}`,
    done: 'Transfer complete',
    cancelled: 'Transfer cancelled',
    error: 'Transfer failed',
  }

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
      <div className="w-full max-w-sm rounded-xl border bg-surface p-5 shadow-2xl">
        <h3 className="mb-1 text-sm font-semibold">{TITLE[phase]}</h3>
        <p className="mb-4 text-xs text-muted">
          {files}{xfer.total ? ` · ${fmtBytes(xfer.total)}` : ''} → <span className="font-mono text-fg">{dest}</span>
        </p>

        {phase === 'uploading' && (
          <>
            <div className="h-2 w-full overflow-hidden rounded-full bg-surface2">
              <div className="h-full rounded-full bg-primary transition-[width] duration-150" style={{ width: `${pct}%` }} />
            </div>
            <div className="mt-1.5 flex justify-between text-[11px] text-muted">
              <span>{fmtBytes(xfer.sent)} of {fmtBytes(xfer.wire)}</span>
              <span>{pct}%</span>
            </div>
          </>
        )}

        {phase === 'extracting' && (
          <>
            {/* Indeterminate: the server is unpacking and reports no progress.
                Saying "almost done" would be a guess; saying nothing reads as a
                hang. A moving bar with an honest label is the middle. */}
            <div className="h-2 w-full overflow-hidden rounded-full bg-surface2">
              <div className="h-full w-1/3 animate-pulse rounded-full bg-primary" />
            </div>
            <div className="mt-1.5 text-[11px] text-muted">Unpacking on the node…</div>
          </>
        )}

        {phase === 'done' && (
          <div className="flex items-start gap-2 rounded-lg border border-success/30 bg-success/10 px-3 py-2 text-sm text-success">
            <span className="mt-0.5 shrink-0"><Icon.Check size={16} /></span>
            <span>Copied {files} to <span className="font-mono">{dest}</span> on {label}.</span>
          </div>
        )}
        {phase === 'cancelled' && (
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
            Cancelled at {pct}%. Nothing was written to {label} — the server discards a transfer it never finished receiving.
          </div>
        )}
        {phase === 'error' && (
          <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-sm text-danger">{xfer.message}</div>
        )}

        <div className="mt-4 flex justify-end gap-2">
          {phase === 'uploading' && <Button variant="ghost" size="sm" onClick={onCancel}>Cancel</Button>}
          {phase === 'extracting' && <span className="text-[11px] text-muted">Too late to cancel — this would leave a partial copy.</span>}
          {!live && <Button size="sm" onClick={onClose}>OK</Button>}
        </div>
      </div>
    </div>,
    document.body,
  )
}

// MenuItem is one clickable row of a ContextMenu. A disabled action still renders,
// carrying its reason in the tooltip — "Add an Intranet node first" is the whole
// first lesson of the designer, and it only teaches anything if you can see the
// thing you cannot use yet.
//
// A long label WRAPS rather than truncating. It used to truncate, which turned
// "Download diagnostic.data with mongod.log" into "Download diagnostic.data …" —
// a menu item that hides the second half of what it does, on a panel with room
// below it and none to the right. The panel widens to its longest label first
// (menuWidth) and only then wraps, and the looks that ship with this app include a
// serif and Avenir, so no label length is safe in every font; wrapping is.
// menuRowHeight below knows a wrapped row is taller, so the panel is still placed
// on screen. break-words is the backstop for a label with nothing to break at —
// a generated name is mostly hyphens, but not every one of them is.
// A row says what it needs to on the row itself: no tooltip opens inside a menu (Tooltip.jsx).
// A greyed-out row's reason (its help) is its second line, since there is no other way to learn
// why it cannot be picked.
function MenuItem({ a, onClose }) {
  const note = a.note || (a.disabled ? a.help : null)
  return (
    <button
      role="menuitem"
      disabled={a.disabled}
      onClick={() => { a.fn(); onClose() }}
      className={`block w-full break-words rounded-md px-2.5 py-1.5 text-left text-sm leading-snug hover:bg-surface2 disabled:cursor-not-allowed disabled:hover:bg-transparent ${a.disabled ? 'text-muted' : a.danger ? 'text-danger' : 'text-fg'}`}
    >
      <span className={a.disabled ? 'opacity-60' : ''}>{a.label}</span>
      {note && <span className="block text-[11px] font-normal leading-snug text-muted">{note}</span>}
    </button>
  )
}

// ContextMenu renders a right-click menu. An entry is a separator ({ sep: true }),
// a heading ({ heading }), a leaf ({ label, fn }), or a submenu ({ label, items }).
// A leaf may carry a `note`: a smaller second line under the label saying what the entry is
// for, which the add menu uses so "SeaweedFS" and "Ceph" read as S3 backups and Kubernetes
// volumes before anything is hovered.
// Submenus open on hover and on click, nest to any depth, and flip to the left of
// the parent when there is no room on the right — the add menu opens wherever the
// pointer is, including hard against the right edge of the canvas.
//
// `items` is either an array of entries or a FUNCTION returning a promise of one.
// The function form is how a menu built from something outside the browser stays
// true: the pod console's namespace → pod → container tree is fetched when that
// submenu opens, not when the canvas rendered, because a pod list is the shortest-
// lived thing in this app — the operator deletes and recreates pods on its own
// schedule and the names carry a generated suffix. An async entry needs a `key`,
// which is what the per-open cache is keyed by: hovering off a row and back on it
// does not re-run the fetch, and closing the menu discards the cache, so the next
// right-click asks again. That is the whole refresh rule, and it is deliberately
// tied to opening the menu rather than to a timer.
//
// ---- panel geometry -------------------------------------------------------
//
// NO ROW TRUNCATES, at any level. A submenu row used to, and on the pod console
// that cut off exactly the part that tells two pods apart:
// "k3d-00-pitr-588f5fdd5…", "percona-xtradb-cluste…" — three rows ending in the
// same ellipsis. Leaf rows already wrapped for that reason (a menu item that hides
// half of what it does is not a menu item); submenu rows now do too, and a panel is
// as wide as its own longest label needs, up to a ceiling.
//
// MENU_CHAR_W is the average character at text-sm, measured in a browser: 26
// characters across the 208px panel this menu was built at, minus its chrome. It is
// an average of one font, and the looks that ship with this app include a serif and
// Avenir — so a label may take one more line than this counts, which is fine. Every
// estimate here feeds *placement*, and maxHeight is what actually keeps a panel on
// screen: being a row short costs a scrollbar, never a row you cannot reach.
const MENU_W_MIN = 208 // where this menu started, and still right for short labels
const MENU_W_MAX = 340 // past this a cascade four deep walks off the canvas
const MENU_CHAR_W = 6.9
const MENU_CHROME = 28 // the panel's padding plus the row's, left and right
const MENU_SUB_CHROME = 45 // a submenu row also carries its count and its chevron
const MENU_NOTE_CHAR_W = 5.6 // a note is text-[11px]: MENU_CHAR_W scaled from 14px
const MENU_NOTE_H = 16 // the note's own line under the label

// menuChars is how many characters fit on one line of a row in a panel this wide.
const menuChars = (W, sub) => Math.max(8, Math.floor((W - MENU_CHROME - (sub ? MENU_SUB_CHROME : 0)) / MENU_CHAR_W))

// menuWidth sizes a panel to its longest label — no wider than it needs, never so
// wide that four of them side by side leave the screen. Exported for the smoke
// suite. A label longer than the ceiling wraps, which is the point: two lines of a
// pod name beats one line and an ellipsis.
export function menuWidth(actions) {
  let want = MENU_W_MIN
  for (const a of actions || []) {
    if (a.sep || a.heading) continue
    const text = Math.max((a.label || '').length * MENU_CHAR_W, (a.note || '').length * MENU_NOTE_CHAR_W)
    const need = Math.round(text) + MENU_CHROME + (a.items ? MENU_SUB_CHROME : 0)
    if (need > want) want = need
  }
  return Math.min(MENU_W_MAX, want)
}

const menuLines = (a, W) => Math.max(1, Math.ceil((a.label || '').length / menuChars(W, !!a.items)))
const menuRowHeight = (a, W) => (a.sep ? 9 : a.heading ? 22 : 30 + 21 * (menuLines(a, W) - 1) + (a.note ? MENU_NOTE_H : 0))
const menuHeight = (actions, W = MENU_W_MIN) => actions.reduce((h, a) => h + menuRowHeight(a, W), 8)

// MENU_ASYNC_PLACEHOLDER stands in for a submenu whose items are still being
// fetched, so it can be positioned before it has any. Any guess is wrong — the list
// is what is being fetched — and being wrong is cheap: the panel is repositioned
// when the items land, and clamped to the viewport either way.
const MENU_ASYNC_PLACEHOLDER = Array.from({ length: 8 }, () => ({ label: '' }))

// menuPos places the menu panel: at the pointer where it fits, pushed up and left
// where it would run off, and never taller than the room left below it. That last
// part is the one that matters — this used to clamp with a flat
// `min(y, innerHeight - 160)`, a guess made when the only menu here was a short
// node-action list. A 14-row add menu opened near the bottom hung most of itself
// below the fold, with no way to reach the rows down there.
export function menuPos(px, py, actions, vw, vh, W = MENU_W_MIN) {
  const h = menuHeight(actions, W)
  const x = Math.max(8, Math.min(px, vw - W - 8))
  const y = Math.max(8, Math.min(py, vh - h - 8))
  return { x, y, maxHeight: vh - y - 8 }
}

// submenuPos places a submenu beside the row that opened it, in viewport coords.
// Opens to the right; flips to the left when the panel would run off that edge;
// clamps upward so a row near the bottom does not open a panel below the fold,
// and caps its height to the room that leaves. Pure and exported so the smoke
// suite can check the edges without a browser — the same treatment Tooltip's
// `place` gets, and for the same reason. It takes the entries rather than a row
// count because a row is not one line tall any more: nine pods whose names wrap are
// half again as tall as nine short rows, and a panel placed for the short version
// starts too low and scrolls for no reason.
export function submenuPos(rect, actions, vw, vh, W = MENU_W_MIN) {
  const h = Math.min(menuHeight(actions, W), vh * 0.6)
  const y = Math.max(8, Math.min(rect.top - 4, vh - h - 8))
  const x = rect.right + W + 4 > vw ? rect.left - W - 4 : rect.right + 4
  return { x: Math.max(8, x), y, maxHeight: vh - y - 8 }
}

// MenuBox is the panel itself — one at every level, positioned in viewport coords.
// `fixed` rather than `absolute` is load-bearing for the nested ones: a panel
// scrolls (overflowY), and a scroll container clips *both* axes, so an absolutely
// positioned child at left:100% is laid out correctly and then clipped away, which
// is exactly how the first submenu here shipped broken. Going fixed escapes the
// clip, and is also what makes the right and bottom edges clampable at all.
const MenuBox = ({ x, y, w, maxHeight, z = 60, children }) => (
  <div
    data-menu-panel
    role="menu"
    className="fixed rounded-lg border bg-surface p-1 shadow-xl"
    style={{ left: x, top: y, width: w, zIndex: z, maxHeight, overflowY: 'auto' }}
    onClick={(e) => e.stopPropagation()}
  >
    {children}
  </div>
)

// A row that is not an action: what a submenu shows while its items are being
// fetched, when the fetch failed, and when the answer was "nothing".
const MenuNote = ({ text, tone }) => (
  <div className={`px-2.5 py-1.5 text-sm leading-snug ${tone === 'danger' ? 'text-danger' : 'text-muted'}`}>{text}</div>
)

// MenuPanel renders one panel and, recursively, whichever of its submenus is open.
// depth only feeds the z-index, so a deep panel paints over its parent.
function MenuPanel({ actions, x, y, w, maxHeight, onClose, cache, depth = 0 }) {
  const [sub, setSub] = useState(null) // { i, x, y, w, maxHeight, items, loading, error }

  // Where and how wide a submenu of `rows` goes, beside the row at `r`. Each panel
  // is sized to its own contents, so a namespace list stays narrow next to a list of
  // generated pod names.
  const place = (r, rows) => {
    const sw = menuWidth(rows)
    return { w: sw, ...submenuPos(r, rows, window.innerWidth, window.innerHeight, sw) }
  }

  const openSub = (i, a, el) => {
    const async_ = typeof a.items === 'function'
    const got = async_ ? cache.current.get(a.key) : { items: a.items }
    const r = el.getBoundingClientRect()
    setSub({ i, ...place(r, got?.items || MENU_ASYNC_PLACEHOLDER), ...(got || { loading: true }) })
    if (got || !async_) return
    // Nothing here cancels: the fetch is one HTTP GET, and a result that arrives
    // after the pointer moved on is simply cached for the next hover. When it lands
    // the panel is placed again — the guess it was opened with knew neither how many
    // rows there would be nor how wide their labels are.
    Promise.resolve().then(a.items).then(
      (items) => {
        cache.current.set(a.key, { items })
        setSub((s) => (s && s.i === i ? { ...s, ...place(r, items), items, loading: false } : s))
      },
      (err) => {
        const failed = { error: err?.message || String(err) }
        cache.current.set(a.key, failed)
        setSub((s) => (s && s.i === i ? { ...s, ...failed, loading: false } : s))
      },
    )
  }

  return (
    <MenuBox x={x} y={y} w={w} maxHeight={maxHeight} z={60 + depth}>
      {actions.map((a, i) => {
        if (a.sep) return <div key={i} className="my-1 h-px bg-border" />
        if (a.heading) return <div key={i} className="px-2.5 pb-1 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted">{a.heading}</div>
        // Hovering a leaf closes whatever submenu was open, so the pointer never
        // trails an orphaned panel down the list.
        if (!a.items) return <div key={i} onMouseEnter={() => setSub(null)}><MenuItem a={a} onClose={onClose} /></div>
        const on = sub?.i === i
        return (
          // The hover handler sits on the wrapper, not the button: a disabled
          // button swallows its own mouse events, and this row still has to be
          // able to close whatever submenu was open when the pointer reaches it.
          <div key={i} onMouseEnter={(e) => (a.disabled ? setSub(null) : openSub(i, a, e.currentTarget))}>
            <Hint text={a.help} placement="right" className="w-full" display="block">
              <button
                role="menuitem"
                disabled={a.disabled}
                onClick={(e) => (on ? setSub(null) : openSub(i, a, e.currentTarget))}
                aria-haspopup="menu" aria-expanded={on}
                className="flex w-full items-start gap-2 rounded-md px-2.5 py-1.5 text-left text-sm leading-snug text-fg hover:bg-surface2 disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-40"
              >
                {/* The label takes the free space so the count and the chevron
                    stay together against the right edge, and the counts line up
                    as a column down the menu. justify-between put the free space
                    on BOTH sides of the count, which parked each number halfway
                    between its own label and the chevron — a different place in
                    every row, which is what made the menu look broken. An async
                    submenu has no count to show until it has been opened once.
                    A long label WRAPS (see menuWidth): items-start keeps the count
                    and the chevron on its first line, where a row's own controls
                    belong, instead of centred against a two-line name. */}
                <span className="min-w-0 flex-1 break-words">{a.label}</span>
                {Array.isArray(a.items) && <span className="mt-0.5 shrink-0 tabular-nums text-[10px] text-muted">{a.items.length}</span>}
                <span className="mt-0.5 shrink-0 text-muted"><Icon.Chevron size={13} className="-rotate-90" /></span>
              </button>
            </Hint>
            {on && !a.disabled && (
              sub.loading || sub.error || !sub.items?.length ? (
                <MenuBox x={sub.x} y={sub.y} w={sub.w} maxHeight={sub.maxHeight} z={61 + depth}>
                  {sub.loading
                    ? <MenuNote text="Loading…" />
                    : sub.error
                      ? <MenuNote tone="danger" text={sub.error} />
                      : <MenuNote text={a.empty || 'Nothing here'} />}
                </MenuBox>
              ) : (
                <MenuPanel actions={sub.items} x={sub.x} y={sub.y} w={sub.w} maxHeight={sub.maxHeight}
                  onClose={onClose} cache={cache} depth={depth + 1} />
              )
            )}
          </div>
        )
      })}
    </MenuBox>
  )
}

// Exported for the browser smoke check, which drives this with real mouse events —
// the async load and the nesting only exist at hover time, so SSR cannot see them.
export function ContextMenu({ menu, onClose, actions }) {
  // One cache per open of the menu, keyed by an async entry's `key`. It dies with
  // the menu, which is what makes every right-click a fresh look at the cluster.
  const cache = useRef(new Map())
  const W = menuWidth(actions)
  const est = menuPos(menu.x, menu.y, actions, window.innerWidth, window.innerHeight, W)
  // menuPos places the panel from an estimated height, and labels that wrap ("MySQL
  // (Community)") make it taller than that — so a menu opened low on the canvas scrolled while
  // the space above it sat empty. Measure what actually rendered and lift it by the shortfall.
  const [lift, setLift] = useState(0)
  const root = useRef(null)
  useLayoutEffect(() => {
    const p = root.current?.querySelector('[data-menu-panel]')
    if (!p) return
    const short = p.scrollHeight - p.clientHeight
    if (short > 0) setLift(Math.min(short, est.y - 8))
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const y = est.y - lift
  const maxHeight = window.innerHeight - y - 8
  return createPortal(
    <div ref={root} className="fixed inset-0 z-50" onClick={onClose} onContextMenu={(e) => { e.preventDefault(); onClose() }}>
      <MenuPanel actions={actions} x={est.x} y={y} w={W} maxHeight={maxHeight} onClose={onClose} cache={cache} />
    </div>,
    document.body,
  )
}

const PROPS_KEY = 'dbcanvas-props-layout'
function loadProps() {
  try { return JSON.parse(localStorage.getItem(PROPS_KEY) || '{}') } catch { return {} }
}

function StackProperties({ liveIssues = [], overlay = false, top = 0, host, locked, lockedBy, selected, stackId, nodes, edges, frames, depByNode, patchNode, patchFrame, patchEdge, deleteNode, deleteEdge, deleteFrame, resizeFrameMembers, rebuildMongoCluster, live, deployOpen, deployments, onDeployMinimize, onWidth }) {
  // The Live tab sits above whatever the node's own panel is, so every node type has it without
  // each manager growing a tab of its own. Shown while Live is on and the node has figures.
  const [propTab, setPropTab] = useState('node')
  const liveNode = selected?.kind === 'node' ? nodes.find((x) => x.id === selected.id) : null
  const liveData = live && liveNode ? live[liveNode.id] : null
  const selNode = selected?.kind === 'node' ? nodes.find((n) => n.id === selected.id) : null
  const selDep = selNode ? depByNode[selNode.id] : null
  const wide = (selDep && selDep.state === 'running' && (selNode.type === 'intranet' || selNode.type === 'pmm' || selNode.type === 'pxc' || selNode.type === 'proxysql' || selNode.type === 'mysql' || selNode.type === 'ps' || selNode.type === 'innodb' || selNode.type === 'psmdb' || selNode.type === 'psmrs' || selNode.type === 'psm' || selNode.type === 'seaweedfs' || selNode.type === 'patroni' || selNode.type === 'haproxy' || selNode.type === 'pgbouncer' || selNode.type === 'repository' || selNode.type === 'pg' || selNode.type === 'repmgr' || selNode.type === 'pgstream' || selNode.type === 'spock' || selNode.type === 'aio' || selNode.type === 'mariadb' || selNode.type === 'mariadbrepl' || selNode.type === 'mariadbgalera' || selNode.type === 'mysqlce' || selNode.type === 'mysqlcerepl' || selNode.type === 'mysqlceinnodb')) || selected?.kind === 'frame'

  const saved = useRef(loadProps()).current
  const [docked, setDocked] = useState(saved.docked !== false)
  const [width, setWidth] = useState(saved.width || 288)
  const [flt, setFlt] = useState(saved.float || { x: Math.max(20, (typeof window !== 'undefined' ? window.innerWidth : 1200) - 500), y: 96, w: 460, h: 540 })
  const shown = onScreen(flt) // drawn and dragged from here, so a lost title bar comes back
  const drag = useRef(null)

  // give management tabs room when a running Intranet is selected (docked)
  useEffect(() => { if (wide && docked && width < 440) setWidth(440) }, [wide, docked, width])
  useEffect(() => { try { localStorage.setItem(PROPS_KEY, JSON.stringify({ docked, width, float: flt })) } catch { /* */ } }, [docked, width, flt])
  // The table view leaves the docked column's width clear rather than running under it.
  useEffect(() => { onWidth?.(docked && overlay ? width : 0) }, [docked, overlay, width, onWidth])

  useEffect(() => {
    const onMove = (e) => {
      const d = drag.current
      if (!d) return
      if (d.kind === 'w') setWidth(Math.min(680, Math.max(260, d.w0 + (d.x0 - e.clientX))))
      else if (d.kind === 'move') setFlt((f) => onScreen({ ...f, x: d.fx + (e.clientX - d.x0), y: d.fy + (e.clientY - d.y0) }))
      else if (d.kind === 'wh') setFlt((f) => ({ ...f, w: Math.max(280, d.w0 + (e.clientX - d.x0)), h: Math.max(220, d.h0 + (e.clientY - d.y0)) }))
    }
    const onUp = () => { drag.current = null }
    addEventListener('pointermove', onMove)
    addEventListener('pointerup', onUp)
    return () => { removeEventListener('pointermove', onMove); removeEventListener('pointerup', onUp) }
  }, [])

  const Header = ({ move }) => (
    <div
      className="mb-3 flex items-center justify-between"
      onPointerDown={move ? (e) => { if (e.target.closest('button')) return; drag.current = { kind: 'move', x0: e.clientX, y0: e.clientY, fx: shown.x, fy: shown.y } } : undefined}
      style={move ? { cursor: 'move' } : undefined}
    >
      <h3 className="text-sm font-semibold">Properties</h3>
      <button onClick={() => setDocked((d) => !d)} title={docked ? HELP.uiDetachPanel : HELP.uiDockPanel} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg">
        {docked ? <Icon.PopOut size={14} /> : <Icon.DockIn size={14} />}
      </button>
    </div>
  )
  // A disabled fieldset makes every field and button in it read-only in one place,
  // while someone else has control (the design setters refuse the edit as well).
  const body = (
    <fieldset disabled={locked} className="min-w-0">
      {locked && (
        <div className="mb-2 rounded-lg bg-surface2 px-2.5 py-1.5 text-xs text-muted">
          View only — {lockedBy || 'someone else'} has control.
        </div>
      )}
      {liveData && (
        <div role="tablist" aria-label="Node panel" className="mb-3 grid grid-cols-2 gap-1 rounded-lg bg-surface2 p-1">
          {[['node', 'Node'], ['live', 'Live details']].map(([id, label]) => (
            <button key={id} type="button" role="tab" aria-selected={propTab === id} onClick={() => setPropTab(id)}
              className={`rounded-md py-1 text-xs font-medium transition ${propTab === id ? 'bg-surface text-fg shadow' : 'text-muted'}`}>{label}</button>
          ))}
        </div>
      )}
      {liveData && propTab === 'live' ? (
        <div className="space-y-2 text-sm">
          <div className="text-sm font-semibold">{liveNode.label}</div>
          <LiveDetailsBody node={liveNode} frame={liveNode.frameId ? frames.find((f) => f.id === liveNode.frameId) : null} data={liveData} />
          {liveData.role && <PMMLinks node={liveNode} frame={liveNode.frameId ? frames.find((f) => f.id === liveNode.frameId) : null} nodes={nodes} depByNode={depByNode} />}
          {liveData.role && <ErrorLogTail stackId={stackId} nodeId={liveNode.id} />}
        </div>
      ) : (
        <Body liveIssues={liveIssues} selected={selected} stackId={stackId} nodes={nodes} edges={edges} frames={frames} depByNode={depByNode} patchNode={patchNode} patchFrame={patchFrame} patchEdge={patchEdge} deleteNode={deleteNode} deleteEdge={deleteEdge} deleteFrame={deleteFrame} resizeFrameMembers={resizeFrameMembers} rebuildMongoCluster={rebuildMongoCluster} />
      )}
    </fieldset>
  )

  // Docked deployment console lives at the bottom of this column (under Properties).
  const deployConsole = deployOpen && (
    <DeploymentConsole deployments={deployments} nodes={nodes} onMinimize={onDeployMinimize} inline columnWidth={width} host={host} />
  )

  if (docked) {
    return (
      // Glass floats the docked column over the canvas's right edge, below the toolbar.
      // It sizes to its content there, up to the canvas's height, so an empty
      // Properties is a small card and not a column hiding the right of the design.
      <div className={overlay ? 'absolute right-3 z-30 flex flex-col gap-3' : 'relative flex shrink-0 flex-col gap-4'}
        style={overlay ? { width, top: top || 12, maxHeight: `calc(100% - ${(top || 12) + 12}px)` } : { width }}>
        <div
          onPointerDown={(e) => { drag.current = { kind: 'w', x0: e.clientX, w0: width } }}
          className="absolute left-0 top-0 z-10 h-full w-1.5 -translate-x-1 cursor-ew-resize hover:bg-primary"
          title={HELP.uiDragToResize}
        />
        <div className={`min-h-0 overflow-auto border bg-surface p-4 ${overlay ? 'rounded-2xl shadow-2xl' : 'flex-1 rounded-xl'}`}>
          <Header move={false} />
          {body}
        </div>
        {deployConsole}
      </div>
    )
  }
  return (
    <>
      {createPortal(
        <div className="ui-card fixed z-40 flex flex-col overflow-hidden rounded-xl border bg-surface shadow-2xl"
          style={{ left: shown.x, top: shown.y, width: shown.w, height: shown.h }}>
          <div className="flex-1 overflow-auto p-4">
            <Header move />
            {body}
          </div>
          <div
            onPointerDown={(e) => { drag.current = { kind: 'wh', x0: e.clientX, y0: e.clientY, w0: flt.w, h0: flt.h } }}
            className="absolute bottom-0 right-0 h-4 w-4 cursor-nwse-resize text-muted"
          >
            <svg viewBox="0 0 10 10" className="h-full w-full"><path d="M9 1 L1 9 M9 5 L5 9" stroke="currentColor" fill="none" /></svg>
          </div>
        </div>,
        // Into the designer's window, not <body> — see DeploymentConsole.
        host || document.body,
      )}
      {/* Properties is detached, so the docked console can't sit under it — pin it
          to the right-column bottom instead (handled by DeploymentConsole). */}
      {deployOpen && (
        <DeploymentConsole deployments={deployments} nodes={nodes} onMinimize={onDeployMinimize} columnWidth={width} host={host} />
      )}
    </>
  )
}

// RunsAsVMCtx says whether the selected node or cluster runs as a VM, for the forms that size or
// describe it differently then (VMSizeFields). Body provides it.
const RunsAsVMCtx = createContext(false)

// Body is the selected item's form, under the architecture it runs on (components/ArchField.jsx)
// and, for the types that may run as a VM, where it runs (components/RuntimeField.jsx) — which
// no form draws itself.
function Body(props) {
  const { selected, nodes, frames, depByNode, patchNode, patchFrame, liveIssues } = props
  const form = <BodyForm {...props} />
  if (!selected || (selected.kind !== 'node' && selected.kind !== 'frame')) return form
  const mine = (liveIssues || []).filter((i) => i.subject === selected.id && i.level !== 'info')
  let arch = null
  let runtime = null
  let runsAsVM = false
  if (selected.kind === 'frame') {
    const f = frames.find((x) => x.id === selected.id)
    if (f) {
      const deployed = nodes.some((n) => n.frameId === f.id && depByNode[n.id])
      runsAsVM = f.runtime === 'vm'
      arch = <ArchField obj={f} vm={runsAsVM} deployed={deployed} onChange={(a) => patchFrame(f.id, { arch: a })} />
      runtime = <>
        <RuntimeField obj={f} deployed={deployed} onChange={(r) => patchFrame(f.id, { runtime: r })} />
        <SELinuxField obj={f} deployed={deployed} onChange={(m) => patchFrame(f.id, { selinux: m })} />
      </>
    }
  } else {
    const n = nodes.find((x) => x.id === selected.id)
    if (n) {
      const f = n.frameId ? frames.find((x) => x.id === n.frameId) : null
      runsAsVM = (n.runtime || (f ? f.runtime : '') || '') === 'vm'
      arch = <ArchField obj={n} vm={runsAsVM} member={f ? (f.arch || '') : undefined} deployed={!!depByNode[n.id]}
        onChange={(a) => patchNode(n.id, { arch: a })} />
      runtime = <>
        <RuntimeField obj={n} member={f ? (f.runtime || '') : undefined} deployed={!!depByNode[n.id]}
          onChange={(r) => patchNode(n.id, { runtime: r })} />
        <SELinuxField obj={n} member={f ? (f.selinux || '') : undefined} memberRuntime={f ? (f.runtime || '') : undefined}
          deployed={!!depByNode[n.id]} onChange={(m) => patchNode(n.id, { selinux: m })} />
      </>
    }
  }
  return <>{mine.length > 0 && <SubjectIssues issues={mine} />}{arch && <div className="mb-3">{arch}</div>}{runtime && <div className="mb-3">{runtime}</div>}<RunsAsVMCtx.Provider value={runsAsVM}>{form}</RunsAsVMCtx.Provider></>
}

// SubjectIssues are the server's validation issues for the selected node or cluster.
function SubjectIssues({ issues }) {
  return (
    <ul className="mb-3 space-y-1" data-subject-issues="">
      {issues.map((it, i) => (
        <li key={i} className={`rounded-md border px-2 py-1 text-xs ${it.level === 'error' ? 'border-danger/30 bg-danger/10 text-danger' : 'border-warning/30 bg-warning/10 text-warning'}`}>
          {it.message}
        </li>
      ))}
    </ul>
  )
}

// IssueDot marks a canvas item the server's validation has an error for.
function IssueDot() {
  return <span aria-label="Has validation errors" title="Has validation errors — select it to see them" className="inline-block h-2 w-2 shrink-0 rounded-full bg-danger" />
}

function BodyForm({ selected, stackId, nodes, edges, frames, depByNode, patchNode, patchFrame, patchEdge, deleteNode, deleteEdge, deleteFrame, resizeFrameMembers, rebuildMongoCluster }) {
  // "or cluster" rather than a list: this component edits fourteen frame types now, and
  // the empty state named only the first one for a long time after that stopped being true.
  if (!selected) return <p className="text-sm text-muted">Select a node, link or cluster to edit it. Right-click the canvas to add one.</p>

  if (selected.kind === 'frame') {
    const f = frames.find((x) => x.id === selected.id)
    if (!f) return null
    const frameNodes = nodes.filter((n) => n.frameId === f.id)
    const deployed = frameNodes.some((n) => depByNode[n.id])
    const running = frameNodes.some((n) => depByNode[n.id]?.state === 'running')
    if (f.type === 'proxysql') {
      return <ProxySQLFrameForm frame={f} nodes={nodes} frames={frames} edges={edges} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'mysql') {
      return <MySQLFrameForm frame={f} stackId={stackId} nodes={nodes} frames={frames} edges={edges} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} running={running} />
    }
    if (f.type === 'innodb') {
      return <InnoDBFrameForm frame={f} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'mariadbrepl') {
      return <MariaDBFrameForm frame={f} stackId={stackId} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} running={running} />
    }
    if (f.type === 'mariadbgalera') {
      return <MariaDBGaleraFrameForm frame={f} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'mysqlcerepl') {
      return <MySQLCEFrameForm frame={f} stackId={stackId} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} running={running}
        encryption={<KeyringFileFields obj={f} patch={(p) => patchFrame(f.id, p)} deployed={deployed} major={f.mysqlceMajor || '8.4'} version={f.mysqlceVersion || ''} cluster />}
        backup={<XtraBackupOptions v={f} nodes={nodes} patch={(p) => patchFrame(f.id, p)} />} />
    }
    if (f.type === 'mysqlceinnodb') {
      return <MySQLCEInnoDBFrameForm frame={f} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'psmdb') {
      return <MongoDBFrameForm frame={f} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} rebuildCluster={rebuildMongoCluster} deployed={deployed} />
    }
    if (f.type === 'psmrs') {
      return <PSMRSFrameForm frame={f} nodes={nodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'patroni') {
      return <PatroniFrameForm frame={f} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed}
        standbyOf={patroniStandbySourceOf(f.id, edges, frames)}
        standbys={frames.filter((x) => patroniStandbySourceOf(x.id, edges, frames)?.id === f.id)} />
    }
    if (f.type === 'pgstream') {
      return <PGStreamFrameForm frame={f} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'repmgr') {
      return <RepmgrFrameForm frame={f} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'spock') {
      return <SpockFrameForm frame={f} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'valkeycluster') {
      return <ValkeyClusterFrameForm frame={f} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} resizeTo={(n) => resizeFrameMembers?.(f.id, n)} />
    }
    if (f.type === 'kubeadm') {
      return <KubeadmFrameForm frame={f} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} />
    }
    if (f.type === 'k3d') {
      return <K3DFrameForm frame={f} nodes={nodes} frames={frames} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed}
        replRole={k8sReplRoleOf(f.id, edges, frames)} replSource={k8sReplSourceOf(f.id, edges, frames)}
        replSslReplicas={k8sReplSslReplicasOf(f.id, edges, frames)} />
    }
    return <PXCFrameForm frame={f} stackId={stackId} nodes={nodes} frameNodes={frameNodes} patchFrame={patchFrame} deleteFrame={deleteFrame} deployed={deployed} running={running} />
  }

  if (selected.kind === 'node') {
    const n = nodes.find((x) => x.id === selected.id)
    if (!n) return null
    const dep = depByNode[n.id]
    const deployed = !!dep

    // Standalone MariaDB / MySQL Community nodes.
    // Once running these show the manager, not the design form — same as `ps`.
    // MySQLManager reads mysqlConfig's keys, and mariadbConfig carries the same
    // JSON tags for every one of them (the two it lacks, dirAuth and vault, are
    // features MariaDB does not offer here and render falsy).
    if (n.type === 'mariadb') {
      if (dep && dep.state === 'running') {
        return <MySQLManager stackId={stackId} nodeId={n.id} engine={n.type} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <MariaDBNodeForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} deployed={deployed} />
    }
    if (n.type === 'mysqlce') {
      if (dep && dep.state === 'running') {
        return <MySQLManager stackId={stackId} nodeId={n.id} engine={n.type} dep={dep} onDeleteNode={() => deleteNode(n.id)} xb={n.useXtraBackup ? { scope: 'nodes', id: n.id } : null} />
      }
      return <MySQLCENodeForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} deployed={deployed}
        encryption={<KeyringFileFields obj={n} patch={(p) => patchNode(n.id, p)} deployed={deployed} major={n.mysqlceMajor || '8.4'} version={n.mysqlceVersion || ''} />}
        backup={<XtraBackupOptions v={n} nodes={nodes} patch={(p) => patchNode(n.id, p)} />} />
    }
    // Members of the four upstream cluster kinds. Replication members carry a role;
    // Galera and Group Replication members do not (both are multi-master).
    if (n.type === 'mariadbrepl' || n.type === 'mariadbgalera' || n.type === 'mysqlcerepl' || n.type === 'mysqlceinnodb') {
      if (dep && dep.state === 'running') {
        // The InnoDB/GR members record innodbConfig, so they get the manager that
        // understands it (cluster topology, group name, Router RW/RO ports).
        const fr = frames.find((x) => x.id === n.frameId)
        return n.type === 'mysqlceinnodb'
          ? <InnoDBManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
          : <MySQLManager stackId={stackId} nodeId={n.id} engine={n.type} dep={dep} onDeleteNode={() => deleteNode(n.id)}
              xb={n.type === 'mysqlcerepl' && fr?.useXtraBackup ? { scope: 'frames', id: fr.id } : null} />
      }
      return (
        <UpstreamMemberForm
          node={n} frame={frames.find((fr) => fr.id === n.frameId)}
          patchNode={patchNode} deleteNode={deleteNode} deployed={deployed}
          roles={n.type === 'mariadbrepl' || n.type === 'mysqlcerepl'}
        />
      )
    }

    // PXC cluster member node.
    if (n.type === 'pxc') {
      if (dep && dep.state === 'running') {
        const fr = frames.find((x) => x.id === n.frameId)
        return <PXCManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} xb={fr?.useXtraBackup ? { scope: 'frames', id: fr.id } : null} />
      }
      return <PXCNodeForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} nodes={nodes} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // MySQL replication member node.
    if (n.type === 'mysql') {
      if (dep && dep.state === 'running') {
        const fr = frames.find((x) => x.id === n.frameId)
        return <MySQLManager stackId={stackId} nodeId={n.id} engine={n.type} dep={dep} onDeleteNode={() => deleteNode(n.id)} xb={fr?.useXtraBackup ? { scope: 'frames', id: fr.id } : null} />
      }
      return <MySQLMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} nodes={nodes} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // InnoDB Cluster / GR member node.
    if (n.type === 'innodb') {
      if (dep && dep.state === 'running') {
        return <InnoDBManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <InnoDBMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // PS MongoDB sharded-cluster member node.
    if (n.type === 'psmdb') {
      if (dep && dep.state === 'running') {
        return <MongoDBManager stackId={stackId} nodeId={n.id} frameId={n.frameId} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <MongoDBMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // PS MongoDB replica-set member node.
    if (n.type === 'psmrs') {
      if (dep && dep.state === 'running') {
        return <MongoDBManager stackId={stackId} nodeId={n.id} frameId={n.frameId} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PSMRSMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // Standalone PS MongoDB node.
    if (n.type === 'psm') {
      if (dep && dep.state === 'running') {
        return <MongoDBManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PSMStandaloneForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }

    // Patroni PostgreSQL cluster member node.
    if (n.type === 'patroni') {
      if (dep && dep.state === 'running') {
        return <PatroniManager stackId={stackId} nodeId={n.id} frame={frames.find((fr) => fr.id === n.frameId)} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PatroniMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // Streaming replication member node.
    if (n.type === 'pgstream') {
      if (dep && dep.state === 'running') {
        return <PGStreamManager stackId={stackId} nodeId={n.id} frame={frames.find((fr) => fr.id === n.frameId)} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PGStreamMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }
    // repmgr PostgreSQL cluster member node.
    if (n.type === 'repmgr') {
      if (dep && dep.state === 'running') {
        return <RepmgrManager stackId={stackId} nodeId={n.id} frame={frames.find((fr) => fr.id === n.frameId)} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <RepmgrMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }
    // Spock cluster member node.
    if (n.type === 'spock') {
      if (dep && dep.state === 'running') {
        return <SpockManager stackId={stackId} nodeId={n.id} frame={frames.find((fr) => fr.id === n.frameId)} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <SpockMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }
    // k3s node inside a K3D cluster frame.
    if (n.type === 'k3d') {
      if (dep && dep.state === 'running') {
        return <K3DManager stackId={stackId} nodeId={n.id} frame={frames.find((fr) => fr.id === n.frameId)} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <K3DMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} frameNodes={nodes.filter((x) => x.frameId === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }
    // A node of a Kubeadm cluster frame: the design form, or once deployed what it is and what to
    // run on it.
    if (n.type === 'kubeadm') {
      return <KubeadmMemberForm stackId={stackId} node={n} frame={frames.find((fr) => fr.id === n.frameId)} frameNodes={nodes.filter((x) => x.frameId === n.frameId)}
        patchNode={patchNode} dep={dep} deployed={deployed} onDeleteNode={() => deleteNode(n.id)} />
    }
    // Valkey cluster member node.
    if (n.type === 'valkeycluster') {
      if (dep && dep.state === 'running') {
        return <ValkeyManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <ValkeyClusterMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
    }

    // HAProxy node (load balancer for a Patroni cluster).
    if (n.type === 'haproxy') {
      if (dep && dep.state === 'running') {
        return <HAProxyManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <HAProxyForm node={n} nodes={nodes} frames={frames} edges={edges} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }

    // PgBouncer node (connection pooler for a PostgreSQL node or cluster).
    if (n.type === 'pgbouncer') {
      if (dep && dep.state === 'running') {
        return <PgBouncerManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PgBouncerForm node={n} nodes={nodes} frames={frames} edges={edges} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }

    // Percona Orchestrator node (topology visualization / failure detection). Not
    // linked via a canvas edge — MySQL replication frames point at it through
    // their own "Monitored by (Orchestrator)" picker instead.
    if (n.type === 'orchestrator') {
      if (dep && dep.state === 'running') {
        return <OrchestratorManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <OrchestratorForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }

    // All-in-One node: one container, many database instances. Running → the
    // instance console (start/stop/logs per instance or per cluster).
    if (n.type === 'aio') {
      if (dep && dep.state === 'running') {
        return <AllInOneManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <AllInOneForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }

    const def = NODE_TYPES[n.type] || NODE_TYPES.intranet

    // Deployed + running Intranet → full management console.
    if (dep && dep.state === 'running' && n.type === 'intranet') {
      return <IntranetManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
    }
    // Samba AD DC singleton node.
    if (n.type === 'sambaad') {
      if (dep && dep.state === 'running') {
        return <SambaManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <SambaForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Deployed + running PMM → PMM management console.
    if (dep && dep.state === 'running' && n.type === 'pmm') {
      return <PMMManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
    }
    // Deployed + running ProxySQL → ProxySQL management console.
    if (dep && dep.state === 'running' && n.type === 'proxysql') {
      return <ProxySQLManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
    }
    // ProxySQL (not yet running): a cluster member shows the per-member form; a
    // standalone node shows the full options form.
    if (n.type === 'proxysql') {
      if (n.frameId) {
        return <ProxySQLFrameMemberForm node={n} frame={frames.find((fr) => fr.id === n.frameId)} patchNode={patchNode} dep={dep} deployed={deployed} />
      }
      return <ProxySQLForm node={n} nodes={nodes} frames={frames} edges={edges} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Standalone Percona Server node.
    if (n.type === 'ps') {
      if (dep && dep.state === 'running') {
        return <MySQLManager stackId={stackId} nodeId={n.id} engine={n.type} dep={dep} onDeleteNode={() => deleteNode(n.id)} xb={n.useXtraBackup ? { scope: 'nodes', id: n.id } : null} />
      }
      return <PerconaServerForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Standalone PostgreSQL node.
    if (n.type === 'pg') {
      if (dep && dep.state === 'running') {
        return <PGManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PostgreSQLForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // SeaweedFS object-storage node.
    if (n.type === 'seaweedfs') {
      if (dep && dep.state === 'running') {
        return <SeaweedFSManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <SeaweedFSForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Ceph block-storage node (volumes for K3D frames).
    if (n.type === 'ceph') {
      if (dep && dep.state === 'running') return <CephManager stackId={stackId} nodeId={n.id} dep={dep} />
      return <CephForm node={n} nodes={nodes} frames={frames} patchNode={patchNode} dep={dep} deployed={deployed} />
    }
    // A node type DBCanvas no longer has (Watchtower), from a design saved before it was
    // removed: say so, and offer the one thing left to do with it.
    if (n.type === 'watchtower') {
      return (
        <div className="space-y-3">
          <span className="text-sm font-semibold">{n.label}</span>
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
            Watchtower is no longer supported. Delete this node; the stack will not deploy while it is on the canvas.
          </div>
          <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
            <Icon.Trash size={16} /> Delete node
          </Button>
        </div>
      )
    }
    // OpenBao secrets-manager node (Vault-compatible KMS for Percona encryption).
    if (n.type === 'openbao') {
      if (dep && dep.state === 'running') {
        return <OpenBaoManager dep={dep} stackId={stackId} nodeId={n.id} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <OpenBaoForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Keycloak singleton node (OIDC identity provider).
    if (n.type === 'keycloak') {
      if (dep && dep.state === 'running') {
        return <KeycloakManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <KeycloakForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // VNC desktop node.
    if (n.type === 'vnc') {
      if (dep && dep.state === 'running') {
        return <VNCManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <VNCForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Standalone Valkey node.
    if (n.type === 'valkey') {
      if (dep && dep.state === 'running') {
        return <ValkeyManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <ValkeyForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Repository node — mirror + registry other nodes install from.
    if (n.type === 'repository') {
      if (dep && dep.state === 'running') {
        return <RepositoryManager stackId={stackId} nodeId={n.id} dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <RepositoryForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // PMM 2 node — end of life, a version and nothing else.
    if (n.type === 'pmm2') {
      if (dep && dep.state === 'running') {
        return <PMM2Manager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PMM2Form node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Linux Client node — a bare OS host with no product installed.
    if (n.type === 'linuxclient') {
      if (dep && dep.state === 'running') {
        return <LinuxClientManager dep={dep} stackId={stackId} onDeleteNode={() => deleteNode(n.id)} />
      }
      // frames: the Kubernetes clusters on the canvas decide which kubectl this node installs.
      return <LinuxClientForm node={n} nodes={nodes} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} frames={frames} />
    }
    // MClusterAdmin node — the MongoDB administration panel.
    if (n.type === 'mclusteradmin') {
      if (dep && dep.state === 'running') {
        return <MClusterAdminManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <MClusterAdminForm node={n} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Support Sim node — the MongoDB Vector Search Support Desk.
    if (n.type === 'supportsim') {
      if (dep && dep.state === 'running') {
        return <SupportSimManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <SupportSimForm node={n} nodes={nodes} frames={frames} edges={edges} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // pgvector Support Sim node — the same desk on PostgreSQL.
    if (n.type === 'pgvectorsim') {
      if (dep && dep.state === 'running') {
        return <PGVectorSimManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <PGVectorSimForm node={n} nodes={nodes} frames={frames} edges={edges} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    // Stock Market Sim node — the CRUD + report stock-exchange app. Its form
    // takes stackId because, uniquely, it can test a database connection before
    // the node is deployed.
    if (n.type === 'stocksim') {
      if (dep && dep.state === 'running') {
        return <StockSimManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <StockSimForm node={n} nodes={nodes} frames={frames} edges={edges} stackId={stackId} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    if (n.type === 'pagerpanic') {
      if (dep && dep.state === 'running') return <PagerPanicManager dep={dep} stackId={stackId} nodeId={n.id} onDeleteNode={() => deleteNode(n.id)} />
      return <PagerPanicForm node={n} nodes={nodes} frames={frames} edges={edges} deleteNode={deleteNode} dep={dep} />
    }
    if (n.type === 'perfsim') {
      if (dep && dep.state === 'running') return <PerfSimManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      return <PerfSimForm node={n} nodes={nodes} frames={frames} edges={edges} stackId={stackId} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    if (n.type === 'ledgersim') {
      if (dep && dep.state === 'running') {
        return <LedgerSimManager dep={dep} onDeleteNode={() => deleteNode(n.id)} />
      }
      return <LedgerSimForm node={n} nodes={nodes} frames={frames} edges={edges} stackId={stackId} patchNode={patchNode} deleteNode={deleteNode} dep={dep} deployed={deployed} />
    }
    return (
      <div className="space-y-3">
        {dep && (
          <div className="flex items-center justify-between rounded-lg bg-surface2 px-3 py-2 text-sm">
            <span className="text-muted">Deployment</span>
            <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
          </div>
        )}
        <Field label="Label" help={HELP.label}>
          <input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} />
        </Field>
        <Field label="Type" help={HELP.nodeType}>
          <input className={`${inputCls} opacity-70`} value={def.label} readOnly />
        </Field>
        <Field label="Operating system" help={HELP.os} hint={deployed ? 'Locked — the node is deployed.' : 'Locked once the stack is deployed.'}>
          <select
            className={`${inputCls} ${deployed ? 'opacity-70' : ''}`}
            value={n.os}
            disabled={deployed}
            onChange={(e) => patchNode(n.id, { os: e.target.value })}
          >
            {def.osOptions.map((o) => (
              <option key={o.id} value={o.id}>{o.label}</option>
            ))}
          </select>
        </Field>
        {n.type === 'pmm' && <PMMOptions n={n} nodes={nodes} patchNode={patchNode} deployed={deployed} />}
        {!deployed && <p className="text-xs text-muted">Management tabs (LDAP, email, certificate, credentials, terminal) appear here after deploy.</p>}
        <Button variant="danger" size="sm" className="w-full" onClick={() => deleteNode(n.id)}>
          <Icon.Trash size={16} /> Delete node
        </Button>
      </div>
    )
  }

  const ed = edges.find((x) => x.id === selected.id)
  if (!ed) return null
  if (isReplEdge(ed)) {
    return <ReplicationLinkForm ed={ed} nodes={nodes} frames={frames} patchEdge={patchEdge} deleteEdge={deleteEdge}
      stackId={stackId} depByNode={depByNode} />
  }
  // An association line, and the separator says so: ↔, not →. Which end was drawn
  // first is an artifact of the gesture — everything that reads these edges walks
  // them undirected — so an arrow here would assert an order that means nothing.
  return (
    <div className="space-y-3">
      <div className="text-sm font-semibold">Association link</div>
      <div className="rounded-lg bg-surface2 px-3 py-2 text-sm">
        <span className="font-mono text-xs">{ed.from.node}.{ed.from.port}</span>
        <span className="mx-1 text-muted">↔</span>
        <span className="font-mono text-xs">{ed.to.node}.{ed.to.port}</span>
      </div>
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteEdge(ed.id)}>
        <Icon.Trash size={16} /> Delete link
      </Button>
    </div>
  )
}

// ReplicationLinkForm edits a cross-cluster replication link: switch between async
// (either direction) and bidirectional, or delete it. Changes take effect on the
// next Deploy (replication is reconciled at deploy time). Options are anchored to a
// stable node pair (sorted ids) so the active choice doesn't jump when reversed.
export function ReplicationLinkForm({ ed, nodes, frames, patchEdge, deleteEdge, stackId, depByNode }) {
  const ends = { [ed.from.node]: ed.from, [ed.to.node]: ed.to }
  const [idA, idB] = [ed.from.node, ed.to.node].sort()
  const endA = ends[idA]
  const endB = ends[idB]
  // A link between two frames has frame ids at its ends, not node ids: two Kubernetes
  // clusters, or two Patroni clusters (a standby link).
  const frameOf = (id) => (frames || []).find((f) => f.id === id)
  const patroni = frameOf(ed.from.node)?.type === 'patroni' && frameOf(ed.to.node)?.type === 'patroni'
  const k8sPG = k8sPGStandbyPair(frameOf(ed.from.node), frameOf(ed.to.node))
  const k8s = !patroni && (frames || []).some((f) => f.id === ed.from.node)
  const labelOf = (id) =>
    nodes.find((n) => n.id === id)?.label || (frames || []).find((f) => f.id === id)?.label || id
  const lA = labelOf(idA)
  const lB = labelOf(idB)
  const current = ed.type === 'bidir' ? 'bidir' : (ed.from.node === idA ? 'ab' : 'ba')
  const opts = [
    { key: 'ab', label: `${lA} → ${lB}`, hint: 'async', apply: () => patchEdge(ed.id, { type: 'async', from: endA, to: endB }) },
    { key: 'ba', label: `${lB} → ${lA}`, hint: 'async', apply: () => patchEdge(ed.id, { type: 'async', from: endB, to: endA }) },
    ...(k8s || patroni ? [] : [{ key: 'bidir', label: `${lA} ↔ ${lB}`, hint: 'bidirectional', apply: () => patchEdge(ed.id, { type: 'bidir' }) }]),
  ]
  if (patroni || k8sPG) {
    return <PatroniStandbyLinkForm ed={ed} opts={opts} current={current} frames={frames} nodes={nodes}
      deleteEdge={deleteEdge} stackId={stackId} depByNode={depByNode} kubernetes={k8sPG} />
  }
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Replication link</span>
        <Badge tone="success">{ed.type === 'bidir' ? 'bidirectional' : 'async'}</Badge>
      </div>
      {k8s ? (
        <p className="text-xs text-muted">
          Cross-cluster replication between two PXC-operator Kubernetes clusters. The arrow points from source to
          replica. On the next Deploy the replica is restored from a backup of the source — <span className="font-semibold">replacing
          its data</span> — and then follows it read-only. Reversing the arrow re-seeds the other way.
        </p>
      ) : (
        <p className="text-xs text-muted">
          Cross-cluster replication between two cluster members. The arrow points from source to replica;
          bidirectional makes each a replica of the other. Applied (and reconciled) on the next Deploy.
        </p>
      )}
      <div className="space-y-2">
        {opts.map((o) => (
          <button key={o.key} onClick={o.apply}
            className={`flex w-full items-center justify-between rounded-lg border px-3 py-2 text-sm ${current === o.key ? 'border-primary bg-primary/10' : 'hover:border-primary hover:bg-primary/5'}`}>
            <span className="font-mono">{o.label}</span>
            <span className="text-[11px] text-muted">{o.hint}</span>
          </button>
        ))}
      </div>
      {ed.type === 'bidir' && (
        <div className="rounded-lg border border-warning/30 bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          Bidirectional replication is multi-writer — avoid writing the same rows on both sides.
        </div>
      )}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteEdge(ed.id)}>
        <Icon.Trash size={16} /> Delete replication link
      </Button>
    </div>
  )
}

// PatroniStandbyLinkForm is the properties panel of a link between two Patroni clusters: which
// way it points (the arrow is at the standby), and Promote once the standby is deployed.
function PatroniStandbyLinkForm({ ed, opts, current, frames, nodes, deleteEdge, stackId, depByNode, kubernetes }) {
  const src = frames.find((f) => f.id === ed.from.node)
  const dst = frames.find((f) => f.id === ed.to.node)
  const dstDeployed = nodes.some((n) => n.frameId === dst?.id && depByNode?.[n.id])
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  async function promote() {
    setBusy(true)
    setMsg('')
    try {
      if (kubernetes) await k3dPGPromote(stackId, dst.id)
      else await patroniApi(stackId, dst.id).promote()
      deleteEdge(ed.id) // the server removed it from the design too
    } catch (e) {
      setMsg(e.message || String(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">Standby cluster link</span>
        <Badge tone="success">standby</Badge>
      </div>
      {kubernetes ? (
        <p className="text-xs text-muted">
          <span className="font-semibold">{dst?.label}</span> is a standby cluster of <span className="font-semibold">{src?.label}</span>,
          both on the Percona Operator for PostgreSQL: it streams from {src?.label}'s primary (a LoadBalancer, with {src?.label}'s root CA
          copied in) and, when both back up to the same SeaweedFS bucket, also reads its pgBackRest repository. It is read-only until
          promoted. A standby that was already deployed is <span className="font-semibold">deleted with its volumes and created again</span> on
          the next Deploy. Deleting the link and deploying promotes it.
        </p>
      ) : (
        <p className="text-xs text-muted">
          <span className="font-semibold">{dst?.label}</span> is a standby cluster of <span className="font-semibold">{src?.label}</span>:
          its leader streams from {src?.label}'s members and its own members replicate from it. It is read-only until promoted.
          A standby that was already deployed is <span className="font-semibold">rebuilt as a copy of the source</span> on the next
          Deploy, replacing its data. Deleting the link and deploying promotes it.
        </p>
      )}
      <div className="space-y-2">
        {opts.map((o) => (
          <button key={o.key} onClick={o.apply}
            className={`flex w-full items-center justify-between rounded-lg border px-3 py-2 text-sm ${current === o.key ? 'border-primary bg-primary/10' : 'hover:border-primary hover:bg-primary/5'}`}>
            <span className="font-mono">{o.label}</span>
            <span className="text-[11px] text-muted">source → standby</span>
          </button>
        ))}
      </div>
      {dstDeployed && (
        <ConfirmButton variant="secondary" size="sm" className="w-full" disabled={busy} onConfirm={promote}
          confirmLabel={`Promote ${dst?.label}?`}>
          Promote {dst?.label} now
        </ConfirmButton>
      )}
      {msg && <p className="text-xs text-danger">{msg}</p>}
      <Button variant="danger" size="sm" className="w-full" onClick={() => deleteEdge(ed.id)}>
        <Icon.Trash size={16} /> Delete standby link
      </Button>
    </div>
  )
}

// ReplicationLinkModal asks for the direction/type when a replication link is drawn
// between two cluster members (PXC or Percona Server, in different frames).
export function ReplicationLinkModal({ prompt, nodes, frames, onClose, onChoose }) {
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="w-full max-w-sm rounded-xl border bg-surface p-5 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <ReplicationLinkChoices prompt={prompt} nodes={nodes} frames={frames} onClose={onClose} onChoose={onChoose} />
      </div>
    </div>,
    document.body,
  )
}

// ReplicationLinkChoices is the dialog's contents, separated from the portal that positions it:
// react-dom's server renderer cannot render a portal at all, and this is the half worth checking
// off-browser — which labels it reads, and which directions it offers.
export function ReplicationLinkChoices({ prompt, nodes, frames, onClose, onChoose }) {
  const { e1, e2 } = prompt
  // Two shapes reach this dialog. Between cluster *members* the endpoints are nodes and the
  // parenthetical says which cluster each is in; between two Kubernetes *frames* the endpoint
  // IS the cluster, so there is nothing to qualify it with. See tryConnect.
  const patroni = prompt.kind === 'patroni' || prompt.kind === 'k8s-pg'
  const k8s = prompt.kind === 'k8s' || patroni
  const node = (id) => nodes.find((n) => n.id === id)
  const frame = (id) => frames.find((f) => f.id === id)
  const n1 = node(e1.node)
  const n2 = node(e2.node)
  const frameLabel = (n) => frames.find((f) => f.id === n?.frameId)?.label || ''
  const l1 = (k8s ? frame(e1.node)?.label : n1?.label) || 'node'
  const l2 = (k8s ? frame(e2.node)?.label : n2?.label) || 'node'
  const opts = [
    { from: e1, to: e2, mode: 'async', label: `${l1} → ${l2}`, hint: patroni ? `${l2} is the standby` : 'async — replica reads from source' },
    { from: e2, to: e1, mode: 'async', label: `${l2} → ${l1}`, hint: patroni ? `${l1} is the standby` : 'async — replica reads from source' },
    // Bidirectional is a MySQL-family-only option. The PXC operator holds a cluster that carries
    // an inbound channel read-only, so two-way between operator clusters has nowhere to write.
    ...(k8s ? [] : [{ from: e1, to: e2, mode: 'bidir', label: `${l1} ↔ ${l2}`, hint: 'bidirectional — each replicates from the other' }]),
  ]
  return (
    <>
        <h3 className="mb-1 text-sm font-semibold">{patroni ? 'Set up a standby cluster' : 'Set up replication'}</h3>
        {patroni ? (
          <p className="mb-3 text-xs text-muted">
            Between the {prompt.kind === 'k8s-pg' ? 'Percona PostgreSQL operator' : 'Patroni'} clusters <span className="font-semibold">{l1}</span> and <span className="font-semibold">{l2}</span>.
            The arrow points at the standby: its leader streams from the source and it takes no writes until promoted. A standby
            that is already deployed is <span className="font-semibold">rebuilt as a copy of the source</span> on the next Deploy.
          </p>
        ) : k8s ? (
          <p className="mb-3 text-xs text-muted">
            Between the Kubernetes clusters <span className="font-semibold">{l1}</span> and <span className="font-semibold">{l2}</span>.
            On deploy, the replica is <span className="font-semibold">restored from a backup of the source</span> — replacing whatever
            is in it — and the operator then holds it read-only. The source's database pods get a per-pod LoadBalancer so the replica
            can reach them.
          </p>
        ) : (
          <p className="mb-3 text-xs text-muted">
            Between <span className="font-semibold">{l1}</span> ({frameLabel(n1)}) and <span className="font-semibold">{l2}</span> ({frameLabel(n2)}).
            Configured at deploy time (GTID auto-position when both clusters use GTID, else binlog file/position).
          </p>
        )}
        <div className="space-y-2">
          {opts.map((o, i) => (
            <button key={i} onClick={() => onChoose(o.from, o.to, o.mode)}
              className="flex w-full items-center justify-between rounded-lg border px-3 py-2 text-left text-sm hover:border-primary hover:bg-primary/10">
              <span className="font-mono">{o.label}</span>
              <span className="ml-2 text-[11px] text-muted">{o.hint}</span>
            </button>
          ))}
        </div>
        <div className="mt-4 flex justify-end">
          <Button variant="ghost" size="sm" onClick={onClose}>Cancel</Button>
        </div>
    </>
  )
}
