import { Suspense, lazy } from 'react'
import { Guard, Waiting } from './bits.jsx'

// parts.jsx: the parts of the page, each brought when it is first shown.

const brought = (load) => {
  const C = lazy(load)
  // wait: what stands there until the part has come. Nothing for a button or a strip.
  return function Part({ wait = <Waiting>Opening…</Waiting>, ...props }) { return <Guard><Suspense fallback={wait}><C {...props} /></Suspense></Guard> }
}

export const TimelineTab = brought(() => import('./TimelineTab.jsx'))
export const ObjectsTab = brought(() => import('./ObjectsTab.jsx'))
export const DatabaseTab = brought(() => import('./DatabaseTab.jsx'))
export const OperatorTab = brought(() => import('./OperatorTab.jsx'))
export const BackupsTab = brought(() => import('./BackupsTab.jsx'))
export const SecurityTab = brought(() => import('./SecurityTab.jsx'))
export const ConfigTab = brought(() => import('./ConfigTab.jsx'))
export const FilesTab = brought(() => import('./FilesTab.jsx'))
export const Drawer = brought(() => import('./Drawer.jsx'))
export const Search = brought(() => import('./Search.jsx'))
export const CompareView = brought(() => import('./CompareView.jsx'))
export const SeriesStrip = brought(() => import('./SeriesStrip.jsx'))
export const CopyDialog = brought(() => import('./CopyDialog.jsx'))
export const StillTrue = brought(() => import('./StillTrue.jsx'))
export const CapturePanel = brought(() => import('./CapturePanel.jsx'))
export const CaptureList = brought(() => import('./CaptureList.jsx'))
export const CaptureWhen = brought(() => import('./CaptureWhen.jsx'))
export const TakeAway = brought(() => import('./TakeAway.jsx'))
export const NodesBoard = brought(() => import('./NodesBoard.jsx'))

export const TAB_PARTS = { timeline: TimelineTab, objects: ObjectsTab, database: DatabaseTab, operator: OperatorTab, backups: BackupsTab, security: SecurityTab, config: ConfigTab, files: FilesTab }
