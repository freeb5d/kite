import { useEffect, useState } from 'react'
import { RunningApps, PickApp, PickAppFolder } from '../wailsjs/go/main/App'

// Picks which apps use the TUN. initial/onSave: { splitMode, splitApps }.
export default function SplitTunnel({ initial, t, onSave, onCancel }) {
  const [mode, setMode] = useState(initial.splitMode)
  const [apps, setApps] = useState(initial.splitApps)
  const [running, setRunning] = useState([])
  const [extra, setExtra] = useState(initial.splitApps) // stays listed when unticked
  const [query, setQuery] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    RunningApps().then((list) => setRunning(list || [])).catch(() => {})
  }, [])

  const same = (a, b) => a.toLowerCase() === b.toLowerCase()
  const has = (app) => apps.some((a) => same(a, app))
  const toggle = (app) => setApps(has(app) ? apps.filter((a) => !same(a, app)) : [...apps, app])

  async function pick(dialog) {
    setError('')
    try {
      const app = await dialog()
      if (!app) return
      if (!extra.some((a) => same(a, app))) setExtra([app, ...extra])
      if (!has(app)) setApps([...apps, app])
    } catch (err) {
      setError(String(err?.message || err))
    }
  }

  const list = [...extra, ...running.filter((a) => !extra.some((x) => same(x, a)))].filter((a) =>
    a.toLowerCase().includes(query.trim().toLowerCase()),
  )
  const modes = [
    ['', t('splitOff')],
    ['include', t('splitInclude')],
    ['exclude', t('splitExclude')],
  ]
  const button = 'text-xs px-3 py-1.5 rounded-md'

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50" onClick={onCancel}>
      <div
        className="w-full max-w-md max-h-[85vh] flex flex-col gap-3 rounded-xl bg-[var(--bg-panel)] border border-[var(--border)] p-5"
        onClick={(e) => e.stopPropagation()}
      >
        <h2 className="text-sm font-semibold">{t('splitTunnel')}</h2>
        <div className="space-y-1.5">
          {modes.map(([value, label]) => (
            <label key={value} className="flex items-center gap-2 text-xs cursor-pointer">
              <input type="radio" name="split-mode" checked={mode === value} onChange={() => setMode(value)} className="accent-[var(--accent)]" />
              <span dir="auto">{label}</span>
            </label>
          ))}
        </div>
        {mode !== '' && (
          <>
            <div className="flex gap-2">
              <input
                className="min-w-0 flex-1 rounded-lg bg-[var(--bg-elevated)] border border-[var(--border)] px-3 py-1.5 text-xs focus:outline-none focus:border-[var(--accent)]"
                placeholder={t('searchApps')}
                aria-label={t('searchApps')}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              <button className={`${button} border border-[var(--border)] hover:bg-[var(--bg-hover)]`} onClick={() => pick(PickApp)}>
                {t('addExe')}
              </button>
              <button className={`${button} border border-[var(--border)] hover:bg-[var(--bg-hover)]`} onClick={() => pick(PickAppFolder)}>
                {t('addFolder')}
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto rounded-lg border border-[var(--border)] p-1">
              {list.map((app) => (
                <label key={app.toLowerCase()} className="flex items-center gap-2 rounded px-2 py-1.5 text-xs cursor-pointer hover:bg-[var(--bg-hover)]">
                  <input type="checkbox" checked={has(app)} onChange={() => toggle(app)} className="w-3.5 h-3.5 shrink-0 accent-[var(--accent)]" />
                  <span dir="ltr" className="truncate" title={app}>{app}</span>
                </label>
              ))}
              {list.length === 0 && <div className="p-3 text-center text-xs text-[var(--text-faint)]">{t('noMatches')}</div>}
            </div>
          </>
        )}
        {error && <div className="text-xs text-[var(--danger)] break-words">{error}</div>}
        <div className="flex justify-end gap-2">
          <button className={`${button} hover:bg-[var(--bg-hover)]`} onClick={onCancel}>{t('cancel')}</button>
          <button
            className={`${button} bg-[var(--accent)] hover:bg-[var(--accent-hover)] text-[var(--accent-text)] disabled:opacity-40`}
            disabled={mode !== '' && apps.length === 0}
            onClick={() => onSave({ splitMode: mode, splitApps: apps })}
          >
            {t('save')}
          </button>
        </div>
      </div>
    </div>
  )
}
