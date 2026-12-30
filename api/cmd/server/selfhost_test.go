package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSQLiteStoreFullLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fusion.db")
	st, err := newSQLiteStore(ctx, dbPath)
	if err != nil {
		t.Fatalf("newSQLiteStore: %v", err)
	}
	defer st.close()

	hash, err := hashPassword("my-secret-passphrase-123")
	if err != nil {
		t.Fatalf("hashPassword: %v", err)
	}
	uid, err := st.createUserWithPassword(ctx, "owner@example.com", hash, "admin")
	if err != nil {
		t.Fatalf("createUserWithPassword: %v", err)
	}
	uAuth, err := st.getUserAuth(ctx, "owner@example.com")
	if err != nil || !verifyPassword("my-secret-passphrase-123", uAuth.PasswordHash) || uAuth.Role != "admin" {
		t.Fatalf("getUserAuth mismatch: %+v err=%v", uAuth, err)
	}
	if verifyPassword("wrong-password", uAuth.PasswordHash) {
		t.Fatal("wrong password must be rejected")
	}

	// Single-use pairing token
	pairSum := sha256.Sum256([]byte("pair-secret-1"))
	pairHex := hex.EncodeToString(pairSum[:])
	if err := st.createPairingToken(ctx, uid, pairHex, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("createPairingToken: %v", err)
	}
	gotUID, err := st.consumePairingToken(ctx, pairHex, time.Now())
	if err != nil || gotUID != uid {
		t.Fatalf("consumePairingToken: got (%q, %v) want %q", gotUID, err, uid)
	}
	if _, err := st.consumePairingToken(ctx, pairHex, time.Now()); !errors.Is(err, errUnauthorized) {
		t.Fatalf("reused pairing token must fail, got %v", err)
	}

	// Upload session + commit + sync + snapshot + trash
	assetID := uuid.NewString()
	sessID := uuid.NewString()
	sizes := map[string]int64{"original": 100, "manifest": 6}
	if err := st.createOrReuseUploadSessions(ctx, uid, []sessionInput{{
		id:            sessID,
		assetID:       assetID,
		clientRef:     "android:1:100:1",
		expectedSizes: sizes,
		reservedBytes: 106,
		expiresAt:     time.Now().Add(time.Hour),
	}}, nil, 1024); err != nil {
		t.Fatalf("createOrReuseUploadSessions: %v", err)
	}
	sess, err := st.getSessionForCompletion(ctx, assetID, uid)
	if err != nil {
		t.Fatalf("getSessionForCompletion: %v", err)
	}
	seq, err := st.commitAssetWithSession(ctx, uid, assetID, "env-1", map[string]any{"headerB64": "aGk=", "blobB64": "YmxvYg=="}, []Resource{{
		Variant:        "original",
		ObjectKey:      objectKey(uid, assetID, "original"),
		CiphertextSize: 100,
	}}, sess)
	if err != nil || seq != 1 {
		t.Fatalf("commitAssetWithSession: seq=%d err=%v", seq, err)
	}

	rows, nextCur, err := st.assetsSince(ctx, uid, 0, 50)
	if err != nil || len(rows) != 1 || nextCur != 1 {
		t.Fatalf("assetsSince: len=%d cur=%d err=%v", len(rows), nextCur, err)
	}
	snap, err := st.createExportSnapshot(ctx, uid, time.Hour)
	if err != nil || snap.AssetCount != 1 || snap.ByteTotal != 100 {
		t.Fatalf("createExportSnapshot: %+v err=%v", snap, err)
	}

	if _, err := st.trashAsset(ctx, uid, assetID); err != nil {
		t.Fatalf("trashAsset: %v", err)
	}
	if _, err := st.resourceFor(ctx, uid, assetID, "original"); !errors.Is(err, errUnauthorized) {
		t.Fatalf("trashed resourceFor must deny access, got %v", err)
	}
	if _, err := st.resourceForSnapshot(ctx, uid, snap.ID, assetID, "original"); err != nil {
		t.Fatalf("snapshot resource must remain accessible after trash: %v", err)
	}
	if err := st.restoreAsset(ctx, uid, assetID); err != nil {
		t.Fatalf("restoreAsset: %v", err)
	}
	if _, err := st.resourceFor(ctx, uid, assetID, "original"); err != nil {
		t.Fatalf("restored resourceFor failed: %v", err)
	}
}

func TestLocalMediaStoreSingleAndMultipartAndDisconnectGuard(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "portable-drive")
	lm, err := newLocalMediaStore(root, []byte("test-signing-secret-32-bytes-long"), true)
	if err != nil {
		t.Fatalf("newLocalMediaStore: %v", err)
	}

	uid := uuid.NewString()
	aid := uuid.NewString()
	key := objectKey(uid, aid, "original")

	// Path traversal / invalid key must fail
	if _, err := lm.presignPut("http://localhost:8080", "../etc/passwd"); err == nil {
		t.Fatal("expected invalid object key error")
	}

	// Multipart upload
	uploadID, err := lm.createUploadID(ctx, key)
	if err != nil {
		t.Fatalf("createUploadID: %v", err)
	}
	part1 := bytes.Repeat([]byte("A"), 128)
	part2 := bytes.Repeat([]byte("B"), 64)
	dir, _ := lm.safeMultipartDir(uploadID)
	etag1, err := lm.writeBodyAtomic(bytes.NewReader(part1), filepath.Join(dir, partFileName(1)))
	if err != nil {
		t.Fatalf("write part1: %v", err)
	}
	etag2, err := lm.writeBodyAtomic(bytes.NewReader(part2), filepath.Join(dir, partFileName(2)))
	if err != nil {
		t.Fatalf("write part2: %v", err)
	}
	listed, err := lm.listUploadParts(ctx, key, uploadID)
	if err != nil || len(listed) != 2 {
		t.Fatalf("listUploadParts: len=%d err=%v", len(listed), err)
	}
	finalSize, err := lm.completeMultipart(ctx, key, uploadID, []mediaCompletePart{
		{PartNumber: 2, ETag: etag2},
		{PartNumber: 1, ETag: etag1},
	})
	if err != nil || finalSize != 192 {
		t.Fatalf("completeMultipart: size=%d err=%v", finalSize, err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(root, "objects", uid, aid, "original"))
	if err != nil || !bytes.Equal(gotBytes, append(part1, part2...)) {
		t.Fatalf("assembled object mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Simulate unplugged portable drive by removing marker file
	if err := os.Remove(filepath.Join(root, localStorageMarker)); err != nil {
		t.Fatalf("remove marker: %v", err)
	}
	if _, err := lm.statObject(ctx, key); !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("expected errStorageUnavailable when marker missing, got %v", err)
	}
	if lm.describe(ctx).Available {
		t.Fatal("describe must report Available=false when marker is missing")
	}
}

func TestSetupWizardPasswordLoginAndLocalUploadHTTP(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	storageDir := filepath.Join(tmp, "drive", "FusionPhotos")

	st, err := openDataStore(ctx, "sqlite://"+filepath.Join(dataDir, "fusion.db"))
	if err != nil {
		t.Fatalf("openDataStore: %v", err)
	}
	defer st.close()

	cfg := Config{
		Addr:                ":8080",
		DataDir:             dataDir,
		QuotaBytes:          1 << 30,
		SessionExpiry:       24 * time.Hour,
		OTPTTL:              10 * time.Minute,
		OTPMaxAttempts:      5,
		OTPPerEmailLimit:    5,
		OTPPerEmailWindow:   15 * time.Minute,
		OTPPerIPLimit:       200,
		OTPPerIPWindow:      time.Hour,
		ReplicationInterval: time.Minute,
		ReconcileInterval:   time.Minute,
	}
	rc, cfgPath, err := loadOrInitRuntimeConfig(cfg)
	if err != nil {
		t.Fatalf("loadOrInitRuntimeConfig: %v", err)
	}
	srv := &server{
		cfg:     cfg,
		cfgPath: cfgPath,
		store:   st,
		media:   unconfiguredMediaStore{},
		mail:    logMailer{},
		pepper:  rc.OTPPepper,
		rc:      rc,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/server/info", srv.handleServerInfo)
	mux.HandleFunc("GET /v1/setup/drives", srv.setupOrAdmin(srv.handleSetupDrives))
	mux.HandleFunc("POST /v1/setup/complete", srv.handleSetupComplete)
	mux.HandleFunc("POST /v1/auth/login", srv.handlePasswordLogin)
	mux.HandleFunc("POST /v1/auth/pairing-code", srv.authed(srv.handleCreatePairingCode))
	mux.HandleFunc("POST /v1/auth/pair", srv.handlePairLogin)
	mux.HandleFunc("POST /v1/upload-session", srv.authed(srv.handleUploadSession))
	mux.HandleFunc("POST /v1/upload-session/complete", srv.authed(srv.handleUploadComplete))
	mux.HandleFunc("GET /v1/resource/{assetId}/{variant}", srv.authed(srv.handleResource))
	mux.HandleFunc("PUT /v1/local-media/put", srv.handleLocalMediaPut)
	mux.HandleFunc("GET /v1/local-media/get", srv.handleLocalMediaGet)

	ts := httptest.NewServer(mux)
	defer ts.Close()

	// 1. Server initially unconfigured
	res, err := http.Get(ts.URL + "/v1/server/info")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("server info failed: %v", err)
	}
	var info serverInfoResp
	_ = json.NewDecoder(res.Body).Decode(&info)
	res.Body.Close()
	if info.SetupCompleted {
		t.Fatal("expected SetupCompleted=false before setup")
	}

	// 2. Complete setup with local drive + owner password
	setupPayload := map[string]any{
		"serverName":  "Mac Mini Home",
		"email":       "home@example.com",
		"password":    "correct-horse-battery",
		"storageMode": "local",
		"localRoot":   storageDir,
	}
	raw, _ := json.Marshal(setupPayload)
	res, err = http.Post(ts.URL+"/v1/setup/complete", "application/json", bytes.NewReader(raw))
	if err != nil || res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("setup complete status=%d body=%s err=%v", res.StatusCode, b, err)
	}
	var setupOut struct {
		SessionToken string `json:"sessionToken"`
		UserID       string `json:"userId"`
	}
	_ = json.NewDecoder(res.Body).Decode(&setupOut)
	res.Body.Close()
	if setupOut.SessionToken == "" {
		t.Fatal("expected sessionToken from setup")
	}

	// 3. Re-running setup/complete must fail closed (409), and /setup/drives must require admin token
	res2, _ := http.Post(ts.URL+"/v1/setup/complete", "application/json", bytes.NewReader(raw))
	res2.Body.Close()
	if res2.StatusCode != http.StatusConflict {
		t.Fatalf("second setup/complete status=%d want 409", res2.StatusCode)
	}
	res3, _ := http.Get(ts.URL + "/v1/setup/drives")
	res3.Body.Close()
	if res3.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthed /setup/drives after setup status=%d want 401", res3.StatusCode)
	}

	// 4. Password login works
	loginBody, _ := json.Marshal(map[string]string{"email": "home@example.com", "password": "correct-horse-battery"})
	res4, err := http.Post(ts.URL+"/v1/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil || res4.StatusCode != 200 {
		t.Fatalf("password login failed: status=%d err=%v", res4.StatusCode, err)
	}
	var loginOut struct {
		SessionToken string `json:"sessionToken"`
	}
	_ = json.NewDecoder(res4.Body).Decode(&loginOut)
	res4.Body.Close()
	if loginOut.SessionToken == "" {
		t.Fatal("expected sessionToken from password login")
	}

	// 5. QR pairing code -> device login -> upload to local drive -> fetch back byte-exact
	reqPair, _ := http.NewRequest("POST", ts.URL+"/v1/auth/pairing-code", nil)
	reqPair.Header.Set("Authorization", "Bearer "+loginOut.SessionToken)
	pairRes, err := http.DefaultClient.Do(reqPair)
	if err != nil || pairRes.StatusCode != 200 {
		t.Fatalf("create pairing code failed: %v", err)
	}
	var pairCode struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(pairRes.Body).Decode(&pairCode)
	pairRes.Body.Close()

	pairBody, _ := json.Marshal(map[string]string{"code": pairCode.Code})
	pairLoginRes, err := http.Post(ts.URL+"/v1/auth/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil || pairLoginRes.StatusCode != 200 {
		t.Fatalf("pair login failed: %v", err)
	}
	var devSession struct {
		SessionToken string `json:"sessionToken"`
	}
	_ = json.NewDecoder(pairLoginRes.Body).Decode(&devSession)
	pairLoginRes.Body.Close()

	// Upload session against local drive
	ciphertext := []byte("encrypted-photo-payload-bytes")
	sessReqBody, _ := json.Marshal(map[string]any{
		"items": []any{map[string]any{
			"originalSize":   20,
			"assetIdClient":  "android:99:20:1000",
			"encryptedSizes": map[string]int64{"original": int64(len(ciphertext)), "manifest": 6},
		}},
	})
	reqSess, _ := http.NewRequest("POST", ts.URL+"/v1/upload-session", bytes.NewReader(sessReqBody))
	reqSess.Header.Set("Authorization", "Bearer "+devSession.SessionToken)
	sessRes, err := http.DefaultClient.Do(reqSess)
	if err != nil || sessRes.StatusCode != 200 {
		t.Fatalf("upload-session failed: %v", err)
	}
	var sessOut struct {
		Items []struct {
			AssetID string            `json:"assetId"`
			Keys    map[string]string `json:"keys"`
			PutURLs map[string]string `json:"putUrls"`
		} `json:"items"`
	}
	_ = json.NewDecoder(sessRes.Body).Decode(&sessOut)
	sessRes.Body.Close()
	putURL := sessOut.Items[0].PutURLs["original"]
	if !strings.HasPrefix(putURL, ts.URL+"/v1/local-media/put") {
		t.Fatalf("unexpected local putURL: %q", putURL)
	}

	// PUT ciphertext directly to signed local URL
	putReq, _ := http.NewRequest("PUT", putURL, bytes.NewReader(ciphertext))
	putRes, err := http.DefaultClient.Do(putReq)
	if err != nil || putRes.StatusCode != 200 {
		t.Fatalf("local media PUT failed: %v", err)
	}
	putRes.Body.Close()

	// Tampered signed URL must fail with 403
	badPutReq, _ := http.NewRequest("PUT", putURL+"tamper", bytes.NewReader(ciphertext))
	badPutRes, _ := http.DefaultClient.Do(badPutReq)
	badPutRes.Body.Close()
	if badPutRes.StatusCode != http.StatusForbidden {
		t.Fatalf("tampered local URL status=%d want 403", badPutRes.StatusCode)
	}

	// Complete upload & download back
	compBody, _ := json.Marshal(map[string]any{
		"items": []any{map[string]any{
			"assetId":     sessOut.Items[0].AssetID,
			"keyEnvelope": "env-test",
			"manifest":    map[string]string{"headerB64": "aGk=", "blobB64": "YmxvYg=="},
			"resources": []any{map[string]any{
				"variant":        "original",
				"objectKey":      sessOut.Items[0].Keys["original"],
				"ciphertextSize": len(ciphertext),
			}},
		}},
	})
	reqComp, _ := http.NewRequest("POST", ts.URL+"/v1/upload-session/complete", bytes.NewReader(compBody))
	reqComp.Header.Set("Authorization", "Bearer "+devSession.SessionToken)
	compRes, err := http.DefaultClient.Do(reqComp)
	if err != nil || compRes.StatusCode != 200 {
		t.Fatalf("complete failed: %v", err)
	}
	compRes.Body.Close()

	reqRes, _ := http.NewRequest("GET", ts.URL+"/v1/resource/"+sessOut.Items[0].AssetID+"/original", nil)
	reqRes.Header.Set("Authorization", "Bearer "+devSession.SessionToken)
	resRes, err := http.DefaultClient.Do(reqRes)
	if err != nil || resRes.StatusCode != 200 {
		t.Fatalf("resource get URL failed: %v", err)
	}
	var resOut struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(resRes.Body).Decode(&resOut)
	resRes.Body.Close()

	dlRes, err := http.Get(resOut.URL)
	if err != nil || dlRes.StatusCode != 200 {
		t.Fatalf("local media GET failed: %v", err)
	}
	got, _ := io.ReadAll(dlRes.Body)
	dlRes.Body.Close()
	if !bytes.Equal(got, ciphertext) {
		t.Fatalf("downloaded ciphertext mismatch: got %q want %q", got, ciphertext)
	}
}

func TestPlaintextReadableBackupAndEncryptionToggle(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	storageDir := filepath.Join(tmp, "drive", "FusionPhotos")

	st, err := openDataStore(ctx, "sqlite://"+filepath.Join(dataDir, "fusion.db"))
	if err != nil {
		t.Fatalf("openDataStore: %v", err)
	}
	defer st.close()

	cfg := Config{
		Addr:                ":8080",
		DataDir:             dataDir,
		QuotaBytes:          1 << 30,
		SessionExpiry:       24 * time.Hour,
		OTPTTL:              10 * time.Minute,
		OTPMaxAttempts:      5,
		OTPPerEmailLimit:    5,
		OTPPerEmailWindow:   15 * time.Minute,
		OTPPerIPLimit:       200,
		OTPPerIPWindow:      time.Hour,
		ReplicationInterval: time.Minute,
		ReconcileInterval:   time.Minute,
	}
	rc, cfgPath, err := loadOrInitRuntimeConfig(cfg)
	if err != nil {
		t.Fatalf("loadOrInitRuntimeConfig: %v", err)
	}
	srv := &server{
		cfg:     cfg,
		cfgPath: cfgPath,
		store:   st,
		media:   unconfiguredMediaStore{},
		mail:    logMailer{},
		pepper:  rc.OTPPepper,
		rc:      rc,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/server/info", srv.handleServerInfo)
	mux.HandleFunc("POST /v1/setup/complete", srv.handleSetupComplete)
	mux.HandleFunc("PUT /v1/admin/encryption", srv.adminOnly(srv.handleAdminUpdateEncryption))
	mux.HandleFunc("POST /v1/upload-session", srv.authed(srv.handleUploadSession))
	mux.HandleFunc("POST /v1/upload-session/complete", srv.authed(srv.handleUploadComplete))
	mux.HandleFunc("GET /v1/sync/changes", srv.authed(srv.handleSync))
	mux.HandleFunc("GET /v1/resource/{assetId}/{variant}", srv.authed(srv.handleResource))
	mux.HandleFunc("PUT /v1/local-media/put", srv.handleLocalMediaPut)
	mux.HandleFunc("GET /v1/local-media/get", srv.handleLocalMediaGet)

	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Complete setup with default settings (encryption disabled by default).
	setupRaw, _ := json.Marshal(map[string]any{
		"serverName":  "Home Box",
		"email":       "novice@example.com",
		"password":    "my-strong-login-pass",
		"storageMode": "local",
		"localRoot":   storageDir,
	})
	res, err := http.Post(ts.URL+"/v1/setup/complete", "application/json", bytes.NewReader(setupRaw))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("setup complete failed: status=%d err=%v", res.StatusCode, err)
	}
	var setupOut struct {
		SessionToken string         `json:"sessionToken"`
		Server       serverInfoResp `json:"server"`
	}
	_ = json.NewDecoder(res.Body).Decode(&setupOut)
	res.Body.Close()
	if setupOut.Server.EncryptionEnabled {
		t.Fatal("expected EncryptionEnabled=false by default")
	}

	// Reserve two unencrypted files with identical filenames in the same batch; second must disambiguate.
	photoBytes := []byte("JPEG-PLAIN-BYTES-1")
	photo2Bytes := []byte("JPEG-PLAIN-BYTES-2")
	thumbBytes := []byte("THUMB-BYTES")
	captured := time.Date(2026, 7, 14, 10, 30, 0, 0, time.UTC)
	sessRaw, _ := json.Marshal(map[string]any{
		"items": []any{
			map[string]any{
				"originalSize":   len(photoBytes),
				"assetIdClient":  "plain-1",
				"plaintext":      true,
				"fileName":       "../unsafe/VacationPhoto.JPG",
				"mimeType":       "image/jpeg",
				"capturedAt":     captured.Format(time.RFC3339),
				"encryptedSizes": map[string]int64{"original": int64(len(photoBytes)), "thumbnail": int64(len(thumbBytes)), "manifest": 64},
			},
			map[string]any{
				"originalSize":   len(photo2Bytes),
				"assetIdClient":  "plain-2",
				"plaintext":      true,
				"fileName":       "VacationPhoto.JPG",
				"mimeType":       "image/jpeg",
				"capturedAt":     captured.Format(time.RFC3339),
				"encryptedSizes": map[string]int64{"original": int64(len(photo2Bytes)), "manifest": 64},
			},
		},
	})
	reqSess, _ := http.NewRequest("POST", ts.URL+"/v1/upload-session", bytes.NewReader(sessRaw))
	reqSess.Header.Set("Authorization", "Bearer "+setupOut.SessionToken)
	sessRes, err := http.DefaultClient.Do(reqSess)
	if err != nil || sessRes.StatusCode != 200 {
		t.Fatalf("plaintext upload-session failed: %v status=%d", err, sessRes.StatusCode)
	}
	var sessOut struct {
		Items []struct {
			AssetID string            `json:"assetId"`
			Keys    map[string]string `json:"keys"`
			PutURLs map[string]string `json:"putUrls"`
		} `json:"items"`
	}
	_ = json.NewDecoder(sessRes.Body).Decode(&sessOut)
	sessRes.Body.Close()

	key1 := sessOut.Items[0].Keys["original"]
	key2 := sessOut.Items[1].Keys["original"]
	thumbKey := sessOut.Items[0].Keys["thumbnail"]
	wantPrefix := "Photos/" + dateSubdir(captured.Format(time.RFC3339)) + "/"
	if key1 != wantPrefix+"VacationPhoto.jpg" {
		t.Fatalf("unexpected readable key1: %q", key1)
	}
	if !strings.HasPrefix(key2, wantPrefix+"VacationPhoto-") || !strings.HasSuffix(key2, ".jpg") || key2 == key1 {
		t.Fatalf("expected collision-disambiguated key2, got %q", key2)
	}
	if !strings.HasPrefix(thumbKey, ".fusion-thumbs/") || !strings.HasSuffix(thumbKey, "/thumbnail.jpg") {
		t.Fatalf("unexpected thumbKey: %q", thumbKey)
	}

	// PUT plain files directly to local storage URLs.
	for url, body := range map[string][]byte{
		sessOut.Items[0].PutURLs["original"]:  photoBytes,
		sessOut.Items[0].PutURLs["thumbnail"]: thumbBytes,
		sessOut.Items[1].PutURLs["original"]:  photo2Bytes,
	} {
		putReq, _ := http.NewRequest("PUT", url, bytes.NewReader(body))
		putRes, err := http.DefaultClient.Do(putReq)
		if err != nil || putRes.StatusCode != 200 {
			t.Fatalf("PUT %s failed: status=%d err=%v", url, putRes.StatusCode, err)
		}
		putRes.Body.Close()
	}

	// Complete uploads with keyEnvelope="" and plaintext manifests.
	compRaw, _ := json.Marshal(map[string]any{
		"items": []any{
			map[string]any{
				"assetId":     sessOut.Items[0].AssetID,
				"keyEnvelope": "",
				"manifest": map[string]any{
					"mode":     "plaintext",
					"fileName": "VacationPhoto.JPG",
					"mimeType": "image/jpeg",
				},
				"resources": []any{
					map[string]any{"variant": "original", "objectKey": key1, "ciphertextSize": len(photoBytes)},
					map[string]any{"variant": "thumbnail", "objectKey": thumbKey, "ciphertextSize": len(thumbBytes)},
				},
			},
			map[string]any{
				"assetId":     sessOut.Items[1].AssetID,
				"keyEnvelope": "",
				"manifest": map[string]any{
					"mode":     "plaintext",
					"fileName": "VacationPhoto.JPG",
					"mimeType": "image/jpeg",
				},
				"resources": []any{
					map[string]any{"variant": "original", "objectKey": key2, "ciphertextSize": len(photo2Bytes)},
				},
			},
		},
	})
	reqComp, _ := http.NewRequest("POST", ts.URL+"/v1/upload-session/complete", bytes.NewReader(compRaw))
	reqComp.Header.Set("Authorization", "Bearer "+setupOut.SessionToken)
	compRes, err := http.DefaultClient.Do(reqComp)
	if err != nil || compRes.StatusCode != 200 {
		b, _ := io.ReadAll(compRes.Body)
		t.Fatalf("plaintext complete failed: status=%d body=%s err=%v", compRes.StatusCode, b, err)
	}
	compRes.Body.Close()

	// Verify actual files exist cleanly inside <localRoot>/Photos/... directly on disk!
	diskBytes, err := os.ReadFile(filepath.Join(storageDir, filepath.FromSlash(key1)))
	if err != nil || !bytes.Equal(diskBytes, photoBytes) {
		t.Fatalf("file missing or unreadable on disk (%s): err=%v", key1, err)
	}
	diskBytes2, err := os.ReadFile(filepath.Join(storageDir, filepath.FromSlash(key2)))
	if err != nil || !bytes.Equal(diskBytes2, photo2Bytes) {
		t.Fatalf("second file missing on disk (%s): err=%v", key2, err)
	}

	// GET local-media serves image/jpeg Content-Type for readable files.
	reqRes, _ := http.NewRequest("GET", ts.URL+"/v1/resource/"+sessOut.Items[0].AssetID+"/original", nil)
	reqRes.Header.Set("Authorization", "Bearer "+setupOut.SessionToken)
	resRes, _ := http.DefaultClient.Do(reqRes)
	var getInfo struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(resRes.Body).Decode(&getInfo)
	resRes.Body.Close()
	dl, err := http.Get(getInfo.URL)
	if err != nil || dl.StatusCode != 200 {
		t.Fatalf("GET readable photo failed: %v", err)
	}
	dl.Body.Close()
	if ct := dl.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type=%q want image/jpeg", ct)
	}

	// Attempting to enable encryption via admin endpoint is rejected now that all backups use standard storage.
	encRaw, _ := json.Marshal(map[string]any{"encryptionEnabled": true})
	reqEnc, _ := http.NewRequest("PUT", ts.URL+"/v1/admin/encryption", bytes.NewReader(encRaw))
	reqEnc.Header.Set("Authorization", "Bearer "+setupOut.SessionToken)
	encRes, err := http.DefaultClient.Do(reqEnc)
	if err != nil || encRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting encryption opt-in, got status=%d err=%v", encRes.StatusCode, err)
	}
	encRes.Body.Close()
}

func TestDecryptMigrateLegacyEncryptedAsset(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "fusion.db")
	st, err := newSQLiteStore(ctx, dbPath)
	if err != nil {
		t.Fatalf("newSQLiteStore: %v", err)
	}
	defer st.close()

	storageDir := filepath.Join(tmpDir, "drive")
	lm, err := newLocalMediaStore(storageDir, []byte("test-signing-secret-32-bytes-long"), true)
	if err != nil {
		t.Fatalf("newLocalMediaStore: %v", err)
	}
	rc := runtimeConfig{
		Version:        1,
		SetupCompleted: true,
		ServerName:     "TestBox",
		StorageMode:    "local",
		LocalRoot:      storageDir,
		SigningSecret:  "test-signing-secret-32-bytes-long",
	}
	srv := &server{
		cfg:     Config{QuotaBytes: 1 << 30, SessionExpiry: time.Hour},
		cfgPath: filepath.Join(tmpDir, "cfg.json"),
		store:   st,
		media:   lm,
		mail:    logMailer{},
		pepper:  "pepper",
		rc:      rc,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/me", srv.authed(srv.handleMe))
	mux.HandleFunc("GET /v1/backup/status", srv.authed(srv.handleBackupStatus))
	mux.HandleFunc("POST /v1/assets/{assetId}/decrypt-migrate", srv.authed(srv.handleAssetDecryptMigrate))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	passHash, _ := hashPassword("super-secret-pass-123")
	uid, _ := st.createUserWithPassword(ctx, "owner@example.com", passHash, "admin")
	tok, _ := st.createSession(ctx, uid, time.Hour)
	_ = st.putVault(ctx, uid, []byte(`{"passphrase":{"kdfSalt":"s","wrapped":"w","v":1}}`))

	// Seed one legacy encrypted asset and ciphertext object on disk.
	assetID := uuid.NewString()
	sessID := uuid.NewString()
	oldKey := objectKey(uid, assetID, "original")
	oldThumb := objectKey(uid, assetID, "thumbnail")
	_ = lm.putObject(ctx, oldKey, bytes.NewReader([]byte("CIPHER-ORIG")), 11)
	_ = lm.putObject(ctx, oldThumb, bytes.NewReader([]byte("CIPHER-THUMB")), 12)
	_ = st.createOrReuseUploadSessions(ctx, uid, []sessionInput{{
		id:            sessID,
		assetID:       assetID,
		clientRef:     "legacy-1",
		expectedSizes: map[string]int64{"original": 11, "thumbnail": 12, "manifest": 8},
		reservedBytes: 31,
		expiresAt:     time.Now().Add(time.Hour),
	}}, nil, 1<<30)
	sess, _ := st.getSessionForCompletion(ctx, assetID, uid)
	_, err = st.commitAssetWithSession(ctx, uid, assetID, "enc-env", map[string]any{"headerB64": "aGk=", "blobB64": "YmxvYg=="}, []Resource{
		{Variant: "original", ObjectKey: oldKey, CiphertextSize: 11},
		{Variant: "thumbnail", ObjectKey: oldThumb, CiphertextSize: 12},
	}, sess)
	if err != nil {
		t.Fatalf("seed commit: %v", err)
	}

	// /v1/me reports hasVault=true and /v1/backup/status reports encryptedAssets=1.
	reqMe, _ := http.NewRequest("GET", ts.URL+"/v1/me", nil)
	reqMe.Header.Set("Authorization", "Bearer "+tok)
	meRes, _ := http.DefaultClient.Do(reqMe)
	var meOut struct {
		HasVault bool `json:"hasVault"`
	}
	_ = json.NewDecoder(meRes.Body).Decode(&meOut)
	meRes.Body.Close()
	if !meOut.HasVault {
		t.Fatal("expected hasVault=true in /v1/me")
	}

	// Migrate legacy encrypted photo to readable plaintext Photos/ file.
	origPlain := []byte("DECRYPTED-JPEG-BYTES")
	thumbPlain := []byte("DECRYPTED-THUMB")
	sum := sha256.Sum256(origPlain)
	shaHex := hex.EncodeToString(sum[:])

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("manifest", fmt.Sprintf(`{"fileName":"Memory.JPG","mimeType":"image/jpeg","capturedAt":"2026-06-01T12:00:00Z","originalSha256":"%s","originalSize":%d}`, shaHex, len(origPlain)))
	op, _ := mw.CreateFormFile("original", "Memory.JPG")
	_, _ = op.Write(origPlain)
	tp, _ := mw.CreateFormFile("thumbnail", "thumb.jpg")
	_, _ = tp.Write(thumbPlain)
	_ = mw.Close()

	reqMig, _ := http.NewRequest("POST", ts.URL+"/v1/assets/"+assetID+"/decrypt-migrate", &mpBuf)
	reqMig.Header.Set("Authorization", "Bearer "+tok)
	reqMig.Header.Set("Content-Type", mw.FormDataContentType())
	migRes, err := http.DefaultClient.Do(reqMig)
	if err != nil || migRes.StatusCode != 200 {
		b, _ := io.ReadAll(migRes.Body)
		t.Fatalf("decrypt-migrate failed: status=%d body=%s err=%v", migRes.StatusCode, b, err)
	}
	var migOut struct {
		OK   bool   `json:"ok"`
		Seq  int64  `json:"seq"`
		Path string `json:"path"`
	}
	_ = json.NewDecoder(migRes.Body).Decode(&migOut)
	migRes.Body.Close()
	if !migOut.OK || migOut.Seq <= 1 || !strings.HasPrefix(migOut.Path, "Photos/2026/2026-06/Memory") {
		t.Fatalf("unexpected migrate response: %+v", migOut)
	}

	gotBytes, err := os.ReadFile(filepath.Join(storageDir, filepath.FromSlash(migOut.Path)))
	if err != nil || !bytes.Equal(gotBytes, origPlain) {
		t.Fatalf("readable file mismatch at %s: err=%v", migOut.Path, err)
	}
	if _, err := lm.statObject(ctx, oldKey); err == nil {
		t.Fatal("expected old encrypted ciphertext object to be removed after migration")
	}

	bs, _ := st.backupStatus(ctx, uid)
	if bs.EncryptedAssets != 0 || bs.TotalAssets != 1 {
		t.Fatalf("expected encryptedAssets=0 total=1 after migration, got %+v", bs)
	}
}

func TestDefaultQuotaAllowsSelfHostedLibrariesBeyondTwoGiB(t *testing.T) {
	t.Setenv("QUOTA_BYTES", "")
	cfg := loadConfig()
	if cfg.QuotaBytes <= 10<<30 {
		t.Fatalf("expected default self-hosted QuotaBytes > 10 GiB, got %d", cfg.QuotaBytes)
	}
}

func TestPlaintextLocationBackfillAndUploadExtraction(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fusion.db")
	st, err := newSQLiteStore(ctx, dbPath)
	if err != nil {
		t.Fatalf("newSQLiteStore: %v", err)
	}
	defer st.close()

	storageDir := t.TempDir()
	lm, err := newLocalMediaStore(storageDir, []byte("test-secret-0123456789abcdef0123"), true)
	if err != nil {
		t.Fatalf("newLocalMediaStore: %v", err)
	}
	uid, err := st.ensureUser(ctx, "gps@example.com")
	if err != nil {
		t.Fatalf("ensureUser: %v", err)
	}

	jpg := buildTestJPEGWithGPS(t, binary.LittleEndian, 19, 4, 3360, "N", 72, 52, 3972, "E")
	assetID := uuid.NewString()
	sessID := uuid.NewString()
	objKey := "Photos/2026/2026-12/GPS_TEST.jpg"
	if err := lm.putObject(ctx, objKey, bytes.NewReader(jpg), int64(len(jpg))); err != nil {
		t.Fatalf("putObject: %v", err)
	}
	exp := map[string]int64{"original": int64(len(jpg)), "manifest": 120}
	if err := st.createOrReuseUploadSessions(ctx, uid, []sessionInput{{
		id:            sessID,
		assetID:       assetID,
		clientRef:     "gps-test-1",
		expectedSizes: exp,
		reservedBytes: int64(len(jpg)) + 120,
		expiresAt:     time.Now().Add(time.Hour),
		plaintext:     true,
		plannedKeys:   map[string]string{"original": objKey},
	}}, nil, 1<<30); err != nil {
		t.Fatalf("createUploadSession: %v", err)
	}
	sess, err := st.getSessionForCompletion(ctx, assetID, uid)
	if err != nil {
		t.Fatalf("getSessionForCompletion: %v", err)
	}
	seqBefore, err := st.commitAssetWithSession(ctx, uid, assetID, "", map[string]any{
		"mode":             "plaintext",
		"fileName":         "GPS_TEST.jpg",
		"mimeType":         "image/jpeg",
		"latitude":         nil,
		"longitude":        nil,
		"originalSize":     len(jpg),
		"originalSha256":   "abc",
		"clientAssetRef":   "gps-test-1",
		"previewAvailable": false,
	}, []Resource{{Variant: "original", ObjectKey: objKey, CiphertextSize: int64(len(jpg))}}, sess)
	if err != nil {
		t.Fatalf("commitAssetWithSession: %v", err)
	}

	srv := &server{store: st, media: lm}
	if n := srv.backfillPlaintextLocations(ctx); n != 1 {
		t.Fatalf("expected backfillPlaintextLocations to update 1 asset, got %d", n)
	}
	// Second run should be a no-op because manifest now carries valid coordinates.
	if n := srv.backfillPlaintextLocations(ctx); n != 0 {
		t.Fatalf("expected second backfill run to update 0 assets, got %d", n)
	}

	row, err := st.assetByID(ctx, uid, assetID)
	if err != nil {
		t.Fatalf("assetByID: %v", err)
	}
	if row.Seq <= seqBefore {
		t.Fatalf("expected seq to bump on backfill: before=%d after=%d", seqBefore, row.Seq)
	}
	lat, _ := row.Manifest["latitude"].(float64)
	lon, _ := row.Manifest["longitude"].(float64)
	if math.Abs(lat-19.0760) > 1e-4 || math.Abs(lon-72.8777) > 1e-4 {
		t.Fatalf("expected backfilled coordinates ~19.076,72.8777; got %v, %v", row.Manifest["latitude"], row.Manifest["longitude"])
	}
}
