import { useEffect, useState } from 'react'
import { SandboxService } from '../bindings/changeme'

// SettingsView is the settings window's page: the Zed connection-sync
// toggle. It is named SettingsView because macOS filesystems are
// case-insensitive — Settings.tsx would collide with the settings window's
// mount file.
export default function SettingsView() {
  const [zedSync, setZedSync] = useState<boolean | null>(null);

  useEffect(() => {
    SandboxService.IsZedSyncEnabled().then(setZedSync).catch(console.error);
  }, []);

  // Optimistic toggle: flip immediately, roll back if the store fails.
  const toggleZedSync = () => {
    if (zedSync === null) return;
    const next = !zedSync;
    setZedSync(next);
    SandboxService.SetZedSync(next).catch((err) => {
      console.error(err);
      setZedSync(!next);
    });
  };

  return (
    <main className="page">
      <div className="container">
        <div className="content">
          <h2 className="section-label">Settings</h2>

          <section className="settings-group">
            <h3 className="field-label">Zed</h3>
            <div className="settings-row">
              <div className="settings-row-text">
                <span className="settings-row-title">Connection sync</span>
                <span className="settings-row-hint">
                  Register new boxes as SSH connections in Zed, and remove them when the box is
                  deleted. Turning this off leaves existing entries untouched.
                </span>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={zedSync === true}
                aria-label="Zed connection sync"
                className={zedSync ? 'switch is-on' : 'switch'}
                disabled={zedSync === null}
                onClick={toggleZedSync}
              >
                <span className="switch-knob" />
              </button>
            </div>
          </section>
        </div>
      </div>
    </main>
  )
}
