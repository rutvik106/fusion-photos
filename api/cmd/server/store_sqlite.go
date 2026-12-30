package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

type sqliteStore struct {
	db *sql.DB
}

func newSQLiteStore(ctx context.Context, path string) (*sqliteStore, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file::memory:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// Single writer connection serializes SQLite transactions cleanly without SQLITE_BUSY races.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := migrateSQLite(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

func (s *sqliteStore) close() { _ = s.db.Close() }

func (s *sqliteStore) ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func migrateSQLite(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	email TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_expiry ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS pairing_tokens (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pairing_tokens_expiry ON pairing_tokens(expires_at);

CREATE TABLE IF NOT EXISTS vaults (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	wrapped TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_seqs (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS assets (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	key_envelope TEXT NOT NULL,
	manifest TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	deleted_at INTEGER,
	replication_status TEXT NOT NULL DEFAULT 'unreplicated',
	replication_checked_at INTEGER,
	created_at INTEGER NOT NULL,
	UNIQUE (user_id, seq)
);
CREATE INDEX IF NOT EXISTS assets_replication ON assets(replication_status);

CREATE TABLE IF NOT EXISTS asset_resources (
	asset_id TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	variant TEXT NOT NULL,
	object_key TEXT NOT NULL,
	ciphertext_size INTEGER NOT NULL,
	plaintext_sha256 TEXT,
	PRIMARY KEY (asset_id, variant)
);

CREATE TABLE IF NOT EXISTS quota_usage (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	stored_bytes INTEGER NOT NULL DEFAULT 0,
	object_count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS upload_sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	asset_id TEXT NOT NULL,
	client_ref TEXT NOT NULL DEFAULT '',
	expected_sizes TEXT NOT NULL,
	reserved_bytes INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	multipart_ids TEXT NOT NULL DEFAULT '{}',
	plaintext INTEGER NOT NULL DEFAULT 0,
	planned_keys TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS upload_sessions_completion ON upload_sessions(asset_id, user_id);
CREATE INDEX IF NOT EXISTS upload_sessions_quota ON upload_sessions(user_id, status, expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS upload_sessions_client_ref
  ON upload_sessions(user_id, client_ref) WHERE client_ref <> '';
CREATE INDEX IF NOT EXISTS asset_resources_key_lower ON asset_resources(LOWER(object_key));

CREATE TABLE IF NOT EXISTS otp_codes (
	email TEXT PRIMARY KEY,
	code_hash TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS otp_codes_expiry ON otp_codes(expires_at);

CREATE TABLE IF NOT EXISTS otp_throttle (
	key TEXT PRIMARY KEY,
	window_start INTEGER NOT NULL,
	count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS otp_throttle_window ON otp_throttle(window_start);

CREATE TABLE IF NOT EXISTS replica_objects (
	asset_id TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	variant TEXT NOT NULL,
	ciphertext_size INTEGER NOT NULL,
	verified_at INTEGER NOT NULL,
	PRIMARY KEY (asset_id, variant)
);

CREATE TABLE IF NOT EXISTS export_snapshots (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	max_seq INTEGER NOT NULL,
	asset_count INTEGER NOT NULL DEFAULT 0,
	byte_total INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS export_snapshots_user ON export_snapshots(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS export_snapshots_expiry ON export_snapshots(expires_at);

CREATE TABLE IF NOT EXISTS export_snapshot_assets (
	snapshot_id TEXT NOT NULL REFERENCES export_snapshots(id) ON DELETE CASCADE,
	asset_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	PRIMARY KEY (snapshot_id, asset_id)
);
CREATE INDEX IF NOT EXISTS export_snapshot_assets_seq ON export_snapshot_assets(snapshot_id, seq);
`)
	if err != nil {
		return err
	}
	return ensureSQLiteUploadSessionCols(ctx, db)
}

func ensureSQLiteUploadSessionCols(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(upload_sessions)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	rows.Close()
	if !cols["plaintext"] {
		if _, err := db.ExecContext(ctx, `ALTER TABLE upload_sessions ADD COLUMN plaintext INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !cols["planned_keys"] {
		if _, err := db.ExecContext(ctx, `ALTER TABLE upload_sessions ADD COLUMN planned_keys TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return err
		}
	}
	return nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *sqliteStore) nextSeqTx(ctx context.Context, tx *sql.Tx, userID string) (int64, error) {
	var seq int64
	err := tx.QueryRowContext(ctx, `
INSERT INTO user_seqs (user_id, seq) VALUES (?, 1)
ON CONFLICT(user_id) DO UPDATE SET seq = user_seqs.seq + 1
RETURNING seq`, userID).Scan(&seq)
	return seq, err
}

func (s *sqliteStore) sessionsByClientRefs(ctx context.Context, userID string, refs []string) (map[string]clientRefSession, error) {
	out := map[string]clientRefSession{}
	if len(refs) == 0 {
		return out, nil
	}
	args := make([]any, 0, 1+len(refs))
	args = append(args, userID)
	for _, r := range refs {
		args = append(args, r)
	}
	q := fmt.Sprintf(`SELECT client_ref, id, asset_id, status, plaintext, planned_keys FROM upload_sessions WHERE user_id = ? AND client_ref IN (%s)`, placeholders(len(refs)))
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref, keysStr string
		var plaintextInt int
		var c clientRefSession
		if err := rows.Scan(&ref, &c.SessionID, &c.AssetID, &c.Status, &plaintextInt, &keysStr); err != nil {
			return nil, err
		}
		c.Plaintext = plaintextInt != 0
		if keysStr != "" {
			_ = json.Unmarshal([]byte(keysStr), &c.PlannedKeys)
		}
		out[ref] = c
	}
	return out, rows.Err()
}

func (s *sqliteStore) createOrReuseUploadSessions(ctx context.Context, userID string, fresh []sessionInput, reuse []reuseInput, quota int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO quota_usage (user_id, stored_bytes, object_count) VALUES (?, 0, 0) ON CONFLICT DO NOTHING`,
		userID); err != nil {
		return err
	}
	var stored int64
	if err := tx.QueryRowContext(ctx, `SELECT stored_bytes FROM quota_usage WHERE user_id = ?`, userID).Scan(&stored); err != nil {
		return err
	}

	nowNs := time.Now().UnixNano()
	pendingArgs := []any{userID, nowNs}
	pendingQ := `SELECT COALESCE(SUM(reserved_bytes), 0) FROM upload_sessions WHERE user_id = ? AND status = 'pending' AND expires_at > ?`
	if len(reuse) > 0 {
		pendingQ += fmt.Sprintf(` AND id NOT IN (%s)`, placeholders(len(reuse)))
		for _, r := range reuse {
			pendingArgs = append(pendingArgs, r.sessionID)
		}
	}
	var pending int64
	if err := tx.QueryRowContext(ctx, pendingQ, pendingArgs...).Scan(&pending); err != nil {
		return err
	}

	var requested int64
	add := func(n int64) error {
		if requested > math.MaxInt64-n {
			return errSizeOverflow
		}
		requested += n
		return nil
	}
	for _, it := range fresh {
		if err := add(it.reservedBytes); err != nil {
			return err
		}
	}
	for _, r := range reuse {
		if err := add(r.reservedBytes); err != nil {
			return err
		}
	}
	if !admitQuota(stored, pending, requested, quota) {
		return errQuotaExceeded
	}

	for _, it := range fresh {
		sizesJSON, err := json.Marshal(it.expectedSizes)
		if err != nil {
			return err
		}
		ptInt := 0
		if it.plaintext {
			ptInt = 1
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO upload_sessions (id, user_id, asset_id, client_ref, expected_sizes, reserved_bytes, expires_at, status, multipart_ids, plaintext, planned_keys, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', '{}', ?, ?, ?)`,
			it.id, userID, it.assetID, it.clientRef, string(sizesJSON), it.reservedBytes, it.expiresAt.UnixNano(), ptInt, string(mustJSON(it.plannedKeys)), nowNs); err != nil {
			return err
		}
	}

	for _, r := range reuse {
		sizesJSON, err := json.Marshal(r.expectedSizes)
		if err != nil {
			return err
		}
		ptInt := 0
		if r.plaintext {
			ptInt = 1
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE upload_sessions
SET expected_sizes = ?, reserved_bytes = ?, expires_at = ?, multipart_ids = '{}', plaintext = ?, planned_keys = ?
WHERE id = ? AND user_id = ? AND status = 'pending'`,
			string(sizesJSON), r.reservedBytes, r.expiresAt.UnixNano(), ptInt, string(mustJSON(r.plannedKeys)), r.sessionID, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *sqliteStore) objectKeyTaken(ctx context.Context, key string) (bool, error) {
	var dummy int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM asset_resources WHERE LOWER(object_key) = LOWER(?) LIMIT 1`, key).Scan(&dummy)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT planned_keys FROM upload_sessions
WHERE status = 'pending' AND expires_at > ? AND plaintext = 1`, time.Now().UnixNano())
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var keysStr string
		if err := rows.Scan(&keysStr); err != nil {
			return false, err
		}
		var m map[string]string
		if json.Unmarshal([]byte(keysStr), &m) == nil {
			for _, v := range m {
				if strings.EqualFold(v, key) {
					return true, nil
				}
			}
		}
	}
	return false, rows.Err()
}

func (s *sqliteStore) getSessionForCompletion(ctx context.Context, assetID, userID string) (*sessionRow, error) {
	var sess sessionRow
	var sizesStr, keysStr string
	var expiresNs int64
	var ptInt int
	err := s.db.QueryRowContext(ctx, `
SELECT id, user_id, asset_id, expected_sizes, reserved_bytes, expires_at, status, plaintext, planned_keys
FROM upload_sessions WHERE asset_id = ? AND user_id = ?`, assetID, userID).
		Scan(&sess.ID, &sess.UserID, &sess.AssetID, &sizesStr, &sess.ReservedBytes, &expiresNs, &sess.Status, &ptInt, &keysStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	sess.Plaintext = ptInt != 0
	sess.ExpiresAt = time.Unix(0, expiresNs).UTC()
	if err := json.Unmarshal([]byte(sizesStr), &sess.ExpectedSizes); err != nil {
		return nil, err
	}
	if keysStr != "" {
		_ = json.Unmarshal([]byte(keysStr), &sess.PlannedKeys)
	}
	if sess.Status != "pending" && sess.Status != "committed" {
		return nil, errExpired
	}
	if sess.Status == "pending" && time.Now().After(sess.ExpiresAt) {
		return nil, errExpired
	}
	return &sess, nil
}

func (s *sqliteStore) commitAssetWithSession(ctx context.Context, userID, assetID, keyEnvelope string, manifest map[string]any, resources []Resource, sess *sessionRow) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var status string
	var expiresNs int64
	if err := tx.QueryRowContext(ctx,
		`SELECT status, expires_at FROM upload_sessions WHERE id = ? AND user_id = ?`,
		sess.ID, userID).Scan(&status, &expiresNs); err != nil {
		return 0, err
	}
	if status == "committed" {
		var seq int64
		if err := tx.QueryRowContext(ctx, `SELECT seq FROM assets WHERE id = ? AND user_id = ?`, assetID, userID).Scan(&seq); err != nil {
			return 0, err
		}
		return seq, tx.Commit()
	}
	if status != "pending" || time.Now().After(time.Unix(0, expiresNs)) {
		return 0, errExpired
	}

	var existing int64
	err = tx.QueryRowContext(ctx, `SELECT seq FROM assets WHERE id = ? AND user_id = ?`, assetID, userID).Scan(&existing)
	if err == nil {
		if _, err := tx.ExecContext(ctx, `UPDATE upload_sessions SET status = 'committed' WHERE id = ?`, sess.ID); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	seq, err := s.nextSeqTx(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return 0, err
	}
	nowNs := time.Now().UnixNano()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO assets (id, user_id, seq, key_envelope, manifest, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		assetID, userID, seq, keyEnvelope, string(manifestJSON), nowNs); err != nil {
		return 0, err
	}
	for _, r := range resources {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO asset_resources (asset_id, variant, object_key, ciphertext_size) VALUES (?, ?, ?, ?)`,
			assetID, r.Variant, r.ObjectKey, r.CiphertextSize); err != nil {
			return 0, err
		}
	}

	storedDelta, objectDelta := commitQuotaCharge(sess, resources)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO quota_usage (user_id, stored_bytes, object_count) VALUES (?, ?, ?)
ON CONFLICT(user_id) DO UPDATE SET
	stored_bytes = quota_usage.stored_bytes + excluded.stored_bytes,
	object_count = quota_usage.object_count + excluded.object_count`,
		userID, storedDelta, objectDelta); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE upload_sessions SET status = 'committed' WHERE id = ?`, sess.ID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return seq, nil
}

func (s *sqliteStore) hydrateAssetResources(ctx context.Context, out []AssetRow) error {
	if len(out) == 0 {
		return nil
	}
	byID := make(map[string]int, len(out))
	args := make([]any, 0, len(out))
	for i := range out {
		out[i].Resources = map[string]Resource{}
		byID[out[i].ID] = i
		args = append(args, out[i].ID)
	}
	q := fmt.Sprintf(`SELECT asset_id, variant, object_key, ciphertext_size, COALESCE(plaintext_sha256, '') FROM asset_resources WHERE asset_id IN (%s)`, placeholders(len(args)))
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var assetID string
		var r Resource
		if err := rows.Scan(&assetID, &r.Variant, &r.ObjectKey, &r.CiphertextSize, &r.PlaintextSHA); err != nil {
			return err
		}
		if idx, ok := byID[assetID]; ok {
			out[idx].Resources[r.Variant] = r
		}
	}
	return rows.Err()
}

func scanSQLiteAssets(rows *sql.Rows) ([]AssetRow, error) {
	var out []AssetRow
	for rows.Next() {
		var a AssetRow
		var manifestStr string
		var deletedInt int
		var deletedAtNs sql.NullInt64
		var replStatus string
		if err := rows.Scan(&a.ID, &a.Seq, &a.KeyEnvelope, &manifestStr, &deletedInt, &deletedAtNs, &replStatus); err != nil {
			return nil, err
		}
		a.Deleted = deletedInt != 0
		if deletedAtNs.Valid {
			t := time.Unix(0, deletedAtNs.Int64).UTC()
			a.DeletedAt = &t
		}
		a.Protected = replStatus == "replicated"
		if err := json.Unmarshal([]byte(manifestStr), &a.Manifest); err != nil {
			a.Manifest = map[string]any{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *sqliteStore) assetsSince(ctx context.Context, userID string, cursor int64, limit int) ([]AssetRow, int64, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, seq, key_envelope, manifest, deleted, deleted_at, replication_status
FROM assets WHERE user_id = ? AND seq > ? ORDER BY seq LIMIT ?`, userID, cursor, limit)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanSQLiteAssets(rows)
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	if err := s.hydrateAssetResources(ctx, out); err != nil {
		return nil, 0, err
	}
	maxSeq := cursor
	for _, a := range out {
		if a.Seq > maxSeq {
			maxSeq = a.Seq
		}
	}
	return out, maxSeq, nil
}

func (s *sqliteStore) resourceFor(ctx context.Context, userID, assetID, variant string) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `
SELECT r.object_key FROM assets a
JOIN asset_resources r ON r.asset_id = a.id AND r.variant = ?
WHERE a.id = ? AND a.user_id = ? AND a.deleted = 0`,
		variant, assetID, userID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return key, err
}

func (s *sqliteStore) ensureUser(ctx context.Context, email string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, email).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = uuid.NewString()
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO users (id, email, created_at) VALUES (?, ?, ?)`,
		id, email, time.Now().UnixNano())
	if err != nil {
		// Handle concurrent insert race gracefully.
		if err2 := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, email).Scan(&id); err2 == nil {
			return id, nil
		}
		return "", err
	}
	return id, nil
}

func (s *sqliteStore) createUserWithPassword(ctx context.Context, email, passwordHash, role string) (string, error) {
	id, err := s.ensureUser(ctx, email)
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, role = ? WHERE id = ?`,
		passwordHash, role, id)
	return id, err
}

func (s *sqliteStore) getUserAuth(ctx context.Context, email string) (userAuth, error) {
	var u userAuth
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, password_hash, role FROM users WHERE email = ?`,
		email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return userAuth{}, errUnauthorized
	}
	return u, err
}

func (s *sqliteStore) updateUserPassword(ctx context.Context, userID, passwordHash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errUnauthorized
	}
	return nil
}

func (s *sqliteStore) userCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *sqliteStore) createSession(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	raw := randomToken(32)
	sum := sha256.Sum256([]byte(raw))
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		hex.EncodeToString(sum[:]), userID, now.Add(ttl).UnixNano(), now.UnixNano())
	if err != nil {
		return "", err
	}
	return raw, nil
}

func (s *sqliteStore) emailFor(ctx context.Context, userID string) (string, error) {
	var email string
	err := s.db.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return email, err
}

func (s *sqliteStore) roleFor(ctx context.Context, userID string) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT role FROM users WHERE id = ?`, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return role, err
}

func (s *sqliteStore) userForToken(ctx context.Context, bearer string) (string, error) {
	sum := sha256.Sum256([]byte(bearer))
	var userID string
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id FROM sessions WHERE token_hash = ? AND expires_at > ?`,
		hex.EncodeToString(sum[:]), time.Now().UnixNano()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return userID, err
}

func (s *sqliteStore) createPairingToken(ctx context.Context, userID, tokenHash string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pairing_tokens (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		tokenHash, userID, expiresAt.UnixNano(), time.Now().UnixNano())
	return err
}

func (s *sqliteStore) consumePairingToken(ctx context.Context, tokenHash string, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var userID string
	var expNs int64
	err = tx.QueryRowContext(ctx, `SELECT user_id, expires_at FROM pairing_tokens WHERE token_hash = ?`, tokenHash).Scan(&userID, &expNs)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pairing_tokens WHERE token_hash = ?`, tokenHash); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if now.After(time.Unix(0, expNs)) {
		return "", errUnauthorized
	}
	return userID, nil
}

func (s *sqliteStore) putOTP(ctx context.Context, email, codeHash string, expiresAt time.Time) error {
	nowNs := time.Now().UnixNano()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO otp_codes (email, code_hash, expires_at, attempts, created_at)
VALUES (?, ?, ?, 0, ?)
ON CONFLICT(email) DO UPDATE SET
	code_hash = excluded.code_hash,
	expires_at = excluded.expires_at,
	attempts = 0,
	created_at = excluded.created_at`,
		email, codeHash, expiresAt.UnixNano(), nowNs)
	return err
}

func (s *sqliteStore) verifyOTP(ctx context.Context, email, codeHash string, now time.Time, maxAttempts int) (otpResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return otpInvalid, err
	}
	defer tx.Rollback()

	var stored string
	var expiresNs int64
	var attempts int
	err = tx.QueryRowContext(ctx, `SELECT code_hash, expires_at, attempts FROM otp_codes WHERE email = ?`, email).
		Scan(&stored, &expiresNs, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return otpInvalid, tx.Commit()
	}
	if err != nil {
		return otpInvalid, err
	}
	if now.After(time.Unix(0, expiresNs)) || attempts >= maxAttempts {
		if _, err := tx.ExecContext(ctx, `DELETE FROM otp_codes WHERE email = ?`, email); err != nil {
			return otpInvalid, err
		}
		if attempts >= maxAttempts {
			return otpTooManyAttempts, tx.Commit()
		}
		return otpInvalid, tx.Commit()
	}
	if !hmac.Equal([]byte(stored), []byte(codeHash)) {
		if _, err := tx.ExecContext(ctx, `UPDATE otp_codes SET attempts = attempts + 1 WHERE email = ?`, email); err != nil {
			return otpInvalid, err
		}
		if attempts+1 >= maxAttempts {
			return otpTooManyAttempts, tx.Commit()
		}
		return otpInvalid, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM otp_codes WHERE email = ?`, email); err != nil {
		return otpInvalid, err
	}
	return otpOK, tx.Commit()
}

func (s *sqliteStore) bumpThrottle(ctx context.Context, key string, window time.Duration, limit int, now time.Time) (bool, error) {
	var count int
	nowNs := now.UnixNano()
	cutoffNs := now.Add(-window).UnixNano()
	err := s.db.QueryRowContext(ctx, `
INSERT INTO otp_throttle (key, window_start, count) VALUES (?, ?, 1)
ON CONFLICT(key) DO UPDATE SET
	count = CASE WHEN otp_throttle.window_start <= ? THEN 1 ELSE otp_throttle.count + 1 END,
	window_start = CASE WHEN otp_throttle.window_start <= ? THEN ? ELSE otp_throttle.window_start END
RETURNING count`, key, nowNs, cutoffNs, cutoffNs, nowNs).Scan(&count)
	if err != nil {
		return false, err
	}
	return admitThrottle(count, limit), nil
}

func (s *sqliteStore) pruneExpiredAuth(ctx context.Context, now time.Time) error {
	nowNs := now.UnixNano()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM otp_codes WHERE expires_at < ?`, nowNs); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pairing_tokens WHERE expires_at < ?`, nowNs); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM otp_throttle WHERE window_start < ?`, now.Add(-24*time.Hour).UnixNano())
	return err
}

func (s *sqliteStore) assetsNeedingReplication(ctx context.Context, limit int) ([]replicaTarget, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, user_id FROM assets
WHERE deleted = 0 AND replication_status <> 'replicated'
ORDER BY seq LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	var out []replicaTarget
	byID := map[string]int{}
	args := []any{}
	for rows.Next() {
		var t replicaTarget
		if err := rows.Scan(&t.AssetID, &t.UserID); err != nil {
			rows.Close()
			return nil, err
		}
		t.Resources = map[string]int64{}
		byID[t.AssetID] = len(out)
		args = append(args, t.AssetID)
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	q := fmt.Sprintf(`SELECT asset_id, variant, ciphertext_size FROM asset_resources WHERE asset_id IN (%s)`, placeholders(len(args)))
	rrows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		var aid, variant string
		var sz int64
		if err := rrows.Scan(&aid, &variant, &sz); err != nil {
			return nil, err
		}
		if idx, ok := byID[aid]; ok {
			out[idx].Resources[variant] = sz
		}
	}
	return out, rrows.Err()
}

func (s *sqliteStore) recordReplication(ctx context.Context, assetID string, verified map[string]int64, complete bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowNs := time.Now().UnixNano()
	for variant, size := range verified {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO replica_objects (asset_id, variant, ciphertext_size, verified_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(asset_id, variant) DO UPDATE SET ciphertext_size = excluded.ciphertext_size, verified_at = excluded.verified_at`,
			assetID, variant, size, nowNs); err != nil {
			return err
		}
	}
	status := "unreplicated"
	if complete {
		status = "replicated"
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE assets SET replication_status = ?, replication_checked_at = ? WHERE id = ?`,
		status, nowNs, assetID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) backupStatus(ctx context.Context, userID string) (backupStatus, error) {
	var st backupStatus
	var lastCommitted, lastReplication sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `
SELECT
  COALESCE(SUM(CASE WHEN deleted = 0 THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN deleted = 0 AND replication_status = 'replicated' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN deleted = 0 AND replication_status <> 'replicated' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN deleted = 0 AND key_envelope <> '' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN deleted = 1 THEN 1 ELSE 0 END), 0),
  MAX(CASE WHEN deleted = 0 THEN created_at ELSE NULL END),
  MAX(replication_checked_at)
FROM assets WHERE user_id = ?`, userID).Scan(
		&st.TotalAssets, &st.ProtectedAssets, &st.UnreplicatedAssets, &st.EncryptedAssets, &st.TrashedAssets,
		&lastCommitted, &lastReplication); err != nil {
		return st, err
	}
	nowNs := time.Now().UnixNano()
	if err := s.db.QueryRowContext(ctx, `
SELECT
  COALESCE(SUM(CASE WHEN status = 'pending' AND expires_at > ? THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'pending' AND expires_at <= ? THEN 1 ELSE 0 END), 0)
FROM upload_sessions WHERE user_id = ?`, nowNs, nowNs, userID).Scan(&st.PendingUploads, &st.ExpiredUploads); err != nil {
		return st, err
	}
	if lastCommitted.Valid {
		t := time.Unix(0, lastCommitted.Int64).UTC()
		st.LastCommittedAt = &t
	}
	if lastReplication.Valid {
		t := time.Unix(0, lastReplication.Int64).UTC()
		st.LastReplicationAt = &t
	}
	return st, nil
}

func (s *sqliteStore) expireStaleUploadSessions(ctx context.Context, now time.Time) ([]staleSession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
SELECT id, user_id, asset_id, multipart_ids, planned_keys FROM upload_sessions
WHERE status = 'pending' AND expires_at < ?`, now.UnixNano())
	if err != nil {
		return nil, err
	}
	var stale []staleSession
	var ids []any
	for rows.Next() {
		var st staleSession
		var mpStr, keysStr string
		if err := rows.Scan(&st.SessionID, &st.UserID, &st.AssetID, &mpStr, &keysStr); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(mpStr), &st.MultipartIDs)
		if keysStr != "" {
			_ = json.Unmarshal([]byte(keysStr), &st.PlannedKeys)
		}
		stale = append(stale, st)
		ids = append(ids, st.SessionID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, tx.Commit()
	}
	q := fmt.Sprintf(`UPDATE upload_sessions SET status = 'expired' WHERE id IN (%s)`, placeholders(len(ids)))
	if _, err := tx.ExecContext(ctx, q, ids...); err != nil {
		return nil, err
	}
	return stale, tx.Commit()
}

func (s *sqliteStore) createExportSnapshot(ctx context.Context, userID string, ttl time.Duration) (exportSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return exportSnapshot{}, err
	}
	defer tx.Rollback()

	var maxSeq int64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(seq, 0) FROM user_seqs WHERE user_id = ?`, userID).Scan(&maxSeq)
	if errors.Is(err, sql.ErrNoRows) {
		maxSeq = 0
	} else if err != nil {
		return exportSnapshot{}, err
	}

	now := time.Now().UTC()
	exp := now.Add(ttl)
	snap := exportSnapshot{ID: uuid.NewString(), CreatedAt: now, ExpiresAt: exp, MaxSeq: maxSeq}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO export_snapshots (id, user_id, created_at, expires_at, max_seq) VALUES (?, ?, ?, ?, ?)`,
		snap.ID, userID, now.UnixNano(), exp.UnixNano(), maxSeq); err != nil {
		return exportSnapshot{}, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO export_snapshot_assets (snapshot_id, asset_id, seq)
SELECT ?, a.id, a.seq FROM assets a WHERE a.user_id = ? AND a.deleted = 0 AND a.seq <= ?`,
		snap.ID, userID, maxSeq); err != nil {
		return exportSnapshot{}, err
	}
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(
  (SELECT COALESCE(SUM(r.ciphertext_size), 0) FROM asset_resources r WHERE r.asset_id = sa.asset_id)
), 0)
FROM export_snapshot_assets sa WHERE sa.snapshot_id = ?`, snap.ID).Scan(&snap.AssetCount, &snap.ByteTotal); err != nil {
		return exportSnapshot{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE export_snapshots SET asset_count = ?, byte_total = ? WHERE id = ?`,
		snap.AssetCount, snap.ByteTotal, snap.ID); err != nil {
		return exportSnapshot{}, err
	}
	return snap, tx.Commit()
}

func (s *sqliteStore) listExportSnapshots(ctx context.Context, userID string, limit int) ([]exportSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, created_at, expires_at, max_seq, asset_count, byte_total
FROM export_snapshots WHERE user_id = ? AND expires_at > ?
ORDER BY created_at DESC LIMIT ?`, userID, time.Now().UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []exportSnapshot
	for rows.Next() {
		var snap exportSnapshot
		var createdNs, expiresNs int64
		if err := rows.Scan(&snap.ID, &createdNs, &expiresNs, &snap.MaxSeq, &snap.AssetCount, &snap.ByteTotal); err != nil {
			return nil, err
		}
		snap.CreatedAt = time.Unix(0, createdNs).UTC()
		snap.ExpiresAt = time.Unix(0, expiresNs).UTC()
		out = append(out, snap)
	}
	return out, rows.Err()
}

func (s *sqliteStore) getExportSnapshot(ctx context.Context, userID, id string) (exportSnapshot, error) {
	var snap exportSnapshot
	var createdNs, expiresNs int64
	err := s.db.QueryRowContext(ctx, `
SELECT id, created_at, expires_at, max_seq, asset_count, byte_total
FROM export_snapshots WHERE id = ? AND user_id = ? AND expires_at > ?`,
		id, userID, time.Now().UnixNano()).Scan(&snap.ID, &createdNs, &expiresNs, &snap.MaxSeq, &snap.AssetCount, &snap.ByteTotal)
	if errors.Is(err, sql.ErrNoRows) {
		return exportSnapshot{}, errNotFound
	}
	if err != nil {
		return exportSnapshot{}, err
	}
	snap.CreatedAt = time.Unix(0, createdNs).UTC()
	snap.ExpiresAt = time.Unix(0, expiresNs).UTC()
	return snap, nil
}

func (s *sqliteStore) exportPage(ctx context.Context, userID, snapshotID string, cursor int64, limit int) ([]AssetRow, int64, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT a.id, a.seq, a.key_envelope, a.manifest, a.deleted, a.deleted_at, a.replication_status
FROM export_snapshot_assets sa
JOIN assets a ON a.id = sa.asset_id
WHERE sa.snapshot_id = ? AND a.user_id = ? AND sa.seq > ?
ORDER BY sa.seq LIMIT ?`, snapshotID, userID, cursor, limit)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanSQLiteAssets(rows)
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	if err := s.hydrateAssetResources(ctx, out); err != nil {
		return nil, 0, err
	}
	next := cursor
	for _, a := range out {
		if a.Seq > next {
			next = a.Seq
		}
	}
	return out, next, nil
}

func (s *sqliteStore) resourceForSnapshot(ctx context.Context, userID, snapshotID, assetID, variant string) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `
SELECT r.object_key FROM export_snapshot_assets sa
JOIN assets a ON a.id = sa.asset_id
JOIN asset_resources r ON r.asset_id = a.id AND r.variant = ?
WHERE sa.snapshot_id = ? AND a.user_id = ? AND a.id = ?`,
		variant, snapshotID, userID, assetID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return key, err
}

func (s *sqliteStore) releaseExpiredExportSnapshots(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM export_snapshots WHERE expires_at < ?`, now.UnixNano())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *sqliteStore) getVault(ctx context.Context, userID string) (*[]byte, error) {
	var wrappedStr string
	err := s.db.QueryRowContext(ctx, `SELECT wrapped FROM vaults WHERE user_id = ?`, userID).Scan(&wrappedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b := []byte(wrappedStr)
	return &b, nil
}

func (s *sqliteStore) putVault(ctx context.Context, userID string, wrapped []byte) error {
	nowNs := time.Now().UnixNano()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO vaults (user_id, wrapped, updated_at) VALUES (?, ?, ?)
ON CONFLICT(user_id) DO UPDATE SET wrapped = excluded.wrapped, updated_at = excluded.updated_at`,
		userID, string(wrapped), nowNs)
	return err
}

func (s *sqliteStore) trashAsset(ctx context.Context, userID, assetID string) (time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()

	var deletedAtNs sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT deleted_at FROM assets WHERE id = ? AND user_id = ?`, assetID, userID).Scan(&deletedAtNs)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, errUnauthorized
	}
	if err != nil {
		return time.Time{}, err
	}
	if deletedAtNs.Valid {
		return time.Unix(0, deletedAtNs.Int64).UTC(), nil
	}
	seq, err := s.nextSeqTx(ctx, tx, userID)
	if err != nil {
		return time.Time{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE assets SET deleted = 1, deleted_at = ?, seq = ? WHERE id = ? AND user_id = ?`,
		now.UnixNano(), seq, assetID, userID); err != nil {
		return time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

func (s *sqliteStore) restoreAsset(ctx context.Context, userID, assetID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var deletedAtNs sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT deleted_at FROM assets WHERE id = ? AND user_id = ?`, assetID, userID).Scan(&deletedAtNs)
	if errors.Is(err, sql.ErrNoRows) {
		return errUnauthorized
	}
	if err != nil {
		return err
	}
	if !deletedAtNs.Valid {
		return nil
	}
	seq, err := s.nextSeqTx(ctx, tx, userID)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE assets SET deleted = 0, deleted_at = NULL, seq = ? WHERE id = ? AND user_id = ?`,
		seq, assetID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errUnauthorized
	}
	return tx.Commit()
}

func (s *sqliteStore) purgeExpiredTrash(ctx context.Context, before time.Time) ([]purgedAsset, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
SELECT id FROM assets WHERE deleted = 1 AND deleted_at IS NOT NULL AND deleted_at < ?`, before.UnixNano())
	if err != nil {
		return nil, err
	}
	var purged []purgedAsset
	byID := map[string]int{}
	var ids []any
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		byID[id] = len(purged)
		purged = append(purged, purgedAsset{AssetID: id})
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return purged, tx.Commit()
	}

	kq := fmt.Sprintf(`SELECT asset_id, object_key FROM asset_resources WHERE asset_id IN (%s)`, placeholders(len(ids)))
	krows, err := tx.QueryContext(ctx, kq, ids...)
	if err != nil {
		return nil, err
	}
	for krows.Next() {
		var aid, key string
		if err := krows.Scan(&aid, &key); err != nil {
			krows.Close()
			return nil, err
		}
		if idx, ok := byID[aid]; ok {
			purged[idx].Keys = append(purged[idx].Keys, key)
		}
	}
	krows.Close()

	dq := fmt.Sprintf(`DELETE FROM assets WHERE id IN (%s)`, placeholders(len(ids)))
	if _, err := tx.ExecContext(ctx, dq, ids...); err != nil {
		return nil, err
	}
	return purged, tx.Commit()
}

func (s *sqliteStore) getMultipartIDs(ctx context.Context, userID, assetID string) (map[string]string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `
SELECT multipart_ids FROM upload_sessions WHERE asset_id = ? AND user_id = ?`,
		assetID, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out, nil
}

func (s *sqliteStore) setMultipartID(ctx context.Context, userID, assetID, variant, uploadID string) error {
	if !allowedS3Variant(variant) {
		return errBadVariant
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var raw string
	err = tx.QueryRowContext(ctx, `
SELECT multipart_ids FROM upload_sessions
WHERE asset_id = ? AND user_id = ? AND status = 'pending' AND expires_at > ?`,
		assetID, userID, time.Now().UnixNano()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errExpired
	}
	if err != nil {
		return err
	}
	m := map[string]string{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	m[variant] = uploadID
	if _, err := tx.ExecContext(ctx,
		`UPDATE upload_sessions SET multipart_ids = ? WHERE asset_id = ? AND user_id = ?`,
		string(mustJSON(m)), assetID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) clearMultipartID(ctx context.Context, userID, assetID, variant string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var raw string
	err = tx.QueryRowContext(ctx,
		`SELECT multipart_ids FROM upload_sessions WHERE asset_id = ? AND user_id = ?`,
		assetID, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	m := map[string]string{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	delete(m, variant)
	if _, err := tx.ExecContext(ctx,
		`UPDATE upload_sessions SET multipart_ids = ? WHERE asset_id = ? AND user_id = ?`,
		string(mustJSON(m)), assetID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) assetByID(ctx context.Context, userID, assetID string) (AssetRow, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, seq, key_envelope, manifest, deleted, deleted_at, replication_status
FROM assets WHERE id = ? AND user_id = ?`, assetID, userID)
	if err != nil {
		return AssetRow{}, err
	}
	out, err := scanSQLiteAssets(rows)
	rows.Close()
	if err != nil {
		return AssetRow{}, err
	}
	if len(out) == 0 {
		return AssetRow{}, errUnauthorized
	}
	if err := s.hydrateAssetResources(ctx, out); err != nil {
		return AssetRow{}, err
	}
	return out[0], nil
}

func (s *sqliteStore) convertAssetToPlaintext(ctx context.Context, userID, assetID string, manifest map[string]any, resources []Resource) (int64, []string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()

	var keyEnvelope string
	var existingSeq int64
	err = tx.QueryRowContext(ctx, `SELECT key_envelope, seq FROM assets WHERE id = ? AND user_id = ?`, assetID, userID).
		Scan(&keyEnvelope, &existingSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errUnauthorized
	}
	if err != nil {
		return 0, nil, err
	}
	if keyEnvelope == "" {
		return existingSeq, nil, tx.Commit()
	}

	rrows, err := tx.QueryContext(ctx, `SELECT object_key, ciphertext_size FROM asset_resources WHERE asset_id = ?`, assetID)
	if err != nil {
		return 0, nil, err
	}
	var oldKeys []string
	var oldBytes, oldCount int64
	for rrows.Next() {
		var k string
		var sz int64
		if err := rrows.Scan(&k, &sz); err != nil {
			rrows.Close()
			return 0, nil, err
		}
		oldKeys = append(oldKeys, k)
		oldBytes += sz
		oldCount++
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return 0, nil, err
	}

	seq, err := s.nextSeqTx(ctx, tx, userID)
	if err != nil {
		return 0, nil, err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return 0, nil, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE assets SET key_envelope = '', manifest = ?, seq = ?, replication_status = 'unreplicated', replication_checked_at = NULL
WHERE id = ? AND user_id = ?`, string(manifestJSON), seq, assetID, userID); err != nil {
		return 0, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM asset_resources WHERE asset_id = ?`, assetID); err != nil {
		return 0, nil, err
	}
	var newBytes int64
	for _, r := range resources {
		newBytes += r.CiphertextSize
		if _, err := tx.ExecContext(ctx, `
INSERT INTO asset_resources (asset_id, variant, object_key, ciphertext_size, plaintext_sha256)
VALUES (?, ?, ?, ?, NULLIF(?, ''))`,
			assetID, r.Variant, r.ObjectKey, r.CiphertextSize, r.PlaintextSHA); err != nil {
			return 0, nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE quota_usage SET
	stored_bytes = MAX(0, stored_bytes - ? + ?),
	object_count = MAX(0, object_count - ? + ?)
WHERE user_id = ?`, oldBytes, newBytes, oldCount, int64(len(resources)), userID); err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return seq, oldKeys, nil
}

func (s *sqliteStore) plaintextAssetsMissingLocation(ctx context.Context, afterID string, limit int) ([]plainLocationCandidate, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT a.user_id, a.id, a.seq, r.object_key, a.manifest
FROM assets a
JOIN asset_resources r ON r.asset_id = a.id AND r.variant = 'original'
WHERE a.deleted = 0
  AND a.key_envelope = ''
  AND a.id > ?
  AND (
    a.manifest NOT LIKE '%"latitude":%' OR
    a.manifest LIKE '%"latitude":null%' OR
    a.manifest NOT LIKE '%"longitude":%' OR
    a.manifest LIKE '%"longitude":null%'
  )
ORDER BY a.id ASC
LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []plainLocationCandidate
	for rows.Next() {
		var c plainLocationCandidate
		var mStr string
		if err := rows.Scan(&c.UserID, &c.AssetID, &c.Seq, &c.ObjectKey, &mStr); err != nil {
			return nil, err
		}
		if mStr != "" {
			_ = json.Unmarshal([]byte(mStr), &c.Manifest)
		}
		if c.Manifest == nil {
			c.Manifest = map[string]any{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *sqliteStore) updatePlaintextManifestLocation(ctx context.Context, userID, assetID string, manifest map[string]any) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	seq, err := s.nextSeqTx(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
UPDATE assets SET manifest = ?, seq = ?
WHERE id = ? AND user_id = ? AND key_envelope = ''`, string(manifestJSON), seq, assetID, userID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, errNotFound
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return seq, nil
}
