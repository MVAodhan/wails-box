import { useState, useEffect, useRef } from 'react'
import { WML } from "@wailsio/runtime";
import { SandboxService } from "../bindings/changeme";

// Mirrors the Go `Sandbox` struct (unix milliseconds for createdAt).
interface SandboxCard {
  id: string;
  name: string;
  createdAt: number;
  status?: string;
}

// Mirrors the Go `Snapshot` struct.
interface SnapshotCard {
  id: string;
  snapshotId: string;
  boxId: string;
  name: string;
  status: string;
  sizeBytes: number;
  createdAt: number;
  sourceName: string;
}

// Mirrors the Go `PublicURL` struct.
interface PublicURLCard {
  port: number;
  url: string;
  basicAuth?: boolean;
  bearer?: boolean;
  createdAt?: number;
}

type Tab = 'sandboxes' | 'snapshots';

const formatDate = (ts: number) =>
  new Date(ts).toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });

const formatSize = (bytes: number) => {
  if (!bytes) return '';
  const mb = bytes / 1048576;
  return mb >= 1 ? `${mb.toFixed(1)} MB` : `${Math.max(1, Math.round(bytes / 1024))} KB`;
};

function App() {
  const [tab, setTab] = useState<Tab>('sandboxes');
  const [cards, setCards] = useState<SandboxCard[]>([]);
  const [snaps, setSnaps] = useState<SnapshotCard[]>([]);
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);

  // Inline forms: which sandbox is showing its "name a snapshot" input, and
  // which snapshot is showing its "name the new box" input.
  const [snapFormFor, setSnapFormFor] = useState<string | null>(null);
  const [snapName, setSnapName] = useState('');
  const [restoreFormFor, setRestoreFormFor] = useState<string | null>(null);
  const [restoreName, setRestoreName] = useState('');

  // Public-URL dialog: which card it's open for, the live URL list, and the
  // port being exposed.
  const [urlBoxFor, setUrlBoxFor] = useState<SandboxCard | null>(null);
  const [urls, setUrls] = useState<PublicURLCard[]>([]);
  const [port, setPort] = useState('');

  const nameInputRef = useRef<HTMLInputElement | null>(null);
  const createDialogRef = useRef<HTMLDialogElement | null>(null);
  const urlDialogRef = useRef<HTMLDialogElement | null>(null);
  const toastRef = useRef<HTMLDivElement | null>(null);
  const resultRef = useRef<HTMLSpanElement | null>(null);
  const toastTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // Pop the toast with the given message, then auto-dismiss it.
  const showToast = (message: string) => {
    if (resultRef.current) {
      resultRef.current.innerText = message;
    }
    if (toastRef.current) {
      toastRef.current.classList.add('is-visible');
    }
    clearTimeout(toastTimer.current);
    toastTimer.current = setTimeout(() => {
      if (toastRef.current) {
        toastRef.current.classList.remove('is-visible');
      }
    }, 4000);
  };

  const openCreateDialog = () => {
    createDialogRef.current?.showModal();
  };

  const createCard = () => {
    const trimmed = name.trim();
    if (!trimmed) {
      nameInputRef.current?.focus();
      return;
    }
    setBusy(true);
    SandboxService.Create(trimmed)
      .then((created) => {
        setCards([created, ...cards]);
        setName('');
        createDialogRef.current?.close();
        showToast(`Created "${trimmed}"`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not create sandbox');
      })
      .finally(() => setBusy(false));
  };

  const deleteCard = (card: SandboxCard) => {
    setBusy(true);
    SandboxService.Delete(card.id)
      .then(() => {
        setCards(cards.filter((c) => c.id !== card.id));
        showToast(`Deleted "${card.name}"`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not delete sandbox');
      })
      .finally(() => setBusy(false));
  };

  const createSnapshot = (card: SandboxCard) => {
    const trimmed = snapName.trim();
    if (!trimmed) return;
    setBusy(true);
    SandboxService.CreateSnapshot(card.id, trimmed)
      .then((snap) => {
        // Update the tab badge immediately instead of waiting for the next
        // snapshots-tab refetch.
        setSnaps([snap, ...snaps]);
        setSnapName('');
        setSnapFormFor(null);
        showToast(`Snapshot "${trimmed}" created`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not create snapshot');
      })
      .finally(() => setBusy(false));
  };

  const deleteSnapshot = (snap: SnapshotCard) => {
    setBusy(true);
    SandboxService.DeleteSnapshot(snap.id)
      .then(() => {
        setSnaps(snaps.filter((s) => s.id !== snap.id));
        showToast(`Deleted snapshot "${snap.name}"`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not delete snapshot');
      })
      .finally(() => setBusy(false));
  };

  const createFromSnapshot = (snap: SnapshotCard) => {
    const trimmed = restoreName.trim();
    if (!trimmed) return;
    setBusy(true);
    SandboxService.CreateFromSnapshot(snap.id, trimmed)
      .then((created) => {
        setCards([created, ...cards]);
        setRestoreName('');
        setRestoreFormFor(null);
        setTab('sandboxes');
        showToast(`Created "${trimmed}"`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not create sandbox');
      })
      .finally(() => setBusy(false));
  };

  const openUrlDialog = (card: SandboxCard) => {
    setUrlBoxFor(card);
    setUrls([]);
    setPort('');
    urlDialogRef.current?.showModal();
    SandboxService.ListPublicURLs(card.id).then((rows) => setUrls(rows ?? [])).catch(console.error);
  };

  const createPublicURL = () => {
    if (!urlBoxFor) return;
    const parsed = Number(port);
    if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) {
      showToast('Port must be a number between 1 and 65535');
      return;
    }
    setBusy(true);
    SandboxService.CreatePublicURL(urlBoxFor.id, parsed)
      .then((u) => {
        setPort('');
        showToast(`URL ready: ${u.url}`);
        return SandboxService.ListPublicURLs(urlBoxFor.id).then((rows) => setUrls(rows ?? []));
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not create URL');
      })
      .finally(() => setBusy(false));
  };

  const deletePublicURL = (target: PublicURLCard) => {
    if (!urlBoxFor) return;
    setBusy(true);
    SandboxService.DeletePublicURL(urlBoxFor.id, target.port)
      .then(() => {
        setUrls(urls.filter((u) => u.port !== target.port));
        showToast(`Removed URL for port ${target.port}`);
      })
      .catch((err) => {
        console.error(err);
        showToast('Could not remove URL');
      })
      .finally(() => setBusy(false));
  };

  const copyText = (text: string) => {
    navigator.clipboard?.writeText(text)
      .then(() => showToast('Copied to clipboard'))
      .catch(() => showToast(text));
  };

  // Copies the sandbox's terminal SSH command (the backend writes it to the
  // clipboard) and shows what was copied.
  const copySSHCommand = (card: SandboxCard) => {
    SandboxService.CopySSHCommand(card.id)
      .then((command) => showToast(command))
      .catch((err) => {
        console.error(err);
        showToast('Could not copy SSH command');
      });
  };

  // Copies the Box API key — the SSH password. The backend writes it to the
  // clipboard directly, so the key never passes through the frontend.
  const copySSHPassword = () => {
    SandboxService.CopySSHPassword()
      .then(() => showToast('API key copied — paste it as the SSH password'))
      .catch((err) => {
        console.error(err);
        showToast('Could not copy API key');
      });
  };

  useEffect(() => {
    // Load the existing sandboxes from the Go/SQLite backend. An empty table
    // comes back as null (Go nil slice), so normalise it to an empty array.
    SandboxService.List().then((rows) => setCards(rows ?? [])).catch(console.error);
    // Reload WML so it picks up the wml tags
    WML.Reload();
  }, []);

  // The active tab's list is refetched whenever it opens, so cloud changes
  // (e.g. boxes created in the Upstash console) show up without a restart.
  useEffect(() => {
    if (tab === 'snapshots') {
      SandboxService.ListSnapshots().then((rows) => setSnaps(rows ?? [])).catch(console.error);
    } else {
      SandboxService.List().then((rows) => setCards(rows ?? [])).catch(console.error);
    }
  }, [tab]);

  // While the sandboxes tab is open, keep box statuses fresh: provisioning
  // finishes server-side after the card appears, and the reconcile in List
  // picks up the new status (and prunes boxes deleted elsewhere).
  useEffect(() => {
    if (tab !== 'sandboxes') return;
    const timer = setInterval(() => {
      SandboxService.List().then((rows) => setCards(rows ?? [])).catch(console.error);
    }, 15000);
    return () => clearInterval(timer);
  }, [tab]);

  return (
    <>
      <main className="page">
        <div className="content-header">
          <nav className="tabs" role="tablist" aria-label="Sections">
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'sandboxes'}
              className={tab === 'sandboxes' ? 'tab is-active' : 'tab'}
              onClick={() => setTab('sandboxes')}
            >
              Sandboxes <span className="count">{cards.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'snapshots'}
              className={tab === 'snapshots' ? 'tab is-active' : 'tab'}
              onClick={() => setTab('snapshots')}
            >
              Snapshots <span className="count">{snaps.length}</span>
            </button>
          </nav>
          <button type="button" className="btn" aria-label="Create sandbox" onClick={openCreateDialog}>Create
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><line x1="12" y1="5" x2="12" y2="19" /><line x1="5" y1="12" x2="19" y2="12" /></svg>
          </button>
        </div>

        <div className="container">
          <div className="content">

            {tab === 'sandboxes' ? (
              <section className="cards" aria-label="Your sandboxes">
                <h2 className="section-label">
                  Your sandboxes
                  <span className="count">{cards.length}</span>
                </h2>

                {cards.length === 0 ? (
                  <div className="empty-state">
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" /><path d="m3.3 7 8.7 5 8.7-5" /><path d="M12 22V12" /></svg>
                    <p>No sandboxes yet. Click Create to start your first one.</p>
                  </div>
                ) : (
                  <ul className="cards-grid">
                    {cards.map((card) => (
                      <li key={card.id} className="card">
                        <span className="card-avatar" aria-hidden="true">{card.name.charAt(0).toUpperCase()}</span>
                        <span className="card-name" title={card.name}>{card.name}</span>
                        <span className="card-meta">Created {formatDate(card.createdAt)}{card.status ? ` · ${card.status}` : ''}</span>
                        <div className="card-actions">
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Public URLs for ${card.name}`}
                            title="Public URLs"
                            disabled={busy}
                            onClick={() => openUrlDialog(card)}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10" /><line x1="2" y1="12" x2="22" y2="12" /><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" /></svg>
                          </button>
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Snapshot ${card.name}`}
                            title="Create a snapshot"
                            disabled={busy}
                            onClick={() => {
                              setSnapFormFor(snapFormFor === card.id ? null : card.id);
                              setSnapName('');
                            }}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M23 19a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4l2-3h6l2 3h4a2 2 0 0 1 2 2z" /><circle cx="12" cy="13" r="4" /></svg>
                          </button>
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Copy SSH command for ${card.name}`}
                            title="Copy SSH command"
                            disabled={busy}
                            onClick={() => copySSHCommand(card)}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><polyline points="4 17 10 11 4 5" /><line x1="12" y1="19" x2="20" y2="19" /></svg>
                          </button>
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Copy API key (SSH password) for ${card.name}`}
                            title="Copy API key (SSH password)"
                            disabled={busy}
                            onClick={copySSHPassword}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m21 2-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0 3 3L22 7l-3-3m-3.5 3.5L19 4" /></svg>
                          </button>
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Delete ${card.name}`}
                            disabled={busy}
                            onClick={() => deleteCard(card)}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 6h18" /><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" /><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" /><line x1="10" y1="11" x2="10" y2="17" /><line x1="14" y1="11" x2="14" y2="17" /></svg>
                          </button>
                        </div>
                        {snapFormFor === card.id && (
                          <form
                            className="card-inline-form"
                            onSubmit={(e) => {
                              e.preventDefault();
                              createSnapshot(card);
                            }}
                          >
                            <input
                              className="inline-input"
                              type="text"
                              value={snapName}
                              onChange={(e) => setSnapName(e.target.value)}
                              placeholder="Snapshot name"
                              maxLength={40}
                              autoComplete="off"
                              autoFocus
                            />
                            <button type="submit" className="btn small" disabled={!snapName.trim() || busy}>Save</button>
                          </form>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            ) : (
              <section className="cards" aria-label="Your snapshots">
                <h2 className="section-label">
                  Your snapshots
                  <span className="count">{snaps.length}</span>
                </h2>

                {snaps.length === 0 ? (
                  <div className="empty-state">
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M23 19a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4l2-3h6l2 3h4a2 2 0 0 1 2 2z" /><circle cx="12" cy="13" r="4" /></svg>
                    <p>No snapshots yet. Use the camera button on a sandbox to save its state.</p>
                  </div>
                ) : (
                  <ul className="cards-grid">
                    {snaps.map((snap) => (
                      <li key={snap.id} className="card">
                        <span className="card-avatar" aria-hidden="true">{snap.name.charAt(0).toUpperCase()}</span>
                        <span className="card-name" title={snap.name}>{snap.name}</span>
                        <span className="card-meta">
                          From {snap.sourceName || 'removed box'}
                          {formatSize(snap.sizeBytes) ? ` · ${formatSize(snap.sizeBytes)}` : ''}
                          {' · '}{formatDate(snap.createdAt)}
                          {snap.status && snap.status !== 'ready' ? ` · ${snap.status}` : ''}
                        </span>
                        <div className="card-actions">
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Create box from ${snap.name}`}
                            title="Create a box from this snapshot"
                            disabled={busy}
                            onClick={() => {
                              setRestoreFormFor(restoreFormFor === snap.id ? null : snap.id);
                              setRestoreName('');
                            }}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" /><path d="m3.3 7 8.7 5 8.7-5" /><path d="M12 22V12" /></svg>
                          </button>
                          <button
                            type="button"
                            className="card-delete"
                            aria-label={`Delete snapshot ${snap.name}`}
                            disabled={busy}
                            onClick={() => deleteSnapshot(snap)}
                          >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 6h18" /><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" /><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" /><line x1="10" y1="11" x2="10" y2="17" /><line x1="14" y1="11" x2="14" y2="17" /></svg>
                          </button>
                        </div>
                        {restoreFormFor === snap.id && (
                          <form
                            className="card-inline-form"
                            onSubmit={(e) => {
                              e.preventDefault();
                              createFromSnapshot(snap);
                            }}
                          >
                            <input
                              className="inline-input"
                              type="text"
                              value={restoreName}
                              onChange={(e) => setRestoreName(e.target.value)}
                              placeholder="New sandbox name"
                              maxLength={40}
                              autoComplete="off"
                              autoFocus
                            />
                            <button type="submit" className="btn small" disabled={!restoreName.trim() || busy}>Create</button>
                          </form>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            )}
          </div>
        </div>
      </main>

      <dialog
        ref={createDialogRef}
        className="app-dialog dialog-sm"
        aria-label="New sandbox"
        onClick={(e) => {
          // Clicking the backdrop (the dialog element itself) closes it.
          if (e.target === createDialogRef.current) createDialogRef.current?.close();
        }}
      >
        <div className="app-dialog-inner">
          <header className="app-dialog-header">
            <h3 className="app-dialog-title">New sandbox</h3>
            <button type="button" className="card-delete" aria-label="Close" onClick={() => createDialogRef.current?.close()}>
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18" /><line x1="6" y1="6" x2="18" y2="18" /></svg>
            </button>
          </header>
          <form
            className="app-dialog-content"
            onSubmit={(e) => {
              e.preventDefault();
              createCard();
            }}
          >
            <label className="field">
              <span className="field-label">Name</span>
              <div className="url-create">
                <svg className="input-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" /><path d="m3.3 7 8.7 5 8.7-5" /><path d="M12 22V12" /></svg>
                <input
                  ref={nameInputRef}
                  className="inline-input"
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Sandbox name"
                  maxLength={40}
                  autoComplete="off"
                  autoFocus
                />
              </div>
            </label>
            {/* More box configuration options (runtime, size, keep-alive, …) go here. */}
            <footer className="dialog-footer">
              <button type="button" className="btn ghost" onClick={() => createDialogRef.current?.close()}>Cancel</button>
              <button type="submit" className="btn" disabled={!name.trim() || busy}>Create</button>
            </footer>
          </form>
        </div>
      </dialog>

      <dialog
        ref={urlDialogRef}
        className="app-dialog"
        aria-label="Public URLs"
        onClose={() => setUrlBoxFor(null)}
        onClick={(e) => {
          // Clicking the backdrop (the dialog element itself) closes it.
          if (e.target === urlDialogRef.current) urlDialogRef.current?.close();
        }}
      >
        <div className="app-dialog-inner">
          <header className="app-dialog-header">
            <h3 className="app-dialog-title">Public URLs · {urlBoxFor?.name}</h3>
            <button type="button" className="card-delete" aria-label="Close" onClick={() => urlDialogRef.current?.close()}>
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18" /><line x1="6" y1="6" x2="18" y2="18" /></svg>
            </button>
          </header>
          <div className="app-dialog-content">
            {urls.length === 0 ? (
              <p className="url-empty">No public URLs yet. Expose the port your app listens on — visiting the URL wakes a paused box and waits for the app.</p>
            ) : (
              <ul className="url-list">
                {urls.map((u) => (
                  <li key={u.port} className="url-item">
                    <span className="url-port">:{u.port}</span>
                    <span className="url-link" title={u.url}>{u.url}</span>
                    {u.bearer ? <span className="url-flag">bearer</span> : null}
                    {u.basicAuth ? <span className="url-flag">basic</span> : null}
                    <button type="button" className="card-delete" aria-label={`Copy URL for port ${u.port}`} onClick={() => copyText(u.url)}>
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" /></svg>
                    </button>
                    <button type="button" className="card-delete" aria-label={`Remove URL for port ${u.port}`} disabled={busy} onClick={() => deletePublicURL(u)}>
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 6h18" /><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" /><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" /><line x1="10" y1="11" x2="10" y2="17" /><line x1="14" y1="11" x2="14" y2="17" /></svg>
                    </button>
                  </li>
                ))}
              </ul>
            )}
            <form
              className="url-create"
              onSubmit={(e) => {
                e.preventDefault();
                createPublicURL();
              }}
            >
              <input
                className="inline-input"
                type="number"
                min={1}
                max={65535}
                value={port}
                onChange={(e) => setPort(e.target.value)}
                placeholder="Port (e.g. 3000)"
                aria-label="Port"
              />
              <button type="submit" className="btn small" disabled={!port || busy}>Expose</button>
            </form>
          </div>
        </div>
      </dialog>

      <div className="toast" ref={toastRef} role="status" aria-live="polite">
        <span className="toast-label">Sandbox</span>
        <span aria-label="result" className="toast-msg" ref={resultRef}></span>
      </div>
    </>
  )
}

export default App
