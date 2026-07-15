import React from 'react'
import ReactDOM from 'react-dom/client'
import { Portal } from './Portal.jsx'

export function renderPortal(configuration) {
  ReactDOM.createRoot(document.getElementById('root')).render(
    <React.StrictMode><Portal {...configuration} /></React.StrictMode>,
  )
}
