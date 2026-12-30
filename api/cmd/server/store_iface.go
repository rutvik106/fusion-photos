package main

import (
	"context"
	"strings"
	"time"
)

type plainLocationCandidate struct {
	UserID    string
	AssetID   string
	Seq       int64
	ObjectKey string
	Manifest  map[string]any
}

type userAuth struct {
	ID           string
	Email        string
	PasswordHash string
	Role         string
}

// dataStore abstracts all control-plane persistence across PostgreSQL (Docker/prod)
// and embedded SQLite (standalone single-binary self-hosting).
type dataStore interface {
	close()
	ping(ctx context.Context) error

	// Upload reservations & assets
	sessionsByClientRefs(ctx context.Context, userID string, refs []string) (map[string]clientRefSession, error)
	createOrReuseUploadSessions(ctx context.Context, userID string, fresh []sessionInput, reuse []reuseInput, quota int64) error
	objectKeyTaken(ctx context.Context, key string) (bool, error)
	getSessionForCompletion(ctx context.Context, assetID, userID string) (*sessionRow, error)
	commitAssetWithSession(ctx context.Context, userID, assetID, keyEnvelope string, manifest map[string]any, resources []Resource, sess *sessionRow) (int64, error)
	assetsSince(ctx context.Context, userID string, cursor int64, limit int) ([]AssetRow, int64, error)
	assetByID(ctx context.Context, userID, assetID string) (AssetRow, error)
	convertAssetToPlaintext(ctx context.Context, userID, assetID string, manifest map[string]any, resources []Resource) (int64, []string, error)
	plaintextAssetsMissingLocation(ctx context.Context, afterID string, limit int) ([]plainLocationCandidate, error)
	updatePlaintextManifestLocation(ctx context.Context, userID, assetID string, manifest map[string]any) (int64, error)
	resourceFor(ctx context.Context, userID, assetID, variant string) (string, error)

	// Users, passwords, sessions, pairing
	ensureUser(ctx context.Context, email string) (string, error)
	createUserWithPassword(ctx context.Context, email, passwordHash, role string) (string, error)
	getUserAuth(ctx context.Context, email string) (userAuth, error)
	updateUserPassword(ctx context.Context, userID, passwordHash string) error
	userCount(ctx context.Context) (int, error)
	createSession(ctx context.Context, userID string, ttl time.Duration) (string, error)
	emailFor(ctx context.Context, userID string) (string, error)
	roleFor(ctx context.Context, userID string) (string, error)
	userForToken(ctx context.Context, bearer string) (string, error)
	createPairingToken(ctx context.Context, userID, tokenHash string, expiresAt time.Time) error
	consumePairingToken(ctx context.Context, tokenHash string, now time.Time) (string, error)

	// OTP & throttling
	putOTP(ctx context.Context, email, codeHash string, expiresAt time.Time) error
	verifyOTP(ctx context.Context, email, codeHash string, now time.Time, maxAttempts int) (otpResult, error)
	bumpThrottle(ctx context.Context, key string, window time.Duration, limit int, now time.Time) (bool, error)
	pruneExpiredAuth(ctx context.Context, now time.Time) error

	// Replication & reconciliation
	assetsNeedingReplication(ctx context.Context, limit int) ([]replicaTarget, error)
	recordReplication(ctx context.Context, assetID string, verified map[string]int64, complete bool) error
	backupStatus(ctx context.Context, userID string) (backupStatus, error)
	expireStaleUploadSessions(ctx context.Context, now time.Time) ([]staleSession, error)

	// Export snapshots
	createExportSnapshot(ctx context.Context, userID string, ttl time.Duration) (exportSnapshot, error)
	listExportSnapshots(ctx context.Context, userID string, limit int) ([]exportSnapshot, error)
	getExportSnapshot(ctx context.Context, userID, id string) (exportSnapshot, error)
	exportPage(ctx context.Context, userID, snapshotID string, cursor int64, limit int) ([]AssetRow, int64, error)
	resourceForSnapshot(ctx context.Context, userID, snapshotID, assetID, variant string) (string, error)
	releaseExpiredExportSnapshots(ctx context.Context, now time.Time) (int64, error)

	// Vault & trash
	getVault(ctx context.Context, userID string) (*[]byte, error)
	putVault(ctx context.Context, userID string, wrapped []byte) error
	trashAsset(ctx context.Context, userID, assetID string) (time.Time, error)
	restoreAsset(ctx context.Context, userID, assetID string) error
	purgeExpiredTrash(ctx context.Context, before time.Time) ([]purgedAsset, error)

	// Multipart IDs
	getMultipartIDs(ctx context.Context, userID, assetID string) (map[string]string, error)
	setMultipartID(ctx context.Context, userID, assetID, variant, uploadID string) error
	clearMultipartID(ctx context.Context, userID, assetID, variant string) error
}

func openDataStore(ctx context.Context, dsn string) (dataStore, error) {
	trimmed := strings.TrimSpace(dsn)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		return newStore(ctx, trimmed)
	}
	path := strings.TrimPrefix(trimmed, "sqlite://")
	path = strings.TrimPrefix(path, "file:")
	return newSQLiteStore(ctx, path)
}
