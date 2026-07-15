import { useEffect, useState } from 'react'
import './portal.css'

export function Portal({ name, purpose }) {
  const [cell, setCell] = useState(null)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    fetch('/api/v1/cell', { signal: controller.signal, credentials: 'same-origin' })
      .then((response) => {
        if (!response.ok) throw new Error(`API returned ${response.status}`)
        return response.json()
      })
      .then(setCell)
      .catch((requestError) => {
        if (requestError.name !== 'AbortError') setError(requestError.message)
      })
    return () => controller.abort()
  }, [])

  return (
    <main>
      <section className="portal-card">
        <p className="eyebrow">Multi-cell platform</p>
        <h1>{name}</h1>
        <p>{purpose}</p>
        {cell && (
          <dl>
            <div><dt>Cell</dt><dd>{cell.cellId}</dd></div>
            <div><dt>Environment</dt><dd>{cell.environment}</dd></div>
            <div><dt>API</dt><dd>{cell.service}</dd></div>
          </dl>
        )}
        {!cell && !error && <p role="status">Connecting to this cell’s API…</p>}
        {error && <p className="error" role="alert">API unavailable: {error}</p>}
      </section>
    </main>
  )
}
