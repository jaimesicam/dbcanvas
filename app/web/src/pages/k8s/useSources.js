import { useCallback, useEffect, useState } from 'react'
import { k8sStateUpload } from '../../lib/stackApi.js'
import { k8sSourcesApi } from '../../lib/k8sApi.js'

// useSources: what there is to look at. targets is null until the first answer.
export default function useSources() {
  const [all, setAll] = useState({ targets: null, clusters: [], dumps: [], uploads: [], uploadedBytes: 0, uploadLimitBytes: 0 })
  const [recordings, setRecordings] = useState([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const reload = useCallback(() => Promise.all([
    k8sSourcesApi.list()
      .then((r) => { setAll({ targets: r.live || [], clusters: r.clusters || [], dumps: r.captures || [], uploads: (r.uploads || []).map((u) => ({ ...u, src: `dump:${u.id}`, name: u.note || `${u.cluster} (${u.fileName})` })), uploadedBytes: r.uploadedBytes, uploadLimitBytes: r.uploadLimitBytes }); setError('') })
      .catch((e) => { setAll((x) => ({ ...x, targets: x.targets || [] })); setError(e.message) }),
    k8sSourcesApi.recordings().then(setRecordings).catch(() => {}),
  ]), [])
  useEffect(() => { reload() }, [reload])
  // DBCanvas did not answer, as while it starts: ask again until it does.
  const away = /^(Failed to fetch|NetworkError|Load failed)/.test(error)
  useEffect(() => { if (!away) return undefined; const t = setInterval(reload, 4000); return () => clearInterval(t) }, [away, reload])
  // upload keeps an archive from this computer and answers its source, or ''.
  const upload = useCallback(async (file) => {
    if (!file) return ''
    setBusy(`Uploading ${file.name}…`)
    try {
      const r = await k8sStateUpload(file, {
        onProgress: (n, of) => setBusy(`Uploading ${file.name}: ${Math.round((n / of) * 100)}%`),
        onSent: () => setBusy('Reading the archive…'),
      })
      await reload()
      setError('')
      return r.src
    } catch (e) {
      setError(e.message)
      return ''
    } finally { setBusy('') }
  }, [reload])
  return { ...all, recordings, busy, error: away ? 'DBCanvas does not answer. Trying again.' : error, reload, upload }
}
