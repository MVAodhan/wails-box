import React from 'react'
import ReactDOM from 'react-dom/client'
import SettingsView from './SettingsView'

// Mount file for the settings window (loaded by settings.html). Named
// main-settings rather than settings to avoid a case-only collision with a
// stale editor buffer on case-insensitive filesystems.
ReactDOM.createRoot(document.getElementById('root') as HTMLElement).render(
  <React.StrictMode>
    <SettingsView />
  </React.StrictMode>,
)
