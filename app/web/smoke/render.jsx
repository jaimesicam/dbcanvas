// smoke/render.jsx — a render smoke test for the All-in-One components.
//
// Why this exists: `Icon.ChevronDown` did not exist, so React rendered
// `<undefined />`, threw "Element type is invalid", and blanked the entire page.
// Nothing caught it — `vite build` compiles a bad property lookup happily, Go's
// vet never sees JSX, and the Go unit suite does not render React. The bug only
// appeared once a user clicked a feature, because that is the first thing that
// renders an instance card.
//
// So: actually render the components. react-dom's renderToString is enough to
// catch every "element type is invalid" and every crash in render, and it needs
// NO new dependencies — react-dom is already here. Effects do not run under SSR,
// which is what keeps this hermetic (no fetch, no API, no DOM).
//
// Run with `npm run smoke`.

import { BigHoleOption, BigHoleLink } from '../src/components/BigHole.jsx'
import { renderToString } from 'react-dom/server'
import { ArchField, archFacts, archCardLabel } from '../src/components/ArchField.jsx'
import { RuntimeField, SELinuxField, isVMNode, limaShellCommand } from '../src/components/RuntimeField.jsx'
import { DBFileToolChecks, ValkeyToolChecks } from '../src/components/FileTools.jsx'
import { MySQLTuningFields, redoOption } from '../src/components/MySQLTuning.jsx'
import { CARD_TYPES, TlsView, DiffView, GtidView, UnitsView, TimeView, UriView, MongoView, LogFilterView, CompareView, SecretView } from '../src/components/scratch/Cards.jsx'
import { CardFrame, SuggestMenu, AddCardMenu, BoardTab, cardStyle, LinkLayer } from '../src/pages/Scratchboard.jsx'
import { exportBoard, importBoard, boardMarkdown, searchBoards } from '../src/lib/scratch/boardfile.js'
import { DigestView } from '../src/components/scratch/DigestCard.jsx'
import { digest, fingerprint, formatProfile, formatTime } from '../src/lib/scratch/ptdigest.js'
import { RedactView } from '../src/components/scratch/RedactCard.jsx'
import { JwtView } from '../src/components/scratch/JwtCard.jsx'
import { redact } from '../src/lib/scratch/redact.js'
import { analyzeJwt, b64url } from '../src/lib/scratch/jwt.js'
import { suggest } from '../src/lib/scratch/detect.js'
import { ReplView, ReplCard } from '../src/components/scratch/ReplCard.jsx'
import { ConfigView, ConfigCard } from '../src/components/scratch/ConfigCard.jsx'
import { readReplication } from '../src/lib/scratch/replstatus.js'
import { compareConfigs } from '../src/lib/scratch/cnfdiff.js'
import { ExplainView } from '../src/components/scratch/ExplainCard.jsx'
import { InnodbView } from '../src/components/scratch/InnodbCard.jsx'
import { parseExplain } from '../src/lib/scratch/explain.js'
import { parseInnodb } from '../src/lib/scratch/innodb.js'
import { checkBundle, parseBundle } from '../src/lib/scratch/x509check.js'
import { diffLines } from '../src/lib/scratch/diff.js'
import { readSecret } from '../src/lib/scratch/transform.js'
import { ROOT as SC_ROOT, INTERMEDIATE as SC_INT, LEAF as SC_LEAF } from './scratch-certs.js'
import { DnsTab, DnsRecordForm } from '../src/pages/IntranetManager.jsx'
import { stackRelations, relationPorts } from '../src/lib/relations.js'
import { Icon } from '../src/components/Icons.jsx'
import { AllInOneForm, AllInOneManager, connectString, hostConnectString, credRows, __tabsForTest } from '../src/pages/AllInOne.jsx'
import { TerminalProvider, consoleChoices, tabLabels } from '../src/terminal/TerminalProvider.jsx'
import { AIO_KINDS, kindOf } from '../src/lib/aioPorts.js'
import {
  MariaDBNodeForm, MariaDBFrameForm, MariaDBGaleraFrameForm,
  MySQLCENodeForm, MySQLCEFrameForm, MySQLCEInnoDBFrameForm,
  UpstreamMemberForm,
} from '../src/pages/UpstreamForms.jsx'
import { Comparison, Verdicts, Advisor, ChartCard, KeptCaptures, HeadToHead, VerdictBody, VerdictMark, ConfigAdvice as StalkConfig } from '../src/pages/StalkSummary.jsx'
import {
  frameMemberSub, nodeTypeLabel, REPL_FRAME_TYPES,
  NODE_TYPES, CONNECTABLE_FRAMES, SS_LINK_TYPES, SS_LINK_ENGINE,
  K3D_OPERATOR_LABEL, K3D_NO_DATABASE, ssLinkEngine,
  insertTemplateDesign, groupTemplates, templateSizeLabel, submenuPos, menuPos, menuWidth,
  MClusterAdminForm, MClusterAdminManager, MCA_DEFAULT_ADMIN_PW, MCA_DEFAULT_RO_PW,
  BuildImageRow,
  nodeCardTip, memberCardTip,
  k8sReplLinkable, k8sPGStandbyPair, patroniStandbyLinkable, patroniStandbySourceOf, ReplicationLinkForm, ReplicationLinkChoices, K3DIssuerField, K3DTLSHostsField,
  associationBlocked, isReplEdge, k8sReplRoleOf, k8sReplSourceOf, k8sReplSslReplicasOf, ReplSSLFields, K3D_SOURCE_EXPOSE, K8sToolFields, DBClientFields, FileToolFields, lcMysqlSeries, lcPsqlSeries,
  frameHeaderW, layoutFrame, separateFrames, SIM_NODE_TYPES, frameVersionLabel, frameSubLabel,
  podMenuEntries, POD_SHELLS, POD_CLIENTS,
  Spinner, NodeStatus, nodeConfiguring, configPhaseOf, PITRFields,
  FrameVaultFields, KeyringFileFields, EncryptionExtras, PgBouncerForm, PGHostAuthFields, PGStreamFrameForm, PaletteEntry, loadPalettePrefs,
  KubeadmFrameForm, KubeadmMemberForm, PGQuerySourceField, PGSecurityOptions, labelsText, parseLabels, stackStatusChip, DeploymentConsole, moreMenuPos, rowMenuPos } from '../src/pages/StackDesigner.jsx'
import { AIO_MENU, instanceKindLabel, addBlockedReason as aioAddBlocked } from '../src/lib/aioPorts.js'
import PGStreamManager from '../src/pages/PGStreamManager.jsx'
import PgBouncerManager from '../src/pages/PgBouncerManager.jsx'
import { LiveStrip, ClusterTable, fixLayout, countOverlaps, footprints, tableHeight, sizeSignature } from '../src/components/LiveCard.jsx'
import { HealthButton } from '../src/components/StackHistory.jsx'
import { LiveDetailsBody, health as liveHealth } from '../src/components/LiveOverlay.jsx'
import { RepositoryForm, RepositoryManager, RepositoryPicker, RepoContentEditor, GuideTab as RepoGuide, LogTab as RepoLog } from '../src/pages/Repository.jsx'
import { CertsView, ReplicationView, pgPrimaryExec } from '../src/pages/K3DManager.jsx'
import OperatorSummary, { Verdicts as OpVerdicts, Findings as OpFindings, Workloads as OpWorkloads, Pods as OpPods, CRs as OpCRs, Operators as OpOperators, Deployment as OpDeployment, Images as OpImages, Secrets as OpSecrets, Backups as OpBackups, Certs as OpCerts, Storage as OpStorage, Logs as OpLogs, Galera as OpGalera, PodSummaries as OpPodSummaries, BackupLogs as OpBackupLogs, Extras as OpExtras } from '../src/pages/OperatorSummary.jsx'
import { PageVisibleProvider, usePolling, usePageVisible } from '../src/lib/usePolling.jsx'
import { RefreshProvider, useRefresh } from '../src/lib/useRefresh.jsx'
import SessionPanel from '../src/components/SessionPanel.jsx'
import { SessionContext, useFollowedState } from '../src/session/SessionProvider.jsx'
import { Mark as DrawMark } from '../src/session/DrawLayer.jsx'
import { guestURL } from '../src/lib/guest.js'
import { hashPage, hashSection, pageAddress, returnAddress, stackSection, parseStackSection, isCanonicalHash, DIAGNOSE_TABS, hashTarget, withTarget } from '../src/lib/route.js'
import { EMBEDDED, paneSrc, clampRatio } from '../src/lib/panes.js'
import DiagnoseTabs, { whyNotFor } from '../src/components/DiagnoseTabs.jsx'
import PageHead from '../src/components/PageHead.jsx'
import StalkSummaryPage from '../src/pages/StalkSummary.jsx'
import StatusTab from '../src/components/StatusTab.jsx'
import { openStackInDesigner } from '../src/lib/stackNav.js'
import { clientCommand, minimapCrowded } from '../src/pages/StackDesigner.jsx'
import { shortcutCandidates } from '../src/lib/fileShortcuts.js'
import { uploadSummary, uploadDetail, copyWhat, UploadCard } from '../src/dock/Uploads.jsx'
import { connectionBetween, connectableWith, SERVICE_TYPES } from '../src/lib/connections.js'
import DbLoginGuide from '../src/components/DbLoginGuide.jsx'
import { ConnectPopover } from '../src/components/ConnectPopover.jsx'
import { connEndName } from '../src/pages/StackDesigner.jsx'
import { laneRows, search as addSearch, suggestFor, placeOf, pathOf } from '../src/lib/addMenu.js'
import { nextInDirection, firstItem } from '../src/lib/canvasKeys.js'
import { dbPods, podsHeight } from '../src/lib/k8sMembers.js'
import { PodStrip } from '../src/components/PodStrip.jsx'
import { nodeWebLinks } from '../src/lib/nodeLinks.js'
import { securitySummary, backupSummary, monitoringSummary, replicationSummary } from '../src/components/SettingsSection.jsx'
import { LANES, laneOf, layoutLanes, laneColumns, LANE_MAX_H, routeEdge, straightBetween, roundedPath, labelPoint, edgeState, PER_COLUMN, routeConnections, laneLabelRects, labelSpot, segmentCrosses } from '../src/lib/lanes.js'
import { Time, fmtDateTime, fmtTime, fmtDate, fmtShort, setTimeZoneMode, timeHover, relativeText } from '../src/lib/time.js'
import { ShortcutSheet, SHORTCUTS, typingIn } from '../src/components/Shortcuts.jsx'
import { StatusPill as Pill, deployStatus, runStatus, severityStatus, STATUS_TONES } from '../src/components/StatusPill.jsx'
import { TargetPicker, targetLabel, groupTargets } from '../src/components/TargetPicker.jsx'
import { SourceBar } from '../src/components/SourceBar.jsx'
import { RunHistory, RunCompare, change, runStacks } from '../src/components/RunHistory.jsx'
import { RAIL, RAIL_BOTTOM, railEntryOf, crumbsFor, IconRail, Presence } from '../src/components/Shell.jsx'
import { mongoDownloadURL } from '../src/lib/stackApi.js'
import { DefaultSecretsNotice, NAV, CommandPalette, profilePromptDue, openPage, AccountMenu } from '../src/App.jsx'
import { DockerDownBanner } from '../src/components/DockerNotice.jsx'
import { searchItems, stackNodes } from '../src/lib/search.js'
import { toolsFor } from '../src/lib/nodeTools.js'
import { paletteCommands } from '../src/lib/commands.js'
import { listGroups, accountsText, cliCommand, linkHere, SECRET_MASK } from '../src/lib/stackPasswords.js'
import { passwordGroups, everestGroups } from './stack-passwords-data.js'
import { pageMeta, NotFoundPage } from '../src/components/NotFound.jsx'
import { showEOL, showExperimental, visible, visibleGroups } from '../src/lib/experimental.js'
import MySQLManager from '../src/pages/MySQLManager.jsx'
import PXCManager from '../src/pages/PXCManager.jsx'
import OidcLoginGuide from '../src/components/OidcLoginGuide.jsx'
import VaultGuide from '../src/components/VaultGuide.jsx'
import SeaweedFSManager from '../src/pages/SeaweedFSManager.jsx'
import BackupGuide, { PgBackRestGuide, BarmanGuide } from '../src/components/BackupGuide.jsx'
import RepmgrGuide from '../src/components/RepmgrGuide.jsx'
import CRFormEditor, {
  crPatch, changedPaths, yamlish, listEntry, matchField, getAt, setAt, delAt,
} from '../src/pages/CRFormEditor.jsx'
import K8sObjectEditor, {
  objectPatchOf, patchCount, reviewText, isMultiline, sizeLabel,
} from '../src/pages/K8sObjectEditor.jsx'
import { K8sBackupManager, sizeLabel as bkSizeLabel, whenLabel, crumbsOf } from '../src/pages/K8sBackupManager.jsx'
import NodesView, { nodeBar, podBar, headline, metricsLine } from '../src/pages/k8s/NodesView.jsx'
import FitTable from '../src/pages/k8s/FitTable.jsx'
import KsSparkline, { UsageLines, segments } from '../src/pages/k8s/Sparkline.jsx'
import { UsageBars, memText, cpuText, ofText, usageRows } from '../src/pages/k8s/Bars.jsx'
import K8sStates from '../src/pages/K8sStates.jsx'
import { StateCard, PropRow, visibleProps, CardName, toneOf } from '../src/pages/k8s/Card.jsx'
import { StatePane, StateBody, YamlBody, viewsFor } from '../src/pages/k8s/Pane.jsx'
import { CaptureFiles, sizeLabel as stSizeLabel } from '../src/pages/k8s/CaptureFiles.jsx'
import ops_archive from './ops-archive.jsx'
import ops_config from './ops-config.jsx'
import opd_shell from './opd-shell.jsx'
import ops_shell from './ops-shell.jsx'
import ops_db from './ops-db.jsx'
import ops_capture from './ops-capture.jsx'
import ops_find from './ops-find.jsx'
import ops_away from './ops-away.jsx'
import ops_still from './ops-still.jsx'
import ops_security from './ops-security.jsx'
import ops_operator from './ops-operator.jsx'
import ops_time from './ops-time.jsx'
import ops_backup from './ops-backup.jsx'
import ops_compare from './ops-compare.jsx'
import ops_copy from './ops-copy.jsx'
import opd_passes from './opd-passes.jsx'
import opd_pass from './opd-pass.jsx'
import opd_step from './opd-step.jsx'
import opd_values from './opd-values.jsx'
import opd_goroutines from './opd-goroutines.jsx'
import opd_find from './opd-find.jsx'
import opd_do from './opd-do.jsx'
import { k8sBoardChecks } from './k8s-board.jsx'
import { k8sSourceChecks } from './k8s-sources.jsx'
import { checks as k8sHandoffChecks } from './k8s-handoffs.jsx'
import { k8sOpsChecks } from './k8s-ops.jsx'
import {
  mergeStates, emptyModel, dismissGone, dismissAllGone, filterStates, groupByKind,
  countTones, isHighlighted, changeNote, isFresh, targetKey, parseTargetKey, HIGHLIGHT_MS,
  paneId, samePane, movePaneView, sortContainers, defaultContainer, defaultLogTarget,
  sourceId, parseSourceId, isLive, SOURCE_LIVE, hiddenByDefault, countKinds, SECONDARY_KINDS,
} from '../src/lib/k8sStates.js'
// ---- logs and events (Kubernetes States)
import K8sLogsView from '../src/pages/k8s/LogsView.jsx'
import K8sLogPane from '../src/pages/k8s/LogPane.jsx'
import K8sEventsTable from '../src/pages/k8s/EventsTable.jsx'
import K8sLogRows from '../src/pages/k8s/LogRows.jsx'
import K8sLogDetail from '../src/pages/k8s/LogDetail.jsx'
import K8sSourcesPanel, { withPrevious as ksWithPrevious } from '../src/pages/k8s/SourcesPanel.jsx'
import * as ksl from '../src/lib/k8sLogs.js'
import { k8sLogsApi } from '../src/lib/k8sApi.js'
import WhyTab, { WhyReading, whySign } from '../src/pages/k8s/WhyTab.jsx'
import { k8sWhy, k8sLogTail } from '../src/lib/k8sApi.js'
import PacketInspector, {
  Timeline as PktTimeline, RangeControls as PktRangeControls, Filters as PktFilters,
  PacketList as PktList, PacketDetails as PktDetails, SummaryStrip as PktSummary,
  CaptureState as PktState, Pager as PktPager, ServerLogCard as PktServerLog,
  FilePick as PktFilePick,
} from '../src/pages/PacketInspector.jsx'
import { PORT_ROLE_TEXT, MONGO_KIND_TEXT, isSevereIssue } from '../src/lib/pktApi.js'
import {
  pktNameAddr, pktHostMap, pktSeenText, pktClockText, pktDuration, pktPathBudget, pktPeersToPath,
  pktGroupTaps, pktTapLabels, pktHostOf, pktStartFailedTaps,
} from '../src/lib/pktTaps.js'
import { PathForm as PktPathForm } from '../src/components/packets/PathForm.jsx'
import { TapLines as PktTapLines, TapsLine as PktTapsLine, TapDownloads as PktTapDownloads } from '../src/components/packets/TapLines.jsx'
import { PeersPanel as PktPeersPanel } from '../src/components/packets/PeersPanel.jsx'
import pktViewsFx from './pkt-views.json' with { type: 'json' }
import { Ladder as PktLadder } from '../src/components/packets/Ladder.jsx'
import { Waterfall as PktWaterfall } from '../src/components/packets/Waterfall.jsx'
import { MapView as PktMapView } from '../src/components/packets/MapView.jsx'
import pktMigrationFixture from './pkt-migration.json'
import { ChainDetail as PktChainDetail, ChainPanel as PktChainPanel } from '../src/components/packets/ChainPanel.jsx'
import { FindingsStrip as PktFindingsStrip } from '../src/components/packets/FindingsStrip.jsx'
import { FilterBar as PktFilterBar } from '../src/components/packets/FilterBar.jsx'
import { ReadingViews as PktReadingViews, pktDefaultView } from '../src/components/packets/ReadingViews.jsx'
import { RecipePanel as PktRecipePanel, PlanSummary as PktPlanSummary, ActionForm as PktActionForm } from '../src/components/packets/RecipePanel.jsx'
import { PrepareBlock as PktPrepareBlock } from '../src/components/packets/PrepareBlock.jsx'
import { pktPrepNeeded, pktPrepBody, pktPrepSummary } from '../src/lib/pktPrepare.js'
import { pktAgainSelection, pktAgainDraft } from '../src/lib/pktAgain.js'
import { ExpectCard as PktExpectCard } from '../src/components/packets/ExpectReport.jsx'
import { TryIt as PktTryIt } from '../src/components/packets/TryIt.jsx'
import { CompareCard as PktCompareCard } from '../src/components/packets/Compare.jsx'
import { RecorderForm as PktRecorderForm, RecorderStrip as PktRecorderStrip, RecorderHit as PktRecorderHit, pktHitWhere } from '../src/components/packets/Recorder.jsx'
import {
  emptyRecorder as pktEmptyRecorder, pktRecorderProblem, pktRecorderBody, pktAccessDeniedTriggers, pktTriggerText, pktTriggersText,
} from '../src/lib/pktRecorder.js'
import { pktTimeOfDay as pktTimeOfDayR } from '../src/lib/pktApi.js'
import pktRecFx from './pkt-recorder.json' with { type: 'json' }
import {
  pktMs, pktTicks, pktLanePos, pktArrow, pktPredict, pktTreeRows, pktWaterfall, pktMapModel, pktEdgeFilter,
  pktPathSelection, pktTapsBody, pktRecipeAction, pktActionBody, pktActionProblem, pktAlign, pktCompare,
  pktCompareOrder, pktMainChain, pktWeakText, pktRowFrame,
  pktMeasure, pktMeasureText, pktScaleLayout, pktPlayAt, pktPlayStep, pktGroupFindings, pktRowForFrame, pktExchangeForFrame, pktLadderKey,
} from '../src/lib/pktViews.js'
import { delayParam as pktDelayParam } from '../src/lib/pktApi.js'
import OperatorDebugger from '../src/pages/OperatorDebugger.jsx'
import { Panel as DbgPanel, PanelMaximize as DbgMaximize, EventLog as DbgLog } from '../src/components/DebugPanel.jsx'
import { shortFrameName } from '../src/lib/opdGo.js'
import Api, {
  Tokens as ApiTokens, CreateToken as ApiCreateToken, TokenTable as ApiTokenTable,
  FreshSecret as ApiFreshSecret, Endpoints as ApiEndpoints, EndpointRow as ApiEndpointRow,
  Snippet as ApiSnippet, GettingStarted as ApiGettingStarted,
  CliCommands as ApiCliCommands, CliHelpText as ApiCliHelpText,
} from '../src/pages/Api.jsx'
import WhatsNew, { WhatsNewLink } from '../src/components/WhatsNew.jsx'
import { CoreMemory, TooltipOptions, TOOLTIP_MODES, AuditLog, AuditLogTable, auditDetail, auditCore, AUDIT_ACTIONS } from '../src/pages/Settings.jsx'
import { THEMES, themeId, resolveTheme } from '../src/theme/ThemeProvider.jsx'
import { tileGradient, tileStyle } from '../src/lib/engines.js'
import {
  curlFor, matches as epMatches, samplePath, expiryText, relDate,
  METHOD_TONE, SCOPE_TEXT, MEDIA_TEXT, MEDIA_LABEL, TOKEN_STATE_TONE, EXPIRY_CHOICES,
} from '../src/lib/apiApi.js'
import SampleCode, { JobLog } from '../src/pages/SampleCode.jsx'
import CoreDumpAnalyzer, {
  coreStatesOn, Header as GdbHeader, NoTargets as GdbNoTargets, CrashSummary as GdbSummary,
  CoreList as GdbCores, ThreadList as GdbThreads, Backtrace as GdbStack,
  FrameVars as GdbVars, EvaluateBox as GdbEval, ConsoleBox as GdbConsole,
  SourceView as GdbSource, GdbRecipe, AllThreads as GdbAllThreads,
  FrameLocals as GdbFrameLocals, CrashState as GdbCrashState, VarNode as GdbVarNode,
  ServerStateView as GdbServerState, GdbSnippet, GDB_SNIPPETS,
} from '../src/pages/CoreDumpAnalyzer.jsx'
import {
  crashSummary, shortFunc, sourceOf, isSystemFrame, formatBytes,
  groupThreadStacks, threadStacksAsText, valueSummary, canExpand,
  GDB_STATUS_TONE, GDB_STATUS_TEXT,
} from '../src/lib/gdbApi.js'
import LogSummary, {
  Verdict as LogVerdict, splitFindings, EventColumns as LogEventColumns, Swimlane as LogSwimlane, Snapshot as LogSnapshot,
  SourcesCard as LogSources, EventList as LogEvents, EventDetail as LogDetail,
  Filters as LogFilters, TopStrip as LogTop, Legend as LogLegend,
  RangeControls as LogRange, UploadPanel as LogUpload, Pager as LogPager,
  NodeChip as LogNodeChip, SlowDigest as LogSlowDigest,
} from '../src/pages/LogSummary.jsx'
import {
  SEVS, SEV_TEXT, SEV_FILL, STATE_SEV, STATE_TEXT, CLASS_LABEL, logDur, FLAVOUR_LABEL,
  NODE_SLOTS, nodeFill, nodeTint, nodeEdge, nodeEdgeSoft,
} from '../src/lib/logApi.js'
import FTDCSummary, {
  Summary as FtdcSummary, ChartCard as FtdcChart, Advice as FtdcAdvice, Charts as FtdcCharts,
  Findings as FtdcFindings, ConfigAdvice as FtdcConfig,
} from '../src/pages/FTDCSummary.jsx'
import { chartPoints, chartLines, fmtSpan, fmtNum, ADVICE_TEXT, ADVICE_FILL, ADVICE_TONE } from '../src/lib/ftdcApi.js'
import { Field, InfoRow, EmptyState } from '../src/components/ui.jsx'
import { ActivityCard, AttentionCard, Sparkline, LifeRing, HostFooter, StatusPill } from '../src/components/StacksHome.jsx'
import { stackState, lifeLeft, lifeText, rowAction, FILTERS, sparkPath, attention, describe, SOON_FRAC } from '../src/lib/stacksHome.js'
import { notifStack, withNotification } from '../src/lib/notifApi.js'
import { followNotifications } from '../src/lib/notifStream.js'
import { Help, Hint, place, barRect } from '../src/components/Tooltip.jsx'
import { SettingsCtx } from '../src/settings/SettingsProvider.jsx'
import * as nodeFs from 'node:fs'
import { HELP, MENU_HELP, TOOL_HELP, DEP_HELP, MORE_HELP, FTDC_HELP, nodeHelp } from '../src/lib/help.js'
import DatabaseExplorer, {
  ConnectionTree as DbxTree, SavedPanel as DbxSaved,
  Overview as DbxOverview, ColumnsView as DbxColumns, IndexesView as DbxIndexes,
  DDLView as DbxDDL, ErrorPanel as DbxError, MessagesView as DbxMessages,
  DocumentsView as DbxDocuments, JsonNode as DbxJsonNode, SqlEditor as DbxSql,
  MongoEditor as DbxMongo, ValkeyEditor as DbxValkey, TabStrip as DbxTabs,
  highlightSQL as dbxHighlight, ReadOnlyBanner as DbxBanner, planText, connKind,
} from '../src/pages/DatabaseExplorer.jsx'
import { viewRowsFn } from '../src/pages/DataGenerator.jsx'
import { historyRun as benchHistoryRun, seriesPoints as benchSeriesPoints, ThroughputChart } from '../src/pages/Benchmark.jsx'
import { qrHistoryRun } from '../src/pages/QueryRunner.jsx'
import { confident as pasteConfident } from '../src/lib/scratch/detect.js'
import { CARD_TYPES as SCRATCH_TYPES } from '../src/components/scratch/Cards.jsx'
import SettingsPage from '../src/pages/Settings.jsx'
import { terminalIsDark, xtermOptions, XTERM_LIGHT, XTERM_DARK, contrast as termContrast } from '../src/lib/terminalTheme.js'
import { parseExplain as parseExplainPlan } from '../src/lib/scratch/explain.js'
import { linkAddress, linkOptions, captureLabel, linkKey } from '../src/lib/kanbanLinks.js'
import { nodeTarget as pickerNodeTarget } from '../src/components/TargetPicker.jsx'
import { LinkChips } from '../src/pages/Kanban.jsx'
import { DbxGrid, ValueViewer as DbxValueViewer } from '../src/components/DbxGrid.jsx'
import { DbxChart, XYChart as DbxXY, PieChart as DbxPie, niceTicks as dbxTicks } from '../src/components/DbxChart.jsx'
import {
  buildChartData, cellDisplay, cellNumber, cellText, compareCells, csvField,
  filterRows, fmtBytes, fmtDuration, fmtNumber, formatSQL, isDestructiveSQL, isNull,
  looksJson, NULL_MARK, prettyJson, sortRows, splitStatements, statementAt,
  suggestChart, toCSV, toJSON,
} from '../src/lib/dbxApi.js'
import realDeps from './real-deps.json' with { type: 'json' }
import { withEmoji, onlyEmoji } from '../src/lib/emoji.js'
import { DialogBox } from '../src/components/Dialog.jsx'
import { UpdateDialog } from '../src/components/UpdateCheck.jsx'
import { TTL_OPTIONS as STACK_TTLS } from '../src/lib/stackApi.js'
import { parseTTL, ttlLabel, ttlMs } from '../src/lib/ttl.js'
import { noteStackError, unavailableNotice, markStackGone } from '../src/lib/stackGone.js'
import { visibleTabs, resizeRect, handlesOf, pxOf, sharedEdge, inScope } from '../src/dock/Dock.jsx'
import { clampFontSize, stepFontSize, TERM_FONT_DEFAULT } from '../src/lib/terminalFont.js'
import {
  waitTree, flattenTree, collapseHolds, mergeReaders, readerState, viewsFor as coreViewsFor, readersOfView, normEnvelope,
  sectionAsText, timeStrip, bothWays, gdbCommand, clusterSummary, rootLine, lwpThreads, nodeRef, groupByEngine,
} from '../src/lib/coreModel.js'
import { lockQueues, sessionList, sessionDetail, queuesAsText, refOf as coreRefOf } from '../src/lib/coreModel.js'
import { FIX_MYSQL_READERS, FIX_CORE_ENVELOPES, FIX_CORE_WAITS } from '../src/lib/coreFixtures.js'
import { LockQueues as CoreLockQueues, SessionsPage as CoreSessionsPage } from '../src/components/coredump/SessionsLocks.jsx'
import { FIX_CORES, FIX_REGISTRY, FIX_READERS, FIX_ENVELOPES, FIX_WAITS, FIX_VERDICT, FIXTURE_API, FIX_COMPARE, FIX_MEMBERS } from '../src/lib/coreFixtures.js'
import { coreKey, httpCoreApi } from '../src/lib/coreApi.js'
import { Overview as CoreOverview, VerdictCard as CoreVerdict, TimeStrip as CoreTime, ReadersList as CoreReaders } from '../src/components/coredump/Overview.jsx'
import { WaitTree as CoreWaitTree } from '../src/components/coredump/Waits.jsx'
import { GenericSection as CoreSection, ReaderBlock as CoreReaderBlock, Marked as CoreMarked, runCard as coreRunCard } from '../src/components/coredump/Sections.jsx'
import { CoresHome, TakeCore, CoresList, Preparing as CorePreparing, AnalysisClients as CoreAnalysisClients, clientAction as coreClientAction, Armed as CoreArmed } from '../src/components/coredump/Open.jsx'
import { HitCore as PktHitCore } from '../src/components/packets/Recorder.jsx'
import { ByHandView as CoreByHand } from '../src/components/coredump/ByHand.jsx'
import { UploadCore, UploadResult as CoreUploadResult, NeedsClient as CoreNeedsClient, CorrectBuild as CoreCorrectBuild } from '../src/components/coredump/Upload.jsx'
import { uploadKey as coreUploadKey } from '../src/lib/coreUpload.js'
import { CoreTabs, CoreWorkspace, linkTarget as coreLinkTarget } from '../src/components/coredump/CoreViews.jsx'
import { ComparePicker as CoreComparePicker, CompareView as CoreCompareView, cmpAnchor, MembersPicker as CoreMembersPicker, MembersView as CoreMembersView, membersOf as coreMembersOf, behindLabel as coreBehindLabel } from '../src/components/coredump/Compare.jsx'
import { TakenBy as CoreTakenBy } from '../src/components/coredump/Overview.jsx'
import { SendToCase as CoreSendToCase, coreCaseChoices, RevealText as CoreRevealText, RevealGone as CoreRevealGone, revealFailure as coreRevealFailure } from '../src/components/coredump/SendToCase.jsx'
import { splitMasked as coreSplitMasked, stripRefs as coreStripRefs, hasMaskNoRef as coreHasMaskNoRef, NOT_KEPT_TEXT as CORE_NOT_KEPT } from '../src/lib/coreSecrets.js'

import { k8sTimeChecks } from './k8s-time.jsx'

const noop = () => {}
let failures = 0

function check(name, fn) {
  try {
    const html = fn()
    if (typeof html !== 'string' || html.length === 0) {
      throw new Error('rendered nothing')
    }
    console.log(`  ok    ${name}`)
  } catch (err) {
    failures++
    console.log(`  FAIL  ${name}\n        ${err.message}`)
  }
}

// Canvas nodes the form's drop-downs resolve against.
const nodes = [
  { id: 'pmm1', type: 'pmm', label: 'pmm' },
  { id: 'bao1', type: 'openbao', label: 'openbao' },
  { id: 'sw1', type: 'seaweedfs', label: 'seaweedfs' },
  { id: 'intra1', type: 'intranet', label: 'intranet' },
  { id: 'orch1', type: 'orchestrator', label: 'orchestrator' },
]

// One instance of EVERY kind, so every per-kind branch in InstanceCard renders.
// This is the case that would have caught the chevron: a card only appears once
// a feature exists.
const everyKind = AIO_KINDS.map((k, i) => ({
  id: `i${i}`,
  kind: k.kind,
  name: `${k.kind}01`,
  members: k.cluster ? k.def : 1,
  gtid: true,
  replMode: k.kind === 'innodb' ? 'groupreplication' : 'async',
  generateCert: true,
  certTtlValue: 365,
  certTtlUnit: 'days',
  pmmNodeId: 'pmm1',
  // A proxy must front something, or its card renders the "no backend" path.
  backendInstanceId: k.family === 'proxysql' || k.family === 'haproxy' ? 'i0' : '',
  exportEnabled: true,
  exportHostPort: 0,
}))

const baseNode = (instances) => ({
  id: 'aio1', type: 'aio', label: 'aio1',
  os: 'oraclelinux', osVersion: '9', arch: 'amd64',
  aioPsMajor: '8.0', aioPxcMajor: '8.0',
  aioInstances: instances,
})

const form = (instances, deployed = false) =>
  renderToString(
    <AllInOneForm
      node={baseNode(instances)} nodes={nodes}
      patchNode={noop} deleteNode={noop}
      dep={deployed ? { state: 'running' } : null} deployed={deployed}
    />,
  )

console.log('All-in-One render smoke test')

check('form with no instances', () => form([]))
check('form with every kind (all instance cards)', () => form(everyKind))
check('form when deployed (controls locked)', () => form(everyKind, true))

// The MySQL flavor conflict renders a warning banner — a branch of its own.
check('form with a PXC + Percona Server conflict', () =>
  form([
    { id: 'a', kind: 'ps', name: 'ps01', members: 1 },
    { id: 'b', kind: 'pxc', name: 'pxc-cluster-01', members: 3 },
  ]))

// PSMDB Sharded is fixed-topology (5 or 13). A design saved with anything else
// renders the picker's "not a supported topology" option — its own branch.
check('form with an unsupported PSMDB Sharded topology', () =>
  form([{ id: 'a', kind: 'psmdbsharded', name: 'sh01', members: 7 }]))

// Each kind on its own, so a failure names the kind rather than "everything".
for (const k of AIO_KINDS) {
  check(`instance card: ${k.kind}`, () =>
    form([everyKind.find((i) => i.kind === k.kind)]))
}

// The deployed-node manager renders from a deployment config, not the design.
const runtime = AIO_KINDS.filter((k) => kindOf(k.kind)).map((k, i) => ({
  inst: `${k.kind}01`, kind: k.kind, family: k.family,
  group: k.cluster ? `${k.kind}01` : '', role: k.cluster ? 'bootstrap' : 'standalone',
  unit: `aio-${k.kind}01`, fqdn: `${k.kind}01.example.net`,
  dataDir: `/opt/aio/${k.kind}01/data`, conf: '', client: 'mysql',
  ports: { base: 13000 + i * 10, client: 13000 + i * 10, admin: 13001 + i * 10 },
  state: 'active', export: 0,
}))

// The manager has four tabs. Only the default renders on mount, so each is
// exercised by rendering with a deployment whose config supplies the rows —
// otherwise a crash in Connect or Credentials would ship unseen, which is
// exactly how the chevron got through.
const managerDep = {
  state: 'running',
  config: { hostname: 'aio1', flavor: 'ps', instances: runtime },
  secrets: {
    adminUser: 'admin', adminPassword: 'pw', rootUser: 'root', rootPassword: 'pw',
    replUser: 'repl', replPassword: 'pw', pgSuperUser: 'postgres', pgSuperPassword: 'pw', pgReplUser: 'replicator',
    pgReplPassword: 'pw', mongoAdminUser: 'admin', mongoAdminPassword: 'pw', valkeyPassword: 'pw',
  },
}

// The manager calls useTerminals(), whose context is null outside its provider —
// App.jsx wraps the whole tree in one, so the harness must too rather than the
// component being made to tolerate its absence.
const managed = (dep) =>
  renderToString(
    <TerminalProvider>
      <AllInOneManager stackId={1} nodeId="aio1" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )

check('manager (default tab)', () => managed(managerDep))
check('manager with an empty deployment', () => managed({ state: 'running' }))

// Only the DEFAULT tab renders under SSR, so each other tab is rendered
// directly. Without this a bad reference in Connect / Credentials / Ports is
// invisible to the harness — the exact hole that let Icon.ChevronDown ship.
const { ConnectTab, CredentialsTab, PortsTab } = __tabsForTest
const dbOnly = runtime.filter((r) => ['mysql', 'postgres', 'mongodb'].includes(r.family))
const published = runtime.map((r, i) => (i === 0 ? { ...r, export: 34000 } : r))

check('tab: Connect', () =>
  renderToString(<ConnectTab rows={dbOnly} sec={managerDep.secrets} onConsole={noop} />))
check('tab: Connect (published host port)', () =>
  renderToString(<ConnectTab rows={published.filter((r) => ['mysql', 'postgres', 'mongodb'].includes(r.family))}
    sec={managerDep.secrets} onConsole={noop} />))
check('tab: Connect (no databases)', () =>
  renderToString(<ConnectTab rows={[]} sec={managerDep.secrets} onConsole={noop} />))
check('tab: Credentials', () =>
  renderToString(<CredentialsTab rows={runtime} sec={managerDep.secrets} />))
check('tab: Credentials (no secrets)', () =>
  renderToString(<CredentialsTab rows={runtime} sec={{}} />))
check('tab: Ports', () => renderToString(<PortsTab rows={runtime} />))
check('tab: Ports (with a published port)', () => renderToString(<PortsTab rows={published} />))

// The non-default tabs cannot be reached by SSR (no click), so their pure
// helpers are exercised directly — they are where the formatting logic lives and
// where an undefined field would throw.
check('connect strings for every database family', () => {
  const out = runtime
    .filter((r) => ['mysql', 'postgres', 'mongodb'].includes(r.family))
    .map((r) => connectString(r, managerDep.secrets))
  if (!out.length) throw new Error('no database rows to build a connect string from')
  for (const s of out) {
    if (!s || s.includes('undefined')) throw new Error(`bad connect string: ${s}`)
  }
  return out.join('\n')
})

check('credential rows for every family present', () => {
  const rows = credRows(runtime, managerDep.secrets)
  if (!rows.length) throw new Error('no credential rows built')
  for (const r of rows) {
    if (!r.label || !r.user || !r.pass) throw new Error(`incomplete credential row: ${JSON.stringify(r)}`)
  }
  return JSON.stringify(rows)
})

// Each product has its own password on the node. MongoDB's was shown as MySQL's admin password, and
// PostgreSQL's was left empty in the command.
const aioOwnSecrets = {
  adminUser: 'admin', adminPassword: 'my-admin', rootUser: 'root', rootPassword: 'my-root', replUser: 'repl', replPassword: 'my-repl',
  pgSuperUser: 'postgres', pgSuperPassword: 'pg-super', pgReplUser: 'replicator', pgReplPassword: 'pg-repl',
  mongoAdminUser: 'admin', mongoAdminPassword: 'mongo-admin', valkeyPassword: 'vk-default',
}
check('All-in-One: every product is shown with its own password', () => {
  const own = { mysql: 'my-admin', postgres: 'pg-super', mongodb: 'mongo-admin' }
  const all = Object.values(aioOwnSecrets).filter((v) => v.includes('-'))
  for (const r of runtime.filter((x) => own[x.family])) {
    for (const line of [connectString(r, aioOwnSecrets), hostConnectString({ ...r, export: 40001 }, aioOwnSecrets)]) {
      const has = all.filter((p) => line.includes(p))
      if (has.length !== 1 || has[0] !== own[r.family]) throw new Error(`${r.kind}: ${line}`)
    }
  }
  const pass = (label) => credRows(runtime, aioOwnSecrets).find((c) => c.label.startsWith(label))?.pass
  const got = ['MySQL — network', 'MySQL — root', 'PostgreSQL — superuser', 'PostgreSQL — replication', 'MongoDB', 'Valkey'].map(pass).join()
  if (got !== 'my-admin,my-root,pg-super,pg-repl,mongo-admin,vk-default') throw new Error(got)
  return got
})
check('All-in-One: a password an older node did not record is neither empty nor another product’s', () => {
  const { adminUser, adminPassword, rootUser, rootPassword, replUser, replPassword } = aioOwnSecrets
  const old = { adminUser, adminPassword, rootUser, rootPassword, replUser, replPassword }
  const line = (family) => connectString({ family, fqdn: 'x.example.net', ports: { client: 14000 } }, old)
  if (line('postgres') !== 'psql "postgresql://postgres@x.example.net:14000/postgres"') throw new Error(line('postgres'))
  if (line('mongodb') !== 'mongosh "mongodb://admin@x.example.net:14000/?authSource=admin"') throw new Error(line('mongodb'))
  if (!line('mysql').endsWith("-p'my-admin'")) throw new Error(line('mysql'))
  const others = runtime.filter((r) => ['postgres', 'mongodb', 'valkey'].includes(r.family))
  const html = renderToString(<CredentialsTab rows={others} sec={old} />) + renderToString(<ConnectTab rows={others.filter((r) => r.family !== 'valkey')} sec={old} onConsole={noop} />)
  if (/my-(admin|root|repl)/.test(html) || html.includes('undefined')) throw new Error('another product’s password is shown')
  if (!html.includes('Passwords in the stack’s toolbar')) throw new Error('it does not say where the password is')
  return html
})

// ---- MariaDB / MySQL Community designer forms ----
// Same reasoning as the All-in-One cards above: these six forms are only reachable
// by selecting a node, so a bad element reference in one of them would blank the
// inspector and nothing else would notice. Effects (the catalog fetch) do not run
// under SSR, so each form renders against its *empty* catalog — which is also the
// real first-paint state, before the fetch resolves.
const upstreamNodes = [{ id: 'pmm1', type: 'pmm', label: 'pmm' }]

const mariadbNode = {
  id: 'md1', type: 'mariadb', label: 'mariadb01', os: 'oraclelinux', osVersion: '9', arch: 'amd64',
  mariadbMajor: '11.4', mariadbVersion: '', gtid: true, pmmNodeId: '', useProxy: false,
  generateCert: true, certTtlValue: 365, certTtlUnit: 'days', exportEnabled: true, exportHostPort: 0,
}
const mysqlceNode = {
  id: 'my1', type: 'mysqlce', label: 'mysql01', os: 'oraclelinux', osVersion: '9', arch: 'amd64',
  mysqlceMajor: '8.4', mysqlceVersion: '', gtid: true, pmmNodeId: '', useProxy: false,
  generateCert: false, exportEnabled: false, exportHostPort: 0,
}
const mdFrame = { id: 'f1', type: 'mariadbrepl', label: 'mariadb', os: 'oraclelinux', osVersion: '9', arch: 'amd64', mariadbMajor: '11.4', mariadbVersion: '', gtid: true, replMode: 'async' }
const galFrame = { ...mdFrame, id: 'f2', type: 'mariadbgalera', label: 'galera' }
const ceFrame = { id: 'f3', type: 'mysqlcerepl', label: 'mysqlce', os: 'oraclelinux', osVersion: '9', arch: 'amd64', mysqlceMajor: '8.4', mysqlceVersion: '', gtid: true, replMode: 'async' }
const idcFrame = { ...ceFrame, id: 'f4', type: 'mysqlceinnodb', label: 'myidc', replMode: 'innodbcluster', mysqlRouter: true }

// Two members: enough to exercise the "exactly one primary" and quorum warnings.
const frameMembers = (fid, type) => [
  { id: `${fid}n1`, type, label: `${type}01`, frameId: fid, role: 'primary', exportEnabled: false },
  { id: `${fid}n2`, type, label: `${type}02`, frameId: fid, role: 'secondary', exportEnabled: false },
]

check('MariaDBNodeForm', () => renderToString(
  <MariaDBNodeForm node={mariadbNode} nodes={upstreamNodes} patchNode={noop} deleteNode={noop} deployed={false} />))
check('MySQLCENodeForm', () => renderToString(
  <MySQLCENodeForm node={mysqlceNode} nodes={upstreamNodes} patchNode={noop} deleteNode={noop} deployed={false} />))
check('MariaDBFrameForm', () => renderToString(
  <MariaDBFrameForm frame={mdFrame} nodes={frameMembers('f1', 'mariadbrepl')} patchFrame={noop} deleteFrame={noop} deployed={false} />))
check('MariaDBGaleraFrameForm', () => renderToString(
  <MariaDBGaleraFrameForm frame={galFrame} nodes={frameMembers('f2', 'mariadbgalera')} patchFrame={noop} deleteFrame={noop} deployed={false} />))
check('MySQLCEFrameForm', () => renderToString(
  <MySQLCEFrameForm frame={ceFrame} nodes={frameMembers('f3', 'mysqlcerepl')} patchFrame={noop} deleteFrame={noop} deployed={false} />))
check('MySQLCEInnoDBFrameForm', () => renderToString(
  <MySQLCEInnoDBFrameForm frame={idcFrame} nodes={frameMembers('f4', 'mysqlceinnodb')} patchFrame={noop} deleteFrame={noop} deployed={false} />))
check('UpstreamMemberForm (with role)', () => renderToString(
  <UpstreamMemberForm node={frameMembers('f1', 'mariadbrepl')[0]} frame={mdFrame} patchNode={noop} deleteNode={noop} deployed={false} roles />))
check('UpstreamMemberForm (Galera, no role)', () => renderToString(
  <UpstreamMemberForm node={{ id: 'g1', label: 'galera01', exportEnabled: true, exportHostPort: 3307 }} frame={galFrame} patchNode={noop} deleteNode={noop} deployed roles={false} />))

// ---- canvas member descriptions ----
// frameMemberSub used to default to 'Galera data node', so every frame type added
// after PXC inherited it — MariaDB and MySQL replication members were labelled as
// Galera data nodes on the canvas. Assert each type answers for itself, and that
// nothing claims Galera unless it actually runs Galera.
check('every frame type describes its own members', () => {
  const galera = new Set(['pxc', 'mariadbgalera'])
  const expected = {
    pxc: 'Galera node',
    mariadbgalera: 'Galera node',
    proxysql: 'ProxySQL',
    mysql: 'Primary',
    mariadbrepl: 'Primary',
    mysqlcerepl: 'Primary',
    innodb: 'Cluster member',
    mysqlceinnodb: 'Cluster member',
    psmrs: 'RS member',
    patroni: 'Patroni node',
    repmgr: 'PostgreSQL + repmgr',
    pgstream: 'PostgreSQL · streaming',
    spock: 'PostgreSQL + Spock',
    valkeycluster: 'Valkey shard',
  }
  const out = []
  for (const [type, want] of Object.entries(expected)) {
    const node = { id: 'n1', role: 'primary' }
    const got = frameMemberSub({ type }, node, [node])
    if (got !== want) throw new Error(`${type}: got "${got}", want "${want}"`)
    if (!galera.has(type) && got.toLowerCase().includes('galera')) {
      throw new Error(`${type} is described as Galera but does not run Galera`)
    }
    out.push(`${type}=${got}`)
  }
  // Valkey with Sentinel has the Valkey Cluster's frame type and no shards.
  const vk = { id: 'f1', type: 'valkeycluster', valkeyMode: 'sentinel' }
  const sub = frameMemberSub(vk, {}), label = nodeTypeLabel({ type: 'valkeycluster', frameId: 'f1' }, [vk])
  if (sub !== 'Valkey + Sentinel' || label !== 'Valkey Sentinel') throw new Error(`a Sentinel member reads "${sub}", "${label}"`)
  // A secondary in a replication frame must read as read-only.
  for (const type of REPL_FRAME_TYPES) {
    const got = frameMemberSub({ type }, { id: 'n2', role: 'secondary' })
    if (!got.includes('read-only')) throw new Error(`${type} secondary: got "${got}"`)
  }
  // An arbitrator wins over the frame's own label.
  if (frameMemberSub({ type: 'pxc' }, { role: 'arbitrator' }) !== 'Arbitrator · garbd') {
    throw new Error('arbitrator description lost')
  }
  return out.join(' ')
})

// ---- the manager, against REAL deployed configs ----
// These payloads were captured from an actual Ubuntu 24.04 deploy of the six new
// node types, so this renders the manager over exactly the shape the backend
// produces — including MariaDB's mariadbConfig, which is a different Go struct from
// mysqlConfig and merely shares its JSON tags.
for (const [nodeId, dep] of Object.entries(realDeps)) {
  check(`MySQLManager over the real ${nodeId} deployment (${dep.config?.serverVersion || '?'})`, () => {
    const html = renderToString(
      <TerminalProvider>
        <MySQLManager stackId={1} nodeId={nodeId} dep={dep} onDeleteNode={noop} />
      </TerminalProvider>,
    )
    // The panel must actually show this node's identity and version, not blanks.
    for (const want of [dep.config.fqdn, dep.config.serverVersion]) {
      if (want && !html.includes(want)) throw new Error(`panel omits ${want}`)
    }
    if (html.includes('undefined')) throw new Error('panel rendered a literal "undefined"')
    return html
  })
}

// The deployed-node surface: a manager's KV rows are the "what do I do with this value"
// question the tooltips were added for, and they are the half that cannot be checked by
// hovering a draft stack in a browser — it has no running containers. Rendering over a
// captured real deployment covers them instead.
check('tooltip: a deployed node\'s panel explains its rows', () => {
  const [nodeId, dep] = Object.entries(realDeps)[0]
  const html = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId={nodeId} dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  // Only the trigger is in the markup: the bubble is portalled on open, which SSR never
  // does. That the trigger is there at all means `help` reached Help with a real string
  // — it renders nothing at all for an undefined one, which is what the dangling-
  // reference check above exists to catch.
  const triggers = (html.match(/What is this\?/g) || []).length
  if (triggers < 5) throw new Error(`only ${triggers} help triggers on a deployed panel`)
  return `${triggers} help triggers`
})

// The Keycloak-SSO tab is driven entirely by dep.config.oidc, which the Go side writes as
// oidcInfo (pgoidc.go) — so this renders the guide over exactly the field names
// applyMySQLOIDC persists. A renamed field would otherwise show up as a blank instruction.
check('MySQLManager: the Keycloak SSO tab renders the accounts the deploy created', () => {
  const dep = {
    state: 'running', containerId: 'abc123def456',
    config: {
      hostname: 'ps1', fqdn: 'ps1.example.net', role: 'standalone', serverId: 1,
      image: 'dbcanvas-systemd:oraclelinux-9-amd64', psVersion: '8.4.11-11.1', ports: [3306],
      oidc: {
        enabled: true, realm: 'dbcanvas', clientId: 'mysql',
        issuer: 'https://keycloak.example.net:8443/realms/dbcanvas',
        consoleUrl: 'https://keycloak.example.net:8443',
        nodeFqdn: 'ps1.example.net', users: ['jane', 'john'],
        group: 'accounting', role: 'accounting', database: 'oidc_demo',
      },
    },
    secrets: { rootUser: 'root', rootPassword: 'root_password', oidcSamplePassword: 'keycloak_user_password' },
  }
  const html = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId="ps1" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (!html.includes('Keycloak SSO')) throw new Error('the SSO tab is missing')
  const guide = renderToString(<OidcLoginGuide engine="ps" info={dep.config.oidc} secrets={dep.secrets} />)
  // The facts have to be on the page, not left to the reader: where Keycloak is, which
  // accounts exist, and the password those accounts actually have.
  for (const want of [
    'oidc-login jane', 'auth_openid_connect', 'ps1.example.net', 'oidc_demo', 'SET ROLE accounting',
    'https://keycloak.example.net:8443', 'jane, john',
    // oidc-login is a wrapper DBCanvas writes, not an upstream tool — say where it is, or it
    // reads as an invented command.
    '/usr/local/bin/oidc-login',
  ]) {
    if (!guide.includes(want)) throw new Error(`login guide omits ${want}`)
  }
  if (guide.includes('undefined')) throw new Error('login guide rendered a literal "undefined"')
  return guide
})

// The PostgreSQL guide has the same job as the Percona Server one: the roles exist on the node
// after deploy, so the panel names them and shows the password rather than printing a placeholder
// username and leaving the reader to find KEYCLOAK_USER_PASSWORD themselves.
check('OidcLoginGuide (pg): names the roles that exist and their password', () => {
  const info = {
    enabled: true, realm: 'dbcanvas', clientId: 'postgres',
    issuer: 'https://keycloak.example.net:8443/realms/dbcanvas',
    consoleUrl: 'https://keycloak.example.net:8443',
    nodeFqdn: 'pg1.example.net', users: ['jane', 'john'],
  }
  const guide = renderToString(<OidcLoginGuide engine="pg" info={info} secrets={{ oidcSamplePassword: 'keycloak_user_password' }} />)
  for (const want of ['pg_oidc_validator', 'jane, john', 'https://keycloak.example.net:8443', 'oauth_issuer=', 'pg1.example.net']) {
    if (!guide.includes(want)) throw new Error(`login guide omits ${want}`)
  }
  if (guide.includes('undefined')) throw new Error('login guide rendered a literal "undefined"')
  return guide
})

// A node deployed before the roles were created has no users in its config: the guide still has
// to render, falling back to the sample name rather than printing an empty list.
check('OidcLoginGuide (pg): an older deployment without users still renders', () => {
  const info = { enabled: true, realm: 'dbcanvas', clientId: 'postgres', issuer: 'https://kc/realms/dbcanvas', nodeFqdn: 'pg1.example.net' }
  const guide = renderToString(<OidcLoginGuide engine="pg" info={info} />)
  if (!guide.includes('user=jane')) throw new Error('the fallback username is gone')
  if (guide.includes('undefined')) throw new Error('login guide rendered a literal "undefined"')
  return guide
})

// --- backup guides ----------------------------------------------------------

// The point of the guide is that a command can be pasted as it stands, so the check is that
// the deployment's own facts reached it: no <stanza>, no <bucket>, no "undefined".
check('BackupGuide (pgbackrest): commands carry the stanza and the unit', () => {
  const cfg = {
    usePgBackRest: true, backupStanza: 'pg-01', backupBucket: 'backup2',
    backupRepo: 'pgbackrest → SeaweedFS S3 (backup2/pgbackrest)',
    service: 'postgresql-18', dataDir: '/var/lib/pgsql/18/data', hostname: 'pg-01',
  }
  if (!renderToString(<BackupGuide engine="pgbackrest" cfg={cfg} nodeLabel="pg-01" />).includes('How to back up and restore')) {
    throw new Error('the guide has no heading')
  }
  const html = renderToString(<PgBackRestGuide cfg={cfg} nodeLabel="pg-01" />)
  for (const want of [
    'pgbackrest --stanza=pg-01 info', 'pgbackrest --stanza=pg-01 check',
    'pgbackrest --stanza=pg-01 --type=full backup', 'expire --set=',
    'systemctl stop postgresql-18', '--type=time --target=',
  ]) {
    if (!html.includes(want)) throw new Error(`the pgBackRest guide omits ${want}`)
  }
  if (html.includes('&lt;stanza&gt;') || html.includes('undefined')) throw new Error('a placeholder survived into a command')
  return html
})

// The guide's body only renders once opened, so the commands themselves are checked on the
// inner components through the same props the tab passes.
check('BackupGuide (barman): every command names the endpoint, bucket and server', () => {
  const cfg = {
    useBarman: true, cluster: 'repmgr-cluster-01', backupServer: 'repmgr-cluster-01',
    backupBucket: 'backup2', backupEndpoint: 'https://seaweedfs-01.example.net:8333',
    backupS3Url: 's3://backup2/barman/repmgr-cluster-01', service: 'postgresql-18',
    dataDir: '/var/lib/pgsql/18/data',
  }
  const html = renderToString(<BarmanGuide cfg={cfg} nodeLabel="repmgr-cluster-01" />)
  for (const want of [
    'barman-cloud-backup-list --cloud-provider aws-s3 --endpoint-url https://seaweedfs-01.example.net:8333 s3://backup2/barman/repmgr-cluster-01 repmgr-cluster-01',
    'barman-cloud-backup-delete', '--backup-id', '--retention-policy',
    'barman-cloud-restore', 'barman-cloud-wal-restore', '/var/lib/pgsql/18/data',
  ]) {
    if (!html.includes(want)) throw new Error(`the barman guide omits ${want}`)
  }
  if (html.includes('undefined') || html.includes('&lt;bucket&gt;')) throw new Error('a placeholder survived into a command')
  return html
})

// The repmgr tab exists because every value these commands need was already in the panel and
// printed nowhere: the per-major config path, the binary that is not on postgres's PATH, and
// which peer a switchover would name.
check('RepmgrGuide: every command carries this cluster\'s own config, binary and peer', () => {
  const cfg = {
    cluster: 'repmgr-cluster-01', hostname: 'repmgr03', nodeId: 3, role: 'standby',
    pgMajor: '17', service: 'postgresql-17',
    repmgrConf: '/etc/repmgr/17/repmgr.conf', repmgrBin: '/usr/pgsql-17/bin/repmgr',
    peers: [
      { nodeId: 1, nodeName: 'repmgr01', fqdn: 'repmgr01.example.net', role: 'primary' },
      { nodeId: 2, nodeName: 'repmgr02', fqdn: 'repmgr02.example.net', role: 'standby' },
    ],
  }
  const html = renderToString(<RepmgrGuide cfg={cfg} nodeLabel="repmgr03" />)
  for (const want of [
    // Every repmgr call is the full path plus this node's own config file.
    'runuser -u postgres -- /usr/pgsql-17/bin/repmgr -f /etc/repmgr/17/repmgr.conf cluster show',
    'node check', 'cluster event --limit=20', 'daemon status',
    // The dry run has to be offered before the real switchover, and --siblings-follow on both.
    'standby switchover --siblings-follow --dry-run',
    'standby switchover --siblings-follow',
    // A rejoin names the peer that was primary, not a placeholder.
    "host=repmgr01.example.net user=repmgr dbname=repmgr",
    '--force-rewind',
    // The peer table, and the unit spelled for this major.
    'repmgr02.example.net', 'repmgr-17',
  ]) {
    if (!html.includes(want)) throw new Error(`the repmgr guide omits ${want}`)
  }
  if (html.includes('undefined') || html.includes('&lt;peer&gt;') || html.includes('&lt;new-primary&gt;')) {
    throw new Error('a placeholder survived into a command')
  }
  return html
})

// --- SeaweedFS --------------------------------------------------------------

// The Buckets tab is the way into the bucket file manager, and it is no longer read-only.
check('SeaweedFSManager: the Buckets tab opens the file manager', () => {
  const dep = {
    state: 'running',
    config: {
      hostname: 'sw1', fqdn: 'sw1.example.net', bucket: 'backups', buckets: ['backups', 'dumps'],
      accessKey: 'dbcanvas', region: 'us-east-1', webPort: 18080,
      internalEndpoint: 'https://sw1.example.net:8333', tls: true,
    },
    secrets: { accessKey: 'dbcanvas', secretKey: 's3cret' },
  }
  const html = renderToString(<SeaweedFSManager stackId={1} nodeId="sw1" dep={dep} onDeleteNode={noop} />)
  if (!html.includes('Buckets')) throw new Error('the Buckets tab is missing')
  return html
})

// A node without OIDC must not grow the tab (cfg.oidc is simply absent).
// ---- data-at-rest encryption on a cluster -----------------------------------
//
// The tick lives on the FRAME (PXC, Percona Server replication) and covers every member, which
// is a different shape from the per-node one and has to render as one: the members are not
// individually configurable, and the form has to say what the deploy will do to all of them.

const baoNodes = [{ id: 'bao1', type: 'openbao', label: 'openbao-01' }]

check('cluster encryption: the frame offers OpenBao only when one is on the canvas', () => {
  const off = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'pxc', pxcMajor: '8.0' }}
    nodes={[]} patchFrame={noop} deployed={false} />)
  if (!/Add the OpenBao node/.test(off)) throw new Error('with no OpenBao the form does not say what to add')
  if (!/disabled/.test(off)) throw new Error('the toggle must be disabled with no OpenBao node')

  const on = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'pxc', pxcMajor: '8.0', enableVault: true, openbaoNodeId: 'bao1' }}
    nodes={baoNodes} patchFrame={noop} deployed={false} />)
  // The three facts a cluster needs that a standalone node does not.
  if (!on.includes('mysql-&lt;host&gt;')) throw new Error('the per-member mount is not explained')
  if (!/xtrabackup-v2/.test(on)) throw new Error('PXC must say rsync SST cannot be used with a vault keyring')
  if (!/default_table_encryption=ON/.test(on)) throw new Error('the default-encryption behaviour is not stated')
  return 'ok'
})

check('cluster encryption: the version decides component vs plugin, on either frame', () => {
  const html84 = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'pxc', pxcMajor: '8.4', enableVault: true, openbaoNodeId: 'bao1' }}
    nodes={baoNodes} patchFrame={noop} deployed={false} />)
  if (!/component_keyring_vault/.test(html84)) throw new Error('8.4 must use the keyring component')
  const html80 = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'mysql', psMajor: '8.0', enableVault: true, openbaoNodeId: 'bao1' }}
    nodes={baoNodes} patchFrame={noop} deployed={false} />)
  if (!/keyring_vault plugin/.test(html80)) throw new Error('8.0 must use the keyring plugin — the component only exists from 8.4')
  // A replication cluster's members are independent servers, not a Galera group: no SST to talk
  // about, and the reason each needs its own key is different.
  if (/xtrabackup-v2/.test(html80)) throw new Error('SST is a PXC concern, not a replication one')
  if (!/replica/.test(html80)) throw new Error('the replica case is not explained')
  return 'ok'
})

const clusterVaultInfo = {
  enabled: true, method: 'component_keyring_vault', addr: 'https://openbao-01.example.net:8200',
  openbao: 'openbao-01.example.net', mount: 'mysql-pxc01', kvVersion: '2',
  confFile: 'component_keyring_vault.cnf (in plugin_dir)', caCert: '/etc/pki/ca-trust/source/anchors/dbcanvas-ca.crt',
}

check('cluster encryption: a member\'s guide says which key is its own', () => {
  const pxc = renderToString(<VaultGuide engine="pxc" info={clusterVaultInfo} />)
  if (!pxc.includes('mysql-pxc01')) throw new Error("the member's own mount is not named")
  if (!/secret_mount_point/.test(pxc)) throw new Error('the one-mount-per-server rule is not given')
  if (!/SST/.test(pxc)) throw new Error('a PXC member should say how a joiner gets its keys')
  const repl = renderToString(<VaultGuide engine="mysql" info={clusterVaultInfo} />)
  if (/SST/.test(repl)) throw new Error('a replica has no SST')
  if (!/replica/.test(repl)) throw new Error('the replica case is not explained')
  // A standalone node has no cluster paragraph at all.
  const ps = renderToString(<VaultGuide engine="ps" info={clusterVaultInfo} />)
  if (/Every member of this cluster/.test(ps)) throw new Error('a standalone node was given the cluster paragraph')
  // And the guide must not tell anyone to set what the deploy already set.
  if (/SET PERSIST default_table_encryption/.test(ps)) throw new Error('default_table_encryption is already on — the guide should say so, not ask for it')
  return 'ok'
})

check('cluster encryption: an encrypted PXC member gets the Encryption tab', () => {
  const dep = {
    state: 'running',
    config: {
      cluster: 'pxc-cluster-01', role: 'regular', hostname: 'pxc01', fqdn: 'pxc01.example.net',
      os: 'oraclelinux', serverVersion: '8.4.5-5.1', ports: [3306], vault: clusterVaultInfo,
    },
    secrets: {},
  }
  // A PXC member on the canvas opens PXCManager, which must offer the tab as MySQLManager does.
  const pxc = renderToString(
    <TerminalProvider>
      <PXCManager stackId={1} nodeId="pxc01" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (!pxc.includes('Encryption')) throw new Error('PXCManager has no Encryption tab for an encrypted member')
  const pxcPlain = renderToString(
    <TerminalProvider>
      <PXCManager stackId={1} nodeId="pxc02" dep={{ state: 'running', config: { ...dep.config, vault: undefined }, secrets: {} }} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (pxcPlain.includes('Encryption')) throw new Error('PXCManager offers an Encryption tab on an unencrypted member')
  const html = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId="pxc01" engine="pxc" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (!html.includes('Encryption')) throw new Error('the Encryption tab is missing on an encrypted member')
  if (!html.includes('OpenBao · component_keyring_vault')) throw new Error('the summary row does not name the method')
  // …and an unencrypted one does not.
  const plain = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId="pxc02" engine="pxc"
        dep={{ state: 'running', config: { ...dep.config, vault: undefined }, secrets: {} }} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (plain.includes('Encryption')) throw new Error('an unencrypted member offers an Encryption tab')
  return 'ok'
})

check('keyring file: offered on a cluster frame without OpenBao, and it says what it does', () => {
  const html = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'pxc', pxcMajor: '8.4', keyringFile: true }}
    nodes={[]} patchFrame={noop} deployed={false} />)
  if (!/Encrypt with a keyring file/.test(html)) throw new Error('the keyring-file option is missing')
  if (!/component_keyring_file/.test(html)) throw new Error('8.4 must use component_keyring_file')
  if (!/pxc_encrypt_cluster_traffic=ON/.test(html)) throw new Error('PXC must say cluster traffic is encrypted too')
  const html80 = renderToString(<FrameVaultFields frame={{ id: 'f1', type: 'mysql', psMajor: '8.0', keyringFile: true }}
    nodes={[]} patchFrame={noop} deployed={false} />)
  if (!/keyring_file plugin/.test(html80)) throw new Error('8.0 must use the keyring_file plugin')
  if (/pxc_encrypt_cluster_traffic/.test(html80)) throw new Error('cluster traffic is a PXC concern')
  return 'ok'
})

check('keyring file: MySQL Community gets the box, and 5.7 does not promise default_table_encryption', () => {
  const ce = renderToString(<KeyringFileFields obj={{ id: 'n1', keyringFile: true }} patch={noop} deployed={false} major="9.7" />)
  if (!/Data-at-rest encryption/.test(ce) || !/component_keyring_file/.test(ce)) throw new Error('the Community box is wrong')
  const old = renderToString(<KeyringFileFields obj={{ id: 'n1', keyringFile: true }} patch={noop} deployed={false} major="5.7" />)
  if (/default_table_encryption=ON/.test(old)) throw new Error('5.7 has no default_table_encryption')
  return 'ok'
})

check('encryption extras: offered per release and distribution, from the feature table', () => {
  const ps = renderToString(<EncryptionExtras obj={{ id: 'n1', keyringFile: true }} patch={noop} deployed={false} major="8.4" />)
  for (const want of ['binlog_encryption', 'innodb_redo_log_encrypt', 'innodb_temp_tablespace_encrypt']) {
    if (!ps.includes(want)) throw new Error(`Percona Server 8.4 does not offer ${want}`)
  }
  if (/needs 8\.0|Percona Server option/.test(ps)) throw new Error('Percona Server 8.4 greys out an option it has')
  const ce = renderToString(<EncryptionExtras obj={{ id: 'n1', keyringFile: true }} patch={noop} deployed={false} major="8.4" community />)
  if (!ce.includes('is a Percona Server option')) throw new Error('MySQL Community must say it has no innodb_temp_tablespace_encrypt')
  const old = renderToString(<EncryptionExtras obj={{ id: 'n1', keyringFile: true }} patch={noop} deployed={false} major="8.0" version="8.0.13-4" />)
  if (!old.includes('needs 8.0.14 or later')) throw new Error('8.0.13 must say binary log encryption needs 8.0.14')
  const pitr = renderToString(<EncryptionExtras obj={{ id: 'n1', keyringFile: true, encryptBinlog: true, useXtraBackup: true, xbPitr: true }} patch={noop} deployed={false} major="8.4" />)
  if (!pitr.includes('point-in-time restore')) throw new Error('binary log encryption with PITR must say why it is refused')
  return 'ok'
})

check('keyring file: the manager names the file and the guide says to back it up', () => {
  const info = { enabled: true, provider: 'file', method: 'component_keyring_file',
    confFile: 'component_keyring_file.cnf (in plugin_dir)', keyringFile: '/var/lib/mysql-keyring/component_keyring_file' }
  const dep = { state: 'running', config: { hostname: 'mysql01', fqdn: 'mysql01.example.net', role: 'standalone', vault: info }, secrets: {} }
  const html = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId="mysql01" engine="mysqlce" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (!html.includes('Keyring file · component_keyring_file')) throw new Error('the summary row does not say keyring file')
  if (html.includes('OpenBao ·')) throw new Error('a file keyring was labelled OpenBao')
  const guide = renderToString(<VaultGuide engine="pxc" info={info} />)
  if (!guide.includes('/var/lib/mysql-keyring/component_keyring_file')) throw new Error('the keyring file is not named')
  if (!/back it up/.test(guide)) throw new Error('the guide must say the file has to be backed up')
  if (/OpenBao/.test(guide)) throw new Error('a file keyring guide mentions OpenBao')
  return 'ok'
})

check('MySQLManager: no Keycloak SSO tab without it', () => {
  const dep = { state: 'running', config: { hostname: 'ps2', fqdn: 'ps2.example.net', role: 'standalone' }, secrets: {} }
  const html = renderToString(
    <TerminalProvider>
      <MySQLManager stackId={1} nodeId="ps2" dep={dep} onDeleteNode={noop} />
    </TerminalProvider>,
  )
  if (html.includes('Keycloak SSO')) throw new Error('the SSO tab showed on a node without OIDC')
  return 'hidden'
})

// --- Packet Inspector -------------------------------------------------------
// The page itself renders only its empty state under SSR (no effects, no fetch),
// so each data-bearing component is rendered over a fixture shaped exactly like
// the decoder's JSON — the packet list, the detail panel, the timeline strip and
// the range controls all read fields the Go side must keep producing.

const pktFixtureSummary = {
  packets: 13227, streams: 41, bytes: 8612851, firstTs: 1785775360.0, lastTs: 1785775372.6,
  protos: { MySQL: 4304, TCP: 1507, TLS: 7416 }, queries: 822, errors: 9, tlsStreams: 24,
  dropped: 0, truncated: 0, format: 'pcap', linkType: 1,
  issueTop: [
    { kind: 'MySQL error 1064', count: 6 },
    { kind: 'High latency', count: 4 },
    { kind: 'TCP zero window', count: 7 },
  ],
}
const pktFixtureCap = {
  id: 'abc123', label: 'mysql-1', stackName: 'packet-inspector-dev', state: 'ready',
  iface: 'eth0', port: 3306, source: 'node', bytes: 8612851, nodePackets: 13227,
  kernelDropped: 0, command: 'tcpdump -i eth0 -s 65535 -n -q -c 60000 port 3306 -w /var/tmp/x.cap',
  ports: { 3306: 'mysql' }, nodeType: 'mysql', summary: pktFixtureSummary,
}
const pktFixturePackets = [
  {
    no: 1221, ts: 1785775365.5, stream: 8, dir: 'c2s', src: '172.29.0.3:41236', dst: '172.29.0.4:3306',
    proto: 'MySQL', info: "Query: INSERT INTO t (v) VALUES ('light-1')", frameLen: 128, payloadLen: 62,
    flags: 'ACK,PSH', seq: 12, ack: 34, window: 502, command: 'COM_QUERY',
    query: "INSERT INTO t (v) VALUES ('light-1')",
  },
  {
    no: 1228, ts: 1785775365.6, stream: 8, dir: 's2c', src: '172.29.0.4:3306', dst: '172.29.0.3:41236',
    proto: 'MySQL', info: 'OK: 1 row(s) affected, insert_id 4', frameLen: 78, payloadLen: 11,
    status: 'Success', rows: 1, lagMs: 1.42, command: 'COM_QUERY',
  },
  {
    no: 1302, ts: 1785775366.1, stream: 8, dir: 's2c', src: '172.29.0.4:3306', dst: '172.29.0.3:41236',
    proto: 'MySQL', info: "Error 1054: Unknown column 'bogus' in 'field list'", frameLen: 120, payloadLen: 53,
    status: "Error 1054 (42S22): Unknown column 'bogus' in 'field list'", errCode: 1054, lagMs: 0.9,
    issues: ["MySQL error 1054: Unknown column 'bogus' in 'field list'"],
  },
  {
    no: 887, ts: 1785775364.2, stream: 1, dir: 'c2s', src: '172.29.0.3:36818', dst: '172.29.0.4:3306',
    proto: 'TCP', info: '[ACK] seq=1986407221 ack=3176508254 win=0', frameLen: 66, payloadLen: 0,
    flags: 'ACK', window: 0, issues: ['TCP zero window — receiver buffer full'],
  },
  {
    no: 4001, ts: 1785775367.0, stream: 11, dir: 'c2s', src: '172.29.0.3:43952', dst: '172.29.0.4:3306',
    proto: 'TLS', info: 'TLS 1.3 Application Data (283 bytes)', frameLen: 349, payloadLen: 288,
    status: 'Encrypted',
  },
]
const pktFixtureTimeline = {
  fromTs: 1785775360.0, toTs: 1785775372.6, fromNo: 1, toNo: 13227, total: 13227,
  buckets: [
    { ts: 1785775360.0, firstNo: 1, lastNo: 312, count: 312, bytes: 40000, warnings: 0, errors: 0, queries: 184 },
    { ts: 1785775361.0, firstNo: 313, lastNo: 432, count: 120, bytes: 12000, warnings: 1, errors: 0, queries: 72 },
    { ts: 1785775362.0, firstNo: 433, lastNo: 1153, count: 721, bytes: 90000, warnings: 0, errors: 2, queries: 262 },
    { ts: 1785775363.0, firstNo: 0, lastNo: 0, count: 0, bytes: 0, warnings: 0, errors: 0, queries: 0 },
  ],
  kinds: pktFixtureSummary.issueTop,
  streams: [
    { index: 8, client: '172.29.0.3:41236', server: '172.29.0.4:3306', label: '#8 client (admin)' },
    { index: 11, client: '172.29.0.3:43952', server: '172.29.0.4:3306', label: '#11 client TLS' },
  ],
}
const pktRange = { fromNo: '', toNo: '', fromTs: '', toTs: '', stream: -1, proto: '', dir: '', issue: '', q: '' }

check('PacketInspector page (empty state)', () => renderToString(<PacketInspector />))
check('packet inspector: capture state', () => renderToString(<PktState cap={pktFixtureCap} />))
check('packet inspector: summary strip', () =>
  renderToString(<PktSummary cap={pktFixtureCap} range={pktRange} setRange={noop} />))
check('packet inspector: timeline strip', () =>
  renderToString(<PktTimeline timeline={pktFixtureTimeline} first={pktFixtureSummary.firstTs} onSelect={noop} />))
check('packet inspector: timeline while loading', () =>
  renderToString(<PktTimeline timeline={null} first={0} onSelect={noop} />))
check('packet inspector: range controls', () =>
  renderToString(<PktRangeControls range={pktRange} setRange={noop} buckets={160} setBuckets={noop}
    summary={pktFixtureSummary} timeline={pktFixtureTimeline} span={12.6} />))
check('packet inspector: filters', () =>
  renderToString(<PktFilters range={pktRange} setRange={noop} summary={pktFixtureSummary}
    streams={pktFixtureTimeline.streams} />))
check('packet inspector: packet list', () => {
  const html = renderToString(<PktList packets={pktFixturePackets} first={pktFixtureSummary.firstTs}
    selectedNo={1228} onSelect={noop} />)
  // The row must show the decoded MySQL, the peers, and the issue text.
  // The list shows proto / info / issues — a TLS row is recognisable by both.
  for (const want of ['light-1', '172.29.0.4:3306', 'zero window', 'TLS', 'Application Data']) {
    if (!html.includes(want)) throw new Error(`packet list omits ${want}`)
  }
  if (html.includes('undefined')) throw new Error('packet list rendered a literal "undefined"')
  return html
})
check('packet inspector: packet list (empty range)', () =>
  renderToString(<PktList packets={[]} first={0} selectedNo={null} onSelect={noop} />))
// Every time-display mode has to render, and the absolute ones must actually show a
// date/time rather than the relative offset they replaced.
for (const mode of ['relative', 'clock', 'datetime', 'utc', 'delta']) {
  check(`packet inspector: packet list time mode ${mode}`, () => {
    const html = renderToString(<PktList packets={pktFixturePackets} first={pktFixtureSummary.firstTs}
      selectedNo={null} onSelect={noop} timeMode={mode} />)
    if (mode === 'datetime' && !/\d{4}-\d{2}-\d{2} /.test(html)) throw new Error('no date rendered')
    if (mode === 'utc' && !html.includes('Z')) throw new Error('no UTC timestamp rendered')
    if (mode === 'relative' && !/\+\d+\.\d{6}/.test(html)) throw new Error('no relative offset rendered')
    return html
  })
}
check('packet inspector: pager', () =>
  renderToString(<PktPager page={{ matched: 13227, offset: 400, limit: 200 }} onPage={noop} />))
for (const p of pktFixturePackets) {
  check(`packet inspector: details for #${p.no} (${p.proto})`, () => {
    const html = renderToString(<PktDetails
      d={{ packet: p, stream: { index: p.stream, version: '8.0.46-37', user: 'admin', tls: p.proto === 'TLS' }, hex: '0000  16 03 03  |...|', bytes: p.frameLen }}
      first={pktFixtureSummary.firstTs} />)
    if (html.includes('undefined')) throw new Error('details rendered a literal "undefined"')
    return html
  })
}

// The server-error-log panel: the events a capture cannot contain.
const pktLogFixture = {
  path: '/var/log/mysqld.log', scanned: 209, windowFrom: 1785775360, windowTo: 1785775372,
  stats: {
    verbosity: 3, suppressionList: '',
    counters: { Aborted_clients: '15', Aborted_connects: '9', Connection_errors_max_connections: '193' },
    hint: 'Aborted_clients is 15 — the server has counted that many clients disappearing without a clean QUIT.',
  },
  top: [{ label: 'Aborted connection', count: 4 }, { label: 'Too many connections', count: 63 }],
  entries: [
    {
      ts: 1785775361, time: '2026-08-03T19:19:01.501234Z', level: 'Note', code: 'MY-010914',
      subsystem: 'Server', class: 'aborted', label: 'Aborted connection',
      reason: 'Got an error reading communication packets',
      message: "Aborted connection 12 to db: 'pi_demo' user: 'app' host: 'mysql-2.example.net' (Got an error reading communication packets).",
      inWindow: true,
    },
    {
      ts: 1785775300, time: '2026-08-03T16:27:09.236842Z', level: 'Warning', code: 'MY-010055',
      subsystem: 'Server', class: 'dns', label: 'Client IP could not be resolved', reason: '',
      message: "IP address '172.29.0.5' could not be resolved: Name or service not known", inWindow: false,
    },
    {
      ts: 1785775362, time: '2026-08-03T19:19:02.000000Z', level: 'ERROR', code: 'MY-010262',
      subsystem: 'Server', class: 'listener', label: 'TCP listener problem', reason: '',
      message: "Can't start server: Bind on TCP/IP port: Address already in use", inWindow: true,
    },
  ],
}
// The upload control has to read as clickable: a bare file input renders as browser chrome
// that looks like static text, which is what it was before.
// The nav icon is its own component; render it at the sizes the sidebar uses so a broken
// path or a missing element is caught rather than shipped as a smudge.
for (const size of [16, 18, 24]) {
  check(`packet inspector: nav icon at ${size}px`, () => {
    const html = renderToString(<Icon.Packet size={size} />)
    if (!html.includes(`width="${size}"`)) throw new Error('size not applied')
    if (!html.includes('viewBox="0 0 24 24"')) throw new Error('wrong viewBox for the icon set')
    if (!html.includes('stroke="currentColor"')) throw new Error('icon must follow the theme colour')
    // Three list rows plus a lens (circle + handle) — five elements, no fill.
    const lines = (html.match(/<line /g) || []).length
    if (lines !== 4) throw new Error(`expected 4 lines (3 rows + handle), got ${lines}`)
    if (!html.includes('<circle')) throw new Error('the lens is missing')
    return html
  })
}

check('packet inspector: file picker (empty)', () => {
  const html = renderToString(<PktFilePick id="f1" accept=".pcap" file={null} onPick={noop}
    placeholder="Choose a capture, or drop it here" />)
  for (const want of ['Choose a capture, or drop it here', 'cursor-pointer', 'border-dashed', 'for="f1"']) {
    if (!html.includes(want)) throw new Error(`picker omits ${want}`)
  }
  // The native input must still be present and reachable, just not visible.
  if (!html.includes('type="file"') || !html.includes('sr-only')) {
    throw new Error('the native input must remain, hidden but focusable')
  }
  return html
})
check('packet inspector: file picker (file chosen)', () => {
  const html = renderToString(<PktFilePick id="f2" accept=".pcap"
    file={{ name: 'pxc01-tcpdump.pcap', size: 18687067 }} onPick={noop} placeholder="unused" />)
  if (!html.includes('pxc01-tcpdump.pcap')) throw new Error('the chosen file is not named')
  if (!html.includes('17.8 MB')) throw new Error('the size is not shown')
  if (!html.includes('remove')) throw new Error('no way to clear the choice')
  return html
})

check('packet inspector: server error log', () => {
  const html = renderToString(<PktServerLog log={pktLogFixture} onReload={noop} />)
  for (const want of ['Aborted connection', 'Got an error reading communication packets',
    'Aborted_clients', 'MY-010055', '/var/log/mysqld.log']) {
    if (!html.includes(want)) throw new Error(`server log panel omits ${want}`)
  }
  return html
})
check('packet inspector: server error log (nothing in window)', () =>
  renderToString(<PktServerLog log={{ path: '/var/log/mysqld.log', source: 'node', scanned: 12, entries: [], top: [], stats: {} }} onReload={noop} />))
// An uploaded capture with no log at all, and one whose log does not overlap the capture —
// the second is the mistake an upload pair actually makes.
check('packet inspector: server error log (none uploaded)', () => {
  const html = renderToString(<PktServerLog onReload={noop}
    log={{ path: '', source: 'upload', scanned: 0, entries: [], top: [],
      note: 'no server log was uploaded with this capture — upload one alongside the pcap to correlate' }} />)
  if (!html.includes('no server log was uploaded')) throw new Error('note not shown')
  return html
})
check('packet inspector: server error log (follows the selected packet)', () => {
  const html = renderToString(<PktServerLog log={pktLogFixture} onReload={noop}
    selectedTs={1785775361.2} selectedNo={1221} />)
  if (!html.includes('nearest')) throw new Error('the nearest record is not marked')
  // renderToString splits adjacent text nodes with comment markers, so the frame number
  // is not contiguous with the label in the HTML — assert on each part.
  if (!html.includes('Nearest record to frame')) throw new Error('no delta line')
  if (!html.includes('1221')) throw new Error('delta line omits the frame number')
  // The sign and the number are separate text nodes too, hence the loose match.
  if (!/[+−](<!-- -->)?\d+\.\d{3}/.test(html)) throw new Error('delta value not rendered')
  if (!html.includes('ring-primary')) throw new Error('the nearest record is not highlighted')
  return html
})
check('packet inspector: server error log (selection with nothing nearby)', () => {
  const html = renderToString(<PktServerLog log={pktLogFixture} onReload={noop}
    selectedTs={1785999999} selectedNo={99} />)
  if (!html.includes('nothing in the log is close to this packet')) {
    throw new Error('a far-away selection should say so')
  }
  return html
})
// Clicking a record is the reverse jump; the rows must advertise it and be clickable.
check('packet inspector: server error log (records are clickable)', () => {
  let picked = null
  const html = renderToString(<PktServerLog log={pktLogFixture} onReload={noop}
    onPick={(ts) => { picked = ts }} />)
  if (!html.includes('Click a record to send the packet list to that moment')) {
    throw new Error('the jump affordance is not shown')
  }
  if (!html.includes('cursor-pointer')) throw new Error('records are not clickable')
  return html
})
// …and the packet list tints the neighbourhood of the record that was clicked.
check('packet inspector: packet list marks a log record\'s moment', () => {
  const html = renderToString(<PktList packets={pktFixturePackets} first={pktFixtureSummary.firstTs}
    selectedNo={null} onSelect={noop} markTs={1785775365.5} />)
  if (!html.includes('bg-warning/10')) throw new Error('no rows tinted for the marked moment')
  return html
})
// ---- PostgreSQL. Same components, a different protocol: the point of the checks below
// is that nothing in the UI is MySQL-only, and that a PostgreSQL capture's own
// vocabulary (SQLSTATE, Patroni, etcd, WAL) actually reaches the screen.
const pgFixtureSummary = {
  packets: 22578, streams: 67, bytes: 14012044, firstTs: 1785824100.0, lastTs: 1785824120.0,
  protos: { PostgreSQL: 18252, TCP: 3656, 'etcd/raft': 596, 'Patroni/REST': 55, 'etcd/client': 19 },
  issueTop: [
    { kind: 'TCP reset', count: 23 },
    { kind: 'Replication lag', count: 2 },
    { kind: 'Deadlock detected', count: 1 },
    { kind: 'A write was attempted on a read-only connection', count: 1 },
  ],
  queries: 4684, errors: 3, tlsStreams: 1, dropped: 0, truncated: 0, format: 'pcap', linkType: 1,
}
const pgFixtureCap = {
  id: 'pg1', label: 'patroni01', stackName: 'pktinspect-pg', state: 'ready', engine: 'postgres',
  iface: 'eth0', port: 5432, source: 'node', bytes: 14012044, nodePackets: 22578, kernelDropped: 0,
  command: 'tcpdump -i eth0 -s 65535 -n -q -c 50000 (port 2379 or port 2380 or port 5432 or port 8008) -w /var/tmp/x.cap',
  ports: { 5432: 'postgres', 8008: 'patroni-rest', 2379: 'etcd-client', 2380: 'etcd-peer' },
  nodeType: 'patroni', summary: pgFixtureSummary,
}
const pgFixturePackets = [
  {
    no: 14, ts: 1785824100.2, stream: 3, dir: 'c2s', src: '172.29.0.6:35570', dst: '172.29.0.4:5432',
    proto: 'PostgreSQL', frameLen: 214, payloadLen: 148, flags: 'ACK,PSH', command: 'Execute',
    info: 'Bind "stmtcache_407f32e38a17…" → portal unnamed portal, 4 parameter(s), largest 10 B | Execute portal unnamed',
    query: 'UPDATE cars SET mileage = mileage + $1 WHERE id = $2',
  },
  {
    no: 61, ts: 1785824101.9, stream: 3, dir: 's2c', src: '172.29.0.4:5432', dst: '172.29.0.6:35570',
    proto: 'PostgreSQL', frameLen: 190, payloadLen: 124, flags: 'ACK,PSH',
    info: 'ERROR 40P01: deadlock detected | detail: Process 5539 waits for ShareLock…',
    status: 'Error 40P01 (deadlock_detected): deadlock detected', errState: '40P01', lagMs: 1204.5,
    issues: ['Deadlock detected — two transactions each held what the other needed'],
  },
  {
    no: 88, ts: 1785824102.4, stream: 9, dir: 's2c', src: '172.29.0.4:5432', dst: '172.29.0.7:44634',
    proto: 'PostgreSQL', frameLen: 1520, payloadLen: 1454, flags: 'ACK,PSH',
    info: 'XLogData: 1.4 KB WAL at 0/25211F38',
  },
  {
    no: 91, ts: 1785824102.5, stream: 9, dir: 'c2s', src: '172.29.0.7:44634', dst: '172.29.0.4:5432',
    proto: 'PostgreSQL', frameLen: 105, payloadLen: 39, flags: 'ACK,PSH',
    info: 'Standby status: write 0/25211F38, flush 0/25211E10, apply 0/25211E10, 24.0 MB behind',
    issues: ['Replication lag 24.0 MB — the standby has flushed 0/25211E10'],
  },
  {
    no: 234, ts: 1785824103.1, stream: 21, dir: 'c2s', src: '172.29.0.8:34420', dst: '172.29.0.4:8008',
    proto: 'Patroni/REST', frameLen: 140, payloadLen: 74, flags: 'ACK,PSH', command: 'GET /primary',
    info: 'GET /primary — "am I the leader?" — 200 yes, 503 no; this is HAProxy\'s write-port health check',
  },
  {
    no: 1291, ts: 1785824105.6, stream: 30, dir: 'c2s', src: '172.29.0.4:60824', dst: '172.29.0.4:2379',
    proto: 'etcd/client', frameLen: 160, payloadLen: 94, flags: 'ACK,PSH', command: 'POST /v3/lease/keepalive',
    info: 'POST /v3/lease/keepalive — a lease — the TTL behind the leader lock',
  },
]

check('packet inspector: PostgreSQL capture state (engine badge)', () => {
  const html = renderToString(<PktState cap={pgFixtureCap} />)
  if (!html.includes('PostgreSQL')) throw new Error('the decoded protocol is not shown')
  return html
})
check('packet inspector: PostgreSQL summary strip', () => {
  const html = renderToString(<PktSummary cap={pgFixtureCap} range={pktRange} setRange={noop} />)
  // The protocol mix and the issue kinds both belong here, and the errors stat must be
  // labelled for the engine that produced them rather than "MySQL errors".
  for (const want of ['Patroni/REST', 'etcd/raft', 'Replication lag', 'PostgreSQL errors']) {
    if (!html.includes(want)) throw new Error(`summary omits ${want}`)
  }
  if (html.includes('MySQL')) throw new Error('a PostgreSQL summary mentions MySQL')
  return html
})
check('packet inspector: TLS advice follows the engine', () => {
  const pg = renderToString(<PktSummary cap={pgFixtureCap} range={pktRange} setRange={noop} />)
  if (!pg.includes('sslmode=prefer') || !pg.includes('pg_stat_statements')) {
    throw new Error('PostgreSQL TLS advice missing')
  }
  if (pg.includes('caching_sha2_password')) throw new Error('MySQL TLS advice shown for PostgreSQL')
  const my = renderToString(<PktSummary cap={{ ...pktFixtureCap, engine: 'mysql',
    summary: { ...pktFixtureSummary, tlsStreams: 2 } }} range={pktRange} setRange={noop} />)
  if (!my.includes('caching_sha2_password')) throw new Error('MySQL TLS advice missing')
  if (my.includes('sslmode=prefer')) throw new Error('PostgreSQL TLS advice shown for MySQL')
  return pg + my
})
check('packet inspector: PostgreSQL packet list', () => {
  const html = renderToString(<PktList packets={pgFixturePackets} first={pgFixtureSummary.firstTs}
    selectedNo={61} onSelect={noop} />)
  // A PostgreSQL row has to show its own vocabulary: SQLSTATE, WAL positions, the
  // cluster's own protocols.
  for (const want of ['40P01', 'XLogData', 'Standby status', 'Patroni/REST', 'etcd/client', '24.0 MB behind']) {
    if (!html.includes(want)) throw new Error(`packet list omits ${want}`)
  }
  if (html.includes('undefined')) throw new Error('packet list rendered a literal "undefined"')
  return html
})
for (const p of pgFixturePackets) {
  check(`packet inspector: PostgreSQL details for #${p.no} (${p.proto})`, () => {
    const html = renderToString(<PktDetails
      d={{ packet: p, stream: { index: p.stream, version: '16.14', user: 'carsim', database: 'rental',
        role: 'postgres', roleLabel: p.proto }, hex: '0000  51 00 00 00  |Q...|', bytes: p.frameLen }}
      first={pgFixtureSummary.firstTs} />)
    if (html.includes('undefined')) throw new Error('details rendered a literal "undefined"')
    // A SQLSTATE is a string and has its own row; it must not be lost with MySQL's
    // numeric error code.
    if (p.errState && !html.includes(p.errState)) throw new Error('SQLSTATE not shown in details')
    return html
  })
}
check('packet inspector: PostgreSQL cluster ports explained', () => {
  const html = renderToString(<PacketInspector />)
  // The page renders in its empty state here; the port-role text itself is what the
  // capture card uses, so check the table that feeds it instead of the mounted card.
  if (!PORT_ROLE_TEXT['patroni-rest'].includes('REST')) throw new Error('no Patroni port role text')
  if (!PORT_ROLE_TEXT['etcd-client'].includes('leader lock')) throw new Error('no etcd port role text')
  if (!PORT_ROLE_TEXT.postgres.includes('WAL')) throw new Error('no PostgreSQL port role text')
  return html
})
check('packet inspector: PostgreSQL issues are severe, ordinary SQL errors are not', () => {
  const severe = ['Deadlock detected', 'Replication lag 24.0 MB', 'FATAL — the server closes',
    'A write was attempted on a read-only connection', 'Password authentication failed']
  for (const s of severe) {
    if (!isSevereIssue(s)) throw new Error(`${s} should be severe`)
  }
  // A unique violation from an application that expects them must not paint the
  // timeline red.
  for (const s of ['ERROR 23505: duplicate key value violates unique constraint',
    'syntax error at or near "form"']) {
    if (isSevereIssue(s)) throw new Error(`${s} should not be severe`)
  }
  return 'ok'
})
check('packet inspector: PostgreSQL server log', () => {
  const html = renderToString(<PktServerLog onReload={noop} log={{
    path: '/var/lib/pgsql/16/data/log/postgresql-Tue.log', source: 'node', scanned: 397, inWindow: 2,
    windowFrom: 1785824070, windowTo: 1785824150,
    top: [{ label: 'Password authentication failed', count: 1 }, { label: 'Database does not exist', count: 1 }],
    entries: [
      { ts: 1785824105.049, time: '2026-08-04 06:48:25.049 UTC', level: 'FATAL', class: 'auth',
        label: 'Password authentication failed', inWindow: true,
        message: 'password authentication failed for user "postgres" | DETAIL: Connection matched pg_hba.conf line 8' },
      { ts: 1785824105.057, time: '2026-08-04 06:48:25.057 UTC', level: 'FATAL', class: 'auth',
        label: 'Database does not exist', inWindow: true, message: 'database "nosuch" does not exist' },
    ],
    stats: { verbosity: 0, suppressionList: '', counters: {},
      hint: 'PostgreSQL logs a dropped or refused connection unconditionally — there is no verbosity setting to check.' },
  }} />)
  for (const want of ['postgresql-Tue.log', 'Password authentication failed', 'unconditionally']) {
    if (!html.includes(want)) throw new Error(`PostgreSQL server log omits ${want}`)
  }
  return html
})

// ---- MongoDB. One port, many kinds of conversation: the checks below are that the kind
// reaches the screen, that MongoDB's own vocabulary does, and that nothing is MySQL-only.
const mgFixtureSummary = {
  packets: 80157, streams: 97, bytes: 41022044, firstTs: 1785830100.0, lastTs: 1785830220.0,
  protos: {
    'MongoDB/replpos': 34008, 'MongoDB/oplog': 19726, TCP: 15850, MongoDB: 9100,
    'MongoDB/heartbeat': 998, 'MongoDB/monitor': 472, 'MongoDB/election': 3,
  },
  issueTop: [
    { kind: 'TCP duplicate ACK', count: 113 },
    { kind: 'Unauthorized (13)', count: 4 },
    { kind: 'DuplicateKey (11000)', count: 3 },
    { kind: 'Election in progress', count: 1 },
  ],
  queries: 1251, errors: 37, tlsStreams: 0, dropped: 0, truncated: 0, format: 'pcap', linkType: 1,
}
const mgFixtureCap = {
  id: 'mg1', label: 'psmrs01', stackName: 'pktinspect-mongo', state: 'ready', engine: 'mongodb',
  iface: 'eth0', port: 27017, source: 'node', bytes: 41022044, nodePackets: 80157, kernelDropped: 0,
  command: 'tcpdump -i eth0 -s 65535 -n -q -c 100000 port 27017 -w /var/tmp/x.cap',
  ports: { 27017: 'mongodb' }, nodeType: 'psmrs', summary: mgFixtureSummary,
}
const mgFixturePackets = [
  {
    no: 19, ts: 1785830100.4, stream: 3, dir: 'c2s', src: '172.30.0.5:45001', dst: '172.30.0.4:27017',
    proto: 'MongoDB/replpos', frameLen: 640, payloadLen: 574, flags: 'ACK,PSH',
    command: 'replSetUpdatePosition',
    info: '[snappy] replSetUpdatePosition admin — optimes: [{…8 fields}, {…8 fields}, {…8 fields}]',
  },
  {
    no: 8742, ts: 1785830104.1, stream: 9, dir: 'c2s', src: '172.30.0.6:45002', dst: '172.30.0.4:27017',
    proto: 'MongoDB/oplog', frameLen: 320, payloadLen: 254, flags: 'ACK,PSH', command: 'find',
    query: 'local.oplog.rs',
    info: '[snappy] find local.oplog.rs — filter {ts: {…1 fields}}, batch 13981010, tailable',
  },
  {
    no: 11965, ts: 1785830108.9, stream: 12, dir: 's2c', src: '172.30.0.4:27017', dst: '172.30.0.9:49636',
    proto: 'MongoDB', frameLen: 410, payloadLen: 344, flags: 'ACK,PSH', lagMs: 2.4, errCode: 11000,
    status: 'Write error 11000: E11000 duplicate key error collection: hotelsim.bookings index: _id_',
    info: 'insert → 1 write error(s), first 11000 DuplicateKey: E11000 duplicate key error',
    issues: ['DuplicateKey (11000) — A unique index rejected the document'],
  },
  {
    no: 12001, ts: 1785830109.2, stream: 14, dir: 'c2s', src: '172.30.0.5:45004', dst: '172.30.0.4:27017',
    proto: 'MongoDB/election', frameLen: 260, payloadLen: 194, flags: 'ACK,PSH',
    command: 'replSetRequestVotes',
    info: 'replSetRequestVotes admin — term: 2, setName: "psmrs-00"',
    issues: ['Election in progress — replSetRequestVotes: a member is standing for primary'],
  },
  {
    no: 12100, ts: 1785830110.0, stream: 16, dir: 'c2s', src: '172.30.0.7:45010', dst: '172.30.0.4:27017',
    proto: 'MongoDB/routed', frameLen: 300, payloadLen: 234, flags: 'ACK,PSH', command: 'find',
    query: 'shlab.orders',
    info: 'find shlab.orders — filter {sk: 42} [shardVersion Timestamp(1785830373, 4)]',
  },
]

check('packet inspector: MongoDB capture state (engine badge)', () => {
  const html = renderToString(<PktState cap={mgFixtureCap} />)
  if (!html.includes('MongoDB')) throw new Error('the decoded protocol is not shown')
  return html
})
check('packet inspector: MongoDB summary strip', () => {
  const html = renderToString(<PktSummary cap={mgFixtureCap} range={pktRange} setRange={noop} />)
  for (const want of ['MongoDB/oplog', 'MongoDB/heartbeat', 'MongoDB errors', 'Election in progress']) {
    if (!html.includes(want)) throw new Error(`summary omits ${want}`)
  }
  if (html.includes('MySQL') || html.includes('PostgreSQL')) {
    throw new Error('a MongoDB summary mentions another engine')
  }
  return html
})
check('packet inspector: MongoDB packet list', () => {
  const html = renderToString(<PktList packets={mgFixturePackets} first={mgFixtureSummary.firstTs}
    selectedNo={11965} onSelect={noop} />)
  for (const want of ['MongoDB/replpos', 'MongoDB/oplog', 'MongoDB/election', 'MongoDB/routed',
    'local.oplog.rs', 'DuplicateKey', 'shardVersion', 'snappy']) {
    if (!html.includes(want)) throw new Error(`packet list omits ${want}`)
  }
  if (html.includes('undefined')) throw new Error('packet list rendered a literal "undefined"')
  return html
})
for (const p of mgFixturePackets) {
  check(`packet inspector: MongoDB details for #${p.no} (${p.proto})`, () => {
    const html = renderToString(<PktDetails
      d={{ packet: p, stream: { index: p.stream, user: 'hotelsim', database: 'hotelsim',
        role: p.proto === 'MongoDB' ? 'client' : p.proto.slice(8), roleLabel: p.proto },
        hex: '0000  e6 00 00 00  |....|', bytes: p.frameLen }}
      first={mgFixtureSummary.firstTs} />)
    if (html.includes('undefined')) throw new Error('details rendered a literal "undefined"')
    return html
  })
}
check('packet inspector: MongoDB connection kinds are explained', () => {
  for (const [kind, needle] of [['heartbeat', '2 seconds'], ['oplog', 'local.oplog.rs'],
    ['routed', 'shard version'], ['replpos', 'write concern'], ['election', 'primary changes']]) {
    if (!MONGO_KIND_TEXT[kind] || !MONGO_KIND_TEXT[kind].includes(needle)) {
      throw new Error(`MONGO_KIND_TEXT.${kind} does not explain ${needle}`)
    }
  }
  return 'ok'
})
check('packet inspector: MongoDB issues are severe, ordinary ones are not', () => {
  for (const s of ['NotWritablePrimary (10107) — This member is not the primary',
    'Election in progress — replSetRequestVotes', 'StaleConfig (13388) — The shard refused',
    'WriteConcernFailed (64)', 'CursorNotFound (43)', 'Chunk migration (moveChunk)']) {
    if (!isSevereIssue(s)) throw new Error(`${s} should be severe`)
  }
  // A unique index doing its job and a driver probing for optional commands are not faults.
  for (const s of ['DuplicateKey (11000) — A unique index rejected the document',
    'CommandNotFound (59)', 'NamespaceNotFound (26)']) {
    if (isSevereIssue(s)) throw new Error(`${s} should not be severe`)
  }
  return 'ok'
})
check('packet inspector: MongoDB TLS advice', () => {
  const html = renderToString(<PktSummary cap={{ ...mgFixtureCap,
    summary: { ...mgFixtureSummary, tlsStreams: 3 } }} range={pktRange} setRange={noop} />)
  if (!html.includes('no in-band upgrade') || !html.includes('system.profile')) {
    throw new Error('MongoDB TLS advice missing')
  }
  if (html.includes('sslmode=prefer') || html.includes('caching_sha2_password')) {
    throw new Error('another engine\'s TLS advice shown for MongoDB')
  }
  return html
})
check('packet inspector: MongoDB server log', () => {
  const html = renderToString(<PktServerLog onReload={noop} log={{
    path: '/var/log/mongo/mongod.log', source: 'node', scanned: 412, inWindow: 3,
    windowFrom: 1785830070, windowTo: 1785830250,
    top: [{ label: 'Slow query', count: 2 }, { label: 'Election succeeded — this member is now primary', count: 1 }],
    entries: [
      { ts: 1785830106.958, time: '2026-08-04T07:39:06.958+00:00', level: 'INFO', class: 'other',
        label: 'Slow query', code: '51803', subsystem: 'WRITE', inWindow: true,
        message: 'Slow query | ns=hotelsim.dailyInventory planSummary=IXSCAN docsExamined=5600 durationMillis=151' },
      { ts: 1785830110.0, time: '2026-08-04T07:40:00.000+00:00', level: 'INFO', class: 'cluster',
        label: 'Election succeeded — this member is now primary', code: '20698', subsystem: 'ELECTION',
        inWindow: true, message: 'Election succeeded, assuming primary role | term=2' },
    ],
    stats: { verbosity: 0, suppressionList: '', counters: {},
      hint: 'MongoDB logs every connection accepted and ended (ids 22943 and 22944) at its default verbosity.' },
  }} />)
  for (const want of ['mongod.log', 'planSummary=IXSCAN', 'Election succeeded', '22943']) {
    if (!html.includes(want)) throw new Error(`MongoDB server log omits ${want}`)
  }
  return html
})

// ---- Valkey. Two protocols on two ports, and a client port that also carries
// replication — so the checks are that the kind reaches the screen and that RESP's own
// vocabulary (MOVED, FULLRESYNC, the cluster bus) does.
const vkFixtureSummary = {
  packets: 897, streams: 40, bytes: 214012, firstTs: 1785840100.0, lastTs: 1785840160.0,
  protos: { TCP: 529, Valkey: 221, 'Valkey/replication': 144, 'Valkey/bus': 78, 'Valkey/pubsub': 3 },
  issueTop: [
    { kind: 'AUTH on an unencrypted connection', count: 35 },
    { kind: 'MOVED', count: 4 },
    { kind: 'KEYS *', count: 1 },
    { kind: 'FULLRESYNC', count: 1 },
  ],
  queries: 105, errors: 13, tlsStreams: 0, dropped: 0, truncated: 0, format: 'pcap', linkType: 1,
}
const vkFixtureCap = {
  id: 'vk1', label: 'valkey01', stackName: 'pktinspect-valkey', state: 'ready', engine: 'valkey',
  iface: 'eth0', port: 6379, source: 'node', bytes: 214012, nodePackets: 897, kernelDropped: 0,
  command: "tcpdump -i eth0 -s 65535 -n -q -c 40000 '(port 6379 or port 16379 or port 26379)' -w /var/tmp/x.cap",
  ports: { 6379: 'valkey', 16379: 'valkey-bus', 26379: 'valkey-sentinel' },
  nodeType: 'valkeycluster', summary: vkFixtureSummary,
}
const vkFixturePackets = [
  {
    no: 116, ts: 1785840100.3, stream: 2, dir: 'c2s', src: '172.31.0.6:44100', dst: '172.31.0.7:6379',
    proto: 'Valkey', frameLen: 120, payloadLen: 54, flags: 'ACK,PSH', command: 'SET',
    query: 'SET session:abc', info: 'SET session:abc ← user=1000;cart=3 (16 bytes) [EX 1800]',
  },
  {
    no: 117, ts: 1785840100.31, stream: 2, dir: 's2c', src: '172.31.0.7:6379', dst: '172.31.0.6:44100',
    proto: 'Valkey', frameLen: 100, payloadLen: 34, flags: 'ACK,PSH', lagMs: 1.2, errState: 'MOVED',
    status: 'Error MOVED: 12182 172.31.0.5:6379',
    info: 'SET → -MOVED 12182 172.31.0.5:6379',
    issues: ['MOVED → slot 12182 is on 172.31.0.5:6379. MOVED — the slot this key belongs to is served by another node'],
  },
  {
    no: 24, ts: 1785840101.0, stream: 5, dir: 's2c', src: '172.31.0.7:6379', dst: '172.31.0.4:44210',
    proto: 'Valkey/replication', frameLen: 126, payloadLen: 60, flags: 'ACK,PSH',
    info: '+FULLRESYNC replid 31b51a3dbeef7ab0… offset 22238 — a full dataset transfer follows',
    issues: ['FULLRESYNC — the primary is about to send its ENTIRE dataset as an RDB snapshot'],
  },
  {
    no: 28, ts: 1785840101.4, stream: 5, dir: 's2c', src: '172.31.0.7:6379', dst: '172.31.0.4:44210',
    proto: 'Valkey/replication', frameLen: 7306, payloadLen: 7240, flags: 'ACK,PSH',
    info: 'RDB payload (diskless), 14.1 KB so far',
  },
  {
    no: 158, ts: 1785840102.0, stream: 5, dir: 's2c', src: '172.31.0.7:6379', dst: '172.31.0.4:44210',
    proto: 'Valkey/replication', frameLen: 104, payloadLen: 38, flags: 'ACK,PSH',
    info: 'propagated: SET prop3:1 ← v1 (2 bytes)',
  },
  {
    no: 1, ts: 1785840100.0, stream: 0, dir: 'c2s', src: '172.31.0.6:52000', dst: '172.31.0.7:16379',
    proto: 'Valkey/bus', frameLen: 2322, payloadLen: 2256, flags: 'ACK,PSH', command: 'bus PING',
    info: 'PING from 00089dc7c673…, claims 5461 slot(s), epoch 3/1, offset 0, 1 gossip section(s)',
  },
]

check('packet inspector: Valkey capture state (engine badge)', () => {
  const html = renderToString(<PktState cap={vkFixtureCap} />)
  if (!html.includes('Valkey')) throw new Error('the decoded protocol is not shown')
  return html
})
check('packet inspector: Valkey summary strip', () => {
  const html = renderToString(<PktSummary cap={vkFixtureCap} range={pktRange} setRange={noop} />)
  for (const want of ['Valkey/bus', 'Valkey/replication', 'Valkey errors', 'FULLRESYNC', 'MOVED']) {
    if (!html.includes(want)) throw new Error(`summary omits ${want}`)
  }
  return html
})
check('packet inspector: Valkey packet list', () => {
  const html = renderToString(<PktList packets={vkFixturePackets} first={vkFixtureSummary.firstTs}
    selectedNo={117} onSelect={noop} />)
  for (const want of ['Valkey/bus', 'Valkey/replication', 'MOVED', 'FULLRESYNC',
    'RDB payload', 'propagated: SET', 'claims 5461 slot(s)']) {
    if (!html.includes(want)) throw new Error(`packet list omits ${want}`)
  }
  if (html.includes('undefined')) throw new Error('packet list rendered a literal "undefined"')
  return html
})
for (const p of vkFixturePackets) {
  check(`packet inspector: Valkey details for #${p.no} (${p.proto})`, () => {
    const html = renderToString(<PktDetails
      d={{ packet: p, stream: { index: p.stream, user: 'default',
        role: p.proto === 'Valkey/bus' ? 'valkey-bus' : 'client', roleLabel: p.proto },
        hex: '0000  2a 33 0d 0a 24 33  |*3..$3|', bytes: p.frameLen }}
      first={vkFixtureSummary.firstTs} />)
    if (html.includes('undefined')) throw new Error('details rendered a literal "undefined"')
    if (p.errState && !html.includes(p.errState)) throw new Error('the error code is not shown')
    return html
  })
}
check('packet inspector: Valkey port roles are explained', () => {
  if (!PORT_ROLE_TEXT.valkey.includes('replication')) throw new Error('no Valkey client-port text')
  if (!PORT_ROLE_TEXT['valkey-bus'].includes('gossip')) throw new Error('no cluster-bus text')
  if (!PORT_ROLE_TEXT['valkey-sentinel'].includes('Sentinel')) throw new Error('no sentinel text')
  return 'ok'
})
check('packet inspector: Valkey issues are severe, ordinary ones are not', () => {
  for (const s of ['MOVED → slot 12182 is on 172.31.0.5:6379', 'READONLY — a write reached a replica',
    'OOM — used_memory is above maxmemory', 'MISCONF — writes are refused',
    'FULLRESYNC — the primary is about to send its ENTIRE dataset',
    'KEYS * — this walks the ENTIRE keyspace', 'FAIL message — a node is telling the cluster',
    'Replication lag 12.0 MB']) {
    if (!isSevereIssue(s)) throw new Error(`${s} should be severe`)
  }
  for (const s of ['WRONGTYPE Operation against a key holding the wrong kind of value',
    'NOSCRIPT No matching script']) {
    if (isSevereIssue(s)) throw new Error(`${s} should not be severe`)
  }
  return 'ok'
})
check('packet inspector: Valkey TLS advice', () => {
  const html = renderToString(<PktSummary cap={{ ...vkFixtureCap,
    summary: { ...vkFixtureSummary, tlsStreams: 2 } }} range={pktRange} setRange={noop} />)
  if (!html.includes('tls-port') || !html.includes('SLOWLOG')) {
    throw new Error('Valkey TLS advice missing')
  }
  return html
})
check('packet inspector: Valkey server log', () => {
  const html = renderToString(<PktServerLog onReload={noop} log={{
    path: 'journal:valkey', source: 'node', scanned: 240, inWindow: 4,
    windowFrom: 1785840070, windowTo: 1785840190,
    top: [{ label: 'Full resync — the whole dataset is being transferred', count: 1 },
      { label: 'Cluster state OK', count: 1 }],
    entries: [
      { ts: 1785840101.0, time: '04 Aug 2026 12:16:19.361', level: 'NOTICE', class: 'replication',
        code: '253', subsystem: 'primary', inWindow: true,
        label: 'Full resync — the whole dataset is being transferred',
        message: 'Starting BGSAVE for SYNC with target: replicas sockets' },
      { ts: 1785840102.0, time: '04 Aug 2026 12:16:20.001', level: 'NOTICE', class: 'cluster',
        code: '253', subsystem: 'primary', inWindow: true, label: 'Cluster state OK',
        message: 'Cluster state changed: ok' },
    ],
    stats: { verbosity: 0, suppressionList: '', counters: {},
      hint: 'Valkey has no aborted-connection counters: INFO\'s stats section counts rejected_connections.' },
  }} />)
  for (const want of ['journal:valkey', 'Full resync', 'Cluster state OK', 'rejected_connections']) {
    if (!html.includes(want)) throw new Error(`Valkey server log omits ${want}`)
  }
  return html
})

check('packet inspector: server error log (window mismatch)', () => {
  const html = renderToString(<PktServerLog onReload={noop}
    log={{ path: 'mysqld.log', source: 'upload', scanned: 40, inWindow: 0, mismatch: true,
      logFrom: 1785000000, logTo: 1785000600, windowFrom: 1785775330, windowTo: 1785775402,
      entries: [], top: [] }} />)
  if (!html.includes('none of them fall in this capture')) throw new Error('mismatch warning not shown')
  return html
})

// --------------------------------------------------------------- Packets: taps and paths
//
// A capture with several taps (pkttaps.go, pktmerge.go): the MySQL login through OpenLDAP
// of the lab run, ps-02 the client, ps-01 the server, intranet-01 the directory and DNS.
// The fixtures follow the JSON the server writes; the page cannot be run against one here.

const tapHosts = [
  { ip: '10.112.1.3', name: 'ps-01', nodeId: 'ps1', stackId: 7, type: 'percona', tap: 't2', frames: 300 },
  { ip: '10.112.1.4', name: 'ps-02', nodeId: 'ps2', stackId: 7, type: 'percona', tap: 't1', frames: 120 },
  { ip: '10.112.1.2', name: 'intranet-01', nodeId: 'in1', stackId: 7, type: 'intranet', tap: 't3', frames: 180 },
]
const tapPeers = [
  { ip: '10.112.1.2', name: 'intranet-01', nodeId: 'in1', stackId: 7, type: 'intranet',
    protos: { LDAP: 3, DNS: 12 }, connections: 3, frames: 140, errors: 0, tapped: true },
  { ip: '10.112.1.4', name: 'ps-02', nodeId: 'ps2', stackId: 7, type: 'percona',
    protos: { MySQL: 1 }, connections: 1, frames: 40, errors: 1, tapped: true },
  { ip: '192.168.5.9', protos: { TCP: 1 }, connections: 1, frames: 2, errors: 0, tapped: false },
]
const tapList = [
  { id: 't1', label: 'ps-02', source: 'node', stackId: 7, nodeId: 'ps2', state: 'ready', iface: 'eth0',
    bytes: 40960, nodePackets: 120, kernelDropped: 0, packets: 120, command: "tcpdump -i eth0 -n '(port 3306) or port 53'",
    clock: { how: 'reference', offsetUs: 0 }, peers: tapPeers.slice(1) },
  { id: 't2', label: 'ps-01', source: 'node', stackId: 7, nodeId: 'ps1', state: 'ready', iface: 'eth0',
    bytes: 90112, nodePackets: 300, kernelDropped: 2, packets: 300, command: "tcpdump -i eth0 -n '(port 3306 or port 389) or port 53'",
    clock: { how: 'shared', offsetUs: 0 }, peers: tapPeers },
  { id: 't3', label: 'intranet-01', source: 'node', stackId: 7, nodeId: 'in1', state: 'ready', iface: 'eth0', vm: true,
    bytes: 50000, nodePackets: 180, kernelDropped: 0, packets: 180, command: "tcpdump -i eth0 -n 'port 389 or port 53'",
    clock: { how: 'matched', offsetUs: 2500000, boundUs: 80, frames: 41 }, peers: [] },
]
const tapCap = {
  ...pktFixtureCap, id: 'path1', label: 'ps-02 · ps-01 · intranet-01', taps: tapList, hosts: tapHosts,
  summary: { ...pktFixtureSummary, tlsStreams: 0 },
}
const tapPackets = [
  { no: 1, ts: 1785775360.1, stream: 0, dir: 'c2s', src: '10.112.1.3:41236', dst: '10.112.1.2:389', proto: 'LDAP',
    info: 'bindRequest cn=admin', frameLen: 120, payloadLen: 54, tap: 't2',
    seen: [{ tap: 't3', ts: 1785775360.100005 }, { tap: 't2', ts: 1785775360.1 }], transitUs: 5 },
  { no: 2, ts: 1785775360.2, stream: 1, dir: 'c2s', src: '10.112.1.4:5000', dst: '10.112.1.3:3306', proto: 'MySQL',
    info: 'Login', frameLen: 90, payloadLen: 30, tap: 't2' },
  { no: 3, ts: 1785775360.3, stream: 2, dir: 'c2s', src: '192.168.5.9:6000', dst: '10.112.1.3:3306', proto: 'TCP',
    info: 'SYN', frameLen: 60, payloadLen: 0, tap: 't2', issues: ['Not seen at ps-02 — lost between ps-02 and ps-01, or dropped by that tap'] },
]

check('packets taps: helpers name hosts, sightings, clocks and budgets', () => {
  const hm = pktHostMap(tapHosts)
  const eq = (a, b, what) => { if (a !== b) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
  eq(pktHostOf('10.112.1.3:3306'), '10.112.1.3', 'host of ip:port')
  eq(pktHostOf('10.112.1.3'), '10.112.1.3', 'host of a bare address')
  eq(pktNameAddr('10.112.1.3:3306', hm), 'ps-01:3306', 'named address keeps its port')
  eq(pktNameAddr('10.112.1.2', hm), 'intranet-01', 'named address without a port')
  eq(pktNameAddr('192.168.5.9:6000', hm), '192.168.5.9:6000', 'an unnamed address is left alone')
  eq(pktNameAddr('10.112.1.3:3306', null), '10.112.1.3:3306', 'no hosts, no change')
  const labels = pktTapLabels(tapList)
  eq(pktSeenText(tapPackets[0], labels), 'ps-01 → intranet-01 +5 µs', 'two sightings with transit')
  eq(pktSeenText(tapPackets[1], labels), 'only at ps-01', 'one sighting')
  eq(pktSeenText({ seen: [{ tap: 't1', ts: 2 }, { tap: 't2', ts: 1 }, { tap: 't3', ts: 3 }] }, labels),
    'ps-01 → ps-02 → intranet-01', 'three sightings, no transit, in time order')
  eq(pktSeenText({}, labels), '', 'a one-tap frame has no Seen at')
  eq(pktClockText({ how: 'shared' }), 'shared clock', 'shared clock')
  eq(pktClockText({ how: 'matched', offsetUs: 2500000, boundUs: 80, frames: 41 }), 'offset +2.5 s ± 80 µs from 41 frames', 'matched clock')
  eq(pktClockText({ how: 'none' }), 'no common frames: clock not aligned', 'no common frames')
  eq(pktDuration(1409.7), '1.41 ms', 'ms')
  eq(pktDuration(-120, true), '−120 µs', 'negative µs')
  let b = pktPathBudget(3, 50000)
  eq(b.packets, 50000, 'three taps keep 50,000 each'); eq(b.lowered, false, 'not lowered')
  b = pktPathBudget(8, 100000)
  eq(b.packets, 50000, 'eight taps share 400,000'); eq(b.lowered, true, 'lowered')
  eq(b.bytes, Math.floor(192 * 1024 * 1024 / 8), 'size budget divided')
  eq(pktPeersToPath(tapList[1], tapPeers, { '10.112.1.2': true, '192.168.5.9': true }).join(','), '7:ps1,7:in1',
    'the tap first, then the ticked nodes; an address outside every stack is dropped')
  eq(pktPeersToPath({ label: 'x.pcap' }, tapPeers, { '10.112.1.4': true }).join(','), '7:ps2', 'an uploaded tap has no node')
  const g = pktGroupTaps([
    { stackId: 7, stackName: 'pkt-lab', nodeId: 'in1', label: 'intranet-01', type: 'intranet', database: false },
    { stackId: 7, stackName: 'pkt-lab', nodeId: 'ps2', label: 'ps-02', type: 'percona', engine: 'mysql', port: 3306, database: true },
    { stackId: 7, stackName: 'pkt-lab', nodeId: 'ps1', label: 'ps-01', type: 'percona', engine: 'mysql', port: 3306, database: true },
    { stackId: 9, stackName: 'other', nodeId: 'a', label: 'aa', type: 'client', database: false },
  ])
  eq(g.map((x) => x.stackName).join(','), 'pkt-lab,other', 'grouped by stack')
  eq(g[0].nodes.map((n) => n.label).join(','), 'ps-02,ps-01,intranet-01', 'database nodes first, in the server order')
  const e = new Error('could not start every tap: intranet-01: no tcpdump — start again with skipFailed to capture without them')
  e.status = 502
  eq(pktStartFailedTaps(e), true, 'a 502 naming failed taps is recognised')
  eq(pktStartFailedTaps(new Error('x')), false, 'any other error is not')
  return 'ok'
})
check('packets taps: list names hosts and has Seen at', () => {
  const html = renderToString(<PktList packets={tapPackets} first={1785775360} selectedNo={null} onSelect={noop}
    hosts={pktHostMap(tapHosts)} tapLabels={pktTapLabels(tapList)} />)
  for (const want of ['Seen at', 'ps-01:3306', 'intranet-01:389', 'ps-02:5000', '192.168.5.9:6000', 'only at ps-01', '+5 µs']) {
    if (!html.includes(want)) throw new Error(`list lacks ${want}`)
  }
  return html
})
check('packets taps: one-tap list keeps its columns', () => {
  const html = renderToString(<PktList packets={pktFixturePackets} first={pktFixtureSummary.firstTs} selectedNo={null} onSelect={noop} />)
  if (html.includes('Seen at')) throw new Error('a one-tap capture must not get a Seen at column')
  return html
})
check('packets taps: details show sightings and names', () => {
  const html = renderToString(<PktDetails d={{ packet: tapPackets[0], stream: null, hex: '', bytes: 120 }}
    first={1785775360} hosts={pktHostMap(tapHosts)} tapLabels={pktTapLabels(tapList)} />)
  for (const want of ['Seen at', 'intranet-01', 'ps-01:41236', 'transit', '5 µs']) {
    if (!html.includes(want)) throw new Error(`details lack ${want}`)
  }
  return html
})
check('packets taps: summary has the Taps line', () => {
  const html = renderToString(<PktSummary cap={tapCap} range={pktRange} setRange={noop} />)
  for (const want of ['Taps:', 'shared clock', 'offset +2.5 s ± 80 µs from 41 frames', 'reference clock']) {
    if (!html.includes(want)) throw new Error(`summary lacks ${want}`)
  }
  return html
})
check('packets taps: one line per tap while capturing', () => {
  const live = { ...tapCap, state: 'capturing', taps: tapList.map((t, i) => ({ ...t, state: i === 2 ? 'skipped' : 'capturing', error: i === 2 ? 'tcpdump not found' : '' })) }
  const html = renderToString(<PktTapLines cap={live} />)
  for (const want of ['ps-02', 'capturing', 'skipped', 'tcpdump not found', '40.0 KB', 'tcpdump -i eth0']) {
    if (!html.includes(want)) throw new Error(`tap lines lack ${want}`)
  }
  if (renderToString(<PktTapLines cap={pktFixtureCap} />) !== '') throw new Error('a one-node capture has no tap lines')
  return html
})
check('packets taps: download per tap', () => {
  const html = renderToString(<PktTapDownloads cap={tapCap} />)
  if (!html.includes('per tap')) throw new Error('no per-tap download menu')
  const one = renderToString(<PktTapDownloads cap={pktFixtureCap} />)
  if (!one.includes('download .pcap') || !one.includes('/download"')) throw new Error('one-node download changed')
  return html
})
check('packets taps: peers seen', () => {
  const html = renderToString(<PktPeersPanel cap={{ ...tapCap, taps: [tapList[1], tapList[0], tapList[2]] }} onCaptureAgain={noop} />)
  for (const want of ['Peers seen', 'intranet-01', 'LDAP 3', 'not a node of a stack', 'Capture again', 'tapped']) {
    if (!html.includes(want)) throw new Error(`peers lack ${want}`)
  }
  return html
})
check('packets taps: path form', () => {
  const taps = [
    { stackId: 7, stackName: 'pkt-lab', nodeId: 'ps1', label: 'ps-01', type: 'percona', engine: 'mysql', port: 3306, database: true },
    { stackId: 7, stackName: 'pkt-lab', nodeId: 'in1', label: 'intranet-01', type: 'intranet', database: false },
  ]
  const html = renderToString(<PktPathForm taps={taps} selection={[{ key: '7:ps1', filter: '', allPorts: false }]}
    setSelection={noop} opts={{ seconds: 20, packets: 50000, snaplen: 65535 }} setOpts={noop} />)
  for (const want of ['pkt-lab', 'ps-01', 'intranet-01', 'not a database', 't1', 'for one, use the One node tab', 'Budget for the capture', 'Extra BPF filter for ps-01']) {
    if (!html.includes(want)) throw new Error(`path form lacks ${want}`)
  }
  const none = renderToString(<PktPathForm taps={[]} selection={[]} setSelection={noop}
    opts={{ seconds: 20, packets: 50000, snaplen: 65535 }} setOpts={noop} />)
  if (!none.includes('No node is running')) throw new Error('empty path form says nothing')
  return html
})


// --- Packets: reading views -------------------------------------------------------
//
// The fixtures in pkt-views.json are what the Go endpoints answer for the lab's slow
// directory login (app/testdata/packets-lab/mysql-ldap, three taps, 200 ms on the
// directory): /chains, /chains/0?delay=intranet-01:200, /findings, /overview, /ladder at
// two levels, a refused filter, /expect, /recipes and /recipes/slow-dependency.
const pvx = pktViewsFx
const pvPlan = {
  stackId: 7, from: 'n2', to: 'n1', include: ['directory', 'dns'],
  taps: [
    { stackId: 7, nodeId: 'n2', label: 'ps-02', type: 'percona', role: 'client', address: '10.112.1.4', filter: '(host 10.112.1.3 and port 3306) or port 53', why: 'the client', running: true },
    { stackId: 7, nodeId: 'n1', label: 'ps-01', type: 'percona', role: 'server', address: '10.112.1.3', port: 3306, engine: 'mysql', filter: '(host 10.112.1.4 and port 3306) or (host 10.112.1.2 and (port 389 or port 636)) or port 53', why: 'the server', running: true },
    { stackId: 7, nodeId: 'n3', label: 'intranet-01', type: 'intranet', role: 'directory', alsoRoles: ['dns'], address: '10.112.1.2', filter: '(host 10.112.1.3 and (port 389 or port 636)) or port 53', why: 'ps-01 authenticates against it', running: true },
  ],
  left: [{ stackId: 7, nodeId: 'p1', label: 'pmm-01', role: 'monitor', why: 'not on the path' }],
  hosts: [], notes: ['intranet-01 also answers DNS'],
}
const pvTaps = pvPlan.taps.map((t) => ({ stackId: 7, stackName: 'pkt-lab', nodeId: t.nodeId, label: t.label, type: t.type, database: t.role === 'server', engine: t.engine, port: t.port }))

check('packets views: numbers', () => {
  const want = [[pktMs(0.0639), '0.06 ms'], [pktMs(1811.45), '1,811.5 ms'], [pktMs(0.004), '<0.01 ms'], [pktMs(12400), '12.4 s']]
  for (const [got, w] of want) if (got !== w) throw new Error(`pktMs: ${got}, want ${w}`)
  const t = pktTicks(5653, 6)
  if (t[0] !== 0 || t[t.length - 1] < 5000 || t.length > 8) throw new Error(`ticks ${t}`)
  if (pktDelayParam({ 'intranet-01': 200, 'ps-01': 0 }) !== 'intranet-01:200') throw new Error('delay param')
  return 'ok'
})
check('packets views: ladder geometry from /ladder', () => {
  const d = pvx.ladderOpen
  const pos = pktLanePos(d.lifelines)
  if (d.lifelines.map((l) => l.name).join() !== 'ps-02,ps-01,intranet-01') throw new Error('lifelines out of path order')
  const dns = d.rows.find((r) => r.proto === 'DNS' && r.from === 'ps-02')
  const a = pktArrow(dns, pos)
  if (!a.right || Math.round(a.left) !== 17 || Math.round(a.width) !== 67) throw new Error(`arrow ${JSON.stringify(a)}`)
  const back = pktArrow({ fromIp: '10.112.1.2', toIp: '10.112.1.4' }, pos)
  if (back.right) throw new Error('an answer to the left points right')
  if (!pktArrow({ fromIp: '10.112.1.3', toIp: '10.112.1.3' }, pos).self) throw new Error('a row within one host is not a stub')
  if (pktRowFrame(dns) !== dns.frames[0]) throw new Error('row frame')
  return 'ok'
})
check('packets views: ladder renders lifelines, chains, arrows, errors and weak links', () => {
  const d = { ...pvx.ladderOpen, rows: pvx.ladderOpen.rows.map((r, i) => (i === 3 ? { ...r, weak: true } : r)) }
  const weakEx = d.rows[3].exchange
  const exById = { [weakEx]: { id: weakEx, label: 'Login', link: { rule: 'window', strength: 'weak', why: 'two logins waited at once', candidates: [2, 25] } }, 25: { id: 25, label: 'Login over TLS' } }
  const html = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} onToggle={noop} onOpenChain={noop}
    onPickRow={noop} chainId={0} firstTs={pvx.capture.summary.firstTs} exById={exById} />)
  for (const want of ['ps-02', 'ps-01', 'intranet-01', 'tap t3', 'Login of testuser01', 'aria-expanded="true"', 'dashed', '(weak link)',
    'Candidates: #2', 'password hidden', 'Chains', 'Frames', 'error']) {
    if (!html.includes(want)) throw new Error(`ladder lacks ${want}`)
  }
  if ((html.match(/data-prow/g) || []).length !== d.rows.length) throw new Error('not one focusable row per ladder row')
  if (!pktWeakText(exById[weakEx], exById).includes('#25 Login over TLS')) throw new Error('weak tooltip lacks the candidates')
  const err = d.rows.find((r) => r.outcome === 'error')
  if (!err) throw new Error('the lab login has an error row (1064)')
  const one = renderToString(<PktLadder data={{ lifelines: [d.lifelines[1]], rows: [] }} level="exchange" setLevel={noop} open={[]} />)
  if (!one.includes('Nothing matches')) throw new Error('empty ladder says nothing')
  return html
})
check('packets views: waterfall from /chains and exchange rows', () => {
  const m = pktWaterfall(pvx.chains.chains, pvx.ladderOpen.rows.filter((r) => r.kind === 'exchange'))
  if (m.rows[0].kind !== 'chain' || Math.round(m.spanMs) < 1800) throw new Error(`waterfall ${m.rows.length} rows, ${m.spanMs} ms`)
  if (m.rows.some((r) => r.left < 0 || r.left > 100 || r.left + r.width > 100.01)) throw new Error('a bar is off the axis')
  const html = renderToString(<PktWaterfall model={m} onOpenChain={noop} onPickRow={noop} />)
  for (const want of ['Login of testuser01', 'Time axis', 'took', 'DNS']) if (!html.includes(want)) throw new Error(`waterfall lacks ${want}`)
  return html
})
check('packets views: map from /overview', () => {
  const m = pktMapModel(pvx.capture, pvx.overview.lanes, pvx.ladderOpen.lifelines)
  if (m.nodes.length !== 3 || m.edges.length !== 3 || !m.nodes.every((n) => n.tapped)) throw new Error(`map ${m.nodes.length} nodes ${m.edges.length} edges`)
  const f = pktEdgeFilter(m.edges[0])
  if (!/^host:\S+ host:\S+$/.test(f)) throw new Error(`edge filter ${f}`)
  const html = renderToString(<PktMapView model={m} filter={f} onFilter={noop} />)
  for (const want of ['tapped · t1', 'exchanges', 'aria-pressed="true"', 'Filter to this pair']) if (!html.includes(want)) throw new Error(`map lacks ${want}`)
  const untapped = pktMapModel({ ...pvx.capture, taps: pvx.capture.taps.slice(0, 2), hosts: pvx.capture.hosts.map((h) => (h.name === 'intranet-01' ? { ...h, tap: '' } : h)) }, pvx.overview.lanes, [])
  if (untapped.nodes.find((n) => n.name === 'intranet-01').tapped) throw new Error('an untapped host is drawn tapped')
  if (!renderToString(<PktMapView model={untapped} filter="" onFilter={noop} />).includes('not tapped')) throw new Error('map does not say not tapped')
  return html
})
check('packets views: chain panel from /chains/0', () => {
  const d = pvx.chain0
  const tree = pktTreeRows(d.tree)
  if (tree.length !== d.tree.length || tree[0].level !== 0 || !tree.some((x) => x.level >= 2)) throw new Error('tree depth')
  const p = pktPredict(d, { 'intranet-01': 200 })
  // 8 round trips ps-01 ⇄ intranet-01 and 1 ps-02 ⇄ intranet-01, each carrying 200 ms.
  if (p.added !== 1800 || Math.round(p.predicted) !== Math.round(d.time.totalMs + 1800)) throw new Error(`prediction ${JSON.stringify(p)}`)
  const html = renderToString(<PktChainDetail detail={d} applied={{ 'intranet-01': 200 }} onApply={noop} onPickFrame={noop} onTryIt={noop} />)
  for (const want of ['Where the time went', 'waiting on intranet-01', '99.8 %', 'includes the 200 ms delay', 'Round trips in sequence',
    'ps-01 and intranet-01', 'Findings', 'Secret in the clear', 'Delay on ps-01, in milliseconds', 'Predicted', 'Try it for real', 'Exchanges']) {
    if (!html.includes(want)) throw new Error(`chain panel lacks ${want}`)
  }
  const shell = renderToString(<PktChainPanel capId="x" cid={0} onClose={noop} />)
  if (!shell.includes('Close the chain panel')) throw new Error('chain panel has no named close button')
  return html
})
check('packets views: a MongoDB chunk migration in the chain panel', () => {
  const html = renderToString(<PktChainDetail detail={pktMigrationFixture} onApply={noop} onPickFrame={noop} onTryIt={noop} />).replace(/<!-- -->/g, '')
  for (const want of ['Chunk migration', 'lab.orders', 'rs1', 'rs2', 'Committed on 10.112.0.8', 'Phases of the migration',
    'catch-up', 'release critical section', 'StaleConfig', 'after the commit', 'then the retry on psmdb-s3r1']) {
    if (!html.includes(want)) throw new Error(`migration section lacks ${want}`)
  }
  if (html.includes('Chunk migration of lab.orders {cust: 500}..{cust: 750} from rs1 (psmdb-s2r1) to rs2 (psmdb-s3r1): request')) throw new Error('the long summary repeats the migration section')
  return html
})
check('packets views: findings strip and filter bar', () => {
  const html = renderToString(<PktFindingsStrip data={pvx.findings} onOpen={noop} />)
  for (const want of ['What this capture shows', 'Secret in the clear', 'Error', 'show all', 'per-frame issue']) if (!html.includes(want)) throw new Error(`findings lack ${want}`)
  const bad = renderToString(<PktFilterBar value="colour:red" error={pvx.badFilter.error} onApply={noop} />)
  if (!bad.includes('role="alert"') || !bad.includes('unknown filter token') || !bad.includes('aria-invalid="true"')) throw new Error('filter error not shown inline')
  return html
})
check('packets views: ladder measure between two rows', () => {
  const d = pvx.ladderOpen
  const ia = d.rows.findIndex((r) => r.proto === 'DNS' && r.from === 'ps-02')
  const ib = d.rows.findIndex((r) => r.label.startsWith('LDAP bind cn=admin'))
  const m = pktMeasure(d.rows, ib, ia)
  // From the client's DNS lookup (0 ms) to the first LDAP bind (603 ms), whichever is picked first.
  if (m.from !== d.rows[ia] || Math.round(m.dtMs) !== 603) throw new Error(`measure Δ ${m.dtMs}`)
  if (!(m.between.exchange >= 5) || m.frames !== 26 - 1 - 1) throw new Error(`in between ${JSON.stringify(m.between)} frames ${m.frames}`)
  const txt = pktMeasureText(m)
  if (!txt.startsWith('Δ 603.') || !txt.includes('exchanges in between') || !txt.includes('24 frames apart')) throw new Error(txt)
  if (pktMeasure(d.rows, ia, ia) !== null) throw new Error('a row measured against itself')
  const ka = pktLadderKey(d.rows[ia])
  const kb = pktLadderKey(d.rows[ib])
  const html = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} onToggle={noop} onOpenChain={noop}
    onPickRow={noop} chainId={null} firstTs={pvx.capture.summary.firstTs} measure={{ a: ka, b: kb }} setMeasure={noop} />)
  for (const want of ['data-pmeasure', 'aria-live="polite"', 'Δ 603.', '┌ from', '└ to', ', measure from', ', measure to', 'Clear the measure (Esc)', 'Shift-click a second row']) {
    if (!html.includes(want)) throw new Error(`measure lacks ${want}`)
  }
  const half = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} measure={{ a: ka, b: '' }} setMeasure={noop} />)
  if (!half.includes('shift-click another row')) throw new Error('a half measure does not say what to do next')
  const none = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} />)
  if (none.includes('data-pmeasure') || !none.includes('aria-live="polite"')) throw new Error('the live region is not there before a measure, or a measure shows without one')
  return html
})
check('packets views: ladder time axis to scale', () => {
  const d = pvx.ladderOpen
  const L = pktScaleLayout(d.rows)
  if (L.order.length !== d.rows.length || new Set(L.order).size !== d.rows.length) throw new Error('to scale loses or repeats rows')
  for (let k = 1; k < L.order.length; k++) if (d.rows[L.order[k]].t < d.rows[L.order[k - 1]].t) throw new Error('to scale is not in time order')
  // The two logins are two seconds apart: that gap is cut, the 200 ms waits on the directory are drawn.
  const cut = L.gaps.filter((g) => g.brk)
  if (cut.length !== 1 || Math.round(cut[0].ms) < 1900) throw new Error(`cuts ${JSON.stringify(cut)}`)
  if (!L.gaps.some((g) => !g.brk && g.px >= 40)) throw new Error('no 200 ms gap drawn to scale')
  if (L.gaps.some((g) => !g.brk && g.px > L.unitPx * 3)) throw new Error('a drawn gap is taller than three units')
  const html = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} axis="scale" setAxis={noop} firstTs={pvx.capture.summary.firstTs} />)
  for (const want of ['data-pgap="break"', '≈ 2,0', 'cut', 'to scale', 'after a cut gap of', 'aria-pressed="true"']) if (!html.includes(want)) throw new Error(`to scale lacks ${want}`)
  if ((html.match(/data-prow/g) || []).length !== d.rows.length) throw new Error('to scale is not one focusable row per row')
  const rows = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} />)
  if (rows.includes('data-pgap') || !rows.includes('to scale')) throw new Error('the default axis is not rows, or the switch is missing')
  return html
})
check('packets views: map playback', () => {
  const m = pktMapModel(pvx.capture, pvx.overview.lanes, pvx.ladderOpen.lifelines)
  const ov = pvx.overview
  const err = m.edges.find((e) => e.errors)
  const eb = err.errorsAt.findIndex((x) => x > 0)
  const at = pktPlayAt(m.edges, ov, eb * ov.bucketMs + 1, 0)
  if (at.bucket !== eb || !at.active[err.key]?.errors) throw new Error(`play at the error ${JSON.stringify(at)}`)
  // The lab's first moment is the client's DNS lookup only.
  const first = pktPlayAt(m.edges, ov, 0, 0)
  if (Object.keys(first.active).length !== 1 || !first.active[m.edges.find((e) => e.aName === 'intranet-01' && e.bName === 'ps-02').key]) throw new Error(`first moment ${JSON.stringify(first.active)}`)
  const next = pktPlayStep(m.edges, ov, 0, 1)
  if (!(next > 0) || !Object.keys(pktPlayAt(m.edges, ov, next, 0).active).length) throw new Error(`step to ${next}`)
  if (pktPlayStep(m.edges, ov, next, -1) !== 0 || pktPlayStep(m.edges, ov, 0, -1) !== 0) throw new Error('step back does not reach the first moment, or moves before it')
  const idle = renderToString(<PktMapView model={m} overview={ov} filter="" onFilter={noop} reducedMotion={false} />)
  for (const want of ['data-pplay', 'Play', '1×', '10×', '100×', 'Playback position', 'aria-live="polite"', 'The whole capture']) if (!idle.includes(want)) throw new Error(`map play lacks ${want}`)
  const html = renderToString(<PktMapView model={m} overview={ov} filter="" onFilter={noop} reducedMotion={false} startAt={eb * ov.bucketMs + 1} />)
  for (const want of ['data-pedge="error"', '✕ error', 'Paused', ' of 5.65 s', 'now: ', 'Show the whole capture', 'animate-pulse']) if (!html.includes(want)) throw new Error(`playing map lacks ${want}`)
  const still = renderToString(<PktMapView model={m} overview={ov} filter="" onFilter={noop} reducedMotion startAt={eb * ov.bucketMs + 1} />)
  if (still.includes('aria-pressed="false">') && still.includes('>Play<')) throw new Error('reduced motion still offers Play')
  if (still.includes('animate-pulse') || !still.includes('Reduced motion is on') || !still.includes('Step')) throw new Error('reduced motion flashes or has no steps')
  return html
})
check('packets views: recorder hit selects in the Ladder', () => {
  const d = pvx.ladderOpen
  const ex = d.rows.filter((r) => r.kind === 'exchange').map((r) => ({ id: r.exchange, chain: r.chain, kind: r.label.startsWith('LDAP connection') ? 'connection' : 'command', frames: r.frames, start: r.t, end: r.end, durMs: r.durMs }))
  // Frame 26 is the LDAP bind's: its connection lists it too, the bind is the shorter.
  const x = pktExchangeForFrame(ex, 26, 0)
  if (!x || !d.rows.find((r) => r.exchange === x.id).label.startsWith('LDAP bind')) throw new Error(`exchange for frame 26: ${JSON.stringify(x)}`)
  if (pktExchangeForFrame(ex, 999999, 0) !== null) throw new Error('a frame in no exchange found one')
  const i = pktRowForFrame(d.rows, 26)
  if (i < 0 || d.rows[i].exchange !== x.id) throw new Error(`row for frame 26: ${i}`)
  if (pktRowForFrame(d.rows, 999999) !== -1) throw new Error('a frame in no row found one')
  const key = pktLadderKey(d.rows[i])
  const html = renderToString(<PktLadder data={d} level="chain" setLevel={noop} open={[0]} selectedKey={key} revealKey={key} revealN={1} />)
  const at = html.indexOf(`data-pkey="${key}"`)
  if (at < 0 || !html.slice(at, at + 400).includes('aria-pressed="true"')) throw new Error('the hit row is not selected')
  const rv = renderToString(<PktReadingViews cap={pvx.capture} view="ladder" setView={noop} table={null} focusFrame={{ capId: 'x', frame: 26, ts: 1, n: 1 }} />)
  if (!rv.includes('Ladder')) throw new Error('the views do not take focusFrame')
  return html
})
check('packets views: findings grouped by title', () => {
  const g = pktGroupFindings(pvx.findings.findings)
  const sec = g.find((x) => x.title === 'Secret in the clear')
  if (g.length !== 5 || sec.items.length !== 5 || g[0] !== sec) throw new Error(`groups ${g.map((x) => `${x.title}×${x.items.length}`)}`)
  const html = renderToString(<PktFindingsStrip data={pvx.findings} onOpen={noop} />)
  for (const want of ['<span class="font-semibold">×5</span>', 'aria-expanded="false"', '5 times in 2 chains', 'show all 5', 'in 2 chains']) {
    if (!html.includes(want)) throw new Error(`grouped findings lack ${want}`)
  }
  if ((html.match(/Secret in the clear/g) || []).length > 2) throw new Error('duplicate titles are listed one by one')
  const one = renderToString(<PktFindingsStrip data={{ findings: [pvx.findings.findings[5]], issueCount: 0 }} onOpen={noop} />)
  if (one.includes('×') || !one.includes('Open chain 0')) throw new Error('a single finding is grouped')
  return html
})
check('packets views: view strip defaults', () => {
  if (pktDefaultView(pvx.capture, 0) !== 'ladder') throw new Error('a capture of three taps does not open on the Ladder')
  const one = { ...pvx.capture, taps: pvx.capture.taps.slice(0, 1) }
  if (pktDefaultView(one, 0) !== 'table' || pktDefaultView(one, 2) !== 'ladder') throw new Error('default view of one tap')
  const html = renderToString(<PktReadingViews cap={pvx.capture} view="" setView={noop} table={<p>THE-TABLE</p>} onPickFrame={noop} chainId={null} onOpenChain={noop} onCloseChain={noop} />)
  for (const want of ['role="tablist"', 'Ladder', 'Waterfall', 'Map', 'Table', 'aria-selected="true" aria-controls="pkt-view-panel" tabindex="0"', 'Filter']) {
    if (!html.includes(want)) throw new Error(`view strip lacks ${want}`)
  }
  if (html.includes('THE-TABLE')) throw new Error('the table shows under the Ladder')
  const tbl = renderToString(<PktReadingViews cap={one} view="" setView={noop} table={<p>THE-TABLE</p>} />)
  if (!tbl.includes('THE-TABLE')) throw new Error('a one-node capture does not open on the Table')
  return html
})
check('packets views: recipe, proposed path and action', () => {
  const sel = pktPathSelection(pvPlan)
  if (sel.length !== 3 || sel[2].role !== 'directory' || !sel[1].pathFilter.includes('389')) throw new Error('selection from plan')
  const body = pktTapsBody(sel)
  if (body[1].pathFilter !== pvPlan.taps[1].filter || body[0].role !== 'client' || body[0].nodeId !== 'n2') throw new Error(`taps body ${JSON.stringify(body)}`)
  const d = pktRecipeAction(pvx.recipe, pvPlan)
  if (d.kind !== 'login' || d.nodeKey !== '7:n2' || d.targetKey !== '7:n1' || d.user !== 'testuser01' || d.auth !== 'ldap' || d.stopAfterMs !== 3000) throw new Error(`draft ${JSON.stringify(d)}`)
  if ('password' in d) throw new Error('the draft holds a password')
  const a = pktActionBody(d, 'Example-Pass1')
  if (a.password !== 'Example-Pass1' || a.node.nodeId !== 'n2' || a.target.nodeId !== 'n1' || a.tls !== false) throw new Error(`action ${JSON.stringify(a)}`)
  if ('password' in pktActionBody(d, '')) throw new Error('an empty password is sent')
  if (pktActionBody({ kind: 'none' }) !== null) throw new Error('no action sends one')
  const labels = { '7:n1': 'ps-01', '7:n2': 'ps-02' }
  if (pktActionProblem({ ...d, disruptive: true }, 'ps-0', (k) => labels[k]) === '') throw new Error('a disruptive action starts unconfirmed')
  if (pktActionProblem({ ...d, disruptive: true }, 'ps-01', (k) => labels[k]) !== '') throw new Error('a confirmed action is refused')
  const html = renderToString(<PktRecipePanel taps={pvTaps} recipe="" setRecipe={noop} onPlan={noop} />)
  for (const want of ['What do you want to see', 'Propose path', 'pkt-lab', 'From (client)']) if (!html.includes(want)) throw new Error(`recipe panel lacks ${want}`)
  const plan = renderToString(<PktPlanSummary plan={pvPlan} />)
  for (const want of ['directory + dns', 'port 389', 'Left out: pmm-01', 'also answers DNS']) if (!plan.includes(want)) throw new Error(`plan lacks ${want}`)
  const form = renderToString(<PktActionForm draft={d} setDraft={noop} password="" setPassword={noop} confirm="" setConfirm={noop}
    nodes={[{ key: '7:n2', label: 'ps-02' }, { key: '7:n1', label: 'ps-01' }]} />)
  for (const want of ['type="password"', 'autoComplete="new-password"'.toLowerCase(), 'never stored', 'testuser01', 'TLS off']) if (!form.toLowerCase().includes(want.toLowerCase())) throw new Error(`action form lacks ${want}`)
  const pf = renderToString(<PktPathForm taps={pvTaps} selection={sel} setSelection={noop} opts={{ seconds: 30, packets: 50000, snaplen: 65535 }} setOpts={noop} />)
  if (!pf.includes('path filter') || !pf.includes('directory')) throw new Error('path form does not show the role and path filter')
  return html
})
check('packets views: prepare a directory login', () => {
  const recipe = { file: 'directory-login', action: { kind: 'login', auth: 'ldap', user: 'testuser01' } }
  if (!pktPrepNeeded(recipe) || pktPrepNeeded({ action: { kind: 'login' } }) || pktPrepNeeded(null)) throw new Error('needed')
  const plan = { stackId: 7, from: 'n2', to: 'n1', taps: [] }
  const body = pktPrepBody(plan, recipe, '', true)
  if (body.stackId !== 7 || body.from !== 'n2' || body.to !== 'n1' || body.user !== 'pkt-user01' || body.create !== true || body.recipe !== 'directory-login') throw new Error(`body ${JSON.stringify(body)}`)
  if ('create' in pktPrepBody(plan, recipe, 'alice')) throw new Error('a check creates')
  const fresh = { recipe: 'directory-login', engine: 'mysql', auth: 'ldap', user: 'pkt-user01', loginUser: 'pkt-user01', directory: 'intranet-01', missing: 2, ready: false,
    items: [
      { id: 'directory-user', what: 'directory user pkt-user01', node: 'intranet-01', state: 'missing', creatable: true },
      { id: 'db-account', what: "MySQL account 'pkt-user01'@'%' (authentication_ldap)", node: 'ps-01', state: 'missing', creatable: true },
      { id: 'server-config', what: 'the authentication_ldap plugin', node: 'ps-01', state: 'ok' }] }
  const sum = pktPrepSummary(fresh)
  if (sum.headline !== 'This stack has no directory user for the login' || sum.create !== 'Create pkt-user01 and its MySQL account') throw new Error(`summary ${JSON.stringify(sum)}`)
  const html = renderToString(<PktPrepareBlock plan={plan} recipe={recipe} result={fresh} />)
  for (const want of ['Prepare the login', 'This stack has no directory user for the login', 'Create pkt-user01 and its MySQL account', 'missing', 'intranet-01', 'Directory user']) {
    if (!html.includes(want)) throw new Error(`prepare block lacks ${want}`)
  }
  if (html.includes('Remove what Packets created')) throw new Error('remove offered with nothing made')
  const made = { ...fresh, ready: true, missing: 0, removable: ['directory user pkt-user01 on intranet-01', "MySQL account on ps-01"],
    items: fresh.items.map((x) => (x.id === 'server-config' ? x : { ...x, state: 'created', byPackets: true, creatable: false })) }
  if (pktPrepSummary(made).create !== '' || !pktPrepSummary(made).headline.startsWith('Ready: pkt-user01')) throw new Error('summary after create')
  const after = renderToString(<PktPrepareBlock plan={plan} recipe={recipe} result={made} password="Pkt-Shown-Once-9" />)
  for (const want of ['created', 'made by Packets', 'Remove what Packets created', 'shown once', 'Pkt-Shown-Once-9', 'Ready: pkt-user01']) {
    if (!after.includes(want)) throw new Error(`prepare block after create lacks ${want}`)
  }
  const blocked = { ...fresh, items: fresh.items.map((x) => (x.id === 'server-config' ? { ...x, state: 'cannot', note: 'no authentication_ldap plugin is active' } : x)) }
  if (pktPrepSummary(blocked).create !== '' || pktPrepSummary(blocked).tone !== 'danger') throw new Error('created on a server that cannot take it')
  const krb = pktPrepSummary({ ...fresh, auth: 'kerberos', engine: 'postgres' })
  if (krb.headline !== 'This stack has no Kerberos principal for the login' || krb.create !== 'Create pkt-user01 and its PostgreSQL account') throw new Error(`kerberos ${JSON.stringify(krb)}`)
  if (renderToString(<PktPrepareBlock plan={plan} recipe={{ file: 'through-a-proxy', action: { kind: 'login' } }} />) !== '') throw new Error('prepare shown for a recipe with the engine\u2019s own accounts')
  return html + after
})
check('packets views: capture again repeats the request', () => {
  const cap = { id: 'c1', recipe: 'directory-login', action: { kind: 'login', node: 'ps-02', target: 'ps-01', passwordGiven: true },
    request: { recipe: 'directory-login', seconds: 30,
      taps: [{ stackId: 7, nodeId: 'n2', role: 'client', pathFilter: 'host 10.0.0.3 and port 3306' }, { stackId: 7, nodeId: 'n1', role: 'server', pathFilter: 'port 3306 or port 389' }],
      action: { kind: 'login', node: { stackId: 7, nodeId: 'n2' }, target: { stackId: 7, nodeId: 'n1' }, user: 'pkt-user01', auth: 'ldap', stopAfterMs: 1500, tls: false } } }
  const sel = pktAgainSelection(cap)
  if (sel.length !== 2 || sel[1].pathFilter !== 'port 3306 or port 389' || sel[0].role !== 'client' || sel[0].key !== '7:n2') throw new Error(`selection ${JSON.stringify(sel)}`)
  const d = pktAgainDraft(cap)
  if (d.nodeKey !== '7:n2' || d.targetKey !== '7:n1' || d.user !== 'pkt-user01' || d.auth !== 'ldap' || d.stopAfterMs !== 1500 || !d.needsPassword || 'password' in d) throw new Error(`draft ${JSON.stringify(d)}`)
  const a = pktActionBody(d, '', '')
  if ('password' in a || a.target.nodeId !== 'n1') throw new Error('action body')
  if (pktAgainSelection({ taps: [{ stackId: 7, nodeId: 'n1' }] }) !== null) throw new Error('a capture without its request')
  if (pktAgainDraft({ request: { taps: [], action: { kind: 'none' } } }) !== null) throw new Error('no action drafts one')
  return JSON.stringify({ sel, d })
})
check('packets views: expectations', () => {
  const rep = { ...pvx.expect, results: [...pvx.expect.results, { expect: 'exchange ldap bind result 0', seen: 'bindResponse success', state: 'pass', by: 'packets', approximate: true }] }
  const cap = { ...pvx.capture, recipe: 'slow-dependency', action: { kind: 'login', node: 'ps-02', target: 'ps-01', user: 'testuser01', tls: false, state: 'done', exit: 0, passwordGiven: true, secretChecked: true, secretSeenAt: ['t1', 't2'] } }
  const html = renderToString(<PktExpectCard cap={cap} rep={rep} err="" />)
  for (const want of ['Expected and seen', 'fail', 'unknown', 'pass', '≈ approximate', ' as testuser01', 'crossed in the clear at t1, t2']) {
    if (!html.includes(want)) throw new Error(`expectations lack ${want}`)
  }
  return html
})
check('packets views: try it and compare', () => {
  const cap = { ...pvx.capture, action: { kind: 'login', passwordGiven: true } }
  const html = renderToString(<PktTryIt cap={cap} onStarted={noop} />)
  for (const want of ['Try it', 'Delay on', 'ps-02', 'intranet-01', 'password, again', 'Confirm']) if (!html.includes(want)) throw new Error(`try it lacks ${want}`)
  if (renderToString(<PktTryIt cap={{ ...cap, state: 'capturing' }} />) !== '') throw new Error('Try it offered on a running capture')
  if (renderToString(<PktTryIt cap={{ ...cap, source: 'upload' }} />) !== '') throw new Error('Try it offered on an upload')
  // The capture without the delay: the same chain, each exchange answered by intranet-01
  // 200 ms faster.
  const after = pvx.chain0
  const fast = (x) => ({ ...x, durMs: x.durMs > 150 ? x.durMs - 200 * Math.floor(x.durMs / 200) + 0.2 : x.durMs })
  const before = { ...after, tree: after.tree.map(fast), time: { ...after.time, totalMs: 3.6, buckets: after.time.buckets.map((b) => ({ ...b, note: '' })), clientGap: { ms: 0.7 } } }
  const ti = { node: 'intranet-01', delayMs: 200, state: 'removed', applied: 'delay 200ms' }
  const m = pktCompare(before, after, ti)
  if (m.roundTripsOnNode !== 9 || Math.round(m.predicted) !== 1804 || m.with !== after.time.totalMs) throw new Error(`compare ${JSON.stringify({ ...m, rows: m.rows.length })}`)
  if (!m.rows.some((r) => r.grew) || m.rows.some((r) => !r.a || !r.b)) throw new Error('alignment of the same chain')
  if (pktAlign(before.tree, after.tree.slice(0, -1)).filter((r) => !r.b).length !== 1) throw new Error('a missing exchange is not paired with nothing')
  const o = pktCompareOrder({ id: 'b', tryIt: ti }, { id: 'a' })
  if (o.before.id !== 'a' || o.after.id !== 'b') throw new Error('compare order')
  if (pktMainChain(pvx.chains.chains).id !== 0) throw new Error('main chain')
  const cc = renderToString(<PktCompareCard before={{ id: 'a' }} after={{ id: 'b', tryIt: ti, action: {} }} model={m} label="Login of testuser01" current="a" onOpen={noop} />)
  for (const want of ['without and with 200 ms on intranet-01', 'Without the delay', '3.6 ms', 'Predicted with 200 ms', '1,803.6 ms', 'Measured with 200 ms',
    'Round trips in sequence', 'Exchange by exchange', 'Whole chain', 'was removed', 'Open the capture with the delay']) {
    if (!cc.includes(want)) throw new Error(`compare lacks ${want}`)
  }
  return cc
})

// --- Packets: flight recorder -----------------------------------------------------
//
// pkt-recorder.json is a path capture (ps-01 and app-01) as GET /captures/{id} answers it
// with its recorder (pktRecorderInfo, app/pktrecorder.go) armed, triggered and done.
const recHtml = (el) => renderToString(el).replace(/<!-- -->/g, '')
check('packets recorder: form and its limits', () => {
  const off = recHtml(<PktRecorderForm rec={pktEmptyRecorder()} setRec={noop} engines={['mysql']} />)
  if (!off.includes('Record until a trigger fires') || off.includes('Keep the last')) throw new Error('the recorder is not off by default')
  if (pktRecorderBody(pktEmptyRecorder()) !== null || pktRecorderProblem(pktEmptyRecorder()) !== '') throw new Error('an off recorder adds to the start body')
  const rec = {
    on: true, seconds: 30, afterS: 5, waitS: 600,
    triggers: [
      { kind: 'error', proto: 'mysql', code: '1045', class: '' },
      { kind: 'tcp', event: 'retrans', perSecond: 20 },
      { kind: 'slow', proto: 'postgresql', op: '', thresholdMs: 250 },
      { kind: 'text', filter: 'proto:ldap issue:error' },
    ],
  }
  const html = recHtml(<PktRecorderForm rec={rec} setRec={noop} engines={['mysql']} legend="4 · Record until… (optional)" />)
  for (const want of ['4 · Record until', 'Keep the last (s)', 'Keep after (s)', 'Wait up to (s)', 'Access denied / login failed', 'Connection reset', 'Slow answer over',
    'Add trigger', 'Remove trigger 4', 'per second', 'proto:ldap issue:error', 'cannot see an error inside TLS', 'only on frames the decoder can read',
    'Re-arm after each hit', 'Fires on MySQL error 1045.', 'Fires on 20 TCP retransmissions in one second.', 'Fires on PostgreSQL answer slower than 250 ms.']) {
    if (!html.includes(want)) throw new Error(`recorder form lacks ${want}`)
  }
  // Every kind can be picked: the log and Query Runner triggers are built.
  for (const k of ['log', 'queryrun']) if (!html.includes(`value="${k}"`) || new RegExp(`value="${k}" disabled=""`).test(html)) throw new Error(`${k} trigger is not offered`)
  if (html.includes('not available yet') || html.includes('Hits to keep')) throw new Error('the form still refuses, or shows max hits without re-arm')
  if (pktRecorderProblem(rec) !== '') throw new Error(`a good recorder is refused: ${pktRecorderProblem(rec)}`)
  const body = pktRecorderBody(rec)
  if (JSON.stringify(body) !== JSON.stringify({ ring: { seconds: 30, afterS: 5 }, triggers: [
    { kind: 'error', proto: 'mysql', code: '1045' }, { kind: 'tcp', event: 'retrans', perSecond: 20 },
    { kind: 'slow', proto: 'postgresql', thresholdMs: 250 }, { kind: 'text', filter: 'proto:ldap issue:error' }], seconds: 600 })) throw new Error(`body ${JSON.stringify(body)}`)
  // The limits of pktValidateRecorder (app/pkttrigger.go).
  const bad = [
    [{ seconds: 4 }, 'Keep between 5 and 3600'], [{ seconds: 3601 }, 'Keep between'], [{ afterS: 601 }, '0 to 600'], [{ afterS: -1 }, '0 to 600'],
    [{ waitS: 3601 }, 'Wait 1 to 3600'], [{ triggers: [] }, 'at least one trigger'],
    [{ triggers: Array.from({ length: 17 }, () => ({ kind: 'tcp', event: 'reset' })) }, 'At most 16'],
    [{ triggers: [{ kind: 'error', proto: '', code: '', class: '' }] }, 'names a protocol, a class or a code'],
    [{ triggers: [{ kind: 'tcp', event: 'retrans', perSecond: 0 }] }, 'above 0'],
    [{ triggers: [{ kind: 'tcp', event: 'syn' }] }, 'reset, refused'],
    [{ triggers: [{ kind: 'slow', proto: 'mysql', thresholdMs: 0 }] }, 'threshold'],
    [{ triggers: [{ kind: 'text', filter: '  ' }] }, 'filter'], [{ triggers: [{ kind: 'text', filter: 'x'.repeat(501) }] }, '500'],
    [{ triggers: [{ kind: 'log', node: '', pattern: 'x' }] }, 'pick the node'], [{ triggers: [{ kind: 'log', node: '7:n1', pattern: '(' }] }, 'not a regular expression'],
    [{ triggers: [{ kind: 'log', node: '7:n1', pattern: ' ' }] }, 'write the pattern'], [{ triggers: [{ kind: 'log', node: '7:n1', pattern: 'x'.repeat(501) }] }, 'at most 500'],
    [{ triggers: [{ kind: 'queryrun', runId: '' }] }, 'pick the Query Runner run'],
    [{ rearm: true, maxHits: 0 }, 'Keep 1 to 100 hits'], [{ rearm: true, maxHits: 101 }, 'Keep 1 to 100 hits'], [{ rearm: true, maxHits: 2.5 }, 'Keep 1 to 100 hits'],
  ]
  for (const [p, want] of bad) {
    const got = pktRecorderProblem({ ...rec, ...p })
    if (!got.includes(want)) throw new Error(`${JSON.stringify(p).slice(0, 60)}: got "${got}", want "${want}"`)
  }
  // Access denied per engine: MySQL 1045, PostgreSQL 28P01 (as the decoder's label), LDAP 49.
  const ad = pktAccessDeniedTriggers(['mysql', 'postgres', 'ldap', 'mongodb', 'mysql'])
  if (ad.map((t) => `${t.proto}:${t.code}`).join() !== 'mysql:1045,postgresql:28P01,ldap:49') throw new Error(`access denied ${JSON.stringify(ad)}`)
  const none = recHtml(<PktRecorderForm rec={{ ...rec, triggers: [] }} setRec={noop} engines={['valkey']} />)
  if (!/<button[^>]*disabled=""[^>]*>Access denied/.test(none)) throw new Error('access denied is offered for an engine without a code')
  if (/<button[^>]*disabled=""[^>]*>Access denied/.test(html)) throw new Error('access denied is not offered for MySQL')
  if (!none.includes('No trigger yet')) throw new Error('an empty list says nothing')
  return html
})
check('packets recorder: log, Query Runner and re-arm in the form', () => {
  const nodes = [{ key: '7:n1', label: 'ps-01' }, { key: '7:n2', label: 'app-01' }]
  const runs = [{ id: 'qr1', scenario: 'hot-row-mysql', phase: 'running', start: '2026-12-19T10:00:00Z' }]
  const rec = {
    on: true, seconds: 30, afterS: 5, waitS: 600, rearm: true, maxHits: 5,
    triggers: [{ kind: 'log', node: '7:n1', pattern: 'Aborted connection' }, { kind: 'queryrun', runId: 'qr1' }],
  }
  const html = recHtml(<PktRecorderForm rec={rec} setRec={noop} engines={['mysql']} nodes={nodes} runs={runs} />)
  for (const want of ['Re-arm after each hit', 'Hits to keep before the recording ends', 'hits (1–100)', 'Trigger 1 node', '>ps-01</option>', '>app-01</option>',
    'Trigger 1 log pattern', 'value="Aborted connection"', 'Trigger 2 Query Runner run', 'hot-row-mysql · qr1', 'server log matching Aborted connection.',
    'Fires on Query Runner run qr1 (its evidence trigger or first card error).', 'reads only the lines written after the recording starts',
    'start the run first, then the recording', 'every hit&#x27;s window joined']) {
    if (!html.includes(want)) throw new Error(`form lacks ${want}`)
  }
  if (!/<option value="7:n1" selected="">ps-01<\/option>/.test(html)) throw new Error('the log node is not picked')
  if (pktRecorderProblem(rec, nodes) !== '') throw new Error(`a good recorder is refused: ${pktRecorderProblem(rec, nodes)}`)
  if (!pktRecorderProblem(rec, [nodes[1]]).includes('its node is not recorded')) throw new Error('a log trigger on a node not recorded')
  const body = pktRecorderBody(rec)
  if (JSON.stringify(body) !== JSON.stringify({ ring: { seconds: 30, afterS: 5, rearm: true, maxHits: 5 }, triggers: [
    { kind: 'log', node: { stackId: 7, nodeId: 'n1' }, pattern: 'Aborted connection' }, { kind: 'queryrun', runId: 'qr1' }], seconds: 600 })) throw new Error(`body ${JSON.stringify(body)}`)
  // A run that has gone stays named; an empty list says there is none.
  const gone = recHtml(<PktRecorderForm rec={{ ...rec, triggers: [{ kind: 'queryrun', runId: 'old' }] }} setRec={noop} nodes={nodes} runs={[]} />)
  if (!gone.includes('old (not running now)') || !gone.includes('no Query Runner run is running')) throw new Error('a run no longer running')
  return html
})
check('packets recorder: armed', () => {
  const cap = pktRecFx.armed
  const html = recHtml(<PktRecorderStrip cap={cap} tapLabels={{ t1: 'ps-01', t2: 'app-01' }} onStop={noop} now={pktRecFx.nowArmedMs} />)
  for (const want of ['armed', 'Recording — keeping the last 30 s (12 s so far), waiting for: MySQL error 1045 or a TCP reset', 'waited 40 s of 600 s', 'Stop']) {
    if (!html.includes(want)) throw new Error(`armed strip lacks ${want}`)
  }
  if (recHtml(<PktRecorderHit cap={cap} />) !== '') throw new Error('a running recording shows its outcome')
  if (pktTriggersText(cap.recorder.triggers) !== 'MySQL error 1045 or a TCP reset') throw new Error('triggers text')
  return html
})
check('packets recorder: triggered', () => {
  const cap = pktRecFx.triggered
  const html = recHtml(<PktRecorderStrip cap={cap} tapLabels={{ t1: 'ps-01', t2: 'app-01' }} onStop={noop} now={pktRecFx.nowTriggeredMs} />)
  const at = pktTimeOfDayR(cap.recorder.hit.ts, 3)
  for (const want of ['triggered', `Fired at <span class="font-mono">${at}</span> — MySQL error 1045: Access denied`, '(frame 812, at ps-01)', 'recording 3 s more', 'Stop now']) {
    if (!html.includes(want)) throw new Error(`triggered strip lacks ${want}`)
  }
  if (!/\.\d{3}$/.test(at)) throw new Error(`time of the hit is not to the millisecond: ${at}`)
  if (pktHitWhere({ frame: 5 }, {}) !== 'frame 5') throw new Error('hit without a tap')
  return html
})
// Re-armed: the strip counts the hits, and the done banner lists every one.
const pktRecHits = (n) => Array.from({ length: n }, (_, i) => {
  const ts = pktRecFx.triggered.recorder.hit.ts + i * 60
  return { ...pktRecFx.triggered.recorder.hit, ts, from: ts - 30, to: ts + 5, frame: i ? 0 : 812, tap: i ? '' : 't1', what: i === 2 ? 'ps-01 log: Aborted connection 12' : pktRecFx.triggered.recorder.hit.what }
})
check('packets recorder: re-armed strip', () => {
  const ring = { seconds: 30, afterS: 5, rearm: true, maxHits: 5 }
  const [h1, h2] = pktRecHits(2)
  const armed = { ...pktRecFx.armed, recorder: { ...pktRecFx.armed.recorder, ring, hit: h1, hits: [h1] } }
  const a = recHtml(<PktRecorderStrip cap={armed} tapLabels={{ t1: 'ps-01' }} onStop={noop} now={pktRecFx.nowArmedMs} />)
  for (const want of ['armed', 'hit 2 of 5', '1 hit kept', 'Stop and keep the 1 hit so far']) if (!a.includes(want)) throw new Error(`re-armed strip lacks ${want}`)
  const trig = { ...pktRecFx.triggered, recorder: { ...pktRecFx.triggered.recorder, ring, hit: h1, hits: [h1, h2] } }
  const t = recHtml(<PktRecorderStrip cap={trig} tapLabels={{ t1: 'ps-01' }} onStop={noop} now={(h2.ts + 2) * 1000} />)
  for (const want of ['triggered', 'hit 2 of 5', `Fired at <span class="font-mono">${pktTimeOfDayR(h2.ts, 3)}</span>`, 'recording 3 s more', 'then re-arming']) {
    if (!t.includes(want)) throw new Error(`triggered re-armed strip lacks ${want}`)
  }
  const last = { ...trig, recorder: { ...trig.recorder, ring: { ...ring, maxHits: 2 } } }
  if (recHtml(<PktRecorderStrip cap={last} onStop={noop} now={(h2.ts + 2) * 1000} />).includes('then re-arming')) throw new Error('the last hit re-arms')
  if (recHtml(<PktRecorderStrip cap={pktRecFx.armed} onStop={noop} now={pktRecFx.nowArmedMs} />).match(/hit \d+ of/)) throw new Error('a recording that does not re-arm counts hits')
  return a + t
})
check('packets recorder: done with every hit', () => {
  const hits = pktRecHits(3)
  const cap = { ...pktRecFx.done, recorder: { ...pktRecFx.done.recorder, ring: { seconds: 30, afterS: 5, rearm: true, maxHits: 5 }, hit: hits[0], hits,
    ended: 'memory', endNote: 'the segments kept on ps-01 reached 64 MB after 3 hit(s)', notes: ['trigger 2: Query Runner run qr1 finished (done)'] } }
  const html = recHtml(<PktRecorderHit cap={cap} tapLabels={{ t1: 'ps-01' }} onJump={noop} />)
  for (const want of ['fired 3 times', 'hit 1', 'hit 2', 'hit 3', 'frame 812, at ps-01', 'ps-01 log: Aborted connection 12', 'the capture is those windows joined',
    `Kept ${pktTimeOfDayR(hits[1].from)} to ${pktTimeOfDayR(hits[1].to)}.`, 'Show the frame of hit 3', 'It stopped to bound memory: the segments kept on ps-01 reached 64 MB',
    'Query Runner run qr1 finished (done)']) {
    if (!html.includes(want)) throw new Error(`done banner lacks ${want}`)
  }
  if ((html.match(/>Show the frame</g) || []).length !== 3) throw new Error('one Show the frame per hit')
  const waited = recHtml(<PktRecorderHit cap={{ ...pktRecFx.doneNoHit, recorder: { ...pktRecFx.doneNoHit.recorder, ended: 'wait' } }} />)
  if (!waited.includes('The wait limit came first.')) throw new Error('why a recording with no hit ended')
  return html
})
check('packets recorder: a core at each hit (recorder.cores)', () => {
  const hits = pktRecHits(3)
  const cores = [
    { state: 'taken', label: 'ps-01', hit: 1, afterMs: 2400, message: 'live core written to /var/crash/core.mysqld.4242.1', coreId: '1~ps-01~core.mysqld.4242.1' },
    { state: 'taken', label: 'ps-01', hit: 3, afterMs: 1100, message: 'live core written to /var/crash/core.mysqld.4242.3', coreId: '1~ps-01~core.mysqld.4242.3' },
  ]
  const rec = { ...pktRecFx.done.recorder, ring: { seconds: 30, afterS: 5, rearm: true, maxHits: 5, coreAtHit: true }, hit: hits[0], hits,
    core: cores[1], cores, notes: ['no core at hit 2: the core of hit 1 was still being taken'] }
  const html = recHtml(<PktRecorderHit cap={{ ...pktRecFx.done, recorder: rec }} tapLabels={{ t1: 'ps-01' }} onJump={noop} />)
  for (const want of ['2.4 s after hit 1', '1.1 s after hit 3', 'Open the core of hit 1', 'Open the core of hit 3', 'The core taken at hit 3',
    'no core at hit 2: the core of hit 1 was still being taken']) {
    if (!html.includes(want)) throw new Error(`cores: no "${want}"`)
  }
  if ((html.match(/>Open the core</g) || []).length !== 2) throw new Error('one Open the core per core')
  if (html.indexOf('after hit 1') > html.indexOf('hit 2') || html.indexOf('after hit 3') < html.lastIndexOf('>hit 3<')) throw new Error('a core is not under its hit')
  // A capture recorded before cores: recorder.core alone, under its hit.
  const old = recHtml(<PktRecorderHit cap={{ ...pktRecFx.done, recorder: { ...rec, cores: undefined, core: cores[0] } }} tapLabels={{ t1: 'ps-01' }} onJump={noop} />)
  if ((old.match(/>Open the core</g) || []).length !== 1 || !old.includes('2.4 s after hit 1')) throw new Error('recorder.core alone')
  const form = recHtml(<PktRecorderForm rec={{ ...pktEmptyRecorder(), on: true, core: true }} setRec={noop} engines={['mysql']} />).replace(/<!-- -->/g, '')
  if (!form.includes('Take a core of the server at the hit') || !form.includes('One core per hit, up to 3 per recording')) throw new Error('the form says one core per recording')
  return html
})
check('packets recorder: done', () => {
  const cap = pktRecFx.done
  if (recHtml(<PktRecorderStrip cap={cap} onStop={noop} />) !== '') throw new Error('a finished recording keeps its strip')
  const html = recHtml(<PktRecorderHit cap={cap} tapLabels={{ t1: 'ps-01', t2: 'app-01' }} onJump={noop} />)
  for (const want of ['fired', 'Fired at', 'MySQL error 1045', 'frame 812, at ps-01', 'Trigger 1: MySQL error 1045', 'Kept 30 s before it and 5 s after', 'Show the frame']) {
    if (!html.includes(want)) throw new Error(`done banner lacks ${want}`)
  }
  const nohit = recHtml(<PktRecorderHit cap={pktRecFx.doneNoHit} />)
  if (!nohit.includes('No trigger fired') || !nohit.includes('last 30 s') || nohit.includes('Show the frame')) throw new Error('a recording nothing fired')
  if (recHtml(<PktRecorderHit cap={{ ...cap, recorder: undefined }} />) !== '') throw new Error('a plain capture shows a recorder banner')
  return html
})


// --------------------------------------------------------------- PgBouncer
//
// A pool's form is almost all conditional copy: the routing summary, the failover
// explanation and the warnings all change with the backend the line happens to reach.
// None of that is reachable by rendering the node on its own, so each backend gets a
// design of its own here.

const pgbNode = (extra = {}) => ({
  id: 'pgb1', type: 'pgbouncer', label: 'pgbouncer-01', os: 'oraclelinux', osVersion: '9',
  pgbPoolMode: 'transaction', pgbAuthType: 'scram-sha-256', pgbAuthQuery: true,
  pgbMaxClientConn: 500, pgbDefaultPoolSize: 20, pgbFollowPrimary: true, pgbWatchInterval: 5,
  ...extra,
})
const pgbDesign = (backend) => {
  if (!backend) return { nodes: [pgbNode()], frames: [], edges: [] }
  if (backend === 'pg') {
    return {
      nodes: [pgbNode(), { id: 'pg1', type: 'pg', label: 'pg-01', pgMajor: '17' }],
      frames: [],
      edges: [{ id: 'e1', from: { node: 'pg1' }, to: { node: 'pgb1' } }],
    }
  }
  return {
    nodes: [pgbNode()],
    frames: [{ id: 'f1', type: backend, label: `${backend}-cluster-01`, pgMajor: '17' }],
    edges: [{ id: 'e1', from: { node: 'f1' }, to: { node: 'pgb1' } }],
  }
}
const renderPgb = (design, node) => renderToString(
  <PgBouncerForm node={node || design.nodes[0]} nodes={design.nodes} frames={design.frames}
    edges={design.edges} patchNode={noop} deleteNode={noop} deployed={false} />)

check('pgbouncer: an unlinked pool says what to draw a line from', () => {
  const html = renderPgb(pgbDesign(null))
  if (!html.includes('Not linked')) throw new Error('no unlinked banner')
  for (const want of ['PostgreSQL node', 'Patroni', 'repmgr', 'Spock']) {
    if (!html.includes(want)) throw new Error(`the banner does not mention ${want}`)
  }
  return html
})

check('pgbouncer: each backend gets the routing that fits it', () => {
  const want = {
    pg: 'Writes only',
    patroni: 'Read/write split',
    repmgr: 'Read/write split',
    pgstream: 'Read/write split',
    spock: 'Mesh',
  }
  let html = ''
  for (const [backend, label] of Object.entries(want)) {
    html = renderPgb(pgbDesign(backend))
    if (!html.includes(label.toLowerCase()) && !html.includes(label)) {
      throw new Error(`${backend}: the summary does not say "${label}"`)
    }
    if (!html.includes(`${backend === 'pg' ? 'pg-01' : backend + '-cluster-01'}`)) {
      throw new Error(`${backend}: the banner does not name the backend`)
    }
  }
  return html
})

check('pgbouncer: the failover explanation is the one that topology answers', () => {
  if (!renderPgb(pgbDesign('patroni')).includes('Patroni REST API')) {
    throw new Error('Patroni should be explained by its REST API')
  }
  const rep = renderPgb(pgbDesign('repmgr'))
  if (!rep.includes('pg_is_in_recovery')) throw new Error('repmgr should be explained by pg_is_in_recovery()')
  if (!renderPgb(pgbDesign('pgstream')).includes('only when someone switches over')) {
    throw new Error('a streaming replication backend moves only by a switchover, and should say so')
  }
  const sp = renderPgb(pgbDesign('spock'))
  if (!sp.includes('no role to follow')) throw new Error('Spock has no role to follow, and should say so')
  const pg = renderPgb(pgbDesign('pg'))
  if (!pg.includes('no role that can move')) throw new Error('a standalone backend has nothing to follow')
  return rep
})

check('pgbouncer: a read-only pool on a multi-master cluster is called out', () => {
  const d = pgbDesign('spock')
  const html = renderPgb(d, { ...d.nodes[0], pgbRouting: 'rw-ro' })
  if (!html.includes('not read-only')) throw new Error('no warning for rw-ro on Spock')
  return html
})

check('pgbouncer: the form does the pooling arithmetic rather than leaving it to the reader', () => {
  const d = pgbDesign('patroni')
  const html = renderPgb(d, { ...d.nodes[0], pgbMaxClientConn: 400, pgbDefaultPoolSize: 20 })
  if (!html.includes('20:1')) throw new Error('400 clients on 20 servers should read as 20:1')
  return html
})

check('pgbouncer: trust authentication says what it costs, and disables auth_query', () => {
  const d = pgbDesign('pg')
  const html = renderPgb(d, { ...d.nodes[0], pgbAuthType: 'trust' })
  if (!html.includes('without a password')) throw new Error('trust should carry its warning')
  return html
})

check('pgbouncer manager: every tab renders from a deployed config', () => {
  const dep = {
    state: 'running',
    containerId: 'abcdef012345',
    config: {
      fqdn: 'pgbouncer-01.example.net', image: 'dbcanvas-systemd:oraclelinux-9-amd64',
      backend: 'patroni', cluster: 'patroni-cluster-01', pgMajor: '17',
      members: ['patroni-1.example.net', 'patroni-2.example.net'],
      poolMode: 'transaction', authType: 'scram-sha-256', authQuery: true,
      maxClientConn: 500, defaultPoolSize: 20, minPoolSize: 0, reservePoolSize: 0,
      ignoreStartupParameters: 'extra_float_digits,options,search_path',
      serverTlsMode: 'prefer', routing: 'rw-ro', database: 'postgres',
      readAlias: 'postgres_ro', followRole: true, watchSeconds: 5, exportPort: 34567,
    },
  }
  let html = ''
  for (const tab of ['overview', 'access', 'pooling']) {
    html = renderToString(<PgBouncerManager dep={dep} onDeleteNode={noop} />)
    if (!html.includes('PgBouncer')) throw new Error(`${tab}: the panel is empty`)
  }
  if (!html.includes('patroni-cluster-01')) throw new Error('the panel does not name the backend')
  return html
})

check('pgbouncer manager: a pool with no published port says how to reach it anyway', () => {
  const dep = { state: 'running', config: { fqdn: 'pgbouncer-01.example.net', backend: 'pg', exportPort: 0 } }
  const html = renderToString(<PgBouncerManager dep={dep} onDeleteNode={noop} />)
  if (!html.includes('PgBouncer')) throw new Error('the panel is empty')
  return html
})


check('pgbouncer: cert auth is only offered once the node has a certificate', () => {
  const d = pgbDesign('patroni')
  const off = renderPgb(d, { ...d.nodes[0], generateCert: false })
  if (!off.includes('tick “Generate certificate” first')) {
    throw new Error('the cert option should say what it needs')
  }
  // Selected without one, the form says so rather than letting the deploy fail with
  // "auth_type=cert requires client_tls_sslmode=SSLMODE_VERIFY_FULL".
  const bad = renderPgb(d, { ...d.nodes[0], pgbAuthType: 'cert', generateCert: false })
  if (!bad.includes('Certificate authentication needs a certificate')) {
    throw new Error('no warning for cert without a certificate')
  }
  return bad
})

check('pgbouncer: cert auth spells out the two things it breaks', () => {
  const d = pgbDesign('patroni')
  const html = renderPgb(d, { ...d.nodes[0], pgbAuthType: 'cert', generateCert: true })
  if (!html.includes('unix socket')) throw new Error('the admin-console caveat is missing')
  if (!html.includes('simulator cannot be driven')) throw new Error('the simulator caveat is missing')
  // auth_query is meaningless here and the copy has to say why, not just grey out.
  if (!html.includes('SCRAM verifier')) throw new Error('auth_query under cert auth is unexplained')
  return html
})

check('pgbouncer: a simulator on a cert-auth pool is called out by name', () => {
  const d = pgbDesign('patroni')
  d.nodes.push({ id: 'sim1', type: 'stocksim', label: 'stocksim-01' })
  d.edges.push({ id: 'e2', from: { node: 'pgb1' }, to: { node: 'sim1' } })
  const html = renderPgb(d, { ...d.nodes[0], pgbAuthType: 'cert', generateCert: true })
  if (!html.includes('stocksim-01')) throw new Error('the simulator is not named')
  return html
})

// --------------------------------------------------- pg_hba on the server side

check('pg_hba: the control shows the rules it will write, in order', () => {
  const one = renderToString(<PGHostAuthFields obj={{ id: 'n1' }} patch={noop} deployed={false} tls={false} />)
  if (!one.includes('host    all all 0.0.0.0/0 scram-sha-256')) throw new Error('no default rule shown')
  if (one.includes('hostssl')) throw new Error('an unconfigured node should have no hostssl rule')

  // Both methods, and cert first — which is the only order in which it is reachable.
  const both = renderToString(
    <PGHostAuthFields obj={{ id: 'n1', pgHostAuth: 'cert,scram-sha-256' }} patch={noop} deployed={false} tls={true} />)
  const certAt = both.indexOf('hostssl all all 0.0.0.0/0 cert')
  const pwAt = both.indexOf('host    all all 0.0.0.0/0 scram-sha-256')
  if (certAt < 0 || pwAt < 0) throw new Error('both rules should be previewed')
  if (certAt > pwAt) throw new Error('the cert rule must be shown above the password rule')
  return both
})

check('pg_hba: certificates cannot be ticked without a certificate to verify against', () => {
  const html = renderToString(<PGHostAuthFields obj={{ id: 'n1' }} patch={noop} deployed={false} tls={false} />)
  if (!html.includes('Tick “Generate certificate from Intranet CA” first')) {
    throw new Error('the control should say what it needs')
  }
  return html
})

// --------------------------------------------------------------- canvas wiring
//
// A target the backend accepts is still unusable if nothing on the canvas can
// start or finish a line to it. That is not a render failure — the page looks
// fine — so nothing above would catch it, and it is exactly how Stock Market
// Sim shipped able to drive a standalone Percona Server that no user could
// draw a line to: NODE_TYPES.ps had ports:false, so the node drew no handles.
//
// Every kind SS_LINK_TYPES names must therefore be reachable: a node type needs
// ports:true, a frame type needs to be in CONNECTABLE_FRAMES.
check('every Stock Market Sim link target is reachable on the canvas', () => {
  // Several names are both a frame type and the type of the member nodes
  // inside it ('pxc', 'patroni', …). Reachable either way is reachable: a
  // framed member is never the target, the frame around it is.
  const unreachable = Object.keys(SS_LINK_TYPES).filter(
    (kind) => !CONNECTABLE_FRAMES.has(kind) && !NODE_TYPES[kind]?.ports)
  if (unreachable.length) {
    throw new Error('no way to draw a line to: ' + unreachable.join(', '))
  }
  return 'ok'
})

// The engine map decides the driver and whether a size target is possible, so
// every target whose engine the kind alone settles must be in it. The routers
// and the Kubernetes frame are the exceptions, and each has its own check
// below: their engine is a property of what they front, or of the operator the
// frame runs.
check('every Stock Market Sim link target maps to an engine', () => {
  const byOther = new Set(['haproxy', 'proxysql', 'k3d'])
  const missing = Object.keys(SS_LINK_TYPES).filter((k) => !byOther.has(k) && !SS_LINK_ENGINE[k])
  if (missing.length) throw new Error('no engine for: ' + missing.join(', '))
  return 'ok'
})

// A Kubernetes frame is one canvas target with six databases behind it, so the
// engine comes from the frame's operator. Every operator the frame's own picker
// offers has to resolve, or a user selects one and the sim node then refuses to
// deploy against it — which is precisely the gap this replaced.
check('every K3D operator maps a Stock Market Sim node to an engine', () => {
  const missing = Object.keys(K3D_OPERATOR_LABEL)
    .filter((op) => !K3D_NO_DATABASE.has(op))
    .filter((op) => !ssLinkEngine({ kind: 'k3d', operator: op }))
  if (missing.length) throw new Error('no engine for operator: ' + missing.join(', '))
  // ...and a frame with no operator has no database to drive, which the form
  // reports rather than guessing an engine for.
  if (ssLinkEngine({ kind: 'k3d', operator: '' })) throw new Error('an operator-less frame should have no engine')
  return 'ok'
})

// --- cross-cluster replication between two Kubernetes clusters (app/k3drepl.go) ---

// The one frame-to-frame line on the canvas. Its rule has to stay narrow: two DIFFERENT frames,
// both Kubernetes, both running the PXC operator — the only operator whose custom resource can
// replicate from another cluster. Every other pairing is a line that would deploy into nothing.
check('a Kubernetes replication link needs two different PXC-operator clusters', () => {
  const k = (id, operator) => ({ id, type: 'k3d', k3dOperator: operator })
  const a = k('f1', 'pxc')
  const b = k('f2', 'pxc')
  if (!k8sReplLinkable(a, b)) throw new Error('two PXC-operator clusters must be linkable')
  if (k8sReplLinkable(a, a)) throw new Error('a cluster must not link to itself')
  if (k8sReplLinkable(a, k('f2', 'psmdb'))) throw new Error('only the PXC operator replicates cross-cluster')
  if (!k8sReplLinkable(k('f1', 'pg'), k('f2', 'pg'))) throw new Error('two Percona PostgreSQL operator clusters must be linkable (a standby)')
  if (k8sReplLinkable(a, k('f2', 'pg'))) throw new Error('a PXC cluster cannot replicate into a PostgreSQL one')
  if (!k8sPGStandbyPair(k('f1', 'pg'), k('f2', 'pg')) || k8sPGStandbyPair(a, b)) throw new Error('k8sPGStandbyPair must tell the two link kinds apart')
  if (k8sReplLinkable(a, k('f2', ''))) throw new Error('a frame with no operator has no cluster to replicate')
  if (k8sReplLinkable(a, { id: 'f3', type: 'pxc' })) throw new Error('a bare-metal PXC frame is not a Kubernetes cluster')
  if (k8sReplLinkable(a, null)) throw new Error('a missing frame is not linkable')
  return 'ok'
})

const k8sFrames = [
  { id: 'kf1', type: 'k3d', label: 'cluster1', k3dOperator: 'pxc' },
  { id: 'kf2', type: 'k3d', label: 'cluster2', k3dOperator: 'pxc' },
]
const k8sEdge = { id: 'e1', type: 'async', from: { node: 'kf1', port: 'right' }, to: { node: 'kf2', port: 'left' } }

// Both dialogs now take either two member nodes or two Kubernetes frames, and read their labels
// from a different list in each case. A frame endpoint looked up in `nodes` is undefined, which is
// how this used to render "node → node" with no way to tell the clusters apart.
check('the replication dialogs name Kubernetes clusters, and drop bidirectional', () => {
  const html = renderToString(
    <ReplicationLinkChoices prompt={{ e1: k8sEdge.from, e2: k8sEdge.to, kind: 'k8s' }}
      nodes={[]} frames={k8sFrames} onClose={noop} onChoose={noop} />)
  if (!html.includes('cluster1') || !html.includes('cluster2')) throw new Error('the cluster labels are missing')
  if (html.includes('↔')) throw new Error('bidirectional must not be offered between Kubernetes clusters')
  return html
})

check('the replication link form reads a frame endpoint', () => {
  const html = renderToString(
    <ReplicationLinkForm ed={k8sEdge} nodes={[]} frames={k8sFrames} patchEdge={noop} deleteEdge={noop} />)
  if (!html.includes('cluster1') || !html.includes('cluster2')) throw new Error('the cluster labels are missing')
  if (html.includes('bidirectional')) throw new Error('bidirectional must not be offered between Kubernetes clusters')
  return html
})

// --- Patroni standby clusters (app/patronistandby.go) ---

const patroniFrames = [
  { id: 'pf1', type: 'patroni', label: 'east' },
  { id: 'pf2', type: 'patroni', label: 'west' },
]
const standbyEdge = { id: 'e9', type: 'async', from: { node: 'pf1', port: 'right' }, to: { node: 'pf2', port: 'left' } }

check('a standby link joins two different Patroni clusters, and the arrow points at the standby', () => {
  const [a, b] = patroniFrames
  if (!patroniStandbyLinkable(a, b)) throw new Error('two Patroni clusters must be linkable')
  if (patroniStandbyLinkable(a, a)) throw new Error('a cluster must not be a standby of itself')
  if (patroniStandbyLinkable(a, { id: 'r', type: 'repmgr' })) throw new Error('only Patroni clusters take a standby link')
  if (patroniStandbySourceOf('pf2', [standbyEdge], patroniFrames)?.id !== 'pf1') throw new Error('west must be a standby of east')
  if (patroniStandbySourceOf('pf1', [standbyEdge], patroniFrames)) throw new Error('east is the source, not a standby')
  return 'ok'
})

check('the standby dialogs name both clusters and offer no bidirectional link', () => {
  const choices = renderToString(
    <ReplicationLinkChoices prompt={{ e1: standbyEdge.from, e2: standbyEdge.to, kind: 'patroni' }}
      nodes={[]} frames={patroniFrames} onClose={noop} onChoose={noop} />)
  if (!choices.includes('east') || !choices.includes('west')) throw new Error('the cluster labels are missing')
  if (choices.includes('↔')) throw new Error('a standby link is one way')
  if (!choices.includes('standby')) throw new Error('the dialog must say which end is the standby')
  const form = renderToString(
    <ReplicationLinkForm ed={standbyEdge} nodes={[]} frames={patroniFrames} patchEdge={noop} deleteEdge={noop} stackId={1} depByNode={{}} />)
  if (!form.includes('Standby cluster link')) throw new Error('the properties panel is not the standby one')
  if (form.includes('Promote')) throw new Error('Promote is offered before the standby is deployed')
  return form
})

check('a link between two PostgreSQL operator clusters is a standby link', () => {
  const frames = [
    { id: 'kp1', type: 'k3d', label: 'east', k3dOperator: 'pg' },
    { id: 'kp2', type: 'k3d', label: 'west', k3dOperator: 'pg' },
  ]
  const ed = { id: 'e8', type: 'async', from: { node: 'kp1' }, to: { node: 'kp2' } }
  const form = renderToString(
    <ReplicationLinkForm ed={ed} nodes={[]} frames={frames} patchEdge={noop} deleteEdge={noop} stackId={1} depByNode={{}} />)
  if (!form.includes('Standby cluster link') || !form.includes('Percona Operator for PostgreSQL')) throw new Error('not the standby form')
  const choices = renderToString(
    <ReplicationLinkChoices prompt={{ e1: ed.from, e2: ed.to, kind: 'k8s-pg' }} nodes={[]} frames={frames} onClose={noop} onChoose={noop} />)
  if (!choices.includes('standby cluster')) throw new Error('the dialog must say it sets up a standby cluster')
  return form
})

// ---- a replication link must not consume a cluster's association budget ----
// The live bug: a Stock Market Sim node could be attached to the REPLICA of a Kubernetes
// replication pair but not to its SOURCE. The replication edge is stored source →
// replica, the cardinality guard counted it, and so the source had already spent its one
// outgoing edge. Assert both ends now accept an application link, and that the guards
// still hold for the association edges they are actually about.
check('a replication link leaves both clusters connectable', () => {
  const sim = { id: 'ss1' }
  for (const end of ['kf1', 'kf2']) {
    const why = associationBlocked([k8sEdge], end, sim.id, { singleOutgoing: true })
    if (why) throw new Error(`${end} refused an app link: ${why}`)
  }
  // The guards themselves, on association edges, are unchanged.
  const assoc = { id: 'e2', type: 'directional', from: { node: 'kf1' }, to: { node: 'ss1' } }
  if (!associationBlocked([assoc], 'kf2', 'ss1', {})) throw new Error('a simulator must take only one incoming link')
  if (!associationBlocked([assoc], 'kf1', 'ss2', { singleOutgoing: true })) throw new Error('singleOutgoing must still bound the source')
  if (associationBlocked([assoc], 'kf1', 'ss2', {})) throw new Error('without singleOutgoing a second outgoing link is fine')
  if (!associationBlocked([assoc], 'ss1', 'kf1', {})) throw new Error('one line per pair, whichever way it was drawn')
  if (!isReplEdge(k8sEdge) || isReplEdge(assoc)) throw new Error('isReplEdge must tell the two kinds of line apart')
  return 'ok'
})

// A source's database Service is not the frame's choice — a replica in another cluster
// cannot dial a ClusterIP. k8sReplRoleOf is what the panel and the correcting effect both
// read, so it has to agree with the stored edge direction.
check('a Kubernetes replication source is known from the edge, and exposed', () => {
  if (k8sReplRoleOf('kf1', [k8sEdge], k8sFrames) !== 'source') throw new Error('the from end is the source')
  if (k8sReplRoleOf('kf2', [k8sEdge], k8sFrames) !== 'replica') throw new Error('the to end is the replica')
  if (k8sReplRoleOf('kf3', [k8sEdge], k8sFrames) !== '') throw new Error('an unrelated frame has no role')
  const assoc = { id: 'e3', type: 'directional', from: { node: 'kf1' }, to: { node: 'ss1' } }
  if (k8sReplRoleOf('kf1', [assoc], k8sFrames) !== '') throw new Error('an association line makes nobody a source')
  if (K3D_SOURCE_EXPOSE !== 'loadbalancer') throw new Error('a source must be exposed on a LoadBalancer')
  return 'ok'
})

// ---- replication over SSL ----
// Chosen on the replica's frame (the channel is the replica's), but it decides the source's
// certificates too — so the replica offers the checkbox and the source says what it means for it.
check('replication over SSL: offered on the replica, explained on the source', () => {
  const src = { id: 'kf1', type: 'k3d', label: 'cluster1', k3dOperator: 'pxc', k3dCertManager: true }
  const dst = { id: 'kf2', type: 'k3d', label: 'cluster2', k3dOperator: 'pxc', k3dReplSsl: true }
  const frames = [src, dst]
  const edges = [{ id: 'e1', type: 'async', from: { node: 'kf1' }, to: { node: 'kf2' } }]
  if (k8sReplSourceOf('kf2', edges, frames)?.id !== 'kf1') throw new Error('the replica must know its source')
  if (k8sReplSourceOf('kf1', edges, frames) !== null) throw new Error('a source replicates from nobody')
  if (k8sReplSslReplicasOf('kf1', edges, frames).length !== 1) throw new Error('the source must see its SSL replica')
  if (k8sReplSslReplicasOf('kf1', edges, [src, { ...dst, k3dReplSsl: false }]).length !== 0) throw new Error('a plaintext replica is not an SSL one')
  const replica = renderToString(<ReplSSLFields f={dst} source={src} patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  for (const want of ['Replicate from cluster1 over SSL', 'sslSkipVerify', 'Intranet CA', 'cert-manager CA Issuer', 'manual-certificate procedure', 'LoadBalancer block']) {
    if (!replica.includes(want)) throw new Error('the replica form must say ' + want)
  }
  const off = renderToString(<ReplSSLFields f={{ ...dst, k3dReplSsl: false }} source={src} patchFrame={noop} deployed={false} />)
  if (off.includes('sslSkipVerify')) throw new Error('skip-verify belongs under SSL, not beside it')
  const source = renderToString(<ReplSSLFields f={src} sslReplicas={[dst]} patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  if (!source.includes('cluster2') || !source.includes('per-pod DNS names')) throw new Error('the source must say its certificates name what the replica verifies')
  if (renderToString(<ReplSSLFields f={src} patchFrame={noop} deployed={false} />) !== '') throw new Error('a frame with no link shows nothing')
  return replica + source
})

// ---- a node that is running but not finished spins ----
// A k3s node reports running the moment cr.yaml is applied, and a replica cluster stays
// running through its whole seed restore. Both used to show the green dot that means ready.
check('a node still being configured spins instead of showing ready', () => {
  const ring = { state: 'provisioning', progress: { percent: 40 } }
  const busy = { state: 'running', progress: { configuring: true, configPhase: 'seeding the replica from a backup of the source' } }
  const ready = { state: 'running', progress: { percent: 100 } }
  const stopped = { state: 'stopped', progress: {} }
  if (!nodeConfiguring(busy)) throw new Error('a running node with the marker set is being configured')
  if (nodeConfiguring(ready)) throw new Error('a plain running node is ready')
  if (nodeConfiguring(ring)) throw new Error('provisioning keeps its progress ring — it carries a real number')
  if (nodeConfiguring({ state: 'stopped', progress: { configuring: true } })) throw new Error('only a running node spins')
  if (!configPhaseOf(busy).includes('seeding')) throw new Error('the phase has to reach the tooltip')
  if (configPhaseOf(ready) !== '') throw new Error('a ready node has no phase')
  // The three states have to render, and to differ.
  const spin = renderToString(<NodeStatus dep={busy} />)
  if (!spin.includes('animate-spin')) throw new Error('a configuring node must show a spinner')
  if (renderToString(<NodeStatus dep={ready} />).includes('animate-spin')) throw new Error('a ready node must not spin')
  if (renderToString(<NodeStatus dep={ring} />).includes('animate-spin')) throw new Error('provisioning must keep the ring')
  if (!/stopped/i.test(renderToString(<NodeStatus dep={stopped} />))) throw new Error('a stopped node keeps its word')
  return renderToString(<Spinner size={16} />)
})

// ---- point-in-time recovery ----
// The fields, and the sentence that says a replica's collector starts switched off.
check('PITR fields: the bucket defaults to the backups, and a replica says it waits', () => {
  const sw = { id: 'sw1', type: 'seaweedfs', label: 'seaweedfs-01', buckets: ['pxc-backups', 'pxc-binlogs'], bucket: 'pxc-backups' }
  const frame = { id: 'kf1', type: 'k3d', label: 'cluster1', k3dOperator: 'pxc', seaweedfsNodeId: 'sw1', k3dPitr: true }
  const on = renderToString(<PITRFields f={frame} nodes={[sw]} patchFrame={noop} deployed={false} />)
  if (!on.includes('same as backups (pxc-backups)')) throw new Error('the default binlog bucket is the backup bucket')
  if (!on.includes('pxc-binlogs')) throw new Error('a spare bucket has to be offered for the binlogs')
  if (on.includes('deploys with the collector')) throw new Error('a cluster with no replication link is not deferred')
  const asReplica = renderToString(<PITRFields f={frame} nodes={[sw]} patchFrame={noop} deployed={false} replRole="replica" />)
  if (!asReplica.includes('deploys with the collector')) throw new Error('a replica must say its collector starts off')
  // Off, and with no store: the checkbox explains itself instead of offering a bucket.
  const noStore = renderToString(<PITRFields f={{ id: 'kf2', type: 'k3d' }} nodes={[]} patchFrame={noop} deployed={false} />)
  if (!noStore.includes('Needs a SeaweedFS backup store')) throw new Error('PITR without a store has to say why it is unavailable')
  if (noStore.includes('Binlog bucket')) throw new Error('no store means no bucket picker')
  return 'ok'
})

// ---- a frame is wide enough for its own title ----
// A one-member frame used to be 144px, and its header — icon, two lines, ± buttons — was
// clipped to "clust…" / "k3s 1.3…". The name is the whole point of the card, so the frame
// is sized to fit it.
check('a frame fits its own header text', () => {
  const f = { id: 'kf1', type: 'k3d', label: 'k3d-cluster-00', k3dOperator: 'pxc', x: 0, y: 0 }
  const one = layoutFrame(f, [{ id: 'n1', frameId: 'kf1' }])
  // Both header lines have to fit inside the box, not just the members.
  const designSub = `${frameVersionLabel(f)} · 1 node`
  if (one.frame.w < frameHeaderW(f, 1)) throw new Error('the header does not fit the frame')
  if (one.frame.w <= 144) throw new Error(`a one-node frame is still member-sized (${one.frame.w}px) — the title would clip`)
  if (designSub.length < 10) throw new Error('the description line went missing')
  // Members stay inside, and centred.
  const [m] = one.nodes
  if (m.x < one.frame.x || m.x + 116 > one.frame.x + one.frame.w) throw new Error('the member fell outside its frame')
  // Members are rows: three of them make the frame taller, not wider, each row under the last.
  const three = layoutFrame(f, [{ id: 'n1' }, { id: 'n2' }, { id: 'n3' }])
  if (three.frame.w > one.frame.w + 12) throw new Error('more members must not widen the frame (beyond its longer "3 nodes")')
  if (three.frame.h <= one.frame.h) throw new Error('more members must make the frame taller')
  if (!(three.nodes[0].y < three.nodes[1].y && three.nodes[1].y < three.nodes[2].y) || new Set(three.nodes.map((m) => m.x)).size !== 1) throw new Error('members are not rows')
  // A pathological name is bounded rather than dragging a 900px box across the canvas.
  const long = layoutFrame({ ...f, label: 'x'.repeat(400) }, [{ id: 'n1' }])
  if (long.frame.w > 380) throw new Error('the frame width is unbounded')

  // Deployed, the header stops showing the design-time description and shows the version it
  // is running — which is much shorter. The box has to follow it down, or a deployed cluster
  // sits in a box sized for a sentence it is no longer displaying.
  const members = [{ id: 'n1', type: 'k3d', frameId: 'kf1' }]
  const deps = { n1: { state: 'running', config: { serverVersion: '1.36.4+k3s1' } } }
  const sub = frameSubLabel(f, members, deps)
  if (!sub.startsWith('k3s 1.36.4+k3s1')) throw new Error(`the deployed line is the version: ${sub}`)
  const deployed = layoutFrame(f, members, sub)
  if (deployed.frame.w >= one.frame.w) {
    throw new Error(`a deployed frame must shrink to its shorter line (${deployed.frame.w}px vs ${one.frame.w}px)`)
  }
  if (deployed.frame.w < frameHeaderW(f, 1, sub)) throw new Error('the deployed header must still fit')
  // The header and the layout must read the same line — they were two expressions saying the
  // same thing, which is how the box came to be sized for text the header was not showing.
  if (frameSubLabel(f, members, {}) === sub) throw new Error('an undeployed frame shows the design-time description')
  return `1 node: ${one.frame.w}px, deployed: ${deployed.frame.w}px, 3 nodes: ${three.frame.w}px`
})

// Frames now grow to fit their titles, which on an existing design can push one frame over
// the one beside it — two overlapping title bars, worse than the clipping being fixed. The
// repair runs once, on load, so it has to be right the first time.
check('a frame that grew is pushed clear of its neighbour', () => {
  // Two frames placed side by side when both were 144px wide, now 362 each: the second sits
  // across the first.
  const grown = [
    { id: 'f1', x: 0, y: 0, w: 362, h: 108 },
    { id: 'f2', x: 180, y: 0, w: 362, h: 108 },
  ]
  const [shift, ...rest] = separateFrames(grown)
  if (!shift || shift.id !== 'f2') throw new Error('the right-hand frame is the one that moves')
  if (180 + shift.dx < 362 + 24) throw new Error(`the frames still overlap after a ${shift.dx}px shift`)
  if (rest.length) throw new Error('one overlap, one shift')
  // Idempotent: applying the shifts and running again must find nothing left to do. This is
  // what makes it safe to run on every load rather than once.
  const fixed = grown.map((f) => (f.id === shift.id ? { ...f, x: f.x + shift.dx } : f))
  if (separateFrames(fixed).length) throw new Error('the repair must converge in one pass')
  // Nothing to do when they clear each other.
  if (separateFrames([{ id: 'f1', x: 0, y: 0, w: 100, h: 100 }, { id: 'f2', x: 400, y: 0, w: 100, h: 100 }]).length) {
    throw new Error('frames that clear each other must be left alone')
  }
  // Stacked vertically, they never overlap however wide they get.
  if (separateFrames([{ id: 'f1', x: 0, y: 0, w: 362, h: 100 }, { id: 'f2', x: 0, y: 300, w: 362, h: 100 }]).length) {
    throw new Error('a frame below another is not overlapping it')
  }
  // A chain: three frames, each pushing the next, resolved in one pass.
  const three = separateFrames(
    [{ id: 'a', x: 0, y: 0, w: 300, h: 100 }, { id: 'b', x: 150, y: 0, w: 300, h: 100 }, { id: 'c', x: 300, y: 0, w: 300, h: 100 }],
  )
  if (three.length !== 2) throw new Error(`a chain of three needs two shifts, got ${three.length}`)
  return `shift ${shift.dx}px`
})

// The simulators are what get the "app connection" caption on their association line.

// Live's Fix layout: taller cards and tables under clusters run into what was placed beneath them.
// It must clear every overlap, move nothing that does not overlap, and be done after one run.
check('Live: Fix layout pulls overlapping cards and clusters apart', () => {
  const boxes = [
    { kind: 'frame', id: 'f1', x: 100, y: 40, w: 400, h: 300 },   // a cluster, now with its table
    { kind: 'frame', id: 'f2', x: 100, y: 330, w: 400, h: 120 },  // the cluster that was under it
    { kind: 'node', id: 'n1', x: 100, y: 440, w: 212, h: 104 },   // and a card under that
    { kind: 'node', id: 'far', x: 900, y: 40, w: 212, h: 104 },   // nowhere near anything
  ]
  if (countOverlaps(boxes) !== 2) throw new Error(`expected 2 overlapping pairs, got ${countOverlaps(boxes)}`)
  const moves = fixLayout(boxes)
  if (moves['node:far']) throw new Error('a card that overlaps nothing must not move')
  if (!moves['frame:f2'] || moves['frame:f2'].dy <= 0 || moves['frame:f2'].dx) throw new Error('the lower cluster moves down, not across')
  const after = boxes.map((b) => { const m = moves[`${b.kind}:${b.id}`]; return m ? { ...b, x: b.x + m.dx, y: b.y + m.dy } : b })
  if (countOverlaps(after)) throw new Error('something still overlaps after Fix layout')
  if (Object.keys(fixLayout(after)).length) throw new Error('a second run must find nothing to do')
  // Side by side on one row: the right-hand card moves across, not down.
  const row = fixLayout([{ kind: 'node', id: 'a', x: 0, y: 0, w: 212, h: 104 }, { kind: 'node', id: 'b', x: 150, y: 0, w: 212, h: 104 }])
  if (!row['node:b'] || row['node:b'].dy || row['node:b'].dx <= 0) throw new Error('a card beside another moves across')
  return 'ok'
})

check('Live: footprints add a cluster\'s table under its frame', () => {
  const nodes = [{ id: 'm1', frameId: 'f', x: 0, y: 0 }, { id: 'm2', frameId: 'f', x: 0, y: 0 }, { id: 'n', x: 0, y: 500 }]
  const fp = footprints(nodes, [{ id: 'f', type: 'mysql', x: 0, y: 0, w: 300, h: 100 }], { node: [212, 104] }, () => 2)
  const f = fp.find((b) => b.kind === 'frame')
  if (f.h !== 100 + 8 + tableHeight(2)) throw new Error(`frame footprint ${f.h} does not include its table`)
  if (fp.filter((b) => b.kind === 'node').length !== 1) throw new Error('members are part of their frame, not separate boxes')
  return 'ok'
})

check('terminal tabs: the node\'s name, a second session numbered, the rest in the tooltip', () => {
  const l = tabLabels([
    { id: 'a', stackId: 1, nodeId: 'g2', title: 'galera02 · root · 4' },
    { id: 'b', stackId: 1, nodeId: 'g1', title: 'galera01 · root · 5' },
    { id: 'c', stackId: 1, nodeId: 'g2', title: 'galera02 · root · 6' },
  ])
  if (l.get('a').tab !== 'galera02' || l.get('c').tab !== 'galera02 (2)' || l.get('b').tab !== 'galera01') throw new Error(JSON.stringify([...l]))
  if (l.get('c').tip !== 'galera02 · root · session 6') throw new Error(l.get('c').tip)
  return 'ok'
})

check('stacks: "deleted" only for a stack known to be deleted', () => {
  noteStackError(9010, { status: 404 })
  if (!/^There is no stack 9010 here — it may have been deleted, or this DBCanvas's data was reset\.$/.test(unavailableNotice(9010))) throw new Error(unavailableNotice(9010))
  noteStackError(9011, { status: 410 })
  if (unavailableNotice(9011) !== 'That stack has been deleted.') throw new Error(unavailableNotice(9011))
  markStackGone(9012)
  noteStackError(9012, { status: 404 })
  if (unavailableNotice(9012) !== 'That stack has been deleted.') throw new Error('a stack deleted here became "no stack here"')
  return 'ok'
})

check('window resize: every edge and corner, the minimum kept, the far edge still', () => {
  const r = { x: 0.2, y: 0.2, w: 0.5, h: 0.5 }
  const l = resizeRect(r, 'l', -0.1, 0, 1000, 800)
  if (Math.abs(l.x - 0.1) > 1e-9 || Math.abs(l.x + l.w - 0.7) > 1e-9) throw new Error(`left edge: ${JSON.stringify(l)}`)
  const tl = resizeRect(r, 'tl', 0.45, 0.45, 1000, 800)
  if (tl.w < 0.32 - 1e-9 || tl.h < 0.25 - 1e-9 || Math.abs(tl.x + tl.w - 0.7) > 1e-9) throw new Error(`minimum not kept: ${JSON.stringify(tl)}`)
  const br = resizeRect(r, 'br', 0.9, 0.9, 1000, 800)
  if (br.x + br.w > 1 + 1e-9 || br.y + br.h > 1 + 1e-9) throw new Error('resized off the page')
  if (handlesOf({ x: 0, y: 0, w: 400, h: 300 }).length !== 8) throw new Error('four edges and four corners')
  const left = pxOf({ mode: 'left' }, 1000, 800, { x: 0.6, y: 0.5 }), right = pxOf({ mode: 'right' }, 1000, 800, { x: 0.6, y: 0.5 })
  if (left.w !== 600 || right.x !== 600 || right.w !== 400) throw new Error('snapped halves do not meet at the split')
  if (sharedEdge('left') !== 'r' || sharedEdge('right') !== 'l' || sharedEdge('bottom') !== 't' || sharedEdge('free')) throw new Error('shared edges')
  return 'ok'
})

check('terminal text size: stepped through the list, kept in range, the default for junk', () => {
  if (stepFontSize(13, 1) !== 14 || stepFontSize(16, 1) !== 18 || stepFontSize(13, -1) !== 12) throw new Error('steps')
  if (stepFontSize(24, 1) !== 24 || stepFontSize(10, -1) !== 10) throw new Error('ends')
  if (stepFontSize(17, 1) !== 18 || stepFontSize(17, -1) !== 16) throw new Error('a size between steps')
  if (clampFontSize('abc') !== TERM_FONT_DEFAULT || clampFontSize(null) !== TERM_FONT_DEFAULT || clampFontSize(99) !== 24 || clampFontSize('3') !== 10) throw new Error('clamp')
  return 'ok'
})

check('window tabs: what fits is shown, the active tab always among them', () => {
  const ids = ['t1', 't2', 't3', 't4', 't5', 't6']
  if (visibleTabs(ids, ['t6'], 1000).length !== 6) throw new Error('six tabs in 1000 px should all show')
  const v = visibleTabs(ids, ['t6'], 340)
  if (v.length !== 3 || !v.includes('t6') || v[v.length - 1] !== 't6') throw new Error(`narrow: ${v}`)
  const sp = visibleTabs(ids, ['t2', 't5'], 260)
  if (!sp.includes('t2') || !sp.includes('t5')) throw new Error(`split pair out of view: ${sp}`)
  return 'ok'
})

check('New console: the terminal\'s node, then its cluster, then the rest', () => {
  const nodes = [{ id: 'i', label: 'Intranet' }, { id: 'g1', label: 'galera01', frameId: 'f' }, { id: 'v', label: 'VNC' },
    { id: 'g2', label: 'galera02', frameId: 'f' }, { id: 'g3', label: 'galera03', frameId: 'f' }, { id: 'p', label: 'pmm-01', user: '0' }]
  const got = consoleChoices({ nodeId: 'g2', title: 'galera02 · root · 3', user: '' }, nodes).map((c) => c.title).join(', ')
  if (got !== 'galera02 · root, galera01 · root, galera03 · root, Intranet · root, VNC · root, pmm-01 · root') throw new Error(got)
  return 'ok'
})

check('Live strip: healthy member, member with a problem, down node, no data', () => {
  const ok = { state: 'running', cpuPercent: 4, memPercent: 1, disk: { path: '/var/lib/mysql', dataBytes: 1, fsUsed: 53, fsTotal: 100 }, role: { role: 'replica', access: 'ro', lagSec: 0 } }
  const node = { id: 'a', label: 'a' }
  const warn = renderToString(<LiveStrip member data={{ ...ok, role: { ...ok.role, problems: ['receiver cannot connect'] } }} node={node} frame={null} />)
  if (!/receiver cannot connect/.test(warn)) throw new Error('a member\'s strip does not say what is wrong')
  const down = renderToString(<LiveStrip data={{ ...ok, role: { down: true, error: "Can't connect" } }} node={node} frame={null} />)
  if (!/DB DOWN/.test(down)) throw new Error('a down database is not called down')
  // What is not known is not shown as a fact: neither down, nor a server of its own, nor healthy.
  for (const [role, chip] of [[{ role: '', error: 'No answer within 6 seconds, so its state is not known.', noAnswer: true }, 'ROLE ?'], [{ role: '', settingUp: true }, 'SETUP']]) {
    const html = renderToString(<LiveStrip member data={{ ...ok, role }} node={node} frame={null} />)
    if (!html.includes(chip) || /DB DOWN|SOLO|var\(--danger\)/.test(html)) throw new Error(`${chip}: ${html}`)
    if (liveHealth({ ...ok, role }) !== 'unknown') throw new Error(`${chip} counts as healthy`)
  }
  // Before the first sample: "not running" only when the deployment says so, else the strip's
  // bars pulsing, marked busy.
  const early = renderToString(<LiveStrip data={null} node={node} frame={null} state="running" />)
  if (/not running/.test(early) || !/aria-busy="true"/.test(early) || !/animate-pulse/.test(early)) throw new Error('a running node with no sample yet says "not running", or does not read as loading')
  if (!/not running/.test(renderToString(<LiveStrip data={null} node={node} frame={null} state="stopped" />))) throw new Error('a stopped node does not say "not running"')
  if (/not running/.test(renderToString(<ClusterTable frame={{ id: 'f', type: 'mysql', w: 400 }} members={[{ id: 'a', label: 'db-1' }]} live={{}} states={{ a: 'running' }} />))) throw new Error('a running member row with no sample says "not running"')
  return renderToString(<LiveStrip member data={ok} node={node} frame={null} />) + warn + down
    + renderToString(<LiveStrip data={{ state: 'stopped' }} node={node} frame={null} />)
    + renderToString(<LiveStrip data={null} node={node} frame={null} />)
})

check('Live cluster table: rows with IOPS, a member with no data', () => {
  const live = { a: { state: 'running', cpuPercent: 4, memPercent: 1, readIops: 12, writeIops: 3400, role: { role: 'primary', access: 'rw', replicas: 1 } } }
  const html = renderToString(<ClusterTable frame={{ id: 'f', type: 'mysql', w: 400 }} members={[{ id: 'a', label: 'db-1' }, { id: 'b', label: 'db-2' }]} live={live} />)
  if (!/IOPS R \/ W/.test(html)) throw new Error('the table has no IOPS column')
  if (!/12 \/ 3\.4k/.test(html)) throw new Error('read and write IOPS are not shown')
  return html
})

check('Live cluster table: QPS / TPS and connections', () => {
  const live = { a: { state: 'running', cpuPercent: 4, memPercent: 1, qps: 1520, tps: 7.5, role: { role: 'primary', access: 'rw', load: { queries: 1, commits: 1, conns: 12, maxConns: 151 } } } }
  const html = renderToString(<ClusterTable frame={{ id: 'f', type: 'mysql', w: 400 }} members={[{ id: 'a', label: 'db-1' }]} live={live} />)
  if (!/1\.5k \/ 7\.5/.test(html)) throw new Error('QPS / TPS are not shown')
  if (!/12\/151/.test(html)) throw new Error('connections used of max are not shown')
  return html
})

check('Live details: the database load rows', () => {
  const data = { state: 'running', cpuPercent: 4, memPercent: 1, qps: 3.25, tps: null, role: { role: 'replica', access: 'ro', load: { queries: 1, conns: 3, maxConns: 100, active: 1 } } }
  const html = renderToString(<LiveDetailsBody node={{ id: 'a', label: 'db-1' }} frame={null} data={data} />)
  const text = html.replace(/<!-- -->/g, '')
  if (!/QPS 3\.3/.test(text) || !/TPS —/.test(text)) throw new Error('QPS / TPS row is wrong')
  if (!/3\/100/.test(html)) throw new Error('connections bar is missing')
  return html
})

check('Health button: a check when nothing is open, else the count', () => {
  const none = renderToString(<HealthButton alerts={[]} watching onClick={noop} />)
  if (!/✓/.test(none)) throw new Error('no alerts should read as a check')
  const two = renderToString(<HealthButton alerts={[{ severity: 'warning' }, { severity: 'error' }]} watching onClick={noop} />)
  if (!/>2</.test(two)) throw new Error('two alerts should read 2')
  return none + two
})

check('the application simulators are named as such', () => {
  for (const t of ['stocksim', 'perfsim', 'pagerpanic', 'clustercadet']) {
    if (!SIM_NODE_TYPES.has(t)) throw new Error(`${t} is a simulator and must carry the app-connection caption`)
    if (!NODE_TYPES[t]?.ports) throw new Error(`${t} needs connection ports for its line to exist`)
  }
  // The display-only panel draws no line at all, so it is not a simulator here.
  if (SIM_NODE_TYPES.has('mclusteradmin')) throw new Error('mclusteradmin carries no association line')
  return 'ok'
})

// The member-to-member shape has to keep working unchanged — it is the same two components.
check('the replication dialogs still name cluster members', () => {
  const memberNodes = [
    { id: 'n1', type: 'pxc', label: 'pxc-01', frameId: 'f1' },
    { id: 'n2', type: 'pxc', label: 'pxc-02', frameId: 'f2' },
  ]
  const memberFrames = [{ id: 'f1', type: 'pxc', label: 'clusterA' }, { id: 'f2', type: 'pxc', label: 'clusterB' }]
  const ed = { id: 'e2', type: 'async', from: { node: 'n1', port: 'right' }, to: { node: 'n2', port: 'left' } }
  const modal = renderToString(
    <ReplicationLinkChoices prompt={{ e1: ed.from, e2: ed.to }} nodes={memberNodes} frames={memberFrames} onClose={noop} onChoose={noop} />)
  if (!modal.includes('pxc-01') || !modal.includes('clusterA')) throw new Error('the member and its cluster must both show')
  if (!modal.includes('↔')) throw new Error('bidirectional is still offered between cluster members')
  const form = renderToString(
    <ReplicationLinkForm ed={ed} nodes={memberNodes} frames={memberFrames} patchEdge={noop} deleteEdge={noop} />)
  if (!form.includes('bidirectional')) throw new Error('bidirectional is still offered between cluster members')
  return modal + form
})

// Every state the Replication tab can be in. `running` has three values, not two — absent means
// "nothing to read yet", and rendering that as "stopped" would be a lie about a healthy cluster.
check('the Replication tab renders every state', () => {
  const cases = [
    { isServer: false },
    { isServer: true, err: 'cluster is not running' },
    { isServer: true },
    { isServer: true, view: { role: '' } },
    { isServer: true, view: { role: 'source', channel: 'cluster1_to_cluster2', cluster: 'cluster1', peer: 'cluster2', exposed: ['172.20.255.248'] } },
    { isServer: true, view: { role: 'replica', channel: 'cluster1_to_cluster2', cluster: 'cluster2', peer: 'cluster1', sources: ['172.20.255.248'], seededFrom: 's3://backup1/cluster1-full', running: true } },
    { isServer: true, view: { role: 'replica', channel: 'cluster1_to_cluster2', cluster: 'cluster2', peer: 'cluster1', running: false, ioRunning: 'Connecting', sqlRunning: 'Yes', lastError: 'error connecting to source' } },
    { isServer: true, view: { role: 'replica', channel: 'cluster1_to_cluster2', cluster: 'cluster2', peer: 'cluster1' }, note: 're-seeding cluster2' },
    { isServer: true, view: { role: 'replica', channel: 'cluster1_to_cluster2', cluster: 'cluster2', peer: 'cluster1', running: true,
      sources: ['cluster1-pxc-0.example.net'], ssl: 'SSL, source certificate verified against the Intranet CA and its host name',
      tlsCerts: 'cert-manager, Issuer dbcanvas-intranet-ca (the Intranet CA)' } },
    { isServer: true, view: { role: 'source', channel: 'cluster1_to_cluster2', cluster: 'cluster1', peer: 'cluster2',
      tlsCerts: 'made by DBCanvas from the Intranet CA (manual certificates)', tlsSans: ['cluster1-pxc-0.example.net', '172.20.255.248-172.20.255.255'] } },
  ]
  return cases.map((c) => renderToString(
    <ReplicationView view={c.view} err={c.err} note={c.note} busy={false} isServer={c.isServer} onRefresh={noop} onReseed={noop} />)).join('')
})

// ---- Stalk Summary: verdicts and the two-archive comparison ----
//
// The numbers below are the two real captures this feature was built against:
// one server at innodb_buffer_pool_size=128M and the same server at 4G.

const vsCapture = (host, at, facts, findings, verdicts) => ({
  source: { host, engine: 'mysql', capturedAt: at },
  summary: { facts, findings },
  verdicts,
  series: {},
  available: {},
})

const vs128 = vsCapture('ps-01', '2026-08-12T15:34:04Z',
  { bufferPoolSize: '134217728', flushMethod: 'fsync', redoLogCapacity: '104857600', syncBinlog: '1', flushLogAtTrxCommit: '1' },
  { qps: 1514, bpMissRatioPct: 8.3, bpFreePages: 342, innodbReadMiBs: 1841.9, deviceReadMiBs: 0, fsyncsPerSec: 381, cpuBusyPct: 49.3, cpuIowaitPct: 5, diskUtilPct: 23.5, maxCheckpointAgePctOfRedo: 10.3 },
  [{ id: 'bufferPool', title: 'Buffer pool sizing', level: 'crit', headline: '8.30% of reads miss the pool (117.7k/s)', detail: 'x' },
   { id: 'pageCache', title: 'Do buffer pool misses reach a disk?', level: 'warn', headline: 'InnoDB reads 1842 MiB/s · devices serve 0 MiB/s', detail: 'x' }])

const vs4G = vsCapture('ps-01', '2026-08-12T13:47:00Z',
  { bufferPoolSize: '4294967296', flushMethod: 'fsync', redoLogCapacity: '104857600', syncBinlog: '1', flushLogAtTrxCommit: '1' },
  { qps: 4583, bpMissRatioPct: 0, bpFreePages: 105660, innodbReadMiBs: 0, deviceReadMiBs: 0, fsyncsPerSec: 108, cpuBusyPct: 77.7, cpuIowaitPct: 0.4, diskUtilPct: 11.3, maxCheckpointAgePctOfRedo: 11.3 },
  [{ id: 'bufferPool', title: 'Buffer pool sizing', level: 'ok', headline: '105660 of 262144 pages still free', detail: 'x' }])

check('stalk summary: verdicts card', () => renderToString(<Verdicts verdicts={vs128.verdicts} />))
check('stalk summary: verdicts card with none', () => renderToString(<div><Verdicts verdicts={[]} /></div>))
check('stalk summary: comparison of two captures', () => renderToString(<Comparison a={vs128} b={vs4G} />))
check('stalk summary: comparison when nothing differs', () => renderToString(<Comparison a={vs128} b={vs128} />))
check('stalk summary: comparison with a missing finding on one side', () =>
  renderToString(<Comparison a={vs128} b={vsCapture('ps-01', '2026-08-12T16:00:00Z', {}, { qps: 900 }, [])} />))

// Per-chart advisors. The collapsed state is what everyone sees, but the
// expanded one is the whole point, so render both. Icon.ChevronDown does not
// exist in this codebase — an advisor reaching for it renders <undefined /> and
// blanks the page, which is the bug this whole file was written for.
const anAdvisor = {
  id: 'bufferPoolReads', level: 'crit',
  headline: '408.9k requests/s, 34.2k misses/s (8.30%)',
  detail: 'Logical reads against the pool, and how many did not find their page in it. The working set is much larger than the pool.',
}
check('stalk summary: advisor (collapsed)', () => renderToString(<Advisor a={anAdvisor} />))
check('stalk summary: advisor with no data', () => renderToString(<div><Advisor a={null} /></div>))
for (const level of ['ok', 'info', 'warn', 'crit']) {
  check(`stalk summary: advisor level ${level}`, () =>
    renderToString(<Advisor a={{ ...anAdvisor, level }} />))
}
// The split explanation. Verdicts built by advice() carry means/action; the few
// assembled field-by-field carry only detail, and both paths have to render —
// an advisor that shows nothing at all is the same class of bug as one that
// blanks the page.
const aSplitAdvisor = {
  ...anAdvisor,
  means: 'Logical reads against the pool, and how many did not find their page in it.',
  action: 'Raise innodb_buffer_pool_size, or reduce what the workload touches.',
}
check('stalk summary: advisor with means and action', () =>
  renderToString(<Advisor a={aSplitAdvisor} />))
check('stalk summary: advisor with means but no action', () =>
  renderToString(<Advisor a={{ ...aSplitAdvisor, action: '' }} />))
check('stalk summary: advisor with neither, only detail', () =>
  renderToString(<Advisor a={{ ...anAdvisor, means: '', action: '' }} />))
check('stalk summary: advisor with no text at all', () =>
  renderToString(<Advisor a={{ id: 'x', level: 'ok', headline: '0/s' }} />))
check('stalk summary: verdict body standalone', () =>
  renderToString(<VerdictBody v={aSplitAdvisor} />))
check('stalk summary: verdict body with nothing', () =>
  renderToString(<div><VerdictBody v={null} /></div>))
// Every level has to resolve to a real icon. An unknown level must fall back
// rather than render <undefined /> — the bug this file exists for.
for (const level of ['ok', 'info', 'warn', 'crit', 'banana', undefined]) {
  check(`stalk summary: verdict mark ${level}`, () =>
    renderToString(<VerdictMark level={level} />))
}
// The lock-waits table and the transaction advisor that sits under it. An
// advisor whose data comes from a table rather than a chart still has to render.
const aLockWaitAdvisor = {
  id: 'innodbTrx', level: 'crit',
  headline: 'thread 8214 blocked 3 transaction(s) for 43s on lab.t, idle in trx 90s',
  means: 'The transaction other transactions are waiting behind.',
  action: 'Find thread 8214 and end it, then look for the missing COMMIT.',
}
check('stalk summary: lock wait advisor', () => renderToString(<Advisor a={aLockWaitAdvisor} />))
check('stalk summary: transaction advisor with no lock wait', () =>
  renderToString(<Advisor a={{ id: 'innodbTrx', level: 'warn', headline: 'thread 7139 active 86s, 1 row locks', means: 'The longest-running transaction seen.', action: 'Long enough to hold back purge.' }} />))

// The panels added for DDL blocking, the network, and the table cache. Each
// advisor renders from a table rather than a chart, and each must survive the
// level it reports at.
for (const [id, level, headline] of [
  ['metadataLocks', 'crit', '1 pending on lab.t, 1 holder(s)'],
  ['tcp', 'crit', '77 of 989 segments retransmitted (7.786%)'],
  ['errorLog', 'crit', '3 membership, 1 state transfer'],
  ['tableCache', 'info', '200 opens/s, 200 misses/s, 0 overflows/s'],
]) {
  check(`stalk summary: advisor ${id}`, () =>
    renderToString(<Advisor a={{ id, level, headline, means: 'what it measures', action: 'what to do' }} />))
}

check('stalk summary: chart card carrying an advisor', () =>
  renderToString(<ChartCard title="Buffer pool reads" subtitle="/s" advisor={anAdvisor}><div /></ChartCard>))
check('stalk summary: chart card without one', () =>
  renderToString(<ChartCard title="Memory" subtitle="MB"><div /></ChartCard>))

// Kept captures + the N-way head-to-head. The comparison payload is built by
// the backend, so these render exactly what buildComparison emits.
const keptArchives = [
  { id: 3, capturedAt: '2026-08-12T15:34:04Z', host: 'ps-01', nodeLabel: 'ps-01', stackName: 'stack', sizeBytes: 1866761, note: 'after 4G pool' },
  { id: 2, capturedAt: '2026-08-12T13:47:00Z', host: 'ps-01', nodeLabel: 'ps-01', stackName: 'stack', sizeBytes: 1820176, note: '' },
]
check('stalk summary: kept captures list', () =>
  renderToString(<KeptCaptures archives={keptArchives} picked={[2]} onAnalyze={noop} onToggle={noop} onCompare={noop} onDelete={noop} onClear={noop} />))
check('stalk summary: kept captures, none kept yet', () =>
  renderToString(<div><KeptCaptures archives={[]} picked={[]} onAnalyze={noop} onToggle={noop} onCompare={noop} onDelete={noop} onClear={noop} /></div>))

const headToHead = {
  captures: [
    { archiveId: 2, host: 'ps-01', capturedAt: '2026-08-12T13:47:00Z', note: '' },
    { archiveId: 3, host: 'ps-01', capturedAt: '2026-08-12T15:34:04Z', note: 'after 4G pool' },
  ],
  settings: [{ key: 'bufferPoolSize', label: 'innodb_buffer_pool_size', values: ['134217728', '4294967296'], bytes: true }],
  metrics: [
    { key: 'qps', label: 'Throughput', unit: '/s', values: [1514, 4583], have: [true, true], changePct: 202.7, better: 'up', improved: true, meaningful: true },
    { key: 'cpuBusyPct', label: 'CPU busy', unit: '%', values: [38.9, 72.4], have: [true, true], changePct: 86.1, better: '', meaningful: true },
    { key: 'bpMissRatioPct', label: 'Buffer pool read-miss', unit: '%', values: [8.3, 0], have: [true, false], changePct: -100, better: 'down', improved: true, meaningful: true },
  ],
  verdicts: [{ id: 'comparePool', title: 'Did the buffer pool change help?', level: 'ok', headline: 'read-miss 8.30% -> 0.00% (-100%)', detail: 'cause and effect' }],
}
check('stalk summary: head to head', () => renderToString(<HeadToHead cmp={headToHead} />))
check('stalk summary: head to head with no verdicts or settings', () =>
  renderToString(<HeadToHead cmp={{ ...headToHead, verdicts: [], settings: [] }} />))
check('stalk summary: head to head with nothing', () =>
  renderToString(<div><HeadToHead cmp={null} /></div>))

// ---- Log Summary: the swimlane, the verdict and the event list ----
//
// The fixture is a scaled-down version of the network-partition capture the Go rules were
// written against (app/testdata/logsummary/s06-network-partition): two members keep quorum
// while a third is cut off, goes non-primary and aborts.

const logSources = [
  { idx: 0, name: 'pxc01.err', node: 'pxc01', engine: 'mysql', flavour: 'galera', origin: 'upload',
    bytes: 40000, lines: 207, records: 190, events: 44, firstTs: 1000, lastTs: 1058,
    counts: { ok: 9, warn: 30, bad: 3, info: 2 } },
  { idx: 1, name: 'pxc02.err', node: 'pxc02', engine: 'mysql', flavour: 'galera', origin: 'upload',
    bytes: 38000, lines: 197, records: 180, events: 41, firstTs: 1000, lastTs: 1058,
    counts: { ok: 8, warn: 29, bad: 2, info: 2 } },
  { idx: 2, name: 'pxc03.err', node: 'pxc03', engine: 'mysql', flavour: 'galera', origin: 'upload',
    bytes: 45000, lines: 223, records: 210, events: 45, firstTs: 1000, lastTs: 1058,
    counts: { ok: 6, warn: 17, bad: 22, info: 0 } },
]
const logSummary = {
  sources: 3, events: 130, firstTs: 1000, lastTs: 1058, overlap: 58, disjoint: false,
  counts: { ok: 23, warn: 96, bad: 27, info: 54 },
  classes: { membership: 30, network: 40, state: 20, quorum: 12, transfer: 18, crash: 2, other: 8 },
  top: [
    { label: 'Peer declared inactive', class: 'membership', sev: 'bad', count: 8 },
    { label: 'Lost the primary component', class: 'quorum', sev: 'bad', count: 4 },
    { label: 'Peer went quiet', class: 'network', sev: 'warn', count: 24 },
    { label: 'Member synced with group', class: 'state', sev: 'ok', count: 6 },
  ],
}
const logBundle = {
  id: 'log-1', label: 'pxc-cluster · 3 node(s)', origin: 'node', created: '2026-08-14T01:49:00Z',
  sources: logSources, summary: logSummary,
}
const logFindings = [
  { id: 'crash', sev: 'bad', title: 'A server stopped abnormally',
    detail: 'pxc03: Aborting: will never receive state; mysqld terminated',
    advice: 'Read the records just before each of these.', at: 1052, sources: [2], events: [90] },
  { id: 'quorum', sev: 'bad', title: 'The cluster split — one side kept quorum, the other did not',
    detail: 'pxc03 could not see a majority of the cluster.', at: 1003, until: 1052, sources: [2] },
  { id: 'flow-control', sev: 'info', title: 'Flow-control pauses are not recorded in this log',
    detail: 'Galera writes the interval, never the pause.',
    advice: 'Watch wsrep_flow_control_paused instead.' },
  { id: 'healthy', sev: 'ok', title: 'No problems found in this window', detail: 'all routine.' },
]
const logPhases = [
  { src: 0, from: 1000, to: 1058, state: 'SYNCED', sev: 'ok', members: 2, primary: 'yes' },
  { src: 1, from: 1000, to: 1058, state: 'SYNCED', sev: 'ok', members: 2, primary: 'yes', inferred: true },
  { src: 2, from: 1000, to: 1003, state: 'SYNCED', sev: 'ok', members: 3, primary: 'yes' },
  { src: 2, from: 1003, to: 1052, state: 'OPEN', sev: 'bad', members: 1, primary: 'no' },
  { src: 2, from: 1052, to: 1058, state: 'DOWN', sev: 'bad' },
]
const logTimeline = {
  fromTs: 1000, toTs: 1058, matched: 130,
  buckets: [
    { src: 0, i: 0, ts: 1000, ok: 1, warn: 2, bad: 0, info: 1, count: 4 },
    { src: 0, i: 1, ts: 1029, ok: 0, warn: 3, bad: 0, info: 0, count: 3 },
    { src: 1, i: 0, ts: 1000, ok: 0, warn: 1, bad: 0, info: 0, count: 1 },
    { src: 1, i: 1, ts: 1029, ok: 2, warn: 0, bad: 0, info: 1, count: 3 },
    { src: 2, i: 0, ts: 1000, ok: 0, warn: 4, bad: 6, info: 0, count: 10 },
    { src: 2, i: 1, ts: 1029, ok: 0, warn: 0, bad: 2, info: 0, count: 2 },
  ],
  phases: logPhases,
}
const logEventsFixture = [
  { no: 1, src: 2, ts: 1003.001, line: 42, time: '2026-08-14T01:49:35.823Z', level: 'Note',
    subsystem: 'Galera', class: 'quorum', sev: 'bad', label: 'Lost the primary component',
    meaning: 'This node can no longer see a majority of the cluster.',
    message: 'Received NON-PRIMARY.', primary: 'no', members: 1 },
  { no: 2, src: 0, ts: 1003.5, line: 61, level: 'Note', subsystem: 'Galera',
    class: 'network', sev: 'warn', label: 'Peer went quiet', message: 'no messages seen in PT3S',
    peer: '172.27.0.4', repeat: 24, endTs: 1050.2 },
  { no: 3, src: 1, ts: 1052.1, line: 130, level: 'Note', subsystem: 'Galera',
    class: 'membership', sev: 'ok', label: 'Member synced with group',
    message: '3 member(s)', detail: 'view (view_id(PRIM,0bc20092-ac42,9)\nmemb {\n\t0bc20092-ac42,0\n\t}' },
  { no: 4, src: 2, ts: 1052.4, line: 200, level: 'ERROR', subsystem: 'Galera', code: 'MY-000000',
    class: 'crash', sev: 'bad', label: 'Aborting: will never receive state',
    meaning: 'The node asked for a state transfer and the donor went away.',
    message: 'Will never receive state. Need to abort.', approx: false },
]
const logSnapshot = {
  at: 1003.5, agree: false,
  nodes: [
    { src: 0, node: 'pxc01', state: 'SYNCED', sev: 'ok', members: 2, primary: 'yes',
      meaning: STATE_TEXT.SYNCED, since: 1000, until: 1058, covered: true },
    { src: 1, node: 'pxc02', state: 'SYNCED', sev: 'ok', members: 2, primary: 'yes', covered: true },
    { src: 2, node: 'pxc03', state: 'OPEN', sev: 'bad', members: 1, primary: 'no',
      meaning: STATE_TEXT.OPEN, covered: false },
  ],
  before: logEventsFixture[0],
  after: logEventsFixture[3],
}
const logRange = { fromTs: '', toTs: '', src: -1, class: '', q: '', sev: [] }

check('log summary: page shell', () => renderToString(<LogSummary />))
check('log summary: legend', () => renderToString(<LogLegend />))
{
  // Two members with the same shape (merged into one row) and a costlier one on one member.
  const shape = (o) => ({ ns: 'shop.orders', op: 'find', hist: [[4, 1]], plans: [{ name: 'COLLSCAN', ops: 1 }],
    waitedMs: 0, cpuNanos: 0, cpuOps: 0, keysExamined: 0, bytesRead: 0, timeReadingMicros: 0, collscans: 0,
    inMemSorts: 0, spilled: 0, yields: 0, writeConflicts: 0, firstTs: 1, lastTs: 2, ...o })
  const where = shape({ key: 'w', op: 'getMore:find', shape: '{filter: {$where: {$code: ?}}}', ops: 10, millis: 90000,
    maxMs: 10316, docsExamined: 500000, returned: 2, collscans: 10, cpuNanos: 28e9, cpuOps: 10,
    hist: [[52, 10]], sample: '{"find":"orders","filter":{"$where":"sleep(1000)"}}', sampleMs: 10316, sampleTs: 2, sampleLine: 9 })
  const amt = (n) => shape({ key: 'a', shape: '{filter: {amount: {$gt: ?}}}', ops: n, millis: n * 10, maxMs: 100,
    docsExamined: n * 1000, returned: n, hist: [[13, n]] })
  const hb = shape({ key: 'h', ns: 'admin.$cmd', op: 'replSetHeartbeat', shape: '{}', internal: true, ops: 900, millis: 999999, maxMs: 5000 })
  const bundle = { sources: [
    { idx: 0, node: 'mongo01', mongo: { ops: 20, digest: [where, amt(100), hb] } },
    { idx: 1, node: 'mongo02', mongo: { ops: 50, digest: [amt(50)] } },
  ] }
  check('log summary: slow query digest, worst first, merged across members', () => {
    const html = renderToString(<LogSlowDigest bundle={bundle} onWindow={noop} defaultOpen="w" />)
    for (const want of ['Slow query digest', '$where', 'runs server-side JavaScript', 'mongo01 (10)', 'sleep(1000)']) {
      if (!html.includes(want.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#x27;' }[c])))) {
        throw new Error(`digest render is missing ${want}`)
      }
    }
    if (!/>150</.test(html)) throw new Error('the amount shape was not merged across both members (100 + 50)')
    if (html.indexOf('$where') > html.indexOf('amount')) throw new Error('the costlier shape is not first')
    if (html.includes('replSetHeartbeat')) throw new Error('an internal shape is shown by default')
    return html
  })
  check('log summary: slow query digest with no slow queries renders nothing', () => {
    const html = renderToString(<div id="probe"><LogSlowDigest bundle={{ sources: [{ idx: 0, node: 'm', mongo: { ops: 0 } }] }} /></div>)
    if (html !== '<div id="probe"></div>') throw new Error('rendered something')
    return html
  })
}
check('log summary: sources card', () =>
  renderToString(<LogSources bundle={logBundle} id="log-1" />))
check('log summary: sources card with a disjoint bundle', () =>
  renderToString(<LogSources bundle={{ ...logBundle, note: 'could not read: pxc04', summary: { ...logSummary, disjoint: true } }} id="log-1" />))
check('log summary: verdict', () => renderToString(<LogVerdict findings={logFindings} onGo={noop} />))
check('log summary: verdict with nothing', () =>
  renderToString(<div><LogVerdict findings={[]} onGo={noop} /></div>))
for (const sev of ['bad', 'warn', 'ok', 'info', 'banana', undefined]) {
  check(`log summary: verdict severity ${sev}`, () =>
    renderToString(<LogVerdict findings={[{ id: 'x', sev, title: 't', detail: 'd' }]} onGo={noop} />))
}
// The verdict narrows with the timeline. A reader who drags a window on the swimlane is
// asking "what does THIS stretch add up to", so the conclusions that do not touch it are
// taken out — but the undated ones never are, because they stay true of any window and one
// of them is usually the most important line on the page.
check('log summary: verdict narrowed to a window', () =>
  renderToString(<LogVerdict findings={logFindings} onGo={noop} from={1040} to={1060} onClear={noop} />))
check('log summary: verdict narrowed to a window with nothing in it', () =>
  renderToString(<LogVerdict findings={logFindings} onGo={noop} from={1200} to={1300} onClear={noop} />))

check('log summary: the verdict filter keeps spans that overlap the window', () => {
  const { inWindow, always, hidden, narrowed } = splitFindings(logFindings, 1040, 1060)
  if (!narrowed) throw new Error('a window was given and the verdict did not narrow')
  const ids = inWindow.map((f) => f.id).sort().join(',')
  // `crash` is an instant at 1052, inside. `quorum` is a span 1003–1052 that OVERLAPS the
  // window without being contained by it — containment would drop exactly the finding a
  // reader zooms into the middle of.
  if (ids !== 'crash,quorum') throw new Error(`in window: ${ids}`)
  // The two undated ones are never hidden, and are not counted as hidden either.
  if (always.length !== 2) throw new Error(`undated: ${always.length}`)
  if (hidden !== 0) throw new Error(`hidden: ${hidden}`)
  return 'ok'
})

check('log summary: the verdict filter hides only dated conclusions outside the window', () => {
  const { inWindow, always, hidden } = splitFindings(logFindings, 1200, 1300)
  if (inWindow.length !== 0) throw new Error(`nothing happened there: ${inWindow.length}`)
  if (hidden !== 2) throw new Error(`hidden: ${hidden}`)
  if (always.length !== 2) throw new Error(`undated: ${always.length}`)
  return 'ok'
})

check('log summary: no window means no narrowing at all', () => {
  for (const [from, to] of [[0, 0], [1040, 0], [0, 1060], [1060, 1040]]) {
    const { inWindow, always, narrowed } = splitFindings(logFindings, from, to)
    if (narrowed) throw new Error(`from=${from} to=${to} narrowed on a window that is not one`)
    if (inWindow.length !== logFindings.length || always.length !== 0) {
      throw new Error(`from=${from} to=${to} did not pass everything through`)
    }
  }
  return 'ok'
})

check('log summary: swimlane', () =>
  renderToString(<LogSwimlane timeline={logTimeline} sources={logSources} first={1000} onSelect={noop} onPick={noop} />))
check('log summary: swimlane before the timeline loads', () =>
  renderToString(<div><LogSwimlane timeline={null} sources={logSources} first={0} onSelect={noop} onPick={noop} /></div>))
check('log summary: swimlane with no buckets or phases', () =>
  renderToString(<LogSwimlane timeline={{ fromTs: 1000, toTs: 1058, buckets: [], phases: [], matched: 0 }}
    sources={logSources} first={1000} onSelect={noop} onPick={noop} />))
check('log summary: instant readout', () =>
  renderToString(<LogSnapshot snap={logSnapshot} sources={logSources} onClose={noop} />))
check('log summary: instant readout when the nodes agree', () =>
  renderToString(<LogSnapshot snap={{ ...logSnapshot, agree: true, before: null, after: null }}
    sources={logSources} onClose={noop} />))
check('log summary: event list', () =>
  renderToString(<LogEvents events={logEventsFixture} sources={logSources} first={1000} selectedNo={2} onSelect={noop} />))
// The per-node column view: the same events, one column per source, still in time order.
check('log summary: events by node', () =>
  renderToString(<LogEventColumns events={logEventsFixture} sources={logSources} first={1000}
    selectedNo={2} onSelect={noop} />))
check('log summary: events by node with nothing matching', () =>
  renderToString(<div><LogEventColumns events={[]} sources={logSources} first={1000} onSelect={noop} /></div>))
check('log summary: events by node puts every event under its own source', () => {
  const html = renderToString(<LogEventColumns events={logEventsFixture} sources={logSources} first={1000}
    onSelect={noop} />)
  // One header cell per source plus the frozen time column, and every event's label present
  // exactly once — a label appearing twice would mean a row rendered it in more than one
  // column, which is the bug this view could most easily have.
  for (const e of logEventsFixture) {
    const n = html.split(e.label).length - 1
    if (n !== 1) throw new Error(`${e.label} appears ${n} times`)
  }
  if (!html.includes('Time')) throw new Error('no frozen time column')
  // The header and the time column have to be sticky, or scrolling loses the thing you are
  // reading against.
  if (!html.includes('sticky')) throw new Error('nothing is sticky')
  return html
})

check('log summary: event list with nothing matching', () =>
  renderToString(<LogEvents events={[]} sources={logSources} first={1000} onSelect={noop} />))
for (const e of logEventsFixture) {
  check(`log summary: event detail #${e.no}`, () =>
    renderToString(<LogDetail e={e} bundle={logBundle} id="log-1" first={1000} />))
}
check('log summary: filters', () =>
  renderToString(<LogFilters range={logRange} setRange={noop} summary={logSummary} sources={logSources} />))
check('log summary: filters with a severity picked', () =>
  renderToString(<LogFilters range={{ ...logRange, sev: ['bad'] }} setRange={noop} summary={logSummary} sources={logSources} />))
check('log summary: what happened most', () =>
  renderToString(<LogTop summary={logSummary} range={logRange} setRange={noop} />))
check('log summary: what happened most, with nothing', () =>
  renderToString(<div><LogTop summary={{ ...logSummary, top: [] }} range={logRange} setRange={noop} /></div>))
check('log summary: range controls', () =>
  renderToString(<LogRange range={logRange} setRange={noop} buckets={180} setBuckets={noop} summary={logSummary} span={58} />))
check('log summary: upload panel', () =>
  renderToString(<LogUpload files={[]} setFiles={noop} busy={false} onUpload={noop} onCancel={noop} />))
check('log summary: upload panel with several files', () =>
  renderToString(<LogUpload files={[{ name: 'pxc01.err', size: 40000 }, { name: 'pxc02.err', size: 38000 }]}
    setFiles={noop} busy={false} onUpload={noop} onCancel={noop} />))
check('log summary: pager', () =>
  renderToString(<LogPager page={{ matched: 900, offset: 200, limit: 200 }} onPage={noop} />))

for (const size of ['sm', 'lg']) {
  check(`log summary: node chip (${size})`, () =>
    renderToString(<LogNodeChip src={0} name="pxc01" size={size} />))
}
check('log summary: node chip past the palette', () =>
  renderToString(<LogNodeChip src={NODE_SLOTS + 3} name="pxc09" />))
check('log summary: sources card beyond the node palette', () => {
  const many = Array.from({ length: NODE_SLOTS + 2 }, (_, i) => ({
    ...logSources[0], idx: i, name: `pxc0${i + 1}.err`, node: `pxc0${i + 1}`,
  }))
  return renderToString(<LogSources bundle={{ ...logBundle, sources: many }} id="log-1" />)
})

// The node palette is a fixed set of literal class names, because Tailwind only emits the
// strings it can see in the source — a class composed at runtime silently renders as
// nothing at all. Every slot must resolve to its own slot, and the slot past the end must
// fall back rather than quietly reuse a colour.
check('log summary: every node slot has real classes', () => {
  for (let i = 0; i < NODE_SLOTS; i++) {
    for (const [what, cls] of [['fill', nodeFill(i)], ['tint', nodeTint(i)],
      ['edge', nodeEdge(i)], ['edge-soft', nodeEdgeSoft(i)]]) {
      if (!cls || cls.includes('undefined')) throw new Error(`node slot ${i} ${what}: ${cls}`)
      if (!cls.includes(`node-${i + 1}`)) throw new Error(`node slot ${i} ${what} is not slot ${i + 1}: ${cls}`)
    }
  }
  for (const f of [nodeFill, nodeTint, nodeEdge, nodeEdgeSoft]) {
    const cls = f(NODE_SLOTS)
    if (!cls || cls.includes('node-')) throw new Error(`slot past the end reused a node colour: ${cls}`)
  }
  return 'ok'
})

// Every severity and state the backend can emit must have a colour, a word and a glyph —
// colour is never the only signal, so a missing entry is a rendering bug waiting to happen.
check('log summary: every severity is styled', () => {
  for (const sev of SEVS) {
    if (!SEV_TEXT[sev] || !SEV_FILL[sev]) throw new Error(`severity ${sev} has no style`)
  }
  for (const st of Object.keys(STATE_TEXT)) {
    if (!STATE_SEV[st]) throw new Error(`state ${st} has no severity`)
  }
  // Three state machines share this vocabulary and a missing entry paints the lane 'info'
  // — a state nobody has an opinion about — where a Group Replication member sitting at
  // BLOCKED or OFFLINE has to read as bad. Named explicitly so adding a state to the Go
  // catalogue and forgetting the JS side fails here rather than in front of somebody.
  for (const st of ['SYNCED', 'JOINER', 'DONOR', 'OPEN', 'CLOSED',
                    'ONLINE', 'RECOVERING', 'BLOCKED', 'ERROR', 'OFFLINE',
                    'PRIMARY', 'SECONDARY', 'STARTUP2', 'ROLLBACK', 'ARBITER', 'REMOVED', 'ROUTING',
                    'STANDBY', 'PROMOTING',
                    'REPLICA', 'SYNCING', 'LOADING', 'CLUSTERDOWN',
                    'RUNNING', 'STARTING', 'DOWN', 'UNKNOWN']) {
    if (!STATE_TEXT[st]) throw new Error(`state ${st} has no explanation`)
    if (!SEV_FILL[STATE_SEV[st]]) throw new Error(`state ${st} has no fill`)
  }
  // CLUSTERDOWN is the one state in the vocabulary that means "healthy and answering
  // nothing", and it has to read as bad. A Valkey Cluster node in it is not the node that
  // failed — painting its lane anything but red is the specific way this page would mislead.
  if (STATE_SEV.CLUSTERDOWN !== 'bad') throw new Error('CLUSTERDOWN must read as bad')
  if (STATE_SEV.REPLICA !== 'ok') throw new Error('a Valkey replica answering reads must read as ok')
  for (const cls of Object.keys(logSummary.classes)) {
    if (!CLASS_LABEL[cls]) throw new Error(`class ${cls} has no label`)
  }
  if (logDur(0) !== '0s') throw new Error('logDur(0) should be 0s')
  return 'ok'
})

// A Valkey bundle renders the same three panels as every other engine's, and the two things
// worth asserting are the two that are new: the flavour badge beside the node chip, and a
// CLUSTERDOWN lane painted as the outage it is. A node chip with no badge would read as a
// standalone cache, which is the opposite of a cluster member whose cluster is down.
const logValkeySources = [
  { idx: 0, name: 'vkc1.log', node: 'vkc1', engine: 'valkey', flavour: 'valkeycluster', origin: 'node',
    bytes: 9000, lines: 27, records: 27, events: 21, firstTs: 1000, lastTs: 1058,
    counts: { ok: 6, warn: 9, bad: 4, info: 2 } },
  { idx: 1, name: 'vkc2.log', node: 'vkc2', engine: 'valkey', flavour: 'valkeycluster', origin: 'node',
    bytes: 26000, lines: 94, records: 94, events: 48, firstTs: 1000, lastTs: 1058,
    counts: { ok: 9, warn: 20, bad: 5, info: 14 } },
  { idx: 2, name: 'vkb.log', node: 'vkb', engine: 'valkey', flavour: 'valkeyrepl', origin: 'node',
    bytes: 30000, lines: 128, records: 128, events: 60, firstTs: 1000, lastTs: 1058,
    counts: { ok: 11, warn: 24, bad: 3, info: 22 } },
]
check('log summary: Valkey sources card names the member kind', () => {
  const html = renderToString(<LogSources
    bundle={{ ...logBundle, sources: logValkeySources }} id="log-vk" />)
  for (const want of ['Valkey Cluster member', 'Valkey replication', 'vkc1', 'vkb']) {
    if (!html.includes(want)) throw new Error(`the sources card does not mention ${want}`)
  }
  return html
})
check('log summary: Valkey swimlane with a CLUSTERDOWN stretch', () => {
  const phases = [
    { src: 0, from: 1000, to: 1020, state: 'PRIMARY', sev: 'ok' },
    { src: 0, from: 1020, to: 1045, state: 'CLUSTERDOWN', sev: 'bad' },
    { src: 0, from: 1045, to: 1058, state: 'PRIMARY', sev: 'ok' },
    { src: 1, from: 1000, to: 1020, state: 'REPLICA', sev: 'ok' },
    { src: 1, from: 1020, to: 1030, state: 'LOADING', sev: 'warn' },
    { src: 1, from: 1030, to: 1058, state: 'DOWN', sev: 'bad' },
    { src: 2, from: 1000, to: 1058, state: 'REPLICA', sev: 'ok' },
  ]
  return renderToString(<LogSwimlane
    timeline={{ fromTs: 1000, toTs: 1058, buckets: [], phases, matched: 0 }}
    sources={logValkeySources} first={1000} onSelect={noop} onPick={noop} />)
})
check('log summary: Valkey verdict', () => renderToString(<LogVerdict onGo={noop} findings={[
  { id: 'vk-cluster-down', sev: 'bad', title: 'The cluster refused every client for 24.6s',
    detail: 'from 23:08:48 for 24.6s, reported by vkc1, vkc3.', at: 1020, until: 1045, sources: [0, 1] },
  { id: 'vk-killed', sev: 'bad', title: 'A server was killed, not stopped',
    detail: 'vkb at 23:07:26 — systemd recorded the process being terminated by a signal.', at: 1030 },
  { id: 'vk-invisible', sev: 'info', title: 'Evictions, MISCONF refusals and failed logins are not in this log',
    detail: 'Three things a Valkey server does are entirely absent from its log.' },
]} />))

// ---- FTDC Summary: the charts and the advisor ----
//
// The fixture is the shape ftdcSummarise actually emits — one timestamp column and one
// array per series, which is how FTDC itself is laid out — so a change to that contract
// breaks here rather than in front of somebody holding a diagnostic.data directory.
const ftdcModel = {
  host: 'mongo03', version: '8.0.28-12', replSet: 'rs0',
  from: 1786730000, to: 1786730013, samples: 14, chunks: 3, metrics: 3954,
  ts: [1786730000, 1786730001, 1786730002, 1786730003],
  charts: [
    {
      id: 'memberState', group: 'Replication', title: 'Replica-set member state', unit: 'state',
      why: '1 PRIMARY · 2 SECONDARY · 9 ROLLBACK.',
      series: [
        { name: 'member 0', points: [1, 1, 2, 2] },
        { name: 'member 1 (this one)', points: [2, 2, 1, 1] },
      ],
      advice: { level: 'warn', headline: '2 member state change(s) in this window', detail: 'A failover.', action: 'Line it up against Log Summary.' },
    },
    {
      id: 'replLag', group: 'Replication', title: 'Replication lag', unit: 's', why: 'Not in the log at all.',
      series: [{ name: 'member 0', points: [0, 0, 61, 12] }],
      advice: { level: 'crit', headline: 'A member was 61.0s behind at its worst' },
    },
    {
      id: 'ops', group: 'Work', title: 'Operations', unit: 'ops/s', stack: true, why: 'The operation mix.',
      series: [{ name: 'insert', points: [1, 2, 3, 4] }, { name: 'query', points: [0, 1, 0, 1] }],
      advice: { level: 'info', headline: 'Peak roughly 5 operations/s' },
    },
  ],
  notes: ['1 chunk(s) would not decode and were skipped.'],
}

check('ftdc summary: page shell', () => renderToString(<FTDCSummary />))
// The upload box, pinned, because this is where the page was broken: an `accept` list can
// only ever be extensions, a metrics file's "extension" is its timestamp, and the filter
// therefore hid every file the page exists to read — leaving .tar.gz as the only upload
// that worked. One input takes files, the other takes the directory.
check('ftdc summary: the file picker filters nothing and offers a folder', () => {
  const html = renderToString(<FTDCSummary />)
  const inputs = html.match(/<input[^>]*type="file"[^>]*>/g) || []
  if (inputs.length !== 2) throw new Error(`want a file picker and a folder picker, got ${inputs.length}`)
  for (const i of inputs) {
    if (i.includes('accept=')) throw new Error(`a metrics.<timestamp> file cannot survive an accept list: ${i}`)
  }
  if (!inputs.some((i) => i.includes('webkitdirectory'))) {
    throw new Error('no directory picker — diagnostic.data is a folder')
  }
  if (!inputs.some((i) => i.includes('multiple') && !i.includes('webkitdirectory'))) {
    throw new Error('the file picker takes one file at a time; a directory means nothing one file at a time')
  }
  return html
})
check('ftdc summary: file summary', () => renderToString(<FtdcSummary model={ftdcModel} />))
check('ftdc summary: file summary with nothing', () => renderToString(<div><FtdcSummary model={null} /></div>))
for (const c of ftdcModel.charts) {
  check(`ftdc summary: chart ${c.id}`, () => renderToString(<FtdcChart chart={c} ts={ftdcModel.ts} />))
}
check('ftdc summary: chart with no advice', () =>
  renderToString(<FtdcChart chart={{ ...ftdcModel.charts[0], advice: null }} ts={ftdcModel.ts} />))
check('ftdc summary: chart with nothing', () => renderToString(<div><FtdcChart chart={null} ts={[]} /></div>))
check('ftdc summary: grouped chart list', () => renderToString(<FtdcCharts model={ftdcModel} />))
check('ftdc summary: grouped list with nothing', () => renderToString(<div><FtdcCharts model={{ charts: [] }} /></div>))
check('ftdc summary: a group heading is printed once per group', () => {
  const html = renderToString(<FtdcCharts model={ftdcModel} />)
  // Count the heading ELEMENTS, not the words: "Replication" also appears inside the
  // chart title "Replication lag", which is what made the first version of this check
  // fail against correct output.
  const heads = html.match(/<h2[^>]*>([^<]*)<\/h2>/g) || []
  if (heads.length !== 2) throw new Error(`want 2 headings for 3 charts in 2 groups, got ${heads.length}`)
  if (!heads[0].includes('Replication') || !heads[1].includes('Work')) {
    throw new Error(`headings are wrong or out of order: ${heads.join(' | ')}`)
  }
  return 'ok'
})
check('ftdc summary: findings strip', () => renderToString(<FtdcFindings model={ftdcModel} />))
check('ftdc summary: findings strip picks only warn and crit', () => {
  const html = renderToString(<FtdcFindings model={ftdcModel} />)
  // Thirty-odd charts is more than anybody reads in order, so the shortlist is the part of
  // the page that has to be right: an "ok" chart appearing here would send the reader to a
  // chart with nothing on it, and a crit missing from it is worse.
  if (!html.includes('Replication lag')) throw new Error('the crit chart is missing from the shortlist')
  if (!html.includes('Replica-set member state')) throw new Error('the warn chart is missing from the shortlist')
  if (html.includes('Operations')) throw new Error('an info chart should not be in the shortlist')
  // SSR splits adjacent text nodes with <!-- --> markers, so the count has to be read from
  // the stripped string rather than the raw one.
  const flat = html.replace(/<!--[^>]*-->/g, '')
  if (!flat.includes('2 of 3 charts')) throw new Error(`the count is wrong: ${flat.slice(0, 200)}`)
  return 'ok'
})
check('ftdc summary: findings strip says so when nothing is flagged', () => {
  const quiet = { ...ftdcModel, charts: [{ ...ftdcModel.charts[2] }] }
  const html = renderToString(<FtdcFindings model={quiet} />)
  if (!html.includes('crossed a threshold')) throw new Error('a quiet capture should say so rather than render empty')
  return 'ok'
})

for (const level of ['ok', 'warn', 'crit', 'info', 'banana', undefined]) {
  check(`ftdc summary: advice level ${level}`, () =>
    renderToString(<FtdcAdvice a={{ level, headline: 'h', detail: 'd', action: 'a' }} />))
}
// The configuration block is the one part of the page that tells somebody to change a
// server setting, so an unrendered field there is a recommendation nobody acts on.
// The variables block is the only part of this page that tells somebody to change a
// server setting, and the Cost line is the half that must never be dropped: a page that
// recommends sync_binlog=0 without saying what is lost is giving somebody else's benchmark.
// ---- Stalk Summary: the Status tab (every variable of every sample) ----
const statusTable = {
  t: [100, 101, 102, 103, 104, 105],
  void: [3],
  vars: [
    { n: 'Questions', c: 'rate', v: [10, 80, 150, 20, 90, 160] },
    { n: 'Threads_running', c: 'level', v: [2, 3, 9, 2, null, 2] },
    { n: 'Max_used_connections', c: 'peak', k: 31 },
    { n: 'Com_alter_table', c: 'mark', v: [0, 0, 1, 1, 1, 1] },
    { n: 'wsrep_local_state_comment', c: 'state', s: [[0, 1, 'Synced'], [2, 3, 'Donor/Desynced'], [4, 5, 'Synced']] },
    { n: 'Ssl_cipher', c: 'none', s: [[0, 5, '']] },
    { n: 'Rocksdb_bytes_read', c: 'rate', u: true, v: [1, 2, 3, 4, 5, 6] },
  ],
}
check('stalk summary: status tab lists every variable that moved', () => {
  const html = renderToString(<StatusTab table={statusTable} />)
  for (const want of ['Questions', 'Threads_running', 'Com_alter_table', 'wsrep_local_state_comment', 'Synced → Donor/Desynced → Synced', 'Rocksdb_bytes_read', '7 variables × 6 samples', '1 not in the catalogue'])
    if (!html.includes(want)) throw new Error('missing ' + want)
  if (html.includes('Max_used_connections')) throw new Error('a variable that did not move is listed under Moved')
  return 'ok'
})
check('stalk summary: status tab with a baseline and a focus from the evidence', () =>
  renderToString(<StatusTab table={statusTable} baseline={statusTable} focus={{ vars: ['Questions'], t: 102 }} />))
check('stalk summary: status tab without a status file', () => {
  if (!renderToString(<StatusTab table={null} />).includes('no per-second status file')) throw new Error('no explanation')
  return 'ok'
})

check('stalk summary: configuration advice renders every field, cost included', () => {
  const config = [
    { level: 'crit', variable: 'innodb_buffer_pool_size', current: '128 MiB',
      suggest: '16 GiB to start', why: '29.4 GiB of RAM and InnoDB is allowed 128 MiB of it.',
      effect: '119 TPS became 792 TPS.' },
    { level: 'info', variable: 'sync_binlog, innodb_flush_log_at_trx_commit', current: '1, 1',
      suggest: '0 and 2 if this data can be rebuilt', why: '607 fsyncs/s.',
      risk: 'A power cut loses up to a second of committed transactions.' },
    { level: 'ok', variable: 'innodb_buffer_pool_size', suggest: 'leave it', why: 'The working set fits.' },
  ]
  const html = renderToString(<StalkConfig config={config} />)
  for (const want of ['innodb_buffer_pool_size', '128 MiB', '16 GiB to start', 'Cost:', 'power cut', '792 TPS']) {
    if (!html.includes(want)) throw new Error(`configuration advice dropped ${want}`)
  }
  const flat = html.replace(/<!--[^>]*-->/g, '')
  if (!flat.includes('2 variables worth changing')) throw new Error(`the count includes the keeps: ${flat.slice(0, 300)}`)
  return 'ok'
})
check('stalk summary: configuration advice stays quiet with nothing to say', () => {
  if (renderToString(<StalkConfig config={[]} />) !== '') throw new Error('an empty configuration block should render nothing')
  if (renderToString(<StalkConfig config={undefined} />) !== '') throw new Error('a capture with no config block should render nothing')
  return 'ok'
})
check('ftdc summary: configuration advice renders every field', () => {
  const model = { config: [
    { level: 'crit', setting: 'storage.wiredTiger.engineConfig.cacheSizeGB', current: 'unset — mongod derived 14.2 GiB',
      suggest: 'pin it, across every mongod on this host', why: 'The host had 473 MiB available.', effect: '111 TPS became 637 TPS.' },
    { level: 'ok', setting: 'storageEngineConcurrentReadTransactions', suggest: 'leave them alone', why: 'Tickets ran out with no wait behind them.' },
  ] }
  const html = renderToString(<FtdcConfig model={model} />)
  for (const want of ['cacheSizeGB', 'unset', 'pin it', '473 MiB', '637 TPS', 'leave them alone']) {
    if (!html.includes(want)) throw new Error(`configuration advice dropped ${want}`)
  }
  // "Keep this as it is" is an answer, not a defect, and must not be counted as a change.
  const flat = html.replace(/<!--[^>]*-->/g, '')
  if (!flat.includes('1 setting worth changing')) throw new Error(`the count includes the keeps: ${flat.slice(0, 300)}`)
  if (!html.includes('KEEP') && !html.includes('keep')) throw new Error('an ok recommendation should read as keep, not as a change')
  return 'ok'
})
check('ftdc summary: configuration advice stays quiet when there is nothing to change', () => {
  if (renderToString(<FtdcConfig model={{ config: [] }} />) !== '') throw new Error('an empty configuration block should render nothing at all')
  const html = renderToString(<FtdcConfig model={{ config: [{ level: 'ok', setting: 'x', why: 'y' }] }} />)
  if (!html.includes('Nothing here needs changing')) throw new Error('all-keep should say so')
  return 'ok'
})
check('ftdc summary: every advice level is styled', () => {
  for (const lvl of ['ok', 'warn', 'crit', 'info']) {
    if (!ADVICE_TEXT[lvl] || !ADVICE_FILL[lvl] || !ADVICE_TONE[lvl]) throw new Error(`advice ${lvl} unstyled`)
  }
  // The shaping helpers are the join between the backend's column layout and TimeChart's
  // row layout, and getting it wrong draws a chart that is silently all zeroes.
  const pts = chartPoints(ftdcModel.ts, ftdcModel.charts[0].series)
  if (pts.length !== 4) throw new Error(`want 4 points, got ${pts.length}`)
  if (pts[2].v.s0 !== 2 || pts[2].v.s1 !== 1) throw new Error('series values did not line up with their samples')
  const ln = chartLines(ftdcModel.charts[0].series)
  if (ln.length !== 2 || ln[0].key !== 's0') throw new Error('lines do not match series')
  if (chartPoints([], []).length !== 0) throw new Error('empty input should give no points')
  if (fmtSpan(0, 120) !== '2.0 min') throw new Error(`fmtSpan: ${fmtSpan(0, 120)}`)
  if (fmtNum(1500) !== '1.5k') throw new Error(`fmtNum: ${fmtNum(1500)}`)
  return 'ok'
})


// Every state the backend can put in a lane has to have a colour and a sentence here, or a
// PostgreSQL cluster renders lanes the legend cannot explain. This is the check that the
// two halves have not drifted: the list is the states the Go side emits.
check('log summary: every state the backend emits is styled and explained', () => {
  const emitted = [
    // Galera
    'SYNCED', 'JOINED', 'JOINER', 'DONOR', 'PRIMARY-COMP', 'OPEN', 'CLOSED',
    // Group Replication
    'ONLINE', 'RECOVERING', 'BLOCKED', 'ERROR', 'OFFLINE',
    // MongoDB
    'PRIMARY', 'SECONDARY', 'STARTUP2', 'ROLLBACK', 'ARBITER', 'REMOVED', 'ROUTING',
    // PostgreSQL
    'STANDBY', 'PROMOTING',
    // neither
    'RUNNING', 'STARTING', 'DOWN', 'UNKNOWN',
  ]
  for (const st of emitted) {
    if (!STATE_TEXT[st]) throw new Error(`state ${st} has no explanation`)
    if (!STATE_SEV[st]) throw new Error(`state ${st} has no severity`)
  }
  // PRIMARY is shared by MongoDB and PostgreSQL and must not carry Galera's meaning: a
  // Galera primary COMPONENT is a different idea with its own spelling.
  if (STATE_TEXT.PRIMARY.includes('component')) {
    throw new Error("PRIMARY still explains Galera's primary component")
  }
  if (STATE_SEV.PRIMARY !== 'ok') throw new Error('PRIMARY should read as serving')
  return 'ok'
})

check('log summary: each member kind is named beside its node', () => {
  for (const f of ['galera', 'grouprepl', 'mongors', 'mongos', 'pgstream', 'patroni']) {
    if (!FLAVOUR_LABEL[f]) throw new Error(`flavour ${f} has no label`)
  }
  // A plain server gets no badge — the engine name already said it.
  if (FLAVOUR_LABEL.postgres || FLAVOUR_LABEL.mongodb) {
    throw new Error('a standalone server should not be badged')
  }
  return 'ok'
})

// ---------------------------------------------------------------- Kubernetes States
//
// The page draws whatever the model says, so the checks worth having are about the model:
// what counts as a change, what happens to an object that disappears, and that a card
// renders in every tone including the one the server never sends (a tombstone).

const ksSample = (objects, capturedAt = '2026-09-12T10:00:00Z') => ({ objects, capturedAt })
const ksPod = (name, tone, props, extra = {}) => ({
  uid: `u-${name}`, kind: 'Pod', namespace: 'pg', name, tone, summary: `${tone} pod`,
  props, ...extra,
})

check('k8s states: a first sample is all new', () => {
  const m = mergeStates(emptyModel(), ksSample([ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }])]), 1000)
  if (m.objects.length !== 1) throw new Error('object lost')
  if (!isFresh(m.objects[0], 1000)) throw new Error('a new object should arrive lit')
  if (Object.keys(m.objects[0].changed).length !== 0) throw new Error('nothing changed yet — there was nothing to change from')
  return 'ok'
})

check('k8s states: a changed property remembers what it changed from', () => {
  const first = mergeStates(emptyModel(), ksSample([ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }])]), 1000)
  const second = mergeStates(first, ksSample([ksPod('db-0', 'warn', [{ key: 'Ready', value: '2/3' }])]), 2000)
  const o = second.objects[0]
  if (!isHighlighted(o, 'Ready', 2000)) throw new Error('the changed row is not lit')
  if (changeNote(o, 'Ready', 2000) !== 'was 3/3') throw new Error(`note = ${changeNote(o, 'Ready', 2000)}`)
  if (o.firstSeen !== 1000) throw new Error('firstSeen must survive a sample')
  if (o.toneChangedAt !== 2000) throw new Error('a tone change is worth its own timestamp')
  // And it fades on its own, without another sample.
  if (isHighlighted(o, 'Ready', 2000 + HIGHLIGHT_MS + 1)) throw new Error('the highlight never faded')
  return 'ok'
})

check('k8s states: an unchanged property is not lit', () => {
  const p = [{ key: 'Ready', value: '3/3' }]
  const first = mergeStates(emptyModel(), ksSample([ksPod('db-0', 'ok', p)]), 1000)
  const second = mergeStates(first, ksSample([ksPod('db-0', 'ok', p)]), 2000)
  if (isHighlighted(second.objects[0], 'Ready', 2000)) throw new Error('nothing changed, nothing should be lit')
  return 'ok'
})

check('k8s states: a deleted object is kept until dismissed', () => {
  const first = mergeStates(emptyModel(), ksSample([
    ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }]),
    ksPod('db-1', 'bad', [{ key: 'Phase', value: 'Failed', tone: 'bad' }]),
  ]), 1000)
  const second = mergeStates(first, ksSample([ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }])]), 2000)
  if (second.objects.length !== 2) throw new Error('the deleted object was dropped')
  const gone = second.objects.find((o) => o.name === 'db-1')
  if (!gone.gone || toneOf(gone) !== 'gone') throw new Error('a deleted object must be marked, not merely kept')
  // It survives further samples that still do not mention it.
  const third = mergeStates(second, ksSample([ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }])]), 3000)
  if (third.objects.length !== 2 || third.objects.find((o) => o.name === 'db-1').gone !== 2000) {
    throw new Error('the tombstone must keep its original time of death')
  }
  const after = dismissGone(third, gone.key)
  if (after.objects.length !== 1) throw new Error('dismiss did not remove the tombstone')
  // A live object cannot be dismissed — the canvas would then disagree with the cluster.
  if (dismissGone(after, after.objects[0].key).objects.length !== 1) throw new Error('a live object was dismissed')
  if (dismissAllGone(third).objects.length !== 1) throw new Error('dismissAllGone')
  return 'ok'
})

check('k8s states: filters, grouping and counts', () => {
  const objs = mergeStates(emptyModel(), ksSample([
    ksPod('db-0', 'ok', [{ key: 'Ready', value: '3/3' }]),
    ksPod('db-1', 'bad', [{ key: 'Phase', value: 'Failed', tone: 'bad' }]),
    { uid: 'u-svc', kind: 'Service', namespace: 'kube-system', name: 'kube-dns', tone: 'ok', summary: 'ClusterIP', props: [] },
  ]), 1000).objects
  if (filterStates(objs, { namespace: 'pg' }).length !== 2) throw new Error('namespace filter')
  // Kind visibility is an EXCLUDE set: everything is on the board and the noisy kinds are
  // folded away, rather than an include set that decides what you are allowed to see.
  if (filterStates(objs, { hidden: new Set(['Pod']) }).length !== 1) throw new Error('kind filter')
  if (filterStates(objs, { hidden: new Set() }).length !== 3) throw new Error('an empty hidden set hides nothing')
  if (filterStates(objs, { query: 'failed' }).length !== 1) throw new Error('a query should search property values')
  if (filterStates(objs, { problems: true }).length !== 1) throw new Error('problems filter')
  const cols = groupByKind(objs)
  if (cols.length !== 2 || cols[0].kind !== 'Pod' || cols[0].objects.length !== 2) throw new Error('grouping')
  const counts = countTones(objs)
  if (counts.ok !== 2 || counts.bad !== 1) throw new Error(`counts = ${JSON.stringify(counts)}`)
  return 'ok'
})

check('k8s states: a tombstone survives the problems filter', () => {
  const first = mergeStates(emptyModel(), ksSample([ksPod('db-1', 'ok', [])]), 1000)
  const second = mergeStates(first, ksSample([]), 2000)
  if (filterStates(second.objects, { problems: true }).length !== 1) {
    throw new Error('filtering for trouble must not hide the object that disappeared')
  }
  return 'ok'
})

check('k8s states: a card shows the bad rows first and counts the rest', () => {
  const obj = mergeStates(emptyModel(), ksSample([ksPod('db-1', 'bad', [
    { key: 'Phase', value: 'Running' },
    { key: 'Node', value: 'k3d-server-0' },
    { key: 'Pod IP', value: '10.42.0.9' },
    { key: 'Restarts', value: '12', tone: 'warn' },
    { key: 'database', value: 'CrashLoopBackOff', tone: 'bad' },
  ])]), 1000).objects[0]
  const shown = visibleProps(obj)
  if (shown[0].key !== 'database' || shown[1].key !== 'Restarts') {
    throw new Error(`the coloured rows must lead: ${shown.map((p) => p.key).join(',')}`)
  }
  const html = renderToString(<StateCard obj={obj} now={1000} selected={false} pinned={false}
    onOpen={noop} onPin={noop} onDismiss={noop} />)
  if (!html.includes('CrashLoopBackOff')) throw new Error('the reason is missing from the card')
  if (!html.includes('+1 more')) throw new Error('the hidden rows are not counted')
  return html
})

check('k8s states: a card renders in every tone, tombstone included', () => {
  for (const tone of ['ok', 'warn', 'bad', 'done']) {
    const obj = mergeStates(emptyModel(), ksSample([ksPod(`p-${tone}`, tone, [{ key: 'Phase', value: tone, tone }])]), 1000).objects[0]
    renderToString(<StateCard obj={obj} now={1000} selected onOpen={noop} onPin={noop} onDismiss={noop} />)
  }
  const first = mergeStates(emptyModel(), ksSample([ksPod('p-gone', 'ok', [])]), 1000)
  const dead = mergeStates(first, ksSample([]), 2000).objects[0]
  const html = renderToString(<StateCard obj={dead} now={2000} pinned onOpen={noop} onPin={noop} onDismiss={noop} />)
  if (!html.includes('deleted')) throw new Error('a tombstone should say so')
  return html
})

check('k8s states: the pane shows every row and its warnings', () => {
  const obj = mergeStates(emptyModel(), ksSample([ksPod('db-1', 'bad', [
    { key: 'Phase', value: 'Running' },
    { key: 'database', value: 'CrashLoopBackOff', tone: 'bad' },
  ], { owner: 'StatefulSet/db', events: [{ reason: 'BackOff', message: 'Back-off restarting failed container', count: 9 }] })]), 1000).objects[0]
  const html = renderToString(<StatePane obj={obj} view="state" now={1000} pinned
    onView={noop} onPin={noop} onDismiss={noop} onClose={noop} />)
  for (const want of ['StatefulSet/db', 'BackOff', 'Back-off restarting failed container', '×9']) {
    if (!html.includes(want)) throw new Error(`pane is missing ${want}`)
  }
  // Only a pod has logs, and only a recording has history.
  if (viewsFor(obj, { time: false }).some((v) => v.id === 'history')) throw new Error('a capture offered a history')
  if (viewsFor(obj).map((v) => v.id).join(',') !== 'why,state,logs,yaml,history,related') throw new Error('pod views')
  if (viewsFor({ kind: 'Service' }).map((v) => v.id).join(',') !== 'why,state,yaml,history,related') throw new Error('non-pod views')
  return html
})

check('k8s states: the pane of nothing renders nothing rather than throwing', () => {
  const html = renderToString(<div>{StatePane({ obj: null })}</div>)
  return html || 'ok'
})

check('k8s states: a log pane opens on the container that is unhealthy', () => {
  const containers = [
    { name: 'pgbouncer', tone: 'ok' },
    { name: 'database', tone: 'bad', restarts: 12 },
    { name: 'init-db', init: true, tone: 'done' },
  ]
  if (defaultContainer(containers) !== 'database') {
    throw new Error(`opened on ${defaultContainer(containers)} — the broken one is the one to read`)
  }
  if (sortContainers(containers)[0].name !== 'database') throw new Error('picker order')
  // All healthy: the first real container, never an init one that has already finished.
  const healthy = [{ name: 'init-db', init: true, tone: 'done' }, { name: 'database', tone: 'ok' }, { name: 'logs', tone: 'ok' }]
  if (defaultContainer(healthy) !== 'database') throw new Error(`healthy pod opened on ${defaultContainer(healthy)}`)
  // A single-container pod reports none: '' lets kubectl pick, which is the right answer.
  if (defaultContainer([]) !== '') throw new Error('a pod with no container list')
  return 'ok'
})

check('k8s states: log and YAML panes render before their first read', () => {
  const obj = mergeStates(emptyModel(), ksSample([ksPod('db-1', 'bad', [], {
    containers: [{ name: 'database', tone: 'bad', restarts: 3 }, { name: 'logs', tone: 'ok' }],
  })]), 1000).objects[0]
  // api is null: SSR runs no effects, so this is the shape of the pane before any fetch.
  const log = renderToString(<StatePane obj={obj} view="logs" now={1000} api={null} tick={0}
    onView={noop} onPin={noop} onDismiss={noop} />)
  if (!log.includes('database')) throw new Error('the container picker is missing')
  if (!log.includes('previous')) throw new Error('a restarted container must offer --previous')
  const yaml = renderToString(<StatePane obj={obj} view="yaml" now={1000} api={null} tick={0}
    onView={noop} onPin={noop} onDismiss={noop} />)
  if (!yaml.includes('read-only')) throw new Error('the YAML pane must say it does not write')
  // A container that has never restarted has no previous log to offer.
  const steady = mergeStates(emptyModel(), ksSample([ksPod('db-2', 'ok', [], {
    containers: [{ name: 'database', tone: 'ok' }],
  })]), 1000).objects[0]
  if (renderToString(<K8sLogPane obj={steady} api={null} tick={0} />).includes('previous')) {
    throw new Error('--previous offered on a container that never restarted')
  }
  renderToString(<YamlBody obj={steady} api={null} tick={0} />)
  renderToString(<StateBody obj={steady} now={1000} />)
  return log
})

check('k8s states: a log pane on a capture asks for a file, not a container', () => {
  const obj = mergeStates(emptyModel(), ksSample([ksPod('cluster1-pxc-0', 'bad', [], {
    containers: [{ name: 'pxc', tone: 'bad', restarts: 9 }, { name: 'logs', tone: 'ok' }],
  })]), 1000).objects[0]
  // Live: the pane opens on the container worth reading. A capture has no containers, so it
  // opens on nothing and lets the reply name one of the files the collector kept — asking for
  // 'pxc' instead was answered with "no such file in this capture", and logs.txt, summary.txt
  // and var/lib/mysql/mysqld-error.log stayed invisible.
  if (defaultLogTarget(obj, false) !== 'pxc') throw new Error(`live opened on ${defaultLogTarget(obj, false)}`)
  if (defaultLogTarget(obj, true) !== '') throw new Error('a capture was asked for a container name')
  // And the controls that only mean something against a running container are gone with it.
  const archive = { archive: true, stateLogs: async () => ({}) }
  const html = renderToString(<K8sLogPane obj={obj} api={archive} tick={0} />)
  for (const gone of ['previous', 'follow', '200 lines']) {
    if (html.includes(gone)) throw new Error(`a capture offered ${gone}, which only a running container has`)
  }
  if (!renderToString(<K8sLogPane obj={obj} api={null} tick={0} />).includes('previous')) {
    throw new Error('the live pane lost --previous')
  }
  return html
})

check('k8s states: pins are panes, not objects', () => {
  const a = { key: 'u1', view: 'state' }
  const aLogs = { key: 'u1', view: 'logs' }
  const b = { key: 'u2', view: 'logs' }
  if (paneId(a) === paneId(aLogs)) throw new Error('two views of one object are two panes')
  if (!samePane(a, { key: 'u1', view: 'state' }) || samePane(a, aLogs)) throw new Error('samePane')
  // Switching a pinned pane's view moves it in place — it neither unpins nor clones.
  let pins = [a, b]
  pins = movePaneView(pins, a, aLogs)
  if (pins.length !== 2 || paneId(pins[0]) !== paneId(aLogs)) throw new Error(`moved to ${JSON.stringify(pins)}`)
  // Switching onto a view that is already pinned collapses the two rather than duplicating.
  pins = movePaneView([aLogs, b], b, aLogs)
  if (pins.length !== 1) throw new Error('a duplicate pin was created')
  // A pane that is not pinned is not added by switching its view.
  if (movePaneView([b], a, aLogs).length !== 1) throw new Error('switching an unpinned pane pinned it')
  return 'ok'
})

check('k8s states: legend and helpers', () => {
  if (targetKey({ stackId: 8, frameId: 'f1' }) !== '8/f1') throw new Error('targetKey')
  if (parseTargetKey('8/f1').stackId !== 8) throw new Error('parseTargetKey')
  if (parseTargetKey('nonsense') !== null) throw new Error('a malformed key must not resolve')
  renderToString(<PropRow obj={{ changed: {} }} prop={{ key: 'Ready', value: '3/3', tone: 'warn' }} now={0} wide />)
  // The end of a name tells its pods apart, so a card cuts before it.
  if (!renderToString(<CardName name="cluster1-haproxy-7c9d8f6b5-x2k9q" />).includes('>-x2k9q<')) throw new Error('the end of a long name can be cut')
  return 'ok'
})

check('k8s states: the noisy kinds start folded, and stay where you put them', () => {
  // A real capture has 468 ClusterRoles and two StatefulSets. Everything is on the board;
  // what differs is what is in front of you when it opens.
  const first = hiddenByDefault(['Pod', 'StatefulSet', 'ClusterRole', 'ConfigMap', 'PerconaXtraDBCluster'])
  if (!first.hidden.has('ClusterRole') || !first.hidden.has('ConfigMap')) throw new Error('RBAC and config should start folded')
  if (first.hidden.has('Pod') || first.hidden.has('PerconaXtraDBCluster')) throw new Error('a database person came to look at these')
  // Turning one on and reloading the same source must not turn it off again.
  const shown = new Set(first.hidden); shown.delete('ClusterRole')
  const again = hiddenByDefault(['Pod', 'ClusterRole', 'ConfigMap'], first.seen, shown)
  if (again.hidden.has('ClusterRole')) throw new Error('a kind you turned on was folded again')
  // A kind that turns up later still arrives folded.
  const later = hiddenByDefault(['Pod', 'Secret'], first.seen, shown)
  if (!later.hidden.has('Secret')) throw new Error('a newly seen noisy kind should arrive folded')
  const counts = countKinds([{ kind: 'Pod' }, { kind: 'Pod' }, { kind: 'Secret' }])
  if (counts.get('Pod') !== 2 || counts.get('Secret') !== 1) throw new Error('chip counts')
  return 'ok'
})

check('k8s states: the capture file browser lists what the collector kept', () => {
  const html = renderToString(<CaptureFiles source={{ kind: 'dump', id: '2' }} onClose={noop} />)
  if (!html.includes('Capture files')) throw new Error('no header')
  if (stSizeLabel(0) !== '0 B' || stSizeLabel(900) !== '900 B' || stSizeLabel(68273) !== '67 KiB'
      || stSizeLabel(5 << 20) !== '5.0 MiB') {
    throw new Error(`sizeLabel: ${stSizeLabel(68273)}`)
  }
  return html
})

check('k8s states: three sources, one identifier', () => {
  const live = parseSourceId(sourceId(SOURCE_LIVE, '8/frame-x'))
  if (!live || live.stackId !== 8 || live.frameId !== 'frame-x') throw new Error(`live = ${JSON.stringify(live)}`)
  if (!isLive(live)) throw new Error('a live source must be polled')
  const dump = parseSourceId(sourceId('dump', 12))
  if (dump.kind !== 'dump' || dump.id !== '12') throw new Error(`dump = ${JSON.stringify(dump)}`)
  if (isLive(dump)) throw new Error('a capture is one instant — polling it reads the same file forever')
  // An upload token is opaque and may contain anything a hex token contains.
  if (parseSourceId('upload:abc123').id !== 'abc123') throw new Error('upload')
  for (const bad of ['', 'live:', 'nonsense', 'live:8', 'other:1']) {
    if (parseSourceId(bad) !== null) throw new Error(`${bad} resolved`)
  }
  return 'ok'
})

check('k8s states: a log pane from a capture offers files, not containers', () => {
  const obj = mergeStates(emptyModel(), ksSample([ksPod('db-1', 'bad', [], {
    containers: [{ name: 'pxc', tone: 'bad', restarts: 9 }],
  })]), 1000).objects[0]
  // The server says "this is an archive" by returning `files`; SSR runs no effects, so this
  // renders the pre-read shape and the archive shape is checked through the model instead.
  const html = renderToString(<StatePane obj={obj} view="logs" now={1000} api={null} tick={0}
    onView={noop} onPin={noop} onDismiss={noop} />)
  if (!html.includes('pxc')) throw new Error('the live picker lost its container')
  return html
})

// ---- time: the recorder, the changes, replay, history, comparing (smoke/k8s-time.jsx)
k8sTimeChecks(check)

check('K8sStates page (before the first sample)', () => renderToString(<K8sStates />))

// ---- Kubernetes States: quantities and nodes (NodesView, FitTable, Bars, Sparkline)
const ksGi = 1024 ** 3
const ksNodesBoard = {
  metricsAt: '2026-12-22T23:27:50Z',
  objects: [
    { uid: 'n-a', kind: 'Node', name: 'k3d-lab-cluster-agent-0', tone: 'warn' }, { uid: 'n-b', kind: 'Node', name: 'k3d-lab-cluster-agent-1', tone: 'ok' },
    ksPod('pxc-0', 'ok', []), ksPod('pxc-1', 'warn', []), ksPod('coredns', 'ok', []),
    { uid: 'c-1', kind: 'PersistentVolumeClaim', namespace: 'pg', name: 'datadir-pxc-1', tone: 'ok' },
  ],
  roles: { 'u-pxc-0': { role: 'primary', writer: true, text: 'writes' } },
  nodes: [
    { uid: 'n-a', name: 'k3d-lab-cluster-agent-0', short: 'agent-0', state: 'Cordoned', ready: true, cordoned: true, since: '2026-12-22T23:26:40Z', machine: true,
      allocatable: { cpu: 4000, mem: 8 * ksGi, pods: 110 }, requested: { cpu: 100, mem: ksGi, vol: 5 * ksGi }, used: { cpu: 200, mem: 2 * ksGi, volUsed: 60 * ksGi, volCap: 100 * ksGi }, pods: [], holds: ['c-1'] },
    { uid: 'n-b', name: 'k3d-lab-cluster-agent-1', short: 'agent-1', state: 'Ready', ready: true, machine: true, roles: ['control-plane'],
      allocatable: { cpu: 4000, mem: 8 * ksGi, pods: 110 }, requested: { cpu: 700, mem: 2 * ksGi }, used: { cpu: 900, mem: 7.5 * ksGi },
      pods: [{ uid: 'u-pxc-0', usage: { mem: 1.8 * ksGi, memReq: ksGi, memLimit: 2 * ksGi, cpu: 600 } }, { uid: 'u-coredns', system: true, usage: { mem: 2 ** 24 } }] },
    { uid: 'unplaced', name: 'Not placed', unplaced: true, state: '1 pod', since: '2026-12-22T23:27:10Z', requested: { mem: 2 * ksGi }, pods: [{ uid: 'u-pxc-1', why: 'volume on agent-0', usage: { memReq: 2 * ksGi, memLimit: 2 * ksGi } }] },
  ],
  risks: [{ kind: 'writes', text: 'Losing k3d-lab-cluster-agent-1 now stops writes to pxc', detail: '2 of 3 members are ready.', uids: ['u-pxc-0'] }],
  volumes: [
    { uid: 'c-1', name: 'datadir-pxc-1', namespace: 'pg', node: 'k3d-lab-cluster-agent-0', tied: true, class: 'local-path', size: 5 * ksGi, note: 'not mounted' },
    { uid: 'c-0', name: 'datadir-pxc-0', namespace: 'pg', node: 'k3d-lab-cluster-agent-1', tied: true, class: 'local-path', size: 5 * ksGi, used: 60 * ksGi, cap: 100 * ksGi, shared: true },
  ],
}
const ksFit = {
  uid: 'u-pxc-1', pod: 'pxc-1', namespace: 'pg', lead: 'No node passes every test.',
  nodes: [['agent-0', false, 'cordoned', true, 'yes'], ['agent-1', true, 'yes', false, 'volume is on agent-0']].map(([short, ok, text, vol, vtext]) => ({
    uid: short, node: `k3d-lab-cluster-${short}`, short, fits: false, tests: [
      { key: 'schedulable', label: 'Takes pods', ok, text }, { key: 'memory', label: 'Memory', ok: true, text: 'asks 2 Gi, 6 Gi free' },
      { key: 'volume', label: 'Volume is here', ok: vol, text: vtext }, { key: 'taints', label: 'Taints', ok: true, text: 'none in the way' }],
  })),
  fixes: ['k3d-lab-cluster-agent-0 is uncordoned'],
  scheduler: { message: '0/2 nodes are available: 2 Insufficient cpu.', at: '2026-12-22T23:27:10Z', agrees: false, text: "The scheduler's last message says something else." },
}

check('k8s states: figures are printed as a manifest writes them', () => {
  const got = [memText(0), memText(20 * 2 ** 20), memText(1.7 * ksGi), memText(900 * ksGi), cpuText(50), cpuText(4), cpuText(600), cpuText(9000), ofText(ksGi, 2 * ksGi, memText), ofText(2 ** 20, ksGi, memText)]
  const want = ['0 B', '20 Mi', '1.7 Gi', '900 Gi', '0.05 CPU', '0.004 CPU', '0.6 CPU', '9 CPU', '1 of 2 Gi', '1 Mi of 1 Gi']
  if (got.join('|') !== want.join('|')) throw new Error(got.join('|'))
  return 'ok'
})

check('k8s states: a bar is amber at 85 % of a limit and absent without a measurement', () => {
  if (renderToString(<UsageBars usage={undefined} />) !== '' || renderToString(<UsageBars usage={{ memReq: 5, memLimit: 9 }} compact />) !== '') throw new Error('nothing measured must draw nothing')
  const near = renderToString(<UsageBars usage={{ mem: 86, memLimit: 100 }} compact />)
  const fine = renderToString(<UsageBars usage={{ mem: 84, memLimit: 100 }} compact />)
  if (!near.includes('bg-warning') || fine.includes('bg-warning')) throw new Error('the 85 % line')
  // One container without a limit leaves the pod without one; the limited container still can be killed.
  const rows = usageRows({ mem: 200, cont: 'pxc', contMem: 95, contMemLimit: 100 })
  if (rows[0].cont !== 'pxc' || !rows[0].near || !rows[0].note.includes('Container pxc is at 95 %')) throw new Error(JSON.stringify(rows))
  if (!renderToString(<UsageBars usage={{ mem: 200, cpu: 5 }} />).includes('no limit')) throw new Error('no limit must be said')
  if (!renderToString(<UsageBars usage={{ volUsed: 60, volCap: 100, volShared: true }} />).includes('Disk')) throw new Error('a shared disk is not a volume')
  return near
})

check('k8s states: the nodes view shows columns, what waits, risks and volumes', () => {
  const html = renderToString(<NodesView ctx={{ board: ksNodesBoard, sel: null, live: true, select: noop }} />)
  for (const want of ['agent-0', 'Cordoned', 'Not placed', 'volume on agent-0', '1 system pod', '1 pod has no node.', 'agent-0 is cordoned and takes no new pods.', 'share one machine',
    'What this layout risks', 'stops writes to pxc', 'datadir-pxc-1', 'not mounted', 'how full that disk is', 'writes', 'Trying it on every node']) {
    if (!html.replace(/<!-- -->/g, '').includes(want)) throw new Error(`missing: ${want}`)
  }
  if (html.includes('>coredns<')) throw new Error('system pods are folded')
  const filtered = renderToString(<NodesView ctx={{ board: ksNodesBoard, query: 'pxc-1', shown: [{ uid: 'u-pxc-1' }], select: noop }} />)
  if (!filtered.includes('2 pods do not match the filter.')) throw new Error('the filter')
  return html
})

check('k8s states: the nodes view stands without anything', () => {
  for (const ctx of [undefined, {}, { board: null }, { board: { nodes: null } }, { board: { nodes: [{ uid: 'x', name: 'x' }] } }]) renderToString(<NodesView ctx={ctx} />)
  if (!metricsLine({}, false).includes('No use was measured')) throw new Error('a capture says it has no measurements')
  if (metricsLine({ metricsNote: 'N.' }, true) !== 'N.') throw new Error('the reason is said once')
  if (headline([{ uid: 'a', name: 'a', ready: true }]).lead !== 'Every pod has a node.') throw new Error('headline')
  return 'ok'
})

check('k8s states: node and pod bars follow the measure', () => {
  const [a, b, un] = ksNodesBoard.nodes
  if (nodeBar(b, 'mem', 'used').figure !== '7.5 of 8 Gi' || !nodeBar(b, 'mem', 'used').near) throw new Error('memory in use')
  if (nodeBar(b, 'mem', 'asked').figure !== '2 of 8 Gi') throw new Error('memory asked for')
  if (nodeBar(b, 'cpu', 'used').figure !== '0.9 of 4 CPU') throw new Error('CPU')
  if (nodeBar(a, 'vol', 'used').figure !== '60 of 100 Gi') throw new Error('disk')
  if (nodeBar(un, 'mem', 'used').legend !== 'asking for 2 Gi in all') throw new Error('not placed')
  if (podBar(un.pods[0].usage, 'mem', 'used', null).figure !== 'asks 2 Gi') throw new Error('a waiting pod asks')
  if (podBar(b.pods[0].usage, 'mem', 'used', b).figure !== '1.8 of 2 Gi') throw new Error('a pod against its limit')
  if (podBar(b.pods[0].usage, 'cpu', 'used', b).full !== 4000) throw new Error('no limit: out of the node')
  return 'ok'
})

check('k8s states: the fit table says which test fails, the way out and the disagreement', () => {
  const html = renderToString(<FitTable fit={ksFit} />).replace(/<!-- -->/g, '')
  for (const want of ['Could pxc-1 run here?', 'cordoned', 'volume is on agent-0', 'It would start if', 'agent-0 is uncordoned.', 'says something else', 'Insufficient cpu', 'Every node also passes: taints.']) {
    if (!html.includes(want)) throw new Error(`missing: ${want}`)
  }
  renderToString(<FitTable ctx={{}} uid="x" />)
  renderToString(<FitTable fit={{ pod: 'p', nodes: null }} />)
  return html
})

check('k8s states: a sparkline leaves out what was not watched', () => {
  const pts = [0, 15, 30, 600, 615].map((s) => ({ t: s * 1000, mem: 60 + s / 20, cpu: 5 }))
  if (segments(pts).map((s) => s.length).join() !== '3,2') throw new Error('the gap was drawn over')
  const html = renderToString(<UsageLines data={{ points: pts, now: { memLimit: 100 } }} />)
  if ((html.match(/<polyline/g) || []).length !== 4 || !html.includes('stroke-warning')) throw new Error(html)
  if (renderToString(<UsageLines data={{ points: [] }} />) !== '' || renderToString(<KsSparkline ctx={undefined} uid="x" />) !== '') throw new Error('nothing to draw')
  if (!renderToString(<KsSparkline ctx={{ board: { usage: { x: { mem: 5, memLimit: 10 } } } }} uid="x" />).includes('Memory')) throw new Error('one reading shows bars')
  return html
})
// ---- end of quantities and nodes
k8sBoardChecks(check)
for (const part of [ops_archive, ops_shell, ops_still, ops_security, ops_operator, ops_time, ops_backup, ops_compare, ops_copy, ops_db, ops_capture, ops_find, ops_away, ops_config, opd_shell, opd_passes, opd_pass, opd_step, opd_values, opd_goroutines, opd_find, opd_do]) await part(check)
k8sSourceChecks(check)
// ---- logs and events (Kubernetes States)
{
  const same = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
  const line = (id, t, src, text, more = {}) => ({ id, t, src, kind: 'log', level: 'info', text, ...more })
  const zap = line('z', 5, 'pxc/op-1/operator', 'INFO waiting {"controller":"pxc","name":"my cluster","n":3}', { json: { message: 'waiting', fields: [{ k: 'controller', v: 'pxc' }, { k: 'name', v: 'my cluster' }, { k: 'n', v: '3' }] } })

  check('k8s logs: a structured line reads message first, fields after, and raw when asked', () => {
    same(ksl.textOf(zap), 'waiting  controller=pxc  name="my cluster"  n=3', 'as text')
    same(ksl.textOf(zap, false), zap.text, 'raw')
    same(ksl.textOf({ text: 'x', json: { message: '', fields: [] } }), 'x', 'nothing in it')
    same(ksl.textOf({ json: { message: 'm' } }), 'm', 'no fields')
    same([ksl.textOf(null), ksl.textOf({})], ['', ''], 'nothing')
    return 'ok'
  })

  check('k8s logs: rows merge in time order, once each, and keep the order of one instant', () => {
    const a = [line('1', 1, 'a', ''), line('2', 2, 'a', ''), line('3', 2, 'b', '')]
    same(ksl.mergeRows(a, [line('4', 2, 'c', ''), line('2', 2, 'a', ''), line('0', 1.5, 'c', '')]).map((r) => r.id), ['1', '0', '2', '3', '4'], 'between')
    same(ksl.mergeRows(a, [line('9', 9, 'a', '')]).map((r) => r.id), ['1', '2', '3', '9'], 'after')
    same(ksl.mergeRows(a, [line('0', 0, 'a', '')]).map((r) => r.id), ['0', '1', '2', '3'], 'before')
    if (ksl.mergeRows(a, [a[1]]) !== a || ksl.mergeRows(a, null) !== a) throw new Error('nothing new must leave the list as it is')
    same(ksl.capRows(a, 'new', 2).map((r) => r.id), ['2', '3'], 'the newest kept')
    same(ksl.capRows(a, 'old', 2).map((r) => r.id), ['1', '2'], 'the oldest kept')
    return 'ok'
  })

  check('k8s logs: search lights plain words in any case and /expressions/', () => {
    same(ksl.cutMatches('Node [x] node', ksl.finder('node')).map((p) => (p.hit ? `<${p.text}>` : p.text)).join(''), '<Node> [x] <node>', 'words')
    same(ksl.cutMatches('a [x] b', ksl.finder('[x]')).filter((p) => p.hit).length, 1, 'plain words are not an expression')
    same(ksl.cutMatches('pxc-0 pxc-12', ksl.finder('/pxc-\\d+/')).filter((p) => p.hit).map((p) => p.text), ['pxc-0', 'pxc-12'], 'an expression')
    same(ksl.cutMatches('abc', ksl.finder('/x*/')), [{ text: 'abc', hit: false }], 'an expression that finds nothing long')
    if (!ksl.finder('/(/').bad || ksl.finder('  ') !== null) throw new Error('bad or empty')
    const rows = [zap, line('1', 6, 'a', 'my cluster'), line('2', 7, 'a', 'other')]
    same(ksl.matchRows(rows, ksl.finder('my cluster')), [0, 1], 'rows')
    same(ksl.matchRows(rows, ksl.finder('"controller":')), [0], 'the line as it was written counts too')
    same(ksl.matchRows(rows, ksl.finder('/(/')), [], 'a bad expression')
    same([ksl.stepMatch([2, 5], 2, 1), ksl.stepMatch([2, 5], 5, 1), ksl.stepMatch([2, 5], 5, -1), ksl.stepMatch([], 0, 1)], [5, -1, 2, -1], 'steps')
    return 'ok'
  })

  check('k8s logs: levels, windows and moments', () => {
    same(['error', 'warn', 'info', 'debug'].map((l) => [ksl.passesLevel(l, 'all'), ksl.passesLevel(l, 'warn'), ksl.passesLevel(l, 'error')].map(Number).join('')), ['111', '110', '100', '100'], 'levels')
    const h = Float64Array.from({ length: 50000 }, (_, i) => (i % 3 ? 23 : 41))
    const top = ksl.tops(h)
    const t0 = performance.now()
    for (let i = 0; i < 2000; i++) ksl.visibleRange(top, (i * 700) % top[50000], 800)
    if (performance.now() - t0 > 200) throw new Error('finding the rows in view is slow')
    const [a, b] = ksl.visibleRange(top, 600000, 800, 0)
    if (top[a] > 600000 || top[a + 1] <= 600000 || top[b] < 600800 || b - a > 40) throw new Error(`range ${a}..${b}`)
    same(ksl.visibleRange(ksl.tops([]), 0, 800), [0, 0], 'no rows')
    same([ksl.estimate('x'.repeat(201), 100, true), ksl.estimate('x\ny', 100, true), ksl.estimate('x'.repeat(201), 100, false)], [59, 41, 23], 'estimate')
    const rows = [{ t: 1 }, { t: 5 }, { t: 5 }, { t: 9 }]
    same([0, 5, 6, 99].map((t) => ksl.nearestRow(rows, t)), [0, 1, 3, 3], 'nearest')
    same(ksl.nearestRow([], 1), -1, 'nearest of none')
    return 'ok'
  })

  const src = (ns, pod, c, more) => ({ src: `${ns}/${pod}/${c}`, pod, container: c, ns, uid: `u-${pod}`, label: `${pod} / ${c}`, main: true, restarts: 0, previous: false, ready: true, ...more })
  const info = { title: 'Pod c1-pxc-0', live: true, capture: false, events: true, changes: true, preselected: ['pxc/c1-pxc-0/pxc'], groups: [
    { id: 'g1', label: 'c1-pxc', ns: 'pxc', kind: 'StatefulSet', related: true, sources: [src('pxc', 'c1-pxc-0', 'pxc', { previous: true, restarts: 2 }), src('pxc', 'c1-pxc-0', 'logs', { main: false }), src('pxc', 'c1-pxc-1', 'pxc')] },
    { id: 'op', label: 'operator', ns: 'pxc', operator: true, sources: [src('pxc', 'op-1', 'operator')] },
    { id: 'g2', label: 'coredns', ns: 'kube-system', sources: [src('kube-system', 'coredns-1', 'coredns')] },
  ] }

  check('k8s logs: sources: keys, names, colours and what is offered', () => {
    same(ksl.splitSource('pxc/c1-pxc-0/var/lib/mysql/mysqld-error.log'), { ns: 'pxc', pod: 'c1-pxc-0', container: 'var/lib/mysql/mysqld-error.log', previous: false }, 'a file has slashes')
    same(ksl.splitSource('a/b/c:previous'), { ns: 'a', pod: 'b', container: 'c', previous: true }, 'previous')
    const known = ksl.knownSources(info)
    same(ksl.sourceNames(['pxc/c1-pxc-0/pxc', 'pxc/c1-pxc-0/pxc:previous'], known)['pxc/c1-pxc-0/pxc:previous'], 'c1-pxc-0 / pxc (previous run)', 'name')
    same(ksl.sourceNames(['a/p/c', 'b/p/c'])['a/p/c'], 'a / p / c', 'two namespaces')
    const col = ksl.sourceColours(['n/a/1', 'n/a/2', 'n/b/1', 'n/c/1', 'n/d/1', 'n/e/1', 'n/f/1'])
    if (col['n/a/1'] !== col['n/a/2'] || col['n/a/1'] === col['n/b/1'] || col['n/f/1'] !== 'var(--muted)') throw new Error(JSON.stringify(col))
    same(ksl.offers(info, ['pxc/c1-pxc-0/pxc']).map((g) => g.id), ['g1', 'op'], 'offers')
    same(ksl.offers(info, ['pxc/c1-pxc-0/pxc', 'pxc/c1-pxc-1/pxc', 'pxc/op-1/operator']), [], 'nothing left to offer')
    same(ksl.offers(null, []), [], 'offers of nothing')
    same(ksWithPrevious(['pxc/c1-pxc-0/pxc', 'pxc/c1-pxc-1/pxc'], known, true), ['pxc/c1-pxc-0/pxc:previous', 'pxc/c1-pxc-0/pxc', 'pxc/c1-pxc-1/pxc'], 'previous on')
    same(ksWithPrevious(['a/b/c:previous', 'a/b/c'], known, false), ['a/b/c'], 'previous off')
    return 'ok'
  })

  check('k8s logs: by hand is one kubectl line when labels pick the pods', () => {
    const pod = (name, comp) => ({ kind: 'Pod', namespace: 'pxc', name, labels: { 'app.kubernetes.io/instance': 'c1', 'app.kubernetes.io/component': comp } })
    const objects = [pod('c1-pxc-0', 'pxc'), pod('c1-pxc-1', 'pxc'), pod('c1-haproxy-0', 'haproxy')]
    const from = Date.UTC(2026, 11, 22, 5, 2, 5, 204)
    same(ksl.kubectlLines({ sources: ['pxc/c1-pxc-0/pxc', 'pxc/c1-pxc-1/pxc'], objects, from }), ['kubectl -n pxc logs -l app.kubernetes.io/component=pxc -c pxc --timestamps --since-time=2026-12-22T05:02:05Z --prefix --tail=-1'], 'labels')
    same(ksl.kubectlLines({ sources: ['pxc/c1-pxc-0/pxc:previous'], objects, events: true }), ['kubectl -n pxc logs c1-pxc-0 -c pxc --previous --timestamps', 'kubectl -n pxc get events --sort-by=.lastTimestamp'], 'one pod')
    same(ksl.kubectlLines({ sources: ['pxc/c1-pxc-0/a', 'pxc/c1-haproxy-0/a'], objects: objects.concat(pod('c1-x', 'x')) }).length, 2, 'no labels pick them')
    same(ksl.kubectlLines(), [], 'nothing')
    return 'ok'
  })

  const T = Date.UTC(2026, 11, 22, 5, 2, 0)
  const group = (name, reason, more = {}) => ({ key: `${name}-${reason}-${more.type || ''}`, type: 'Warning', reason, uid: `u-${name}`, kind: 'Pod', ns: 'pxc', name, count: 2, first: T, last: T + 9000, message: `Stopping ${name}`, buckets: [1, 0, 1], ...more })
  const grouped = { from: T, to: T + 60000, bucketMs: 1500, max: 34, warnings: 38, normals: 9, startup: 9, startupNote: '9 probe failures while c1 was being created are not counted.', groups: [
    group('c1-pxc-0', 'Killing'), group('c1-pxc-1', 'Killing'), group('c1-pxc-2', 'FailedScheduling', { count: 34, messages: [{ text: 'one', count: 30, last: T }, { text: 'two', count: 4, last: T }] }),
    group('c1-pxc-0', 'Unhealthy', { startup: true, count: 9 }), group('c1-pxc-0', 'Pulled', { type: 'Normal', count: 9 }),
  ] }

  check('k8s events: alike ones are one row, normal and starting ones fold', () => {
    const f = ksl.foldEvents(grouped.groups)
    same(f.warnings.map((r) => [ksl.whoOf(r), r.count, r.buckets]), [['2 pods', 4, [2, 0, 2]], ['c1-pxc-2', 34, [1, 0, 1]]], 'warnings')
    same([f.starting.length, f.normal.length, ksl.countOf(f.normal)], [1, 1, 9], 'folded')
    same(grouped.groups[0].count, 2, 'the answer itself is left alone')
    same(ksl.foldEvents(null), { warnings: [], starting: [], normal: [] }, 'nothing')
    const html = renderToString(<K8sEventsTable data={grouped} onSelect={noop} onAt={noop} />).replace(/<!-- -->/g, '')
    for (const w of ['2 pods', '×34', '9 probe failures while starting, not counted as warnings', '9 normal events (Pulled)']) if (!html.includes(w)) throw new Error(`missing ${w}`)
    if (html.includes('Unhealthy')) throw new Error('start-up probe failures are not folded')
    renderToString(<K8sEventsTable data={{}} />)
    if (!renderToString(<K8sEventsTable data={null} />).includes('Reading')) throw new Error('before the answer')
    return html
  })

  check('k8s logs: every part renders with nothing, and with everything', () => {
    renderToString(<K8sLogsView />)
    renderToString(<K8sLogsView ctx={{}} />)
    const page = renderToString(<K8sLogsView ctx={{ src: 'live:1/f', logsAt: { t: T, uid: 'u' }, sel: { key: 'u' }, board: { usage: undefined }, goTo: noop, select: noop }} />)
    for (const w of ['Open in Log Summary', 'read JSON lines as text', 'Add a source', 'Events, grouped']) if (!page.includes(w)) throw new Error(`the page has no ${w}`)
    renderToString(<K8sLogPane />)
    renderToString(<K8sLogPane ctx={{ src: 'live:1/f' }} obj={{}} />)
    renderToString(<K8sLogPane ctx={{ src: 'dump:1', live: false }} obj={{ key: 'u', name: 'p', namespace: 'n' }} />)
    const pane = renderToString(<K8sLogPane ctx={{ src: 'live:1/f', live: true, openLogs: noop }} obj={{ key: 'u', name: 'p', namespace: 'n', containers: [{ name: 'logs', tone: 'ok' }, { name: 'pxc', tone: 'bad', restarts: 3 }] }} />)
    for (const w of ['value="n/p/pxc" selected', 'previous run', 'Open in the stream', 'JSON as text', 'Search']) if (!pane.includes(w)) throw new Error(`the pane has no ${w}`)
    if (renderToString(<K8sLogPane ctx={{ src: 'live:1/f', live: true }} obj={{ key: 'u', name: 'p', containers: [{ name: 'a' }] }} />).includes('previous run')) throw new Error('a container that never restarted has no previous run')
    const rows = [zap, line('e', 6, 'events', 'Killing', { kind: 'event', level: 'warn', approx: true }), line('c', 7, 'changes', 'Ready 3/3 → 2/3', { kind: 'change', level: 'error' })]
    const list = renderToString(<K8sLogRows rows={rows} names={{ events: 'Events' }} find={ksl.finder('ready')} currentId="c" />)
    for (const w of ['<mark', 'Warning', 'Error', 'controller=pxc']) if (!list.includes(w)) throw new Error(`the rows have no ${w}`)
    renderToString(<K8sLogRows rows={[]} />)
    renderToString(<K8sSourcesPanel info={null} keys={[]} off={new Set()} names={{}} colours={{}} />)
    const panel = renderToString(<K8sSourcesPanel info={info} keys={['pxc/c1-pxc-0/pxc']} off={new Set()} names={{ 'pxc/c1-pxc-0/pxc': 'c1' }} colours={{}} states={{ 'pxc/c1-pxc-0/pxc': { state: 'gone' } }} events changes />)
    for (const w of ['every pod of c1-pxc', 'the operator', 'gone']) if (!panel.replace(/<!-- -->/g, '').includes(w)) throw new Error(`the sources have no ${w}`)
    renderToString(<K8sLogDetail row={null} />)
    for (const r of rows) renderToString(<K8sLogDetail row={{ ...r, uid: 'u', objKind: 'Pod', name: 'p', read: { label: 'x' } }} name="n" canGo code onSelect={noop} />)
    return page
  })

  check('k8s logs: the addresses carry the choice and nothing empty', () => {
    const u = k8sLogsApi.downloadURL('live:1/f', { sources: ['a/b/c', 'a/b/d'], events: true, changes: false, level: 'all', q: 'x y', scope: 'ns', uids: [] }, { from: 5 })
    same(u, '/api/k8sstates/stream/download?src=live%3A1%2Ff&sources=a%2Fb%2Fc%2Ca%2Fb%2Fd&events=1&scope=ns&q=x%20y&from=5', 'download')
    // The server reads whole milliseconds; a cursor is passed as it came.
    same(k8sLogsApi.downloadURL('d', {}, { around: 1700000000000.4, after: '1700000000000400001' }), '/api/k8sstates/stream/download?src=d&around=1700000000000&after=1700000000000400001', 'times')
    return u
  })
}
// ---- end of logs and events
// ---- Kubernetes States: the Why tab
const ksWhy = {
  uid: 'u1', lead: 'Container c starts and then fails with exit code 3.', body: 'A body line.',
  facts: [
    { text: 'Exit code 3', tone: 'bad', detail: 'An error code of the program itself', source: 'container status, 9 s ago' },
    { text: 'node-c is cordoned', tone: 'warn', source: 'node spec.unschedulable, 74 s ago', to: 'n1' },
    { text: 'About itself', source: 'pod spec', to: 'u1' },
  ],
  fixLead: 'It would become ready if', fixes: ['the program stops failing', 'the pod names another command'],
  raw: ['Back-off restarting failed container c in pod x'],
  log: { namespace: 'broken', pod: 'crasher', container: 'c', previous: true, uid: 'u1' },
}
check('k8s why: a reading shows its sentence, facts, fixes, log and raw text', () => {
  const html = renderToString(<WhyReading why={ksWhy} self="u1" onOpen={noop} tail={{ lines: ['starting', 'FATAL: could not open /data/config'], note: '' }} />)
  for (const s of [ksWhy.lead, 'A body line.', 'container status, 9 s ago', 'It would become ready if', 'the program stops failing, or', 'the pod names another command.', 'The last 2 lines of c&#x27;s log, previous run', 'FATAL: could not open', 'Open the log', 'The message this was read from']) {
    if (!html.includes(s)) throw new Error(`missing: ${s}`)
  }
  if (!/<details(?![^>]*open)/.test(html)) throw new Error('the raw text is not folded')
  if ((html.match(/title="Open it"/g) || []).length !== 1) throw new Error('only a fact about another object is a link')
  return html
})
check('k8s why: a calm reading, one without a log line, and one with nothing in it', () => {
  const calm = renderToString(<WhyReading why={{ uid: 'u', lead: 'Running and ready.', healthy: true, facts: [] }} self="u" />)
  if (!calm.includes('Running and ready.') || calm.includes('would') || calm.includes('<details')) throw new Error('a healthy object is explained')
  const none = renderToString(<WhyReading why={ksWhy} self="u1" tail={{ lines: [], note: 'No earlier run is held.' }} />)
  if (!none.includes('No earlier run is held.')) throw new Error('the note of an empty log is lost')
  if (!renderToString(<WhyReading why={ksWhy} self="u1" />).includes('Reading the log')) throw new Error('a log on its way says nothing')
  return renderToString(<WhyReading why={{ lead: 'x' }} />)
})
check('k8s why: the tab before its answer, for a deleted object, and with nothing at all', () => {
  if (!renderToString(<WhyTab ctx={{ src: 'live:1/f', live: true }} obj={ksPod('a', 'bad', [])} />).includes('Reading…')) throw new Error('not said to be reading')
  if (!renderToString(<WhyTab ctx={{ src: 'live:1/f' }} obj={{ ...ksPod('a', 'bad', []), gone: 1 }} />).includes('no longer in the cluster')) throw new Error('a deleted object')
  return renderToString(<WhyTab />)
})
check('k8s why: "Open the log" lands on the run and the container it names', () => {
  const obj = { ...ksPod('crasher', 'bad', []), key: 'u-crasher', containers: [{ name: 'side', tone: 'bad', restarts: 0 }, { name: 'c', tone: 'warn', restarts: 3 }] }
  const pane = (log) => renderToString(<StatePane ctx={{ src: 'live:1/f', live: true }} obj={obj} view="logs" log={log} now={1000} onView={noop} onPin={noop} onDismiss={noop} />)
  const html = pane({ container: 'c', previous: true, n: 1 })
  if (!/<option value="[^"]*\/c" selected/.test(html)) throw new Error('another container is open')
  if (!/type="checkbox"[^>]*checked=""[^>]*\/> previous run/.test(html)) throw new Error('not the previous run')
  if (/type="checkbox"[^>]*checked=""[^>]*\/> previous run/.test(pane())) throw new Error('the previous run opens by itself')
  return html
})
check('k8s why: it is asked for again when the object changes', () => {
  const a = ksPod('a', 'bad', [{ key: 'Restarts', value: '3' }])
  if (whySign(a) !== whySign({ ...a, firstSeen: 5 })) throw new Error('the board\'s own marks count as a change')
  if (whySign(a) === whySign({ ...a, props: [{ key: 'Restarts', value: '4' }] })) throw new Error('a restart is not a change')
  if (whySign(null) !== '') throw new Error('no object')
  return 'ok'
})
{ // check() does not wait, and this one asks the server
  const name = 'k8s why: which log is read, from which source'
  const was = globalThis.fetch
  const asked = []
  let reply = {}
  globalThis.fetch = async (u) => { asked.push(u); return { ok: true, status: 200, text: async () => JSON.stringify(reply) } }
  try {
    await k8sWhy('live:4/f1', 'u 1')
    reply = { text: 'a\nb\nc\n' }
    const live = await k8sLogTail('live:4/f1', ksWhy.log, 2)
    reply = { rows: [], sources: [{ note: 'gone' }] }
    const kept = await k8sLogTail('rec:9', ksWhy.log, 2, 77)
    if (asked[0] !== '/api/k8sstates/why?src=live%3A4%2Ff1&uid=u%201') throw new Error(asked[0])
    if (!asked[1].startsWith('/api/stacks/4/frames/f1/k3d/states/logs?') || !asked[1].endsWith('&previous=1')) throw new Error(asked[1])
    if (live.lines.join() !== 'b,c') throw new Error(live.lines.join())
    if (!asked[2].includes('sources=broken%2Fcrasher%2Fc%3Aprevious') || !asked[2].includes('around=77')) throw new Error(asked[2])
    if (kept.note !== 'gone') throw new Error('the note is lost')
    console.log(`  ok    ${name}`)
  } catch (err) {
    failures++
    console.log(`  FAIL  ${name}\n        ${err.message}`)
  } finally { globalThis.fetch = was }
}
// ---- end of the Why tab

// ---- Kubernetes States: hand-offs (k8s-handoffs.jsx)
for (const [name, fn] of k8sHandoffChecks) check(`k8s hand-offs: ${name}`, () => { fn(); return 'ok' })
// ---- end of hand-offs

// ---- Kubernetes States: operations, tell me when, roles (k8s-ops.jsx)
for (const [name, fn] of k8sOpsChecks) check(`k8s operations: ${name}`, () => { fn(); return 'ok' })
// ---- end of operations

check('OperatorDebugger page (before the socket opens)', () => renderToString(<OperatorDebugger />))
check('debug panel: event log', () =>
  renderToString(<DbgLog lines={[{ at: new Date().toISOString(), kind: 'info', text: 'attached' }]} />))

check('debug panel: a panel maximizes and docks back', () => {
  const stack = <DbgPanel id="stack" title="Call stack" className="max-h-52">rows</DbgPanel>
  // Without a provider there is no maximize button at all: a dead button would be worse than none.
  if (renderToString(stack).includes('aria-label="Maximize"')) throw new Error('a maximize button with nothing to maximize')
  const docked = renderToString(<DbgMaximize value={null} onChange={noop}>{stack}</DbgMaximize>)
  if (!docked.includes('aria-label="Maximize"')) throw new Error('no maximize button inside a provider')
  const maxed = renderToString(<DbgMaximize value="stack" onChange={noop}>{stack}</DbgMaximize>)
  if (!maxed.includes('aria-label="Dock back"')) throw new Error('a maximized panel still offers Maximize')
  // The sizing classes have to go with it, or "maximized" is a tall panel in an empty page.
  if (maxed.includes('max-h-52')) throw new Error('a maximized panel kept its height cap')
  if (!maxed.includes('absolute inset-0')) throw new Error('a maximized panel does not cover the workspace')
  return maxed
})

check('operator debugger: the short name of a function', () => {
  if (shortFrameName('sigs.k8s.io/controller-runtime/pkg/internal.(*C).Reconcile') !== 'internal.(*C).Reconcile') {
    throw new Error('a frame name is not shortened to its package')
  }
  // A generic frame's type argument carries slashes of its own; trimming at the last slash
  // without removing it first leaves "types.NamespacedName }]).Reconcile", which names nothing.
  const generic = 'controller.(*Controller[go.shape.struct { k8s.io/apimachinery/pkg/types.NamespacedName }]).Reconcile'
  if (shortFrameName(generic) !== 'controller.(*Controller).Reconcile') {
    throw new Error(`a generic frame name is mangled: ${shortFrameName(generic)}`)
  }
  return 'ok'
})

// ---- Core Dump Analyzer ----------------------------------------------------
//
// The fixtures are the real crash this page was built for: PS 8.0.16 recursing through the FTS
// query AST until the stack runs out, with the SIGSEGV surfacing inside libc's allocator.

const gdbTargetFx = {
  stackId: 1, stackName: 'crash lab', nodeId: 'lc1', label: 'linuxclient1',
  hostname: 'linuxclient1', os: 'oraclelinux', osVersion: '8',
  product: 'ps', major: '8.0', version: '8.0.16-7.1',
  binary: '/sysroot/mysqld', binaryFrom: 'mounted', buildId: '3f2a9c', hasSymbols: true,
  coreDir: '/srv/coredumps/db7/cores', libDir: '/srv/coredumps/db7/libs', status: 'ready',
}

const gdbFramesFx = [
  { level: 0, addr: '0x7602eb1295de', func: '_int_malloc', from: '/lib64/libc.so.6' },
  { level: 1, addr: '0x7602eb12c0d6', func: 'calloc', from: '/lib64/libc.so.6' },
  { level: 2, addr: '0x1f67add', func: 'ut_allocator<unsigned char>::allocate(unsigned long, unsigned char const*, unsigned int, bool, bool)' },
  { level: 3, addr: '0x216283f', func: 'rbt_create(unsigned long, int (*)(void const*, void const*))', file: '/src/storage/innobase/ut/ut0rbt.cc', line: 52 },
  { level: 4, addr: '0x22f9c88', func: 'fts_query_visitor(fts_ast_oper_t, fts_ast_node_t*, void*)', file: '/src/storage/innobase/fts/fts0que.cc', line: 3707, repeat: 140 },
  { level: 5, addr: '0x2337a6a', func: 'fts_ast_visit(fts_ast_oper_t, fts_ast_node_t*, dberr_t (*)(fts_ast_oper_t, fts_ast_node_t*, void*), void*, bool*)' },
]

const gdbStateFx = {
  status: 'ready', core: 'core.mysqld.9712.1787625764',
  signal: 'SIGSEGV', signalText: 'Segmentation fault',
  threads: [
    { id: '1', target: 'Thread 0x7602d8112700 (LWP 9756)', frame: gdbFramesFx[0] },
    { id: '2', target: 'Thread 0x7602ed397380 (LWP 9712)', frame: { level: 0, func: 'poll', from: '/lib64/libc.so.6' } },
  ],
  thread: '1', totalThreads: 62, allowShell: false, subscribers: 1, target: gdbTargetFx,
}

const gdbCoresFx = [
  { name: 'core.mysqld.9712.1787625764', size: 811331584, modified: '2026-08-25T02:42:00Z',
    executable: '/usr/sbin/mysqld', signal: 'SIGSEGV', buildId: '3f2a9c', buildIdMatch: true,
    resolved: 41, missing: [] },
  { name: 'core.mysqld.older', size: 4096, modified: '2026-08-01T00:00:00Z',
    executable: '/usr/sbin/mysqld', buildId: 'deadbe', buildIdMatch: false,
    resolved: 3, missing: ['/lib64/libssl.so.1.1', '/lib64/libcrypto.so.1.1'] },
]

// Sample Client Code renders before any of its fetches land — the state every page starts in, and
// the one where a .map over a null list would throw.
// Wrapped in the terminal provider the way App mounts it: the page offers "Open terminal"
// for the Linux Client it is generating onto, so it consumes that context.
check('SampleCode page (before the node list lands)', () =>
  renderToString(<TerminalProvider><SampleCode /></TerminalProvider>))
check('SampleCode: a job transcript', () =>
  renderToString(<JobLog job={{
    action: 'run', status: 'done', exit: 0, ran: true, message: 'ran successfully',
    log: [
      { kind: 'step', text: 'Preparing environment' },
      { kind: 'ok', text: 'python3: installed' },
      { kind: 'info', text: 'mysql-connector-python: missing' },
      { kind: 'cmd', text: '/root/dbcanvas-samples/.venv/bin/pip install mysql-connector-python' },
      { kind: 'out', text: 'Successfully installed mysql-connector-python-26.7.0' },
      { kind: 'ok', text: 'Environment ready.' },
      { kind: 'step', text: 'Running mysql-connector-python' },
      { kind: 'out', text: 'Connected to ps-01.example.net:3306 - MySQL 8.4.0-1' },
      { kind: 'ok', text: 'Finished — exit 0.' },
    ],
  }} />))
// A failed run is not a DBCanvas failure: the exit code and the program's own stderr are
// the answer, and the transcript has to render that shape too.
check('SampleCode: a job that exited non-zero', () =>
  renderToString(<JobLog job={{
    action: 'run', status: 'error', exit: 1, ran: true, message: 'exit 1',
    log: [
      { kind: 'step', text: 'Running mysql2' },
      { kind: 'err', text: 'Error: The MySQL server is running with the --super-read-only option' },
      { kind: 'fail', text: 'the sample exited 1 — its output above is the reason' },
    ],
  }} />))
check('CoreDumpAnalyzer page (before the socket opens)', () => renderToString(<CoreDumpAnalyzer />))

// ---- Core dump overhaul: the readers' views, on the mockup's data (lib/coreFixtures.js) ----

check('core dump: the wait tree from the merged graph — roots widest first, holds collapsed, behind counts', () => {
  const t = waitTree(FIX_WAITS)
  if (t.roots.map((r) => r.id).join() !== 'thread:7449,session:131,session:97,session:122') throw new Error(`roots ${t.roots.map((r) => r.id)}`)
  const r1 = t.roots[0]
  if (r1.kind !== 'disk' || !r1.object.includes('ib_redo182') || r1.since !== 791) throw new Error(`root 1 is ${r1.kind} on ${r1.object} for ${r1.since}`)
  const leader = r1.children.find((c) => c.id === 'session:113')
  if (!leader || leader.kind !== 'group commit') throw new Error('the group-commit leader is not under the log writer')
  const s116 = leader.children.find((c) => c.id === 'session:116')
  if (!s116 || !s116.children.some((c) => c.id === 'session:121' && c.kind === 'row lock')) throw new Error('the row-lock waiter is not under its holder (the holds edge did not collapse)')
  if (collapseHolds(FIX_WAITS).some((e) => e.kind === 'holds')) throw new Error('a holds edge survived')
  // Without the server's counts the tree counts by itself: everything behind the writer.
  const own = waitTree({ ...FIX_WAITS, roots: [] })
  if (own.roots[0].id !== 'thread:7449' || own.roots[0].behind !== 5) throw new Error(`own roots ${own.roots.map((r) => `${r.id}:${r.behind}`)}`)
  if (t.roots[2].kind !== 'idle holder') throw new Error(`session 97 is ${t.roots[2].kind}`)
  if (!rootLine(r1, 58).startsWith('5 of 58 wait behind thread 37 (log writer), in pwrite64')) throw new Error(rootLine(r1, 58))
  return 'ok'
})

check('core dump (re-test): a root says what it does: the executing client runs, an idle-in-transaction holder is idle; one newest bound', () => {
  // Valkey 9.1.5: client 64 busyscript executes on the main thread (kind session, state running)
  const vk = waitTree({ nodes: [{ id: 'client:64', kind: 'session', label: 'client 64 busyscript', state: 'running', doing: 'EVAL local n=0 while true do n=n+1 end 1 {bar}k1' },
    { id: 'client:31', kind: 'client', label: 'client 31' }], edges: [{ from: 'client:31', to: 'client:64', kind: 'client' }], roots: [{ id: 'client:64', behind: 12 }] })
  if (vk.roots[0].kind !== 'running' || !rootLine(vk.roots[0]).includes('which is running EVAL')) throw new Error(`valkey root ${vk.roots[0].kind}: ${rootLine(vk.roots[0])}`)
  // PostgreSQL 17.12: holder 20381 idle in transaction, last statement ends in ';'
  const pg = waitTree({ nodes: [{ id: 'backend:20381', kind: 'backend', label: 'pid 20381 holder', sub: 'idle in transaction · Client:ClientRead', state: 'idle', doing: 'SELECT 1;' },
    { id: 'backend:20451', kind: 'backend', label: 'pid 20451 alter' }], edges: [{ from: 'backend:20451', to: 'backend:20381', kind: 'lock' }], roots: [{ id: 'backend:20381', behind: 3 }] })
  const line = rootLine(pg.roots[0])
  if (pg.roots[0].kind !== 'idle holder' || line.includes('running') || !line.includes('idle in transaction and holds') || line.includes(';;')) throw new Error(`pg root ${pg.roots[0].kind}: ${line}`)
  const strip = timeStrip({ now_lower: '2026-12-22T04:52:40.100Z', now_upper: '2026-12-22T04:52:44.500Z', sources: [
    { bound: 'lower', ts: '2026-12-22T04:52:30.000Z', source: 'walsender replyTime' }, { bound: 'lower', ts: '2026-12-22T04:52:38.000Z', source: 'checkpoint' },
    { bound: 'lower', ts: '2026-12-22T04:52:40.100Z', source: 'newest timestamp in shared memory' }, { bound: 'upper', ts: '2026-12-22T04:52:44.500Z', source: 'core mtime' }] })
  if (strip.marks.filter((m) => m.newest).length !== 1 || !strip.marks.find((m) => m.newest).label.startsWith('newest timestamp')) throw new Error('"newest in the core" on more than the newest bound')
  if (strip.marks.filter((m) => m.latest).length !== 1) throw new Error('"at the latest" once')
  return 'ok'
})

const n8Seen = []
{
  const real = globalThis.fetch
  globalThis.fetch = async (url) => { n8Seen.push(String(url)); return new Response('{"readers":[]}', { status: 200, headers: { 'content-type': 'application/json' } }) }
  try {
    await httpCoreApi.registry('3~lc-1~core.mongod.18711.1797916579')
    await httpCoreApi.registry()
  } catch (e) { n8Seen.push(`error: ${e.message}`) } finally { globalThis.fetch = real }
}
check('core dump (re-test N-8): the open core\'s registry asks for that core\'s by-hand paths', () => {
  if (n8Seen[0] !== '/api/gdb/readers?core=3~lc-1~core.mongod.18711.1797916579' || n8Seen[1] !== '/api/gdb/readers') throw new Error(n8Seen.join(' | '))
  return 'ok'
})

const clientReqs = []
{
  const real = globalThis.fetch
  globalThis.fetch = async (url, opts) => { clientReqs.push(`${opts?.method || 'GET'} ${url}`); return new Response('{}', { status: 200, headers: { 'content-type': 'application/json' } }) }
  const h = { stackId: 111, nodeId: 'coreclient-7845c6898d' }
  try {
    await coreClientAction(httpCoreApi, h, 'remove', { 'coreclient-7845c6898d': true })
    await coreClientAction(httpCoreApi, h, 'rebuild', {})
  } catch (e) { clientReqs.push(`error: ${e.message}`) } finally { globalThis.fetch = real }
}
check('core dump (re-test 5): Remove with "drop its downloads" ticked sends dropCache=1, Rebuild unticked does not', () => {
  if (clientReqs[0] !== 'DELETE /api/stacks/111/nodes/coreclient-7845c6898d/coreclient?dropCache=1' ||
    clientReqs[1] !== 'POST /api/stacks/111/nodes/coreclient-7845c6898d/coreclient/rebuild') throw new Error(clientReqs.join(' | '))
  return 'ok'
})
check('core dump (re-test 5): the Analysis clients card disables Remove and Rebuild while readers run, and says why', () => {
  const api = { clients: () => new Promise(() => {}) }
  const busy = renderToString(<CoreAnalysisClients api={api} initial={[{ stackId: 1, stackName: 'cdt5', nodeId: 'coreclient-a', state: 'ready', readers: true, key: {}, cores: ['c'] }]} />)
  if (!busy.includes('Readers are running on one of its cores') || (busy.match(/disabled=""/g) || []).length < 2) throw new Error(busy)
  const idle = renderToString(<CoreAnalysisClients api={api} initial={[{ stackId: 1, stackName: 'cdt5', nodeId: 'coreclient-a', state: 'ready', key: {}, cores: ['c'] }]} />)
  if (idle.includes('Readers are running') || idle.includes('disabled=""')) throw new Error(idle)
  return 'ok'
})

check('core dump: the client list shows each client\'s memory; a session that ran out of it links to the setting', () => {
  const api = { clients: () => new Promise(() => {}) }
  const list = renderToString(<CoreAnalysisClients api={api} initial={[
    { stackId: 1, stackName: 'lab', nodeId: 'coreclient-a', state: 'ready', key: {}, cores: ['c'], memoryMB: 12288 },
    { stackId: 1, stackName: 'lab', nodeId: 'coreclient-b', state: 'removed', removed: 'idle', key: {}, cores: [], memoryMB: 4096 }]} />)
  const text = list.replace(/<!-- -->/g, '')
  if (!text.includes('12 GB of memory') || text.includes('4 GB of memory')) throw new Error(text)
  const ended = (more) => renderToString(<GdbSummary state={{ status: 'ended', detail: 'why', ...more }} />)
  if (!ended({ outOfMemory: true }).includes('href="#settings/administration"')) throw new Error('no link to the setting')
  if (ended({}).includes('href=')) throw new Error('a session that ended for another reason links to the memory setting')
  return list
})
check('settings: Memory for core dump analysis says what Automatic gives, the limits, and what the environment sets', () => {
  const noop = () => {}
  const info = { settingGB: 0, envGB: 0, hostGB: 25.3, maxGB: 23.3, auto: { mysql: 12, mongodb: 8, other: 4 }, lowGB: 6, waiting: 0 }
  const row = (gb, more = {}) => renderToString(
    <SettingsCtx.Provider value={{ settings: {}, save: noop, system: { coreClientMemoryGB: gb }, saveSystem: noop, loaded: true }}>
      <CoreMemory initial={{ ...info, settingGB: gb, ...more }} />
    </SettingsCtx.Provider>,
  ).replace(/<!-- -->/g, '')
  const auto = row(0)
  if (!auto.includes('Automatic gives 12 GB for MySQL and PXC, 8 GB for MongoDB and 4 GB for the others') ||
    !auto.includes('Docker has 25.3 GB; a client gets at most 23.3 GB') || auto.includes('type="number"')) throw new Error(auto)
  if (!row(20).includes('value="20"') || row(20).includes('text-warning')) throw new Error(row(20))
  if (!row(4).includes('Below 6 GB')) throw new Error('a small limit has no warning')
  if (!row(40).includes('so a client gets at most 23.3 GB')) throw new Error('a limit above what Docker has is not explained')
  if (!row(4, { waiting: 1 }).includes('1 client waits to be lowered')) throw new Error('a waiting client is not named')
  const env = row(0, { envGB: 10 })
  if (!env.includes('CORE_CLIENT_MEMORY_GB') || !env.includes('10 GB') || env.includes('<select')) throw new Error(env)
  return auto + env
})

check('core dump: the kind filter keeps the path to a match, marked as context; the text filter finds a table', () => {
  const t = waitTree(FIX_WAITS)
  const rows = flattenTree(t.roots, { kind: 'row lock' })
  if (rows.map((r) => r.id).join() !== 'thread:7449,session:113,session:116,session:121') throw new Error(rows.map((r) => r.id).join())
  if (!rows[0].context || rows[3].context) throw new Error('context marks are wrong')
  const byTable = flattenTree(t.roots, { text: 'qr_lab.t ' })
  if (!byTable.some((r) => r.id === 'session:123')) throw new Error('filtering by table loses the ALTER')
  const folded = flattenTree(t.roots, { collapsed: new Set([t.roots[0].key]) })
  if (folded.some((r) => r.id === 'session:113')) throw new Error('a folded root still shows its waiters')
  const cyc = waitTree({ nodes: [{ id: 'thread:1', kind: 'thread', label: 'a' }, { id: 'thread:2', kind: 'thread', label: 'b' }],
    edges: [{ from: 'thread:1', to: 'thread:2', kind: 'mutex' }, { from: 'thread:2', to: 'thread:1', kind: 'mutex' }], roots: [{ id: 'thread:1' }] })
  if (cyc.cycles.length !== 1) throw new Error('a mutex deadlock is not reported')
  return 'ok'
})

check('core dump: reader states in words, which tabs a core has, where a reader renders', () => {
  const rs = mergeReaders(FIX_REGISTRY, FIX_READERS['fx:7412'])
  const by = (id) => rs.find((r) => r.id === id)
  if (readerState(by('mysql.sessions')).text !== 'read in 2.1 s') throw new Error(readerState(by('mysql.sessions')).text)
  if (readerState(by('mysql.digests')).text !== 'reading… 40 %') throw new Error(readerState(by('mysql.digests')).text)
  if (!readerState(by('mysql.binlog')).text.startsWith('partial')) throw new Error('a reader with a missing field is not partial')
  if (readerState(by('galera.state')).text !== 'not a Galera node') throw new Error(readerState(by('galera.state')).text)
  if (coreViewsFor(rs).some((v) => v.id === 'cluster')) throw new Error('Cluster shown on a server with no Galera')
  const pxc = mergeReaders(FIX_REGISTRY, FIX_READERS['fx:2291'])
  if (!coreViewsFor(pxc).some((v) => v.id === 'cluster')) throw new Error('Cluster hidden on a PXC core')
  if (readersOfView(rs, 'locks').map((r) => r.id).join() !== 'mysql.mdl,mysql.rowlocks') throw new Error(readersOfView(rs, 'locks').map((r) => r.id).join())
  if (!readersOfView(rs, 'overview').some((r) => r.id === 'any.threads')) throw new Error('a stack reader has no place')
  if (groupByEngine(readersOfView(rs, 'engine'))[0].label !== 'InnoDB and the server') throw new Error('engine group')
  return 'ok'
})

check('core dump: envelopes, copy as text, time both ways, the gdb command, the core key', () => {
  const env = normEnvelope({ state: 'done', tookMs: 5, data: { sections: [{ kind: 'text', text: 'x' }] } })
  if (env.sections.length !== 1 || env.tookMs !== 5) throw new Error('the spec-14 wrapper is not read')
  const txt = sectionAsText(FIX_ENVELOPES['mysql.rowlocks'].sections[0])
  if (!txt.includes('id = 412') || !txt.split('\n')[1].startsWith('Record')) throw new Error(txt)
  const kvText = sectionAsText(FIX_ENVELOPES['mysql.binlog'].sections[0])
  if (!kvText.includes('(absent: not found in this build')) throw new Error(kvText)
  const strip = timeStrip(FIX_VERDICT['fx:7412'].time)
  if (strip.marks[0].label !== 'server started' || strip.marks[strip.marks.length - 1].kind !== 'upper') throw new Error('time marks out of order')
  if (bothWays('2026-12-19T10:04:49.000Z', new Date('2026-12-19T10:18:04.000Z')).split(' · ')[1] !== '795 s before the core') throw new Error('both ways')
  const cmd = gdbCommand('galera.state', { binary: '/usr/sbin/mysqld', core: 'core.mysqld.2291' })
  if (!cmd.includes("-x galera_state.py") || !cmd.includes("py DBC_TEXT=1") || !cmd.endsWith('/usr/sbin/mysqld core.mysqld.2291')) throw new Error(cmd)
  // B6 / PXC 9: an event that repeats a source, and the same bound from two readers, are one mark
  const dup = timeStrip({ now_lower: '2026-12-22T03:13:20.970Z', now_upper: '2026-12-22T03:13:20.970Z',
    sources: [{ bound: 'point', ts: '2026-12-22T03:13:20.970Z', source: 'writer clock', evidence: 'any.process' },
      { bound: 'lower', ts: '2026-12-22T03:13:14.054Z', source: 'walsender replyTime', evidence: 'postgres.wal' },
      { bound: 'lower', ts: '2026-12-22T03:13:14.054Z', source: 'walsender replyTime', evidence: 'postgres.time' }],
    events: [{ ts: '2026-12-22T03:13:20.970Z', label: 'writer clock' }, { ts: '2026-12-22T03:13:14.054Z', label: 'walsender replyTime' }] })
  if (dup.marks.length !== 2 || dup.marks[1].kind !== 'point') throw new Error(`time marks not deduplicated: ${JSON.stringify(dup.marks)}`)
  // PXC 13: the cluster line and the peers from the Galera readers' facts (spec 9.5)
  const cs = clusterSummary({
    'galera.view': { facts: { cluster: { status: 'non-Primary', primary: false, members: ['pxc-3'], size: 1, last_primary: { conf_id: 3, members: ['pxc-1', 'pxc-2', 'pxc-3'] } } } },
    'galera.errorlog': { facts: { cluster_events: { non_primary_since: '2026-12-22T03:23:05.120Z' } } },
    'galera.gcomm': { facts: { peers: [{ peer: 'pxc-3', self: true, flags: 'this node' }, { peer: 'pxc-1', link: 'no link', flags: 'partitioned' }] } },
  })
  if (!/^non-Primary since .*, lost pxc-1 and pxc-2 \(last Primary view 3: pxc-1, pxc-2, pxc-3\)$/.test(cs.line)) throw new Error(`cluster line: ${cs.line}`)
  if (cs.peers[1].tone !== 'danger' || cs.peers[0].tone !== 'info') throw new Error('peer tones')
  // V-9 / MongoDB: by-hand commands carry the type donor and the reduced debug directory
  if (!gdbCommand('valkey.clients', {}).startsWith('DBC_TYPE_DONOR=/var/cache/dbcanvas/valkey-donor/')) throw new Error('valkey by hand')
  if (!gdbCommand('valkey.clients', { typeDonor: '/var/cache/dbcanvas/valkey-donor/9.1.5-1.el9-aarch64/valkey-server' }).startsWith('DBC_TYPE_DONOR=/var/cache/dbcanvas/valkey-donor/9.1.5-1.el9-aarch64/valkey-server \\')) throw new Error('valkey by hand: the core\'s own donor')
  if (!gdbCommand('mongodb.ops', { needs: 'debuginfo' }).includes('set debug-file-directory')) throw new Error('mongodb by hand')
  if (coreKey(3, 'lc-1', 'core.1') !== '3~lc-1~core.1') throw new Error('core key: must be the server id form')
  if (Object.keys(httpCoreApi).sort().join() !== Object.keys(FIXTURE_API).sort().join()) throw new Error('the fixture API does not mirror the HTTP one')
  if (lwpThreads([{ id: '4', target: 'Thread 0x7f (LWP 7533)' }]).get(7533) !== '4') throw new Error('LWP map')
  if (nodeRef({ id: 'session:113', kind: 'session' }).kind !== 'session') throw new Error('a session row does not open the session')
  return 'ok'
})

check('core dump: a mask with no ref (read by hand, elsewhere, before Reveal) offers to run the reader again', () => {
  const m = '******** (set, 7 bytes)'
  if (!coreHasMaskNoRef(`pw ${m}`) || coreHasMaskNoRef('******** (set, 7 bytes, ref s1)') || coreHasMaskNoRef('no mask')) throw new Error('hasMaskNoRef')
  const parts = coreSplitMasked(`a ${m} b ******** (set, 3 bytes, ref s2)`)
  if (parts.length !== 4 || parts[1].ref !== '' || !parts[1].masked || parts[3].ref !== 's2') throw new Error(`split: ${JSON.stringify(parts)}`)
  // in a reader's block: the admin's Reveal context and the reader's run make the action
  const reader = { id: 'valkey.info', title: 'Info', applies: true, state: 'done' }
  const env = { sections: [{ kind: 'kv', title: 'Config', items: [{ label: 'requirepass', value: m }] }] }
  const api = { reveal: () => Promise.resolve({ value: 'x' }), run: () => Promise.resolve({}) }
  const h = renderToString(<CoreReaderBlock reader={reader} env={env} ctx={{ coreApi: api, coreId: 'fx:1' }} onRun={noop} />)
  if (!h.includes('Run the reader again to reveal') || !h.includes('******** (set, 7 bytes)') || h.includes('>Reveal<')) throw new Error(`no-ref action: ${h}`)
  // text sections and table cells too
  const t = renderToString(<CoreSection section={{ kind: 'text', title: 'argv', text: `AUTH ${m}` }} ctx={{ reveal: noop, rerun: noop }} />)
  if (!t.includes('Run the reader again to reveal')) throw new Error(`text section: ${t}`)
  // without the right to reveal (no Reveal context), or a reader that cannot run here: the mask only
  if (renderToString(<CoreReaderBlock reader={reader} env={env} ctx={{}} onRun={noop} />).includes('Run the reader again')) throw new Error('offered without the right to reveal')
  if (renderToString(<CoreReaderBlock reader={{ ...reader, applies: false }} env={env} ctx={{ coreApi: api, coreId: 'fx:1' }} />).includes('Run the reader again')) throw new Error('offered for a reader that does not apply')
  return h
})

check('core dump: Reveal answering 404 says the value is not kept here and offers to run the reader again', () => {
  const e = Object.assign(new Error('that value is not kept here: run the reader again on this DBCanvas to reveal it'), { status: 404 })
  const f = coreRevealFailure(e)
  if (!f.gone || f.err) throw new Error(`404: ${JSON.stringify(f)}`)
  if (coreRevealFailure({ status: 403 }).err !== 'Only an admin can reveal it' || coreRevealFailure({ status: 403 }).gone) throw new Error('403')
  const h = renderToString(<CoreRevealGone bytes={11} rerun={noop} />)
  if (!h.includes(CORE_NOT_KEPT) || !h.includes('Run the reader again to reveal') || !h.includes('******** (set, 11 bytes)') || h.includes('>Reveal<')) throw new Error(`gone: ${h}`)
  if (!CORE_NOT_KEPT.includes('run the reader again to reveal')) throw new Error('the words')
  if (renderToString(<CoreRevealGone bytes={11} />).includes('Run the reader again to reveal')) throw new Error('an action with nothing to run')
  return h
})

check('core dump: Reveal beside a masked value with a ref (admin, 30 s), none in copy as text; Send to an investigation', () => {
  const m = '******** (set, 11 bytes, ref s3)'
  const parts = coreSplitMasked(`pw ${m} end`)
  if (parts.length !== 3 || parts[1].ref !== 's3' || parts[1].bytes !== 11) throw new Error(`split: ${JSON.stringify(parts)}`)
  if (coreStripRefs(m) !== '******** (set, 11 bytes)') throw new Error('strip')
  const sec = { kind: 'kv', title: 'Env', items: [{ label: 'MYSQL_PWD', value: m }] }
  if (sectionAsText(sec).includes('ref s3')) throw new Error('copy as text keeps a Reveal ref')
  const withReveal = renderToString(<CoreSection section={sec} ctx={{ reveal: () => Promise.resolve({ value: 'x' }) }} />)
  if (!withReveal.includes('>Reveal<') || withReveal.includes('ref s3')) throw new Error(`reveal button: ${withReveal}`)
  const without = renderToString(<CoreSection section={sec} ctx={{}} />)
  if (without.includes('>Reveal<')) throw new Error('Reveal without the right to ask')
  const plain = renderToString(<CoreRevealText text="******** (set, 3 bytes)" reveal={noop} />)
  if (plain.includes('Reveal')) throw new Error('a mask without a ref has nothing to reveal')
  const ch = coreCaseChoices({ verdict: FIX_VERDICT['fx:7412'], waits: { roots: [{ id: 'thread:37', label: 'thread 37', behind: 4 }] },
    readers: [{ id: 'mysql.mdl', title: 'Metadata locks', state: 'done' }, { id: 'mysql.binlog', state: 'idle' }] })
  if (ch.map((c) => c.key).join() !== 'verdict,root:thread:37,reader:mysql.mdl' || !ch[0].on) throw new Error(`choices: ${JSON.stringify(ch)}`)
  const btn = renderToString(<CoreSendToCase api={FIXTURE_API} coreId="fx:7412" choices={ch} />)
  if (!btn.includes('Send to an investigation')) throw new Error('no button')
  if (renderToString(<CoreSendToCase api={{}} coreId="fx:7412" what={{ verdict: true }} />) !== '') throw new Error('a button without the API')
  const ws = renderToString(<CoreWorkspace api={FIXTURE_API} coreId="fx:7412" view="overview" onView={noop} ctx={{}} stack={<div>stack</div>} />)
  if (!ws.includes('Send to an investigation') || !ws.includes('Compare with another core')) throw new Error('header: Send to an investigation beside Compare')
  return 'ok'
})

check('core dump: Overview renders the verdict as links, the time strip, tiles, the tree and readers', () => {
  const rs = mergeReaders(FIX_REGISTRY, FIX_READERS['fx:7412'])
  const html = renderToString(<CoreOverview verdict={FIX_VERDICT['fx:7412']} waits={FIX_WAITS} readers={rs}
    onEvidence={noop} onRun={noop} onReadAll={noop} onByHand={noop} onOpen={noop} onWaits={noop} />)
  for (const want of ['hang, then abort', 'the stack alone says', 'Evidence:', 'disk frozen', 'Longest wait', 'Who waits on whom', 'Read everything', 'not a Galera node', 'Beside the core']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  if ((html.match(/title="Evidence: /g) || []).length < 6) throw new Error('verdict clauses and tiles are not evidence links')
  return html
})

check('core dump: Compare — the picker offers cores of the same engine only, the view links its summary to each reader\'s changes', () => {
  const pick = renderToString(<CoreComparePicker cores={FIX_CORES.cores} current="fx:7412" engine="mysql" onCompare={noop} onCancel={noop} />)
  if (!pick.includes('core.mysqld.2291') || pick.includes('core.postgres.118') || pick.includes('>core.mysqld.7412<')) throw new Error('the picker lists the wrong cores')
  if (!pick.includes('type="radio"') || !pick.includes('<legend')) throw new Error('the picker is not a labelled radio group')
  const html = renderToString(<CoreCompareView data={FIX_COMPARE} onBack={noop} onOpen={noop} />)
  for (const want of ['Two cores compared', '41 s apart', 'same build', 'strong evidence of a hang', 'Persisting', 'Resolved', 'still waiting', 'stuck',
    'History list length grew', 'mysql.binlog (later only)', 'Back to the core', 'Open the earlier core']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  if (!html.includes(`id="${cmpAnchor('mysql.sessions')}"`) || (html.match(/title="Evidence: /g) || []).length < 3) throw new Error('summary lines are not evidence links to the readers\' changes')
  const failed = renderToString(<CoreCompareView error="the cores are of different engines (mysql and postgres)" onBack={noop} />)
  if (!failed.includes('role="alert"') || !failed.includes('different engines')) throw new Error('an error is not said')
  if (typeof httpCoreApi.compare !== 'function' || typeof FIXTURE_API.compare !== 'function') throw new Error('no compare call')
  const taken = renderToString(<CoreTakenBy link={{ runId: 'r7', text: 'Taken by Query Runner run r7 at 41 s into the run: a live core of ps-01', cards: [{ id: 'alter', label: 'alter', conns: [12] }] }} />)
  if (!taken.includes('Taken by Query Runner run r7') || !taken.includes('>alter</span> (conn 12)')) throw new Error('taken by: ' + taken)
  return html
})

check('core dump: Compare members — who to bootstrap from, each member side by side, each one\'s view of the others', () => {
  const pick = renderToString(<CoreMembersPicker cores={FIX_CORES.cores} current="fx:2291" engine="mysql" onCompare={noop} onCancel={noop} />)
  if (!pick.includes('type="checkbox"') || !pick.includes('this core') || pick.includes('core.postgres.118')) throw new Error('members picker')
  const html = renderToString(<CoreMembersView data={FIX_MEMBERS} onBack={noop} onOpen={noop} />)
  for (const want of ['3 members at one moment', 'Bootstrap from pxc-02: highest seqno 48215', 'safe_to_bootstrap=0', 'taken within 4 s',
    'Cluster UUID (grastate in memory)', 'Last committed (commit monitor)', '48215 (last committed)', 'How each member saw the others', 'heard 41.2 s ago', 'this node', '(bootstrap)', 'scope="row"']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  if (typeof httpCoreApi.compareMembers !== 'function') throw new Error('no compareMembers call')
  // PXC re-test 4 (C1): the members' cores are on different analysis clients (Linux Clients, the
  // hidden one) and the open core's readers say engine galera: every core of the cluster is listed,
  // the open one first and ticked; a core of another cluster and a PostgreSQL core are not.
  const pxc = [
    { id: '110~lc-1~core.a', name: 'core.a', engine: 'mysql', product: 'pxc', stackId: 110, galera: true, cluster: 'u1', node: 'pxc-1' },
    { id: '110~lc-2~core.b', name: 'core.b', engine: 'mysql', product: 'pxc', stackId: 110, galera: true, cluster: 'u1', node: 'pxc-2' },
    { id: '110~coreclient-0f~core.c', name: 'core.c', engine: 'mysql', product: 'pxc', stackId: 110, client: 'hidden', node: 'pxc-3' },
    { id: '111~lc-9~core.d', name: 'core.d', engine: 'mysql', product: 'pxc', stackId: 111, galera: true, cluster: 'u2', node: 'other-1' },
    { id: '110~lc-4~core.pg', name: 'core.pg', engine: 'postgres', product: 'ppg', stackId: 110, node: 'pg-1' },
  ]
  const ids = coreMembersOf(pxc, '110~lc-2~core.b').map((c) => c.id).join(',')
  if (ids !== '110~lc-2~core.b,110~lc-1~core.a,110~coreclient-0f~core.c') throw new Error('members of the cluster: ' + ids)
  const pick2 = renderToString(<CoreMembersPicker cores={pxc} current="110~lc-2~core.b" engine="galera" onCompare={noop} onCancel={noop} />)
  if (!pick2.includes('core.a') || !pick2.includes('core.c') || pick2.includes('core.d') || pick2.includes('core.pg') || !pick2.includes('this core')) throw new Error('members picker across clients')
  if (coreMembersOf([], '110~lc-2~core.b')[0]?.name !== 'core.b') throw new Error('the open core, not listed, is still offered')
  if (coreBehindLabel({ a: { behind: 2 }, b: { behind: 3 } }) !== '(3 behind it)' || coreBehindLabel({ b: { behind: 6 } }) !== '(many behind it)') throw new Error('behind label')
  return html
})

check('core dump: the run that took the core — its sessions marked in Sessions, its expectations beside what the core shows', () => {
  const ctx = { runConns: { 12: 'alter' } }
  if (coreRunCard(ctx, { id: 12 }) !== 'alter' || coreRunCard(ctx, { id: { value: 12, state: 'read' } }) !== 'alter' || coreRunCard(ctx, { id: 13 }) !== '' || coreRunCard({}, { id: 12 }) !== '') throw new Error('runCard')
  const sec = { kind: 'table', title: 'Sessions', columns: [{ key: 'id', label: 'Id' }], rows: [{ id: 12 }, { id: 13 }] }
  const sess = renderToString(<CoreSection section={sec} ctx={ctx} />)
  if ((sess.match(/run card: alter/g) || []).length !== 1) throw new Error('session not marked: ' + sess)
  const taken = renderToString(<CoreTakenBy link={{ runId: 'r8', text: 'Taken by Query Runner run r8 at 30 s into the run: a live core of ps-01',
    cards: [{ id: 'alter', label: 'alter', conns: [12], seen: ['conn 12 waits on MDL_EXCLUSIVE on shop.orders (on conn 9) for 53 s'] }],
    expect: [{ line: 'alter waited ms > 5000', card: 'alter', pass: true, seen: '53000', core: ['conn 12 waits on MDL_EXCLUSIVE on shop.orders (on conn 9) for 53 s'] },
      { line: 'run ends done' }] }} />)
  for (const want of ['The run expected', 'alter waited ms &gt; 5000', 'met: 53000', 'not checked yet', 'conn 12 waits on MDL_EXCLUSIVE']) {
    if (!taken.includes(want)) throw new Error(`no "${want}"`)
  }
  return taken
})

check('core dump: sections mark read, inferred and absent in words, with the why reachable', () => {
  const html = renderToString(<CoreSection section={FIX_ENVELOPES['mysql.rowlocks'].sections[0]} />)
  if (!html.includes('inferred') || !html.includes('absent') || !html.includes('innodb_buffer_pool_in_core_file=OFF')) throw new Error('marks or why missing')
  if (!html.includes('tabindex="0"')) throw new Error('the why is not reachable by keyboard')
  const sess = renderToString(<CoreSection section={FIX_ENVELOPES['mysql.sessions'].sections[0]} ctx={{ selected: '113', onThread: noop }} />)
  if (!sess.includes('aria-expanded') || !sess.includes('group commit')) throw new Error('session rows do not open')
  for (const rid of Object.keys(FIX_ENVELOPES)) {
    const r = mergeReaders(FIX_REGISTRY, { readers: [{ id: rid, state: 'done', took_ms: 10 }] })[0]
    const h = renderToString(<CoreReaderBlock reader={r} env={normEnvelope(FIX_ENVELOPES[rid])} ctx={{}} onRun={noop} />)
    if (!h.includes('By hand') || !h.includes('Copy as text')) throw new Error(`${rid}: no By hand or Copy as text`)
  }
  return renderToString(<CoreMarked cell={{ value: null, state: 'absent', why: 'x' }} />)
})

check('core dump: an investigation\'s link goes to the reader, the one section or the wait root; an old link to the view', () => {
  // the stored link (caseLink) as the place to go to
  if (coreLinkTarget({ kind: 'core', core: 'fx:7412', view: 'locks' }) !== null) throw new Error('an old link names the view alone')
  if (coreLinkTarget(null) !== null) throw new Error('no link')
  const sec = coreLinkTarget({ kind: 'core', core: 'fx:7412', view: 'locks', reader: 'mysql.mdl', section: 1, n: 3 })
  if (sec.reader !== 'mysql.mdl' || sec.section !== 1 || sec.root !== '' || sec.n !== 3) throw new Error(`section: ${JSON.stringify(sec)}`)
  const zero = coreLinkTarget({ reader: 'mysql.mdl', section: 0 })
  if (zero.section !== 0) throw new Error('section 0 is a section')
  const whole = coreLinkTarget({ reader: 'mysql.rowlocks' })
  if (whole.section !== null) throw new Error('no section: the whole reader')
  const bad = coreLinkTarget({ reader: 'mysql.mdl', section: '2' })
  if (bad.section !== null) throw new Error('a section that is not a number is the whole reader')
  const root = coreLinkTarget({ view: 'waits', root: 'thread:7449' })
  if (root.root !== 'thread:7449' || root.reader !== '' || root.section !== null) throw new Error(`root: ${JSON.stringify(root)}`)
  // the reader block: the one section lit, or the whole block
  const r = mergeReaders(FIX_REGISTRY, { readers: [{ id: 'mysql.mdl', state: 'done', took_ms: 10 }] })[0]
  const env = normEnvelope(FIX_ENVELOPES['mysql.mdl'])
  const lit = renderToString(<CoreReaderBlock reader={r} env={env} ctx={{}} onRun={noop} target={{ section: 1, reached: true, n: 1 }} onReached={noop} />)
  if (!lit.includes('data-linked="section-1"') || !lit.includes('id="core-reader-mysql.mdl-s1"')) throw new Error('section 1 not marked')
  const s1 = lit.slice(lit.indexOf('id="core-reader-mysql.mdl-s1"') - 200, lit.indexOf('id="core-reader-mysql.mdl-s1"') + 200)
  if (!s1.includes('ring-2')) throw new Error('section 1 not lit')
  const s0 = lit.slice(lit.indexOf('id="core-reader-mysql.mdl-s0"'), lit.indexOf('id="core-reader-mysql.mdl-s1"'))
  if (s0.includes('ring-2')) throw new Error('section 0 lit too')
  const blk = renderToString(<CoreReaderBlock reader={r} env={env} ctx={{}} onRun={noop} target={{ section: null, reached: true, n: 1 }} onReached={noop} />)
  if (!blk.includes('data-linked="reader"') || !/<section[^>]*ring-2/.test(blk)) throw new Error('whole reader not lit')
  const beyond = renderToString(<CoreReaderBlock reader={r} env={env} ctx={{}} onRun={noop} target={{ section: 9, reached: true, n: 1 }} onReached={noop} />)
  if (!beyond.includes('data-linked="reader"')) throw new Error('a section the result no longer has: the block')
  const none = renderToString(<CoreReaderBlock reader={r} env={env} ctx={{}} onRun={noop} />)
  if (none.includes('data-linked') || /<section[^>]*ring-2/.test(none)) throw new Error('lit without a link')
  // a section of a multi-section reader can be sent on its own
  const send = renderToString(<CoreReaderBlock reader={r} env={env} ctx={{ coreApi: FIXTURE_API, coreId: 'fx:7412' }} onRun={noop} />)
  if ((send.match(/Send this section/g) || []).length !== 2) throw new Error('one Send per section')
  // the wait root
  const wt = renderToString(<CoreWaitTree graph={FIX_WAITS} now={null} onOpen={noop} onEvidence={noop} focusRoot="session:131" onReached={noop} />)
  if (!/data-root="session:131" aria-current="true"/.test(wt)) throw new Error('root line not lit')
  if (/data-root="thread:7449" aria-current/.test(wt)) throw new Error('another root lit')
  const wt0 = renderToString(<CoreWaitTree graph={FIX_WAITS} now={null} onOpen={noop} onEvidence={noop} />)
  if (wt0.includes('aria-current')) throw new Error('lit without a link')
  // the page takes a focus prop, and a workspace without one renders as before
  return renderToString(<CoreWorkspace api={FIXTURE_API} coreId="fx:7412" view="waits" onView={noop} ctx={{}} stack={<div />}
    focus={{ core: 'fx:7412', root: 'thread:7449', n: 1 }} onFocusTaken={noop} />)
})

check('settings: the audit log — newest first, who, when, the action in words, the core, reader and field', () => {
  if (AUDIT_ACTIONS['core.reveal'] !== 'Revealed a masked value') throw new Error('core.reveal in words')
  const d = auditDetail('reader mysql.threadmap, field s1 (statement: IDENTIFIED BY)')
  if (d.reader !== 'mysql.threadmap' || d.field !== 's1' || d.label !== 'statement: IDENTIFIED BY') throw new Error(`detail: ${JSON.stringify(d)}`)
  const d2 = auditDetail('reader any.example, field s3')
  if (d2.reader !== 'any.example' || d2.field !== 's3' || d2.label !== '') throw new Error(`detail without label: ${JSON.stringify(d2)}`)
  if (auditDetail('something else').text !== 'something else') throw new Error('other detail stays text')
  const c = auditCore('6~pxc-1~core.1234')
  if (c.stack !== '6' || c.node !== 'pxc-1' || c.core !== 'core.1234') throw new Error(`core: ${JSON.stringify(c)}`)
  const html = renderToString(<AuditLogTable entries={[
    { id: 2, at: '2026-12-20T10:00:05Z', userId: 1, who: 'owner (API token ci)', action: 'core.reveal', target: '6~pxc-1~core.1234', detail: 'reader mysql.threadmap, field s1 (statement: IDENTIFIED BY)' },
    { id: 1, at: '2026-12-20T09:00:00Z', userId: 1, who: 'owner', action: 'other.thing', target: 'x', detail: 'free text' },
  ]} />)
  for (const want of ['Revealed a masked value', 'owner (API token ci)', 'core.1234', 'pxc-1, stack 6', 'mysql.threadmap', '>s1<', 'statement: IDENTIFIED BY', 'other.thing', 'free text', '<time', 'title="Open this core on the Core dump page"']) {
    if (!html.includes(want)) throw new Error(`missing ${want}`)
  }
  if (html.indexOf('core.1234') > html.indexOf('other.thing')) throw new Error('not in the order given (newest first)')
  // the time hovers the other zone (lib/time.js)
  if (!/<time[^>]*title="[^"]+"/.test(html)) throw new Error('time without its hover')
  if (!renderToString(<AuditLogTable entries={[]} />).includes('Nothing has been written')) throw new Error('empty log')
  const shell = renderToString(<AuditLog load={() => new Promise(noop)} />)
  if (!shell.includes('Audit log') || !shell.includes('Reading the audit log')) throw new Error('loading state')
  return html
})

const T19 = (hms) => `2026-12-19T${hms}.000Z`
const cellOfSt = (c) => c?.value
// a fixture time as the page shows it (local clock), so the checks hold in any time zone
const hm19 = (hms) => { const d = new Date(T19(hms)); return [d.getHours(), d.getMinutes(), d.getSeconds()].map((x) => String(x).padStart(2, '0')).join(':') }
check('core dump: Locks — one queue per object, granted then waiting in order, from each engine\'s lock readers', () => {
  const now = new Date(T19('10:18:04'))
  // MySQL, the mockup's shape (FIX_ENVELOPES) and the readers' own (FIX_MYSQL_READERS)
  const mock = lockQueues(FIX_ENVELOPES, FIX_WAITS, { now }).queues
  const mt = mock.find((q) => q.object === 'TABLE qr_lab.t')
  if (!mt || mt.kind !== 'metadata lock' || mt.granted[0].who !== 'session 97' || mt.waiting.map((w) => `${w.who}:${w.mode}`).join() !== 'session 123:EXCLUSIVE,sessions 124–127:SHARED_READ') throw new Error(`mockup MDL queue ${JSON.stringify(mt)}`)
  if (mt.waiting[0].waited.value !== '600 s') throw new Error(`MDL waited ${JSON.stringify(mt.waiting[0].waited)}`)
  const mr = mock.find((q) => q.kind === 'row lock')
  if (!mr || mr.note.value !== 'id = 412' || mr.note.state !== 'inferred' || mr.waiting[0].who !== 'session 121 · trx 48217' || mr.waiting[0].waited.value !== '789 s') throw new Error(`mockup row queue ${JSON.stringify(mr)}`)
  const real = lockQueues(FIX_MYSQL_READERS, FIX_WAITS, { now }).queues
  if (real[0].waiting.length === 0) throw new Error('queues with waiters are not first')
  const t = real.find((q) => q.object === 'TABLE qr_lab.t')
  if (t.granted.map((g) => `${g.ref}:${g.mode}`).join() !== 'session:97:SHARED_READ,session:123:SHARED_UPGRADABLE') throw new Error(`granted ${t.granted.map((g) => g.ref + g.mode)}`)
  if (t.granted[0].since.state !== 'inferred' || t.granted[0].since.value !== hm19('10:00:31') || t.granted[0].note !== 'fast path') throw new Error(`since of a ticket ${JSON.stringify(t.granted[0])}`)
  if (t.waiting.map((w) => w.ref).join() !== 'session:123,session:124' || !t.waiting[0].note.includes('conn 97 (holds SHARED_READ)')) throw new Error(`waiting ${JSON.stringify(t.waiting)}`)
  if (real.find((q) => q.object === 'USER_LEVEL_LOCK nightly-job')?.kind !== 'user lock') throw new Error('GET_LOCK is not a user lock')
  if (real.find((q) => q.object === 'GLOBAL')?.granted[0].ref !== 'session:113') throw new Error('the global lock is not a queue')
  const rec = real.find((q) => q.kind === 'row lock')
  if (!rec.object.includes('page 5 heap 87') || rec.note.state !== 'absent' || !rec.note.why.includes('innodb_buffer_pool_in_core_file') || rec.waiting[0].pos !== 2) throw new Error(`record queue ${JSON.stringify(rec)}`)
  if (real.find((q) => q.kind === 'innodb table lock')?.granted.length !== 2) throw new Error('InnoDB table locks')
  // every locked record, not only those with a waiter: heap 88 is held by conn 116 and nobody waits
  const held = real.find((q) => q.object === '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 88')
  if (!held || held.kind !== 'row lock' || held.waiting.length || held.granted.map((g) => `${g.ref}:${g.mode}`).join() !== 'session:116:X,REC_NOT_GAP' || held.granted[0].since.state !== 'inferred' || held.note?.state !== 'absent') throw new Error(`held record ${JSON.stringify(held)}`)
  if (rec.granted.length !== 1 || rec.waiting.length !== 1) throw new Error(`the waited-for record is listed twice ${JSON.stringify(rec)}`)
  if (real.indexOf(held) < real.indexOf(rec)) throw new Error('a record nobody waits for came before one with a waiter')
  if (lockQueues(FIX_MYSQL_READERS, FIX_WAITS, { now }).notListed.length) throw new Error('nothing capped, yet notListed')
  // PostgreSQL: relations, tuples and transaction ids
  const pg = lockQueues(FIX_CORE_ENVELOPES['fx:118'], FIX_CORE_WAITS['fx:118']).queues
  const rel = pg.find((q) => q.object === 'relation db=5 rel=16390')
  if (rel.kind !== 'relation' || rel.granted.map((g) => g.who).join() !== 'pid 20381,pid 20470' || rel.waiting.map((w) => `${w.who}:${w.waited.value}`).join() !== 'pid 20451:170 s,pid 20460:168 s') throw new Error(`pg relation ${JSON.stringify(rel)}`)
  if (rel.granted[0].since.state !== 'inferred' || pg[0].object !== 'transactionid xid=7781' || pg[0].kind !== 'transaction id') throw new Error(`pg order ${pg.map((q) => q.object)}`)
  if (pg.find((q) => q.kind === 'tuple')?.granted[0].ref !== 'backend:20470') throw new Error('pg tuple')
  // MongoDB: lock-manager resources; the wait comes from the operation's time, marked inferred
  const mg = lockQueues(FIX_CORE_ENVELOPES['fx:mongod'], FIX_CORE_WAITS['fx:mongod']).queues
  const coll = mg[0]
  if (!coll.object.startsWith('COLLECTION:3218') || coll.granted[0].who !== 'opid 101 conn5' || coll.waiting.map((w) => w.mode).join() !== 'IX,IS' || coll.waiting[0].waited.state !== 'inferred' || coll.waiting[0].waited.value !== '189 s') throw new Error(`mongo queue ${JSON.stringify(coll)}`)
  // Valkey and Galera: none, said why
  if (!lockQueues({}, null, { engine: 'valkey' }).none.includes('Valkey keeps no locks') || !lockQueues({}, null, { engine: 'galera' }).none.includes('Galera keeps no lock queues')) throw new Error('no-locks engines')
  if (coreRefOf('trx 48211 (conn 116)') !== 'session:116' || coreRefOf('locker 9, no operation: a transaction stashed with its session (lsid 6f1c2e0a-9b11)') !== 'session:lsid-6f1c2e0a-9b11' || coreRefOf('20381', 'postgres') !== 'backend:20381') throw new Error('refOf')
  const txt = queuesAsText(real)
  if (!txt.includes('Metadata lock: TABLE qr_lab.t') || !txt.includes('  waiting  #1 EXCLUSIVE  session 123') || !txt.includes('(inferred)')) throw new Error(txt)
  const html = renderToString(<CoreLockQueues envs={FIX_MYSQL_READERS} graph={FIX_WAITS} now={now} focusKey={t.key} onSession={noop} />)
  for (const want of ['Lock queues', '>granted<', '>waiting<', 'Copy as text', `id="lockq-mysql-mdl-TABLE-qr-lab-t"`, 'ring-2', 'Open this session', 'Which row', 'absent']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  if (!renderToString(<CoreLockQueues envs={{}} graph={null} engine="valkey" />).includes('one thread runs every command')) throw new Error('valkey message')
  return html
})

check('core dump: Sessions — longest wait first, a session\'s page with holds, wants, what was read and the verdict\'s words (MySQL, PostgreSQL, MongoDB, Valkey)', () => {
  const now = new Date(T19('10:18:04'))
  const list = sessionList(FIX_MYSQL_READERS, FIX_WAITS, { now })
  if (list[0].ref !== 'session:97' || list[0].kind !== 'idle holder' || list[0].forS !== 1045) throw new Error(`first ${list[0].ref} ${list[0].kind} ${list[0].forS}`)
  const waits = list.map((s) => s.waitS ?? s.forS)
  if (waits.some((w, i) => i > 0 && (w ?? -1) > (waits[i - 1] ?? -1))) throw new Error(`not longest first: ${waits}`)
  const verdict = { paragraph: [{ text: 'Session 97 has been idle in a transaction for 20 minutes and holds the table the ALTER wants.' }, { text: 'Thread 37 is in pwrite64.' }] }
  const d97 = sessionDetail('session:97', FIX_MYSQL_READERS, FIX_WAITS, { now, verdict })
  if (!d97.lead.startsWith('Not waiting for anything') || !d97.lead.includes('behind it') || !d97.lead.includes('Session 97 has been idle') || d97.lead.includes('Thread 37')) throw new Error(`lead 97: ${d97.lead}`)
  const h = d97.holds.find((x) => x.what === 'Metadata lock SHARED_READ on qr_lab.t')
  if (!h || !h.queueKey || !h.note.includes('blocks session 123, session 124')) throw new Error(`holds 97 ${JSON.stringify(d97.holds)}`)
  if (!d97.holds.some((x) => x.what.startsWith('read view') && x.note.includes('history list 1,204'))) throw new Error('the oldest read view is not a hold')
  if (!d97.holds.some((x) => x.what === 'User lock SHARED on USER_LEVEL_LOCK nightly-job')) throw new Error('user lock hold')
  const f = Object.fromEntries(d97.facts.map((x) => [x.label, x]))
  if (!f.Transaction.value.includes(`47102 · started ${hm19('10:00:31')} · REPEATABLE READ`) || f['Last statements'].value !== 'START TRANSACTION → SELECT * FROM qr_lab.t LIMIT 1' || f['Read view'].state !== 'read' || f['User variables'].value !== '@run=nightly') throw new Error(`facts 97 ${JSON.stringify(f)}`)
  if (d97.lwp !== 7501 || !d97.statementNote.startsWith('Last statement, started')) throw new Error('97 thread or note')
  const d123 = sessionDetail('session:123', FIX_MYSQL_READERS, FIX_WAITS, { now })
  if (!d123.wants[0].what.startsWith('Metadata lock EXCLUSIVE on qr_lab.t') || !d123.wants[0].note.includes('position 1') || !d123.lead.startsWith('Waits for a metadata lock')) throw new Error(`123 ${JSON.stringify(d123.wants)} ${d123.lead}`)
  if (d123.facts.find((x) => x.label === 'Changed variables').value !== 'lock_wait_timeout=1800') throw new Error('changed variables')
  const d113 = sessionDetail('session:113', FIX_MYSQL_READERS, FIX_WAITS, { now })
  if (!d113.wants.some((w) => w.what.startsWith('group commit:')) || d113.facts.find((x) => x.label === 'Last statements').state !== 'absent') throw new Error(`113 ${JSON.stringify(d113.wants)}`)
  // record locks nobody waits for are holds too; many collapse per index and mode; the reader's cap is said
  const d116 = sessionDetail('session:116', FIX_MYSQL_READERS, FIX_WAITS, { now })
  if (!d116.holds.some((x) => x.what === 'Record lock X,REC_NOT_GAP on `qr_lab`.`w`.PRIMARY space 12 page 5 heap 88' && x.queueKey && !x.note.includes('blocks'))) throw new Error(`116 holds ${JSON.stringify(d116.holds)}`)
  if (!d116.holds.some((x) => x.what.endsWith('heap 87') && x.note.includes('blocks session 121'))) throw new Error('116 blocking hold')
  const big = JSON.parse(JSON.stringify(FIX_MYSQL_READERS))
  const brl = big['mysql.rowlocks']
  const bsec = brl.sections.find((x) => x.title.startsWith('Record locks held'))
  for (let h = 100; h < 150; h++) bsec.rows.push({ record: `\`qr_lab\`.\`w\`.PRIMARY space 12 page ${6 + (h % 3)} heap ${h}`, trx: 'trx 48211 (conn 116)', mode: 'X', status: 'GRANTED', note: '' })
  brl.facts.record_locks = { records: 2050, listed: 2000, not_listed: 50, cap: 2000 }
  brl.sections.find((x) => x.title === 'Transactions').rows.find((x) => x.trx === '48211').records = 152
  const bq = lockQueues(big, FIX_WAITS, { now })
  if (bq.queues.filter((q) => q.kind === 'row lock').length !== 52 || bq.notListed[0]?.count !== 50 || !bq.notListed[0].text.includes('first 2,000 of 2,050 locked records')) throw new Error(`capped queues ${JSON.stringify(bq.notListed)}`)
  const b116 = sessionDetail('session:116', big, FIX_WAITS, { now })
  const recHolds = b116.holds.filter((x) => x.what.startsWith('Record lock'))
  if (recHolds.filter((x) => x.queueKey).length !== 21 || !recHolds.some((x) => x.queueKey && x.what.endsWith('heap 87'))) throw new Error(`collapsed holds ${recHolds.map((x) => x.what).join(' | ')}`)
  const sum = recHolds.find((x) => /: 31 more records$/.test(x.what))
  if (!sum || !sum.what.startsWith('Record lock X on `qr_lab`.`w`.PRIMARY') || !sum.note.startsWith('on 2 pages')) throw new Error(`summary hold ${recHolds.map((x) => x.what).join(' | ')}`)
  const nl = recHolds.find((x) => x.what.endsWith('not listed'))
  if (!nl || !nl.what.includes('on 100 more records') || !nl.note.includes('locks 152 records')) throw new Error(`not listed hold ${JSON.stringify(nl)}`)
  if (!renderToString(<CoreLockQueues envs={big} graph={FIX_WAITS} now={now} />).includes('50 more are not listed here')) throw new Error('Locks tab does not say the cap')
  // the mockup's shape still reads
  if (!sessionDetail('session:121', FIX_ENVELOPES, FIX_WAITS, {}).wants.some((w) => w.what.startsWith('Record lock X, REC_NOT_GAP'))) throw new Error('121 on the mockup shape')
  // PostgreSQL
  const pl = sessionList(FIX_CORE_ENVELOPES['fx:118'], FIX_CORE_WAITS['fx:118'])
  if (pl[0].ref !== 'backend:20381' || pl[0].kind !== 'idle holder') throw new Error(`pg first ${pl[0].ref}`)
  const p70 = sessionDetail('backend:20470', FIX_CORE_ENVELOPES['fx:118'], FIX_CORE_WAITS['fx:118'])
  if (!p70.wants[0].what.startsWith('Transaction id ShareLock on transactionid xid=7781') || !p70.holds.some((x) => x.what.startsWith('Tuple ExclusiveLock')) || p70.lwp) throw new Error(`pg 20470 ${JSON.stringify(p70)}`)
  const p81 = sessionDetail('backend:20381', FIX_CORE_ENVELOPES['fx:118'], FIX_CORE_WAITS['fx:118'])
  if (p81.holds.length !== 2 || !p81.lead.includes('3 sessions or threads wait behind it') || p81.facts.find((x) => x.label === 'Transaction').value !== `xid 7781 · started ${hm19('09:35:41')}`) throw new Error(`pg 20381 ${JSON.stringify(p81)}`)
  // MongoDB
  const o = sessionDetail('op:102', FIX_CORE_ENVELOPES['fx:mongod'], FIX_CORE_WAITS['fx:mongod'])
  if (!o.wants[0].what.startsWith('Lock-manager resource IX on COLLECTION:3218') || !o.facts.find((x) => x.label === 'Transaction').value.includes('txnNumber 41')) throw new Error(`mongo ${JSON.stringify(o)}`)
  // Valkey
  const vl = sessionList(FIX_CORE_ENVELOPES['fx:valkey'], FIX_CORE_WAITS['fx:valkey'])
  const v = sessionDetail('client:64', FIX_CORE_ENVELOPES['fx:valkey'], FIX_CORE_WAITS['fx:valkey'], { list: vl })
  if (cellOfSt(v.statement) !== 'EVAL "local n=0 while true do n=n+1 end" 1 {bar}k1' || v.chip !== 'running' || !v.lead.includes('a root of the wait graph')) throw new Error(`valkey ${JSON.stringify(v)}`)
  const w = sessionDetail('client:40', FIX_CORE_ENVELOPES['fx:valkey'], FIX_CORE_WAITS['fx:valkey'])
  if (!w.facts.some((x) => x.label === 'Blocked' && x.value.includes('keys [jobs]')) || w.statement.state !== 'inferred') throw new Error(`valkey 40 ${JSON.stringify(w)}`)
  const html = renderToString(<CoreSessionsPage envs={FIX_MYSQL_READERS} graph={FIX_WAITS} verdict={verdict} now={now} selected="97" onSelect={noop} onQueue={noop} onThread={noop} />)
  for (const want of ['aria-pressed="true"', 'longest wait first', 'Session 97', 'idle holder', 'Holds', 'Wants', 'Its queue in Locks', 'Read from the session', 'its stack in the Stack tab', 'START TRANSACTION', 'inferred']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  if ((html.match(/aria-pressed="true"/g) || []).length !== 1) throw new Error('more than one session open')
  for (const [core, title] of [['fx:118', 'Backend pid 20381'], ['fx:mongod', 'Operation 101'], ['fx:valkey', 'Client 40']]) {
    const hh = renderToString(<CoreSessionsPage envs={FIX_CORE_ENVELOPES[core]} graph={FIX_CORE_WAITS[core]} onSelect={noop} />)
    if (!hh.includes(title)) throw new Error(`${core}: no "${title}"`)
  }
  return html
})

check('core dump: Open — Take a core, the cores with their verdict, preparing steps', () => {
  const html = renderToString(<CoresHome data={FIX_CORES} api={FIXTURE_API} onOpen={noop} onRefresh={noop} onByHand={noop} />)
  for (const want of ['Take a core', 'Live core, server keeps running', 'Abort the server now', 'core.mysqld.7412', 'hang, then abort', 'Preparing… 60 %', 'Install the same build', 'role="radiogroup"']) {
    if (!html.includes(want.replace('&', '&amp;'))) throw new Error(`no "${want}"`)
  }
  renderToString(<TakeCore nodes={[]} api={FIXTURE_API} />)
  renderToString(<CoresList cores={[]} />)
  return renderToString(<CorePreparing core={FIX_CORES.cores[5]} />)
})

check('core dump: Wait for the next crash — the third way, an armed node, a core taken at a Packets hit', () => {
  const armed = { ...FIX_CORES.nodes[0], can: { ...FIX_CORES.nodes[0].can, arm: { ok: true } },
    armed: { since: '2026-12-22T10:00:00Z', checked: '2026-12-22T10:05:00Z', ready: false, changed: ['the core size limit of the running server (pid 4242 and its processes) is raised from 0 to unlimited'],
      pending: ['mysqld.service gets LimitCORE=infinity: it applies when the unit next starts'], warnings: ['mysqld runs without core-file: a crash leaves no core until it restarts with it'],
      caught: [{ path: '/var/lib/systemd/coredump/core.mysqld.27.x.4100.1797927541000000.zst', bytes: 9e8, at: '2026-12-22T10:04:00Z', collecting: true }] } }
  const html = renderToString(<TakeCore nodes={[armed]} api={FIXTURE_API} />) + renderToString(<CoreArmed node={armed} api={FIXTURE_API} />)
  for (const want of ['Wait for the next crash', 'armed, not ready', 'At the next restart:', 'Stop waiting', 'without core-file', 'collected into the list']) {
    if (!html.includes(want)) throw new Error(`no "${want}"`)
  }
  const hit = renderToString(<PktHitCore core={{ state: 'taken', label: 'ps-01', hit: 1, afterMs: 2400, message: 'live core written to /var/crash/core.mysqld.4242.1', coreId: '1~ps-01~core.mysqld.4242.1' }} />)
  if (!hit.includes('2.4 s after hit 1') || !hit.includes('Open the core')) throw new Error('the core at the hit')
  const at = renderToString(<CoreTakenBy link={{ source: 'packets', captureId: 'cap-1', text: 'Taken at the Packets hit "MySQL error 1213" (capture cap-1): a live core of ps-01' }} />)
  if (!at.includes('Open the capture') || !at.includes('capture cap-1')) throw new Error('the Overview names the capture')
  return html
})

check('core dump: Upload a core — pickers, the check (build id, missing libraries), Analyse needs a client', () => {
  const api = { ...FIXTURE_API, uploads: () => Promise.resolve({ uploads: [], limit: 32 << 30 }), upload: () => Promise.resolve({}), removeUpload: () => Promise.resolve({}) }
  const home = renderToString(<CoresHome data={FIX_CORES} api={api} onOpen={noop} onRefresh={noop} onByHand={noop} />)
  if (!home.includes('Upload a core')) throw new Error('no Upload a core on the Cores home')
  const up = renderToString(<UploadCore api={api} />)
  for (const want of ['Collector bundle', 'Core and binary', 'dbcanvas-core-collect.sh', 'role="radiogroup"']) {
    if (!up.includes(want)) throw new Error(`upload: no "${want}"`)
  }
  const rec = { state: 'done', host: 'db7', masked: 2, notes: ['the build was told by hand'],
    check: { core: 'core.mysqld.5530', bytes: 6.2e9, arch: 'amd64', signal: 'SIGSEGV', buildIdMatch: false, coreBuildId: 'aaaa', binaryBuildId: 'bbbb', binary: 'usr/sbin/mysqld', exe: '/usr/sbin/mysqld', libraries: 3, objects: 5, missing: ['/usr/lib64/libssl.so.3', '/usr/lib64/libcrypto.so.3'] },
    build: { product: 'ps', version: '8.0.43-34.1', os: 'oraclelinux', osVersion: '9', arch: 'amd64', coreDir: '/srv/coredumps/dbcanvas/upload-db7/cores' } }
  const res = renderToString(<CoreUploadResult rec={rec} />)
  for (const want of ['not</b> the one that wrote this core', '2 libraries', '/usr/lib64/libssl.so.3', '2 values masked', 'Percona Server 8.0.43-34.1']) {
    if (!res.includes(want)) throw new Error(`result: no "${want}"`)
  }
  if (coreUploadKey('options', 'C:\\etc\\my cnf') !== 'options--my-cnf' || coreUploadKey('core', 'x') !== 'core') throw new Error('upload keys differ from the server')
  const list = renderToString(<CoresList cores={[{ id: 'upload~up-1~core.1', stackId: 0, name: 'core.1', how: 'uploaded', state: 'new', node: 'upload from db7', upload: { id: 'up-1', check: { buildIdMatch: false, missing: ['/lib/x.so'] } } }]} onOpen={noop} onAnalyse={noop} onRemoveUpload={noop} />)
  for (const want of ['uploaded', 'Remove', 'binary of another build', '1 library missing']) {
    if (!list.includes(want)) throw new Error(`list: no "${want}"`)
  }
  if (list.includes('>core.1</button>')) throw new Error('an uploaded core no client mounts cannot be opened')
  return renderToString(<CoreNeedsClient need={{ error: 'core.1 needs an analysis client built for Percona Server 8.0.43', where: { coreDir: '/x', libDir: '/y' } }} />)
})

check('core dump: an uploaded core — no fitting client, a stand-in, a failure with its reason, correcting the build', () => {
  const up = (fit) => ({ id: 'up-1', fields: { os: 'ubuntu', osVersion: '24.04' }, build: { product: 'ps', version: '8.4.13-13-1', arch: 'arm64' }, fit })
  const row = (o) => renderToString(<CoresList cores={[{ id: 'x', stackId: 0, name: 'core.mysqld.7', how: 'uploaded', node: 'upload from db7', ...o }]} onAnalyse={noop} onRemoveUpload={noop} onCorrect={noop} />)
  const no = row({ state: 'new', upload: up({ ok: false, server: 'Ubuntu 20.04', text: 'The server ran Ubuntu 20.04, and there is no image of it.' }) })
  if (!no.includes('The server ran Ubuntu 20.04') || !no.includes('No fitting client') || no.includes('>Analyse<')) throw new Error('a core no client fits offers Analyse')
  const stand = row({ state: 'new', upload: up({ ok: true, standIn: true, server: 'Red Hat Enterprise Linux 9.6', client: 'Oracle Linux 9', text: 'why' }) })
  if (!stand.includes('Oracle Linux 9 stands in for Red Hat Enterprise Linux 9.6') || !stand.includes('>Analyse<')) throw new Error('the stand-in is not named')
  const failed = row({ state: 'failed', stackId: 3, why: 'Build the analysis client: the image is not on this host', upload: up({ ok: true }) })
  for (const want of ['Build the analysis client: the image is not on this host</div>', 'Try again', 'Correct the build', 'Remove']) if (!failed.includes(want)) throw new Error(`failed: no "${want}"`)
  const two = row({ state: 'ready', stackId: 3, name: 'core.mysqld.7-2', file: 'core.mysqld.7', upload: up({ ok: true }) })
  if (!two.includes('core.mysqld.7-2') || !two.includes('a core of that name is on this analysis client already')) throw new Error('the second core of one name')
  const other = row({ state: 'ready', stackId: 3, build: 'aa', buildIdMatch: false, otherBuild: true, upload: up({ ok: true }) })
  if (row({ state: 'ready', stackId: 3, build: 'aa', buildIdMatch: false, upload: up({ ok: true }) }).includes('another build than')) throw new Error('a build id that is not known yet is called another build')
  if (!other.includes('another build than the one that wrote this core') || two.includes('another build than')) throw new Error('a client of another build is not said')
  const systems = [{ id: 'rhel', label: 'RHEL, Rocky Linux', versions: ['10', '9', '8'] }, { id: 'ubuntu', label: 'Ubuntu', versions: ['24.04', '22.04'] }]
  const c = renderToString(<CoreCorrectBuild core={{ name: 'core.mysqld.7', state: 'failed', why: 'no image', upload: up({ ok: true, server: 'Ubuntu 24.04' }) }} api={FIXTURE_API} initialSystems={systems} />)
  for (const want of ['It failed:', 'no image', 'RHEL, Rocky Linux', '22.04', 'A core is best read on the operating system', 'Analyse with this build']) if (!c.includes(want)) throw new Error(`correct: no "${want}"`)
  return c
})

check('core dump: By hand per engine, tabs, and the workspace before its data', () => {
  const html = renderToString(<CoreByHand registry={FIX_REGISTRY} api={FIXTURE_API} engine="galera" />)
  for (const want of ['role="tablist"', 'galera.state', '/api/gdb/kit?engine=galera', 'On another machine, without DBCanvas']) {
    if (!html.includes(want.replace(/&/g, '&amp;').replace(/’/g, '’'))) throw new Error(`no "${want}"`)
  }
  const tabs = renderToString(<CoreTabs views={coreViewsFor(mergeReaders(FIX_REGISTRY, FIX_READERS['fx:2291']))} view="cluster" onView={noop} />)
  if (!tabs.includes('Cluster') || !tabs.includes('aria-selected="true"')) throw new Error('tabs')
  return renderToString(<CoreWorkspace api={FIXTURE_API} coreId="fx:7412" view="overview" onView={noop} ctx={{}} stack={<div>stack</div>} />)
})

// Next steps: a plan goes to Scratchboard as the text a person would paste; a finished fill opens
// its rows in Explorer on the same node, for the SQL engines.
check('next steps: an EXPLAIN as text the EXPLAIN reader reads, and the rows of a fill in Explorer', () => {
  // Every form Explorer can come back with has to be one the reader (lib/scratch/explain.js)
  // parses, or "Read it in Scratchboard" opens a card that says it cannot.
  const reads = (what, text) => {
    const r = parseExplainPlan(text)
    if (r.error) throw new Error(`${what}: ${r.error}\n${text}`)
    return text
  }
  const json = reads('MySQL JSON', planText({ payload: { query_block: { select_id: 1, table: { table_name: 't', access_type: 'ALL', rows_examined_per_scan: 5000 } } } }))
  // MySQL 9 prints the version-2 plan wrapped in query_plan; 8.4 with the variable set prints it bare.
  const v2 = { operation: 'Sort: t.a', access_type: 'sort', inputs: [{ operation: 'Table scan on t', access_type: 'table', table_name: 't', estimated_rows: 5000, estimated_total_cost: 505 }] }
  reads('MySQL 9 JSON (query_plan)', planText({ payload: { query: '/* select#1 */ select 1', query_plan: v2, query_type: 'select', json_schema_version: '2.0' } }))
  reads('MySQL JSON v2 (bare)', planText({ payload: v2 }))
  const wrapped = parseExplainPlan(JSON.stringify({ query: 'select 1', query_plan: v2 }))
  if (wrapped.nodes.length !== 2 || !wrapped.summary.some(([k]) => k === 'Query')) throw new Error(`MySQL 9 plan read as ${JSON.stringify(wrapped.summary)} with ${wrapped.nodes.length} node(s)`)
  // MongoDB explain(): a find's winning plan, and a pipeline whose first stage is the cursor.
  const mfind = parseExplain(JSON.stringify({ queryPlanner: { namespace: 'shop.orders', winningPlan: { stage: 'SORT', sortPattern: { at: -1 }, inputStage: { stage: 'COLLSCAN', filter: { status: { $eq: 'open' } }, direction: 'forward' } }, rejectedPlans: [] } }))
  if (mfind.error || mfind.nodes.length !== 2) throw new Error(`MongoDB find plan: ${mfind.error || mfind.nodes.length + ' node(s)'}`)
  if (!mfind.findings.some((f) => /COLLSCAN/.test(f.text)) || !mfind.findings.some((f) => /Blocking sort/.test(f.text))) throw new Error('a COLLSCAN under a SORT must be reported as both')
  const mix = parseExplain(JSON.stringify({ queryPlanner: { namespace: 'shop.orders', winningPlan: { isCached: false, queryPlan: { stage: 'FETCH', inputStage: { stage: 'IXSCAN', indexName: 'status_1', keyPattern: { status: 1 } } }, slotBasedPlan: {} } }, executionStats: { nReturned: 3, totalDocsExamined: 3, totalKeysExamined: 3, executionTimeMillis: 1 } }))
  if (mix.error || mix.nodes[1].index !== 'status_1' || mix.findings.some((f) => /COLLSCAN/.test(f.text))) throw new Error(`MongoDB index plan (7.0 shape): ${mix.error || JSON.stringify(mix.findings)}`)
  const magg = parseExplain(JSON.stringify({ stages: [{ $cursor: { queryPlanner: { namespace: 'shop.orders', winningPlan: { stage: 'COLLSCAN' } } } }, { $group: { _id: '$status', n: { $sum: 1 } } }] }))
  if (magg.error || magg.nodes.length !== 2 || !/\$group/.test(magg.nodes[0].type)) throw new Error(`MongoDB aggregate plan: ${magg.error || magg.nodes.map((n) => n.type).join(' > ')}`)
  reads('PostgreSQL JSON', planText({ payload: [{ Plan: { 'Node Type': 'Seq Scan', 'Relation Name': 't', 'Total Cost': 100, 'Plan Rows': 5000, 'Plan Width': 4 } }] }))
  const tree = reads('FORMAT=TREE', planText({ columns: [{ name: 'EXPLAIN' }], rows: [['-> Table scan on t  (cost=505 rows=5000)']] }))
  const tab = reads('tabular EXPLAIN', planText({
    columns: ['id', 'select_type', 'table', 'partitions', 'type', 'possible_keys', 'key', 'key_len', 'ref', 'rows', 'filtered', 'Extra'].map((name) => ({ name })),
    rows: [[1, 'SIMPLE', 't', null, 'ALL', null, null, null, null, 5000, '100.00', 'Using where']],
  }))
  if (!tab.startsWith('| id | select_type |') || !tab.includes('| NULL |')) throw new Error(tab)
  reads('PostgreSQL text', planText({ columns: [{ name: 'QUERY PLAN' }], rows: [['Seq Scan on t  (cost=0.00..100.00 rows=5000 width=4)'], ['  Filter: (a > 1)']] }))
  if (viewRowsFn({ engine: 'mongodb', stackId: 1, nodeId: 'rs' }, 'db', { table: 'c' })) throw new Error('a MongoDB fill offers SQL rows')
  globalThis.sessionStorage?.clear?.()
  const go = viewRowsFn({ engine: 'mysql', stackId: 3, nodeId: 'ps-01' }, 'shop', { table: 'orders' })
  if (typeof go !== 'function') throw new Error('a MySQL fill has no "view the rows"')
  return json + tree + tab
})

// One title per page. The Diagnose tools sit under the workspace's h1 and draw none of their own;
// a page without its own title gets PageHead — drawn, or for a canvas page read by screen readers.
check('page titles: the Diagnose tools draw no h1, PageHead draws exactly one', () => {
  for (const [name, Page] of [['Core dump', CoreDumpAnalyzer], ['FTDC', FTDCSummary], ['Kubernetes', K8sStates], ['Operator debugger', OperatorDebugger], ['pt-stalk', StalkSummaryPage]]) {
    if (/<h1/.test(renderToString(<Page />))) throw new Error(`${name} still draws its own h1 under the Diagnose head`)
  }
  const shown = renderToString(<PageHead title="Benchmark" subtitle="OLTP and OLAP throughput and latency" />)
  if ((shown.match(/<h1/g) || []).length !== 1 || !shown.includes('OLTP and OLAP')) throw new Error(shown)
  const hidden = renderToString(<PageHead title="Kanban" srOnly />)
  if (!/<h1 class="sr-only">Kanban<\/h1>/.test(hidden)) throw new Error(hidden)
  return shown + hidden
})
check('core dump: header', () =>
  renderToString(<GdbHeader targets={[gdbTargetFx]} value="1/lc1" onChange={noop}
    state={gdbStateFx} busy="" onClose={noop} onRefresh={noop} />))
check('core dump: nothing to analyse', () => renderToString(<GdbNoTargets />))
const gdbVerdictFx = {
  class: 'stack-exhaustion',
  headline: 'The thread ran out of stack: fts_ast_visit_sub_exp recursed 212 times without a depth limit.',
  why: 'fts_query_visitor → fts_ast_visit → fts_ast_visit → fts_ast_visit → fts_ast_visit_sub_exp is a '
    + '5-frame cycle that repeats 212 times, 1060 of the stack\'s 1085 frames. The signal landed in '
    + '_int_malloc only because an allocation was the first thing to touch the guard page.',
  evidence: [
    'the stack is 1085 frames deep',
    '1060 of them are one repeating 5-frame cycle: fts_query_visitor → fts_ast_visit → fts_ast_visit → fts_ast_visit → fts_ast_visit_sub_exp',
    'the signal is SIGSEGV and the faulting frame is _int_malloc, in the C library',
    'the recursion was started by fts_query at frame #1068, working on query_str',
  ],
  depth: 1085,
  cycle: ['fts_query_visitor', 'fts_ast_visit', 'fts_ast_visit', 'fts_ast_visit', 'fts_ast_visit_sub_exp'],
  repeats: 212,
  trigger: {
    frame: 1068, func: 'fts_query(trx_t*, dict_index_t*, uint, char const*, ulint, fts_result_t**, ulonglong)',
    where: 'fts0que.cc:3760', name: 'query_str', value: '+(+(+(+(+(+(+(', extra: 'query_len = 2748',
  },
}

check('core dump: the verdict — what went wrong and why', () => {
  const html = renderToString(<GdbSummary state={{ ...gdbStateFx, verdict: gdbVerdictFx }}
    frames={gdbFramesFx} core={gdbCoresFx[0]} />)
  // The three things a stack alone does not tell you.
  if (!html.includes('ran out of stack')) throw new Error('the crash class is not named')
  if (!html.includes('1085')) throw new Error('the real stack depth is not shown')
  if (!html.includes('query_len = 2748')) throw new Error('the triggering input is not shown')
  if (!html.includes('frame #1068')) throw new Error('where the trigger was found is not shown')
  return 'ok'
})
check('core dump: with no verdict it still says what is known', () => {
  const html = renderToString(<GdbSummary state={gdbStateFx} frames={gdbFramesFx} core={gdbCoresFx[0]} />)
  if (!html.includes('SIGSEGV')) throw new Error('the signal is not shown without a verdict')
  return 'ok'
})

check('core dump: the summary in every state', () => {
  for (const status of ['idle', 'loading', 'error', 'ready']) {
    renderToString(<GdbSummary state={{ ...gdbStateFx, status, detail: 'x' }}
      frames={gdbFramesFx} core={gdbCoresFx[0]} />)
  }
  // A core from a different build must be called out — that is the failure that produces a
  // plausible, wrong stack rather than no stack.
  const html = renderToString(<GdbSummary state={gdbStateFx} frames={gdbFramesFx} core={gdbCoresFx[1]} />)
  if (!html.includes('different build')) throw new Error('a build-id mismatch is not reported')
  if (!html.includes('could not be')) throw new Error('missing objects are not reported')
  return 'ok'
})
check('core dump: core list with its verdicts', () =>
  renderToString(<GdbCores cores={gdbCoresFx} open={gdbCoresFx[0].name} busy=""
    target={gdbTargetFx} onOpen={noop} />))
check('core dump: core list with nothing mounted', () =>
  renderToString(<GdbCores cores={[]} open="" busy="" target={gdbTargetFx} onOpen={noop} />))
check('core dump: threads', () =>
  renderToString(<GdbThreads threads={gdbStateFx.threads} selected="2" signalThread="1" signal="SIGSEGV" onSelect={noop} />))
check('core dump: the stack, with recursion collapsed', () => {
  const html = renderToString(<GdbStack frames={gdbFramesFx} selected={0} onSelect={noop}
    more busy="" state={gdbStateFx} onMore={noop} />)
  if (!html.includes('140')) throw new Error('a collapsed frame does not show its repeat count')
  return 'ok'
})
check('core dump: an empty stack explains itself', () =>
  renderToString(<GdbStack frames={[]} selected={0} onSelect={noop} more={false} busy="" state={{}} onMore={noop} />))
check('core dump: frame variables', () =>
  renderToString(<GdbVars frame={gdbFramesFx[4]} vars={[
    { name: 'oper', type: 'fts_ast_oper_t', value: 'FTS_EXIST', arg: true },
    { name: 'node', type: 'fts_ast_node_t *', value: '0x7602d0001234', arg: true },
    { name: 'state', type: 'fts_query_t *', value: '0x7602d0005678' },
  ]} />))
check('core dump: a frame with no symbols says why', () => {
  const html = renderToString(<GdbVars frame={gdbFramesFx[0]} vars={[]} />)
  if (!/No arguments or locals/.test(html)) throw new Error('an empty frame does not explain itself')
  // Not read yet is a different sentence from "there are none", and they look identical as an
  // empty list — gdb takes seconds over a frame the first time it is asked.
  const pending = renderToString(<GdbVars frame={gdbFramesFx[0]} vars={null} />)
  if (!/Reading this frame/.test(pending)) throw new Error('a pending read claims the frame is empty')
  return 'ok'
})
check('core dump: the terminal recipe is offered once a core is open', () => {
  // The line comes from the server (app/gdbcore.go) with this node's own paths in it; what the
  // page owes it is that it is there to copy, and readable when opened.
  const recipe = [
    'docker exec -it dbcanvas-12-linuxclient-01 gdb -nx \\',
    '  -ex "set sysroot /sysroot" \\',
    '  -ex "set solib-search-path /sysroot:/sysroot/lib64" \\',
    '  /sysroot/mysqld /coredumps/core.1234',
  ].join('\n')
  const html = renderToString(<GdbRecipe recipe={recipe} />)
  if (!/Run this in your own terminal/.test(html)) throw new Error('the recipe is not offered')
  if (!/Copy/.test(html)) throw new Error('there is nothing to copy it with')
  // Collapsed by default — the page is the thing you are reading; this is for when it is not.
  if (html.includes('set solib-search-path')) throw new Error('the command should start collapsed')
  // And no core open means no offer, rather than an empty box or a line with holes in it.
  if (renderToString(<GdbRecipe recipe="" />) !== '') throw new Error('an empty recipe still rendered')
  if (renderToString(<GdbRecipe />) !== '') throw new Error('a missing recipe still rendered')
  return 'collapsed, copyable'
})

check('core dump: a gdb snippet shows its commands and a copy, collapsed by default', () => {
  const html = renderToString(<GdbSnippet label="the sessions" code={GDB_SNIPPETS.sessions} />)
  if (!/gdb — how the sessions was read/.test(html)) throw new Error('the section is not labelled')
  // Collapsed, so the body (and its Copy) is not in the markup until opened.
  if (html.includes('Global_THD_manager')) throw new Error('the snippet should start collapsed')
  return html
})

check('core dump: the Server tab says what the Overview says of a hang, and no build id is no other build', () => {
  const data = { meta: { version: '8.4.13-13' }, sessions: [], innodb: { transactions: [] }, binlog: {}, errorLog: [] }
  const st = { status: 'ready', core: 'c', signal: 'SIGABRT', verdict: { headline: 'SIGABRT — Aborted', fault: true } }
  const html = (overview) => renderToString(<GdbServerState state={st} busy={false} data={data} error="" onThread={noop} overview={overview} />)
  const hung = html({ class: 'hang-abort', line: 'Hung, then aborted: 36 sessions wait for the log flusher' })
  if (!hung.includes('Hung, then aborted: 36 sessions') || hung.includes('genuine crash')) throw new Error('the Server tab contradicts the Overview')
  if (!html({ class: 'signal', line: 'The process stopped on SIGABRT.' }).includes('genuine crash')) throw new Error('a crash is no longer called one')
  const cores = [{ name: 'core.1', size: 1, buildId: 'aa', buildIdMatch: false }]
  const row = (target) => renderToString(<GdbCores cores={cores} open="" busy="" target={target} onOpen={noop} />)
  if (row({ buildId: '' }).includes('different build')) throw new Error('an unknown build id is called another build')
  if (!row({ buildId: 'bb' }).includes('different build')) throw new Error('another build is not marked')
  return hung
})

check('core dump: every server-state section carries its own gdb', () => {
  const data = {
    meta: { product: 'pxc', version: '8.0.27-18.1', startTime: 1791882731 },
    sessions: [{ threadId: 18, command: 'Query', state: 'starting', query: 'ALTER USER CURRENT_USER()' }],
    innodb: { historyListLength: 10, transactions: [] },
    binlog: { file: './binlog.000007', position: 736 },
    errorLog: [{ ts: 1791882732000000, prio: 3, subsys: 'WSREP', message: 'guard' }],
    wsrep: { ready: true, clusterStatus: 'Primary', clusterSize: 3, nodeName: 'pxc-2', sstMethod: 'xtrabackup-v2' },
  }
  const html = renderToString(<GdbServerState state={{ status: 'ready', core: 'c' }} busy={false} data={data} error="" onThread={noop} />)
  for (const label of ['these tiles', 'the cluster card', 'InnoDB transactions', 'the sessions', 'the error log']) {
    // Plural labels read "were": "how these tiles was read" was on the page for months.
    if (!html.includes(`gdb — how ${label} was read`) && !html.includes(`gdb — how ${label} were read`)) throw new Error(`no gdb disclosure for ${label}`)
    if (html.includes('these tiles was read') || html.includes('the sessions was read')) throw new Error('a plural label is read with "was"')
  }
  return html
})

// ---- what `thread apply all bt` becomes here ---------------------------------
//
// The command prints one stack per thread and most of them are the same stack — every idle worker
// in a pool parked in the same wait. The fixture is that shape: the crashed thread, plus three
// threads with identical stacks that have to fold into one row.
const gdbStacksFx = [
  { thread: '1', target: 'Thread 0x7602d8112700 (LWP 9756)', signal: true, depth: 1085, more: true,
    frames: gdbFramesFx },
  ...['4', '5', '6'].map((id) => ({
    thread: id, name: 'ib_io_rd', target: `Thread 0x76 (LWP 97${id}0)`, depth: 3,
    frames: [
      { level: 0, addr: '0x7602eb0f7', func: 'pthread_cond_wait', from: '/lib64/libpthread.so.0' },
      { level: 1, addr: '0x1f0f0f0', func: 'os_event_wait_low(os_event_t, long)', file: '/src/os/os0event.cc', line: 419 },
      { level: 2, addr: '0x1f0f0f8', func: 'io_handler_thread(ulint)', file: '/src/srv/srv0start.cc', line: 300 },
    ],
  })),
]

check('core dump: every thread at once, with identical stacks folded', () => {
  const groups = groupThreadStacks(gdbStacksFx)
  if (groups.length !== 2) throw new Error(`three identical stacks did not fold: ${groups.length} groups`)
  if (!groups[0].signal) throw new Error('the signalled thread is not first')
  if (groups[1].threads.length !== 3) throw new Error('the idle threads did not group')
  const html = renderToString(<GdbAllThreads stacks={gdbStacksFx} selected="1" onThread={noop} />)
  // The signalled thread's stack is open, because it is the one the view was opened for.
  if (!html.includes('took the signal')) throw new Error('the signalled thread is not marked')
  if (!html.includes('_int_malloc')) throw new Error("the signalled thread's frames are not expanded")
  // And the group of three is one row until asked for.
  if (!html.includes('3×')) throw new Error('the group does not say how many threads share the stack')
  // Not yet loaded is a different thing from empty.
  const loading = renderToString(<GdbAllThreads stacks={null} onThread={noop} />)
  if (!/Reading every thread/.test(loading)) throw new Error('a pending fetch does not say so')
  return `${groups.length} groups from ${gdbStacksFx.length} threads`
})

check('core dump: every stack copies out as text for a ticket', () => {
  const text = threadStacksAsText(gdbStacksFx)
  if (!text.includes('Thread 1')) throw new Error('a thread header is missing')
  if (!text.includes('took the signal')) throw new Error('the signalled thread is not marked in the text')
  if (!text.includes('#4  fts_query_visitor')) throw new Error('frames are not rendered')
  if (!text.includes('[x140]')) throw new Error('a collapsed cycle loses its count in the text')
  return `${text.split('\n').length} lines`
})

check('core dump: `bt full` puts each frame\'s locals under it', () => {
  const html = renderToString(<GdbFrameLocals vars={[
    { name: 'node', type: 'fts_ast_node_t *', value: '0x7602d0001234', arg: true },
    { name: 'state', type: 'fts_query_t *', value: '0x7602d0005678' },
  ]} />)
  if (!html.includes('node')) throw new Error('an argument is missing')
  if (!html.includes('0x7602d0005678')) throw new Error('a local is missing')
  // Not loaded yet and nothing to load are different sentences.
  if (!/reading/.test(renderToString(<GdbFrameLocals />))) throw new Error('a pending read does not say so')
  if (!/no arguments or locals/.test(renderToString(<GdbFrameLocals vars={[]} />))) {
    throw new Error('an empty frame does not explain itself')
  }
  return 'ok'
})

check('core dump: the stack panel offers both views and `full`', () => {
  const html = renderToString(<GdbStack frames={gdbFramesFx} selected={0} onSelect={noop}
    more={false} busy="" state={gdbStateFx} onMore={noop}
    mode="thread" onMode={noop} onLocals={noop} locals={false} frameVars={{}} onThread={noop} />)
  if (!html.includes('All threads')) throw new Error('there is no way to reach the other threads')
  if (!html.includes('full')) throw new Error('`bt full` is not offered')
  // In all-threads mode the frames of the selected thread are not what is shown.
  const all = renderToString(<GdbStack frames={gdbFramesFx} selected={0} onSelect={noop}
    more={false} busy="" state={gdbStateFx} onMore={noop}
    mode="all" onMode={noop} stacks={gdbStacksFx} onThread={noop} />)
  if (!all.includes('os_event_wait_low')) throw new Error('the all-threads view is not rendering stacks')
  return 'ok'
})

// ---- values you can open -----------------------------------------------------

check('core dump: a value says what it reads as, and opens when it has something inside', () => {
  // gdb's pretty-printers are off, so a std::string arrives as its allocator internals with the
  // text buried in the middle. The text is the part a reader wants first.
  const raw = '{static npos = 18446744073709551615, _M_dataplus = {_M_p = 0x79018c404470 "audit_file.log"}, '
    + '_M_string_length = 14}'
  if (valueSummary(raw) !== 'audit_file.log') throw new Error('the readable part of a std::string is not found')
  if (valueSummary('<optimized out>') !== '') throw new Error('a value with no text invented one')
  if (!canExpand({ value: raw })) throw new Error('a struct is not openable')
  if (!canExpand({ value: '0x38f822e0' })) throw new Error('a pointer is not openable')
  if (canExpand({ value: '0x0' })) throw new Error('a null pointer offered to open')
  if (canExpand({ value: '<optimized out>' })) throw new Error('an optimised-out value offered to open')

  const html = renderToString(<GdbVarNode node={{ name: 'file_name', value: raw, expr: 'file_name' }}
    onExpand={() => Promise.resolve([])} onWatch={noop} />)
  if (!html.includes('audit_file.log')) throw new Error('the readable value is not shown')
  if (!html.includes('file_name')) throw new Error('the name is not shown')
  // A value with nothing inside it gets no chevron to click.
  const flat = renderToString(<GdbVarNode node={{ name: 'len', value: '14', expr: 'len' }}
    onExpand={() => Promise.resolve([])} onWatch={noop} />)
  if (flat.includes('Open this value')) throw new Error('a scalar offered to open')
  return 'ok'
})

check('core dump: the frame panel renders values as a tree', () => {
  const html = renderToString(<GdbVars frame={gdbFramesFx[4]} onExpand={() => Promise.resolve([])} onWatch={noop}
    vars={[
      { name: 'oper', type: 'fts_ast_oper_t', value: 'FTS_EXIST', arg: true },
      { name: 'node', type: 'fts_ast_node_t *', value: '0x7602d0001234', arg: true },
      { name: 'state', type: 'fts_query_t *', value: '0x7602d0005678' },
    ]} />)
  if (!html.includes('Arguments') || !html.includes('Locals')) throw new Error('the two groups are gone')
  if (!html.includes('Open this value')) throw new Error('a pointer is not openable in the panel')
  return 'ok'
})

// ---- what was evaluated ------------------------------------------------------

check('core dump: the summary says what was evaluated and what was in it', () => {
  const html = renderToString(<GdbCrashState
    fault={{
      addr: '0x0', code: 1, codeText: 'the address is not mapped at all',
      note: 'a null pointer was dereferenced — the object was never there, rather than being wrong',
      through: { name: 'this', value: '0x0', offset: 0, frame: 6, func: 'temptable::Table::number_of_rows() const', arg: true },
    }}
    state={{
      frame: 6, func: 'temptable::Table::number_of_rows() const',
      file: '/usr/src/debug/percona-server-8.0.30-22/storage/temptable/include/temptable/table.h',
      path: '/usr/src/debug/percona-server-8.0.30-22/storage/temptable/include/temptable/table.h',
      line: 190, text: '    return m_rows.size();', before: ['  size_t Table::number_of_rows() const {'],
      vars: [{ name: 'this', type: 'const temptable::Table *', value: '0x0', arg: true }],
    }}
    onExpand={() => Promise.resolve([])} onWatch={noop} />)
  if (!html.includes('0x0')) throw new Error('the faulting address is not shown')
  if (!html.includes('not mapped')) throw new Error('what si_code means is not shown')
  if (!html.includes('return m_rows.size();')) throw new Error('the line of code is not shown')
  if (!html.includes('190')) throw new Error('the line number is not shown')
  if (!html.includes('this')) throw new Error('the state the line was reading is not shown')
  // Nothing to say is no block at all, rather than an empty one.
  if (renderToString(<GdbCrashState />) !== '') throw new Error('an empty state still rendered')
  return 'ok'
})

check('core dump: a source file that is not on the node says which kind of missing it is', () => {
  const frame = { level: 12, func: 'std::filesystem::directory_iterator::directory_iterator',
    file: '/opt/rh/gcc-toolset-12/root/usr/include/c++/12/bits/fs_dir.h', line: 386 }
  const html = renderToString(<GdbSource frame={frame} source={{
    error: 'fs_dir.h is a C++ standard library header from the toolchain the server was built with, '
      + 'which is not installed on this node — the frame\'s arguments and locals on the right are '
      + 'what this frame has to show',
  }} />)
  if (!html.includes('standard library header')) throw new Error('the reason is not explained')
  // And the path that was looked for is still on screen, because it is the thing to check.
  if (!html.includes('gcc-toolset-12')) throw new Error('the path it looked for is not shown')
  return 'ok'
})

check('core dump: the source of the selected frame is the whole file', () => {
  const frame = { level: 6, func: 'temptable::Table::number_of_rows', file: '/usr/src/debug/percona-server-8.0.30-22.1.el9.x86_64/percona-server-8.0.30-22/storage/temptable/include/temptable/table.h', line: 190 }
  // What the server sends now: the file from line 1, not a window around the frame.
  const lines = Array.from({ length: 400 }, (_, i) => `  // line ${i + 1}`)
  lines[189] = '    return m_rows.size();'
  const html = renderToString(<GdbSource frame={frame} source={{ from: 1, line: 190, file: frame.file, lines }} />)
  if (!html.includes('return m_rows.size();')) throw new Error('the source line is not shown')
  // Numbered from `from`, so the frame's line carries the frame's number and the
  // rest of the file is where it actually is.
  if (!/>190</.test(html)) throw new Error('the gutter does not number the lines')
  if (!/>1</.test(html) || !/>400</.test(html)) throw new Error('the pane is not showing the whole file')
  if (!html.includes('400 lines')) throw new Error('the header does not say how long the file is')
  // The rows are cheap off screen, which is what makes a whole file affordable.
  if (!html.includes('content-visibility:auto')) throw new Error('rows lost their content-visibility')
  // A file past the read cap says so rather than just ending.
  const cut = renderToString(<GdbSource frame={frame} source={{ from: 1, line: 2, file: frame.file, lines, truncated: true }} />)
  if (!/cut off here/.test(cut)) throw new Error('a truncated file does not say it was cut')
  return `${lines.length} lines`
})
check('core dump: a frame with no source says which kind of gap it is', () => {
  renderToString(<GdbSource frame={{ level: 0, func: '_int_malloc', from: '/lib64/libc.so.6' }} source={null} />)
  return renderToString(<GdbSource frame={{ level: 5, func: 'x', file: '/usr/src/debug/a.cc', line: 9 }}
    source={{ error: '/usr/src/debug/a.cc is not on this node — install the debugsource package for this version' }} />)
})

check('core dump: evaluate', () =>
  renderToString(<GdbEval value="" onChange={noop} onAdd={noop} onRemove={noop} watches={[
    { expr: 'node->type', value: 'FTS_AST_OPER' },
    { expr: 'nope', error: 'No symbol "nope" in current context.' },
  ]} />))
check('core dump: the gdb console and its shell tick', () => {
  renderToString(<GdbConsole value="info sharedlibrary" onChange={noop} onRun={noop}
    output="From  To  Syms Read  Shared Object Library" busy="" allowShell={false} onAllowShell={noop} />)
  return renderToString(<GdbConsole value="" onChange={noop} onRun={noop} output="" busy=""
    allowShell onAllowShell={noop} />)
})

check('core dump: the core files are read again when a core on the client becomes ready', () => {
  const t = { stackId: 16, nodeId: 'coreclient-1' }
  const core = (state, nodeId = 'coreclient-1') => ({ name: 'core.1', stackId: 16, nodeId, state })
  if (coreStatesOn([core('preparing')], t) === coreStatesOn([core('ready')], t)) throw new Error('ready changes nothing')
  if (coreStatesOn([core('ready'), core('new', 'other')], t) !== coreStatesOn([core('ready')], t)) throw new Error('another client’s core counts')
  if (coreStatesOn(null, t) !== '' || coreStatesOn([core('ready')], null) !== '') throw new Error('nothing listed is not empty')
  return 'ok'
})

check('core dump: a gdb session that ended is not a core that could not be read', () => {
  const ended = renderToString(<GdbSummary state={{ status: 'ended', core: 'core.1', detail: 'gdb is no longer running on the node — open the core again', threads: [] }} frames={[]} />)
  if (!ended.includes('ended.') || !ended.includes('core.1') || ended.includes('could not read')) throw new Error(ended)
  const failed = renderToString(<GdbSummary state={{ status: 'error', detail: 'no such file', threads: [] }} frames={[]} />)
  if (!failed.includes('could not read that core')) throw new Error(failed)
  return 'ok'
})

// The summary's whole job is picking the frame that names the bug, and the top frame is not it:
// a stack overflow surfaces inside the allocator every time.
check('core dump: the summary skips the C library to find the culprit', () => {
  const { culprit, recursion } = crashSummary(gdbFramesFx)
  if (!culprit || !culprit.func.startsWith('ut_allocator')) {
    throw new Error(`culprit = ${culprit && culprit.func} — libc frames must be skipped`)
  }
  if (!recursion.includes('fts_query_visitor') || !recursion.includes('140')) {
    throw new Error(`recursion = ${recursion}`)
  }
  if (!isSystemFrame(gdbFramesFx[0]) || isSystemFrame(gdbFramesFx[3])) {
    throw new Error('libc frames are not being told apart from the program\'s own')
  }
  if (shortFunc(gdbFramesFx[2].func) !== 'ut_allocator<unsigned char>::allocate') {
    throw new Error(`shortFunc mangles a C++ name: ${shortFunc(gdbFramesFx[2].func)}`)
  }
  if (sourceOf(gdbFramesFx[3]) !== 'ut0rbt.cc:52') throw new Error(sourceOf(gdbFramesFx[3]))
  if (sourceOf(gdbFramesFx[0]) !== 'libc.so.6') throw new Error(sourceOf(gdbFramesFx[0]))
  if (formatBytes(811331584) !== '774 MiB') throw new Error(formatBytes(811331584))
  for (const st of ['idle', 'loading', 'ready', 'error', 'ended']) {
    if (!GDB_STATUS_TONE[st] || !GDB_STATUS_TEXT[st]) throw new Error(`status ${st} has no tone or word`)
  }
  return 'ok'
})

// --- deployment templates (StackDesigner.jsx) -------------------------------
//
// insertTemplateDesign is the one piece of template handling with no server-side
// counterpart to catch its mistakes: it rewrites ids, drops singletons and
// renumbers labels entirely in the browser, and a slip means a design that either
// fails to deploy or — worse — deploys wired to the wrong node.

// A template that carries an Intranet (a singleton), a PMM node, and a PXC frame
// whose members and frame both point at that PMM.
const tplFixture = {
  nodes: [
    { id: 't-intra', type: 'intranet', label: 'Intranet', x: 40, y: 40 },
    { id: 't-pmm', type: 'pmm', label: 'pmm-01', x: 40, y: 220 },
    { id: 't-pxc-1', type: 'pxc', label: 'pxc-1', frameId: 't-frame', pmmNodeId: 't-pmm', x: 574, y: 66 },
    { id: 't-pxc-2', type: 'pxc', label: 'pxc-2', frameId: 't-frame', pmmNodeId: 't-pmm', x: 702, y: 66 },
  ],
  frames: [
    { id: 't-frame', type: 'pxc', label: 'pxc-cluster-01', pmmNodeId: 't-pmm', x: 560, y: 20, w: 400, h: 138 },
  ],
  edges: [
    { id: 't-edge', from: { node: 't-frame', port: 'bottom' }, to: { node: 't-pmm', port: 'top' }, type: 'directional' },
  ],
}

let uidN = 0
const testUid = (p) => `${p}-new-${++uidN}`

check('template insert: into an empty canvas', () => {
  uidN = 0
  const r = insertTemplateDesign(tplFixture, { nodes: [], frames: [], edges: [] }, testUid)
  if (r.nodes.length !== 4 || r.frames.length !== 1 || r.edges.length !== 1) {
    throw new Error(`got ${r.nodes.length} nodes / ${r.frames.length} frames / ${r.edges.length} edges`)
  }
  if (r.skipped.length || r.renamed.length) throw new Error('nothing should have been skipped or renamed')
  // Every id is fresh, and every reference follows it.
  const ids = new Set(r.nodes.map((n) => n.id).concat(r.frames.map((f) => f.id)))
  for (const id of ids) {
    if (id.startsWith('t-')) throw new Error(`id ${id} was not remapped`)
  }
  const pmm = r.nodes.find((n) => n.type === 'pmm')
  const member = r.nodes.find((n) => n.type === 'pxc')
  const frame = r.frames[0]
  if (member.pmmNodeId !== pmm.id) throw new Error('member pmmNodeId does not follow the remapped PMM node')
  if (frame.pmmNodeId !== pmm.id) throw new Error('frame pmmNodeId does not follow the remapped PMM node')
  if (member.frameId !== frame.id) throw new Error('member frameId does not follow the remapped frame')
  if (!ids.has(r.edges[0].from.node) || !ids.has(r.edges[0].to.node)) throw new Error('edge endpoints dangle')
  return 'ok'
})

check('template insert: the singleton already on the canvas is kept, not duplicated', () => {
  uidN = 0
  const current = {
    nodes: [{ id: 'existing-intra', type: 'intranet', label: 'Intranet', x: 0, y: 0 }],
    frames: [], edges: [],
  }
  const r = insertTemplateDesign(tplFixture, current, testUid)
  if (r.nodes.filter((n) => n.type === 'intranet').length !== 1) {
    throw new Error('the stack ended up with two Intranet nodes')
  }
  if (!r.skipped.length) throw new Error('the skipped Intranet was not reported')
  if (r.added !== 3) throw new Error(`added ${r.added}, expected 3 (the Intranet was already there)`)
  // Nothing may still point at the template's dropped Intranet id.
  if (JSON.stringify(r).includes('t-intra')) throw new Error('a reference to the dropped Intranet survived')
  return 'ok'
})

check('template insert: colliding labels are renumbered, not duplicated', () => {
  uidN = 0
  const current = {
    nodes: [
      { id: 'e1', type: 'intranet', label: 'Intranet', x: 0, y: 0 },
      { id: 'e2', type: 'pmm', label: 'pmm-01', x: 0, y: 120 },
      { id: 'e3', type: 'pxc', label: 'pxc-1', frameId: 'ef', x: 0, y: 240 },
    ],
    frames: [{ id: 'ef', type: 'pxc', label: 'pxc-cluster-01', x: 0, y: 220, w: 200, h: 100 }],
    edges: [],
  }
  const r = insertTemplateDesign(tplFixture, current, testUid)
  const labels = r.nodes.map((n) => n.label)
  if (new Set(labels).size !== labels.length) throw new Error(`duplicate node labels: ${labels.join(', ')}`)
  const frameLabels = r.frames.map((f) => f.label)
  if (new Set(frameLabels).size !== frameLabels.length) throw new Error(`duplicate frame labels: ${frameLabels.join(', ')}`)
  if (!labels.includes('pmm-01-2') || !labels.includes('pxc-1-2')) {
    throw new Error(`expected -2 suffixes, got ${labels.join(', ')}`)
  }
  if (!r.renamed.length) throw new Error('the renames were not reported')
  return 'ok'
})

check('template insert: the block lands clear of what is already on the canvas', () => {
  uidN = 0
  const current = {
    nodes: [{ id: 'e1', type: 'intranet', label: 'Intranet', x: 0, y: 0 }],
    frames: [], edges: [],
  }
  const r = insertTemplateDesign(tplFixture, current, testUid)
  const inserted = r.nodes.filter((n) => n.id !== 'e1')
  const topOfInserted = Math.min(...inserted.map((n) => n.y))
  if (topOfInserted < 104) throw new Error(`inserted block overlaps the existing node (top ${topOfInserted})`)
  return 'ok'
})

check('template insert: an edge already drawn is not drawn twice', () => {
  uidN = 0
  // Insert the same template into a canvas that is its own previous insert. The
  // singletons resolve to the incumbents, so the edge between them repeats.
  const first = insertTemplateDesign(tplFixture, { nodes: [], frames: [], edges: [] }, testUid)
  const second = insertTemplateDesign(tplFixture, first, testUid)
  const keys = second.edges.map((e) => `${e.from.node}:${e.from.port}->${e.to.node}:${e.to.port}`)
  if (new Set(keys).size !== keys.length) throw new Error(`duplicate edges: ${keys.join(', ')}`)
  return 'ok'
})

check('template picker: grouped by category, built-ins first', () => {
  const tpls = [
    { id: '7', name: 'Mine', category: 'MySQL', nodes: 3, frames: 1, builtin: false },
    { id: 'builtin:a', name: 'Default', category: 'MySQL', nodes: 5, frames: 1, builtin: true },
    { id: '8', name: 'Loose', category: '', nodes: 1, frames: 0, builtin: false },
  ]
  const groups = groupTemplates(tpls)
  const mysql = groups.find((g) => g.category === 'MySQL')
  if (!mysql || mysql.items[0].name !== 'Default') throw new Error('built-ins do not sort first')
  if (!groups.some((g) => g.category === 'Uncategorized')) throw new Error('a template with no category was dropped')
  if (templateSizeLabel(tpls[0]) !== '3 nodes · 1 cluster') throw new Error(templateSizeLabel(tpls[0]))
  if (templateSizeLabel(tpls[2]) !== '1 node') throw new Error(templateSizeLabel(tpls[2]))
  return 'ok'
})

// --- tooltips -------------------------------------------------------------
// The help text is the point of the feature, so the checks are about the text
// arriving, not about the bubble: a tooltip only opens on hover, which SSR never
// does. What SSR *can* prove is that the trigger renders wherever a caller passed
// help, that it stays absent when nobody did (an empty "?" on every label would be
// worse than none), and that the catalog every call site indexes into is not full
// of holes — a typo'd key is `undefined`, which renders no trigger and no error.

check('tooltip: Field renders a help trigger only when given help', () => {
  const withHelp = renderToString(<Field label="Host port" help={HELP.hostPort}><input /></Field>)
  const without = renderToString(<Field label="Host port"><input /></Field>)
  if (!withHelp.includes('What is this?')) throw new Error('help was passed but no trigger rendered')
  if (without.includes('What is this?')) throw new Error('a trigger rendered for a field with no help')
  return withHelp
})

check('tooltip: Hint wraps its child and passes it through untouched', () => {
  const wrapped = renderToString(<Hint text="explain"><button>Deploy</button></Hint>)
  const bare = renderToString(<Hint text=""><button>Deploy</button></Hint>)
  if (!wrapped.includes('Deploy')) throw new Error('Hint swallowed its child')
  if (bare !== '<button>Deploy</button>') throw new Error(`Hint with no text should render the child alone, got ${bare}`)
  return wrapped
})

check('tooltip: InfoRow carries a label, its help, and its value', () => {
  const html = renderToString(<InfoRow label="Image" help={HELP.depImage}><span>percona:8.0</span></InfoRow>)
  if (!html.includes('Image') || !html.includes('percona:8.0')) throw new Error('InfoRow lost its label or value')
  if (!html.includes('What is this?')) throw new Error('InfoRow rendered no help trigger')
  return html
})

check('tooltip: every catalog entry is a non-empty string', () => {
  const catalogs = { HELP, MENU_HELP, TOOL_HELP, DEP_HELP, MORE_HELP, FTDC_HELP }
  const bad = []
  for (const [name, cat] of Object.entries(catalogs)) {
    for (const [k, v] of Object.entries(cat)) {
      // HELP.major / HELP.minor are functions of the product name.
      const text = typeof v === 'function' ? v('Percona Server') : v
      if (typeof text !== 'string' || text.trim().length < 20) bad.push(`${name}.${k}`)
    }
  }
  if (bad.length) throw new Error(`empty or stub help text: ${bad.join(', ')}`)
  return `${Object.values(catalogs).reduce((n, c) => n + Object.keys(c).length, 0)} entries`
})

check('tooltip: the node palette explains every type it can add', () => {
  // A palette entry with no blurb falls back to NODE_TYPES.sub, so this is about the
  // fallback existing at all — an entry with neither would show its own label back.
  const missing = Object.entries(NODE_TYPES)
    .filter(([type, def]) => !nodeHelp(type) && !def.sub)
    .map(([type]) => type)
  if (missing.length) throw new Error(`no blurb and no subtitle: ${missing.join(', ')}`)
  return `${Object.keys(NODE_TYPES).length} node types`
})

check('pod console: the menu is namespace \u2192 pod \u2192 container \u2192 client or shell', () => {
  // The four levels are the address of a shell in Kubernetes, and this is the tree
  // built from what the cluster answered — not from anything on the canvas.
  const pods = [
    { namespace: 'default', name: 'cluster1-haproxy-0', phase: 'Running', containers: [
      { name: 'haproxy', state: 'running', ready: true, clients: ['mysql'] },
      { name: 'pxc-monit', state: 'running', ready: true, clients: ['mysql'] },
    ] },
    { namespace: 'default', name: 'cluster1-pxc-0', phase: 'Pending', containers: [
      { name: 'pxc', state: 'waiting', ready: false },
      { name: 'pxc-init', state: 'running', ready: false, init: true },
    ] },
    { namespace: 'kube-system', name: 'coredns-abc', phase: 'Running', containers: [
      { name: 'coredns', state: 'running', ready: true },
    ] },
  ]
  const picked = []
  const tree = podMenuEntries(pods, (p) => picked.push(p))

  if (tree.map((e) => e.label).join(',') !== 'default,kube-system') {
    throw new Error(`namespaces: ${tree.map((e) => e.label).join(',')}`)
  }
  const def = tree[0]
  if (def.items.length !== 2) throw new Error(`default should hold 2 pods, got ${def.items.length}`)
  // A Running pod reads as its own name; anything else carries its phase, because
  // that is the row somebody opening this menu is looking for.
  if (def.items[0].label !== 'cluster1-haproxy-0') throw new Error(`label = ${def.items[0].label}`)
  if (def.items[1].label !== 'cluster1-pxc-0 \u00b7 Pending') throw new Error(`label = ${def.items[1].label}`)

  // A container that is not running is shown and disabled, with the reason — never
  // hidden, and never offered as a shell that would fail at the far end.
  const pxc = def.items[1].items
  if (!pxc[0].disabled) throw new Error('a waiting container must not be selectable')
  if (!/waiting/.test(pxc[0].help)) throw new Error(`no reason on the disabled row: ${pxc[0].help}`)
  if (pxc[1].label !== 'pxc-init \u00b7 init' || pxc[1].disabled) throw new Error(`init row = ${JSON.stringify(pxc[1])}`)

  // The leaf is what to run, and picking one names all four parts. A database
  // container leads with its client and then a separator, because that is what
  // somebody opening a console on a pxc or haproxy container came for; the shells keep
  // their order under it.
  const leaf = def.items[0].items[0].items
  if (leaf.length !== 1 + 1 + POD_SHELLS.length) throw new Error(`leaf rows: ${leaf.length}`)
  if (leaf[0].label !== 'mysql') throw new Error(`first row = ${leaf[0].label}`)
  if (!leaf[1].sep) throw new Error('the client and the shells must be separated')
  leaf[0].fn()
  const wantMySQL = { namespace: 'default', name: 'cluster1-haproxy-0', container: 'haproxy', shell: 'mysql' }
  if (JSON.stringify(picked[0]) !== JSON.stringify(wantMySQL)) throw new Error(`picked ${JSON.stringify(picked[0])}`)
  leaf[3].fn()
  const want = { namespace: 'default', name: 'cluster1-haproxy-0', container: 'haproxy', shell: 'bash' }
  if (JSON.stringify(picked[1]) !== JSON.stringify(want)) throw new Error(`picked ${JSON.stringify(picked[1])}`)

  // A container the cluster reported no client for is the shells alone — unchanged
  // from before there were clients at all.
  const dns = tree[1].items[0].items[0].items
  if (dns.length !== POD_SHELLS.length || dns.some((r) => r.sep)) throw new Error(`coredns leaf: ${dns.length}`)

  // Every client id in the menu is one the server accepts, or the row opens a socket
  // that is refused before it upgrades.
  const ids = POD_CLIENTS.map((c) => c.id).join(',')
  if (ids !== 'mysql,psql,mongosh') throw new Error(`client ids = ${ids}`)
  return `${tree.length} namespaces, ${POD_CLIENTS.length} clients, ${POD_SHELLS.length} shells`
})

check('pod console: an empty cluster and a pod with no containers still build', () => {
  if (podMenuEntries([], () => {}).length !== 0) throw new Error('no pods should be no namespaces')
  if (podMenuEntries(null, () => {}).length !== 0) throw new Error('a missing list should be no namespaces')
  const bare = podMenuEntries([{ namespace: 'x', name: 'p', phase: 'Running' }], () => {})
  if (bare[0].items[0].items.length !== 0) throw new Error('a container-less pod should hold no rows')
  if (bare[0].items[0].empty !== 'No containers') throw new Error('an empty submenu needs something to say')
  return 'empty list, container-less pod'
})

check('add menu: the menu panel itself stays on screen near an edge', () => {
  // Right-clicking low on the canvas used to open a 14-row menu that hung below
  // the fold: the clamp was a flat `min(y, innerHeight - 160)`, sized for the short
  // node-action menu this component was originally written for. The rows down
  // there were simply unreachable.
  const rows = (n) => Array.from({ length: n }, (_, i) => ({ label: `row ${i}` }))
  const vw = 1400, vh = 900

  // Room below: opens exactly at the pointer.
  const a = menuPos(400, 200, rows(5), vw, vh)
  if (a.x !== 400 || a.y !== 200) throw new Error(`expected the pointer, got ${a.x},${a.y}`)

  // Near the bottom: pushed up far enough that the whole menu fits.
  const tall = rows(14)
  const b = menuPos(400, 840, tall, vw, vh)
  const h = 14 * 30 + 8
  if (b.y !== vh - h - 8) throw new Error(`expected a push up to ${vh - h - 8}, got ${b.y}`)
  if (b.y + h > vh) throw new Error('menu still runs off the bottom')

  // Near the right edge: pushed left, never off it.
  const c = menuPos(1390, 200, rows(5), vw, vh)
  if (c.x + 208 > vw) throw new Error(`menu runs off the right: ${c.x}`)

  // Taller than the viewport: pinned to the top and given a height budget that
  // fits, so it scrolls rather than overflowing.
  const d = menuPos(400, 800, rows(60), vw, vh)
  if (d.y !== 8) throw new Error(`a too-tall menu should pin to the top, got ${d.y}`)
  if (d.y + d.maxHeight > vh) throw new Error('maxHeight lets it overflow the viewport')

  // The height budget always keeps the panel inside the viewport, whatever the estimate.
  for (const [py, n] of [[0, 3], [450, 14], [899, 14], [899, 60]]) {
    const r = menuPos(400, py, rows(n), vw, vh)
    if (r.y < 0 || r.y + r.maxHeight > vh) throw new Error(`off screen at py=${py} n=${n}: ${JSON.stringify(r)}`)
  }
  // A menu holding a label too long for the panel is TALLER than one row per
  // action, because such a label wraps rather than truncating. Getting this wrong
  // is not cosmetic: the estimate is what pushes a menu opened near the bottom far
  // enough up to be fully reachable.
  const long = [...rows(4), { label: 'Download diagnostic.data with mongod.log' }]
  const e = menuPos(400, 880, long, vw, vh)
  const f = menuPos(400, 880, rows(5), vw, vh)
  if (!(e.y < f.y)) throw new Error('a wrapped row did not make the menu taller')
  return 'pointer, bottom push-up, right clamp, too-tall scrolls, wrapped rows'
})

check('add menu: a submenu flips and clamps to stay on screen', () => {
  // This exists because the first cut of the submenu was laid out *inside* the
  // menu panel, which scrolls — and a scroll container clips both axes, so the
  // panel was rendered correctly and then clipped out of existence. It is now
  // positioned against the viewport, which is only meaningful if the arithmetic
  // that places it is right. W = 208.
  const row = (top, left, right) => ({ top, left, right })
  const rows = (n) => Array.from({ length: n }, (_, i) => ({ label: `row ${i}` }))

  // Room on the right: opens just past the row.
  const a = submenuPos(row(100, 300, 500), rows(5), 1400, 900)
  if (a.x !== 504) throw new Error(`expected to open right at 504, got ${a.x}`)
  if (a.y !== 96) throw new Error(`expected to align near the row, got ${a.y}`)

  // Against the right edge there is no room, so it flips to the left of the row.
  const b = submenuPos(row(100, 1150, 1350), rows(5), 1400, 900)
  if (b.x !== 1150 - 208 - 4) throw new Error(`expected a left flip, got ${b.x}`)
  if (b.x + 208 > 1400) throw new Error('flipped panel still runs off the right')

  // A row near the bottom opens a panel that would run past the fold, so it rides up.
  const c = submenuPos(row(870, 300, 500), rows(6), 1400, 900)
  const h = Math.min(6 * 30 + 8, 900 * 0.6)
  if (c.y !== 900 - h - 8) throw new Error(`expected a bottom clamp, got ${c.y}`)
  if (c.y + h > 900) throw new Error('panel runs off the bottom')

  // And a row at the very top never goes negative.
  const d = submenuPos(row(0, 300, 500), rows(3), 1400, 900)
  if (d.y < 0) throw new Error(`panel runs off the top: ${d.y}`)

  // A very long category is capped rather than growing past the viewport.
  const e = submenuPos(row(400, 300, 500), rows(40), 1400, 900)
  if (e.y < 8) throw new Error(`a long submenu should still start on screen: ${e.y}`)

  // Rows that WRAP are taller, and the placement has to know it: a panel of nine
  // wrapping pod names placed as if they were one-liners starts too low.
  const long = Array.from({ length: 9 }, (_, i) => ({ label: `percona-xtradb-cluster-operator-6b5f75f65-gpdv${i}`, items: [] }))
  const f = submenuPos(row(700, 300, 500), long, 1400, 900, menuWidth(long))
  const g = submenuPos(row(700, 300, 500), rows(9), 1400, 900)
  if (f.y >= g.y) throw new Error('a panel of wrapping rows must ride further up than one of short rows')
  return 'right, left-flip, bottom-clamp, top, long, wrapping'
})

check('nav: every sidebar entry has an icon, and no two neighbours share one', () => {
  // `Icon[n.icon]` is looked up by name in four places (sidebar, tab strip, the mounted page,
  // Cmd+K). A name that does not resolve is `undefined` rendered as a component, which takes the
  // whole workspace down — so a typo here is not a missing picture, it is a blank app.
  for (const n of NAV) {
    if (typeof Icon[n.icon] !== 'function') throw new Error(`${n.id} names icon ${n.icon}, which does not exist`)
  }
  // The sidebar is read at 18px down a single column, where two entries drawn alike are two
  // entries you pick wrong. Dashboard and Database Stacks were four rounded squares each, and
  // Operator Summary wore the Operator Debugger's beetle; adjacency is what makes that cost
  // something, so neighbours must differ. And not only neighbours: Kubernetes States wore
  // Kanban's columns twenty rows down, and in Cmd+K and the tab strip there is no distance at all.
  const seen = new Map()
  for (const n of NAV) {
    if (seen.has(n.icon)) throw new Error(`${seen.get(n.icon)} and ${n.id} both use the ${n.icon} icon`)
    seen.set(n.icon, n.id)
  }
  return `${NAV.length} entries`
})

check('experimental: tagged features are hidden until an installation asks for them', () => {
  // EXPERIMENTAL (app/experimental.go) rides on the system settings, and every
  // menu filters through these two functions. Off is the default and the important
  // case: a half-finished feature lands hidden rather than in everyone's menus.
  if (showExperimental(undefined)) throw new Error('no settings yet should read as off')
  if (showExperimental({})) throw new Error('settings without the field should read as off')
  if (showExperimental({ experimental: 'yes' })) throw new Error('only a real true is on')
  if (!showExperimental({ experimental: true })) throw new Error('experimental: true should be on')

  // A tagged page is not in the nav with the switch off — which is also what makes it
  // unreachable, since the tab strip and the pages read this same list.
  const nav = [{ id: 'done' }, { id: 'unfinished', experimental: true }]
  if (visible(nav, false).map((n) => n.id).join(',') !== 'done') throw new Error('a tagged page is in the menu with experimental off')
  if (visible(nav, true).length !== 2) throw new Error('a tagged page is missing with experimental on')
  // The app's own nav: the switch moves exactly the entries tagged there.
  const tagged = NAV.filter((n) => n.experimental).length
  if (visible(NAV, true).length - visible(NAV, false).length !== tagged) throw new Error('the switch moved an untagged nav entry')

  // A group is filtered item by item, and one left empty goes with its items
  // rather than leaving a heading over nothing.
  const groups = [
    { title: 'App Simulators', items: [{ label: 'Stock Market Sim' }, { label: 'Unfinished Sim', experimental: true }] },
    { title: 'Not ready', items: [{ label: 'Only this', experimental: true }] },
    { title: 'Whole category', experimental: true, items: [{ label: 'Something' }] },
    { title: 'Core', items: [{ label: 'Intranet' }] },
  ]
  const titlesOff = visibleGroups(groups, false).map((g) => g.title)
  if (titlesOff.join(',') !== 'App Simulators,Core') throw new Error(`off shows ${titlesOff.join(',')}`)
  const sims = visibleGroups(groups, false)[0].items.map((i) => i.label)
  if (sims.join(',') !== 'Stock Market Sim') throw new Error(`the tagged sim survived: ${sims.join(',')}`)
  if (visibleGroups(groups, true).length !== 4) throw new Error('on should show every category')
  // Filtering copies rather than mutating: the catalog is rebuilt on every render
  // from the same literal, and a filter that ate its input would empty it.
  if (groups[0].items.length !== 2) throw new Error('visibleGroups mutated the catalog')
  return 'nav, groups and items'
})

check('eol: end-of-life releases are offered only where EOL is on', () => {
  // EOL (app/eol.go) is the second tag on the same filter. It is independent of
  // experimental in both directions — one switch must never reveal the other's entries.
  if (showEOL(undefined) || showEOL({}) || showEOL({ eol: 'on' })) throw new Error('only eol: true is on')
  if (!showEOL({ eol: true })) throw new Error('eol: true should be on')
  const groups = [
    { title: 'Monitoring', items: [{ label: 'PMM3' }, { label: 'PMM2', eol: true }] },
    { title: 'Old only', items: [{ label: 'Relic', eol: true }] },
    { title: 'Not ready', items: [{ label: 'Only this', experimental: true }] },
  ]
  const labels = (on, eol) => visibleGroups(groups, on, eol).flatMap((g) => g.items.map((i) => i.label)).join(',')
  if (labels(false, false) !== 'PMM3') throw new Error(`both off shows ${labels(false, false)}`)
  if (labels(false, true) !== 'PMM3,PMM2,Relic') throw new Error(`eol on shows ${labels(false, true)}`)
  if (labels(true, false) !== 'PMM3,Only this') throw new Error(`experimental on revealed an EOL entry: ${labels(true, false)}`)
  // The two-argument form every existing caller uses still hides EOL entries.
  if (visible([{ label: 'x', eol: true }], true).length !== 0) throw new Error('visible(entries, on) showed an EOL entry')

  // PMM2 is in the real palette, tagged, and the palette passes the switch through.
  const text = nodeFs.readFileSync(new URL('../src/pages/StackDesigner.jsx', import.meta.url), 'utf8')
  if (!/label: 'PMM 2',[^}]*type: 'pmm2'[^}]*eol: true/.test(text)) throw new Error('PMM2 is not in the palette with an eol tag')
  if (!/\], showExperimental\(system\), showEOL\(system\)\)/.test(text)) throw new Error('paletteGroups does not pass the EOL switch')
  return 'eol and experimental filter independently'
})

check('menu: a panel is as wide as its longest label, and nothing truncates', () => {
  // The pod console is what forced this: a submenu row used to truncate, and three
  // different pods came out as "percona-xtradb-cluste…", "k3d-00-pitr-588f5fdd5…",
  // "xb-dbcanvas-seed-k3…" — an ellipsis where the identifying half of the name was.
  const short = [{ label: 'Stop' }, { label: 'Restart' }]
  if (menuWidth(short) !== 208) throw new Error(`short labels should keep the 208px panel, got ${menuWidth(short)}`)

  // A wider label widens the panel, and a submenu row is allowed for its count and
  // its chevron on top of the text.
  const pods = [{ label: 'k3d-00-pitr-588f5fdd5c-2zx5j', items: [] }, { label: 'k3d-00-pxc-0', items: [] }]
  const w = menuWidth(pods)
  if (w <= 208) throw new Error(`a 28-character pod name needs more than 208px, got ${w}`)
  if (w > 340) throw new Error(`a panel must not grow past the ceiling: ${w}`)
  const leafOnly = menuWidth([{ label: 'k3d-00-pitr-588f5fdd5c-2zx5j' }])
  if (leafOnly >= w) throw new Error('a leaf row needs no room for a count and a chevron')

  // A name longer than the ceiling is capped — it wraps rather than widening the
  // panel until a four-level cascade walks off the canvas.
  const huge = menuWidth([{ label: 'percona-xtradb-cluster-operator-6b5f75f65-gpdvj', items: [] }])
  if (huge !== 340) throw new Error(`expected the ceiling, got ${huge}`)

  // Headings and separators have no label and must not shrink or widen anything.
  if (menuWidth([{ sep: true }, { heading: 'MySQL' }]) !== 208) throw new Error('a heading should not size a panel')
  if (menuWidth([]) !== 208 || menuWidth(null) !== 208) throw new Error('an empty panel keeps the minimum')
  return `short 208, pods ${w}, capped 340`
})

check('add menu: suggestions for this stack, lanes, engines, and one flat search with paths', () => {
  const items = [
    { label: 'Intranet', type: 'intranet', off: true },
    { label: 'Percona Server Replication', type: 'mysql', role: 'async or semi-sync' },
    { label: 'PXC', type: 'pxc', role: 'Galera · synchronous' },
    { label: 'MariaDB Galera', type: 'mariadbgalera' },
    { label: 'ProxySQL', type: 'proxysql' },
    { label: 'Orchestrator', type: 'orchestrator' },
    { label: 'PMM 3', type: 'pmm' },
    { label: 'Linux Client', type: 'linuxclient' },
    { label: 'Stock Market Sim', type: 'stocksim' },
  ]
  const state = (it) => (it.off ? { disabled: true, reason: 'Already on the canvas' } : { disabled: false, reason: '' })
  const design = { nodes: [{ id: 'i', type: 'intranet' }, { id: 'm1', type: 'mysql', frameId: 'f1' }], frames: [{ id: 'f1', type: 'mysql', label: 'psrepl-00' }] }
  const sug = suggestFor(design, items, state)
  if (sug.length < 2 || sug.length > 3) throw new Error(`${sug.length} suggestions`)
  if (sug[0].it.label !== 'ProxySQL' || !/psrepl-00/.test(sug[0].why)) throw new Error(`first suggestion: ${sug[0].it.label} — ${sug[0].why}`)
  if (!sug.some((x) => x.it.label === 'Orchestrator')) throw new Error('a replication cluster without failover suggests Orchestrator')
  // Lanes in the menu's order; Data counts engines; the test workloads are a lane of their own.
  const lanes = laneRows(items, state)
  if (lanes.find((l) => l.id === 'data')?.count !== '1 engine') throw new Error(JSON.stringify(lanes.find((l) => l.id === 'data')))
  if (!lanes.some((l) => l.label === 'Apps & test workloads')) throw new Error('no Apps & test workloads lane')
  const ids = lanes.map((l) => l.id).join(',')
  const want = ['access', 'identity', 'data', 'storage', 'observability', 'proxies', 'apps'].filter((x) => lanes.some((l) => l.id === x)).join(',')
  if (ids !== want) throw new Error(`lane order: ${ids}`)
  const access = lanes.find((l) => l.id === 'access')
  if (!access || !access.empty || !/Intranet is on the canvas/.test(access.count)) throw new Error(`access lane: ${JSON.stringify(access)}`)
  // The Data entries sit under engine › topology, with their distribution.
  const p = placeOf('MariaDB Galera')
  if (p.engine.name !== 'MySQL family' || p.topology.name !== 'Galera' || p.dist !== 'MariaDB') throw new Error('placeOf')
  if (pathOf({ label: 'PXC', type: 'pxc' }) !== 'Data › MySQL family › Galera') throw new Error(pathOf({ label: 'PXC', type: 'pxc' }))
  // Typing finds entries and templates in one list, each with its path; what cannot be added goes last.
  const hits = addSearch(items, [{ name: 'PXC + ProxySQL + PMM', nodeCount: 6 }], 'pxc', state)
  if (hits[0].name !== 'PXC' || hits[0].path !== 'Data › MySQL family › Galera') throw new Error(JSON.stringify(hits[0]))
  if (!hits.some((h) => h.kind === 'template' && h.path === 'Template · 6 nodes')) throw new Error('templates are not searched')
  const intra = addSearch(items, [], 'intranet', state)
  if (!intra[0]?.disabled) throw new Error('a placed singleton is still found, greyed')
  return 'ok'
})

// A model shaped exactly like app/opsummary.go emits, taken from what the Go
// tests assert about the real cluster-dump fixture.
const OP_MODEL = {
  source: 'cluster-dump.tar.gz', kubernetes: 'v1.36.4+k3s1',
  verdicts: [
    { key: 'nodes', tone: 'good', title: 'All 1 nodes Ready', detail: 'Kubernetes v1.36.4+k3s1' },
    { key: 'workloads', tone: 'bad', title: '2 workloads are short of replicas', detail: 'cluster1-pxc (0/3) · crasher (0/2)' },
    { key: 'pods', tone: 'bad', title: '4 pods need attention', detail: 'ImagePullBackOff x1 · Restarting x1' },
    { key: 'operator', tone: 'bad', title: 'The operator is not reconciling cleanly', detail: '1 custom resource(s) not ready' },
  ],
  findings: [
    { severity: 'critical', title: 'Pod cluster1-pxc-0 is Unschedulable', detail: '0/1 nodes are available: 1 Insufficient memory.', where: 'demo-db/cluster1-pxc-0' },
    { severity: 'warning', title: 'PerconaXtraDBCluster cluster1: pxc is 1/3', where: 'demo-db/cluster1' },
    { severity: 'note', title: 'The collector could not read something', detail: 'no resource type perconaxtradbclusterbackups' },
  ],
  workloads: [
    { kind: 'StatefulSet', namespace: 'demo-db', name: 'cluster1-pxc', desired: 3, ready: 0 },
    { kind: 'Deployment', namespace: 'demo-db', name: 'crasher', desired: 2, ready: 0 },
  ],
  pods: [
    { namespace: 'demo-db', name: 'crasher-1', phase: 'Running', reason: 'Restarting', restarts: 3, age: '5m',
      message: 'container boom has restarted 3 time(s); last exit 1 (Error)',
      containers: [{ name: 'boom', ready: false, restartCount: 3, state: 'Waiting', reason: 'CrashLoopBackOff' }],
      logTail: ['starting', 'fatal: cannot reach cluster1-pxc'] },
    { namespace: 'demo-db', name: 'puller', phase: 'Pending', reason: 'ImagePullBackOff', restarts: 0, containers: [] },
  ],
  crs: [
    { kind: 'PerconaXtraDBCluster', group: 'pxc.percona.com', namespace: 'demo-db', name: 'cluster1',
      state: 'initializing', version: '1.15.0', host: 'cluster1-haproxy.demo-db',
      components: [{ name: 'pxc', ready: 1, size: 3, status: 'initializing' }, { name: 'haproxy', ready: 2, size: 2, status: 'ready' }],
      conditions: [{ type: 'Error', status: 'True', reason: 'ErrorReconcile', message: 'secret cluster1-secrets not found' }] },
  ],
  operators: [
    { namespace: 'pxc-operator', pod: 'percona-xtradb-cluster-operator-abc', kind: 'pxc', lines: 900, errors: 47,
      groups: [{ level: 'error', count: 47, message: 'failed to reconcile users secret' }] },
  ],
  logs: { sources: 15, events: 565, findings: [{ severity: 'bad', title: 'A member was shut down while it had no primary component', detail: 'On Kubernetes that is the liveness probe, not an operator.' }],
    worst: [{ source: 'k3d-00-pxc-0/mysqld-error.log', node: 'k3d-00-pxc-0', severity: 'error', kind: 'shutdown', message: 'Received SHUTDOWN from user', at: '02:28:51' }] },
  galera: [
    { namespace: 'pxc', pod: 'k3d-00-pxc-0', uuid: '23044676-a808-11f1', seqno: '-1', safeToBootstrap: false, hasView: true },
    { namespace: 'pxc', pod: 'k3d-00-pxc-1', uuid: '23044676-a808-11f1', seqno: '-1', safeToBootstrap: false, hasView: true },
  ],
  podSummaries: [{ namespace: 'pxc', pod: 'k3d-00-pxc-0', facts: { Version: '8.4.8-8.1 Percona XtraDB Cluster', Databases: '4', wsrep_cluster_size: '3' } }],
  backupLogs: [
    { namespace: 'pxc', pod: 'k3d-00-pxc-0', file: 'innobackup.backup.log', bytes: 44598, completedOk: true, tail: ['completed OK!'] },
    { namespace: 'pxc', pod: 'k3d-00-pxc-1', file: 'innobackup.backup.log', bytes: 120, errors: ['xbcloud: Probe failed. Please check your credentials and endpoint settings.'] },
  ],
  schedules: [{ namespace: 'pxc', name: 'nightly', schedule: '0 0 * * *', suspended: true }],
  rollouts: [{ namespace: 'pxc', owner: 'percona-xtradb-cluster-operator', revisions: 1 }],
  budgets: [{ namespace: 'pxc', name: 'k3d-00-pxc', healthy: 3, desired: 2, disruptions: 1 }],
  rbac: [{ namespace: 'pxc', kind: 'Role', name: 'percona-xtradb-cluster-operator', rules: 8 }],
  config: [{ namespace: 'pxc', name: 'k3d-00-pxc', keys: ['my.cnf'], excerpt: '[mysqld]' }],
  deployment: { operator: 'pxc', operatorName: 'percona/percona-xtradb-cluster-operator', version: '1.20.0', crVersion: '1.20.0', namespace: 'pxc', pmm: 'percona/pmm-client:3.8.0', kubernetes: 'v1.36.4+k3s1' },
  images: [
    { image: 'percona/percona-xtradb-cluster:8.4.8-8.1', repo: 'percona/percona-xtradb-cluster', tag: '8.4.8-8.1', used: ['pxc/k3d-00-pxc-0'], count: 3 },
    { image: 'percona/pmm-client:3.8.0', repo: 'percona/pmm-client', tag: '3.8.0', used: ['pxc/k3d-00-pxc-0'], count: 5 },
  ],
  secrets: [
    { name: 'k3d-00-ssl', kind: 'tls', used: ['pxc/k3d-00-pxc-0'] },
    { name: 'k3d-00-backup-s3', kind: 'referenced', used: [] },
  ],
  backups: [
    { kind: 'PerconaXtraDBClusterBackup', namespace: 'pxc', name: 'backup-diag-1', cluster: 'k3d-00', state: 'Running',
      storage: 'seaweedfs', storageType: 's3', destination: 's3://backup/k3d-00-2026-09-04-02:47:46-full', image: 'percona/percona-xtrabackup:8.4.0-5.1' },
    { kind: 'PerconaServerMongoDBBackup', namespace: 'psmdb', name: 'backup-diag-1', state: 'error', error: 'starting deadline seconds exceeded' },
  ],
  certs: [
    { secret: 'k3d-00-ssl', namespace: 'pxc', entry: 'tls.crt', subject: 'O = PXC', issuer: 'O = Root CA', notAfter: 'Dec  3 02:22:38 2026 GMT', daysLeft: 89, selfSigned: true },
    { secret: 'k3d-00-ssl', namespace: 'pxc', entry: 'ca.crt', subject: 'O = Root CA', issuer: 'O = Root CA', notAfter: 'Sep  3 02:22:38 2029 GMT', daysLeft: 1094, selfSigned: true },
  ],
  storage: [
    { namespace: 'pxc', name: 'datadir-k3d-00-pxc-0', status: 'Bound', capacity: '6G', requested: '6G', storageClass: 'local-path' },
  ],
  collectorErrors: ['the server doesn\'t have a resource type "perconaxtradbclusterbackups"'],
  available: { nodes: true, pods: true, crs: true, operators: true, workloads: true },
}

check('validate: a missing node image offers to build itself', () => {
  // Renders before its fetch lands (no effects under SSR), which is the state the
  // panel is in for a moment on every open — it must not throw and must not claim
  // anything it does not know yet.
  const cold = renderToString(<BuildImageRow id="vnc" isAdmin onBuilt={noop} />)
  if (cold !== '') throw new Error('the row rendered something before it knew the image')
  return 'renders nothing until it has the catalogue'
})

check('canvas: a node card is one row, and its tooltip still answers for it', () => {
  // The card is icon + name + status now. The risk in trimming it is that the
  // detail is not moved but lost, so the tooltip is what this checks.
  const n = { id: 'n1', type: 'pmm', label: 'pmm-01', os: 'oraclelinux', osVersion: '9', exportEnabled: true }
  const def = { label: 'PMM3', sub: 'Percona Monitoring & Management' }
  const tip = renderToString(nodeCardTip(n, def, { state: 'running', config: { serverVersion: '3.4.0' } }, 'amd64'))
  for (const want of ['pmm-01', 'PMM3', 'Running', '3.4.0', 'amd64', 'exported', 'Right-click']) {
    if (!tip.includes(want)) throw new Error(`the card tooltip does not carry ${want}: ${tip}`)
  }
  // Not yet deployed: no version and no state, but still the type and the OS.
  const design = renderToString(nodeCardTip(n, def, null, 'arm64'))
  if (!/PMM3/.test(design) || !/arm64/.test(design)) throw new Error('an undeployed card says too little')
  if (/Running/.test(design)) throw new Error('an undeployed card claims to be running')

  // A cluster member's card is smaller still: name and a status dot, with the role
  // — the part actually worth reading — in the tooltip.
  const m = { id: 'm1', type: 'psmrs', label: 'psmrs01' }
  const mem = renderToString(memberCardTip({ label: 'psmrs-00', type: 'psmrs', arch: 'amd64' }, m,
    { state: 'running' }, 'replica-set member', 'PSMDB 8.0.29-13', 'amd64'))
  for (const want of ['psmrs01', 'replica-set member', 'PSMDB 8.0.29-13', 'psmrs-00']) {
    if (!mem.includes(want)) throw new Error(`the member tooltip does not carry ${want}: ${mem}`)
  }
  // Undeployed member: the frame's own image line stands in for the version.
  const memDesign = renderToString(memberCardTip({ label: 'pxc-01', type: 'pxc', os: 'oraclelinux', osVersion: '9' }, m, null, 'Galera data node', '', 'amd64'))
  if (!/Galera data node/.test(memDesign)) throw new Error('the member role is missing')
  if (!/amd64/.test(memDesign)) throw new Error('the member tooltip drops the image line when undeployed')
  // Short: no paragraph of help in a bubble that opens over the canvas.
  if (/root console|file browser/.test(tip) || /root console/.test(mem)) throw new Error('a card tooltip still carries the long help text')
  if (!/Deployment: provisioning/.test(renderToString(nodeCardTip(n, def, { state: 'provisioning' }, 'amd64')))) throw new Error('a node being built does not say so')
  return 'both tooltips carry what the cards stopped printing'
})

check('bighole: the install option says where it is opened, and the link is localhost', () => {
  const opt = renderToString(<BigHoleOption value={true} where="every mongod member" onChange={noop} />)
  if (!/diagnostic\.data/.test(opt)) throw new Error('the option does not say what to drag onto it')
  if (!/localhost/.test(opt)) throw new Error('the option does not say to open it on localhost')
  const off = renderToString(<BigHoleOption value={true} disabledReason="Not on CentOS 7" onChange={noop} />)
  if (!/Not on CentOS 7/.test(off) || /checked=""/.test(off)) throw new Error('a disabled option still reads as on')
  // The link is localhost, NOT location.hostname — the app needs a secure context, and under
  // SSR there is no location at all.
  if (!/http:\/\/localhost:41999/.test(renderToString(<BigHoleLink port={41999} />))) throw new Error('the link is not localhost')
  if (renderToString(<BigHoleLink port={0} />) !== '') throw new Error('a node without Big Hole still rendered a link')
  return 'an option and a localhost link'
})

check('mongo downloads: the menu link at the right endpoint', () => {
  // One right-click entry on every MongoDB node — diagnostic.data and the log in a
  // single archive. What is in it and what the directory inside is called are the
  // server's business (app/mongodl.go); what the browser must get right is the
  // endpoint, because a wrong one here is a 404 on a menu item nobody will report.
  const diag = mongoDownloadURL(12, 'psmrs-01')
  if (diag !== '/api/stacks/12/nodes/psmrs-01/mongo/diagnostic') throw new Error(`diagnostic URL is ${diag}`)
  return 'diagnostic.data with the log'
})

check('mclusteradmin: the panel owns the credentials, not a connection string', () => {
  const panel = { id: 'mca1', type: 'mclusteradmin', label: 'mclusteradmin-01', viewOnly: true }
  const form = renderToString(<MClusterAdminForm node={panel} patchNode={noop} deleteNode={noop} />)
  // The passwords live here, and an empty field shows what it will actually be.
  if (!form.includes(MCA_DEFAULT_ADMIN_PW) || !form.includes(MCA_DEFAULT_RO_PW)) {
    throw new Error('the form does not show the default account passwords')
  }
  // And it says where the URI comes from, since nothing on the canvas supplies it.
  if (!/panel itself/.test(form)) throw new Error('the form does not say the URI is entered in the panel')
  if (/association line from/.test(form)) throw new Error('the form still asks for a line this node has no ports for')
  // A read-only panel says which account matches it.
  if (!/madmin-ro/.test(form)) throw new Error('a read-only panel does not name the read-only account')

  const dep = {
    state: 'running',
    config: { httpPort: 41234, fqdn: 'mclusteradmin-01.example.net', version: '0.3.7', viewOnly: true },
    secrets: { adminUser: 'madmin', adminPassword: 'madmin_password', readonlyUser: 'madmin-ro', readonlyPassword: 'madmin_ro_password' },
  }
  const html = renderToString(<MClusterAdminManager dep={dep} onDeleteNode={noop} />).replaceAll('<!-- -->', '')
  if (!/41234/.test(html)) throw new Error('the published port is not offered as a link')
  if (!/madmin-ro/.test(html)) throw new Error('the read-only account is not shown')
  if (/madmin_password/.test(html)) throw new Error('an account password is rendered in the clear')
  // The URI shape is shown as a template to type, not as a prepared string: there
  // is no prepared string any more, and claiming one would be a lie.
  if (!/mongodb:\/\/madmin/.test(html)) throw new Error('the manager does not show the URI shape')
  if (/Connection string/.test(html)) throw new Error('the manager still offers a prepared connection string')
  return 'credentials, a URI template, and no line'
})

check('windows: a terminal shows on every page; other windows stay where they were opened', () => {
  const term = { kind: 'term', page: 'stack-designer', stackId: 70 }
  const files = { kind: 'files', page: 'stack-designer', stackId: 70 }
  for (const scope of [{ page: 'query-runner', stackId: null }, { page: 'case-analysis', stackId: null }, { page: 'stack-designer', stackId: 12 }]) {
    if (!inScope(term, scope)) throw new Error(`the terminal is hidden on ${scope.page}`)
    if (inScope(files, scope)) throw new Error(`the file manager shows on ${scope.page}`)
  }
  if (!inScope(files, { page: 'stack-designer', stackId: 70 })) throw new Error('the file manager is hidden on its own stack')
  return 'ok'
})

check('shell: a page opens once and is kept; the rail reaches every page', () => {
  // One copy of a page, ever: opening it again shows the one already mounted.
  let o = openPage(['stack-designer'], 'benchmark')
  if (o.join() !== 'stack-designer,benchmark') throw new Error(o.join())
  if (openPage(o, 'stack-designer') !== o) throw new Error('opening an open page made a second copy')

  // Every page is on the rail (directly or in a group) except the ones reached from ⌘K and
  // the account menu, and every rail entry names a page that exists.
  const ids = new Set(NAV.map((n) => n.id))
  const onRail = new Set([...RAIL, ...RAIL_BOTTOM].flatMap((r) => r.pages || [r.page]))
  for (const id of onRail) if (!ids.has(id)) throw new Error(`the rail names ${id}, which is no page`)
  const off = NAV.map((n) => n.id).filter((id) => !onRail.has(id))
  if (off.join() !== 'profile') throw new Error(`pages off the rail: ${off.join()}`)
  if (railEntryOf('log-summary')?.group !== 'diagnose' || railEntryOf('benchmark')?.group !== 'data') throw new Error('a tool is in the wrong group')

  // The rail names every button, marks the page on screen, and the groups say they open a menu.
  const html = renderToString(<IconRail nav={NAV} active="log-summary" onOpen={noop} />)
  for (const r of [...RAIL, ...RAIL_BOTTOM]) if (!html.includes(`aria-label="${r.label}"`)) throw new Error(`the rail button ${r.label} is unnamed`)
  if (!/aria-label="Diagnose"[^>]*aria-current="page"|aria-current="page"[^>]*aria-label="Diagnose"/.test(html)) throw new Error('Diagnose is not marked while a Diagnose page is on screen')
  if ((html.match(/aria-haspopup="menu"/g) || []).length !== 1) throw new Error('Data tools should be the one group with a menu (Diagnose opens its workspace)')

  // Diagnose is one workspace at #diagnose/<tab>; the tools' old addresses still open them.
  if (pageAddress('log-summary') !== '#diagnose/logs' || pageAddress('k8s-states') !== '#diagnose/k8s') throw new Error(`diagnose addresses: ${pageAddress('log-summary')} ${pageAddress('k8s-states')}`)
  if (hashPage('#diagnose/ftdc') !== 'ftdc-summary' || hashPage('#diagnose/packets') !== 'packet-inspector') throw new Error('a diagnose tab does not route to its tool')
  if (hashPage('#log-summary') !== 'log-summary' || isCanonicalHash('log-summary', '#log-summary') || !isCanonicalHash('log-summary', '#diagnose/logs')) throw new Error('an old diagnose address is not recognised and rewritten')
  if (!DIAGNOSE_TABS.map(([id]) => id).includes(hashPage('#diagnose'))) throw new Error('#diagnose alone opens no tab')
  if (!isCanonicalHash('stack-designer', '#stacks/6')) throw new Error('a stack address counts as an old spelling')
  const tabsHtml = renderToString(<DiagnoseTabs active="ftdc-summary" nav={NAV} onOpen={noop} />)
  if ((tabsHtml.match(/role="tab"/g) || []).length !== DIAGNOSE_TABS.length) throw new Error('the Diagnose workspace does not show a tab per tool')
  if (!/aria-selected="true"[^>]*>FTDC<|data-tab="ftdc-summary" aria-selected="true"/.test(tabsHtml)) throw new Error('the open tool is not the selected tab')
  if ((tabsHtml.match(/<h1/g) || []).length !== 1) throw new Error('the Diagnose head has no single h1')
  // A tab that cannot read the node being worked on says why (and stays open for uploads).
  const ps = { stackId: 1, nodeId: 'ps', label: 'ps-01', engine: 'mysql' }
  const mongo = { stackId: 1, nodeId: 'rs', label: 'rs-1', engine: 'mongodb' }
  if (!/MongoDB/.test(whyNotFor('ftdc-summary', ps)) || whyNotFor('ftdc-summary', mongo)) throw new Error('FTDC is not greyed for a MySQL node only')
  if (!/MySQL and PXC/.test(whyNotFor('stalk-summary', mongo)) || whyNotFor('stalk-summary', ps)) throw new Error('pt-stalk is not greyed for a MongoDB node only')
  if (whyNotFor('log-summary', ps) || whyNotFor('packet-inspector', mongo) || whyNotFor('ftdc-summary', null)) throw new Error('a tab is greyed that can read the node, or with no node chosen')

  // The breadcrumb: group / page / what the page has open, and the page's name links back.
  const back = () => {}
  const c = crumbsFor(NAV, 'stack-designer', { items: [{ label: 'ui-review' }], onRoot: back })
  if (c.map((x) => x.label).join(' / ') !== 'Stacks / ui-review' || c[0].onClick !== back) throw new Error(JSON.stringify(c))
  // A Diagnose tool is named by its tab, so the crumb and the tab under it say the same word.
  if (crumbsFor(NAV, 'ftdc-summary').map((x) => x.label).join(' / ') !== 'Diagnose / FTDC') throw new Error('group crumb missing')
  if (crumbsFor(NAV, 'k8s-states').map((x) => x.label).join(' / ') !== 'Diagnose / Kubernetes states') throw new Error('the Kubernetes board is not named in full in the crumb')
  if (!/>Kubernetes<\/span>/.test(tabsHtml) || !/aria-label="Kubernetes states"[^>]*>States</.test(tabsHtml)) throw new Error('the Kubernetes tools are not a named group')
  if (crumbsFor(NAV, 'nope').at(-1).label !== 'Page not found') throw new Error('an unknown page has a name')

  // Presence: the host and the guests let in, not the ones still waiting.
  const pres = renderToString(<Presence presence={{ host: { name: 'testuser01' }, guests: [
    { id: 1, name: 'testuser02', state: 'admitted' }, { id: 2, name: 'testuser03', state: 'waiting' }] }} />)
  if (!/In this session: testuser01, testuser02"/.test(pres)) throw new Error(pres)
  if (renderToString(<Presence presence={null} />) !== '') throw new Error('presence with no session')
  return `${onRail.size} pages on the rail`
})

check('addresses: a stack and a node on it have links of their own', () => {
  if (hashPage('#stacks/6') !== 'stack-designer' || hashPage('#stack-designer') !== 'stack-designer') throw new Error('#stacks does not route to the stack page')
  if (pageAddress('stack-designer', stackSection(6)) !== '#stacks/6') throw new Error(pageAddress('stack-designer', stackSection(6)))
  if (pageAddress('benchmark') !== '#benchmark') throw new Error('a page without an alias changed address')
  const a = parseStackSection(hashSection(pageAddress('stack-designer', stackSection(6, 'ps 01/x'))))
  if (a.stackId !== 6 || a.nodeId !== 'ps 01/x') throw new Error(JSON.stringify(a))
  if (parseStackSection('').stackId !== null || parseStackSection('abc').stackId !== null) throw new Error('a stack id from nothing')
  // Opening a stack from elsewhere goes through its address, which the page follows; #stacks
  // alone is the list.
  const saved = globalThis.location
  globalThis.location = { hash: '#benchmark' }
  const shown = []
  openStackInDesigner((id) => shown.push(id), 6, 'ps-01')
  if (globalThis.location.hash !== '#stacks/6/ps-01' || shown[0] !== 'stack-designer') throw new Error(`${globalThis.location.hash} ${shown}`)
  globalThis.location = saved
  if (parseStackSection(hashSection('#stacks')).stackId !== null) throw new Error('#stacks names a stack')
  return 'ok'
})

check('account menu: the theme is one click from the avatar', () => {
  // The menu is closed until clicked, so render it open by checking its source instead of
  // driving state: the theme group lives in AccountMenu.
  const src = nodeFs.readFileSync(new URL('../src/App.jsx', import.meta.url), 'utf8')
  const body = src.slice(src.indexOf('export function AccountMenu'), src.indexOf('// ProfilePrompt asks'))
  if (!/aria-label="Theme"/.test(body) || !/THEMES\.map/.test(body)) throw new Error('the account menu has no theme choice')
  if (typeof AccountMenu !== 'function') throw new Error('AccountMenu is not exported')
  return 'ok'
})

check('times: local by default, UTC when chosen and said so, the other zone on hover', () => {
  const at = '2026-11-27T13:05:09Z'
  setTimeZoneMode('utc')
  if (fmtDateTime(at) !== '2026-11-27 13:05:09 UTC' || fmtTime(at, { seconds: false }) !== '13:05 UTC') throw new Error(`${fmtDateTime(at)} / ${fmtTime(at)}`)
  if (fmtDate(at) !== '27 Nov 2026' || fmtShort(at) !== '27 Nov 13:05 UTC') throw new Error(`${fmtDate(at)} / ${fmtShort(at)}`)
  if (!/ local$/.test(timeHover(at))) throw new Error(`in UTC the hover should give local time: ${timeHover(at)}`)
  const html = renderToString(<Time at={at} />).replace(/<!-- -->/g, '')
  if (!/<time datetime="2026-11-27T13:05:09.000Z" title="[^"]+ local">2026-11-27 13:05:09 UTC<\/time>/i.test(html)) throw new Error(html)
  setTimeZoneMode('local')
  if (/UTC/.test(fmtDateTime(at))) throw new Error('local time is marked UTC')
  if (timeHover(at) !== '2026-11-27 13:05:09 UTC') throw new Error(`in local the hover should give UTC: ${timeHover(at)}`)
  if (fmtDateTime(null) !== '—' || fmtDateTime('nonsense') !== '—') throw new Error('nothing to show is not a dash')
  if (relativeText(new Date(Date.now() - 5 * 60e3)) !== '5m ago') throw new Error(relativeText(new Date(Date.now() - 5 * 60e3)))
  return 'ok'
})

check('shortcuts: "?" opens the sheet outside a field, and the sheet lists what exists', () => {
  const html = renderToString(<ShortcutSheet onClose={noop} />).replace(/<!-- -->/g, '')
  if (!/role="dialog"/.test(html) || !/Keyboard shortcuts/.test(html)) throw new Error('no dialog')
  for (const g of SHORTCUTS) if (!html.includes(g.area)) throw new Error(`missing ${g.area}`)
  if (!/Find a node, type or cluster/.test(html) || !/Run the selected text/.test(html)) throw new Error('canvas or Explorer shortcuts missing')
  const fake = (sel) => ({ closest: (q) => (q.split(',').some((x) => x.trim() === sel) ? {} : null) })
  globalThis.Element = class {}
  const asEl = (o) => Object.setPrototypeOf(o, globalThis.Element.prototype)
  if (!typingIn(asEl(fake('input'))) || !typingIn(asEl(fake('textarea'))) || typingIn(asEl(fake('div')))) throw new Error('typingIn')
  delete globalThis.Element
  return 'ok'
})

check('shared: the status pill is never colour alone', () => {
  for (const tone of ['success', 'warning', 'danger', 'info']) {
    const html = renderToString(<Pill tone={tone} label="Word" />)
    if (!/<svg/.test(html) || !/Word/.test(html)) throw new Error(`${tone} pill lacks its icon or word`)
  }
  if (!/animate-spin/.test(renderToString(<Pill tone="progress" label="Running" />))) throw new Error('progress has no spinner')
  if (deployStatus('error').label !== 'Failed' || deployStatus('error').tone !== 'danger') throw new Error('deploy error')
  if (deployStatus('provisioning').tone !== 'progress' || runStatus('done').tone !== 'success' || severityStatus('warning').tone !== 'warning') throw new Error('state map')
  if (!STATUS_TONES.includes(runStatus('nonsense').tone) || runStatus('nonsense').label !== 'Nonsense') throw new Error('unknown state')
  return 'ok'
})

check('shared: one target label everywhere, proxies and whole clusters included', () => {
  const t = (o) => ({ stackName: 'lab', kind: 'node', ...o })
  const targets = [
    t({ key: 'n2', cluster: 'pxc-01', node: { label: 'pxc-01-2' } }),
    t({ key: 'px', kind: 'proxy', node: { label: 'proxysql-1' }, endpoint: '6033' }),
    t({ key: 'c', kind: 'cluster', cluster: 'pxc-01' }),
    t({ key: 'n1', cluster: 'pxc-01', node: { label: 'pxc-01-1' }, endpoint: '3306' }),
    { key: 'o', stackName: 'other', kind: 'node', node: { label: 'pg-1' } },
  ]
  if (targetLabel(targets[3]) !== 'lab › pxc-01 › pxc-01-1 › 3306') throw new Error(targetLabel(targets[3]))
  if (targetLabel(targets[2]) !== 'lab › pxc-01 › whole cluster') throw new Error(targetLabel(targets[2]))
  const order = groupTargets(targets).map(([s, l]) => `${s}: ${l.map((x) => x.key).join(',')}`).join(' | ')
  if (order !== 'lab: c,n1,n2,px | other: o') throw new Error(order)
  const html = renderToString(<TargetPicker targets={targets} value="n1" onChange={noop} label="Target" />).replace(/<!-- -->/g, '')
  if (!/aria-haspopup="listbox"/.test(html) || !/Target: lab › pxc-01 › pxc-01-1 › 3306/.test(html)) throw new Error(html.slice(0, 300))
  return 'ok'
})

check('shared: the Diagnose source bar is a radio group with only the sources a tool takes', () => {
  const html = renderToString(<SourceBar sources={['node', 'upload']} value="upload" onChange={noop}><span>picker</span></SourceBar>)
  if (!/role="radiogroup"/.test(html) || (html.match(/role="radio"/g) || []).length !== 2) throw new Error('not two radios')
  if (/>Stack</.test(html)) throw new Error('offered a source the tool does not take')
  if (!/aria-checked="true"[^>]*>Upload|Upload/.test(html) || !/picker/.test(html)) throw new Error(html)
  return 'ok'
})

check('shared: run history compares two runs, in words and arrows', () => {
  if (change(100, 120, 'higher').dir !== 'better' || change(10, 12, 'lower').dir !== 'worse' || change(100, 100.5).dir !== 'same') throw new Error('direction')
  if (Math.round(change(100, 120).pct) !== 20 || change(null, 3) !== null) throw new Error('percentage')
  const metrics = [{ key: 'tps', label: 'TPS' }, { key: 'p95', label: 'p95 latency', unit: 'ms', better: 'lower', digits: 1 }]
  const a = { id: 'a', title: 'OLTP', metrics: { tps: 100, p95: 10 } }, b = { id: 'b', title: 'OLTP', metrics: { tps: 150, p95: 12 } }
  const html = renderToString(<RunCompare a={a} b={b} metrics={metrics} />).replace(/<!-- -->/g, '')
  if (!/\+50\.0% · better/.test(html) || !/\+20\.0% · worse/.test(html)) throw new Error(html)
  const list = renderToString(<RunHistory runs={[{ ...a, at: Date.now(), status: 'done' }, { ...b, at: Date.now(), status: 'error' }]} metrics={metrics} />)
  if ((list.match(/type="checkbox"/g) || []).length !== 2 || !/Failed/.test(list)) throw new Error('list')
  if (!/No runs yet/.test(renderToString(<RunHistory runs={[]} metrics={metrics} />))) throw new Error('empty')
  return 'ok'
})

check('canvas lanes: each node type has its role lane, in dependency order', () => {
  const want = { intranet: 'access', vnc: 'access', keycloak: 'identity', stocksim: 'apps', proxysql: 'proxies', pxc: 'data', k3d: 'data', psmrs: 'data', seaweedfs: 'storage', pmm: 'observability' }
  for (const [t, l] of Object.entries(want)) if (laneOf(t) !== l) throw new Error(`${t} is in ${laneOf(t)}, want ${l}`)
  if (LANES.map((l) => l.id).join() !== 'access,identity,apps,proxies,data,storage,observability') throw new Error('lane order')
  return 'ok'
})

check('canvas lanes: layout by role, wrapping, pins kept, and connections never under a card', () => {
  const u = (key, lane, o = {}) => ({ key, lane, x: 0, y: 0, w: 212, h: 56, ...o })
  // pxc-oidc-pmm: Intranet, Keycloak, VNC, PMM, a PXC cluster.
  const units = [u('intranet', 'access'), u('vnc', 'access', { y: 100 }), u('keycloak', 'identity'), u('pxc', 'data', { w: 380, h: 220 }), u('pmm', 'observability')]
  const { pos, lanes } = layoutLanes(units)
  if (lanes.map((l) => l.id).join() !== 'access,identity,data,observability') throw new Error(`lanes ${lanes.map((l) => l.id)}`)
  if (!(pos.intranet.x < pos.keycloak.x && pos.keycloak.x < pos.pxc.x && pos.pxc.x < pos.pmm.x)) throw new Error('not left to right by role')
  if (pos.vnc.x !== pos.intranet.x || pos.vnc.y <= pos.intranet.y) throw new Error('a lane does not stack its units')
  // Keycloak → PMM skips the Data lane: it goes over it, and no segment crosses a card.
  const rect = (k) => ({ ...pos[k], w: units.find((x) => x.key === k).w, h: units.find((x) => x.key === k).h })
  const pts = routeEdge(rect('keycloak'), rect('pmm'), lanes, 0)
  const top = Math.min(...pts.map((p) => p.y))
  if (top >= rect('pxc').y) throw new Error('Keycloak → PMM does not route above the Data lane')
  const crosses = (a, b, r) => {
    // Orthogonal segment against a rectangle, ends excluded (they sit on their own cards).
    const [x1, x2] = [Math.min(a.x, b.x), Math.max(a.x, b.x)], [y1, y2] = [Math.min(a.y, b.y), Math.max(a.y, b.y)]
    return x1 < r.x + r.w - 1 && x2 > r.x + 1 && y1 < r.y + r.h - 1 && y2 > r.y + 1
  }
  for (const [a, b] of [['keycloak', 'pmm'], ['intranet', 'pxc'], ['keycloak', 'pxc'], ['vnc', 'pmm']]) {
    const p = routeEdge(rect(a), rect(b), lanes, 1)
    for (let i = 1; i < p.length; i++) for (const k of Object.keys(pos)) {
      if (k === a || k === b) continue
      if (crosses(p[i - 1], p[i], rect(k))) throw new Error(`${a} → ${b} crosses ${k}`)
    }
  }
  // A lane of six wraps into a second column; a pinned unit stays and the others flow past it.
  const many = Array.from({ length: PER_COLUMN + 2 }, (_, i) => u(`p${i}`, 'proxies', { y: i }))
  const w = layoutLanes(many)
  if (new Set(Object.values(w.pos).map((p) => p.x)).size !== 2) throw new Error('a long lane did not wrap')
  // A pinned unit keeps the order it was dropped in, in its own lane: never a place of its own, so
  // the lane does not stretch to wherever it was let go.
  const pin = { ...u('pinned', 'data'), pinned: true, x: 900, y: 10 }
  const r2 = layoutLanes([u('a', 'data', { y: 50 }), u('b', 'data', { y: 300 }), pin], { links: [['b', 'x']] })
  if (!(r2.pos.pinned.y < r2.pos.a.y && r2.pos.a.y < r2.pos.b.y)) throw new Error(`pinned order: ${JSON.stringify(r2.pos)}`)
  if (r2.pos.pinned.x !== r2.pos.a.x) throw new Error('a pinned unit kept its own x')
  if (r2.lanes[0].w !== 212) throw new Error(`the lane stretched to ${r2.lanes[0].w}`)
  if (!/Q/.test(roundedPath(pts)) || !labelPoint(pts)) throw new Error('rounded path or label point')
  return 'ok'
})

check('canvas lanes: connections go round every card they do not join, a wrapped Data lane too', () => {
  const u = (key, lane, w, h) => ({ key, lane, type: key, x: 0, y: 0, w, h })
  // The DB Servers stack: an app, three proxies, and a Data lane of six clusters and three
  // nodes that wraps into columns side by side.
  const units = [u('intranet', 'access', 212, 90), u('stocksim', 'apps', 212, 90),
    u('proxysql-01', 'proxies', 212, 90), u('proxysql-02', 'proxies', 212, 90), u('haproxy-01', 'proxies', 212, 90),
    u('pxc-00', 'data', 230, 310), u('pxc-01', 'data', 230, 310), u('psmrs-00', 'data', 230, 310),
    u('k3d-00', 'data', 230, 330), u('myidc-00', 'data', 230, 310), u('pg-01', 'data', 180, 80),
    u('mysqlce-01', 'data', 180, 80), u('valkey-01', 'data', 180, 80)]
  const links = [['stocksim', 'proxysql-01'], ['proxysql-01', 'pxc-00'], ['haproxy-01', 'pxc-00'], ['stocksim', 'myidc-00'], ['stocksim', 'mysqlce-01']]
  const { pos, lanes } = layoutLanes(units, { links })
  if (new Set(units.filter((x) => x.lane === 'data').map((x) => pos[x.key].x)).size < 3) throw new Error('the Data lane did not wrap')
  const rect = (k) => { const x = units.find((v) => v.key === k); return { ...pos[k], w: x.w, h: x.h } }
  // A cluster member: a card inside its cluster's frame.
  const member = (f, i) => { const r = rect(f); return { x: r.x + 8, y: r.y + 36 + i * 90, w: r.w - 16, h: 80 } }
  const end = (k, m) => ({ key: k, unit: rect(k), rect: m === undefined ? rect(k) : member(k, m) })
  const conns = [
    { id: 'app-proxysql', a: end('stocksim'), b: end('proxysql-01') },
    { id: 'proxysql-pxc', a: end('proxysql-01'), b: end('pxc-00', 1) },
    { id: 'proxysql2-pxc', a: end('proxysql-02'), b: end('pxc-00', 1) },
    { id: 'ha-pxc', a: end('haproxy-01'), b: end('pxc-00', 0) },
    { id: 'app-myidc', a: end('stocksim'), b: end('myidc-00', 0) },
    { id: 'app-mysqlce', a: end('stocksim'), b: end('mysqlce-01') },
    { id: 'app-psmrs', a: end('stocksim'), b: end('psmrs-00', 1) },
    { id: 'app-pg', a: end('stocksim'), b: end('pg-01') },
    { id: 'intranet-valkey', a: end('intranet'), b: end('valkey-01') },
    { id: 'pxc-repl', a: end('pxc-00'), b: end('pxc-01') },
  ]
  const obstacles = [...units.map((x) => ({ key: x.key, ...rect(x.key) })), ...laneLabelRects(lanes)]
  const routes = routeConnections(conns, obstacles)
  for (const c of conns) {
    const p = routes.get(c.id)
    if (!p || p.length < 2) throw new Error(`${c.id} has no route`)
    for (let i = 1; i < p.length; i++) {
      if (p[i].x !== p[i - 1].x && p[i].y !== p[i - 1].y) throw new Error(`${c.id} has a diagonal`)
      for (const o of obstacles) {
        if (o.key === c.a.key || o.key === c.b.key) continue
        if (segmentCrosses(p[i - 1], p[i], o)) throw new Error(`${c.id} crosses ${o.key || 'a lane name'}`)
      }
    }
  }
  // The old router took the app's line to the far cluster straight through the ones in front.
  const old = routeEdge(end('stocksim').rect, member('myidc-00', 0), lanes, 1)
  const through = obstacles.filter((o) => o.key && !['stocksim', 'myidc-00'].includes(o.key) && old.some((q, i) => i && segmentCrosses(old[i - 1], q, o)))
  if (!through.length) throw new Error('the test no longer has a line the old router crossed cards with')
  // Labels on free stretches: no two overlap, none on a card.
  const taken = []
  for (const c of conns) {
    const at = labelSpot(routes.get(c.id), 90, obstacles, taken)
    const r = { x: at.x - 45, y: at.y - 9, w: 90, h: 18 }
    if (taken.some((t) => r.x < t.x + t.w && t.x < r.x + r.w && r.y < t.y + t.h && t.y < r.y + r.h)) throw new Error(`${c.id}'s label covers another`)
    taken.push(r)
  }
  return 'ok'
})

check('canvas lanes: a lane stands level with what it links to, and a lane\'s two clusters join straight', () => {
  const u = (key, lane, o = {}) => ({ key, lane, x: 0, y: 0, w: 212, h: 56, ...o })
  // psrepl-00 above psrepl-01; their backups were placed the other way round.
  const units = [u('psrepl-00', 'data', { y: 0, h: 200 }), u('psrepl-01', 'data', { y: 300, h: 200 }),
    u('seaweedfs-02', 'storage', { y: 0 }), u('seaweedfs-01', 'storage', { y: 100 }), u('minio', 'storage', { y: 200 })]
  const links = [['psrepl-00', 'seaweedfs-01'], ['psrepl-01', 'seaweedfs-02'], ['psrepl-00', 'psrepl-01']]
  const { pos } = layoutLanes(units, { links })
  if (!(pos['psrepl-00'].y < pos['psrepl-01'].y)) throw new Error('the Data lane lost its order')
  if (!(pos['seaweedfs-01'].y < pos['seaweedfs-02'].y)) throw new Error('the backups do not stand level with their clusters')
  // Without links, the order is by type, then as listed — not where the cards happen to stand.
  const plain = layoutLanes(units).pos
  if (!(plain['seaweedfs-02'].y < plain['seaweedfs-01'].y)) throw new Error('with no links the lane is not in listed order')
  const moved = layoutLanes([u('vnc', 'access', { type: 'vnc', y: 0 }), u('intranet', 'access', { type: 'intranet', y: 400 })]).pos
  if (!(moved.intranet.y < moved.vnc.y)) throw new Error('Intranet should stand above VNC whatever their places')
  // Tidy layout (the pins cleared) gives what a fresh stack gives, whatever the drags left behind.
  const fresh = [u('intranet', 'access', { type: 'intranet' }), u('vnc', 'access', { type: 'vnc' }), u('a', 'data'), u('b', 'data')]
  const dragged = fresh.map((x) => (x.key === 'vnc' ? { ...x, y: -100 } : x.key === 'b' ? { ...x, y: -50 } : x))
  if (JSON.stringify(layoutLanes(fresh).pos) !== JSON.stringify(layoutLanes(dragged).pos)) throw new Error('a tidied layout differs from a fresh one')
  // While pinned, the dragged unit keeps the place it was dropped in.
  const pinnedVnc = layoutLanes(dragged.map((x) => (x.key === 'vnc' ? { ...x, pinned: true } : x))).pos
  if (!(pinnedVnc.vnc.y < pinnedVnc.intranet.y)) throw new Error('a pinned VNC dropped above Intranet did not stay there')
  // Replication between the two clusters: straight down the gap between them.
  const r = (k) => ({ ...pos[k], w: 212, h: 200 })
  const st = straightBetween(r('psrepl-00'), r('psrepl-01'))
  if (!st || st.length !== 2 || st[0].x !== st[1].x || st[0].y !== pos['psrepl-00'].y + 200 || st[1].y !== pos['psrepl-01'].y) throw new Error(`straight: ${JSON.stringify(st)}`)
  // Something in between: no straight line.
  const mid = { x: pos['psrepl-00'].x, y: pos['psrepl-00'].y + 210, w: 212, h: 10 }
  if (pos['psrepl-01'].y - (pos['psrepl-00'].y + 200) > 30 && straightBetween(r('psrepl-00'), r('psrepl-01'), [mid])) throw new Error('a straight line through another unit')
  return 'ok'
})

check('node actions: the client command for each engine, by the node\'s name on the stack network', () => {
  const dep = (config = {}, secrets) => ({ state: 'running', config, secrets })
  if (clientCommand({ type: 'ps', label: 'ps-01' }, dep({ fqdn: 'ps-01.example.net' })) !== 'mysql -h ps-01.example.net -u root -p') throw new Error('mysql')
  if (clientCommand({ type: 'pg', label: 'pg-01' }, dep()) !== 'psql -h pg-01 -U postgres') throw new Error('psql')
  if (!/^mongosh --host rs-1 -u dbadmin -p/.test(clientCommand({ type: 'psmrs', label: 'rs-1' }, dep({}, { adminUser: 'dbadmin' })))) throw new Error('mongosh')
  if (clientCommand({ type: 'valkey', label: 'vk' }, dep()) !== 'valkey-cli -h vk') throw new Error('valkey')
  if (clientCommand({ type: 'intranet', label: 'in' }, dep()) !== '' || clientCommand({ type: 'ps', label: 'x' }, null) !== '') throw new Error('no client for a non-database or an undeployed node')
  return 'ok'
})

check('file manager: "Go to…" offers the engine directories first, then the common ones', () => {
  const ps = shortcutCandidates('ps').map((c) => c.path)
  if (ps[0] !== '/var/lib/mysql' || !ps.includes('/var/log') || !ps.includes('/etc')) throw new Error(ps.join(' '))
  const pg = shortcutCandidates('pg').map((c) => c.path)
  if (!pg.includes('/var/lib/pgsql') || !pg.includes('/var/lib/postgresql')) throw new Error('postgres: both distributions\' data directories')
  const other = shortcutCandidates('intranet').map((c) => c.path)
  if (other.join(' ') !== '/var/log /etc') throw new Error(`a non-database node: ${other.join(' ')}`)
  return 'ok'
})

check('uploads: a copy onto a node says what, where and how far, in words', () => {
  const u = { count: 2, label: 'pg-01', dest: '/tmp', sent: 1.5 * 2 ** 20, wire: 3 * 2 ** 20, total: 3 * 2 ** 20 }
  if (uploadSummary({ ...u, phase: 'uploading' }) !== 'Copying 2 files to pg-01:/tmp') throw new Error('uploading')
  if (!/^50% · .+ of /.test(uploadDetail({ ...u, phase: 'uploading' }))) throw new Error(uploadDetail({ ...u, phase: 'uploading' }))
  if (uploadSummary({ ...u, count: 1, what: 'notes.txt', phase: 'done' }) !== 'Copied notes.txt to pg-01:/tmp') throw new Error('done')
  if (!/^Unpacking/.test(uploadSummary({ ...u, phase: 'extracting' }))) throw new Error('extracting')
  if (!/Too late to cancel/.test(uploadDetail({ ...u, phase: 'extracting' }))) throw new Error('extracting detail')
  if (!/nothing was written/.test(uploadSummary({ ...u, phase: 'cancelled' }))) throw new Error('cancelled')
  if (uploadDetail({ ...u, phase: 'error', message: 'disk full' }) !== 'disk full') throw new Error('error')
  // What is copied, by name: one file, one folder, or a count.
  if (copyWhat(['notes.txt']) !== 'notes.txt' || copyWhat(['logs/a.log', 'logs/b.log']) !== 'logs/ (2 files)' || copyWhat(['a', 'b', 'c']) !== '3 files') throw new Error('copyWhat')
  // The card: Cancel while uploading, Show in Files once done, nothing to press while unpacking.
  const card = (phase) => renderToString(<UploadCard u={{ ...u, what: 'notes.txt', phase }} onCancel={noop} onClose={noop} />)
  if (!/Cancel/.test(card('uploading')) || /Dismiss/.test(card('uploading'))) throw new Error('uploading card')
  if (/Cancel|Dismiss|Show in Files/.test(card('extracting'))) throw new Error('extracting card')
  if (!/Show in Files/.test(card('done')) || !/Dismiss/.test(card('done'))) throw new Error('done card')
  return 'ok'
})

check('drag to connect: a PSMDB replica set or sharded cluster takes a directory, with Kerberos from Samba AD', () => {
  const intra = { obj: { id: 'i', type: 'intranet', label: 'Intranet' }, frame: false }
  const samba = { obj: { id: 'd', type: 'sambaad', label: 'dc01' }, frame: false }
  for (const type of ['psmrs', 'psmdb']) {
    const f = { obj: { id: 'f', type, label: 'mongo-01' }, frame: true }
    const r = connectionBetween(f, intra)
    if (!r.ok || r.patch.ldapAuth !== true || r.patch.ldapDirNodeId !== 'i') throw new Error(`${type} to the Intranet: ${JSON.stringify(r)}`)
    if ((r.choices || []).length) throw new Error(`${type}: the Intranet has no Kerberos to offer`)
    const k = connectionBetween(samba, f)
    if (!k.ok || !(k.choices || []).some((c) => c.key === 'kerberosAuth')) throw new Error(`${type} to Samba AD offers no Kerberos`)
    if (!k.explain.join(' ').includes('every member')) throw new Error(`${type}: the explanation does not say every member`)
    const mdb = connectionBetween({ obj: { ...f.obj, distribution: 'community' }, frame: true }, intra)
    if (mdb.ok || !/Community/.test(mdb.why || '')) throw new Error(`${type} community: ${JSON.stringify(mdb)}`)
  }
  // Keycloak: the same line, with the group-claim choice the panel shows; not beside a directory.
  const kc = { obj: { id: 'k', type: 'keycloak', label: 'kc-01' }, frame: false }
  for (const type of ['psmrs', 'psmdb']) {
    const f = { obj: { id: 'f', type, label: 'mongo-01' }, frame: true }
    const r = connectionBetween(kc, f)
    if (!r.ok || r.patch.enableOIDC !== true || r.patch.keycloakNodeId !== 'k' || r.patch.oidcUseAuthClaim !== true) throw new Error(`${type} to Keycloak: ${JSON.stringify(r.patch)}`)
    if (r.patch.oidcRealm !== 'dbcanvas') throw new Error(`${type} to Keycloak: a new cluster uses the realm ${r.patch.oidcRealm}, the other engines use dbcanvas`)
    if (!r.explain[0].includes('every member')) throw new Error(`${type}: Keycloak explanation`)
    const both = connectionBetween({ obj: { ...f.obj, ldapAuth: true }, frame: true }, kc)
    if (both.ok) throw new Error(`${type}: Keycloak beside LDAP was accepted`)
    const dir = connectionBetween({ obj: { ...f.obj, enableOIDC: true }, frame: true }, intra)
    if (dir.ok) throw new Error(`${type}: LDAP beside Keycloak was accepted`)
  }
  // OpenBao: every mongod member, set before the cluster is deployed.
  const bao = { obj: { id: 'b', type: 'openbao', label: 'bao-01' }, frame: false }
  for (const type of ['psmrs', 'psmdb']) {
    const f = { obj: { id: 'f', type, label: 'mongo-01' }, frame: true }
    const r = connectionBetween(f, bao)
    if (!r.ok || r.patch.enableVault !== true || r.patch.openbaoNodeId !== 'b') throw new Error(`${type} to OpenBao: ${JSON.stringify(r)}`)
    if (!r.explain[0].includes('every mongod member') || !r.notes.join(' ').includes('cluster is deployed')) throw new Error(`${type}: OpenBao explanation`)
    if (connectionBetween({ obj: { ...f.obj, distribution: 'community' }, frame: true }, bao).ok) throw new Error(`${type} community took OpenBao`)
  }
  // The deployed member's Directory Login tab says where the account is created.
  const guide = (info) => renderToString(<DbLoginGuide engine="psm" info={{ enabled: true, ldap: true, kerberos: true, dirType: 'sambaad', dirFQDN: 'dc01.example.net', realm: 'EXAMPLE.NET', ...info }} />)
  if (!guide({ nodeFQDN: 'rs-01.example.net', scope: 'replset' }).includes('primary')) throw new Error('replica set scope')
  const sh = guide({ nodeFQDN: 'mongos.example.net', scope: 'mongos', primaryFQDN: 'mongos.example.net' })
  if (!sh.includes('through the mongos router, mongos.example.net') || !sh.includes('This cluster')) throw new Error('sharded scope')
  return 'ok'
})

check('drag to connect: a line to a service sets the holder\'s setting, from either end', () => {
  const pxc = { obj: { id: 'f1', type: 'pxc', label: 'pxc-01', pxcMajor: '8.0' }, frame: true }
  const pmm = { obj: { id: 'm', type: 'pmm', label: 'pmm-01' }, frame: false }
  const sw = { obj: { id: 's', type: 'seaweedfs', label: 'sw' }, frame: false }
  const kc = { obj: { id: 'k', type: 'keycloak', label: 'kc' }, frame: false }
  const r = connectionBetween(pxc, pmm)
  if (!r?.ok || r.patch.pmmNodeId !== 'm' || r.sentence !== 'pxc-01 will be monitored by pmm-01') throw new Error(JSON.stringify(r))
  // From the service's end, the same setting on the same holder.
  const back = connectionBetween(pmm, pxc)
  if (back.holder.id !== 'f1' || JSON.stringify(back.patch) !== JSON.stringify(r.patch)) throw new Error('reverse')
  // A standalone node holds its own settings.
  const ps = { obj: { id: 'p', type: 'ps', label: 'ps-01' }, frame: false }
  if (connectionBetween(pmm, ps).patch.pmmNodeId !== 'm') throw new Error('standalone')
  // A store for backups switches the holder's own backup engine on with it.
  const xb = connectionBetween(pxc, sw).patch
  if (!xb.useXtraBackup || !xb.xbPitr) throw new Error('xtrabackup')
  if (!connectionBetween({ obj: { ...pxc.obj, type: 'psmrs' }, frame: true }, sw).patch.enablePBM) throw new Error('pbm')
  if (!connectionBetween({ obj: { ...pxc.obj, type: 'patroni' }, frame: true }, sw).patch.usePgBackRest) throw new Error('pgbackrest')
  if (!connectionBetween({ obj: { ...pxc.obj, type: 'repmgr', useBarman: true }, frame: true }, sw).patch.useBarman) throw new Error('barman')
  // Keycloak moves the cluster onto a version with the plugin, as the panel's toggle does.
  const k = connectionBetween(pxc, kc)
  if (!k.patch.enableOIDC || k.patch.pxcMajor !== '8.4' || !/Moves pxc-01 to PXC 8\.4/.test(k.notes[0])) throw new Error(JSON.stringify(k))
  // OpenBao turns the keyring file off and says so.
  const bao = connectionBetween({ obj: { ...pxc.obj, keyringFile: true }, frame: true }, { obj: { id: 'b', type: 'openbao', label: 'bao' }, frame: false })
  if (bao.patch.keyringFile !== false || !bao.patch.enableVault || !/keyring file/.test(bao.notes[0])) throw new Error('openbao')
  // Already connected: live, and Disconnect writes the panel's off state.
  const live = connectionBetween({ obj: { ...pxc.obj, pmmNodeId: 'm' }, frame: true }, pmm)
  if (!live.live || live.unpatch.pmmNodeId !== '' || live.sentence !== 'pxc-01 is monitored by pmm-01') throw new Error('live')
  // Pointing at another one of the same kind replaces it.
  if (connectionBetween({ obj: { ...pxc.obj, pmmNodeId: 'old' }, frame: true }, pmm).replaces !== 'old') throw new Error('replaces')
  // Two databases: not a connection, a link (tryConnect's business).
  if (connectionBetween(pxc, ps) !== null) throw new Error('db to db')
  return 'ok'
})

check('drag to connect: a holder without the setting is refused with the reason', () => {
  const kc = { obj: { id: 'k', type: 'keycloak', label: 'kc' }, frame: false }
  const vk = { obj: { id: 'v', type: 'valkeycluster', label: 'vk-01' }, frame: true }
  const no = connectionBetween(kc, vk, connEndName)
  if (no.ok || no.why !== "vk-01 (Valkey cluster) can't log in through Keycloak.") throw new Error(JSON.stringify(no))
  // PMM 2 is not wired into a stack: nothing is monitored by it, and it is not a service.
  if (SERVICE_TYPES.has('pmm2')) throw new Error('pmm2')
  // The Intranet is a directory too: its OpenLDAP takes the same line a Samba AD DC does, from
  // either end, and writes the same picker. Kerberos is offered with Samba only.
  const it = { obj: { id: 'i', type: 'intranet', label: 'intranet' }, frame: false }
  if (!SERVICE_TYPES.has('intranet')) throw new Error('intranet is a service')
  const pgDir = connectionBetween({ obj: { id: 'p', type: 'pg', label: 'pg' }, frame: false }, it)
  if (!pgDir.ok || pgDir.patch.ldapAuth !== true || pgDir.patch.ldapDirNodeId !== 'i' || pgDir.choices.length) throw new Error(`pg to intranet: ${JSON.stringify(pgDir)}`)
  if (!pgDir.explain.join(' ').includes('`uid`') || pgDir.explain.join(' ').includes('Kerberos')) throw new Error('intranet explains OpenLDAP, without Kerberos')
  const back = connectionBetween(it, { obj: { id: 'x', type: 'pxc', label: 'pxc-01' }, frame: true })
  if (!back.ok || back.holder.id !== 'x' || back.sentence !== 'pxc-01 will authenticate users against intranet') throw new Error(`intranet to pxc: ${JSON.stringify(back)}`)
  if (connectionBetween({ obj: { id: 'p', type: 'pg', label: 'pg', ldapAuth: true, ldapDirNodeId: 'd' }, frame: false }, it).replaces !== 'd') throw new Error('intranet replaces the Samba directory')
  if (!connectionBetween({ obj: { id: 'p', type: 'psm', label: 'm', ldapAuth: true, ldapDirNodeId: 'i' }, frame: false }, it).live) throw new Error('live against the intranet')
  // Valkey's LDAP is a checkbox for the Intranet alone, on Oracle Linux.
  const vkDir = connectionBetween(it, vk)
  if (!vkDir.ok || vkDir.patch.useLdap !== true || 'ldapAuth' in vkDir.patch || vkDir.unpatch.useLdap !== false) throw new Error(`valkey to intranet: ${JSON.stringify(vkDir)}`)
  if (!vkDir.explain[0].includes('every member')) throw new Error('a Valkey cluster loads the module on every member')
  if (!connectionBetween({ obj: { ...vk.obj, useLdap: true }, frame: true }, it).live) throw new Error('valkey live')
  if (connectionBetween({ obj: { ...vk.obj, os: 'ubuntu' }, frame: true }, it).ok) throw new Error('valkey-ldap is Oracle Linux only')
  const vkAD = connectionBetween(vk, { obj: { id: 'd', type: 'sambaad', label: 'dc' }, frame: false })
  if (vkAD.ok || !vkAD.why.includes('Intranet')) throw new Error(`valkey to samba: ${JSON.stringify(vkAD)}`)
  // A node with no directory setting is refused, as for any service.
  const noDir = connectionBetween(it, { obj: { id: 'h', type: 'haproxy', label: 'ha' }, frame: false }, connEndName)
  if (noDir.ok || !noDir.why.includes("can't authenticate users against a directory")) throw new Error(`haproxy to intranet: ${JSON.stringify(noDir)}`)
  // The panel's own blocks: 5.7 has no LDAP plugin; PostgreSQL takes LDAP or Keycloak, not both.
  const dc = { obj: { id: 'd', type: 'sambaad', label: 'dc' }, frame: false }
  if (connectionBetween({ obj: { id: 'f', type: 'mysql', label: 'm', psMajor: '5.7' }, frame: true }, dc).ok) throw new Error('5.7 ldap')
  if (connectionBetween({ obj: { id: 'p', type: 'pg', label: 'pg', enableOIDC: true }, frame: false }, dc).ok) throw new Error('pg ldap+oidc')
  // Kubernetes: by operator. OpenEverest keeps its own backups; CNPG has no PMM; PSMDB keys
  // move to OpenBao from operator 1.13.0.
  const k3d = (o) => ({ obj: { id: 'c', type: 'k3d', label: 'k8s', ...o }, frame: true })
  const pmm = { obj: { id: 'm', type: 'pmm', label: 'pmm' }, frame: false }
  if (connectionBetween(k3d({ k3dOperator: 'cnpg' }), pmm).ok) throw new Error('cnpg pmm')
  if (!connectionBetween(k3d({ k3dOperator: 'pxc' }), pmm).ok) throw new Error('pxc op pmm')
  const bao = { obj: { id: 'b', type: 'openbao', label: 'bao' }, frame: false }
  if (connectionBetween(k3d({ k3dOperator: 'psmdb', k3dOperatorVer: '1.12.0' }), bao).ok) throw new Error('psmdb 1.12')
  if (connectionBetween(k3d({ k3dOperator: 'pg' }), bao).patch.k3dPgTde !== true) throw new Error('pg tde')
  return 'ok'
})

check('drag to connect: a line from PMM lights up what it can connect to, and only that', () => {
  const ends = [
    { obj: { id: 'f', type: 'pxc', label: 'pxc' }, frame: true },
    { obj: { id: 'p', type: 'pg', label: 'pg' }, frame: false },
    { obj: { id: 'b', type: 'pgbouncer', label: 'pgb' }, frame: false },
    { obj: { id: 'i', type: 'intranet', label: 'intranet' }, frame: false },
  ]
  const t = connectableWith({ obj: { id: 'm', type: 'pmm', label: 'pmm' }, frame: false }, ends)
  // The Intranet lights up too, as a directory: PMM can sign people in against its OpenLDAP.
  if ([...t].sort().join() !== 'f,i,p') throw new Error([...t].join())
  return 'ok'
})

check('drag to connect: the popover explains, offers the extras, and Apply is the default', () => {
  const c = connectionBetween({ obj: { id: 'p', type: 'pg', label: 'pg-01' }, frame: false }, { obj: { id: 'd', type: 'sambaad', label: 'dc-01' }, frame: false })
  const html = renderToString(<ConnectPopover conn={c} deployed={false} x={10} y={10} onApply={() => {}} onDisconnect={() => {}} onOpen={() => {}} onClose={() => {}} />).replace(/<!-- -->/g, '')
  for (const want of ['Setting · Directory login', 'pg-01 will authenticate users against dc-01.', 'pg_hba.conf', 'Kerberos (GSSAPI) single sign-on too', '>Apply<']) {
    if (!html.includes(want)) throw new Error(`missing ${want}`)
  }
  // Deployed: no Apply, and it says where the change is made.
  const dep = renderToString(<ConnectPopover conn={c} deployed x={10} y={10} onApply={() => {}} onDisconnect={() => {}} onOpen={() => {}} onClose={() => {}} />)
  if (dep.includes('>Apply<') || !dep.includes('is deployed')) throw new Error('deployed')
  return 'ok'
})

check('cluster settings: each section says in one line what it holds', () => {
  const nodes = [{ id: 'm', label: 'pmm-01' }, { id: 's', label: 'sw-01' }, { id: 'a', frameId: 'f' }, { id: 'b', frameId: 'f' }, { id: 'c', frameId: 'f' }]
  if (monitoringSummary({ pmmNodeId: 'm' }, nodes) !== 'PMM: pmm-01' || monitoringSummary({}, nodes) !== 'Not monitored') throw new Error('monitoring')
  if (securitySummary({ generateCert: true, ldapAuth: true }) !== 'Certificates · LDAP' || securitySummary({}) !== 'Defaults') throw new Error('security')
  if (backupSummary({ seaweedfsNodeId: 's' }, nodes) !== 'None') throw new Error('a store with backups off is not a backup')
  if (backupSummary({ useXtraBackup: true, xbPitr: true, seaweedfsNodeId: 's' }, nodes) !== 'XtraBackup · PITR · to sw-01') throw new Error('backup')
  if (replicationSummary({ id: 'f', type: 'mysql', replMode: 'semisync' }, nodes) !== '3 members · semi-sync · GTID') throw new Error(replicationSummary({ id: 'f', type: 'mysql', replMode: 'semisync' }, nodes))
  for (const type of ['psmrs', 'psmdb', 'patroni', 'valkeycluster']) {
    const got = replicationSummary({ id: 'f', type, gtid: true }, nodes)
    if (/GTID/.test(got)) throw new Error(`${type} replication summary names GTID: ${got}`)
  }
  return 'ok'
})

check('minimap: it folds while a card or cluster is under its corner', () => {
  const view = { x: 0, y: 0, z: 1 }
  // An 800 × 600 canvas: the map's corner is x 12..196, y 464..588.
  if (minimapCrowded([{ x: 400, y: 100, w: 212, h: 56 }], view, 800, 600)) throw new Error('a card far away crowds the map')
  if (!minimapCrowded([{ x: 100, y: 500, w: 212, h: 56 }], view, 800, 600)) throw new Error('a card under the map does not crowd it')
  // Zoomed and panned: the same card, moved on screen.
  if (minimapCrowded([{ x: 100, y: 500, w: 212, h: 56 }], { x: 0, y: -300, z: 1 }, 800, 600)) throw new Error('panning the card away leaves it crowded')
  if (!minimapCrowded([{ x: 700, y: 500, w: 60, h: 60 }], view, 800, 600, 'right')) throw new Error('the right corner')
  return 'ok'
})

check('canvas keyboard: an arrow goes to the nearest card that way, straight ahead first', () => {
  const r = (id, x, y) => ({ id, x, y, w: 200, h: 56 })
  const items = [r('a', 0, 0), r('below', 0, 120), r('right', 300, 0), r('diag', 260, 90), r('far', 0, 600)]
  const at = (id) => items.find((i) => i.id === id)
  if (nextInDirection(items, at('a'), 'down').id !== 'below') throw new Error('down')
  if (nextInDirection(items, at('a'), 'right').id !== 'right') throw new Error('right should prefer straight ahead over the nearer diagonal')
  if (nextInDirection(items, at('a'), 'left') !== null) throw new Error('nothing to the left')
  if (nextInDirection(items, at('below'), 'up').id !== 'a') throw new Error('up')
  if (firstItem(items).id !== 'a') throw new Error('the top-left card starts')
  return 'ok'
})

check('kubernetes frame: the operator\'s database pods, by health, without the operator or finished jobs', () => {
  const c = (name, ready, state = 'running', init) => ({ name, ready, state, init })
  const pods = dbPods([
    { namespace: 'pxc', name: 'cluster1-pxc-0', phase: 'Running', containers: [c('pxc', true), c('logs', true), c('pxc-init', false, 'terminated', true)] },
    { namespace: 'pxc', name: 'cluster1-pxc-1', phase: 'Running', containers: [c('pxc', false, 'waiting'), c('logs', true)] },
    { namespace: 'pxc', name: 'cluster1-pxc-2', phase: 'Pending', containers: [c('pxc', false, '')] },
    { namespace: 'pxc', name: 'percona-xtradb-cluster-operator-7d9', phase: 'Running', containers: [c('operator', true)] },
    { namespace: 'pxc', name: 'cluster1-backup-xyz', phase: 'Succeeded', containers: [c('xtrabackup', false, 'terminated')] },
    { namespace: 'kube-system', name: 'coredns-1', phase: 'Running', containers: [c('coredns', true)] },
  ], 'pxc')
  if (pods.map((p) => p.name).join() !== 'cluster1-pxc-0,cluster1-pxc-1,cluster1-pxc-2') throw new Error(pods.map((p) => p.name).join())
  if (pods.map((p) => p.health).join() !== 'ok,down,warn') throw new Error(pods.map((p) => p.health).join())
  if (pods[0].ready !== '2/2') throw new Error('init containers are not counted as ready ones')
  if (podsHeight(0, 400) !== 0 || podsHeight(3, 400) <= podsHeight(2, 400) - 1) throw new Error('height')
  const html = renderToString(<PodStrip pods={pods} frame={{ w: 460 }} namespace="pxc" onOpen={() => {}} />)
  if (!html.includes('Kubernetes States') || (html.match(/data-pod-health/g) || []).length !== 3) throw new Error('the strip')
  if (!html.includes('cluster1-pxc-1: Running, 1/2 containers ready')) throw new Error('health is said in words as well as colour')
  // The header stays one line on a one-node frame: the count is with its label, the link never wraps.
  if (!/DATABASE PODS · (<!-- -->)?3/.test(html) || (html.match(/whitespace-nowrap/g) || []).length < 2) throw new Error('the strip header can wrap')
  const narrow = renderToString(<PodStrip pods={pods} frame={{ w: 264 }} namespace="pxc" onOpen={() => {}} />)
  if (!narrow.includes('>States →<') || !narrow.includes('Open this cluster in Kubernetes States')) throw new Error('a one-node frame keeps the long link')
  return 'ok'
})

check('node menu: each web page by what it is, not a list of "Open"', () => {
  const act = (type, config) => nodeWebLinks(type, { config }).map((l) => l.action).join('|')
  if (act('intranet', { webmailPort: 8080 }) !== 'Open webmail') throw new Error(act('intranet', { webmailPort: 8080 }))
  if (act('haproxy', { statsPort: 7000 }) !== 'Open the stats page') throw new Error('haproxy')
  if (act('pmm', { httpsPort: 8443, httpPort: 8080 }) !== 'Open PMM|Open PMM over HTTP') throw new Error('pmm')
  if (act('vnc', { webPort: 6080 }) !== 'Open the desktop') throw new Error('vnc')
  if (act('orchestrator', { exportPort: 3000 }) !== 'Open Orchestrator') throw new Error('a page without its own verb reads "Open <name>"')
  return 'ok'
})

check('canvas connections: the deploy state of a line comes from its ends', () => {
  const run = { state: 'running', progress: {} }
  if (edgeState(run, run, false) !== 'design') throw new Error('a draft line has a state')
  if (edgeState(run, run, true) !== 'ready') throw new Error('both up is ready')
  if (edgeState(run, { state: 'provisioning', progress: { phase: 'Waiting for backend cluster' } }, true) !== 'waiting') throw new Error('waiting')
  if (edgeState(run, { state: 'provisioning', progress: { phase: 'Configuring Keycloak OIDC' } }, true) !== 'configuring') throw new Error('configuring')
  if (edgeState(run, { state: 'running', progress: { configuring: true } }, true) !== 'configuring') throw new Error('marked configuring')
  if (edgeState(run, { state: 'running', progress: { phase: 'Configured' } }, true) !== 'ready') throw new Error('a finished phase is not configuring')
  if (edgeState({ state: 'error' }, run, true) !== 'failed') throw new Error('failed')
  return 'ok'
})

check('tooltip: right placement sits beside a rail button, clamped', () => {
  globalThis.window = { innerWidth: 1000, innerHeight: 800 }
  const btn = { top: 100, bottom: 140, left: 10, right: 50, width: 40, height: 40 }
  const p = place(btn, { width: 120, height: 30 }, 'right')
  if (p.left !== 58 || p.top !== 105) throw new Error(JSON.stringify(p))
  const low = place({ ...btn, top: 780, bottom: 820 }, { width: 120, height: 30 }, 'right')
  if (low.top + 30 > 800 - 6) throw new Error('ran off the bottom')
  delete globalThis.window
  return 'ok'
})

check('stack labels: the editor\'s text round-trips, and a line without = is refused', () => {
  const labels = { team: 'dba', purpose: 'demo, with a comma', 'a.b/c': '' }
  const back = parseLabels(labelsText(labels))
  if (JSON.stringify(back) !== JSON.stringify({ 'a.b/c': '', purpose: 'demo, with a comma', team: 'dba' })) throw new Error(JSON.stringify(back))
  if (Object.keys(parseLabels('\n  \n')).length !== 0) throw new Error('blank text should clear the labels')
  if (parseLabels(' team = dba ').team !== 'dba') throw new Error('spaces around = were kept')
  let threw = false
  try { parseLabels('team') } catch { threw = true }
  if (!threw) throw new Error('a line without = was accepted')
  return 'ok'
})

check('URL hash: the page routes, the section is the page\'s own', () => {
  const cases = [['#settings', 'settings', ''], ['#settings/access', 'settings', 'access'], ['', '', ''],
    ['#stack-designer', 'stack-designer', ''], ['#settings/a/b', 'settings', 'a/b']]
  for (const [h, page, sec] of cases) {
    if (hashPage(h) !== page || hashSection(h) !== sec) throw new Error(`${h}: ${hashPage(h)} / ${hashSection(h)}`)
  }
  if (hashPage() !== '' || hashSection() !== '') throw new Error('no location should read as no hash')
  return 'ok'
})

check('default passwords: the owner is told which and how to change them', () => {
  const one = renderToString(<DefaultSecretsNotice names={['APP_PASSWORD']} />).replaceAll('<!-- -->', '')
  if (!/1 password is still/.test(one) || !/APP_PASSWORD/.test(one)) throw new Error('one name: ' + one)
  if (!/config\.yaml/.test(one) || !/dbcanvas stop/.test(one)) throw new Error('the notice does not say how to fix it')
  const many = renderToString(<DefaultSecretsNotice names={['A', 'B', 'C', 'D', 'E', 'F']} />).replaceAll('<!-- -->', '')
  if (!/6 passwords are/.test(many) || !/and 2 more/.test(many)) throw new Error('many names: ' + many)
  if (renderToString(<DefaultSecretsNotice names={[]} />) !== '' || renderToString(<DefaultSecretsNotice />) !== '') {
    throw new Error('the notice shows with nothing to report')
  }
  return one
})

check('docker down: the banner says where nothing answers and how to start it, and goes when it is back', () => {
  const health = { up: false, endpoint: '//./pipe/docker_engine', hint: 'start Docker Desktop or Rancher Desktop', since: new Date().toISOString() }
  const html = renderToString(<DockerDownBanner health={health} onCheck={noop} />).replaceAll('<!-- -->', '')
  if (!/Docker is not running/.test(html) || !html.includes('//./pipe/docker_engine')) throw new Error('what is down: ' + html)
  if (!/Start Docker Desktop or Rancher Desktop\./.test(html)) throw new Error('how to start it: ' + html)
  if (!/Nothing about your stacks is lost/.test(html) || !/Check again/.test(html) || !/role="alert"/.test(html)) throw new Error('the rest: ' + html)
  if (!/Checking…/.test(renderToString(<DockerDownBanner health={health} checking onCheck={noop} />))) throw new Error('no sign of a check under way')
  if (renderToString(<DockerDownBanner health={{ ...health, up: true }} onCheck={noop} />) !== '') throw new Error('shown while Docker answers')
  if (renderToString(<DockerDownBanner health={null} onCheck={noop} />) !== '') throw new Error('shown before the first answer')
  return html
})

check('polling: a page that is not on screen never starts a timer', () => {
  // The reason this hook exists: App renders one page today, so a mounted page is
  // always the visible one. The moment several can be open at once, keeping a page
  // alive to preserve its scroll position also keeps its timer alive — and five
  // open pages become five loops asking a server with nothing new to say.
  //
  // Effects do not run under renderToString, so this checks the decision rather
  // than the timer: that the gate is a value the shell supplies, that it defaults
  // to open so today's pages are unaffected, and that a provider can close it.
  let seen = null
  function Probe() {
    seen = usePageVisible()
    usePolling(() => { throw new Error('a hidden page must not poll') }, 1000)
    return <div>probe</div>
  }
  renderToString(<Probe />)
  if (seen !== true) throw new Error(`default visibility = ${seen}, want true so an unwrapped page behaves as it does now`)

  renderToString(<PageVisibleProvider visible={false}><Probe /></PageVisibleProvider>)
  if (seen !== false) throw new Error(`provider did not close the gate, got ${seen}`)

  renderToString(<PageVisibleProvider visible={true}><Probe /></PageVisibleProvider>)
  if (seen !== true) throw new Error(`provider did not reopen the gate, got ${seen}`)
  return 'default open, provider closes and reopens'
})

check('shared session: the panel renders for the host and for a guest, and chat is text', () => {
  const base = {
    active: true, sid: 7, connected: true, ended: null, link: 'http://10.0.0.5:8080/join/abc', requests: [{ guestId: 2, name: 'Jane' }],
    presence: { host: { name: 'admin', online: true }, controller: 0, expiresAt: new Date(Date.now() + 3600e3).toISOString(),
      guests: [{ id: 2, name: 'Jane', email: 'jane@example.com', state: 'admitted', online: true },
               { id: 3, name: 'Lee', email: 'lee@example.com', state: 'waiting', remoteAddr: '10.0.0.9' }] },
    messages: [{ id: 1, kind: 'chat', authorKind: 'guest', guestId: 2, author: 'Jane', body: '<script>alert(1)</script>', createdAt: new Date().toISOString() },
               { id: 2, kind: 'action', authorKind: 'guest', author: 'Jane', body: 'Stop a node — POST /x', createdAt: new Date().toISOString() }],
    follow: null, cursor: null, terms: [], controllerName: 'admin', following: false,
    setFollowing() {}, publishFollow() {}, publishCursor() {}, sendChat() {}, requestControl() {}, releaseControl() {},
    takeControl() {}, giveControl() {}, dismissRequest() {}, admit() {}, deny() {}, remove() {}, mute() {}, end() {}, notice() {}, reset() {},
    markRead() {}, newLink() {}, unread: 0, me: { guestId: 0, name: 'admin', host: true },
  }
  const hostHTML = renderToString(<SessionContext.Provider value={{ ...base, isHost: true, isGuest: false, isDriver: true }}><SessionPanel /></SessionContext.Provider>)
  for (const want of ['Lobby', 'Admit', 'End session', 'Copy link', 'New link', 'asked for control', 'Grant', 'Emoji', 'Alert sounds']) {
    if (!hostHTML.includes(want)) throw new Error(`the host panel is missing ${want}`)
  }
  if (hostHTML.includes('<script>alert')) throw new Error('a chat message was rendered as HTML')
  if (!hostHTML.includes('&lt;script&gt;')) throw new Error('a chat message was not shown as text')
  const guestHTML = renderToString(<SessionContext.Provider value={{ ...base, me: { guestId: 2, name: 'Jane', host: false }, isHost: false, isGuest: true, isDriver: false, following: true }}><SessionPanel /></SessionContext.Provider>)
  if (!guestHTML.includes('>You<')) throw new Error("a guest's own message is not marked as theirs")
  for (const bad of ['Admit', 'End session', 'Copy link', 'New link', 'invitation link', 'lee@example.com']) {
    if (guestHTML.includes(bad)) throw new Error(`a guest was shown the host's ${bad}`)
  }
  if (!guestHTML.includes('Request control') || !guestHTML.includes('Leave')) throw new Error('a guest cannot ask for control or leave')
  return 'host controls, guest controls, chat as text'
})

check('shared session: drawing and recording controls follow who may use them', () => {
  const base = {
    active: true, sid: 7, connected: true, ended: null, link: '', requests: [], messages: [], terms: [], unread: 0,
    presence: { host: { name: 'admin', online: true }, controller: 0, expiresAt: new Date(Date.now() + 3600e3).toISOString(),
      guestsDraw: true, recording: { id: 4, startedAt: new Date().toISOString() },
      guests: [{ id: 2, name: 'Jane', email: 'jane@example.com', state: 'admitted', online: true, drawOff: true }] },
    controllerName: 'admin', following: false, drawing: false, marks: [], pen: { tool: 'pen', color: '#ef4444', size: 'm' },
    setDrawing() {}, setGuestsDraw() {}, setGuestDraw() {}, markRead() {}, newLink() {}, notice() {},
  }
  const host = renderToString(<SessionContext.Provider value={{ ...base, me: { guestId: 0 }, canDraw: true, isHost: true, isGuest: false, isDriver: true }}><SessionPanel /></SessionContext.Provider>)
  for (const want of ['Draw on screen', 'Guests may draw', 'Record', 'REC', 'Let them draw', 'no drawing']) {
    if (!host.includes(want)) throw new Error(`the host panel is missing ${want}`)
  }
  const guest = renderToString(<SessionContext.Provider value={{ ...base, me: { guestId: 2 }, canDraw: false, isHost: false, isGuest: true, isDriver: false }}><SessionPanel /></SessionContext.Provider>)
  if (!guest.includes('turned drawing off for you')) throw new Error('a guest the host stopped is not told')
  if (!guest.includes('REC')) throw new Error('a guest is not told the session is being recorded')
  for (const bad of ['Guests may draw', '>Record<', 'Let them draw', 'Draw on screen']) {
    if (guest.includes(bad)) throw new Error(`a guest was shown ${bad}`)
  }
  // A mark is drawn as SVG; its text is text, never markup.
  const svg = renderToString(<svg>
    <DrawMark m={{ id: 'a', kind: 'pen', name: 'Jane', color: '#ef4444', width: 0.006, points: [[0.1, 0.1], [0.2, 0.2], [0.3, 0.1]] }} w={1000} h={500} />
    <DrawMark m={{ id: 'b', kind: 'text', name: 'Jane', color: '#3b82f6', size: 0.03, x: 0.5, y: 0.5, text: '<img src=x onerror=alert(1)>' }} w={1000} h={500} />
  </svg>)
  if (!svg.includes('M100 50Q200 100') || !svg.includes('data-mark="a"')) throw new Error(`the line was not drawn at its fractions: ${svg}`)
  if (svg.includes('<img') || !svg.includes('&lt;img')) throw new Error('a text mark was rendered as markup')
  return 'host switches, guest told, REC for all, marks as SVG text'
})

check('shared session: emoticons become emoji, but not inside words, URLs or code', () => {
  const cases = [
    ['thanks :)', 'thanks 🙂'], [':+1: done', '👍 done'], ['ok :D!', 'ok 😄!'],
    ['f(x:)', 'f(x:)'], ['http://host:8080/x', 'http://host:8080/x'], ['run `SELECT :) FROM t`', 'run `SELECT :) FROM t`'],
    ['<3', '❤️'],
  ]
  for (const [in_, want] of cases) {
    const got = withEmoji(in_)
    if (got !== want) throw new Error(`withEmoji(${JSON.stringify(in_)}) = ${JSON.stringify(got)}, want ${JSON.stringify(want)}`)
  }
  if (!onlyEmoji('🎉') || !onlyEmoji('👍 👍') || onlyEmoji('ok 👍') || onlyEmoji('123')) throw new Error('onlyEmoji misjudged')
  return 'converted where standalone, left alone elsewhere'
})

check('shared session: a follower sees the tab the driver picked in a node\'s Properties', () => {
  function Panel() { const [tab] = useFollowedState('tab:n1', 'overview'); return <div>{`tab=${tab}`}</div> }
  const base = { active: true, publishUI() {}, follow: { page: 'stack-designer', ui: { 'tab:n1': 'backups' } } }
  const follower = renderToString(<SessionContext.Provider value={{ ...base, following: true, isDriver: false }}><Panel /></SessionContext.Provider>)
  if (!follower.includes('tab=backups')) throw new Error(`a follower did not get the driver's tab: ${follower}`)
  const lookingAround = renderToString(<SessionContext.Provider value={{ ...base, following: false, isDriver: false }}><Panel /></SessionContext.Provider>)
  if (!lookingAround.includes('tab=overview')) throw new Error('someone not following was moved to the driver\'s tab')
  if (!renderToString(<Panel />).includes('tab=overview')) throw new Error('outside a session the hook is not plain state')

  // Every node manager's tab is followed: a new one written with plain useState would
  // silently leave guests on Overview.
  const { readFileSync, readdirSync } = nodeFs
  const plain = []
  for (const file of readdirSync(new URL('../src/pages', import.meta.url))) {
    if (!/Manager\.jsx$|^Repository\.jsx$|^AllInOne\.jsx$/.test(file)) continue
    const text = readFileSync(new URL(`../src/pages/${file}`, import.meta.url), 'utf8')
    if (/const \[(tab|pane), set(Tab|Pane)\] = useState\(/.test(text)) plain.push(file)
  }
  if (plain.length) throw new Error(`these keep their tab in plain useState, so guests do not follow it — use useFollowedState: ${plain.join(', ')}`)
  return 'follower gets the driver\'s tab; non-followers and no session keep their own'
})

check('shared session: a guest socket or download is marked as a guest\'s', () => {
  if (typeof location === 'undefined') return 'no location under SSR; covered by the browser test'
  const u = guestURL('/api/share/sessions/1/ws')
  if (!u.includes('guest=1')) throw new Error(u)
  return u
})

check('refresh: every page with server data offers the top-bar Refresh', () => {
  // Tabs stay mounted, so a page that loads on mount never loads again: a stack
  // deployed in another tab, a capture finished on the server, none of it shows
  // until the tab is closed and reopened. Refresh is the answer, and a page that
  // forgets to register simply has no button — which looks like nothing, so the
  // rule is checked rather than remembered. Settings is the one exception: it has
  // drafts and nothing to re-read that another tab could have changed. The Scratchboard
  // reads from the server only the boards its owner kept, once, and nothing another tab changes.
  const { readFileSync } = nodeFs
  const except = new Set(['settings', 'database-explorer', 'scratchboard'])
  const missing = []
  for (const n of NAV) {
    if (except.has(n.id)) continue
    const file = { 'stack-designer': 'StackDesigner', 'data-generator': 'DataGenerator', queryrun: 'QueryRunner',
      benchmark: 'Benchmark', 'sample-code': 'SampleCode', 'packet-inspector': 'PacketInspector',
      'operator-debugger': 'opdebug/Shell', 'core-dump': 'CoreDumpAnalyzer', 'stalk-summary': 'StalkSummary',
      'log-summary': 'LogSummary', 'ftdc-summary': 'FTDCSummary', 'operator-summary': 'opsum/Shell',
      'k8s-states': 'K8sStates', api: 'Api', profile: 'Profile', kanban: 'Kanban', 'case-analysis': 'CaseAnalysis' }[n.id]
    if (!file) { missing.push(`${n.id} (no file mapped — add it here)`); continue }
    const text = readFileSync(new URL(`../src/pages/${file}.jsx`, import.meta.url), 'utf8')
    // useLiveRefresh is useRefresh plus a re-read each time the page comes back on screen.
    if (!/use(Live)?Refresh\(/.test(text)) missing.push(file)
  }
  if (missing.length) throw new Error(`these pages register no refresh: ${missing.join(', ')}`)

  // Outside a provider the hook is inert, so a page renders anywhere.
  function Probe() { useRefresh(() => { throw new Error('refresh ran during render') }); return <div>p</div> }
  renderToString(<Probe />)
  renderToString(<RefreshProvider register={() => () => {}}><Probe /></RefreshProvider>)
  return 'every NAV page but Settings registers one; inert outside a provider'
})

check('dialogs: no window.confirm/alert/prompt anywhere, and the app\'s own dialog renders', () => {
  // The browser's dialogs are unstyled, block the page — a shared session's socket and
  // timers included — and cannot mark an action as destructive. components/Dialog.jsx
  // is the replacement; this keeps a native one from creeping back.
  const { readFileSync, readdirSync, statSync } = nodeFs
  const offenders = []
  const walk = (dir) => {
    for (const name of readdirSync(dir)) {
      const path = `${dir}/${name}`
      if (statSync(path).isDirectory()) { walk(path); continue }
      if (!/\.(jsx?|tsx?)$/.test(name)) continue
      readFileSync(path, 'utf8').split('\n').forEach((line, i) => {
        const code = line.replace(/\/\/.*$/, '')
        if (/(^|[^.\w])(window\.)?(confirm|alert|prompt)\s*\(/.test(code)) offenders.push(`${path.replace(/^.*\/src\//, 'src/')}:${i + 1}`)
      })
    }
  }
  walk(new URL('../src', import.meta.url).pathname)
  if (offenders.length) throw new Error(`native browser dialogs — use useDialog() from components/Dialog.jsx: ${offenders.join(', ')}`)

  const confirmHTML = renderToString(<DialogBox kind="confirm" opts={{ title: 'End the session for everyone?', confirmLabel: 'End session', danger: true }} onDone={noop} />)
  for (const want of ['alertdialog', 'End the session for everyone?', 'End session', 'Cancel']) {
    if (!confirmHTML.includes(want)) throw new Error(`the confirm dialog is missing ${want}`)
  }
  const promptHTML = renderToString(<DialogBox kind="prompt" opts={{ title: 'Save this query', label: 'Name', defaultValue: 'orders' }} onDone={noop} />)
  if (!promptHTML.includes('value="orders"') || !promptHTML.includes('Save')) throw new Error('the prompt dialog did not render its field')
  return 'none found; confirm and prompt render'
})

check('handoff: no page reads a handoff straight out of sessionStorage', () => {
  // A handoff is one page telling another what to open — "chart this capture",
  // "analyse this cluster-dump", "open this timeline". Every one of them used to
  // be read in a mount-only effect, which was correct while App rendered a single
  // page and is wrong under tabs: an already-open tab is never unmounted, so
  // arriving at it ran no effect and the handoff sat unread while the page showed
  // whatever it showed before. That is not a visible failure — it looks like the
  // button did nothing — so the rule is checked rather than remembered.
  const { readFileSync, readdirSync } = nodeFs
  const offenders = []
  for (const dir of ['src/pages', 'src/components']) {
    for (const file of readdirSync(new URL(`../${dir}`, import.meta.url))) {
      if (!/\.jsx$/.test(file)) continue
      const text = readFileSync(new URL(`../${dir}/${file}`, import.meta.url), 'utf8')
      if (/sessionStorage\.(getItem|setItem)/.test(text)) offenders.push(`${dir}/${file}`)
    }
  }
  if (offenders.length) {
    throw new Error(`these touch sessionStorage directly instead of lib/handoff.js, and will miss a handoff to an already-open tab: ${offenders.join(', ')}`)
  }
  return 'every handoff goes through useHandoff/sendHandoff'
})

check('polling: every page that polls goes through the shared hook', () => {
  // A page that keeps its own setInterval would keep running behind a hidden tab,
  // which is exactly the bug this hook exists to prevent — and it would do it
  // silently. So the rule is checked rather than remembered.
  const { readFileSync, readdirSync } = nodeFs
  const dir = 'src/pages'
  const offenders = []
  for (const file of readdirSync(new URL(`../${dir}`, import.meta.url))) {
    if (!/\.jsx$/.test(file)) continue
    const text = readFileSync(new URL(`../${dir}/${file}`, import.meta.url), 'utf8')
    // setInterval is the polling primitive; setTimeout is used for one-shot
    // niceties (a toast that fades, a debounce) and is not a loop.
    if (text.includes('setInterval(') && !text.includes("from '../lib/usePolling.jsx'")) {
      offenders.push(file)
    }
  }
  if (offenders.length) {
    throw new Error(`these pages poll with a raw setInterval and would keep running while hidden: ${offenders.join(', ')}`)
  }
  return 'no page polls outside the hook'
})

check('operator summary: the page mounts before any capture is loaded', () =>
  renderToString(<OperatorSummary />))

check('operator summary: every panel renders a full model', () => {
  renderToString(<OpVerdicts verdicts={OP_MODEL.verdicts} />)
  renderToString(<OpFindings findings={OP_MODEL.findings} />)
  renderToString(<OpWorkloads workloads={OP_MODEL.workloads} />)
  renderToString(<OpPods pods={OP_MODEL.pods} />)
  renderToString(<OpCRs crs={OP_MODEL.crs} />)
  renderToString(<OpOperators operators={OP_MODEL.operators} />)
  renderToString(<OpDeployment deployment={OP_MODEL.deployment} />)
  renderToString(<OpImages images={OP_MODEL.images} />)
  renderToString(<OpSecrets secrets={OP_MODEL.secrets} />)
  renderToString(<OpBackups backups={OP_MODEL.backups} />)
  renderToString(<OpCerts certs={OP_MODEL.certs} />)
  renderToString(<OpStorage storage={OP_MODEL.storage} />)
  renderToString(<OpLogs logs={OP_MODEL.logs} />)
  renderToString(<OpGalera galera={OP_MODEL.galera} />)
  renderToString(<OpPodSummaries summaries={OP_MODEL.podSummaries} />)
  renderToString(<OpBackupLogs logs={OP_MODEL.backupLogs} />)
  renderToString(<OpExtras model={OP_MODEL} />)
  return `${OP_MODEL.findings.length} findings, ${OP_MODEL.pods.length} pods, ${OP_MODEL.backups.length} backups, ${OP_MODEL.certs.length} certs`
})

check('operator summary: an empty model says so rather than rendering nothing', () => {
  // A healthy cluster is a real result, and each panel has to say which kind of
  // empty it is — "every pod is fine" and "this capture had no operator in it"
  // are different answers and must not both render as blank.
  for (const html of [
    renderToString(<OpPods pods={[]} />),
    renderToString(<OpCRs crs={[]} />),
    renderToString(<OpOperators operators={[]} />),
    renderToString(<OpWorkloads workloads={[]} />),
    renderToString(<OpFindings findings={[]} />),
    renderToString(<OpDeployment />),
    renderToString(<OpImages images={[]} />),
    renderToString(<OpSecrets secrets={[]} />),
    renderToString(<OpBackups backups={[]} />),
    renderToString(<OpCerts certs={[]} />),
    renderToString(<OpStorage storage={[]} />),
    renderToString(<OpLogs />),
    renderToString(<OpGalera galera={[]} />),
    renderToString(<OpPodSummaries summaries={[]} />),
    renderToString(<OpBackupLogs logs={[]} />),
    renderToString(<OpExtras model={{}} />),
  ]) {
    if (!/[A-Za-z]{4}/.test(html)) throw new Error(`empty panel rendered nothing: ${html}`)
  }
  // Undefined must be as safe as empty — a model from an older capture may not
  // carry every key.
  renderToString(<OpPods />)
  renderToString(<OpCRs />)
  renderToString(<OpVerdicts />)
  return 'empty and undefined both render'
})

check('palette: every Infrastructure Library label is unique', () => {
  // `paletteGroups` lives inside StackEditor and is not exported, so this reads it back
  // out of the source the way the dangling-help check above does. The uniqueness is
  // load-bearing, not cosmetic: a label is the stable id of a "recently used" entry
  // (`paletteItems.find((it) => it.label === l)`), so two entries sharing one make the
  // second unreachable from recents and silently add the first instead. That is exactly
  // what "InnoDB / GR" did, in MySQL (Percona) and MySQL (Community), until it was found
  // by reading the file rather than by anything failing.
  const text = nodeFs.readFileSync(new URL('../src/pages/StackDesigner.jsx', import.meta.url), 'utf8')
  const start = text.indexOf('const paletteGroups = ')
  const end = text.indexOf('\n  ]', start)
  if (start < 0 || end < 0) throw new Error('could not find paletteGroups in StackDesigner.jsx')
  const block = text.slice(start, end)
  // And the catalog is filtered before anything reads it, which is what keeps the
  // experimental switch covering the docked library, its search and the add menu
  // at once — they all build from this one array.
  if (!/const paletteGroups = visibleGroups\(\[/.test(text)) {
    throw new Error('paletteGroups no longer goes through visibleGroups — experimental entries would be offered to everyone')
  }
  const labels = [...block.matchAll(/label: '([^']*)'/g)].map((m) => m[1])
  const groups = [...block.matchAll(/title: '([^']*)'/g)].map((m) => m[1])
  const seen = new Set()
  const dupes = labels.filter((l) => (seen.has(l) ? true : (seen.add(l), false)))
  if (dupes.length) throw new Error(`duplicate palette labels: ${[...new Set(dupes)].join(', ')}`)
  if (new Set(groups).size !== groups.length) throw new Error('duplicate palette group titles')
  return `${labels.length} entries across ${groups.length} categories, all distinct`
})

check('docs links: every docURL() in the app points at a file that exists', () => {
  // The app links out to its own documentation, and a link to a renamed or deleted page still
  // looks like a link — it just 404s for whoever clicks it, which nothing in a build notices.
  // The changelog's own doc paths have this in Go (TestNoteDocsExist); this is the other half,
  // for the ones written into the pages.
  const { readFileSync, readdirSync, existsSync } = nodeFs
  const dirs = ['src/pages', 'src/components', 'src/lib', 'src/settings']
  const files = dirs.flatMap((d) =>
    readdirSync(new URL(`../${d}`, import.meta.url)).filter((f) => /\.jsx?$/.test(f)).map((f) => `${d}/${f}`))
  let found = 0
  for (const rel of files) {
    const text = readFileSync(new URL(`../${rel}`, import.meta.url), 'utf8')
    for (const m of text.matchAll(/docURL\('([^']+)'\)/g)) {
      found++
      // ../../../ from app/web/smoke back to the repository root.
      if (!existsSync(new URL(`../../../${m[1]}`, import.meta.url))) {
        throw new Error(`${rel} links to ${m[1]}, which is not in the repository`)
      }
    }
  }
  // And nothing writes the repository URL out longhand any more, which is what let one of these
  // drift in the first place.
  for (const rel of files) {
    const text = readFileSync(new URL(`../${rel}`, import.meta.url), 'utf8')
    if (/github\.com\/jaimesicam\/dbcanvas/.test(text) && !rel.endsWith('lib/repo.js')) {
      throw new Error(`${rel} writes the repository URL out longhand — use docURL()`)
    }
  }
  if (found === 0) throw new Error('no docURL() links found — has the helper been renamed?')
  return `${found} links`
})

check('tooltip: no call site references help text that does not exist', () => {
  // The catalogs are plain objects, so a typo'd or never-written key is `undefined` —
  // which Help and Hint quietly treat as "no tooltip". That is the right runtime
  // behaviour and a terrible failure mode to ship: the control simply has no
  // explanation and nothing says so. This reads the sources back and checks every
  // reference resolves. (It caught 19 of them: a catalog section that was never
  // actually written to the file, behind a shell command that had silently failed.)
  const { readFileSync, readdirSync } = nodeFs
  const catalogs = { HELP, MENU_HELP, TOOL_HELP, DEP_HELP, MORE_HELP, FTDC_HELP }
  const dirs = ['src/pages', 'src/components', 'src/lib', 'src/settings']
  const files = dirs.flatMap((d) =>
    readdirSync(new URL(`../${d}`, import.meta.url)).filter((f) => /\.jsx?$/.test(f)).map((f) => `${d}/${f}`))
  const dangling = []
  for (const rel of files) {
    const text = readFileSync(new URL(`../${rel}`, import.meta.url), 'utf8')
    for (const [name, cat] of Object.entries(catalogs)) {
      for (const m of text.matchAll(new RegExp(`\\b${name}\\.([A-Za-z_]\\w*)`, 'g'))) {
        if (!(m[1] in cat)) dangling.push(`${rel}: ${name}.${m[1]}`)
      }
      for (const m of text.matchAll(new RegExp(`\\b${name}\\['([^']+)'\\]`, 'g'))) {
        if (!(m[1] in cat)) dangling.push(`${rel}: ${name}['${m[1]}']`)
      }
    }
  }
  if (dangling.length) throw new Error(`${dangling.length} dangling: ${dangling.slice(0, 8).join(', ')}`)
  return `${files.length} files, all references resolve`
})

check('tooltip: placement flips and clamps to stay on screen', () => {
  globalThis.window = { innerWidth: 1000, innerHeight: 800 }
  const bubble = { width: 300, height: 100 }
  const r = (top, left) => ({ top, bottom: top + 20, left, right: left + 20, width: 20, height: 20 })

  // Room above: the preferred side is used, and the bubble is centred on the trigger.
  const above = place(r(400, 500), bubble, 'top')
  if (above.top !== 400 - 100 - 8) throw new Error(`expected to sit above, got top ${above.top}`)
  if (above.left !== 510 - 150) throw new Error(`expected to centre, got left ${above.left}`)

  // Against the top edge there is no room above, so it flips below.
  const flipped = place(r(10, 500), bubble, 'top')
  if (flipped.top !== 10 + 20 + 8) throw new Error(`expected to flip below, got top ${flipped.top}`)

  // A trigger at the right edge — a field in a docked panel — is clamped, not centred.
  const clamped = place(r(400, 980), bubble, 'top')
  if (clamped.left !== 1000 - 300 - 6) throw new Error(`expected a right-edge clamp, got left ${clamped.left}`)
  if (clamped.left + bubble.width > 1000) throw new Error('bubble runs off the right edge')

  // And at the left edge it never goes negative.
  const left = place(r(400, 0), bubble, 'top')
  if (left.left < 0) throw new Error(`bubble runs off the left edge: ${left.left}`)

  // Taller than the viewport in both directions: still fully on screen.
  const tall = place(r(400, 500), { width: 300, height: 900 }, 'top')
  if (tall.top < 0 || tall.top + 900 > 800 + 900) throw new Error(`unclamped vertical: ${tall.top}`)

  // A card near the top of the canvas, under the toolbar: placed above it would cover the
  // toolbar, so it goes below; with nothing to avoid it keeps the preferred side.
  const toolbar = { top: 60, bottom: 140, left: 0, right: 1000 }
  const card = r(200, 500)
  const clear = place(card, bubble, 'top', [toolbar])
  if (clear.top !== 200 + 20 + 8) throw new Error(`expected below the card, clear of the toolbar, got top ${clear.top}`)
  if (place(card, bubble, 'top').top !== 200 - 100 - 8) throw new Error('without an avoid list the preferred side changed')
  // Preferring below, with room below, it stays below.
  if (place(card, bubble, 'bottom', [toolbar]).top !== 228) throw new Error('bottom placement moved')
  delete globalThis.window
  return 'ok'
})

check('toolbar tooltips: they wait, stay short and open below the whole toolbar', () => {
  globalThis.window = { innerWidth: 1000, innerHeight: 800 }
  // A toolbar wrapped onto two rows; a button on the first. Placed against the button the
  // bubble covers the second row; placed against the bar it starts below it.
  const bar = { top: 60, bottom: 140, left: 0, right: 1000 }
  const button = { top: 66, bottom: 94, left: 480, right: 520, width: 40, height: 28 }
  const bubble = { width: 240, height: 60 }
  const pos = place(barRect(button, bar), bubble, 'bottom')
  if (pos.top < bar.bottom) throw new Error(`bubble at ${pos.top} covers the toolbar (ends at ${bar.bottom})`)
  if (pos.left !== 500 - 120) throw new Error(`expected centred on the button, got left ${pos.left}`)
  if (barRect(button, null) !== button) throw new Error('no bar should leave the trigger rect as it is')
  delete globalThis.window

  // Every tooltip in the designer's toolbar is a BarHint, and none of their texts runs long.
  const src = nodeFs.readFileSync(new URL('../src/pages/StackDesigner.jsx', import.meta.url), 'utf8')
  const a = src.indexOf('<div ref={barRef} data-tip-avoid')
  const bar2 = src.slice(a, src.indexOf('{/* canvas + node palette (at the left)', a))
  if (/<Hint\b/.test(bar2)) throw new Error('a toolbar button still uses a plain Hint (opens at once, over the toolbar)')
  const keys = [...bar2.matchAll(/HELP\.(ui\w+)/g)].map((m) => m[1])
  if (keys.length < 8) throw new Error(`expected the toolbar's help keys, found ${keys.length}`)
  const long = [...new Set(keys)].filter((k) => typeof HELP[k] === 'string' && HELP[k].length > 120)
  if (long.length) throw new Error(`toolbar tooltips over 120 characters: ${long.join(', ')}`)
  return `${new Set(keys).size} toolbar tooltips`
})

check('tooltips: switching them off takes the "?" with them', () => {
  // The preference is only visible through the context, so each case is rendered under
  // one — which is also the closest thing to how it reaches a real component.
  const under = (tooltips, node) => renderToString(
    <SettingsCtx.Provider value={{ settings: { tooltips }, save: noop, system: {}, saveSystem: noop, loaded: true }}>
      {node}
    </SettingsCtx.Provider>,
  )

  // On: the "?" is a real button, reachable from the keyboard.
  const on = under('on', <Help text="what this control is for" />)
  if (!/<button/.test(on)) throw new Error(`no "?" button with tooltips on: ${on}`)

  // Off: nothing at all. A "?" that cannot answer is worse than no "?", and it would
  // still take its space beside the label.
  const off = under('off', <Help text="what this control is for" />)
  if (off.replaceAll('<!-- -->', '').trim() !== '') throw new Error(`tooltips off still rendered: ${off}`)

  // What Hint wraps is CONTENT, not an affordance, so it survives — only the
  // explanation goes, and it goes without the wrapper that would shift the layout.
  const hintOff = under('off', <Hint text="the pool size in bytes"><b>3 GiB</b></Hint>)
  if (!hintOff.includes('3 GiB')) throw new Error(`the value went with the tooltip: ${hintOff}`)
  if (/<span/.test(hintOff)) throw new Error(`a disabled tooltip left its wrapper behind: ${hintOff}`)
  const hintOn = under('on', <Hint text="the pool size in bytes"><b>3 GiB</b></Hint>)
  if (!/<span/.test(hintOn) || !hintOn.includes('3 GiB')) throw new Error(`hint on = ${hintOn}`)

  // An unset preference — a stored row from before the field, a component rendered
  // before the fetch lands — is ON. Losing every explanation to a value nobody chose
  // would be the worst way for this to fail.
  const unset = under(undefined, <Help text="what this control is for" />)
  if (!/<button/.test(unset)) throw new Error('an unset preference hid the tooltips')
  const noProvider = renderToString(<Help text="what this control is for" />)
  if (!/<button/.test(noProvider)) throw new Error('outside the provider the tooltips vanished')
  return 'on, off, unset, and no provider'
})

check('settings: the tooltip switch', () => {
  const html = renderToString(<TooltipOptions value="on" onPick={noop} />)
  // The hints quote the "?" itself, which arrives escaped.
  const flat = html.replaceAll('&quot;', '"').replaceAll('&#x27;', "'").replaceAll('&amp;', '&')
  for (const m of TOOLTIP_MODES) {
    if (!flat.includes(m.label)) throw new Error(`the ${m.id} choice is not offered`)
    if (!flat.includes(m.hint)) throw new Error(`the ${m.id} choice does not say what it does`)
  }
  // Which one you get if you never touch this has to be on the row itself.
  if (!/Shown[\s\S]{0,120}\(default\)/.test(html)) throw new Error('the row does not mark the default')
  // And the row says what stays behind, or "Hidden" reads as "lose the help entirely".
  if (!/hint under a field stays/.test(html)) throw new Error('the row does not say what survives')
  const off = renderToString(<TooltipOptions value="off" onPick={noop} />)
  if (off === html) throw new Error('the row renders identically whichever is selected')
  return html
})

// --- the API page ---------------------------------------------------------------
//
// These render with fixtures shaped exactly like the server's responses, because the
// failure this file exists to catch is a missing Icon (Code, Key and Sparkles are all
// new) blanking the page the first time somebody opens it.

const apiTokens = [
  { id: 1, name: 'scripts on thinkpad', prefix: 'dbc_a1b2c3d4', scope: 'write',
    createdAt: '2026-09-01T10:00:00Z', expiresAt: '2026-12-01T10:00:00Z',
    lastUsedAt: '2026-09-02T08:00:00Z', state: 'active', username: 'jaime' },
  { id: 2, name: 'read-only dashboard', prefix: 'dbc_9f8e7d6c', scope: 'read',
    createdAt: '2026-08-01T10:00:00Z', expiresAt: '2026-08-31T10:00:00Z',
    state: 'expired', username: 'jaime' },
  { id: 3, name: 'leaked, revoked', prefix: 'dbc_00112233', scope: 'admin',
    createdAt: '2026-07-01T10:00:00Z', revokedAt: '2026-07-02T10:00:00Z',
    state: 'revoked', username: 'admin' },
  // No expiry at all — the admin-only case, and the one a naive date format breaks on.
  { id: 4, name: 'never expires', prefix: 'dbc_44556677', scope: 'write',
    createdAt: '2026-06-01T10:00:00Z', state: 'active', username: 'admin' },
]

const apiEndpoints = [
  { method: 'GET', path: '/api/stacks', group: 'Stacks', summary: 'The stacks you own.', auth: 'user', scope: 'read' },
  { method: 'POST', path: '/api/stacks/{id}/deploy', group: 'Stacks', summary: 'Provision every node.',
    auth: 'user', scope: 'write', params: [{ name: 'id', help: "The stack's numeric id." }] },
  { method: 'PUT', path: '/api/system/settings', group: 'System', summary: 'Change the system settings.',
    auth: 'admin', scope: 'admin' },
  { method: 'POST', path: '/api/ftdc/upload', group: 'FTDC Summary', summary: 'Upload diagnostic data.',
    auth: 'user', scope: 'write', media: 'multipart' },
  { method: 'GET', path: '/api/notifications/stream', group: 'Notifications', summary: 'Live events.',
    auth: 'user', scope: 'read', media: 'sse' },
  { method: 'GET', path: '/api/stacks/{id}/nodes/{nid}/term', group: 'Nodes', summary: 'Open a console.',
    auth: 'user', scope: 'read', media: 'websocket',
    params: [{ name: 'id', help: 'stack' }, { name: 'nid', help: 'node' }] },
  { method: 'GET', path: '/api/templates/{id}/export', group: 'Templates', summary: 'Download a template.',
    auth: 'user', scope: 'read', media: 'download', params: [{ name: 'id', help: 'template' }] },
]

check('api page: the whole thing mounts', () => renderToString(<Api />))

check('api page: token table, every state', () =>
  renderToString(<ApiTokenTable tokens={apiTokens} onRevoke={() => {}} />))

check('api page: token table with owners (the admin view)', () =>
  renderToString(<ApiTokenTable tokens={apiTokens} onRevoke={() => {}} showOwner />))

check('api page: an empty token list says what to do', () => {
  const html = renderToString(<ApiTokenTable tokens={[]} />)
  if (!/No tokens yet/.test(html)) throw new Error('the empty state does not explain itself')
  return html
})

check('api page: a loading token table does not claim to be empty', () => {
  const html = renderToString(<ApiTokenTable tokens={undefined} />)
  if (/No tokens yet/.test(html)) throw new Error('a pending fetch rendered as "no tokens"')
  return html
})

check('api page: the create form offers every scope and a token that never expires', () => {
  const html = renderToString(
    <ApiCreateToken maxDays={365} onCreated={() => {}} onError={() => {}} />)
  if (!/>Never</.test(html)) throw new Error('a never-expiring token was not offered')
  if (!/>admin</.test(html)) throw new Error('the admin scope was not offered')
  return html
})

check('api page: a low instance ceiling hides the longer lifetimes', () => {
  const html = renderToString(
    <ApiCreateToken maxDays={14} onCreated={() => {}} onError={() => {}} />)
  if (/>90 days</.test(html)) throw new Error('offered 90 days when the ceiling is 14')
  if (!/>7 days</.test(html)) throw new Error('did not offer a lifetime under the ceiling')
  return html
})

check('api page: the one-time secret panel', () => {
  const html = renderToString(
    <ApiFreshSecret data={{ token: apiTokens[0], secret: 'dbc_' + 'x'.repeat(43) }} onDismiss={() => {}} />)
  if (!/one and only time/.test(html)) throw new Error('the panel does not warn that this is the last look')
  return html
})

check('api page: an endpoint row, collapsed and every media kind', () =>
  apiEndpoints.map((ep) => renderToString(<ApiEndpointRow ep={ep} />)).join(''))

check('api page: snippets', () =>
  renderToString(<ApiSnippet label="curl" text={'curl -s http://x/api/stacks'} />))

check('api page: getting started shows a token, the dbcanvas command and how access works', () => {
  const html = renderToString(<ApiGettingStarted />)
  for (const want of ['Authorization: Bearer', 'dbcanvas token create', 'dbcanvas up -f', '127.0.0.1 only', 'Every command']) {
    if (!html.includes(want)) throw new Error(`getting started does not mention "${want}"`)
  }
  if (html.includes('dbcanvas-cli') || html.includes('/api/cli/download')) throw new Error('getting started still offers dbcanvas-cli')
  return 'token, command, access'
})

check('api page: the command list, in each state it can be in', () => {
  // Fetched from this build (app/clihelp.go): not yet, the usage, or why there is none.
  const loading = renderToString(<ApiCliHelpText state={null} />)
  if (!/Loading/.test(loading)) throw new Error('nothing says it is loading')
  const help = renderToString(<ApiCliHelpText state={{ help: 'Usage:\n  dbcanvas ls   list your stacks\n' }} />)
  if (!help.includes('dbcanvas ls') || !help.includes('Usage:')) throw new Error('the usage text is not shown')
  if (!renderToString(<ApiCliHelpText state={{ error: 'network' }} />).includes('network')) {
    throw new Error('a failed fetch says nothing')
  }
  // Collapsed until asked for, so a page nobody expands fetches nothing.
  const collapsed = renderToString(<ApiCliCommands />)
  if (collapsed.includes('Loading')) throw new Error('the panel fetches before it is opened')
  return 'loading, help, error'
})

check('api page: the endpoint browser mounts before its fetch lands', () =>
  renderToString(<ApiEndpoints />))

check('api page: curl lines suit the media kind', () => {
  const by = Object.fromEntries(apiEndpoints.map((ep) => [`${ep.method} ${ep.path}`, ep]))
  const get = curlFor(by['GET /api/stacks'], 'http://x')
  if (!/^curl -s /.test(get) || /-X GET/.test(get)) throw new Error(`GET: ${get}`)
  const post = curlFor(by['POST /api/stacks/{id}/deploy'], 'http://x')
  if (!/-X POST/.test(post) || /\{id\}/.test(post)) throw new Error(`POST kept a placeholder brace: ${post}`)
  const upload = curlFor(by['POST /api/ftdc/upload'], 'http://x')
  if (!/-F file=@/.test(upload)) throw new Error(`upload: ${upload}`)
  const stream = curlFor(by['GET /api/notifications/stream'], 'http://x')
  if (!/curl -N/.test(stream)) throw new Error(`sse: ${stream}`)
  const dl = curlFor(by['GET /api/templates/{id}/export'], 'http://x')
  if (!/-OJ/.test(dl)) throw new Error(`download: ${dl}`)
  // A WebSocket cannot be curled, and pretending otherwise would be worse than
  // saying so.
  const ws = curlFor(by['GET /api/stacks/{id}/nodes/{nid}/term'], 'http://x')
  if (/^curl/.test(ws) || !/WebSocket/.test(ws)) throw new Error(`websocket: ${ws}`)
  return get + post + upload + stream + dl + ws
})

check('api page: every wildcard is substituted in the examples', () => {
  for (const ep of apiEndpoints) {
    // The websocket "example" is a comment naming the endpoint, so it quotes the
    // path verbatim — braces and all — on purpose. Every actual command must not.
    const lines = ep.media === 'websocket' ? [] : [curlFor(ep, 'http://x')]
    for (const line of lines) {
      if (/\{[a-zA-Z0-9_]+\}/.test(line)) throw new Error(`${ep.method} ${ep.path}: ${line}`)
    }
  }
  if (samplePath('/api/stacks/{id}/nodes/{nid}/fs/list') !== '/api/stacks/1/nodes/node-1/fs/list') {
    throw new Error(samplePath('/api/stacks/{id}/nodes/{nid}/fs/list'))
  }
  return 'ok'
})

check('api page: search matches path, summary and method', () => {
  const ep = apiEndpoints[1] // POST /api/stacks/{id}/deploy — "Provision every node."
  const cases = [['', true], ['deploy', true], ['DEPLOY', true], ['provision', true],
    ['POST /api/stacks', true], ['stacks deploy', true], ['benchmark', false], ['deploy benchmark', false]]
  for (const [q, want] of cases) {
    if (epMatches(ep, q) !== want) throw new Error(`matches(${JSON.stringify(q)}) !== ${want}`)
  }
  return 'ok'
})

check('api page: expiry is described in the units that matter', () => {
  const at = (ms) => new Date(Date.now() + ms).toISOString()
  const cases = [
    // A minute of slack: the text floors, and a millisecond between here and expiryText made it 29.
    [{ state: 'active', expiresAt: at(30 * 86400000 + 60000) }, /30 days left/],
    [{ state: 'active', expiresAt: at(5 * 3600000 + 60000) }, /5 hours left/],
    [{ state: 'active', expiresAt: at(60000) }, /Under an hour/],
    [{ state: 'expired', expiresAt: at(-86400000) }, /Expired/],
    [{ state: 'revoked', expiresAt: at(86400000) }, /Revoked/],
    [{ state: 'active' }, /Never expires/],
    [{ state: 'active', expiresAt: 'nonsense' }, /—/],
  ]
  for (const [tok, want] of cases) {
    const got = expiryText(tok)
    if (!want.test(got)) throw new Error(`${JSON.stringify(tok)} -> ${got}`)
  }
  if (relDate(undefined) !== '—' || relDate('nonsense') !== '—') throw new Error('relDate on a missing stamp')
  return 'ok'
})

check('api page: every method, scope and media kind has a label', () => {
  for (const mm of ['GET', 'POST', 'PUT', 'DELETE']) {
    if (!METHOD_TONE[mm]) throw new Error(`no tone for ${mm}`)
  }
  for (const sc of ['read', 'write', 'admin']) {
    if (!SCOPE_TEXT[sc]) throw new Error(`no explanation for scope ${sc}`)
    if (!TOKEN_STATE_TONE.active) throw new Error('no tone for an active token')
  }
  for (const md of ['multipart', 'download', 'sse', 'websocket']) {
    if (!MEDIA_TEXT[md] || !MEDIA_LABEL[md]) throw new Error(`no label/explanation for media ${md}`)
  }
  if (!EXPIRY_CHOICES.some((c) => c.days === 0)) throw new Error('no "never" choice')
  return 'ok'
})

check('node tiles: each product its spec gradient (MongoDB green), neutral types tinted', () => {
  const want = { psmdb: '#3FB27F', psmrs: '#3FB27F', ps: '#1E9BD7', pxc: '#1E9BD7', patroni: '#5B7BD9', valkey: '#E4572E',
    pmm: '#F59E0B', sambaad: '#E0559B', seaweedfs: '#17C3B2', intranet: '#8B95A7', proxysql: '#9B7BFF', k3d: '#326CE5', linuxclient: '#64748B' }
  for (const [type, from] of Object.entries(want)) {
    if (tileGradient(type)?.[0] !== from) throw new Error(`${type} tile starts ${tileGradient(type)?.[0]}, want ${from}`)
    if (tileStyle(type)['--tile-from'] !== from) throw new Error(`${type} tile style lacks its gradient`)
  }
  if (tileGradient('keycloak') !== null || tileStyle('keycloak')['--tile-from']) throw new Error('a type with no gradient got one')
  return 'ok'
})

check('theme: Canvas in Light, Dark or System, and the old themes keep their mode', () => {
  const ids = THEMES.map((t) => t.id).join(',')
  if (ids !== 'system,light,dark') throw new Error(`themes offered: ${ids}`)
  for (const [old, want] of [['glass-light', 'light'], ['solarized', 'light'], ['glass-dark', 'dark'], ['midnight', 'dark'],
    ['synthwave', 'dark'], ['forest', 'dark'], ['system', 'system'], [null, 'system'], ['', 'system'], ['chartreuse', 'system']]) {
    if (themeId(old) !== want) throw new Error(`${old} became ${themeId(old)}, want ${want}`)
  }
  if (resolveTheme('system', true) !== 'dark' || resolveTheme('system', false) !== 'light') throw new Error('System does not follow the OS')
  if (resolveTheme('light', true) !== 'light') throw new Error('Light should not follow the OS')

  // Both modes define every token the app reads, and no Look or old theme is left in the
  // stylesheet to be selected by a stale attribute.
  const css = nodeFs.readFileSync(new URL('../src/index.css', import.meta.url), 'utf8')
  const block = (sel) => {
    const i = css.indexOf(sel)
    if (i < 0) throw new Error(`no ${sel} block`)
    return css.slice(i, css.indexOf('}', i))
  }
  const dark = block(':root, [data-theme="dark"] {'), light = block('[data-theme="light"] {')
  for (const tok of ['--bg', '--surface', '--surface2', '--border', '--fg', '--muted', '--primary', '--primary-fg', '--primary-soft',
    '--accent', '--success', '--warning', '--danger', '--info', '--grid', '--grad-from', '--grad-to', '--grad-fg', '--node-5']) {
    if (!dark.includes(`${tok}:`)) throw new Error(`dark lacks ${tok}`)
    if (!light.includes(`${tok}:`)) throw new Error(`light lacks ${tok}`)
  }
  if (/data-look|glass-(dark|light)|midnight|synthwave/.test(css.replace(/\/\*[\s\S]*?\*\//g, ''))) throw new Error('a Look or an old theme is still styled')
  // One status palette: the status-* names alias success / warning / danger, and the old
  // separate triad (its yellow above all) is gone.
  if (!/--status-ok:var\(--success\); --status-warn:var\(--warning\); --status-crit:var\(--danger\)/.test(css)) throw new Error('status-* do not alias the theme tokens')
  if (/#fde047|#34d399|#f43f5e/i.test(css)) throw new Error('the old status triad is still defined')
  if (!/"Geist Variable"/.test(css) || !/"Geist Mono Variable"/.test(css)) throw new Error('the type is not Geist')
  return ids
})

// --- What's new ------------------------------------------------------------------

const whatsNewData = {
  version: '0.2.0',
  seen: '0.1.0',
  hasUnseen: true,
  notes: [
    { version: '0.2.0', date: '2026-09-02', title: 'An HTTP API', body: 'Every endpoint, documented.', doc: 'docs/API.md' },
    { version: '0.1.0', date: '2026-09-01', title: 'Tooltips', body: '345 pieces of help.' },
  ],
  unseen: [
    { version: '0.2.0', date: '2026-09-02', title: 'An HTTP API', body: 'Every endpoint, documented.', doc: 'docs/API.md' },
  ],
}

check("what's new: the dialog, opened by itself", () => {
  const html = renderToString(
    <WhatsNew data={whatsNewData} open acknowledging onClose={() => {}} />)
  if (!/What&#x27;s new in DBCanvas|What's new in DBCanvas/.test(html)) throw new Error('no heading')
  if (!/Got it/.test(html)) throw new Error('no acknowledge button')
  // Auto-opened, it shows only the unread notes.
  if (/Tooltips/.test(html)) throw new Error('an already-read note was shown in the auto-open')
  return html
})

check("what's new: reopened from the link, it shows everything", () => {
  const html = renderToString(
    <WhatsNew data={whatsNewData} open acknowledging={false} onClose={() => {}} />)
  if (!/Tooltips/.test(html)) throw new Error('the full list is missing older notes')
  if (/Got it/.test(html)) throw new Error('a deliberate reopen should not offer to acknowledge')
  return html
})

check("what's new: closed renders nothing, and neither does an empty changelog", () => {
  if (renderToString(<WhatsNew data={whatsNewData} open={false} onClose={() => {}} />) !== '') {
    throw new Error('a closed dialog rendered something')
  }
  const empty = { version: '0.2.0', hasUnseen: false, notes: [], unseen: [] }
  if (renderToString(<WhatsNew data={empty} open onClose={() => {}} />) !== '') {
    throw new Error('an empty changelog rendered an empty dialog')
  }
  return 'ok'
})

check("what's new: the header link, with and without something unread", () => {
  const unread = renderToString(<WhatsNewLink data={whatsNewData} onClick={() => {}} />)
  if (!/0\.2\.0/.test(unread)) throw new Error('the link does not show the version')
  const read = renderToString(
    <WhatsNewLink data={{ ...whatsNewData, hasUnseen: false }} onClick={() => {}} />)
  if (read.length >= unread.length) throw new Error('the unread dot is not rendered')
  // Before the fetch lands there is nothing to link to.
  if (renderToString(<WhatsNewLink data={null} onClick={() => {}} />) !== '') {
    throw new Error('the link rendered before its data arrived')
  }
  return unread + read
})


// ---- the cr.yaml editor -------------------------------------------------------------
// The form is generated from the operator's CRD, so what has to be right here is not any one
// control but the contract with the API server: the patch. It is a JSON merge patch, and every
// one of its rules is a way to destroy a running cluster if it is wrong — a missing null leaves
// a field set, a merged array rewrites a backup schedule nobody touched.
const crSchema = {
  kind: 'PerconaXtraDBCluster', resource: 'pxc', group: 'pxc.percona.com', version: 'v1',
  cluster: 'cluster1', namespace: 'pxc', operator: 'pxc', status: 'ready',
  groups: [
    { id: 'cluster', label: 'Cluster', sections: ['pause', 'unsafeFlags'], note: 'The top of cr.yaml.' },
    { id: 'database', label: 'Database', sections: ['pxc'] },
    { id: 'backup', label: 'Backup', sections: ['backup'] },
  ],
  sections: [
    { name: 'pause', path: 'pause', type: 'boolean', help: 'Stop the cluster without deleting it.' },
    { name: 'unsafeFlags', path: 'unsafeFlags', type: 'object', fields: [
      { name: 'pxcSize', path: 'unsafeFlags.pxcSize', type: 'boolean', help: 'Allow fewer than three PXC pods.' },
    ] },
    { name: 'pxc', path: 'pxc', type: 'object', fields: [
      { name: 'size', path: 'pxc.size', type: 'integer', min: 1, default: 3, help: 'How many Galera members.' },
      { name: 'image', path: 'pxc.image', type: 'string' },
      { name: 'configuration', path: 'pxc.configuration', type: 'string' },
      { name: 'mysqlAllocator', path: 'pxc.mysqlAllocator', type: 'string', enum: ['jemalloc', 'tcmalloc'] },
      { name: 'affinity', path: 'pxc.affinity', type: 'raw', raw: true, rawWhy: 'opaque' },
      { name: 'replicationChannels', path: 'pxc.replicationChannels', type: 'array', items: 'object', element: [
        { name: '', path: 'pxc.replicationChannels[]', type: 'object', fields: [
          { name: 'name', path: 'pxc.replicationChannels[].name', type: 'string' },
          { name: 'isSource', path: 'pxc.replicationChannels[].isSource', type: 'boolean' },
        ] },
      ] },
    ] },
    { name: 'backup', path: 'backup', type: 'object', fields: [
      { name: 'pitr', path: 'backup.pitr', type: 'object', fields: [
        { name: 'enabled', path: 'backup.pitr.enabled', type: 'boolean' },
        { name: 'storageName', path: 'backup.pitr.storageName', type: 'string' },
        { name: 'timeBetweenUploads', path: 'backup.pitr.timeBetweenUploads', type: 'integer' },
      ] },
      { name: 'storages', path: 'backup.storages', type: 'object', map: true, element: [
        { name: '', path: 'backup.storages.*', type: 'object', fields: [
          { name: 'type', path: 'backup.storages.*.type', type: 'string', enum: ['s3', 'filesystem', 'azure'] },
        ] },
      ] },
      { name: 'schedule', path: 'backup.schedule', type: 'array', items: 'object', element: [
        { name: '', path: 'backup.schedule[]', type: 'object', fields: [
          { name: 'name', path: 'backup.schedule[].name', type: 'string' },
          { name: 'storageName', path: 'backup.schedule[].storageName', type: 'string' },
        ] },
      ] },
    ] },
  ],
  spec: {
    pause: false,
    pxc: { size: 3, image: 'percona/percona-xtradb-cluster:8.4', affinity: { antiAffinityTopologyKey: 'none' } },
    backup: {
      pitr: { enabled: true, storageName: 'seaweedfs-binlog', timeBetweenUploads: 60 },
      storages: { seaweedfs: { type: 's3' } },
      schedule: [{ name: 'daily-backup', storageName: 'seaweedfs' }],
    },
  },
}

check('cr editor: the patch is a merge patch, with every rule it has', () => {
  const orig = crSchema.spec
  // A scalar changed deep in the tree carries only its own path.
  let patch = crPatch(orig, { ...orig, backup: { ...orig.backup, pitr: { ...orig.backup.pitr, enabled: false } } })
  if (JSON.stringify(patch) !== '{"backup":{"pitr":{"enabled":false}}}') {
    throw new Error(`a nested change must not carry its siblings: ${JSON.stringify(patch)}`)
  }
  // A removed key is null — that is how a merge patch deletes, and sending it absent instead
  // would leave the field set on the cluster.
  const noStorage = JSON.parse(JSON.stringify(orig))
  delete noStorage.backup.pitr.storageName
  patch = crPatch(orig, noStorage)
  if (patch.backup.pitr.storageName !== null) throw new Error('a removed field must be sent as null')
  // Arrays are replaced wholesale: merging them by position rewrites entries nobody edited.
  patch = crPatch(orig, { ...orig, backup: { ...orig.backup, schedule: [{ name: 'weekly', storageName: 'seaweedfs' }] } })
  if (!Array.isArray(patch.backup.schedule) || patch.backup.schedule.length !== 1) {
    throw new Error('an edited list is sent whole')
  }
  // No edit, no patch — this is what the footer counts, and what stops an empty Apply.
  if (Object.keys(crPatch(orig, orig)).length) throw new Error('an untouched form must produce no patch')
  if (Object.keys(crPatch(orig, JSON.parse(JSON.stringify(orig)))).length) {
    throw new Error('a deep copy is not a change')
  }
  // The paths the footer and the field markers read.
  const paths = changedPaths(crPatch(orig, { ...orig, pause: true, pxc: { ...orig.pxc, size: 5 } }))
  if (!paths.includes('pause') || !paths.includes('pxc.size') || paths.length !== 2) {
    throw new Error(`changed paths: ${paths.join(', ')}`)
  }
  return 'ok'
})

check('cr editor: paths address the draft without mutating it', () => {
  const base = { pxc: { size: 3 }, backup: { pitr: { enabled: true } } }
  const next = setAt(base, 'backup.pitr.enabled', false)
  if (base.backup.pitr.enabled !== true) throw new Error('setAt mutated the original — the diff would vanish')
  if (getAt(next, 'backup.pitr.enabled') !== false) throw new Error('setAt did not write')
  if (getAt(next, 'pxc.size') !== 3) throw new Error('setAt dropped a sibling')
  const gone = delAt(next, 'backup.pitr.enabled')
  if (getAt(gone, 'backup.pitr.enabled') !== undefined) throw new Error('delAt did not remove')
  if (getAt(next, 'backup.pitr.enabled') !== false) throw new Error('delAt mutated its input')
  // A path into nothing is undefined, not a crash: the form asks for values that are not set.
  if (getAt(base, 'nope.nothing.here') !== undefined) throw new Error('a missing path must read as undefined')
  // setAt creates the objects on the way down, which is how a field inside an unset section is set.
  if (getAt(setAt(base, 'pmm.serverHost', 'pmm-01'), 'pmm.serverHost') !== 'pmm-01') {
    throw new Error('setAt must create the parents it needs')
  }
  return 'ok'
})

check('cr editor: the review panel prints the patch as cr.yaml reads', () => {
  const out = yamlish({ backup: { pitr: { enabled: true, storageName: 'seaweedfs-binlog' } }, pxc: { size: 5 } }, 1)
  if (!out.includes('enabled: true') || !out.includes('storageName: seaweedfs-binlog')) {
    throw new Error(`scalars are not printed: ${out}`)
  }
  if (!out.includes('  backup:')) throw new Error('nesting is not indented')
  const list = yamlish({ schedule: [{ name: 'daily' }] }, 0)
  if (!list.includes('- ')) throw new Error('a list is not printed as a list')
  if (yamlish({ storageName: null }, 0).indexOf('null') < 0) throw new Error('a deletion must be visible in the review')
  return out
})

check('cr editor: search finds a field by its path, not just its name', () => {
  const backup = crSchema.sections.find((s) => s.name === 'backup')
  if (!matchField(backup, 'pitr')) throw new Error('a section must match on a field inside it')
  if (!matchField(backup, 'timebetweenuploads')) throw new Error('search is case-insensitive')
  if (!matchField(backup, 'storagename')) throw new Error('a field inside an array element must be findable')
  if (matchField(backup, 'jemalloc')) throw new Error('backup must not match a pxc field')
  const pxc = crSchema.sections.find((s) => s.name === 'pxc')
  if (!matchField(pxc, 'galera')) throw new Error('the help text is searchable too — it is the only prose the CRD has')
  if (!matchField(pxc, '')) throw new Error('an empty search shows everything')
  return 'ok'
})

check('cr editor: the whole form renders from a CRD model', () => {
  const html = renderToString(
    <CRFormEditor stackId={1} frame={{ id: 'f1' }} isServer preloaded={crSchema} />)
  // The header says what is being edited — this is a live object, not a file.
  if (!html.includes('PerconaXtraDBCluster') || !html.includes('cluster1')) throw new Error('the header does not name the object')
  // SSR splits interpolated text with comment markers, so compare on the text alone.
  const text = html.replace(/<!--.*?-->/g, '')
  if (!text.includes('pxc.percona.com/v1')) throw new Error('the CRD version is what makes the form trustworthy; show it')
  // The groups, the search, and the footer's resting state.
  for (const want of ['Cluster', 'Database', 'Backup', 'Find a field', 'No changes']) {
    if (!text.includes(want)) throw new Error(`missing from the editor: ${want}`)
  }
  // A field's live value, its type hint and its full path all reach the screen.
  if (!text.includes('spec.pause')) throw new Error('a field must show the path it patches')
  if (!text.includes('boolean')) throw new Error('the type hint is the only machine truth on screen; show it')
  return html.length + ' bytes'
})

check('secrets editor: the patch carries only what changed, encoded per kind', () => {
  // What leaves the browser is the whole safety question here: half of these values are
  // passwords, and an editor that re-sends every key on every apply rotates credentials nobody
  // asked to rotate.
  const obj = {
    kind: 'secret', name: 'k3d-00-secrets', namespace: 'default',
    entries: [
      { key: 'root', size: 13, value: 'root_password' },
      { key: 'monitor', size: 7, value: 'monitor' },
      { key: 'tls.key', size: 64, binary: true },
    ],
  }
  const draft = { root: 'new_password', monitor: 'monitor' }

  const p = objectPatchOf(obj, draft, [])
  if (Object.keys(p.set).join(',') !== 'root') throw new Error(`sent ${JSON.stringify(p.set)}`)
  if (p.set.root !== 'new_password') throw new Error('the new value did not travel')
  if (patchCount(p) !== 1) throw new Error(`counted ${patchCount(p)}`)

  // A binary key is never in the patch, even though it is on screen.
  if ('tls.key' in objectPatchOf(obj, { ...draft, 'tls.key': 'oops' }, []).set) {
    throw new Error('a binary key must not be writable')
  }

  // A removal names the key and drops any edit to it; a brand-new key is a set.
  const rm = objectPatchOf(obj, draft, ['monitor'])
  if (rm.remove.join(',') !== 'monitor') throw new Error(`remove = ${rm.remove}`)
  const added = objectPatchOf(obj, { ...draft, newkey: 'v' }, [])
  if (added.set.newkey !== 'v') throw new Error('a new key should be set')
  // Removing a key that was never in the object is nothing to send, not a null.
  if (objectPatchOf(obj, draft, ['ghost']).remove.length) throw new Error('a phantom removal was sent')
  return `${patchCount(rm)} pending`
})

check('secrets editor: review shows a config file and masks a password', () => {
  // Review exists so an apply is never a leap of faith — but a review panel that prints every
  // password at once undoes the point of revealing them one at a time.
  const secret = reviewText('secret', { set: { root: 'hunter2' }, remove: ['monitor'] })
  if (secret.includes('hunter2')) throw new Error('the review printed a password')
  if (!secret.includes('7 characters')) throw new Error('the review should say how long it is')
  if (!secret.includes('monitor: <removed>')) throw new Error('a removal must be visible in the review')

  const cm = reviewText('configmap', { set: { 'my.cnf': '[mysqld]\nmax_connections=1000' }, remove: [] })
  if (!cm.includes('max_connections=1000')) throw new Error('reviewing a my.cnf you cannot see is not a review')
  return 'masked, printed'
})

check('secrets editor: a value gets the editor its shape needs', () => {
  if (isMultiline('root_password')) throw new Error('a password is one line')
  if (!isMultiline('[mysqld]\nmax_connections=1000')) throw new Error('a config file needs a textarea')
  if (!isMultiline('x'.repeat(80))) throw new Error('80 characters in a panel-width input is unreadable')
  if (sizeLabel(13) !== '13 B' || sizeLabel(2048) !== '2.0 KiB') throw new Error(`sizeLabel: ${sizeLabel(13)}, ${sizeLabel(2048)}`)
  return 'input, textarea, sizes'
})

check('secrets editor: the panel mounts, and a worker node says where to go', () => {
  const html = renderToString(<K8sObjectEditor stackId={1} frame={{ id: 'f1' }} isServer />)
  const text = html.replace(/<!--.*?-->/g, '')
  for (const want of ['Secrets', 'ConfigMaps', 'Reading the cluster']) {
    if (!text.includes(want)) throw new Error(`missing from the editor: ${want}`)
  }
  const worker = renderToString(<K8sObjectEditor stackId={1} frame={{ id: 'f1' }} isServer={false} />)
  if (!worker.replace(/<!--.*?-->/g, '').includes('server')) throw new Error('a worker node should point at the server')
  return html.length + ' bytes'
})

check('cr editor: a list of plain values renders, and an entry has the type of its list', () => {
  const schema = { ...crSchema,
    groups: [{ id: 'lists', label: 'Lists', sections: ['sans', 'ports'] }],
    sections: [{ name: 'sans', path: 'sans', type: 'array', items: 'string' }, { name: 'ports', path: 'ports', type: 'array', items: 'integer' }],
    spec: { sans: ['db.example.net'] } }
  const html = renderToString(<CRFormEditor stackId={1} frame={{ id: 'f1' }} isServer preloaded={schema} />)
  for (const want of ['db.example.net', 'New sans entry', 'New ports entry', 'Remove db.example.net']) {
    if (!html.includes(want)) throw new Error(`missing: ${want}`)
  }
  const got = [listEntry(' a ', 'string'), listEntry('5', 'string'), listEntry('5', 'integer'), listEntry('5.5', 'integer'), listEntry('5.5', 'number'), listEntry('x', 'number'), listEntry('  ', 'integer'), listEntry('', 'string')]
  if (JSON.stringify(got) !== JSON.stringify(['a', '5', 5, undefined, 5.5, undefined, undefined, undefined])) throw new Error(JSON.stringify(got))
  return 'ok'
})

check('cr editor: the sections a group names are the ones it renders', () => {
  const db = renderToString(<CRFormEditor stackId={1} frame={{ id: 'f1' }} isServer preloaded={crSchema} />)
  // The first group is selected, so its sections are on screen and another group's are not.
  if (!db.includes('unsafeFlags')) throw new Error('the first group renders its own sections')
  if (db.includes('mysqlAllocator')) throw new Error('another group’s fields must not render until it is chosen')
  // A worker node has no kubectl, and the editor says so rather than failing to load.
  const worker = renderToString(<CRFormEditor stackId={1} frame={{ id: 'f1' }} isServer={false} />)
  if (!worker.includes('server')) throw new Error('an agent node must be told where the custom resource lives')
  return 'ok'
})


// ---- kubectl / Helm on a Linux Client -------------------------------------------------
// The version is the whole point of choosing this at design time rather than typing it into the
// node's terminal: kubectl is supported one minor either side of the API server, and the cluster
// it will talk to is on the same canvas. So the form has to SAY which version, and change its mind
// when a cluster is added.
check('linux client: the kubectl version follows the cluster on the canvas', () => {
  const node = { id: 'lc1', type: 'linuxclient', label: 'linuxclient1', lcKubectl: true, lcHelm: true, useProxy: false }
  const withCluster = renderToString(
    <K8sToolFields node={node} patchNode={noop} deployed={false}
      frames={[{ id: 'f1', type: 'k3d', label: 'k3d-00', k3dK3sVersion: 'v1.36.4-k3s1' }]} />)
  if (!withCluster.includes('k3d-00')) throw new Error('the form must name the cluster it matches')
  if (!withCluster.includes('v1.36.4')) throw new Error('the form must show the kubectl version it will install')
  if (withCluster.includes('k3s1')) throw new Error('the k3s suffix is not a kubectl release')
  // No cluster yet: say what happens instead of showing a version pulled from nowhere.
  const alone = renderToString(<K8sToolFields node={node} patchNode={noop} deployed={false} frames={[]} />)
  if (!alone.includes('No Kubernetes cluster on this canvas yet')) throw new Error('a lone client must say where its version comes from')
  // A frame with no pinned k3s ("latest") still names the cluster — the server resolves the tag.
  const unpinned = renderToString(
    <K8sToolFields node={node} patchNode={noop} deployed={false} frames={[{ id: 'f1', type: 'k3d', label: 'k3d-01', k3dK3sVersion: '' }]} />)
  if (!unpinned.includes('k3d-01')) throw new Error('an unpinned frame still decides the version')
  // Both tools off: no kubeconfig advice, because there is nothing to advise about.
  const off = renderToString(<K8sToolFields node={{ id: 'lc2' }} patchNode={noop} deployed={false} frames={[]} />)
  if (off.includes('kubeconfig')) throw new Error('the kubeconfig note belongs to a node that installs something')
  if (!withCluster.includes('kubeconfig')) throw new Error('a node with the tools on must be told it has no kubeconfig')
  return 'ok'
})

// cmctl is the third tool, and on its own it still gets the kubeconfig note: cert-manager's CLI talks
// to the cluster through a kubeconfig like the other two.
check('linux client: cmctl is offered, and on its own still gets the kubeconfig note', () => {
  const off = renderToString(<K8sToolFields node={{ id: 'lc3' }} patchNode={noop} deployed={false} frames={[]} />)
  if (!off.includes('Install cmctl')) throw new Error('the form must offer cmctl')
  const only = renderToString(<K8sToolFields node={{ id: 'lc3', lcCmctl: true }} patchNode={noop} deployed={false} frames={[]} />)
  if (!only.includes('kubeconfig')) throw new Error('cmctl alone must be told it has no kubeconfig')
  return 'ok'
})

// cfssl and cfssljson are one checkbox, and need no cluster — so no kubeconfig note on their own.
check('linux client: cfssl and cfssljson are one option, with no kubeconfig note', () => {
  const off = renderToString(<K8sToolFields node={{ id: 'lc4' }} patchNode={noop} deployed={false} frames={[]} />)
  if (!off.includes('Install cfssl and cfssljson')) throw new Error('the form must offer cfssl and cfssljson together')
  const only = renderToString(<K8sToolFields node={{ id: 'lc4', lcCfssl: true }} patchNode={noop} deployed={false} frames={[]} />)
  if (only.includes('kubeconfig')) throw new Error('cfssl alone does not need a kubeconfig')
  return 'ok'
})

// innodump, binlogsum and gcache-inspector are offered on every release, and the download note shows only once one is ticked.
check('linux client: innodump, binlogsum and gcache-inspector are offered on every release', () => {
  for (const os of ['oraclelinux', 'debian', 'centos']) {
    const off = renderToString(<FileToolFields node={{ id: 'lc5', os }} patchNode={noop} deployed={false} />)
    if (!off.includes('Install innodump') || !off.includes('Install binlogsum') || !off.includes('Install gcache-inspector')) throw new Error(`${os} must offer all three file tools`)
    if (!off.includes('Install mydumper')) throw new Error(`${os} must offer mydumper`)
    if (off.includes('checksum-verified')) throw new Error('the download note belongs to a node that installs something')
  }
  const on = renderToString(<FileToolFields node={{ id: 'lc5', lcInnodump: true }} patchNode={noop} deployed={false} />)
  if (!on.includes('checksum-verified')) throw new Error('a node installing innodump must say where it comes from')
  return 'ok'
})

// A MySQL-family server offers innodump and binlogsum; gcache-inspector only on a Galera cluster.
check('mysql servers: file tools, with gcache-inspector on Galera only', () => {
  const plain = renderToString(<DBFileToolChecks obj={{}} onPatch={noop} />)
  if (!plain.includes('Install innodump') || !plain.includes('Install binlogsum')) throw new Error('a server must offer innodump and binlogsum')
  if (plain.includes('gcache-inspector')) throw new Error('gcache-inspector belongs to Galera clusters only')
  if (!plain.includes('Install mydumper')) throw new Error('a server must offer mydumper')
  const galera = renderToString(<DBFileToolChecks obj={{ installGcacheInspector: true }} onPatch={noop} galera cluster />)
  if (!galera.includes('Install gcache-inspector')) throw new Error('a Galera cluster must offer gcache-inspector')
  if (!galera.includes('Install mydumper')) throw new Error('a Galera cluster must offer mydumper')
  if (!galera.includes('every data member')) throw new Error('a cluster installs on every data member and should say so')
  return 'ok'
})

// A MySQL-family cluster names the redo option its version writes, and a deployed one locks the fields.
check('mysql servers and clusters: InnoDB settings, with the redo option named for the version', () => {
  const cases = [
    [{ type: 'pxc', pxcMajor: '8.0' }, 'innodb_redo_log_capacity'],
    [{ type: 'pxc', pxcMajor: '8.0', pxcVersion: '8.0.29-21.1' }, 'innodb_log_file_size'],
    [{ type: 'mysql', psMajor: '5.7' }, 'innodb_log_file_size'],
    [{ type: 'mysql', psMajor: '8.4' }, 'innodb_redo_log_capacity'],
    [{ type: 'innodb', pdpsRepo: 'pdps-8.0.19' }, 'innodb_log_file_size'],
    [{ type: 'innodb', pdpsRepo: 'pdps-84-lts' }, 'innodb_redo_log_capacity'],
    [{ type: 'mysqlcerepl', mysqlceMajor: '8.0', mysqlceVersion: '8.0.28' }, 'innodb_log_file_size'],
    [{ type: 'mariadbgalera' }, 'innodb_log_file_size'],
    [{ type: 'ps', psMajor: '5.7' }, 'innodb_log_file_size'],
    [{ type: 'mysqlce', mysqlceMajor: '8.4' }, 'innodb_redo_log_capacity'],
    [{ type: 'mariadb' }, 'innodb_log_file_size'],
  ]
  for (const [f, want] of cases) {
    if (redoOption(f) !== want) throw new Error(`${JSON.stringify(f)}: ${redoOption(f)}, want ${want}`)
  }
  const html = renderToString(<MySQLTuningFields obj={{ type: 'mysql', psMajor: '8.4', innodbBufferPoolSize: '2GB' }} onPatch={noop} cluster />)
  for (const k of ['innodb_buffer_pool_size', 'innodb_redo_log_capacity', 'sync_binlog', 'innodb_flush_log_at_trx_commit']) {
    if (!html.includes(k)) throw new Error(`missing ${k}`)
  }
  if (!html.includes('512M or 2G')) throw new Error('a malformed size must say what is expected')
  const locked = renderToString(<MySQLTuningFields obj={{ type: 'pxc' }} onPatch={noop} deployed cluster />)
  // The four settings and the "Keep core dumps" box under them.
  if ((locked.match(/disabled=""/g) || []).length !== 5) throw new Error('a deployed cluster must lock all four fields and the core-dump box')
  if (!html.includes('Keep core dumps') || !html.includes('core_file')) throw new Error('the core-dump option must be offered, naming what it writes')
  const node = renderToString(<MySQLTuningFields obj={{ type: 'mariadb' }} onPatch={noop} />)
  if (node.includes('every member') || !node.includes('innodb_log_file_size')) throw new Error('a standalone MariaDB server sets its own innodb_log_file_size')
  if (/<input[^>]*value="[^"]+"/.test(node)) throw new Error('an untouched server must show empty fields (server defaults)')
  return 'ok'
})

// reval-summary is offered on a Valkey server or cluster and on the Linux Client, and says where
// it comes from once ticked: the release tag, with no checksum claimed.
check('valkey: reval-summary on a server, a cluster and the linux client', () => {
  const off = renderToString(<ValkeyToolChecks obj={{}} onPatch={noop} />)
  if (!off.includes('Valkey tools') || !off.includes('Install reval-summary')) throw new Error('a Valkey server must offer reval-summary')
  if (off.includes('Install innodump') || off.includes('MySQL tools')) throw new Error('a Valkey server does not take the MySQL tools')
  if (off.includes('release')) throw new Error('the download note belongs to a node that installs it')
  const node = renderToString(<ValkeyToolChecks obj={{ installRevalSummary: true }} onPatch={noop} />)
  if (!node.includes('the server') || node.includes('checksum')) throw new Error('a server says it installs on the server, and claims no checksum')
  const cluster = renderToString(<ValkeyToolChecks obj={{ installRevalSummary: true }} onPatch={noop} cluster />)
  if (!cluster.includes('every member')) throw new Error('a cluster installs on every member and should say so')
  if (renderToString(<ValkeyToolChecks obj={{ installRevalSummary: true }} onPatch={noop} deployed />) !== '') throw new Error('a deployed Valkey must not offer it')
  for (const os of ['oraclelinux', 'debian', 'centos']) {
    const lc = renderToString(<FileToolFields node={{ id: 'lc7', os }} patchNode={noop} deployed={false} />)
    if (!lc.includes('Install reval-summary') || !lc.includes('Valkey tools') || !lc.includes('MySQL tools')) throw new Error(`${os} must offer reval-summary beside the MySQL tools`)
    if (lc.includes('--from-dir')) throw new Error('the note belongs to a node that installs it')
  }
  const lcOn = renderToString(<FileToolFields node={{ id: 'lc7', lcRevalSummary: true }} patchNode={noop} deployed={false} />)
  if (!lcOn.includes('--from-dir') || !lcOn.includes('valkey-cli')) throw new Error('the Linux Client must say it has no valkey-cli and reads a collected directory')
  if (lcOn.includes('checksum-verified')) throw new Error('reval-summary alone must not show the MySQL tools note')
  return 'ok'
})

// A deployed node does not offer the file tools: they are chosen at design time, and a
// checkbox ticked afterwards would wait for a redeploy that does not install them.
check('file tools: not offered once the node is deployed', () => {
  if (renderToString(<DBFileToolChecks obj={{ installInnodump: true }} onPatch={noop} cluster deployed />) !== '') {
    throw new Error('a deployed server must not offer the file tools')
  }
  if (renderToString(<FileToolFields node={{ id: 'lc6', lcInnodump: true }} patchNode={noop} deployed />) !== '') {
    throw new Error('a deployed Linux Client must not offer the file tools')
  }
  return 'ok'
})

// Settings only a deploy applies are locked on a deployed cluster: GTID, the package proxy,
// the certificate and the cluster's name. The Orchestrator link stays live — it has its own
// apply button.
check('mariadb replication: deploy-time settings are locked once deployed', () => {
  const frame = { id: 'f1', type: 'mariadbrepl', label: 'mariadb-repl-01', gtid: true, generateCert: true, installInnodump: true }
  const html = renderToString(<MariaDBFrameForm frame={frame} stackId={1} nodes={[]} patchFrame={noop} deleteFrame={noop} deployed running />)
  const disabledInputs = (re) => [...html.matchAll(/<(input|select)[^>]*>/g)].filter((m) => re.test(m[0]))
  const gtid = [...html.matchAll(/<label[^>]*>.*?<\/label>/gs)].find((m) => m[0].includes('Enable GTID'))
  if (!gtid || !/disabled=""/.test(gtid[0])) throw new Error('GTID must be locked on a deployed cluster')
  if (!disabledInputs(/value="mariadb-repl-01"/).some((m) => /disabled=""/.test(m[0]))) throw new Error('the cluster name must be locked on a deployed cluster')
  if (html.includes('Install innodump')) throw new Error('a deployed cluster must not offer the file tools')
  const open = renderToString(<MariaDBFrameForm frame={frame} stackId={1} nodes={[]} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (!open.includes('Install innodump')) throw new Error('an undeployed cluster offers the file tools')
  return 'ok'
})

// ---- Percona database clients on a Linux Client ---------------------------------------
// The series pickers offer only what Percona publishes for the node's release (mirrors
// app/linuxclient_db.go), and say so when a saved choice no longer fits.
check('linux client: the database client pickers follow the release', () => {
  const all = { id: 'lc1', type: 'linuxclient', os: 'oraclelinux', osVersion: '9',
    lcMysqlClient: true, lcMysqlShell: true, lcMongosh: true, lcPsql: true, lcClusterSync: true }
  const ol = renderToString(<DBClientFields node={all} patchNode={noop} deployed={false} />)
  for (const want of ['MySQL Shell', 'mongosh', 'psql', 'ClusterSync', 'MySQL 8.4', 'PostgreSQL 18']) {
    if (!ol.includes(want)) throw new Error('the form must offer ' + want)
  }
  // Debian 13 has no 8.0 client: not offered, and a saved 8.0 is flagged rather than shown as chosen.
  if (lcMysqlSeries('debian', '13').includes('8.0')) throw new Error('Debian 13 has no 8.0 client')
  const trixie = renderToString(<DBClientFields node={{ ...all, os: 'debian', osVersion: '13', lcMysqlMajor: '8.0' }} patchNode={noop} deployed={false} />)
  if (trixie.includes('>MySQL 8.0<') || !trixie.includes('not published for this release')) throw new Error('a saved 8.0 on Debian 13 must be flagged')
  // CentOS 7: no ClusterSync checkbox, psql 13 only.
  const el7 = renderToString(<DBClientFields node={{ ...all, os: 'centos', osVersion: '7' }} patchNode={noop} deployed={false} />)
  if (!el7.includes('not published for CentOS 7')) throw new Error('CentOS 7 must say it has no ClusterSync')
  if (lcPsqlSeries('centos').join() !== '13') throw new Error('CentOS 7 psql is 13 only')
  // Nothing ticked: no series pickers.
  const off = renderToString(<DBClientFields node={{ id: 'lc2', os: 'ubuntu', osVersion: '24.04' }} patchNode={noop} deployed={false} />)
  if (off.includes('<select')) throw new Error('a series picker belongs to a ticked tool')
  return 'ok'
})

// ---- the Backups tab ------------------------------------------------------------------
// The tab renders four panes over live cluster state, and every one of them is reached by a
// click rather than by a route — which is exactly the shape that used to ship broken, because
// `vite build` is happy to compile a component that throws the moment it is mounted.

check('backups: the panel mounts, and a worker node says where to go', () => {
  const html = renderToString(<K8sBackupManager stackId={1} frame={{ id: 'f1' }} isServer />)
  // With no data loaded yet (effects do not run under SSR) the panel must still render
  // something honest rather than crash on an absent response.
  if (!html.replace(/<!--.*?-->/g, '').includes('Loading')) {
    throw new Error('the panel should say it is loading before the first answer')
  }
  const worker = renderToString(<K8sBackupManager stackId={1} frame={{ id: 'f1' }} isServer={false} />)
  if (!worker.replace(/<!--.*?-->/g, '').includes('server')) {
    throw new Error('a worker node should point at the server')
  }
  return html.length + ' bytes'
})

check('backups: a byte count reads the same here as it does in the Go handler', () => {
  // app/k3dbucket.go's byteSizeLabel produces these exact strings, and the "too large to
  // stream" error quotes the cap using it — the two must not disagree in a screenshot.
  const cases = [[512, '512 B'], [2048, '2.0 KiB'], [5 << 20, '5.0 MiB'], [3 * (1 << 30), '3.0 GiB']]
  for (const [n, want] of cases) {
    if (bkSizeLabel(n) !== want) throw new Error(`sizeLabel(${n}) = ${bkSizeLabel(n)}, want ${want}`)
  }
  return 'sizes agree'
})

check('backups: a timestamp reads as an age, and a missing one as nothing', () => {
  if (whenLabel('') !== '—') throw new Error('a backup with no completion time must not render as Invalid Date')
  if (whenLabel('not a date') !== 'not a date') throw new Error('an unparseable time should be shown as sent')
  const justNow = new Date(Date.now() - 5000).toISOString()
  if (!whenLabel(justNow).endsWith('s ago')) throw new Error(`a fresh backup should read in seconds: ${whenLabel(justNow)}`)
  const anHour = new Date(Date.now() - 3600 * 1000).toISOString()
  if (whenLabel(anHour) !== '1h ago') throw new Error(`an hour should read as 1h ago: ${whenLabel(anHour)}`)
  return 'ages'
})

check('backups: the bucket breadcrumb walks back up the prefix', () => {
  const crumbs = crumbsOf('pgbackrest/cluster1/repo1')
  if (crumbs.length !== 3) throw new Error('three segments, three crumbs')
  if (crumbs[0].key !== 'pgbackrest') throw new Error('the first crumb is the first segment alone')
  // Each crumb's key must be the WHOLE path up to it, or clicking one jumps to the wrong folder.
  if (crumbs[2].key !== 'pgbackrest/cluster1/repo1') throw new Error(`last crumb: ${crumbs[2].key}`)
  if (crumbs[1].name !== 'cluster1') throw new Error('a crumb shows its own segment, not the path')
  if (crumbsOf('').length !== 0) throw new Error('the bucket root has no crumbs')
  if (crumbsOf('a//b').length !== 2) throw new Error('empty segments are not crumbs')
  return crumbs.map((c) => c.name).join(' / ')
})


// ---- Database Explorer ----------------------------------------------------------------
// The page is an IDE layout over five engines, and most of what can break in it breaks
// at render: an engine whose editor does not exist, a result shape with no grid, an
// object view reached before its detail has arrived. All of those are reachable only by
// clicking, which is exactly the shape `vite build` compiles happily and a user finds.

const dbxCols = [
  { name: 'id', databaseType: 'bigint', semanticType: 'integer' },
  { name: 'name', databaseType: 'varchar', semanticType: 'string' },
  { name: 'active', databaseType: 'boolean', semanticType: 'boolean' },
  { name: 'payload', databaseType: 'jsonb', semanticType: 'json' },
]
const dbxRows = [
  [1, 'alpha', true, '{"a":1}'],
  [2, '', false, null],
  [3, null, true, '{"b":[1,2]}'],
]
const dbxConn = {
  id: '1~n~node1', stackId: 1, stackName: 'lab', nodeId: 'node1', label: 'pg-01',
  engine: 'postgres', kind: 'pg', product: 'PostgreSQL', group: 'PostgreSQL', role: 'primary',
  preferred: true, host: 'pg-01.example.net', port: 5432, status: 'running', user: 'postgres',
  transport: 'network', capabilities: { sql: true, explain: true, schemas: true, charts: true, schemaBrowser: true, editableRows: true },
}
const dbxPMM = {
  ...dbxConn, id: '1~ppg~pmm1', label: 'pmm-01 · PostgreSQL — PMM Internal',
  product: 'PMM Internal — Read Only', group: 'PMM Server', readOnly: true, policy: 'pmm-internal',
  warning: 'These databases are used internally by PMM.', transport: 'exec',
}

check('explorer: the page mounts before anything has loaded', () => {
  const html = renderToString(<DatabaseExplorer />)
  const text = html.replace(/<!--.*?-->/g, '')
  for (const want of ['Database Explorer', 'Connections', 'History', 'Saved']) {
    if (!text.includes(want)) throw new Error(`missing from the shell: ${want}`)
  }
  return html.length + ' bytes'
})

check('⌘K: a node found also offers what can be done on it', () => {
  const nodes = [{ stackId: 4, stackName: 'lab', id: 'pg-1', label: 'pg-01', type: 'pg' }, { stackId: 4, stackName: 'lab', id: 'in-1', label: 'Intranet', type: 'intranet' }]
  const rows = searchItems('pg-01', { nodes })
  const tools = rows.filter((r) => r.kind === 'nodetool')
  if (!tools.some((r) => r.label === 'Query pg-01' && r.tool === 'explorer')) throw new Error(`no "Query pg-01": ${JSON.stringify(tools.map((r) => r.label))}`)
  if (searchItems('intranet', { nodes }).some((r) => r.kind === 'nodetool')) throw new Error('a node with no database offers database tools')
  if (toolsFor('psm').some((t) => t.id === 'queryrun')) throw new Error('Query Runner is offered for MongoDB, which it cannot reach')
  return JSON.stringify(tools)
})

check('explorer: with no stacks, the tree says what to do instead of nothing', () => {
  const html = renderToString(<DbxTree stacks={[]} onPickConnection={noop} onOpenObject={noop} onNewQuery={noop} />)
  if (!html.includes('No running databases')) throw new Error('an empty tree must explain itself')
  if (!html.includes('href="#stacks"')) throw new Error('it should link to where a stack comes from')
  // Loading is a third state, and it must not look like "none".
  const loading = renderToString(<DbxTree stacks={null} onPickConnection={noop} onOpenObject={noop} onNewQuery={noop} />)
  if (loading.includes('No running databases')) throw new Error('loading must not read as empty')
  return 'empty, loading'
})

check('explorer: a PMM connection carries its read-only warning into the tree', () => {
  const stacks = [{ stackId: 1, stackName: 'lab', connections: 1, groups: [{ name: 'PMM Server', engine: 'postgres', connections: [dbxPMM] }] }]
  const html = renderToString(<DbxTree stacks={stacks} pmmWarning="fallback" onPickConnection={noop} onOpenObject={noop} onNewQuery={noop} />)
  if (!html.includes('PMM Server')) throw new Error('the group heading is missing')
  return 'ok'
})

check('explorer: NULL is not the empty string, in the grid and in a CSV', () => {
  const html = renderToString(<DbxGrid columns={dbxCols} rows={dbxRows} name="t" />)
  if (!html.includes(NULL_MARK)) throw new Error('a NULL cell must be marked, not blank')
  if (cellDisplay(null) === cellDisplay('')) throw new Error('NULL and "" must not display alike')
  if (cellText(null) !== '') throw new Error('a copied NULL is empty text')
  // In CSV, NULL is an empty field and "" is a quoted one — the distinction survives export.
  if (csvField(null) !== '') throw new Error(`csvField(null) = ${csvField(null)}`)
  if (csvField('') !== '""') throw new Error(`csvField("") = ${csvField('')}`)
  if (csvField('a,b') !== '"a,b"') throw new Error('a comma must be quoted')
  if (csvField('say "hi"') !== '"say ""hi"""') throw new Error('a quote must be doubled')
  const csv = toCSV(dbxCols, dbxRows)
  if (!csv.startsWith('id,name,active,payload\n')) throw new Error('the header is the column names')
  if (!csv.includes('2,"",false,')) throw new Error(`an empty string and a NULL must differ in the CSV: ${csv}`)
  return 'grid, csv'
})

check('explorer: a binary value is shown as a length and hex, never as mojibake', () => {
  const bin = { __dbx: 'binary', b64: 'AAEC', len: 3, hex: '000102' }
  const shown = cellDisplay(bin)
  if (!shown.includes('BINARY[3]') || !shown.includes('000102')) throw new Error(`binary display: ${shown}`)
  if (cellText(bin) !== '0x000102') throw new Error(`copied binary: ${cellText(bin)}`)
  // An empty BLOB, as every mysql.user row has, and one from a server that leaves the hex out.
  for (const empty of [{ __dbx: 'binary', b64: '', len: 0, hex: '' }, { __dbx: 'binary', b64: '', len: 0 }]) {
    if (cellDisplay(empty) !== 'BINARY[0] 0x' || cellText(empty) !== '0x') throw new Error(`empty binary: ${cellDisplay(empty)}`)
  }
  const big = { __dbx: 'bignum', text: '18446744073709551615' }
  if (cellText(big) !== '18446744073709551615') throw new Error('a wide integer must keep every digit')
  if (cellNumber(big) !== 18446744073709552000) throw new Error('a bignum still sorts numerically')
  return shown
})

check('explorer: sorting puts NULLs last whichever way it points', () => {
  const col = dbxCols[1]
  const asc = sortRows(dbxRows, 1, 'asc', col).map((r) => r[1])
  const desc = sortRows(dbxRows, 1, 'desc', col).map((r) => r[1])
  if (asc[asc.length - 1] !== null) throw new Error(`ascending: ${JSON.stringify(asc)}`)
  if (desc[desc.length - 1] !== null) throw new Error(`descending: ${JSON.stringify(desc)}`)
  // And sorting is not destructive: the original order is still the database's answer.
  if (dbxRows[0][1] !== 'alpha') throw new Error('sortRows must not mutate its input')
  // Numeric columns compare as numbers, not as text: 10 comes after 9.
  const nums = [[9], [10], [1]]
  const order = sortRows(nums, 0, 'asc', { semanticType: 'integer' }).map((r) => r[0])
  if (order.join(',') !== '1,9,10') throw new Error(`numeric sort: ${order}`)
  return asc.join('|')
})

check('explorer: the in-result filter searches values and never matches a NULL', () => {
  if (filterRows(dbxRows, 'alpha').length !== 1) throw new Error('a substring should match one row')
  if (filterRows(dbxRows, 'null').length !== 0) throw new Error('typing "null" must not match every empty cell')
  if (filterRows(dbxRows, '').length !== 3) throw new Error('an empty filter keeps everything')
  return 'ok'
})

check('explorer: a chart is suggested from the shape of the result, not invented', () => {
  // country | count  →  a bar chart of count by country.
  const bar = suggestChart([
    { name: 'country', semanticType: 'string' }, { name: 'count', semanticType: 'integer' },
  ])
  if (bar.type !== 'bar' || bar.x !== 0 || bar.y !== 1) throw new Error(`country/count: ${JSON.stringify(bar)}`)
  // date | orders | revenue  →  a line over the date.
  const line = suggestChart([
    { name: 'date', semanticType: 'datetime' }, { name: 'orders', semanticType: 'integer' },
    { name: 'revenue', semanticType: 'number' },
  ])
  if (line.type !== 'line' || line.x !== 0) throw new Error(`date/orders/revenue: ${JSON.stringify(line)}`)
  // Nothing numeric to plot: stay a table rather than draw something meaningless.
  const none = suggestChart([{ name: 'a', semanticType: 'string' }, { name: 'b', semanticType: 'string' }])
  if (none.type !== 'table') throw new Error(`no numbers should stay a table: ${none.type}`)
  return `${bar.type}, ${line.type}, ${none.type}`
})

check('explorer: a chart says when its numbers are the browser’s and not the query’s', () => {
  const cols = [{ name: 'country', semanticType: 'string' }, { name: 'n', semanticType: 'integer' }]
  const rows = [['uk', 1], ['uk', 2], ['fr', 5]]
  const plain = buildChartData(cols, rows, { type: 'bar', x: 0, y: 1, agg: 'none' })
  if (plain.clientSide) throw new Error('one point per row is not a transformation')
  const summed = buildChartData(cols, rows, { type: 'bar', x: 0, y: 1, agg: 'sum' })
  if (!summed.clientSide) throw new Error('an aggregation must be declared')
  if (!summed.warning.includes('grouped into')) throw new Error(`the header must say so: ${summed.warning}`)
  const uk = summed.points.find((p) => p.x === 'uk')
  if (uk.y !== 3) throw new Error(`sum: ${uk.y}`)
  // Top N reports what it left out rather than quietly shortening the chart.
  const top = buildChartData(cols, rows, { type: 'bar', x: 0, y: 1, agg: 'sum', topN: 1, sort: 'value-desc' })
  if (top.points.length !== 1 || !top.warning.includes('top 1 of 2')) throw new Error(`topN: ${top.warning}`)
  return summed.warning
})

check('explorer: a histogram buckets a numeric column into equal-width bins', () => {
  const cols = [{ name: 'v', semanticType: 'number' }]
  const rows = [[0], [1], [2], [3], [10]]
  const h = buildChartData(cols, rows, { type: 'histogram', x: 0, bins: 5 })
  if (h.points.length !== 5) throw new Error(`five bins: ${h.points.length}`)
  if (h.points.reduce((a, p) => a + p.y, 0) !== 5) throw new Error('every value lands in a bin')
  // A column with nothing numeric in it says so rather than drawing an empty chart.
  const empty = buildChartData([{ name: 's', semanticType: 'string' }], [['x']], { type: 'histogram', x: 0, bins: 4 })
  if (!empty.warning.includes('no numeric values')) throw new Error(`empty histogram: ${empty.warning}`)
  return h.warning
})

check('explorer: axis ticks are round numbers', () => {
  const t = dbxTicks(0, 4762)
  if (t.some((v) => !Number.isInteger(v / 1000) && !Number.isInteger(v))) throw new Error(`ticks: ${t}`)
  if (dbxTicks(5, 5).length !== 1) throw new Error('a flat range gets one tick, not NaN')
  return t.join(',')
})

check('explorer: every chart type renders', () => {
  const cols = [{ name: 'k', semanticType: 'string' }, { name: 'v', semanticType: 'number' }]
  const rows = [['a', 3], ['b', 5], ['c', 2]]
  let bytes = 0
  for (const type of ['bar', 'hbar', 'line', 'area', 'scatter', 'histogram']) {
    const data = buildChartData(cols, rows, { type, x: 0, y: 1, agg: 'none', bins: 4 })
    bytes += renderToString(<DbxXY spec={{ type, x: 0, y: 1 }} data={data} w={600} h={300} series={['']} colorOf={() => '#2a78d6'} onHover={noop} />).length
  }
  for (const type of ['pie', 'donut']) {
    const data = buildChartData(cols, rows, { type, x: 0, y: 1, agg: 'sum' })
    bytes += renderToString(<DbxPie spec={{ type }} data={data} w={400} h={300} colorOf={() => '#2a78d6'} onHover={noop} />).length
  }
  const panel = renderToString(<DbxChart columns={cols} rows={rows} name="c" />)
  if (!panel.includes('Chart')) throw new Error('the builder must render its controls')
  return bytes + ' bytes'
})

check('explorer: each engine gets the editor it deserves, not a SQL box', () => {
  const tab = { key: 'q1', sql: 'SELECT 1', command: 'GET foo', mongo: { collection: 'orders', operation: 'find', filter: '{}', projection: '', sort: '', pipeline: '[]', skip: 0 } }
  const sql = renderToString(<DbxSql tab={tab} patch={noop} onRun={noop} />)
  if (!sql.includes('Format')) throw new Error('the SQL editor has a formatter')
  const mongo = renderToString(<DbxMongo tab={tab} patch={noop} onRun={noop} />)
  for (const want of ['aggregate', 'Filter', 'Projection', 'Sort']) {
    if (!mongo.includes(want)) throw new Error(`the MongoDB editor is missing ${want}`)
  }
  if (mongo.includes('SELECT')) throw new Error('MongoDB must not be dressed as SQL')
  const valkey = renderToString(<DbxValkey tab={tab} patch={noop} onRun={noop} />)
  if (!valkey.includes('SCAN')) throw new Error('the Valkey console should say why KEYS is refused')
  return 'sql, mongo, valkey'
})

check('explorer: a destructive statement is recognised before it is run', () => {
  for (const sql of ['DROP TABLE t', '  delete from t', '-- note\nTRUNCATE t', '/* x */ ALTER TABLE t ADD c INT']) {
    if (!isDestructiveSQL(sql)) throw new Error(`should need confirming: ${sql}`)
  }
  for (const sql of ['SELECT 1', 'WITH a AS (SELECT 1) SELECT * FROM a', 'SHOW TABLES']) {
    if (isDestructiveSQL(sql)) throw new Error(`should run freely: ${sql}`)
  }
  return 'ok'
})

check('explorer: run-the-statement-I-am-in splits the way the server does', () => {
  const sql = "SELECT 1;\nSELECT ';' AS semi;\nSELECT 3"
  const parts = splitStatements(sql)
  if (parts.length !== 3) throw new Error(`a semicolon inside a string is not a boundary: ${parts.length}`)
  if (statementAt(sql, 0) !== 'SELECT 1') throw new Error(statementAt(sql, 0))
  if (statementAt(sql, sql.length) !== 'SELECT 3') throw new Error(statementAt(sql, sql.length))
  return parts.length + ' statements'
})

check('explorer: the formatter only moves whitespace', () => {
  const out = formatSQL('select a, b from t where a = 1 order by b')
  if (!out.startsWith('select')) throw new Error(out)
  if (!out.includes('\nfrom t')) throw new Error(`keywords start lines: ${JSON.stringify(out)}`)
  const strip = (s) => s.replace(/\s+/g, ' ').trim()
  if (strip(out) !== strip('select a, b from t where a = 1 order by b')) throw new Error('the statement itself must not change')
  return JSON.stringify(out)
})

check('explorer: an error reads like a database client, not a stack trace', () => {
  const raw = renderToString(<DbxError err={{
    engine: 'mysql', code: '1146', sqlState: '42S02', name: 'ERROR',
    display: "ERROR 1146 (42S02): Table 'shop.foo' doesn't exist",
    message: "Table 'shop.foo' doesn't exist", elapsedMs: 3.2, position: 15,
  }} />)
  // Comment markers separate adjacent text nodes in SSR output, and the needles avoid
  // ' and " because renderToString escapes both.
  const html = raw.replace(/<!--.*?-->/g, '')
  for (const want of ['1146', '42S02', 'exist', 'character 15']) {
    if (!html.includes(want)) throw new Error(`the error panel is missing ${want}`)
  }
  if (html.toLowerCase().includes('goroutine')) throw new Error('never a Go stack trace')
  return 'ok'
})

check('explorer: the object views render from a description', () => {
  const detail = {
    ref: { database: 'shop', schema: 'public', name: 'orders', kind: 'table' }, kind: 'table',
    columns: [{ name: 'id', type: 'bigint', nullable: false, key: 'PRI', position: 1 }],
    indexes: [{ name: 'orders_pkey', columns: ['id'], unique: true, primary: true, type: 'btree', size: 8192 }],
    constraints: [{ name: 'ck', type: 'CHECK', definition: 'CHECK (id > 0)' }],
    foreignKeys: [{ name: 'fk', columns: ['cid'], refTable: 'customers', refColumns: ['id'], onDelete: 'CASCADE' }],
    primaryKey: ['id'], rowEstimate: 1234, bytes: 40960,
    props: [{ label: 'Engine', value: 'InnoDB' }],
    ddl: 'CREATE TABLE orders (\n  id bigint NOT NULL\n);',
    editable: true,
  }
  const tab = { object: { ref: detail.ref, detail }, title: 'orders' }
  const ov = renderToString(<DbxOverview tab={tab} conn={dbxConn} detail={detail} />)
  for (const want of ['orders', 'InnoDB', 'customers', 'CHECK']) {
    if (!ov.includes(want)) throw new Error(`the overview is missing ${want}`)
  }
  if (!ov.includes('~1.2k')) throw new Error('the row count is an estimate and should read as one')
  renderToString(<DbxColumns detail={detail} />)
  renderToString(<DbxIndexes detail={detail} />)
  const ddl = renderToString(<DbxDDL detail={detail} />)
  if (!ddl.includes('CREATE')) throw new Error('the DDL tab shows the definition')
  // A table with no identity says why rather than offering an edit that cannot work.
  const noPk = renderToString(<DbxOverview tab={tab} conn={dbxConn}
    detail={{ ...detail, editable: false, editReason: 'this table has no primary key' }} />)
  if (!noPk.includes('no primary key')) throw new Error('the reason must be on screen')
  return 'overview, columns, indexes, ddl'
})

check('explorer: a document keeps its nesting instead of being flattened', () => {
  const doc = JSON.stringify({ _id: { $oid: 'abc' }, tags: ['a', 'b'], nested: { n: 1 } })
  const html = renderToString(<DbxDocuments sets={[{ documents: [doc] }]} raw={false} />)
  if (!html.includes('$oid')) throw new Error('Extended JSON types must survive')
  if (!html.includes('tags')) throw new Error('an array field must be there to open')
  const raw = renderToString(<DbxDocuments sets={[{ documents: [doc] }]} raw />)
  if (!raw.includes('$oid')) throw new Error('the raw view is formatted JSON')
  const node = renderToString(<DbxJsonNode value={{ a: [1, { b: 2 }] }} name="root" depth={0} defaultOpen />)
  if (!node.includes('root')) throw new Error('a node shows its name')
  return 'document, raw'
})

check('explorer: a value too big for a cell is still reachable whole', () => {
  const long = 'x'.repeat(5000)
  if (cellDisplay(long).length > 260) throw new Error('the grid must not paint 5000 characters')
  if (cellText(long).length !== 5000) throw new Error('but copying it must give all of them')
  const html = renderToString(<DbxValueViewer open={{ value: long, col: dbxCols[1] }} onClose={noop} />)
  if (!html.includes('5000 characters')) throw new Error('the viewer says how big it is')
  if (!looksJson('{"a":1}', null)) throw new Error('a JSON-looking string is offered as JSON')
  if (looksJson('not json', null)) throw new Error('and a plain one is not')
  if (prettyJson('{"a":1}') !== '{\n  "a": 1\n}') throw new Error('JSON is pretty-printed')
  return 'ok'
})

check('explorer: the saved panel renders', () => {
  const saved = renderToString(<DbxSaved items={[{ id: 1, name: 'top orders', engine: 'postgres', statement: 'SELECT 1' }]} onOpen={noop} onDelete={noop} />)
  if (!saved.includes('top orders')) throw new Error('a saved query shows its name')
  return 'saved'
})

check('explorer: messages report what happened, including a read-only refusal', () => {
  const html = renderToString(<DbxMessages res={{
    durationMs: 8, readOnly: true,
    sets: [{ statement: 'SELECT 1', rowCount: 1, truncated: true }],
    warnings: ['Warning 1292: truncated incorrect value'],
  }} />)
  for (const want of ['SELECT 1', 'truncated', 'read-only']) {
    if (!html.includes(want)) throw new Error(`messages missing ${want}`)
  }
  return 'ok'
})

check('explorer: the tab strip and the DDL highlighter render', () => {
  const tabs = renderToString(<DbxTabs tabs={[{ key: 'q1', title: 'Query 1' }, { key: 'q2', title: 'orders', running: true }]}
    active="q1" setActive={noop} onClose={noop} onNew={noop} />)
  if (!tabs.includes('orders')) throw new Error('every tab is listed')
  const hl = renderToString(<pre>{dbxHighlight("CREATE TABLE t (a INT DEFAULT 'x') -- note")}</pre>)
  if (!hl.includes('CREATE')) throw new Error('the highlighter keeps the text it colours')
  return 'ok'
})

check('explorer: sizes and durations read the same as the Go side', () => {
  if (fmtBytes(2048) !== '2.0 KiB') throw new Error(fmtBytes(2048))
  if (fmtNumber(1500) !== '1.5k') throw new Error(fmtNumber(1500))
  if (fmtDuration(0.5) !== '0.50 ms') throw new Error(fmtDuration(0.5))
  if (fmtDuration(2500) !== '2.50 s') throw new Error(fmtDuration(2500))
  if (!isNull(undefined) || isNull(0) || isNull('')) throw new Error('only null and undefined are NULL')
  return 'ok'
})

check('explorer: a read-only connection says so, and offers arming only when allowed', () => {
  const locked = { ...dbxPMM, unlockable: false }
  const off = renderToString(<DbxBanner tab={{ armed: false }} conn={locked} patch={noop} />)
  if (!off.includes('PMM Internal')) throw new Error('the banner names what the connection is')
  if (off.includes('Arm writes')) throw new Error('arming must not be offered when an administrator has not allowed it')
  if (!off.includes('Settings')) throw new Error('it should say who can unlock it')

  const allowed = { ...dbxPMM, unlockable: true }
  const ready = renderToString(<DbxBanner tab={{ armed: false }} conn={allowed} patch={noop} />)
  if (!ready.includes('Arm writes')) throw new Error('arming should be offered once it is allowed')
  if (ready.includes('WRITES ARMED')) throw new Error('offering to arm is not being armed')

  const armed = renderToString(<DbxBanner tab={{ armed: true }} conn={allowed} patch={noop} />)
  if (!armed.includes('WRITES ARMED')) throw new Error('an armed tab must say so unmistakably')
  if (!armed.includes('Disarm')) throw new Error('disarming has to be one click away')
  if (!armed.includes('corrupt or break')) throw new Error('the consequence stays on screen while armed')
  return 'locked, offered, armed'
})

check('explorer: a Kubernetes connection explains why it has no address', () => {
  const k8s = {
    id: '1~k8s~f1~cl-replicas', stackId: 1, stackName: 'lab', nodeId: 'f1',
    label: 'k3d-01 · replicas', engine: 'postgres', kind: 'k8s-replica',
    product: 'the Percona Operator for PostgreSQL', group: 'Kubernetes operators',
    role: 'replica', host: 'cl-replicas.pg.svc', port: 5432, status: 'running',
    user: 'postgres', transport: 'exec', exposable: true,
    note: 'read-only replicas · Service pg/cl-replicas (ClusterIP) · this Service is ClusterIP, so it has no address outside the cluster — DBCanvas reads it by running a client in its pod instead',
    capabilities: { sql: true, schemas: true, charts: true, schemaBrowser: true },
  }
  const stacks = [{ stackId: 1, stackName: 'lab', connections: 1, groups: [{ name: 'Kubernetes operators', engine: 'postgres', connections: [k8s] }] }]
  const html = renderToString(<DbxTree stacks={stacks} onPickConnection={noop} onOpenObject={noop} onNewQuery={noop} />)
  if (!html.includes('Kubernetes operators')) throw new Error('the group heading is missing')
  return 'ok'
})

check('explorer: JSON export disambiguates duplicate column names', () => {
  const cols = [{ name: 'x', semanticType: 'integer' }, { name: 'x', semanticType: 'string' }]
  const out = JSON.parse(toJSON(cols, [[1, 'a']]))
  if (out[0].x !== 1 || out[0].x_2 !== 'a') throw new Error(`both columns must survive: ${JSON.stringify(out[0])}`)
  return 'ok'
})

// ------------------------------------------------------------------ Repository node

{
  const repoNode = {
    id: 'r1', type: 'repository', label: 'repo-01', os: 'ubuntu', osVersion: '24.04',
    repoTargets: ['oraclelinux-9', 'ubuntu-24.04'], repoArches: ['amd64'],
    repoPackages: [{ repo: 'ps-84-lts', versions: ['8.4.5-5.1'], packages: [] }, { repo: 'ppg-17', versions: [], packages: ['percona-postgresql17-server'] }],
    repoImages: ['percona/pmm-client:3'], repoOperators: [{ kind: 'pxc', version: '1.20.0' }],
    repoDebug: false, repoStrict: false, useProxy: false,
  }
  const repoCfg = {
    image: 'dbcanvas-systemd:ubuntu-24.04-amd64', hostname: 'repo-01', fqdn: 'repo-01.example.net',
    httpPort: 32001, registryPort: 32002, targets: ['oraclelinux-9', 'ubuntu-24.04'], arches: ['amd64'],
    strict: false,
    added: { packages: [{ repo: 'pxb-84-lts', versions: [], packages: [] }], images: ['busybox:1.36'] },
    contents: {
      repos: [
        { repo: 'ps-84-lts', target: 'oraclelinux-9', arch: 'amd64', family: 'yum', path: '/percona/ps-84-lts/yum/release/9/RPMS/x86_64/', packages: 12, bytes: 912345678, versions: ['8.4.5-5.1'] },
        { repo: 'ps-84-lts', target: 'ubuntu-24.04', arch: 'amd64', family: 'apt', path: '/percona/ps-84-lts/apt/dists/noble/', packages: 11, bytes: 812345678, versions: ['8.4.5-5.1'] },
        { repo: 'ppg-17', target: 'ubuntu-24.04', arch: 'amd64', family: 'apt', path: '', packages: 0, bytes: 0, versions: ['latest'], error: 'not published for Ubuntu 24.04 (noble) amd64' },
      ],
      images: [
        { source: 'percona/percona-xtradb-cluster-operator:1.20.0', local: 'percona/percona-xtradb-cluster-operator:1.20.0', from: 'pxc 1.20.0' },
        { source: 'quay.io/x/y:1', local: 'quay.io/x/y:1', error: 'manifest unknown' },
      ],
      operators: [{ kind: 'pxc', version: '1.20.0', path: '/operators/pxc/1.20.0/', images: ['a', 'b'], charts: ['pxc-operator-1.20.0', 'pxc-db-1.20.0'] }],
      charts: [{ name: 'pxc-operator', version: '1.20.0', appVersion: '1.20.0', file: 'pxc-operator-1.20.0.tgz' }, { name: 'pxc-db', version: '1.20.0', appVersion: '1.20.0', file: 'pxc-db-1.20.0.tgz' }],
      diskBytes: 1724691356, updatedAt: '2026-09-27T08:00:00Z',
    },
    sync: { state: 'error', phase: 'Done', started: '2026-09-27T07:50:00Z', finished: '2026-09-27T08:00:00Z', message: '2 item(s) could not be mirrored — see the log', log: ['08:00:00 ps-84-lts oraclelinux-9 amd64: 12 packages, 870 MiB'] },
  }
  const repoDep = { nodeId: 'r1', state: 'running', containerId: 'abcdef1234567890', config: repoCfg }
  const must = (html, ...want) => {
    for (const w of want) if (!html.includes(w)) throw new Error(`missing ${JSON.stringify(w)}`)
    return html
  }

  check('repository: the design form lists what it will carry', () => must(
    renderToString(<RepositoryForm node={repoNode} patchNode={noop} deleteNode={noop} dep={null} deployed={false} />),
    'Repository', 'ps-84-lts', '8.4.5-5.1', 'newest build only', 'percona-postgresql17-server', 'percona/pmm-client:3', 'Strict'))
  check('repository: a blank row says what to do instead of failing validation later', () => must(
    renderToString(<RepoContentEditor value={{ packages: [{ repo: '', versions: [], packages: [] }], images: [], operators: [] }} onChange={noop} cat={null} />),
    'Type a repository name', 'border-danger'))
  check('repository: a deployed design is locked', () => must(
    renderToString(<RepositoryForm node={repoNode} patchNode={noop} deleteNode={noop} dep={{ state: 'provisioning' }} deployed />),
    'disabled', 'provisioning'))
  check('repository: the editor starts empty and offers to add', () => must(
    renderToString(<RepoContentEditor value={{ packages: [], images: [], operators: [] }} onChange={noop} cat={null} />),
    'None yet', 'Add a repository', 'Add an operator release'))
  check('repository: the running panel shows contents, failures and the browse link', () => must(
    renderToString(<RepositoryManager stackId={1} nodeId="r1" dep={repoDep} onDeleteNode={noop} />),
    'Browse the repository', ':32001/', 'repo-01.example.net:5000', 'not published for Ubuntu 24.04', 'manifest unknown', 'How to use', 'Add packages', 'pxc 1.20.0'))
  for (const g of ['yum', 'apt', 'cr', 'helm', 'mirror']) {
    check(`repository: the ${g} guide names this node and what it carries`, () => must(
      renderToString(<RepoGuide cfg={repoCfg} initial={g} />), 'repo-01.example.net'))
  }
  check('repository: guides use a carried repository, operator and chart', () => {
    must(renderToString(<RepoGuide cfg={repoCfg} initial="yum" />), '/percona/ps-84-lts/yum/release/$releasever/RPMS/$basearch/', 'PERCONA-PACKAGING-KEY')
    must(renderToString(<RepoGuide cfg={repoCfg} initial="apt" />), 'dbcanvas-repo.gpg', '/percona/ps-84-lts/apt')
    must(renderToString(<RepoGuide cfg={repoCfg} initial="cr" />), '/operators/pxc/1.20.0/cr.local.yaml', 'bundle.local.yaml')
    must(renderToString(<RepoGuide cfg={repoCfg} initial="helm" />), 'helm repo add dbcanvas http://repo-01.example.net/charts', '--version 1.20.0')
    return must(renderToString(<RepoGuide cfg={repoCfg} initial="mirror" />), '/dbcanvas/registries.yaml', ':32002/percona/percona-xtradb-cluster-operator:1.20.0')
  })
  check('repository: the guide says so when nothing operator-shaped is carried', () => must(
    renderToString(<RepoGuide cfg={{ ...repoCfg, contents: { repos: [], images: [], operators: [], charts: [] } }} initial="helm" />),
    'No Helm chart is mirrored yet'))
  check('repository: the sync log', () => must(renderToString(<RepoLog cfg={repoCfg} />), '870 MiB', 'could not be mirrored'))
  check('repository: the picker hides until the canvas has a Repository', () => {
    const none = renderToString(<RepositoryPicker value="" nodes={[{ id: 'p', type: 'pg' }]} deployed={false} onChange={noop} />)
    if (none !== '') throw new Error('rendered without a Repository on the canvas')
    return must(renderToString(<RepositoryPicker value="r1" nodes={[repoNode]} deployed={false} onChange={noop} />), 'repo-01', 'none — upstream')
  })
  check('repository: a dangling association is shown, not silently dropped', () => must(
    renderToString(<RepositoryPicker value="gone" nodes={[repoNode]} deployed={false} onChange={noop} />), 'no longer on the canvas'))
  check('repository: every Percona-installing form offers the picker', () => {
    const src = nodeFs.readFileSync(new URL('../src/pages/StackDesigner.jsx', import.meta.url), 'utf8')
    const n = (src.match(/<RepositoryPicker /g) || []).length
    if (n < 20) throw new Error(`only ${n} forms render RepositoryPicker`)
    if (!NODE_TYPES.repository || NODE_TYPES.repository.icon !== 'Package') throw new Error('NODE_TYPES.repository missing')
    return 'ok'
  })
}

{
  const nodes = [
    { id: 'pmm', type: 'pmm', label: 'pmm-01' },
    { id: 'repo', type: 'repository', label: 'repo-01' },
    { id: 'bao', type: 'openbao', label: 'bao-01' },
    { id: 'sw', type: 'seaweedfs', label: 'sw-01' },
    { id: 'dir', type: 'sambaad', label: 'ad-01' },
    { id: 'ps', type: 'ps', label: 'ps-01', pmmNodeId: 'pmm', repositoryNodeId: 'repo', enableVault: true, openbaoNodeId: 'bao', ldapAuth: false, ldapDirNodeId: 'dir' },
    { id: 'pg', type: 'pg', label: 'pg-01', usePgBackRest: false, seaweedfsNodeId: 'sw', enableVault: false, openbaoNodeId: 'bao' },
    { id: 'm1', type: 'pxc', frameId: 'f1', pmmNodeId: 'pmm' },
    { id: 'aio', type: 'aio', label: 'aio-01', aioInstances: [{ id: 'i1', name: 'ps01', pmmNodeId: 'pmm', orchestratorRef: 'inst:x' }] },
  ]
  const frames = [{ id: 'f1', type: 'pxc', label: 'pxc-cluster', pmmNodeId: 'pmm', enablePBM: false }]
  const rels = stackRelations(nodes, frames)
  const find = (from, to) => rels.find((r) => r.from === from && r.to === to)
  check('relations: PMM, repository and OpenBao settings each become a labelled line', () => {
    if (!find('ps', 'pmm')?.label.includes('monitored by')) throw new Error('no ps → pmm line')
    if (!find('ps', 'repo')?.label.includes('installs from')) throw new Error('no ps → repo line')
    if (!find('ps', 'bao')?.detail.includes('encryption keys')) throw new Error('no ps → bao line')
    // On the canvas, a word: what several lines in one channel can share.
    if (find('ps', 'bao')?.short !== 'keys' || find('ps', 'pmm')?.short !== 'PMM · packages' && find('ps', 'pmm')?.short !== 'PMM') throw new Error(`short captions: ${find('ps', 'bao')?.short} / ${find('ps', 'pmm')?.short}`)
    return 'ok'
  })
  check('relations: a setting whose checkbox is off draws nothing', () => {
    for (const [f, t] of [['ps', 'dir'], ['pg', 'sw'], ['pg', 'bao']]) if (find(f, t)) throw new Error(`stale ${f} → ${t} drawn`)
    return 'ok'
  })
  check('relations: a cluster member folds into its frame, once', () => {
    if (rels.some((r) => r.from === 'm1')) throw new Error('member drew its own line')
    if (rels.filter((r) => r.from === 'f1' && r.to === 'pmm').length !== 1) throw new Error('frame line missing or doubled')
    return 'ok'
  })
  check('relations: an All-in-One instance is named on its line', () => {
    if (find('aio', 'pmm')?.label !== 'ps01: monitored by') throw new Error(JSON.stringify(find('aio', 'pmm')))
    return 'ok'
  })
  check('relations: lines join the facing sides', () => {
    const [a, b] = relationPorts({ x: 0, y: 0, w: 100, h: 50 }, { x: 400, y: 10, w: 100, h: 50 })
    if (a !== 'right' || b !== 'left') throw new Error(`${a}/${b}`)
    return 'ok'
  })
}

check('Intranet DNS tab', () => {
  const view = {
    domain: 'example.net', applied: false, reverseZones: ['20.172.in-addr.arpa', '2.1.10.in-addr.arpa'],
    automatic: [
      { type: 'A', name: 'pmm', value: '172.20.0.5', overridden: true },
      { type: 'PTR', name: '172.20.0.5', value: 'pmm.example.net', overridden: false },
    ],
    custom: [
      { id: 'a1', type: 'A', name: 'pmm', value: '10.1.2.3', ptr: true },
      { id: 'c1', type: 'CNAME', name: 'db', value: 'ps01.example.net' },
      { id: 'p1', type: 'PTR', name: '172.20.0.6', value: 'mysql-prod.corp.lan' },
    ],
  }
  const html = renderToString(<DnsTab api={{}} initial={view} />).replaceAll('<!-- -->', '')
  for (const want of ['pmm.example.net → 10.1.2.3', '+PTR', 'db.example.net → ps01.example.net', '172.20.0.6 → mysql-prod.corp.lan',
    'Automatic records (2, 1 replaced)', '2.1.10.in-addr.arpa', 'not running']) {
    if (!html.includes(want)) throw new Error('the DNS tab must show ' + want)
  }
  if (!renderToString(<DnsTab api={{}} />).includes('Loading')) throw new Error('before the first load the tab says so')
  for (const type of ['A', 'CNAME', 'PTR']) {
    const form = renderToString(<DnsRecordForm rec={{ type, name: 'db.example.net', value: 'x', ptr: true }} setRec={() => {}} domain="example.net" />).replaceAll('<!-- -->', '')
    if ((type === 'A') !== form.includes('reverse (PTR)')) throw new Error(type + ': the reverse tick belongs on A records only')
    if (type !== 'PTR' && !form.includes('db.example.net')) throw new Error(type + ': the form must show the resolved name')
  }
  return html
})

check('K3D certificate issuer field', () => {
  const noop = () => {}
  const bao = { id: 'b1', type: 'openbao', label: 'bao-01' }
  const f = (extra) => ({ id: 'kf', type: 'k3d', k3dCertManager: true, ...extra })
  const open = renderToString(<K3DIssuerField f={f({ k3dCertIssuer: 'openbao' })} op="pxc" ver="1.20.0" baoNode={bao} patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  for (const want of ['Certificate issuer', 'OpenBao PKI', 'pki/sign/dbcanvas', 'bao-01', 'AppRole', 'sealed']) {
    if (!open.includes(want)) throw new Error('the OpenBao choice must say ' + want)
  }
  if (!renderToString(<K3DIssuerField f={f({})} op="ps" ver="1.2.0" patchFrame={noop} deployed={false} />).includes('add an OpenBao node')) {
    throw new Error('without an OpenBao node the choice says what is missing')
  }
  if (!renderToString(<K3DIssuerField f={f({})} op="psmdb" ver="1.22.0" patchFrame={noop} deployed={false} />).includes('1.23.0')) {
    throw new Error('PSMDB below 1.23.0 must say why there is no choice')
  }
  if (renderToString(<K3DIssuerField f={f({})} op="psmdb" ver="1.23.1" patchFrame={noop} deployed={false} />).indexOf('<select') < 0) {
    throw new Error('PSMDB 1.23.1 offers the choice')
  }
  if (!renderToString(<K3DIssuerField f={f({})} op="pg" ver="3.0.0" patchFrame={noop} deployed={false} />).includes('3.1.0')) {
    throw new Error('PG below 3.1.0 must say why there is no choice')
  }
  if (renderToString(<K3DIssuerField f={f({})} op="pg" ver="3.1.0" patchFrame={noop} deployed={false} />).indexOf('<select') < 0) {
    throw new Error('PG 3.1.0 offers the choice')
  }
  if (renderToString(<K3DIssuerField f={f({})} op="cnpg" ver="" patchFrame={noop} deployed={false} />) !== '') {
    throw new Error('operators that do not read issuerConf show nothing')
  }
  return open
})

check('the PostgreSQL primary is found by label, not by a guessed pod name', () => {
  const cmd = pgPrimaryExec('db', 'c1')
  if (!cmd.includes('cluster=c1,') || !cmd.includes('role in (primary,master)') || cmd.includes('instance1')) throw new Error(cmd)
  if (cmd.split('\n').slice(0, -1).some((l) => !l.endsWith(' \\'))) throw new Error('a line does not continue: ' + cmd)
  return 'ok'
})

check('K3D host names field', () => {
  const noop = () => {}
  const f = { id: 'kf', label: 'k3d-00', k3dCertManager: true, k3dTlsHosts: true }
  const pxc = renderToString(<K3DTLSHostsField f={f} op="pxc" ver="1.20.0" patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  for (const want of ['k3d-00-haproxy', 'tls.SANs', 'reverse record']) {
    if (!pxc.includes(want)) throw new Error('the PXC host names option must say ' + want)
  }
  const mongo = renderToString(<K3DTLSHostsField f={f} op="psmdb" ver="1.21.0" patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  if (!mongo.includes('split horizons') || !mongo.includes('older than 1.22.0')) throw new Error('PSMDB below 1.22.0 must say the names reach DNS only')
  const pgIntranet = renderToString(<K3DTLSHostsField f={{ ...f, k3dCertIssuer: 'intranet' }} op="pg" ver="3.1.0" patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  for (const want of ['k3d-00-ha', 'k3d-00-pgbouncer', 'customTLSSecret']) {
    if (!pgIntranet.includes(want)) throw new Error('the PG host names option must say ' + want)
  }
  if (pgIntranet.includes('reach DNS but not')) throw new Error('PG with the Intranet issuer puts the names in the certificates')
  const pgOwn = renderToString(<K3DTLSHostsField f={f} op="pg" ver="3.1.0" patchFrame={noop} deployed={false} />).replaceAll('<!-- -->', '')
  if (!pgOwn.includes('reach DNS but not')) throw new Error('PG on its own CA must say the names reach DNS only')
  if (renderToString(<K3DTLSHostsField f={f} op="cnpg" ver="" patchFrame={noop} deployed={false} />) !== '') throw new Error('cnpg shows nothing')
  return pxc
})

check('K3D certificates tab', () => {
  const cert = (o) => ({ subject: 'O=PSMDB,CN=pkimongo', issuer: 'CN=DBCanvas CA,O=DBCanvas', serial: 'ABC123', notBefore: '2026-10-27T08:00:00Z',
    notAfter: '2027-01-25T08:00:00Z', daysLeft: 89, dnsNames: ['pkimongo-rs0-0.example.net'], usages: ['server auth', 'client auth'], fingerprint: 'ff', ...o })
  const view = { namespace: 'default', checkedAt: '2026-10-27T09:00:00Z', secrets: [
    { secret: 'pkimongo-ssl', status: 'valid', chain: [cert({})], ca: [cert({ subject: 'CN=DBCanvas CA,O=DBCanvas', isCA: true, selfSigned: true, daysLeft: 3600 })],
      checks: [{ name: 'chain', ok: true, detail: 'tls.crt chains to ca.crt' }, { name: 'key', ok: true, detail: 'tls.key matches the certificate' }],
      certManager: { name: 'pkimongo-ssl', issuer: 'Issuer/dbcanvas-openbao', ready: true, revision: 2, renewalTime: '2026-12-26T08:00:00Z' } },
    { secret: 'pkipxc-ssl-internal', status: 'invalid', chain: [cert({}), cert({ subject: 'CN=Intermediate', isCA: true })], ca: [],
      checks: [{ name: 'strict', ok: false, detail: 'fails `openssl verify -CAfile ca.crt tls.crt` (no intermediates), which PXC\'s SST runs' }] },
  ] }
  const html = renderToString(<CertsView view={view} renewed={{ 'pkimongo-ssl': { from: 'OLD1', at: '' } }} onRefresh={() => {}} />).replaceAll('<!-- -->', '')
  for (const want of ['pkimongo-ssl', 'renewed', 'serial was OLD1', 'Issuer/dbcanvas-openbao', 'revision 2', 'pkimongo-rs0-0.example.net',
    'client auth', 'ca.crt', 'self-signed', 'invalid', 'SST', 'tls.crt — chain 1', 'No ca.crt in this Secret', 'refreshes every 30 s']) {
    if (!html.includes(want)) throw new Error('the certificates tab must show ' + want)
  }
  if (!renderToString(<CertsView view={null} />).includes('Loading')) throw new Error('loading state')
  if (!renderToString(<CertsView err="boom" />).includes('boom')) throw new Error('error state')
  return html
})

// ---- Scratchboard ----------------------------------------------------------------------
// The TLS checks are async (WebCrypto), so they run here and the renders below are sync.
const scChain = await checkBundle({ tlsCrt: SC_LEAF + '\n' + SC_INT, caCrt: SC_ROOT })
const scStrictOK = await checkBundle({ tlsCrt: SC_LEAF + '\n' + SC_INT, caCrt: SC_INT + '\n' + SC_ROOT })
const scKp = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify'])
const scPk8 = new Uint8Array(await crypto.subtle.exportKey('pkcs8', scKp.privateKey))
const scKeyPem = `-----BEGIN ${'PRIVATE'} KEY-----\n${btoa(String.fromCharCode(...scPk8))}\n-----END ${'PRIVATE'} KEY-----`
const scWrongKey = await checkBundle({ tlsCrt: SC_LEAF, caCrt: SC_ROOT + '\n' + SC_INT, tlsKey: scKeyPem })
const scSecret = await readSecret(`apiVersion: v1\nkind: Secret\nmetadata:\n  name: db1-ssl\ndata:\n  tls.crt: ${btoa(SC_LEAF)}\n  password: c2VjcmV0\n`)

check('scratchboard: TLS checks agree with openssl', () => {
  const by = (r, n) => r.checks.find((c) => c.name === n)
  if (!by(scChain, 'chain')?.ok) throw new Error('leaf + intermediate must chain to the root: ' + by(scChain, 'chain')?.detail)
  if (by(scChain, 'strict')?.ok !== false) throw new Error('without the intermediate in ca.crt the strict (openssl -CAfile) check must fail')
  if (!by(scStrictOK, 'strict')?.ok) throw new Error('with the intermediate in ca.crt the strict check passes')
  if (by(scWrongKey, 'key')?.ok !== false) throw new Error('a key from elsewhere must not match')
  const leaf = scChain.chain[0]
  if (leaf.ext.san.dns.join() !== 'db1.example.net,*.db.example.net' || leaf.ext.san.ips[0] !== '10.0.0.5') throw new Error('SANs: ' + JSON.stringify(leaf.ext.san))
  const html = renderToString(<TlsView res={scChain} host="x.db.example.net" />).replaceAll('<!-- -->', '')
  for (const want of ['Identifies db1.example.net', 'Example Intermediate', 'openssl verify -CAfile', 'is named by the certificate', 'ca.crt', 'pathlen 0']) {
    if (!html.includes(want)) throw new Error('the TLS view must show ' + want)
  }
  if (!renderToString(<TlsView res={scChain} host="other.example.net" />).includes('NOT among')) throw new Error('an unnamed host is refused')
  return html
})

check('scratchboard: every card renders from its starting state', () => {
  let all = ''
  for (const [type, T] of Object.entries(CARD_TYPES)) {
    const html = renderToString(<T.Body state={T.init('')} update={() => {}} spawn={() => {}} onSelectText={() => {}} />)
    if (!html) throw new Error(type + ' rendered nothing')
    all += html
  }
  return all
})

check('scratchboard: cards are private to the session mirror unless shown', () => {
  const card = { id: 'c1', type: 'note', x: 0, y: 0, w: 300, h: 200, z: 1, state: { text: 'secret note' } }
  const priv = renderToString(<CardFrame card={card} update={() => {}} close={() => {}} duplicate={() => {}} spawn={() => {}} />)
  if (!priv.includes('data-mirror-private')) throw new Error('a card body must carry data-mirror-private by default')
  const shown = renderToString(<CardFrame card={{ ...card, shared: true }} update={() => {}} close={() => {}} duplicate={() => {}} spawn={() => {}} />)
  if (shown.includes('data-mirror-private')) throw new Error('"Show to session" must lift it')
  return priv
})

check('scratchboard: views', () => {
  const parts = [
    renderToString(<DiffView ops={diffLines('a\nb', 'a\nc')} />),
    renderToString(<GtidView a="3e11fa47-71ca-11e1-9e33-c80aa9429562:1-10" b="3e11fa47-71ca-11e1-9e33-c80aa9429562:1-12" />),
    renderToString(<UnitsView size="128M" mode="mycnf" duration="250ms" />),
    renderToString(<TimeView a="2026-10-27T08:02:29.331039Z" b="1761552149" zone="Asia/Manila" />),
    renderToString(<UriView input="postgresql://app:pw@db1:5432/app?sslmode=verify-full" />),
    renderToString(<MongoView input={'{"_id":{"$oid":"671df5c4a1b2c3d4e5f60718"}}'} />),
    renderToString(<LogFilterView input={'x 1\nx 2\ny'} include="x" grouped />),
    renderToString(<CompareView a={scChain.chain[0]} b={parseBundle(SC_INT).certs[0]} />),
    renderToString(<SecretView sec={scSecret} spawn={() => {}} source="" />),
    renderToString(<SuggestMenu text="mysql://root@h/db" x={0} y={0} onPick={() => {}} onClose={() => {}} />),
  ].map((h) => h.replaceAll('<!-- -->', ''))
  const html = parts.join('')
  for (const want of ['134,217,728', '128 MiB', '134.218 MB', '128M', 'B − A', ':11-12', 'Asia/Manila', 'name the host dialled', '••', 'Connection URI', '×2', '≠', 'db1-ssl']) {
    if (!html.includes(want)) throw new Error('the scratchboard views must show ' + want)
  }
  if (html.includes('c2VjcmV0') || parts[8].includes('>secret<')) throw new Error('a Secret value must be masked until shown')
  return html
})

check('scratchboard: boards, the add menu and card colours', () => {
  const menu = renderToString(<AddCardMenu onPick={() => {}} />)
  for (const t of Object.values(CARD_TYPES)) if (!menu.includes(t.label)) throw new Error('the add menu must list ' + t.label)
  const b = { id: 'b1', name: 'Certs', keep: true, cards: [], view: { x: 0, y: 0, z: 1 } }
  const kept = renderToString(<BoardTab board={b} active canKeep removable onSelect={() => {}} onRename={() => {}} onKeep={() => {}} onRemove={() => {}} />)
  if (!kept.includes('Certs') || !kept.includes('Kept')) throw new Error('a kept board tab must say so')
  const off = renderToString(<BoardTab board={b} active canKeep={false} removable onSelect={() => {}} onRename={() => {}} onKeep={() => {}} onRemove={() => {}} />)
  if (off.includes('Kept')) throw new Error('with keeping off a tab must not offer to keep the board')
  const st = cardStyle({ color: '#fef3c7' })
  if (st['--surface'] !== '#fef3c7' || st['--fg'] !== '#111827') throw new Error('a light card must get a dark font: ' + JSON.stringify(st))
  if (cardStyle({ color: '#172554' })['--fg'] !== '#f3f4f6') throw new Error('a dark card must get a light font')
  if (cardStyle({ color: '#172554', fg: '#dc2626' })['--fg'] !== '#dc2626') throw new Error('a chosen font colour must win')
  if (Object.keys(cardStyle({})).length) throw new Error('an uncoloured card must follow the theme')
  const card = { id: 'c', type: 'note', x: 0, y: 0, w: 300, h: 200, z: 1, color: '#dcfce7', fg: '#2563eb', state: CARD_TYPES.note.init('x') }
  const html = renderToString(<CardFrame card={card} update={() => {}} close={() => {}} duplicate={() => {}} spawn={() => {}} />)
  if (!html.includes('--surface:#dcfce7') || !html.includes('--fg:#2563eb')) throw new Error('a card must carry its colours')
  return 'ok'
})

check('scratchboard: EXPLAIN reader', () => {
  const pg = parseExplain(` Hash Join  (cost=1.00..900.00 rows=5 width=8) (actual time=0.1..40.0 rows=9000 loops=1)
   Hash Cond: (o.cid = c.id)
   ->  Seq Scan on orders o  (cost=0.00..800.00 rows=50 width=8) (actual time=0.01..30.0 rows=9000 loops=1)
         Filter: (status = 'open'::text)
         Rows Removed by Filter: 91000
   ->  Hash  (cost=1.00..1.00 rows=40 width=4) (actual time=0.05..0.05 rows=40 loops=1)
         Buckets: 1024  Batches: 2  Memory Usage: 10kB
         ->  Seq Scan on customers c  (cost=0.00..1.00 rows=40 width=4) (actual time=0.01..0.02 rows=40 loops=1)
 Execution Time: 41.2 ms`)
  const my = parseExplain(`| id | select_type | table | partitions | type | possible_keys | key  | key_len | ref  | rows   | filtered | Extra                       |
|  1 | SIMPLE      | t1    | NULL       | ALL  | idx_a         | NULL | NULL    | NULL | 120000 |    10.00 | Using where; Using filesort |`)
  if (pg.error || my.error) throw new Error(pg.error || my.error)
  const html = (renderToString(<ExplainView res={pg} />) + renderToString(<ExplainView res={my} />)).replaceAll('<!-- -->', '')
  for (const want of ['PostgreSQL EXPLAIN ANALYZE', 'Seq Scan', 'orders', 'Rows Removed by Filter', 'underestimated', 'Filter removes 91,000 rows', '2 batches', 'MySQL EXPLAIN (table)', 'possible_keys lists idx_a', 'Using filesort', 'Execution Time']) {
    if (!html.includes(want)) throw new Error('the EXPLAIN reader must show ' + want)
  }
  return html
})

check('scratchboard: InnoDB status reader', () => {
  const st = parseInnodb(`=====================================\\n2026-10-27 08:02:29 0x7f3a INNODB MONITOR OUTPUT\\n=====================================\\nPer second averages calculated from the last 18 seconds\\n------------------------\\nLATEST DETECTED DEADLOCK\\n------------------------\\n2026-10-27 07:55:01 0x7f3b\\n*** (1) TRANSACTION:\\nTRANSACTION 1886, ACTIVE 8 sec starting index read\\nMySQL thread id 21, OS thread handle 1402, query id 512 localhost root updating\\nUPDATE accounts SET balance = 0 WHERE id = 2\\n*** (1) WAITING FOR THIS LOCK TO BE GRANTED:\\nRECORD LOCKS space id 5 page no 4 n bits 72 index PRIMARY of table \`bank\`.\`accounts\` trx id 1886 lock_mode X locks rec but not gap waiting\\n*** (2) TRANSACTION:\\nTRANSACTION 1887, ACTIVE 5 sec starting index read\\nMySQL thread id 22, OS thread handle 1403, query id 513 localhost root updating\\nUPDATE accounts SET balance = 0 WHERE id = 1\\n*** (2) HOLDS THE LOCK(S):\\nRECORD LOCKS space id 5 page no 4 n bits 72 index PRIMARY of table \`bank\`.\`accounts\` trx id 1887 lock_mode X locks rec but not gap\\n*** WE ROLL BACK TRANSACTION (2)\\n------------\\nTRANSACTIONS\\n------------\\nTrx id counter 1902\\nHistory list length 1534201\\nLIST OF TRANSACTIONS FOR EACH SESSION:\\n---TRANSACTION 1501, ACTIVE 7260 sec\\n5 lock struct(s), heap size 1128, 1520 row lock(s), undo log entries 98000\\nMySQL thread id 12, OS thread handle 1404, query id 401 10.0.0.9 batch\\n----------------------\\nBUFFER POOL AND MEMORY\\n----------------------\\nBuffer pool size   8192\\nFree buffers       0\\nDatabase pages     8100\\nModified db pages  1200\\nBuffer pool hit rate 951 / 1000, young-making rate 0 / 1000 not 0 / 1000\\n----------------------------\\nEND OF INNODB MONITOR OUTPUT\\n============================`)
  if (st.error) throw new Error(st.error)
  const html = renderToString(<InnodbView res={st} />).replaceAll('<!-- -->', '')
  for (const want of ['2026-10-27 08:02:29', 'last <span class="text-fg">18</span> seconds', 'bank.accounts', 'lock_mode X locks rec but not gap', 'rolled back', 'thread 21', 'UPDATE accounts SET balance = 0 WHERE id = 2', '1,534,201', '7260 s (2 h 1 min)', '98,000', '951 / 1000 (95.1%)', 'Deadlock at 2026-10-27 07:55:01']) {
    if (!html.includes(want)) throw new Error('the InnoDB status reader must show ' + want)
  }
  return html
})

check('scratchboard: replication status', () => {
  const mysql = readReplication([
    '*************************** 1. row ***************************',
    '             Replica_IO_State: Waiting for source to send event',
    '                  Source_Host: 10.0.0.11',
    '                  Source_Port: 3306',
    '           Replica_IO_Running: Yes',
    '          Replica_SQL_Running: No',
    '        Seconds_Behind_Source: NULL',
    '           Source_SSL_Allowed: Yes',
    '               Last_SQL_Errno: 1062',
    "               Last_SQL_Error: Could not execute Write_rows event on table app.t1; Duplicate entry '7' for key 't1.PRIMARY'",
    '     Last_SQL_Error_Timestamp: 261027 08:02:29',
    '           Retrieved_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-1540',
    '            Executed_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-1531,',
    '9b1c6f2e-8a41-11ef-b2d1-0242ac120003:1-12',
    '                Auto_Position: 1',
    '                 Channel_Name: ',
  ].join('\n'))
  const mongo = readReplication("{ set: 'rs0', date: ISODate('2026-10-27T08:02:30Z'), members: [" +
    "{ name: 'a:27017', health: 1, state: 1, stateStr: 'PRIMARY', optime: { ts: Timestamp({ t: 1793088150, i: 1 }), t: Long('7') }, optimeDate: ISODate('2026-10-27T08:02:30Z'), self: true }," +
    "{ name: 'b:27017', health: 1, state: 2, stateStr: 'SECONDARY', optimeDate: ISODate('2026-10-27T08:01:30Z'), syncSourceHost: 'a:27017', lastHeartbeat: ISODate('2026-10-27T08:02:29Z') }," +
    "{ name: 'c:27017', health: 0, state: 8, stateStr: '(not reachable/healthy)', lastHeartbeatMessage: 'Connection refused' } ], ok: 1 }")
  const pg = readReplication([
    ' pid  | application_name | client_addr |   state   |  sent_lsn   | write_lsn  | flush_lsn  | replay_lsn |   replay_lag    | sync_state',
    '------+------------------+-------------+-----------+-------------+------------+------------+------------+-----------------+------------',
    ' 4123 | standby1         | 10.0.0.12   | streaming | 16/B374D848 | 16/B374D848 | 16/B374D848 | 16/20000000 | 00:12:03.5      | async',
    '(1 row)',
  ].join('\n'))
  if (mysql.items[0].gtid?.pending !== '3e11fa47-71ca-11e1-9e33-c80aa9429562:1532-1540') throw new Error('Retrieved − Executed: ' + mysql.items[0].gtid?.pending)
  if (mongo.items.find((i) => i.title === 'b:27017')?.status !== 'warning') throw new Error('a secondary 60 s behind must be flagged')
  let spawned = null
  const html = [
    renderToString(<ReplView res={mysql} spawn={(...a) => { spawned = a }} />),
    renderToString(<ReplView res={mongo} />),
    renderToString(<ReplView res={pg} />),
    renderToString(<ReplCard state={{ input: '' }} update={() => {}} spawn={() => {}} onSelectText={() => {}} />),
  ].join('').replaceAll('<!-- -->', '')
  for (const want of ['the SQL thread is stopped', 'duplicate key on the replica', '9 transaction(s) retrieved, not yet executed', 'GTID card',
    'primary a:27017', 'not reachable', '1 min 0 s behind the primary', 'replay lag 12 min 4 s', 'of WAL not yet replayed']) {
    if (!html.includes(want)) throw new Error('the replication view must show ' + want)
  }
  return html
})

check('scratchboard: config compare', () => {
  const a = '[client]\nport = 3306\n[mysqld]\nserver-id = 1\ninnodb_buffer_pool_size = 1G\nmax_connections = 500\nskip-name-resolve\nmax_connections = 800\n!includedir /etc/my.cnf.d/\n'
  const b = '+-------------------------+------------+\n| Variable_name           | Value      |\n+-------------------------+------------+\n| innodb_buffer_pool_size | 1073741824 |\n| max_connections         | 151        |\n| server_id               | 1          |\n| skip_name_resolve       | ON         |\n| wait_timeout            | 28800      |\n+-------------------------+------------+\n'
  const res = compareConfigs(a, b)
  if (res.a.format !== 'mycnf' || res.b.format !== 'mysqlvars') throw new Error('formats: ' + res.a.format + ' / ' + res.b.format)
  const row = (n) => res.rows.find((r) => r.name === n)
  if (row('innodb_buffer_pool_size').kind !== 'written') throw new Error('1G and 1073741824 are the same by meaning')
  if (row('max_connections').kind !== 'diff') throw new Error('the last max_connections (800) differs from 151')
  const pg = compareConfigs("shared_buffers = 4GB\ncheckpoint_timeout = 15min\nwork_mem = '16MB'\n",
    ' name | setting | unit\n--------------------+---------+------\n shared_buffers | 524288 | 8kB\n checkpoint_timeout | 900 | s\n work_mem | 4096 | kB\n(3 rows)\n')
  if (pg.counts.written !== 2 || pg.counts.diff !== 1) throw new Error('postgresql units: ' + JSON.stringify(pg.counts))
  const html = [
    renderToString(<ConfigView res={res} show="written" />),
    renderToString(<ConfigView res={pg} show="all" />),
    renderToString(<ConfigCard state={{ a: '', b: '' }} update={() => {}} spawn={() => {}} onSelectText={() => {}} />),
  ].join('').replaceAll('<!-- -->', '')
  for (const want of ['same, written differently', '1G = 1073741824', 'different', 'line 8 wins', '!includedir', 'not compared: [client]', 'both 4 GiB', 'both 15 min', '16 MiB']) {
    if (!html.includes(want)) throw new Error('the config compare view must show ' + want)
  }
  return html
})

const scJwt = await (async () => {
  const now = Date.UTC(2026, 9, 27, 8, 0, 0)
  const s = now / 1000
  const enc = (o) => b64url(JSON.stringify(o))
  const head = enc({ alg: 'HS256', typ: 'JWT' })
  const body = enc({ iss: 'https://kc.example.net/realms/db', sub: 'u-1', aud: 'dbcanvas', exp: s + 240, iat: s - 60, preferred_username: 'alice', realm_access: { roles: ['dba'] } })
  const key = await crypto.subtle.importKey('raw', new TextEncoder().encode('smoke-secret'), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign'])
  const sig = b64url(new Uint8Array(await crypto.subtle.sign('HMAC', key, new TextEncoder().encode(head + '.' + body))))
  const tok = head + '.' + body + '.' + sig
  return {
    ok: await analyzeJwt('Authorization: Bearer ' + tok, 'smoke-secret', { now }),
    tampered: await analyzeJwt(head + '.' + enc({ sub: 'x' }) + '.' + sig, 'smoke-secret', { now }),
    none: await analyzeJwt(enc({ alg: 'none' }) + '.' + body + '.', '', { now }),
    jwe: await analyzeJwt(enc({ alg: 'RSA-OAEP', enc: 'A256GCM' }) + '.a.b.c.d', '', { now }),
    cert: await analyzeJwt(enc({ alg: 'ES256', kid: 'k' }) + '.' + body + '.' + b64url(new Uint8Array(64)), SC_ROOT, { now }),
  }
})()
check('scratchboard: redactor', () => {
  const text = "2026-10-27T08:02:31Z 14 [Note] Access denied for user 'appuser'@'192.168.10.44' (using password: YES)\n" +
    'mysql://appuser:S3cret!pw@db7.corp.example.net:3306/app connected from 192.168.10.44; my.cnf 5.7.44-48 ib_logfile0 0x7f3a2c00b000\n' +
    'kind: Secret\ndata:\n  password: UzNjcmV0IXB3\n'
  const r = redact(text)
  for (const leak of ['appuser', '192.168.10.44', 'S3cret!pw', 'UzNjcmV0IXB3', 'db7.corp.example.net']) if (r.text.includes(leak)) throw new Error('the redacted text still has ' + leak)
  for (const keep of ['my.cnf', '5.7.44-48', 'ib_logfile0', '0x7f3a2c00b000', '2026-10-27T08:02:31Z', '(using password: YES)', "'user1'@'10.0.0.1'", 'host1.example.net:3306']) if (!r.text.includes(keep)) throw new Error('the redacted text must keep ' + keep + ':\n' + r.text)
  if (r.mapping.find((m) => m.original === '192.168.10.44')?.count !== 2) throw new Error('the same address must map to one placeholder')
  if (r.mapping.find((m) => m.original === 'S3cret!pw')?.count !== 2) throw new Error('the Secret data value and the URI password are the same secret')
  const html = renderToString(<RedactView res={r} spawn={() => {}} onToggle={() => {}} />).replaceAll('<!-- -->', '')
  for (const want of ['10.0.0.1', 'host1.example.net', 'Show originals', 'Passwords &amp; secrets']) if (!html.includes(want)) throw new Error('the Redactor must show ' + want)
  if (html.includes('192.168.10.44') || html.includes('appuser')) throw new Error('originals must be masked until shown')
  if (!renderToString(<RedactView res={r} showOriginals onToggle={() => {}} />).includes('192.168.10.44')) throw new Error('Show originals reveals them')
  if (!suggest('a\nb').some((s) => s.type === 'redact')) throw new Error('Smart Paste offers the Redactor for multi-line text')
  // The documentation domains are masked; the Redactor's own placeholders are not, and new ones skip them.
  const again = redact('host1.example.net user1@example.com db7.corp.example.net ann@example.org').text
  if (again !== 'host1.example.net user1@example.com host2.example.net user2@example.com') throw new Error('placeholders and documentation domains: ' + again)
  return html
})

check('scratchboard: JWT decoder', () => {
  if (scJwt.ok.verify.status !== 'valid') throw new Error('HS256 with its secret must verify: ' + scJwt.ok.verify.detail)
  if (scJwt.tampered.verify.status !== 'invalid') throw new Error('a changed payload must not verify')
  if (scJwt.none.verify.status !== 'none' || scJwt.jwe.verify.status !== 'encrypted') throw new Error('alg none and JWE statuses')
  if (scJwt.cert.verify.status !== 'invalid') throw new Error('an EC key read from a certificate is used: ' + scJwt.cert.verify.detail)
  const html = renderToString(<JwtView res={scJwt.ok} spawn={() => {}} />).replaceAll('<!-- -->', '')
  for (const want of ['signature valid', 'expires in 4 min', 'issued 1 min ago', '2026-10-27 08:04:00 UTC', 'Keycloak realm roles', 'alice']) if (!html.includes(want)) throw new Error('the JWT view must show ' + want)
  for (const [r, want] of [[scJwt.tampered, 'invalid signature'], [scJwt.none, 'alg none'], [scJwt.jwe, 'encrypted (JWE)']]) if (!renderToString(<JwtView res={r} />).includes(want)) throw new Error('the JWT view must say ' + want)
  if (suggest('Bearer ' + 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.abc')[0]?.type !== 'jwt') throw new Error('Smart Paste picks the JWT decoder first')
  return html
})

check('scratchboard: query digest matches pt-query-digest', () => {
  // Expected values are what pt-fingerprint and pt-query-digest 3.x print for the same input.
  const fps = {
    'SELECT * FROM t WHERE id IN (1,2,3) ORDER BY a ASC, b ASC LIMIT 5, 10': 'select * from t where id in(?+) order by a, b limit ?',
    "UPDATE inventory SET qty = qty - 1 WHERE sku = 'A-1'": 'update inventory set qty = qty ? ? where sku = ?',
    "INSERT INTO audit (a, b) VALUES (1, 'x'), (2, 'y')": 'insert into audit (a, b) values(?+)',
  }
  for (const [q, want] of Object.entries(fps)) if (fingerprint(q) !== want) throw new Error('fingerprint of ' + q + ': ' + fingerprint(q))
  const ev = (s, qt, q) => `# Time: 2024-01-01T10:00:0${s}\n# User@Host: app[app] @ web1 [10.0.0.1]\n# Query_time: ${qt}  Lock_time: 0.000100 Rows_sent: 1  Rows_examined: 100\n${s ? '' : 'use shop;\n'}SET timestamp=170410320${s};\n${q};\n`
  const log = ev(0, '0.500000', 'SELECT o.id FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.id = 5') +
    ev(1, '1.500000', 'SELECT o.id FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.id = 6') +
    ev(2, '0.200000', "UPDATE inventory SET qty = qty - 1 WHERE sku = 'A-1'") +
    ev(3, '0.050000', "INSERT INTO audit (a, b) VALUES (1, 'x'), (2, 'y')") +
    ev(4, '0.000010', '# administrator command: Quit')
  const res = digest(log)
  globalThis.__log = log
  const profile = formatProfile(res).split('\n')
  const want = [
    '#    1 0xF53DCDE2A415EC26318557008253AFF7   2.0000 88.9%     2 1.0000  0.50 SELECT orders customers',
    '#    2 0xBA0E45BC96CE42E25851EEF7EEDE67FB   0.2000  8.9%     1 0.2000  0.00 UPDATE inventory',
    '# MISC 0xMISC                               0.0500  2.2%     2 0.0250   0.0 <2 ITEMS>',
  ]
  want.forEach((w, i) => { if (profile[3 + i] !== w) throw new Error('profile row ' + (i + 1) + ': ' + profile[3 + i]) })
  const top = res.classes[0]
  if (top.id !== '0xF53DCDE2A415EC26318557008253AFF7' || top.item !== 'SELECT orders customers' || top.dbs[0]?.value !== 'shop') throw new Error('class 1: ' + JSON.stringify([top.id, top.item, top.dbs]))
  const qt = top.stats.Query_time
  if ([qt.sum, qt.pct_95, qt.stddev, qt.median].map(formatTime).join() !== '2s,2s,707ms,1s') throw new Error('Exec time stats: ' + [qt.sum, qt.pct_95, qt.stddev, qt.median].map(formatTime))
  const html = renderToString(<DigestView res={res} selected={top.checksum} />).replaceAll('<!-- -->', '')
  for (const s of ['0xF53DCDE2A415EC26318557008253AFF7', 'SELECT orders customers', 'select o.id from orders o join customers c on c.id = o.customer_id where o.id = ?', '707ms']) {
    if (!html.includes(s)) throw new Error('the digest view must show ' + s)
  }
  return html
})

check('scratchboard: export, import, Markdown, search, arrows, collapse', () => {
  const note = { id: 'n1', type: 'note', title: 'Findings', x: 0, y: 0, w: 300, h: 200, z: 1, state: { text: 'buffer pool too small' } }
  const list = { id: 'k1', type: 'checklist', title: '', x: 400, y: 0, w: 300, h: 200, z: 2, state: { items: [{ id: 'a', text: 'check lag', done: true }] } }
  const tls = { id: 't1', type: 'tls', title: '', x: 0, y: 300, w: 300, h: 200, z: 3, state: { input: 'line1\nline2' } }
  const board = { id: 'b', name: 'Lab 1', cards: [note, list, tls], links: [{ id: 'l1', from: 'n1', to: 'k1' }, { id: 'l2', from: 'n1', to: 'gone' }], view: { x: 0, y: 0, z: 1 } }
  const known = new Set(Object.keys(CARD_TYPES))
  const back = importBoard(exportBoard(board), known)
  if (back.error || back.cards.length !== 3 || back.name !== 'Lab 1') throw new Error('round trip: ' + JSON.stringify(back).slice(0, 200))
  if (back.links.length !== 1) throw new Error('an arrow to a card that is not in the file must be dropped')
  if (!importBoard('{"kind":"other"}', known).error || !importBoard('nope', known).error) throw new Error('a file that is not a board must be refused')
  const unknown = importBoard(JSON.stringify({ kind: 'dbcanvas-scratchboard', cards: [{ id: 'x', type: 'future', state: {} }, note] }), known)
  if (unknown.cards.length !== 1 || unknown.skipped !== 1) throw new Error('unknown card kinds are left out and counted')
  const md = boardMarkdown(board, { tls: 'TLS Inspector', checklist: 'Checklist' })
  for (const want of ['# Lab 1', '## Findings', 'buffer pool too small', '- [x] check lag', '## TLS Inspector', '```\nline1\nline2\n```']) {
    if (!md.includes(want)) throw new Error('Markdown must include ' + JSON.stringify(want) + ':\n' + md)
  }
  const found = searchBoards([board, { id: 'b2', name: 'Other', cards: [{ ...note, id: 'n2', state: { text: 'nothing' } }] }], 'LAG')
  if (found.length !== 1 || found[0].cardId !== 'k1' || found[0].boardName !== 'Lab 1') throw new Error('search: ' + JSON.stringify(found))
  if (searchBoards([board], '  ').length) throw new Error('a blank search finds nothing')
  const svg = renderToString(<LinkLayer cards={board.cards} links={board.links} onRemove={() => {}} />)
  if ((svg.match(/marker-end/g) || []).length !== 1) throw new Error('one arrow is drawn, the dangling one is not: ' + svg)
  const fr = (c) => renderToString(<CardFrame card={c} update={() => {}} close={() => {}} duplicate={() => {}} spawn={() => {}} />)
  if (fr({ ...note, collapsed: true }).includes('buffer pool')) throw new Error('a collapsed card shows only its title bar')
  if (fr(note).includes('max-height') || !fr({ ...note, sized: true }).includes('max-height:200px')) throw new Error('a card grows with its content until it is resized by hand')
  return md
})

check('scratchboard: no card content goes to browser storage or a handoff', () => {
  // Kept boards reach the server through lib/scratchboardApi.js alone, which is outside this set.
  const src = Object.values(import.meta.glob(['../src/pages/Scratchboard.jsx', '../src/components/scratch/*.jsx', '../src/lib/scratch/*.js', '../src/lib/scratch/*.jsx'], { query: '?raw', import: 'default', eager: true }))
  if (src.length < 10) throw new Error('expected the Scratchboard sources, found ' + src.length)
  for (const code of src) {
    const body = code.replace(/\/\/.*$/gm, '')
    for (const bad of ['localStorage', 'sessionStorage', 'indexedDB', 'sendHandoff', 'useFollowedState', 'fetch(', 'request(']) {
      if (body.includes(bad)) throw new Error('Scratchboard code must not use ' + bad)
    }
  }
  return 'ok'
})

// ------------------------------------------------------------ streaming replication

const pgsFrame = (extra = {}) => ({ id: 'fs', type: 'pgstream', label: 'pg-stream-00', os: 'oraclelinux', osVersion: '9', pgMajor: '17', pgVersion: '', ...extra })
const pgsMembers = (n) => Array.from({ length: n }, (_, i) => ({ id: `s${i + 1}`, type: 'pgstream', label: `pgstream0${i + 1}`, frameId: 'fs' }))

check('streaming replication frame: asynchronous by default, and says so', () => {
  const html = renderToString(<PGStreamFrameForm frame={pgsFrame()} nodes={pgsMembers(3)} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  for (const want of ['PostgreSQL Replication', 'Asynchronous', 'replication slot', 'no failover manager']) {
    if (!html.includes(want)) throw new Error(`the form omits "${want}"`)
  }
  if (html.includes('remote_apply')) throw new Error('the commit level is offered on an asynchronous cluster')
  return html
})

check('streaming replication frame: synchronous names the quorum and warns when it is everyone', () => {
  const one = renderToString(<PGStreamFrameForm frame={pgsFrame({ pgSyncStandbys: 1 })} nodes={pgsMembers(3)} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (!one.includes('ANY 1')) throw new Error('the hint does not show the synchronous_standby_names it will set')
  if (!one.includes('remote_apply')) throw new Error('no commit level on a synchronous cluster')
  const all = renderToString(<PGStreamFrameForm frame={pgsFrame({ pgSyncStandbys: 2 })} nodes={pgsMembers(3)} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (!all.includes('writes stop while any one of them is down')) throw new Error('waiting on every standby is not called out')
  const over = renderToString(<PGStreamFrameForm frame={pgsFrame({ pgSyncStandbys: 3 })} nodes={pgsMembers(3)} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (!over.includes('would hang every commit')) throw new Error('more synchronous standbys than standbys is not called out')
  return one
})

check('streaming replication manager: a standby says where it streams from and through which slot', () => {
  const dep = { state: 'running', containerId: 'abcdef0123456789', config: {
    cluster: 'pg-stream-00', hostname: 'pgstream02', fqdn: 'pgstream02.example.net', role: 'standby',
    sourceHost: 'pgstream01.example.net', slotName: 'pgstream02', syncStandbys: 1, syncCommit: 'remote_apply',
    pgMajor: '17', service: 'postgresql-17', dataDir: '/var/lib/pgsql/17/data', binDir: '/usr/pgsql-17/bin',
    peers: [{ hostname: 'pgstream01', fqdn: 'pgstream01.example.net', role: 'primary' }],
  }, secrets: { superUser: 'postgres', replUser: 'replicator' } }
  const html = renderToString(<PGStreamManager stackId={1} nodeId="s2" dep={dep} onDeleteNode={noop} />)
  for (const want of ['pgstream01.example.net', 'pgstream02', 'ANY 1', 'remote_apply', 'hot standby']) {
    if (!html.includes(want)) throw new Error(`the overview omits ${want}`)
  }
  return html
})

check('streaming replication frame: pgBackRest picks a TLS store and says why', () => {
  const nodes = [...pgsMembers(3), { id: 'sw1', type: 'seaweedfs', label: 'seaweedfs-01', tls: false }]
  const html = renderToString(<PGStreamFrameForm frame={pgsFrame({ usePgBackRest: true, seaweedfsNodeId: '' })} nodes={nodes} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  for (const want of ['Back up with pgBackRest', 'seaweedfs-01', 'needs S3 TLS', 'Barman is not offered']) {
    if (!html.includes(want)) throw new Error(`the form omits "${want}"`)
  }
  return html
})

check('streaming replication manager: a cluster with backups names its repository', () => {
  const dep = { state: 'running', config: { cluster: 'pg-stream-00', hostname: 'pgstream01', role: 'primary',
    backupEngine: 'pgbackrest', backupRepo: 'pgBackRest → SeaweedFS S3 (backups/pgbackrest)', backupStanza: 'pg-stream-00' }, secrets: {} }
  const html = renderToString(<PGStreamManager stackId={1} nodeId="s1" frame={{ id: 'fs' }} dep={dep} onDeleteNode={noop} />)
  if (!html.includes('backups/pgbackrest') || !html.includes('>Backup<')) throw new Error('no Backup tab or repository')
  const none = renderToString(<PGStreamManager stackId={1} nodeId="s1" dep={{ state: 'running', config: { role: 'primary' }, secrets: {} }} onDeleteNode={noop} />)
  if (none.includes('>Backup<')) throw new Error('a Backup tab on a cluster with no backups')
  return html
})

check('infrastructure library: an entry says what it is for under its name', () => {
  const html = renderToString(<PaletteEntry label="SeaweedFS" role="S3 store for backups" />)
  if (!html.includes('SeaweedFS') || !html.includes('S3 store for backups')) throw new Error('the role line is missing')
  // A long role wraps, and only between its phrases: no phrase is split, none is cut off.
  const pmm2 = renderToString(<PaletteEntry label="PMM 2" role="monitoring · Query Analytics · end of life" />)
  if (pmm2.includes('truncate text-[10px]')) throw new Error('the role line truncates, which cuts off its last phrase')
  for (const p of ['monitoring', 'Query Analytics', 'end of life']) {
    if (!pmm2.includes(`<span class="inline-block max-w-full">${p}</span>`)) throw new Error(`"${p}" is not kept whole`)
  }
  const bare = renderToString(<PaletteEntry label="Ceph" />)
  if (!bare.includes('Ceph') || bare.includes('text-[10px]')) throw new Error('an entry with no role draws an empty second line')
  return html
})

check('menu: a note under a label is counted in the panel width', () => {
  const plain = [{ label: 'Ceph' }]
  const noted = [{ label: 'Ceph', note: 'block volumes for Kubernetes, and a little more' }]
  if (menuWidth(plain) !== 208) throw new Error(`a short label should keep the 208px panel, got ${menuWidth(plain)}`)
  if (menuWidth(noted) <= 208) throw new Error(`a long note should widen the panel, got ${menuWidth(noted)}`)
  return 'ok'
})

const kubeFrame = (extra = {}) => ({ id: 'fk', type: 'kubeadm', label: 'kubeadm-00', kubeadmVersion: '', kubeadmStage: '', kubeadmCni: '', ...extra })
const kubeMembers = (n) => Array.from({ length: n }, (_, i) => ({ id: `k${i + 1}`, type: 'kubeadm', label: `kube0${i + 1}`, frameId: 'fk' }))

check('kubeadm frame: the stage decides whether a pod network is asked for', () => {
  const ready = renderToString(<KubeadmFrameForm frame={kubeFrame()} frameNodes={kubeMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  for (const want of ['Kubeadm Cluster', 'kube01', 'control plane', 'Pod network', 'Calico', 'Flannel', 'Prepared', 'Initialized', 'The other 2 nodes are workers']) {
    if (!ready.includes(want)) throw new Error(`the ready form omits "${want}"`)
  }
  const prepared = renderToString(<KubeadmFrameForm frame={kubeFrame({ kubeadmStage: 'prepared' })} frameNodes={kubeMembers(1)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (prepared.includes('Pod network')) throw new Error('a pod network is offered at a stage that installs none')
  if (!prepared.includes('init and the joins are yours')) throw new Error('the prepared stage does not say what is left to do')
  if (!prepared.includes('pods run on the control plane')) throw new Error('a one-node cluster does not say where pods run')
  return ready
})

check('kubeadm node: the control plane is the first label, and a deployed one says what to run next', () => {
  // Out of label order on purpose: the control plane is kube01 wherever it sits in the list.
  const members = [kubeMembers(2)[1], kubeMembers(2)[0]]
  const design = renderToString(<KubeadmMemberForm node={members[1]} frame={kubeFrame()} frameNodes={members} patchNode={noop} deployed={false} />)
  if (!design.includes('Kubeadm control plane')) throw new Error('kube01 is not the control plane')
  const worker = renderToString(<KubeadmMemberForm node={members[0]} frame={kubeFrame()} frameNodes={members} patchNode={noop} deployed={false} />)
  if (!worker.includes('ssh kube02')) throw new Error('a worker does not say how the control plane reaches it')
  const dep = { state: 'running', config: { role: 'control-plane', stage: 'prepared', version: 'v1.37.2', configFile: '/root/kubeadm-config.yaml',
    hostname: 'kube01', fqdn: 'kube01.example.net', ip: '172.20.0.3', podCidr: '10.244.0.0/16', serviceCidr: '10.96.0.0/12', image: 'dbcanvas-kubeadm:ubuntu-24.04-arm64-v0.0.25' } }
  const prepared = renderToString(<KubeadmMemberForm node={members[1]} frame={kubeFrame({ kubeadmStage: 'prepared' })} frameNodes={members} patchNode={noop} dep={dep} deployed onDeleteNode={noop} />)
  for (const want of ['kubeadm init --config /root/kubeadm-config.yaml', 'kubeadm token create --print-join-command', 'v1.37.2', '10.244.0.0/16']) {
    if (!prepared.includes(want)) throw new Error(`a prepared control plane omits "${want}"`)
  }
  if (prepared.includes('Delete node')) throw new Error('the control plane can be deleted on its own')
  return prepared
})

check('infrastructure library: recents saved under a renamed label keep their place', () => {
  const saved = globalThis.localStorage
  const store = { 'dbcanvas-palette': JSON.stringify({ recent: ['Streaming Replication', 'PMM3', 'PostgreSQL Replication', 'Ubuntu VNC', 'SeaweedFS'] }) }
  globalThis.localStorage = { getItem: (k) => store[k] ?? null }
  try {
    const got = loadPalettePrefs().recent.join('|')
    if (got !== 'PostgreSQL Replication|PMM 3|VNC|SeaweedFS') throw new Error(`recents came back as ${got}`)
  } finally { globalThis.localStorage = saved }
  return 'ok'
})

// ------------------------------------------------------------ community distributions

check('MDB and PGDG frames name their build in the description line', () => {
  const rs = frameVersionLabel({ type: 'psmrs', distribution: 'community', psmdbMajor: '8.2' })
  const sh = frameVersionLabel({ type: 'psmdb', distribution: 'community', psmdbMajor: '8.0', psmdbSetup: 'minimum' })
  const pa = frameVersionLabel({ type: 'patroni', distribution: 'pgdg', pgMajor: '17' })
  const ps = frameVersionLabel({ type: 'psmrs', psmdbMajor: '8.0' })
  if (rs !== 'MDB 8.2 replica set') throw new Error(`MDB replica set reads "${rs}"`)
  if (!sh.startsWith('MDB 8.0 sharded')) throw new Error(`MDB sharded reads "${sh}"`)
  if (!pa.startsWith('PGDG PostgreSQL 17 · Patroni')) throw new Error(`PGDG Patroni reads "${pa}"`)
  if (!ps.startsWith('PS MongoDB')) throw new Error(`a Percona replica set now reads "${ps}"`)
  return rs
})

check('PGDG streaming replication frame: titled (PGDG), pg_stat_statements only', () => {
  const html = renderToString(<PGStreamFrameForm frame={pgsFrame({ distribution: 'pgdg', pmmNodeId: 'pmm1' })} nodes={[...nodes, ...pgsMembers(3)]} frameNodes={pgsMembers(3)} patchFrame={noop} deleteFrame={noop} deployed={false} />)
  if (!html.includes('PostgreSQL Replication (PGDG)')) throw new Error('the form does not say (PGDG)')
  if (html.includes('pg_stat_monitor')) throw new Error('pg_stat_monitor is offered on a PGDG cluster')
  if (!html.includes('pg_stat_statements')) throw new Error('pg_stat_statements is not offered')
  return html
})

check('PGDG: pgAudit and set_user are explained, not offered', () => {
  const html = renderToString(<PGSecurityOptions obj={{ id: 'p', distribution: 'pgdg', pgMajor: '17', os: 'oraclelinux' }} patch={noop} deployed={false} />)
  if (html.includes('type="checkbox"')) throw new Error('a checkbox is offered')
  if (!html.includes('Percona')) throw new Error('the note does not say why')
  const percona = renderToString(<PGSecurityOptions obj={{ id: 'p', pgMajor: '17', os: 'oraclelinux' }} patch={noop} deployed={false} />)
  if (!percona.includes('pgAudit (statement audit log)')) throw new Error('the Percona node lost pgAudit')
  return html
})

check('All-in-One: the MDB and PGDG variants are in the Add menu, and MongoDB builds do not mix', () => {
  const labels = AIO_MENU.map((k) => k.label)
  for (const want of ['MDB', 'MDB Replica Set', 'MDB Sharded', 'PostgreSQL (PGDG)', 'Patroni Cluster (PGDG)', 'PSMDB Replica Set']) {
    if (!labels.includes(want)) throw new Error(`the Add menu lacks ${want}`)
  }
  const mdb = [{ id: 'a', kind: 'psmrs', name: 'mdbrs-cluster-01', distribution: 'community', members: 3 }]
  if (!aioAddBlocked('psmdb', mdb, '')) throw new Error('PSMDB can be added beside MDB')
  if (aioAddBlocked('psmdb', mdb, 'community')) throw new Error('a second MDB instance is refused')
  if (instanceKindLabel(mdb[0]) !== 'MDB Replica Set') throw new Error(`the instance reads ${instanceKindLabel(mdb[0])}`)
  const html = form([...mdb, { id: 'b', kind: 'pg', name: 'pgdg01', distribution: 'pgdg', pgMajor: '17', members: 1 }])
  for (const want of ['MDB Replica Set', 'PostgreSQL (PGDG)', 'MongoDB Community']) {
    if (!html.includes(want)) throw new Error(`the form omits "${want}"`)
  }
  return html
})

check('architecture field: Automatic, a choice, emulation, the fixed and the deployed', () => {
  const system = { hostArch: 'arm64', defaultArch: 'arm64', kubernetesArch: 'arm64' }
  const noop = () => {}
  const field = (obj, extra = {}) => renderToString(
    <SettingsCtx.Provider value={{ settings: {}, save: noop, system, saveSystem: noop, loaded: true }}>
      <ArchField obj={obj} onChange={noop} {...extra} />
    </SettingsCtx.Provider>,
  )
  const auto = field({ type: 'ps' })
  if (!auto.includes('Automatic (arm64, this Docker host)') || !auto.includes('amd64 — emulated')) {
    throw new Error('the choices do not say what Automatic is or which one is emulated')
  }
  if (!field({ type: 'ps', arch: 'amd64' }).includes('Runs under emulation on this arm64 Docker host')) {
    throw new Error('an amd64 node on an arm64 host is not said to be emulated')
  }
  const k3d = field({ type: 'k3d', arch: 'amd64' })
  if (k3d.includes('<select') || !k3d.includes('Kubernetes cannot create pods under emulation')) {
    throw new Error('a K3D cluster offers a choice')
  }
  if (field({ type: 'pmm2' }).includes('<select')) throw new Error('PMM 2 offers a choice')
  if (!field({ type: 'pmm' }).includes('arm64 images from 3.10.0')) throw new Error('PMM does not say which releases have arm64')
  if (field({ type: 'ps' }, { member: 'amd64' }).includes('<select')) throw new Error('a cluster member offers a choice')
  const built = field({ type: 'ps' }, { deployed: true })
  if (!/<select[^>]*disabled/.test(built) || !built.includes('Built as arm64')) throw new Error('a deployed node can change')
  if (archCardLabel(archFacts({ type: 'ps', arch: 'amd64' }, system)) !== 'amd64 · emulated') throw new Error('the card label')
  if (archCardLabel(archFacts({ type: 'k3d', arch: 'amd64' }, system)) !== 'arm64') throw new Error('a K3D card says its own arch')
  return auto
})

check('runs-on field: only for enabled types, a member follows its cluster, why not without Lima', () => {
  const noop = () => {}
  const field = (system, obj, extra = {}) => renderToString(
    <SettingsCtx.Provider value={{ settings: {}, save: noop, system, saveSystem: noop, loaded: true }}>
      <RuntimeField obj={obj} onChange={noop} {...extra} />
    </SettingsCtx.Provider>,
  ).replaceAll('<!-- -->', '')
  const on = { vmTypes: ['pxc'] }
  if (field({}, { type: 'pxc' }) !== '') throw new Error('offered with no type enabled')
  if (field(on, { type: 'intranet' }) !== '') throw new Error('offered for a type that is not enabled')
  const frame = field(on, { type: 'pxc' })
  if (!frame.includes('Container (Docker)') || !frame.includes('Virtual machine (Lima)') || frame.includes('As its cluster')) {
    throw new Error('a cluster does not offer container and VM: ' + frame)
  }
  const member = field(on, { type: 'pxc' }, { member: 'vm' })
  if (!member.includes('As its cluster (Virtual machine (Lima))')) throw new Error('a member does not say it follows its cluster: ' + member)
  const nolima = field({ ...on, vmUnavailable: 'limactl is not installed' }, { type: 'pxc' })
  if (!/<select[^>]*disabled/.test(nolima) || !nolima.includes('limactl is not installed')) throw new Error('without Lima the choice is open')
  if (!/<select[^>]*disabled/.test(field(on, { type: 'pxc', runtime: 'vm' }, { deployed: true }))) throw new Error('a deployed node can change')
  const se = (obj, extra = {}) => renderToString(
    <SettingsCtx.Provider value={{ settings: {}, save: noop, system: on, saveSystem: noop, loaded: true }}>
      <SELinuxField obj={obj} onChange={noop} {...extra} />
    </SettingsCtx.Provider>,
  ).replaceAll('<!-- -->', '')
  if (se({ type: 'pxc' }) !== '') throw new Error('SELinux offered for a container node')
  if (!se({ type: 'pxc', runtime: 'vm' }).includes('Default (Enforcing)')) throw new Error('PXC is not enforcing by default')
  if (!se({ type: 'valkey', runtime: 'vm' }).includes('Default (Permissive)')) throw new Error('Valkey is not permissive by default')
  if (!se({ type: 'pxc' }, { member: 'permissive', memberRuntime: 'vm' }).includes('As its cluster (Permissive)')) throw new Error('a member does not follow its cluster')
  return frame
})

check('VM node shell: limactl for a VM, docker exec stays for a container', () => {
  if (!isVMNode({ containerId: 'dbc-0123456789ab' }) || isVMNode({ containerId: 'a1b2c3' }) || isVMNode({})) throw new Error('isVMNode')
  const cmd = limaShellCommand('/Users/someone/.dbcanvas/lima', 'dbc-0123456789ab')
  if (cmd !== 'LIMA_HOME=/Users/someone/.dbcanvas/lima limactl shell dbc-0123456789ab sudo -i') throw new Error('command: ' + cmd)
  const spaced = limaShellCommand('/srv/my vms', 'dbc-1')
  if (spaced !== "LIMA_HOME='/srv/my vms' limactl shell dbc-1 sudo -i") throw new Error('quoting: ' + spaced)
  return cmd
})

check('update dialog: the command to run, and the binary for this machine or the release page', () => {
  const base = { current: '0.0.30', latest: '0.1.0', available: true, notes: [] }
  const withAsset = renderToString(<UpdateDialog res={{ ...base, download: 'https://example.com/d', asset: 'dbcanvas-darwin-arm64', releaseUrl: 'https://example.com/r' }} onClose={noop} />).replaceAll('<!-- -->', '')
  if (!withAsset.includes('href="https://example.com/d"') || !withAsset.includes('Download dbcanvas-darwin-arm64')) throw new Error('no download link: ' + withAsset)
  if (!withAsset.includes('>dbcanvas selfupdate</code>') || !withAsset.includes('title="Copy"')) throw new Error('no update command to copy: ' + withAsset)
  if (/make compose|git pull/.test(withAsset)) throw new Error('still tells you to git pull')
  const page = renderToString(<UpdateDialog res={{ ...base, releaseUrl: 'https://example.com/r' }} onClose={noop} />)
  if (!page.includes('href="https://example.com/r"')) throw new Error('no release page link')
  return 'ok'
})

check('stack lifetimes: every one expires, the longest is 30 days', () => {
  const ids = STACK_TTLS.map((t) => t.id)
  if (ids.includes('infinity')) throw new Error('a lifetime that never expires is offered')
  if (ids[ids.length - 1] !== '30d') throw new Error('the longest lifetime is not 30 days: ' + ids.join(','))
  return ids.join(' ')
})

check('stack lifetimes: a custom one is any whole number of minutes from 30m to 30d, spelled as the server stores it', () => {
  const ok = { '6h': '6h', '90m': '90m', '1h30m': '90m', '360m': '6h', '24h': '24h', '48h': '2d', '3d': '3d', '14d': '2w', '30d': '30d', '2W': '2w', ' 8h ': '8h', '30m': '30m' }
  for (const [given, id] of Object.entries(ok)) {
    if (parseTTL(given)?.id !== id) throw new Error(`${given}: ${JSON.stringify(parseTTL(given))}, want ${id}`)
  }
  for (const bad of ['', '29m', '31d', '5w', 'infinity', '0', '6', 'h', '1.5m', '-2h', '6x', '2d3h']) {
    if (parseTTL(bad)) throw new Error(`${bad} was accepted`)
  }
  if (ttlLabel('6h') !== '6 hours' || ttlLabel('90m') !== '90 minutes' || ttlLabel('2w') !== '2 weeks' || ttlLabel('30d') !== '30 days') throw new Error('labels')
  if (ttlMs('6h') !== 6 * 3600e3 || ttlMs('bogus') !== 0) throw new Error('ttlMs')
  const life = lifeLeft({ status: 'deployed', ttl: '6h', expiresAt: '2026-01-01T03:00:00Z' }, Date.parse('2026-01-01T00:00:00Z'))
  if (Math.abs(life.frac - 0.5) > 1e-9) throw new Error('a 6h stack with 3h left is not half way: ' + life.frac)
  return 'ok'
})

check('status chip: what the nodes are doing, and never a green "deployed" over a failed node', () => {
  const chip = (state, counts, phase) => { const c = stackStatusChip('deployed', state, { total: 5, ...counts }, phase); return `${c.tone}: ${c.label}` }
  const want = [
    ['deploying', { running: 2, configuring: 1, pending: 1 }, 'progress: deploying · 1/3 ready'],
    ['deploying', { total: 4 }, 'progress: deploying · 0/4 ready'],
    ['deploying', { running: 1, pending: 3, error: 1 }, 'progress: deploying · 1/5 ready · 1 failed'],
    ['failed', { running: 1, error: 4 }, 'danger: failed · 4 of 5 nodes'],
    ['configuring', { running: 4, configuring: 3 }, 'progress: configuring · 1/4 ready'],
    ['running', { running: 5 }, 'success: deployed'],
    ['running', { running: 5, warnings: 2 }, 'warning: deployed · 2 nodes need attention'],
    ['partial', { running: 3, stopped: 2 }, 'muted: 3/5 running'],
    ['stopped', { stopped: 5 }, 'muted: stopped'],
  ]
  for (const [state, counts, w] of want) if (chip(state, counts) !== w) throw new Error(`${state}: ${chip(state, counts)}, want ${w}`)
  if (stackStatusChip('deployed', 'configuring', {}, 'the operator is building the cluster').why !== 'the operator is building the cluster') throw new Error('the chip does not say what it waits for')
  if (stackStatusChip('draft', 'not deployed', { total: 2 }).label !== 'draft' || stackStatusChip('expired', 'expired', {}).tone !== 'danger') throw new Error('stored statuses')
  return 'ok'
})

check('a node whose sign-in was skipped: marked on its card, with what is missing and how to finish it', () => {
  const dep = { nodeId: 'a', state: 'running', progress: { percent: 100, phase: 'Running', log: ['x'], warnings: [{ kind: 'keycloak', text: 'Keycloak sign-in is not set up: Keycloak node did not become ready', fix: 'Deploy the stack again.' }] } }
  const text = (el) => renderToString(el).replace(/<!-- -->/g, '')
  if (!/⚠ 1/.test(text(<NodeStatus dep={dep} />))) throw new Error('the card shows a plain running dot')
  if (/⚠/.test(text(<NodeStatus dep={{ ...dep, progress: { percent: 100 } }} />))) throw new Error('a complete node is marked')
  const panel = text(<DeploymentConsole deployments={[dep]} nodes={[{ id: 'a', type: 'ps', label: 'ps-01' }]} onMinimize={noop} />)
  if (!/complete, with warnings on 1 of 1 nodes/.test(panel) || !/To finish it: Deploy the stack again/.test(panel)) throw new Error(panel)
  const building = { nodeId: 'k', state: 'running', progress: { percent: 100, phase: 'Running', configuring: true, configPhase: 'the operator is building the cluster' } }
  const during = text(<DeploymentConsole deployments={[building]} nodes={[]} onMinimize={noop} />)
  if (/deployment complete/.test(during) || !/configuring — the operator is building the cluster/.test(during)) throw new Error(during)
  return 'ok'
})

check('unknown route: its own not-found page with the finder, not a copy of the first page', () => {
  const m = pageMeta(NAV, 'query-runner-typo')
  if (!m.notFound || m.label !== 'Page not found') throw new Error(`meta: ${JSON.stringify(m)}`)
  if (pageMeta(NAV, NAV[1].id) !== NAV[1]) throw new Error('a known page does not resolve to its own entry')
  const html = renderToString(<NotFoundPage id="query-runner-typo" nav={NAV} />)
  if (!/query-runner-typo/.test(html)) throw new Error('the page does not name the address')
  if (!/Find a page/.test(html) || !html.includes(NAV[0].label)) throw new Error('the page finder is missing')
  return html
})

check('More menu: placed under its button, right edges aligned, kept on screen', () => {
  const btn = { getBoundingClientRect: () => ({ bottom: 100, right: 900 }) }
  const p = moreMenuPos(btn, 1200)
  if (p.top !== 104 || p.right !== 300) throw new Error(JSON.stringify(p))
  const edge = moreMenuPos({ getBoundingClientRect: () => ({ bottom: 40, right: 1199 }) }, 1200)
  if (edge.right !== 8) throw new Error(`off the edge: ${JSON.stringify(edge)}`)
  return JSON.stringify(p)
})

check('Row menu: under its button when it fits, above it near the bottom, always on screen', () => {
  const at = (top, bottom) => ({ getBoundingClientRect: () => ({ top, bottom, right: 900 }) })
  const below = rowMenuPos(at(70, 100), 250, 1200, 800)
  if (below.top !== 104 || below.right !== 300) throw new Error(`below: ${JSON.stringify(below)}`)
  const above = rowMenuPos(at(670, 700), 250, 1200, 800)
  if (above.top !== 416) throw new Error(`above: ${JSON.stringify(above)}`)
  const tight = rowMenuPos(at(120, 150), 700, 1200, 800)
  if (tight.top !== 92) throw new Error(`clamped: ${JSON.stringify(tight)}`)
  return JSON.stringify(above)
})

check('live layout: the size signature follows growth, not moves', () => {
  const a = [{ kind: 'node', id: 'n1', x: 0, y: 0, w: 200, h: 90 }, { kind: 'frame', id: 'f', x: 0, y: 200, w: 400, h: 300 }]
  const moved = a.map((b) => ({ ...b, x: b.x + 50, y: b.y + 30 }))
  const grown = a.map((b) => (b.id === 'n1' ? { ...b, h: 160 } : b))
  if (sizeSignature(a) !== sizeSignature(moved)) throw new Error('a move changed the signature')
  if (sizeSignature(a) === sizeSignature(grown)) throw new Error('a taller card did not change it')
  if (sizeSignature(a) !== sizeSignature([...a].reverse())) throw new Error('order matters')
  return sizeSignature(a)
})

check('empty state: one line and the action that fills it', () => {
  const html = renderToString(<EmptyState title="No databases on this node yet" action={<button>Create a sample schema</button>} />)
  if (!/No databases on this node yet/.test(html) || !/Create a sample schema/.test(html)) throw new Error(html)
  if (/mt-3/.test(renderToString(<EmptyState title="x" />))) throw new Error('an empty state without an action draws a button row')
  return html
})

check('activity: the end of a deploy is listed, and a notice about a stack opens the stack', () => {
  const now = new Date().toISOString()
  const items = [
    { id: 3, type: 'stack.deployed', severity: 'success', title: 'Deployment complete', body: 'lab: 3 nodes running.', stackId: 7, createdAt: now },
    { id: 2, type: 'datagen.done', severity: 'success', title: 'Data generation completed', body: 'x', stackId: 7, createdAt: now },
    { id: 1, type: 'system', severity: 'info', title: 'Update available', body: '', createdAt: now },
  ]
  if (notifStack(items[0]) !== 7) throw new Error('a deploy notice does not open its stack')
  if (notifStack(items[1]) !== 0) throw new Error('a data-generation notice should go to the Data Generator')
  if (notifStack(items[2]) !== 0) throw new Error('a notice with no stack opened one')
  const html = renderToString(<ActivityCard items={items} onOpen={noop} />).replace(/<!-- -->/g, '')
  if (!/Deployment complete/.test(html)) throw new Error('the deploy\'s end is missing')
  if ((html.match(/<button/g) || []).length !== 1) throw new Error(`expected one stack row as a button: ${html}`)
  if (!/Nothing yet/.test(renderToString(<ActivityCard items={[]} onOpen={noop} />))) throw new Error('no activity says nothing')
  if (/Nothing yet/.test(renderToString(<ActivityCard items={null} onOpen={noop} />))) throw new Error('unread activity claims there is none')
  return 'ok'
})

check('stacks home: state, action, lifetime and filters for each kind of stack', () => {
  const now = Date.parse('2026-11-27T12:00:00Z')
  const dep = (over = {}) => ({ id: 1, name: 'lab', status: 'deployed', state: 'running', ttl: '4h', expiresAt: '2026-11-27T15:00:00Z', nodes: { total: 3, running: 3, error: 0 }, types: { ps: 3 }, ...over })
  // Running, all up: live, Open, three quarters of a 4 h life left.
  let s = dep(), st = stackState(s, { alerts: [] }), life = lifeLeft(s, now)
  if (st.kind !== 'running' || !st.live || rowAction(s, st, life) !== 'Open') throw new Error(JSON.stringify(st))
  if (Math.abs(life.frac - 0.75) > 0.001 || lifeText(life.ms) !== '3h') throw new Error(JSON.stringify(life))
  // An open alert or a failed node: needs attention, Investigate.
  st = stackState(s, { alerts: [{ kind: 'lag', title: 'replica behind' }] })
  if (st.kind !== 'attention' || st.label !== '1 issue' || rowAction(s, st, life) !== 'Investigate') throw new Error(JSON.stringify(st))
  st = stackState(dep({ state: 'failed', nodes: { total: 3, running: 2, error: 1 } }), null)
  if (st.kind !== 'attention' || st.tone !== 'danger' || st.label !== '1 failed') throw new Error(`a failed node: ${JSON.stringify(st)}`)
  if (stackState(dep({ nodes: { total: 3, running: 3, warnings: 1 } }), null).label !== '1 issue') throw new Error('a node without its sign-in is not an issue')
  // Still being built, or an operator still building its database: not running yet.
  if (stackState(dep({ state: 'deploying', nodes: { total: 3, running: 1 } }), null).label !== 'Deploying') throw new Error('deploying')
  if (stackState(dep({ state: 'configuring' }), null).label !== 'Configuring') throw new Error('configuring')
  // Under a quarter of its life left: Extend, and counted as expiring soon.
  s = dep({ expiresAt: '2026-11-27T12:40:00Z' }); st = stackState(s, null); life = lifeLeft(s, now)
  if (life.frac >= SOON_FRAC || rowAction(s, st, life) !== 'Extend' || lifeText(life.ms) !== '40m') throw new Error(JSON.stringify(life))
  if (!FILTERS.find((f) => f.id === 'soon').test(s, st, life)) throw new Error('not listed as expiring soon')
  // Drafts: Deploy with nodes, Design without; no lifetime.
  const draft = dep({ status: 'draft', state: 'not deployed', expiresAt: null })
  if (rowAction(draft, stackState(draft), lifeLeft(draft, now)) !== 'Deploy') throw new Error('a draft with nodes does not offer Deploy')
  const empty = { ...draft, nodes: { total: 0 }, types: {} }
  if (rowAction(empty, stackState(empty), null) !== 'Design') throw new Error('an empty draft does not offer Design')
  if (lifeLeft(draft, now) !== null) throw new Error('a draft has a lifetime')
  if (describe({}, (t) => t, () => false) !== 'Empty canvas') throw new Error('an empty stack is not described as such')
  if (describe({ ps: 3, intranet: 1 }, (t) => ({ ps: 'Percona Server', intranet: 'Intranet' })[t], (t) => t === 'ps') !== 'Percona Server ×3 · Intranet') throw new Error('the one line')
  if (lifeText(50 * 3600e3) !== '2d 2h') throw new Error(lifeText(50 * 3600e3))
  // An expired stack: no row button, only ⋯ (Redeploy and Delete are in it).
  const gone = dep({ status: 'expired', state: 'expired' })
  if (rowAction(gone, stackState(gone), lifeLeft(gone, now)) !== null) throw new Error('an expired row offers a button')
  return 'ok'
})

check('stacks home: load line, lifetime ring, this machine and what needs attention', () => {
  if (sparkPath([]) !== '' || sparkPath([5]) !== '') throw new Error('a line from under two points')
  const flat = sparkPath([0, 0, 0], 110, 26)
  if (!/^M2\.0 24\.0 L55\.0 24\.0 L108\.0 24\.0$/.test(flat)) throw new Error(`idle should lie along the bottom: ${flat}`)
  if (!/aria-label="Load over the last hour, peak 80% CPU"/.test(renderToString(<Sparkline load={[10, 80, 20]} />))) throw new Error('the line is not described')
  if (!/—/.test(renderToString(<Sparkline load={[]} />))) throw new Error('no samples should be a dash')
  const ring = renderToString(<LifeRing life={{ ms: 40 * 60e3, frac: 0.1 }} />)
  if (!/var\(--warning\)/.test(ring) || !/40m/.test(ring)) throw new Error(`under a quarter should be amber: ${ring}`)
  if (!/never/.test(renderToString(<LifeRing life={null} never />))) throw new Error('no expiry should say never')
  const host = renderToString(<HostFooter host={{ cpuPct: 34, memUsed: 1 << 30, memTotal: 4 << 30, diskUsed: 0, diskTotal: 0 }} />).replace(/<!-- -->/g, '')
  if (!/This machine/.test(host) || !/34%/.test(host) || /Disk/.test(host)) throw new Error(`host footer: ${host}`)
  if (!/Running/.test(renderToString(<StatusPill state={{ label: 'Running', tone: 'success' }} />))) throw new Error('pill')
  const stacks = [{ id: 1, name: 'a', status: 'deployed', nodes: { error: 2 } }, { id: 2, name: 'b', status: 'deployed', nodes: {} }]
  const items = attention(stacks, { 2: { alerts: [{ kind: 'disk', nodeId: 'n', severity: 'warning', title: 'disk 91% full', openedAt: 5 }] } })
  if (items.map((i) => i.title).join(' | ') !== 'disk 91% full | 2 nodes failed to deploy') throw new Error(JSON.stringify(items))
  const card = renderToString(<AttentionCard items={items} onOpen={noop} />)
  if (!/Investigate/.test(card) || !/disk 91% full/.test(card)) throw new Error(card)
  if (!/Nothing needs attention/.test(renderToString(<AttentionCard items={[]} onOpen={noop} />))) throw new Error('calm card')
  return 'ok'
})

check('profile prompt: "Later" is kept on the account, and nothing shows before it is read', () => {
  const blank = { id: 1, username: 'testuser01' }
  if (!profilePromptDue(blank, {}, true)) throw new Error('an account with no profile is not asked')
  if (profilePromptDue(blank, {}, false)) throw new Error('asked before the account settings were read')
  if (profilePromptDue(blank, { profileLater: true }, true)) throw new Error('asked again after Later')
  if (profilePromptDue({ ...blank, firstName: 'Test', email: 'testuser01@example.com' }, {}, true)) throw new Error('asked with a profile filled in')
  return 'ok'
})

check('⌘K search: stacks, nodes and templates as well as pages', () => {
  const stacks = [{ id: 4, name: 'pxc-lab', status: 'deployed' }, { id: 5, name: 'pg-ha' }]
  const nodes = stackNodes([
    { id: 4, name: 'pxc-lab', design: { nodes: [{ id: 'n1', label: 'pxc-1', type: 'pxc' }, { id: 'n2', label: 'proxysql', type: 'proxysql' }] } },
    { id: 5, name: 'pg-ha', design: null },
  ])
  const templates = [{ id: 'builtin:pxc3', name: 'PXC 3 nodes', category: 'MySQL' }]
  const rows = searchItems('pxc', { nav: NAV, stacks, nodes, templates })
  const kinds = rows.map((r) => r.kind)
  if (!kinds.includes('stack') || !kinds.includes('node') || !kinds.includes('template')) throw new Error(`kinds: ${kinds}`)
  const node = rows.find((r) => r.kind === 'node' && r.nodeId === 'n1')
  if (!node || node.stackId !== 4) throw new Error('a node row does not say which stack it is on')
  // proxysql is on a pxc stack: the stack's name finds its nodes too.
  if (!rows.some((r) => r.kind === 'node' && r.nodeId === 'n2')) throw new Error("the stack's name does not find its nodes")
  if (kinds.indexOf('stack') > kinds.indexOf('node')) throw new Error('nodes before stacks')
  if (searchItems('', { nav: NAV, stacks, nodes, templates }).some((r) => r.kind !== 'page')) throw new Error('an empty query lists more than pages')
  if (searchItems('pxc-1 proxysql', { nav: NAV, stacks, nodes, templates }).length) throw new Error('every word must match')
  return renderToString(<CommandPalette items={NAV} onClose={noop} onPick={noop} onPickItem={noop} />)
})

check('Run history: saved runs name their stack, line up from their start, and narrow to one stack', () => {
  const a = { id: 'a', status: 'done', workload: 'oltp', label: 'ps-01', engine: 'mysql', scale: 1, threads: 8, start: '2026-11-01T10:00:00Z',
    stackId: 1, stackName: 'ui-review-3e', tps: 100, qps: 2000, series: [{ t: 1, tps: 90, qps: 1800 }, { t: 2, tps: 110, qps: 2200 }] }
  const b = { ...a, id: 'b', start: '2026-11-08T09:00:00Z', stackId: 3, stackName: 'ui-review-fit', series: [{ t: 1, tps: 50 }, { t: 2, tps: 60 }, { t: 3, tps: 70 }] }
  const ra = benchHistoryRun(a)
  if (!ra.sub.startsWith('ui-review-3e › ps-01')) throw new Error(`sub: ${ra.sub}`)
  if (ra.stack?.id !== 1 || ra.raw !== a) throw new Error('row lost its stack or run')
  const pts = benchSeriesPoints([{ run: a }, { run: b }], 'tps')
  if (pts.length !== 3 || pts[0].v.r0 !== 90 || pts[0].v.r1 !== 50 || pts[2].v.r0 !== undefined) throw new Error(`points: ${JSON.stringify(pts)}`)
  const stacks = runStacks([ra, benchHistoryRun(b), benchHistoryRun({ ...b, id: 'c' })])
  if (stacks.length !== 2 || stacks.find((s) => s.id === 3).n !== 2) throw new Error(`stacks: ${JSON.stringify(stacks)}`)
  const one = renderToString(<RunHistory runs={[ra]} metrics={[{ key: 'tps', label: 'TPS' }]} />)
  if (one.includes('All stacks')) throw new Error('a one-stack list offers a stack filter')
  const two = renderToString(<RunHistory runs={[ra, benchHistoryRun(b)]} metrics={[{ key: 'tps', label: 'TPS' }]} />)
  if (!two.includes('All stacks') || !two.includes('ui-review-fit')) throw new Error('two stacks, no filter')
  const chart = renderToString(<ThroughputChart runs={[{ name: 'A', run: a }, { name: 'B', run: b }]} />)
  if (!chart.includes('TPS each second')) throw new Error('no throughput chart')
  if (renderToString(<ThroughputChart runs={[{ name: 'A', run: { ...a, series: [] } }]} />) !== '') throw new Error('a chart with nothing to draw')
  const q = qrHistoryRun({ id: 'q', status: 'done', start: a.start, queries: [
    { label: 'ps-01', stackId: 1, stackName: 'ui-review-3e', sql: 'SELECT  *\n FROM t', executed: 10, errors: 1, latAvgMs: 2, latP95Ms: 5, latMaxMs: 9 },
    { label: 'ps-02', stackId: 1, stackName: 'ui-review-3e', sql: 'SELECT 1', executed: 30, errors: 0, latAvgMs: 4, latP95Ms: 7, latMaxMs: 8 }] })
  if (q.title !== 'SELECT * FROM t' || q.metrics.executed !== 40 || q.metrics.errors !== 1 || q.metrics.avg !== 3.5 || q.metrics.p95 !== 7 || q.metrics.max !== 9) throw new Error(`qr row: ${JSON.stringify(q)}`)
  if (!q.sub.includes('ui-review-3e › ps-01, ui-review-3e › ps-02')) throw new Error(`qr sub: ${q.sub}`)
  return one + two + chart
})

check('Kanban links: each kind opens its place, and the picker groups what can be linked', () => {
  if (linkAddress({ kind: 'stack', ref: '1' }) !== '#stacks/1') throw new Error(linkAddress({ kind: 'stack', ref: '1' }))
  if (linkAddress({ kind: 'node', ref: '1/tpl-ps' }) !== '#stacks/1/tpl-ps') throw new Error(linkAddress({ kind: 'node', ref: '1/tpl-ps' }))
  if (linkAddress({ kind: 'capture', ref: 'c1' }) !== '#diagnose/packets') throw new Error('capture')
  if (linkAddress({ kind: 'board', ref: '4' }) !== '#scratchboard') throw new Error('board')
  const groups = linkOptions({
    stacks: [{ id: 1, name: 'ui-review-3e', design: { nodes: [{ id: 'tpl-ps', label: 'ps-01' }] } }, { id: 3, name: 'empty' }],
    captures: [{ id: 'c1', stackName: 'ui-review-3e', label: 'ps-01', start: '2026-11-28T01:02:03Z' }],
    boards: [{ id: 4, data: { name: 'Notes' } }],
  })
  const names = groups.map((g) => g.label).join('|')
  if (names !== 'Stacks|Nodes on ui-review-3e|Packet captures|Scratchboard boards') throw new Error(names)
  if (groups[1].items[0].ref !== '1/tpl-ps' || groups[1].items[0].label !== 'ui-review-3e › ps-01') throw new Error('node option')
  if (captureLabel({ id: 'c1', stackName: 's', label: 'n', start: '2026-11-28T01:02:03Z' }) !== 's › n · 2026-11-28 01:02') throw new Error('capture label')
  if (groups[3].items[0].label !== 'Notes' || linkKey(groups[0].items[0]) !== 'stack:1') throw new Error('board option')
  if (linkOptions({}).length) throw new Error('nothing to link, still a group')
  const html = renderToString(<LinkChips links={[{ kind: 'stack', ref: '1', label: 'ui-review-3e' }]} onRemove={noop} />)
  if (!html.includes('Open stack ui-review-3e') || !html.includes('Unlink ui-review-3e')) throw new Error('chip')
  return html
})

check('⌘K finds Diagnose tabs by their tab name and Scratchboard inspectors', () => {
  const inspectors = Object.entries(SCRATCH_TYPES).map(([type, t]) => ({ type, label: t.label, family: t.family, icon: t.icon }))
  const ftdc = searchItems('ftdc', { nav: NAV, inspectors })
  const tab = ftdc.find((r) => r.kind === 'page' && r.id === 'ftdc-summary')
  if (!tab || tab.label !== 'Diagnose › FTDC') throw new Error(`ftdc: ${JSON.stringify(ftdc.map((r) => r.label))}`)
  if (!searchItems('diagnose packets', { nav: NAV }).some((r) => r.id === 'packet-inspector')) throw new Error('"diagnose packets" does not find the Packets tab')
  const ex = searchItems('explain', { nav: NAV, inspectors }).find((r) => r.kind === 'inspector')
  if (!ex || ex.type !== 'explain' || !ex.hint.startsWith('Scratchboard')) throw new Error('no EXPLAIN reader inspector')
  if (!searchItems('scratchboard inspectors', { nav: NAV, inspectors }).some((r) => r.kind === 'inspector')) throw new Error('family words do not find inspectors')
  if (searchItems('', { nav: NAV, inspectors }).some((r) => r.kind === 'inspector')) throw new Error('an empty query lists inspectors')
  return 'ok'
})

check('Scratchboard paste: a clear match opens at once, an ambiguous one asks', () => {
  if (pasteConfident('{"query_block": {"select_id": 1}}')?.type !== 'explain') throw new Error('an EXPLAIN JSON did not open the reader')
  if (pasteConfident('-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----')?.type !== 'tls') throw new Error('a certificate did not open the TLS Inspector')
  if (pasteConfident('apiVersion: v1\nkind: Secret\ndata:\n  tls.crt: QUJD\n')) throw new Error('a TLS Secret fits two cards and should ask')
  if (pasteConfident('just some words')) throw new Error('plain text should ask')
  return 'ok'
})

check('Settings: Preferences and Administration, each in named sections', () => {
  const html = renderToString(<SettingsCtx.Provider value={{ settings: {}, save: noop, system: {}, saveSystem: noop, loaded: true }}><SettingsPage /></SettingsCtx.Provider>)
  if (!html.includes('>Preferences<') || !html.includes('>Administration<')) throw new Error('tabs')
  if (html.includes('>Access &amp; security<') && !html.includes('>Appearance<')) throw new Error('opened on Administration')
  if (!html.includes('>Appearance<') || !html.includes('>Workspace<') || !html.includes('>Theme<')) throw new Error('Preferences lacks its sections')
  return html
})

check('terminal: follows the theme by default, "Always dark" keeps it dark, and every colour reads', () => {
  if (terminalIsDark('light', 'follow') || terminalIsDark('light', undefined)) throw new Error('a light theme draws a dark terminal')
  if (!terminalIsDark('dark', 'follow') || !terminalIsDark('light', 'dark')) throw new Error('dark or Always dark draws a light terminal')
  if (xtermOptions(false).theme !== XTERM_LIGHT || xtermOptions(false).minimumContrastRatio < 4.5) throw new Error('light options')
  if (xtermOptions(true).theme !== XTERM_DARK) throw new Error('dark options')
  const NAMES = ['red', 'green', 'yellow', 'blue', 'magenta', 'cyan']
  // The light set: every colour a program writes text in, white and black included, at 4.5:1;
  // bright white (the faintest) at 4.5 too, since on white it is still text.
  for (const k of ['foreground', 'black', 'white', 'brightBlack', 'brightWhite', ...NAMES, ...NAMES.map((n) => `bright${n[0].toUpperCase()}${n.slice(1)}`)]) {
    const c = termContrast(XTERM_LIGHT[k], XTERM_LIGHT.background)
    if (c < 4.5) throw new Error(`light ${k} ${c.toFixed(2)}:1`)
  }
  // The dark set: black is a background colour there; bright black (dim text) at 3:1.
  for (const k of ['foreground', 'white', 'brightWhite', ...NAMES]) {
    const c = termContrast(XTERM_DARK[k], XTERM_DARK.background)
    if (c < 4.5) throw new Error(`dark ${k} ${c.toFixed(2)}:1`)
  }
  if (termContrast(XTERM_DARK.brightBlack, XTERM_DARK.background) < 3) throw new Error('dark bright black')
  const html = renderToString(<SettingsCtx.Provider value={{ settings: { terminalTheme: 'dark' }, save: noop, system: {}, saveSystem: noop, loaded: true }}><SettingsPage /></SettingsCtx.Provider>)
  if (!html.includes('>Terminal<') || !html.includes('Follow the theme') || !html.includes('Always dark')) throw new Error('no Terminal setting')
  if (!/aria-pressed="true"[^>]*>(?:(?!<button).)*Always dark/s.test(html)) throw new Error('Always dark is not shown chosen')
  return html
})

check('?target=: an address names the node a tool is on, and the page still routes', () => {
  const h = '#diagnose/logs?target=6/pxc-mwzoadml-3'
  if (hashPage(h) !== 'log-summary') throw new Error(`page ${hashPage(h)}`)
  const t = hashTarget(h)
  if (t?.stackId !== 6 || t?.nodeId !== 'pxc-mwzoadml-3') throw new Error(JSON.stringify(t))
  if (withTarget('diagnose/packets', { stackId: 6, nodeId: 'a b/c' }) !== '#diagnose/packets?target=6/a%20b%2Fc') throw new Error(withTarget('diagnose/packets', { stackId: 6, nodeId: 'a b/c' }))
  if (hashTarget(withTarget('diagnose/packets', { stackId: 6, nodeId: 'a b/c' }))?.nodeId !== 'a b/c') throw new Error('an odd node id did not survive')
  if (hashTarget('#diagnose/logs') || hashTarget('#diagnose/logs?target=x/y') || hashTarget('#diagnose/logs?target=6')) throw new Error('a target where there is none')
  if (hashSection('#stacks/6/n1?target=6/n1') !== '6/n1') throw new Error('the query leaked into the section')
  if (!isCanonicalHash('log-summary', h)) throw new Error('an address with a target was taken for an old spelling')
  if (withTarget('#benchmark', null) !== '#benchmark') throw new Error('no target, still a query')
  return 'ok'
})

check('proxies are targets of their own: listed as proxies, and never the shared node', () => {
  const p = pickerNodeTarget({ stackId: 6, stackName: 'sample', nodeId: 'proxy:6~hap~haproxy-1~read', label: 'haproxy-01 · read port', engine: 'mysql', type: 'haproxy-read', via: 'HAProxy → PXC', readOnly: true })
  if (p.kind !== 'proxy' || p.hint !== 'HAProxy → PXC · read only') throw new Error(JSON.stringify(p))
  if (pickerNodeTarget({ stackId: 6, nodeId: 'pxc-1', label: 'pxc01', engine: 'mysql', type: 'pxc' }).kind !== 'node') throw new Error('a node read as a proxy')
  const kinds = ['haproxy-write', 'proxysql', 'pgbouncer', 'router-rw', 'psmrs', 'valkeycluster', 'pxc', 'k8s-pxc'].map((kind) => connKind({ kind })).join()
  if (kinds !== 'proxy,proxy,proxy,proxy,cluster,cluster,node,node') throw new Error(kinds)
  const html = renderToString(<TargetPicker multiple value={['a', 'b']} onChange={noop} label="Nodes" targets={[
    { key: 'a', stackId: 1, stackName: 'lab', kind: 'node', node: { id: 'n1', label: 'pxc01' } },
    { key: 'b', stackId: 1, stackName: 'lab', kind: 'node', node: { id: 'n2', label: 'pxc02' } }]} />).replace(/<!-- -->/g, '')
  if (!html.includes('Nodes: lab › pxc01, pxc02')) throw new Error(html.slice(0, 400))
  return 'ok'
})

check('shell: coming back to a page lands where it was left, and a second pane opens beside the app', () => {
  // The rail used to go to #stacks, which is the list: a stack left open was closed by coming
  // back to it. The address a page was left at is where coming back lands.
  if (returnAddress('stack-designer', '#stacks/6') !== '#stacks/6') throw new Error(returnAddress('stack-designer', '#stacks/6'))
  // …without the node it named: naming it again would select and centre it again.
  if (returnAddress('stack-designer', '#stacks/6/pxc-1') !== '#stacks/6') throw new Error('coming back to a stack picks its node again')
  if (returnAddress('stack-designer', '#stacks') !== '#stacks') throw new Error('the list was left, so the list is where it lands')
  if (returnAddress('log-summary', '#diagnose/logs?target=6/pxc-1') !== '#diagnose/logs') throw new Error('coming back to a tool names its old node again')
  if (returnAddress('settings', '#settings/administration') !== '#settings/administration') throw new Error('a page\'s section is lost')
  if (returnAddress('settings', '#stacks/6') !== '') throw new Error('another page\'s address was kept for this one')

  // The second pane is this app again, marked as the pane, on the address it was given: the
  // same stack as the app beside it, if that is what was on screen.
  if (!/\?pane=1#stacks\/6$/.test(paneSrc('#stacks/6'))) throw new Error(paneSrc('#stacks/6'))
  if (!/\?pane=1#diagnose\/k8s-dump$/.test(paneSrc('diagnose/k8s-dump'))) throw new Error(paneSrc('diagnose/k8s-dump'))
  if (!/\?pane=1$/.test(paneSrc(''))) throw new Error(paneSrc(''))
  if (EMBEDDED) throw new Error('an app that is not in a frame says it is the pane')
  if (clampRatio(5) !== 25 || clampRatio(95) !== 75 || clampRatio('x') !== 50) throw new Error('a pane can be dragged to nothing')

  // ⌘K offers the split where it can be had, and not in the pane itself.
  const cmds = (o) => paletteCommands(o).map((c) => c.id)
  if (cmds({}).some((id) => id.startsWith('split.'))) throw new Error('the pane, or a guest, is offered a split')
  if (!cmds({ split: 'off' }).includes('split.open') || cmds({ split: 'off' }).includes('split.close')) throw new Error('⌘K does not offer the split')
  if (!cmds({ split: 'on' }).includes('split.close') || cmds({ split: 'on' }).includes('split.open')) throw new Error('⌘K with the pane open')
  return 'left address kept, pane address, commands'
})

check('⌘K commands: the open stack\'s own first, found by what they do, and none that cannot apply', () => {
  const on = paletteCommands({ stack: { id: 4, name: 'lab' }, theme: 'dark', canShare: true, canRefresh: true, whatsNew: true })
  const ids = on.map((c) => c.id)
  for (const id of ['stack.deploy', 'stack.validate', 'stack.add', 'stack.passwords', 'stack.destroy', 'new-stack', 'theme.light', 'theme.system', 'refresh', 'share', 'shortcuts', 'whats-new']) {
    if (!ids.includes(id)) throw new Error(`no ${id} command`)
  }
  if (ids.includes('theme.dark')) throw new Error('the theme in use is offered as a change')
  if (!/…$/.test(on.find((c) => c.id === 'stack.destroy').label)) throw new Error('Destroy does not say it asks first')
  const off = paletteCommands({ theme: 'light' }).map((c) => c.id)
  if (off.some((id) => id.startsWith('stack.')) || off.includes('share') || off.includes('refresh') || off.includes('whats-new')) throw new Error(`commands with nothing to act on: ${off}`)
  // Nothing typed: what is about the screen, then the pages. Typed: commands first, by any word.
  const empty = searchItems('', { nav: NAV, commands: on })
  const firstPage = empty.findIndex((r) => r.kind === 'page')
  const hereIds = on.filter((c) => c.here).map((c) => c.id).join()
  if (empty.slice(0, firstPage).map((r) => r.id).join() !== hereIds || empty.slice(firstPage).some((r) => r.kind !== 'page')) throw new Error('an empty query does not list the commands about this screen, then the pages')
  if (searchItems('tear down', { nav: NAV, commands: on })[0]?.id !== 'stack.destroy') throw new Error('"tear down" does not find Destroy')
  if (searchItems('deploy', { nav: NAV, commands: on })[0]?.kind !== 'command') throw new Error('a command is not listed before pages')
  return on.map((c) => c.label).join(' · ')
})

check('canvas lanes: a lane taller than a window wraps into a second column', () => {
  const tall = [{ key: 'a', h: 420 }, { key: 'b', h: 420 }]
  if (laneColumns(tall).length !== 2) throw new Error('two tall clusters stay in one column')
  const short = [1, 2, 3, 4].map((i) => ({ key: `n${i}`, h: 56 }))
  if (laneColumns(short).length !== 1) throw new Error('four small nodes wrap')
  if (laneColumns([...short, { key: 'n5', h: 56 }]).map((c) => c.length).join() !== '4,1') throw new Error('a fifth node does not start a column')
  // One unit taller than the limit still stands alone in its column rather than in none.
  if (laneColumns([{ key: 'x', h: LANE_MAX_H + 200 }, { key: 'y', h: 56 }]).map((c) => c.length).join() !== '1,1') throw new Error('an oversize unit is not a column of its own')
  const u = (key, o = {}) => ({ key, lane: 'data', x: 0, y: 0, w: 380, h: 420, ...o })
  const { pos } = layoutLanes([u('a'), u('b', { y: 500 })])
  if (pos.a.y !== pos.b.y || pos.b.x <= pos.a.x) throw new Error('two tall clusters are not side by side')
  return 'ok'
})

check('bell: a deploy\'s result takes the place of its "started" entry', () => {
  const started = { id: 1, type: 'stack.deploying', stackId: 4, readAt: null }
  const other = { id: 2, type: 'stack.deploying', stackId: 9, readAt: null }
  const old = { id: 3, type: 'stack.deployed', stackId: 4, readAt: '2026-01-01T00:00:00Z' }
  const done = { id: 5, type: 'stack.deployed', stackId: 4, replaces: 'stack.deploying' }
  const r = withNotification([started, other, old], done)
  if (r.items.map((x) => x.id).join() !== '5,2,3') throw new Error(`items ${r.items.map((x) => x.id)}`)
  if (r.unread !== 0) throw new Error(`one unread replaced by one unread is no change, got ${r.unread}`)
  const plain = withNotification([started], { id: 6, type: 'share.started' })
  if (plain.items.length !== 2 || plain.unread !== 1) throw new Error('a plain notification is not just added')
  const read = withNotification([{ ...started, readAt: '2026-01-01T00:00:00Z' }], done)
  if (read.unread !== 1) throw new Error('replacing a read entry does not count the new one')
  if (withNotification(Array.from({ length: 60 }, (_, i) => ({ id: 100 + i, type: 'x' })), done).items.length !== 50) throw new Error('the list is not capped')
  return 'ok'
})

check('passwords: what a search lists, the copied text, the terminal command', () => {
  const plain = listGroups(passwordGroups)
  if (plain[0].rows.length !== 2 || plain[0].more.map((a) => a.user).join() !== 'monitor,repl') throw new Error('internal accounts are not folded')
  const names = (q) => listGroups(passwordGroups, q).flatMap((g) => g.rows.map((a) => `${g.name}/${a.user}`)).join()
  if (names('REPLICATION') !== 'pxc-cluster-01/repl') throw new Error(`by use: ${names('REPLICATION')}`)
  if (names('pxc-02 app') !== 'pxc-cluster-01/app') throw new Error(`by a member and an account: ${names('pxc-02 app')}`)
  if (names('pmm') !== 'pmm-01/admin') throw new Error(`by kind: ${names('pmm')}`)
  if (names('sample-app')) throw new Error('a search looks in the passwords')
  if (listGroups(passwordGroups, 'zzz').some((g) => g.state !== 'cluster')) throw new Error('a group without a match is listed')
  const text = accountsText('orders-lab', plain)
  for (const want of ['orders-lab\n\npxc-cluster-01 (PXC · 3 nodes)', '  repl     sample-repl-16  replication', 'k3d-00 (Kubernetes · 3 nodes)\n  not read']) if (!text.includes(want)) throw new Error(`the copied text lacks ${want}:\n${text}`)
  if (text.includes('valkey-01')) throw new Error('a node with no accounts is in the copied text')
  const masked = accountsText('lab', listGroups([{ ...passwordGroups[1], accounts: [{ ...passwordGroups[1].accounts[0], password: SECRET_MASK }] }]))
  if (masked.includes('•') || !masked.includes('hidden by the host')) throw new Error('the mask is copied as if it were a password')
  const part = accountsText('lab', listGroups(everestGroups))
  if (!part.includes('OpenEverest)\n  not read\n  admin  sample-everest-29')) throw new Error(`a group read in part:\n${part}`)
  if (linkHere('https://localhost:8443/', 'lab.example.net') !== 'https://lab.example.net:8443/' || linkHere('http://localhost.example.net/', 'x') !== 'http://localhost.example.net/') throw new Error('linkHere')
  if (cliCommand('orders-lab') !== 'dbcanvas passwords orders-lab' || cliCommand("a b's") !== "dbcanvas passwords 'a b'\\''s'" || cliCommand('$x') !== "dbcanvas passwords '$x'") throw new Error('quoting')
  return text
})

// A browser allows six connections to one address: a stream in every tab would use them all up.
try {
  const name = 'bell: the tabs of one browser share one stream, and the next tab takes over'
  const streams = []
  let open = 0, queue = Promise.resolve()
  class EventSource { constructor() { open++; streams.push(this) } close() { open-- } }
  const locks = { request: (_, { signal }, fn) => { const p = queue.then(() => { if (signal.aborted) throw new Error('aborted'); return fn() }); queue = p.catch(() => {}); return p } }
  const env = { EventSource, BroadcastChannel, AbortController, navigator: { locks } }
  const nap = () => new Promise((r) => setTimeout(r, 30))
  const got = [[], [], []]
  const stop = got.map((g) => followNotifications((d) => g.push(d), env))
  await nap(); streams[0].onmessage({ data: 'a' }); await nap()
  const first = open
  stop[0](); await nap(); streams[1].onmessage({ data: 'b' }); await nap()
  const second = open
  stop[1](); stop[2](); await nap()
  if (first !== 1 || second !== 1 || open !== 0 || got.map((g) => g.join('')).join() !== 'a,ab,ab') throw new Error(`${first} ${second} ${open} open, got ${JSON.stringify(got)}`)
  console.log(`  ok    ${name}`)
} catch (err) {
  failures++
  console.log(`  FAIL  bell: one stream for the tabs of a browser\n        ${err.message}`)
}

// The Database Explorer's own checks and those of single pages, a file per part: `checks` is
// [name, fn], fn throws.
for (const [file, mod] of Object.entries(import.meta.glob(['./dbx-*.jsx', './page-*.jsx'], { eager: true }))) {
  for (const [name, fn] of mod.checks) {
    try {
      await fn()
      console.log(`  ok    ${file.replace(/^\.\/[a-z]+-|\.jsx$/g, '')}: ${name}`)
    } catch (err) {
      failures++
      console.log(`  FAIL  ${file.replace(/^\.\/[a-z]+-|\.jsx$/g, '')}: ${name}\n        ${err.message}`)
    }
  }
}

if (failures > 0) {
  console.error(`\n${failures} render failure(s)`)
  process.exit(1)
}
console.log('\nall render checks passed')
