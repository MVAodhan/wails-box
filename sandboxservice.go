package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	// CGo-based SQLite driver wrapping the native C library. Registered as
	// "sqlite3" via database/sql. Requires a C compiler at build time (clang
	// via Xcode CLT on macOS), which Wails already needs.
	_ "github.com/mattn/go-sqlite3"
)

// Sandbox is a single card on the home page: one cloud box plus its local
// bookkeeping. Timestamps are Unix milliseconds so they serialize cleanly to
// the frontend as plain numbers.
type Sandbox struct {
	ID        string `json:"id"`
	BoxID     string `json:"boxId"` // Upstash box id
	Name      string `json:"name"`
	Runtime   string `json:"runtime"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
}

// Snapshot is a named point-in-time capture of a box's state. Rows live in the
// local database because snapshots outlive their source box, but the API can
// only list snapshots per-box — without the local record they'd become
// unreachable once the box is deleted.
type Snapshot struct {
	ID         string `json:"id"`
	SnapshotID string `json:"snapshotId"` // Upstash snapshot id
	BoxID      string `json:"boxId"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	SizeBytes  int64  `json:"sizeBytes"`
	CreatedAt  int64  `json:"createdAt"`
	SourceName string `json:"sourceName"` // name of the source sandbox, if it still exists
}

// PublicURL is a port exposed on a box, reachable from any browser. URLs are
// fetched live from the API rather than stored: they only exist while the box
// does, so a local table would only risk going stale.
type PublicURL struct {
	Port      int    `json:"port"`
	URL       string `json:"url"`
	BasicAuth bool   `json:"basicAuth"`
	Bearer    bool   `json:"bearer"`
	CreatedAt int64  `json:"createdAt"` // unix milliseconds; 0 when unknown
}

// SandboxService persists sandbox cards and snapshot records in a local SQLite
// database and drives the matching Upstash resources via BoxClient. It is
// registered as a Wails service in main.go, which exposes its exported methods
// to the frontend as bindings.
type SandboxService struct {
	db              *sql.DB
	boxClient       *BoxClient
	zedSettingsPath string
	dataDir         string // ~/.box_create; holds the ssh helper scripts
}

// NewSandboxService opens (or creates) the database in a .box_create folder in
// the user's home directory (e.g. ~/.box_create/sandboxes.db), ensures the
// schemas exist, and wires up the cloud client.
func NewSandboxService() (*SandboxService, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir: %w", err)
	}
	dir := filepath.Join(homeDir, ".box_create")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	// SQLite allows a single writer at a time; pinning one connection avoids
	// SQLITE_BUSY for this low-traffic workload without retry plumbing.
	db, err := sql.Open("sqlite3", filepath.Join(dir, "sandboxes.db"))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)

	schema := `
		CREATE TABLE IF NOT EXISTS sandboxes (
			id         TEXT PRIMARY KEY,
			name       TEXT NOT NULL,
			created_at INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS snapshots (
			id          TEXT PRIMARY KEY,
			snapshot_id TEXT NOT NULL,
			box_id      TEXT NOT NULL DEFAULT '',
			name        TEXT NOT NULL,
			status      TEXT NOT NULL DEFAULT '',
			size_bytes  INTEGER NOT NULL DEFAULT 0,
			created_at  INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS app_settings (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	// Lightweight migration for databases created by earlier builds: add the
	// box columns when missing (the error is expected when they already exist).
	for _, stmt := range []string{
		`ALTER TABLE sandboxes ADD COLUMN box_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sandboxes ADD COLUMN runtime TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sandboxes ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("migrate schema: %w", err)
		}
	}

	return &SandboxService{
		db:              db,
		boxClient:       NewBoxClient(),
		zedSettingsPath: filepath.Join(homeDir, ".config", "zed", "settings.json"),
		dataDir:         dir,
	}, nil
}

// ensureBoxAPIKey returns a readable error when the cloud credentials are
// missing, so the failure is obvious instead of an HTTP 401 from the API.
func (s *SandboxService) ensureBoxAPIKey() error {
	if s.boxClient.APIKey == "" {
		return errors.New(
			"UPSTASH_BOX_API_KEY is not set — add `export UPSTASH_BOX_API_KEY=...` to ~/.zshrc (or a project .env) and restart")
	}
	return nil
}

// lookupBoxID resolves a sandbox's local id to its Upstash box id.
func (s *SandboxService) lookupBoxID(id string) (string, error) {
	var boxID string
	err := s.db.QueryRow(`SELECT box_id FROM sandboxes WHERE id = ?`, id).Scan(&boxID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("sandbox %q not found", id)
	}
	if err != nil {
		return "", fmt.Errorf("lookup sandbox: %w", err)
	}
	return boxID, nil
}

// storeBox stores a sandbox row for a freshly provisioned box and registers
// it as a Zed SSH connection. A settings-file hiccup must not fail the whole
// call (the box already exists in the cloud — failing would orphan it), so it
// only logs. There is one local row per cloud box: if a reconcile imported
// the box while it was still provisioning, that row is refreshed instead of
// inserting a duplicate card.
func (s *SandboxService) storeBox(boxID, name, runtime, status string) (Sandbox, error) {
	var existingID string
	err := s.db.QueryRow(`SELECT id FROM sandboxes WHERE box_id = ?`, boxID).Scan(&existingID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Sandbox{}, fmt.Errorf("lookup sandbox by box: %w", err)
	}

	var sb Sandbox
	if existingID != "" {
		if _, err := s.db.Exec(
			`UPDATE sandboxes SET name = ?, runtime = ?, status = ? WHERE id = ?`,
			name, runtime, status, existingID,
		); err != nil {
			return Sandbox{}, fmt.Errorf("update sandbox: %w", err)
		}
		sb = Sandbox{ID: existingID, BoxID: boxID, Name: name, Runtime: runtime, Status: status}
		if err := s.db.QueryRow(`SELECT created_at FROM sandboxes WHERE id = ?`, existingID).Scan(&sb.CreatedAt); err != nil {
			return Sandbox{}, fmt.Errorf("lookup sandbox: %w", err)
		}
	} else {
		id, err := newID()
		if err != nil {
			return Sandbox{}, fmt.Errorf("generate id: %w", err)
		}
		sb = Sandbox{
			ID:        id,
			BoxID:     boxID,
			Name:      name,
			Runtime:   runtime,
			Status:    status,
			CreatedAt: time.Now().UnixMilli(),
		}
		if _, err := s.db.Exec(
			`INSERT INTO sandboxes (id, box_id, name, runtime, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			sb.ID, sb.BoxID, sb.Name, sb.Runtime, sb.Status, sb.CreatedAt,
		); err != nil {
			return Sandbox{}, fmt.Errorf("insert sandbox: %w", err)
		}
	}

	if s.zedSyncEnabled() {
		host := strings.TrimPrefix(s.boxClient.BaseURL, "https://")
		if err := appendSSHConnection(s.zedSettingsPath, host, boxID); err != nil {
			log.Printf("warning: box %s created, but adding the SSH connection to Zed settings failed: %v", boxID, err)
		}
	}
	return sb, nil
}

// Create provisions a new Upstash box with the given runtime and stores it
// right away, so the card appears immediately (the status is typically
// "creating"); the reconcile on List refreshes the status as provisioning
// completes. It also registers the box as an SSH connection in Zed's
// settings.
func (s *SandboxService) Create(name, runtime string) (Sandbox, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Sandbox{}, errors.New("sandbox name cannot be empty")
	}
	runtime = strings.ToLower(strings.TrimSpace(runtime))
	if runtime == "" {
		runtime = defaultBoxRuntime
	}
	if !slices.Contains(runtimes, runtime) {
		return Sandbox{}, fmt.Errorf("unsupported runtime %q (supported: %s)", runtime, strings.Join(runtimes, ", "))
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return Sandbox{}, err
	}

	box, err := s.boxClient.CreateBox(runtime, defaultAgentConfig())
	if err != nil {
		return Sandbox{}, fmt.Errorf("create box: %w", err)
	}
	boxID, _ := box["id"].(string)
	if boxID == "" {
		return Sandbox{}, fmt.Errorf("created box has no id: %v", box)
	}
	status, _ := box["status"].(string)

	return s.storeBox(boxID, name, defaultBoxRuntime, status)
}

// List returns all sandboxes, newest first. Before reading local rows it
// reconciles with the cloud, so boxes created outside the app (Upstash
// console, other tooling) appear and boxes deleted elsewhere disappear.
func (s *SandboxService) List() ([]Sandbox, error) {
	s.reconcileBoxes()

	rows, err := s.db.Query(
		`SELECT id, box_id, name, runtime, status, created_at FROM sandboxes ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list sandboxes: %w", err)
	}
	defer rows.Close()

	sandboxes := []Sandbox{}
	for rows.Next() {
		var sb Sandbox
		if err := rows.Scan(&sb.ID, &sb.BoxID, &sb.Name, &sb.Runtime, &sb.Status, &sb.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan sandbox: %w", err)
		}
		sandboxes = append(sandboxes, sb)
	}
	return sandboxes, rows.Err()
}

// reconcileBoxes syncs the local sandboxes table with the cloud box list:
// imports boxes created outside the app, refreshes their status/runtime, and
// drops local rows whose box no longer exists remotely. It is best-effort —
// on API failure the local rows are used unchanged.
func (s *SandboxService) reconcileBoxes() {
	if s.boxClient.APIKey == "" {
		return
	}
	remote, err := s.boxClient.ListBoxes()
	if err != nil {
		log.Printf("warning: could not refresh boxes from the cloud, showing local rows: %v", err)
		return
	}

	type remoteBox struct{ name, runtime, status string }
	remoteByID := make(map[string]remoteBox, len(remote))
	for _, b := range remote {
		id, _ := b["id"].(string)
		if id == "" {
			continue
		}
		name, _ := b["name"].(string)
		runtime, _ := b["runtime"].(string)
		status, _ := b["status"].(string)
		remoteByID[id] = remoteBox{name: name, runtime: runtime, status: status}
	}

	// Local rows that reference a cloud box.
	local := make(map[string]string) // box_id -> local row id
	createdAtByID := make(map[string]int64)
	rows, err := s.db.Query(`SELECT id, box_id, created_at FROM sandboxes WHERE box_id != ''`)
	if err != nil {
		log.Printf("warning: reconcile read failed: %v", err)
		return
	}
	for rows.Next() {
		var id, boxID string
		var createdAt int64
		if err := rows.Scan(&id, &boxID, &createdAt); err == nil {
			local[boxID] = id
			createdAtByID[id] = createdAt
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Printf("warning: reconcile read failed: %v", err)
		return
	}

	// Import boxes the app doesn't know about yet.
	for boxID, rb := range remoteByID {
		if _, known := local[boxID]; known {
			continue
		}
		name := rb.name
		if name == "" {
			name = boxID
		}
		if _, err := s.storeBox(boxID, name, rb.runtime, rb.status); err != nil {
			log.Printf("warning: importing box %s failed: %v", boxID, err)
			continue
		}
		log.Printf("imported box %s (created outside the app)", boxID)
	}

	// Refresh status (and runtime when the API reports one) for known boxes.
	for boxID, rb := range remoteByID {
		rowID, known := local[boxID]
		if !known {
			continue
		}
		if _, err := s.db.Exec(
			`UPDATE sandboxes SET status = ?, runtime = COALESCE(NULLIF(?, ''), runtime) WHERE id = ?`,
			rb.status, rb.runtime, rowID,
		); err != nil {
			log.Printf("warning: refreshing box %s failed: %v", boxID, err)
		}
	}

	// Drop rows whose box no longer exists remotely, but only after a grace
	// period so a lagging list can't prune a box that was just created.
	const pruneAfter = 10 * time.Minute
	for boxID, rowID := range local {
		if _, exists := remoteByID[boxID]; exists {
			continue
		}
		if time.Since(time.UnixMilli(createdAtByID[rowID])) < pruneAfter {
			continue
		}
		if _, err := s.db.Exec(`DELETE FROM sandboxes WHERE id = ?`, rowID); err != nil {
			log.Printf("warning: pruning stale row for box %s failed: %v", boxID, err)
			continue
		}
		// The box is gone from the cloud, so its terminal connect script has
		// no target anymore — clean it up best-effort.
		if err := s.removeConnectScript(boxID); err != nil {
			log.Printf("warning: pruned box %s, but removing its terminal connect script failed: %v", boxID, err)
		}
		log.Printf("pruned local row for box %s (no longer exists remotely)", boxID)
	}
}

// Delete removes the Upstash box, its Zed SSH connection, and the local row —
// in that order, so a failed API call leaves the row in place for a retry.
func (s *SandboxService) Delete(id string) error {
	var boxID string
	err := s.db.QueryRow(`SELECT box_id FROM sandboxes WHERE id = ?`, id).Scan(&boxID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("sandbox %q not found", id)
	}
	if err != nil {
		return fmt.Errorf("lookup sandbox: %w", err)
	}

	// Rows from before the cloud integration have no box behind them.
	if boxID != "" {
		// A 404 means the box is already gone (e.g. deleted in the console) —
		// that is the outcome we wanted, so clear the local row anyway.
		if err := s.boxClient.DeleteBox(boxID); err != nil && !strings.Contains(err.Error(), "404") {
			return fmt.Errorf("delete box: %w", err)
		}
		// The box is already gone here, so a Zed cleanup failure is only
		// logged — failing the call would leave a row that can never succeed
		// (the API delete would 404 on retry). Skipped when sync is off: the
		// app then leaves Zed's settings untouched.
		if s.zedSyncEnabled() {
			if err := removeSSHConnection(s.zedSettingsPath, boxID); err != nil {
				log.Printf("warning: box %s deleted, but removing the SSH connection from Zed settings failed: %v", boxID, err)
			}
		}
		// Same best-effort policy for the per-box terminal connect script.
		if err := s.removeConnectScript(boxID); err != nil {
			log.Printf("warning: box %s deleted, but removing its terminal connect script failed: %v", boxID, err)
		}
	}

	res, err := s.db.Exec(`DELETE FROM sandboxes WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete sandbox: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("sandbox %q not found", id)
	}
	return nil
}

// zedSyncSettingKey is the app_settings row key for the Zed connection-sync
// preference.
const zedSyncSettingKey = "zed_sync_enabled"

// IsZedSyncEnabled reports whether created/deleted boxes are registered as
// SSH connections in Zed's settings. Defaults to true while no preference
// has been stored, matching the historical always-on behavior.
func (s *SandboxService) IsZedSyncEnabled() (bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, zedSyncSettingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read zed sync setting: %w", err)
	}
	return value == "1", nil
}

// SetZedSync stores the Zed connection-sync preference. It only affects
// future box creates/deletes: existing Zed entries are left untouched, so
// turning sync off never deletes the user's connections.
func (s *SandboxService) SetZedSync(enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	if _, err := s.db.Exec(
		`INSERT INTO app_settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		zedSyncSettingKey, value,
	); err != nil {
		return fmt.Errorf("store zed sync setting: %w", err)
	}
	return nil
}

// zedSyncEnabled is the internal form of IsZedSyncEnabled: a read failure
// keeps the historical always-on behavior rather than silently disabling
// the Zed registration.
func (s *SandboxService) zedSyncEnabled() bool {
	enabled, err := s.IsZedSyncEnabled()
	if err != nil {
		return true
	}
	return enabled
}

// CreateSnapshot captures a named snapshot of the sandbox's cloud box and
// stores it for the snapshots tab.
func (s *SandboxService) CreateSnapshot(id, name string) (Snapshot, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Snapshot{}, errors.New("snapshot name cannot be empty")
	}

	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return Snapshot{}, err
	}
	if boxID == "" {
		return Snapshot{}, errors.New("this sandbox has no cloud box to snapshot")
	}

	snap, err := s.boxClient.CreateSnapshot(boxID, name)
	if err != nil {
		return Snapshot{}, fmt.Errorf("create snapshot: %w", err)
	}
	snapshotID, _ := snap["id"].(string)
	if snapshotID == "" {
		return Snapshot{}, fmt.Errorf("created snapshot has no id: %v", snap)
	}
	status, _ := snap["status"].(string)
	sizeBytes, _ := snap["size_bytes"].(float64)
	createdAtSec, _ := snap["created_at"].(float64)
	if createdAtSec <= 0 {
		createdAtSec = float64(time.Now().Unix())
	}

	localID, err := newID()
	if err != nil {
		return Snapshot{}, fmt.Errorf("generate id: %w", err)
	}
	row := Snapshot{
		ID:         localID,
		SnapshotID: snapshotID,
		BoxID:      boxID,
		Name:       name,
		Status:     status,
		SizeBytes:  int64(sizeBytes),
		CreatedAt:  int64(createdAtSec) * 1000, // API reports seconds; normalize to ms
	}
	_, err = s.db.Exec(
		`INSERT INTO snapshots (id, snapshot_id, box_id, name, status, size_bytes, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.SnapshotID, row.BoxID, row.Name, row.Status, row.SizeBytes, row.CreatedAt,
	)
	if err != nil {
		return Snapshot{}, fmt.Errorf("insert snapshot: %w", err)
	}
	return row, nil
}

// ListSnapshots returns all stored snapshots, newest first, annotated with the
// source sandbox's name when it still exists.
func (s *SandboxService) ListSnapshots() ([]Snapshot, error) {
	rows, err := s.db.Query(`
		SELECT sn.id, sn.snapshot_id, sn.box_id, sn.name, sn.status, sn.size_bytes, sn.created_at,
		       COALESCE(b.name, '')
		FROM snapshots sn
		LEFT JOIN sandboxes b ON b.box_id = sn.box_id
		ORDER BY sn.created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list snapshots: %w", err)
	}
	defer rows.Close()

	snapshots := []Snapshot{}
	for rows.Next() {
		var snap Snapshot
		if err := rows.Scan(&snap.ID, &snap.SnapshotID, &snap.BoxID, &snap.Name, &snap.Status,
			&snap.SizeBytes, &snap.CreatedAt, &snap.SourceName); err != nil {
			return nil, fmt.Errorf("scan snapshot: %w", err)
		}
		snapshots = append(snapshots, snap)
	}
	return snapshots, rows.Err()
}

// DeleteSnapshot deletes the cloud snapshot, then the local row. A 404 from
// the API (the snapshot or its source box is already gone) still clears the
// row, since there is nothing left to delete remotely.
func (s *SandboxService) DeleteSnapshot(id string) error {
	var snapshotID, boxID string
	err := s.db.QueryRow(`SELECT snapshot_id, box_id FROM snapshots WHERE id = ?`, id).Scan(&snapshotID, &boxID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("snapshot %q not found", id)
	}
	if err != nil {
		return fmt.Errorf("lookup snapshot: %w", err)
	}

	if err := s.boxClient.DeleteSnapshot(boxID, snapshotID); err != nil && !strings.Contains(err.Error(), "404") {
		return fmt.Errorf("delete snapshot: %w", err)
	}

	res, err := s.db.Exec(`DELETE FROM snapshots WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete snapshot row: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("snapshot %q not found", id)
	}
	return nil
}

// CreatePublicURL exposes the given port on the sandbox's box and returns the
// public URL. One URL exists per port; creating again overwrites it.
func (s *SandboxService) CreatePublicURL(id string, port int) (PublicURL, error) {
	if port < 1 || port > 65535 {
		return PublicURL{}, errors.New("port must be between 1 and 65535")
	}
	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return PublicURL{}, err
	}
	if boxID == "" {
		return PublicURL{}, errors.New("this sandbox has no cloud box to expose")
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return PublicURL{}, err
	}

	resp, err := s.boxClient.GetPublicURL(boxID, port)
	if err != nil {
		return PublicURL{}, fmt.Errorf("create public url: %w", err)
	}
	url, _ := resp["url"].(string)
	if url == "" {
		return PublicURL{}, fmt.Errorf("no url in response: %v", resp)
	}
	return PublicURL{Port: port, URL: url}, nil
}

// ListPublicURLs returns the box's active public URLs, fetched live from the
// API so they always reflect the cloud state.
func (s *SandboxService) ListPublicURLs(id string) ([]PublicURL, error) {
	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return nil, err
	}
	if boxID == "" {
		return []PublicURL{}, nil
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return nil, err
	}

	previews, err := s.boxClient.ListPublicURLs(boxID)
	if err != nil {
		return nil, fmt.Errorf("list public urls: %w", err)
	}

	urls := []PublicURL{}
	for _, p := range previews {
		port, _ := p["port"].(float64)
		url, _ := p["url"].(string)
		createdAtSec, _ := p["created_at"].(float64)
		basicAuth, _ := p["basic_auth"].(bool)
		bearer, _ := p["bearer_token"].(bool)
		if url == "" {
			continue
		}
		urls = append(urls, PublicURL{
			Port:      int(port),
			URL:       url,
			BasicAuth: basicAuth,
			Bearer:    bearer,
			CreatedAt: int64(createdAtSec) * 1000, // API reports seconds
		})
	}
	return urls, nil
}

// DeletePublicURL removes the public URL for a port. A 404 (already removed,
// or the box is gone) is treated as success — the desired state is reached.
func (s *SandboxService) DeletePublicURL(id string, port int) error {
	if port < 1 || port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return err
	}
	if boxID == "" {
		return errors.New("this sandbox has no cloud box")
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return err
	}

	if err := s.boxClient.DeletePublicURL(boxID, port); err != nil && !strings.Contains(err.Error(), "404") {
		return fmt.Errorf("delete public url: %w", err)
	}
	return nil
}

// CreateFromSnapshot provisions a new box from a stored snapshot and stores
// it right away, so the card appears immediately (status typically
// "creating"); the reconcile on List refreshes the status as provisioning
// completes. The source snapshot is untouched.
func (s *SandboxService) CreateFromSnapshot(id, name string) (Sandbox, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Sandbox{}, errors.New("sandbox name cannot be empty")
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return Sandbox{}, err
	}

	var snapshotID string
	err := s.db.QueryRow(`SELECT snapshot_id FROM snapshots WHERE id = ?`, id).Scan(&snapshotID)
	if errors.Is(err, sql.ErrNoRows) {
		return Sandbox{}, fmt.Errorf("snapshot %q not found", id)
	}
	if err != nil {
		return Sandbox{}, fmt.Errorf("lookup snapshot: %w", err)
	}

	box, err := s.boxClient.CreateBoxFromSnapshot(snapshotID, name, defaultAgentConfig())
	if err != nil {
		return Sandbox{}, fmt.Errorf("create box from snapshot: %w", err)
	}
	boxID, _ := box["id"].(string)
	if boxID == "" {
		return Sandbox{}, fmt.Errorf("created box has no id: %v", box)
	}
	status, _ := box["status"].(string)
	runtime, _ := box["runtime"].(string)
	if runtime == "" {
		runtime = defaultBoxRuntime
	}

	return s.storeBox(boxID, name, runtime, status)
}

// newID returns a random 128-bit hex string for primary keys. The standard
// library has no uuid package, so use crypto/rand directly.
func newID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
