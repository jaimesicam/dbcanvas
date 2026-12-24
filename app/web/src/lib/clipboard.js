// copyText writes to the clipboard, returning whether it landed. The async
// Clipboard API needs a secure context, and DBCanvas is routinely reached over
// plain http on a lab host's LAN address — so fall back to the old
// select-a-textarea trick there rather than failing.
export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch { /* fall through */ }
  const had = document.activeElement
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    // The text can be a password: it stays out of a mirrored session (session/Mirror.jsx).
    ta.setAttribute('data-mirror-private', '')
    ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    had?.focus?.({ preventScroll: true })
    return ok
  } catch {
    return false
  }
}
