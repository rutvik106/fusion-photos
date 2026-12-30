package main

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

const localStorageMarker = ".fusion-photos-storage"

type localStorageMarkerFile struct {
	Version   int       `json:"version"`
	StorageID string    `json:"storageId"`
	CreatedAt time.Time `json:"createdAt"`
}

// localMediaStore persists encrypted ciphertext objects on a local or portable drive.
// Clients still use short-lived signed URLs (matching S3 presigned URLs) so zero
// upload/download client code diverges between local drives and cloud buckets.
type localMediaStore struct {
	root          string
	signingSecret []byte
}

func newLocalMediaStore(root string, signingSecret []byte, initialize bool) (*localMediaStore, error) {
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("local storage path is required")
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return nil, err
	}
	if initialize {
		if err := initLocalStorageDir(abs); err != nil {
			return nil, err
		}
	}
	m := &localMediaStore{root: abs, signingSecret: signingSecret}
	if !initialize {
		if err := m.checkMounted(); err != nil {
			return m, nil // allow boot so UI can warn clearly about disconnected drive
		}
	}
	return m, nil
}

func initLocalStorageDir(root string) error {
	for _, sub := range []string{"", ".tmp", ".multipart"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o750); err != nil {
			return fmt.Errorf("prepare storage directory %s: %w", root, err)
		}
	}
	markerPath := filepath.Join(root, localStorageMarker)
	if _, err := os.Stat(markerPath); errors.Is(err, os.ErrNotExist) {
		payload, _ := json.MarshalIndent(localStorageMarkerFile{
			Version:   1,
			StorageID: uuid.NewString(),
			CreatedAt: time.Now().UTC(),
		}, "", "  ")
		if err := os.WriteFile(markerPath, payload, 0o600); err != nil {
			return fmt.Errorf("write storage marker: %w", err)
		}
	} else if err != nil {
		return err
	}
	return nil
}

// checkMounted verifies both that the storage directory exists and that its marker file
// is readable. This catches unplugged portable drives even if the OS leaves an empty mount
// folder behind (such as /Volumes/<Drive> or /mnt/<Drive>), preventing silent boot-disk writes.
func (m *localMediaStore) checkMounted() error {
	info, err := os.Stat(m.root)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: %s", errStorageUnavailable, m.root)
	}
	if _, err := os.Stat(filepath.Join(m.root, localStorageMarker)); err != nil {
		return fmt.Errorf("%w: storage marker missing at %s (drive disconnected or uninitialized)", errStorageUnavailable, m.root)
	}
	return nil
}

func (m *localMediaStore) mode() string { return "local" }

func (m *localMediaStore) describe(context.Context) storageInfo {
	out := storageInfo{
		Mode:              "local",
		Location:          m.root,
		Available:         false,
		ReplicaConfigured: false,
	}
	if err := m.checkMounted(); err != nil {
		out.Error = err.Error()
		return out
	}
	total, free, err := fsSpace(m.root)
	if err == nil {
		out.TotalBytes = total
		out.FreeBytes = free
	}
	out.Available = true
	return out
}

func (m *localMediaStore) safeObjectPath(key string) (string, error) {
	if isPlaintextObjectKey(key) {
		relOS := filepath.FromSlash(key)
		dst := filepath.Clean(filepath.Join(m.root, relOS))
		rel, err := filepath.Rel(m.root, dst)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return "", fmt.Errorf("invalid object path")
		}
		return dst, nil
	}
	parts := strings.Split(key, "/")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid object key")
	}
	for _, p := range parts[:2] {
		if _, err := uuid.Parse(p); err != nil {
			return "", fmt.Errorf("invalid object key prefix")
		}
	}
	if !allowedS3Variant(parts[2]) {
		return "", fmt.Errorf("invalid object variant")
	}
	return filepath.Join(m.root, "objects", parts[0], parts[1], parts[2]), nil
}

func (m *localMediaStore) safeMultipartDir(uploadID string) (string, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return "", fmt.Errorf("invalid multipart upload id")
	}
	return filepath.Join(m.root, ".multipart", uploadID), nil
}

type localSignedClaim struct {
	Op       string `json:"op"`
	Key      string `json:"key"`
	UploadID string `json:"uploadId,omitempty"`
	Part     int    `json:"part,omitempty"`
	Exp      int64  `json:"exp"`
}

func (m *localMediaStore) signToken(c localSignedClaim) (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, m.signingSecret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func (m *localMediaStore) verifyToken(token, wantOp string) (localSignedClaim, error) {
	var c localSignedClaim
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return c, fmt.Errorf("malformed token")
	}
	payload, sigStr := token[:dot], token[dot+1:]
	gotSig, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil {
		return c, fmt.Errorf("bad token signature")
	}
	mac := hmac.New(sha256.New, m.signingSecret)
	mac.Write([]byte(payload))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return c, fmt.Errorf("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return c, fmt.Errorf("bad token payload")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("bad token claims")
	}
	if c.Op != wantOp {
		return c, fmt.Errorf("token operation mismatch")
	}
	if time.Now().Unix() > c.Exp {
		return c, fmt.Errorf("signed URL expired")
	}
	return c, nil
}

func localURL(baseURL, op, tok string) string {
	path := "/v1/local-media/" + op + "?token=" + url.QueryEscape(tok)
	if baseURL == "" {
		return path
	}
	return strings.TrimRight(baseURL, "/") + path
}

func (m *localMediaStore) presignPut(baseURL, key string) (string, error) {
	if err := m.checkMounted(); err != nil {
		return "", err
	}
	if _, err := m.safeObjectPath(key); err != nil {
		return "", err
	}
	tok, err := m.signToken(localSignedClaim{
		Op:  "put",
		Key: key,
		Exp: time.Now().Add(signedURLTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	return localURL(baseURL, "put", tok), nil
}

func (m *localMediaStore) presignGet(baseURL, key string) (string, error) {
	if err := m.checkMounted(); err != nil {
		return "", err
	}
	if _, err := m.safeObjectPath(key); err != nil {
		return "", err
	}
	tok, err := m.signToken(localSignedClaim{
		Op:  "get",
		Key: key,
		Exp: time.Now().Add(signedURLTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	return localURL(baseURL, "get", tok), nil
}

func (m *localMediaStore) statObject(_ context.Context, key string) (int64, error) {
	if err := m.checkMounted(); err != nil {
		return 0, err
	}
	p, err := m.safeObjectPath(key)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (m *localMediaStore) openObjectRange(_ context.Context, key string, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, nil
	}
	if err := m.checkMounted(); err != nil {
		return nil, err
	}
	p, err := m.safeObjectPath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func (m *localMediaStore) createUploadID(_ context.Context, key string) (string, error) {
	if err := m.checkMounted(); err != nil {
		return "", err
	}
	if _, err := m.safeObjectPath(key); err != nil {
		return "", err
	}
	uploadID := uuid.NewString()
	dir, err := m.safeMultipartDir(uploadID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	return uploadID, nil
}

func (m *localMediaStore) presignPartPut(_ context.Context, baseURL, key, uploadID string, partNumber int) (string, error) {
	if err := m.checkMounted(); err != nil {
		return "", err
	}
	if _, err := m.safeObjectPath(key); err != nil {
		return "", err
	}
	if _, err := m.safeMultipartDir(uploadID); err != nil {
		return "", err
	}
	if partNumber <= 0 {
		return "", fmt.Errorf("invalid part number")
	}
	tok, err := m.signToken(localSignedClaim{
		Op:       "part",
		Key:      key,
		UploadID: uploadID,
		Part:     partNumber,
		Exp:      time.Now().Add(signedURLTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	return localURL(baseURL, "part", tok), nil
}

func partFileName(number int) string {
	return fmt.Sprintf("part-%05d", number)
}

func (m *localMediaStore) listUploadParts(_ context.Context, key, uploadID string) ([]mediaPart, error) {
	if err := m.checkMounted(); err != nil {
		return nil, err
	}
	if _, err := m.safeObjectPath(key); err != nil {
		return nil, err
	}
	dir, err := m.safeMultipartDir(uploadID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []mediaPart
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasPrefix(ent.Name(), "part-") {
			continue
		}
		num, err := strconv.Atoi(strings.TrimPrefix(ent.Name(), "part-"))
		if err != nil {
			continue
		}
		partPath := filepath.Join(dir, ent.Name())
		size, etag, err := fileMD5AndSize(partPath)
		if err != nil {
			return nil, err
		}
		out = append(out, mediaPart{PartNumber: num, ETag: etag, Size: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PartNumber < out[j].PartNumber })
	return out, nil
}

func (m *localMediaStore) completeMultipart(_ context.Context, key, uploadID string, parts []mediaCompletePart) (int64, error) {
	if err := m.checkMounted(); err != nil {
		return 0, err
	}
	dst, err := m.safeObjectPath(key)
	if err != nil {
		return 0, err
	}
	dir, err := m.safeMultipartDir(uploadID)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return 0, err
	}
	tmpDir := filepath.Join(m.root, ".tmp")
	_ = os.MkdirAll(tmpDir, 0o750)
	tmpFile, err := os.CreateTemp(tmpDir, "mp-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	sorted := append([]mediaCompletePart(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })

	buf := make([]byte, 256*1024)
	var total int64
	for _, p := range sorted {
		partPath := filepath.Join(dir, partFileName(p.PartNumber))
		if p.ETag != "" {
			_, actualETag, err := fileMD5AndSize(partPath)
			if err != nil {
				return 0, err
			}
			if strings.Trim(p.ETag, "\"") != strings.Trim(actualETag, "\"") {
				return 0, fmt.Errorf("part %d ETag mismatch", p.PartNumber)
			}
		}
		pf, err := os.Open(partPath)
		if err != nil {
			return 0, err
		}
		n, copyErr := io.CopyBuffer(tmpFile, pf, buf)
		_ = pf.Close()
		if copyErr != nil {
			return 0, copyErr
		}
		total += n
	}
	if err := tmpFile.Sync(); err != nil {
		return 0, err
	}
	if err := tmpFile.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return 0, err
	}
	cleanupTmp = false
	_ = os.RemoveAll(dir)
	return total, nil
}

func (m *localMediaStore) abortMultipart(_ context.Context, _ string, uploadID string) error {
	if err := m.checkMounted(); err != nil {
		return err
	}
	dir, err := m.safeMultipartDir(uploadID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (m *localMediaStore) putObject(_ context.Context, key string, r io.Reader, _ int64) error {
	if err := m.checkMounted(); err != nil {
		return err
	}
	dst, err := m.safeObjectPath(key)
	if err != nil {
		return err
	}
	_, err = m.writeBodyAtomic(r, dst)
	return err
}

func (m *localMediaStore) deleteObject(_ context.Context, key string) error {
	if err := m.checkMounted(); err != nil {
		return err
	}
	p, err := m.safeObjectPath(key)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Prune empty intermediate folders (e.g. Photos/2026/2026-12 or .fusion-thumbs/<asset>).
	for dir := filepath.Dir(p); dir != m.root && strings.HasPrefix(dir, m.root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if remErr := os.Remove(dir); remErr != nil {
			break
		}
	}
	return nil
}

func (m *localMediaStore) replicaConfigured() bool   { return false }
func (m *localMediaStore) replicaBucketName() string { return "" }
func (m *localMediaStore) verifyReplica(context.Context, string, int64) error {
	return errReplicaUnconfigured
}

func fileMD5AndSize(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := md5.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, `"` + hex.EncodeToString(h.Sum(nil)) + `"`, nil
}

func (m *localMediaStore) writeBodyAtomic(r io.Reader, dstPath string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o750); err != nil {
		return "", err
	}
	tmpDir := filepath.Join(m.root, ".tmp")
	_ = os.MkdirAll(tmpDir, 0o750)
	tmpFile, err := os.CreateTemp(tmpDir, "obj-*")
	if err != nil {
		return "", err
	}
	tmpName := tmpFile.Name()
	cleanup := true
	defer func() {
		_ = tmpFile.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := md5.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, h), r); err != nil {
		return "", err
	}
	if err := tmpFile.Sync(); err != nil {
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return "", err
	}
	cleanup = false
	return `"` + hex.EncodeToString(h.Sum(nil)) + `"`, nil
}

// ---- HTTP handlers for signed local object transfers ----

func writeLocalMediaCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Expose-Headers", "ETag, Content-Length")
}

func (s *server) handleLocalMediaOptions(w http.ResponseWriter, _ *http.Request) {
	writeLocalMediaCORS(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) activeLocalStore() (*localMediaStore, bool) {
	s.mu.RLock()
	m := s.media
	s.mu.RUnlock()
	lm, ok := m.(*localMediaStore)
	return lm, ok
}

func (s *server) handleLocalMediaPut(w http.ResponseWriter, r *http.Request) {
	writeLocalMediaCORS(w)
	lm, ok := s.activeLocalStore()
	if !ok {
		writeErr(w, http.StatusConflict, "wrong_backend", "local storage backend is not active")
		return
	}
	if err := lm.checkMounted(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
		return
	}
	claims, err := lm.verifyToken(r.URL.Query().Get("token"), "put")
	if err != nil {
		writeErr(w, http.StatusForbidden, "bad_signature", err.Error())
		return
	}
	dst, err := lm.safeObjectPath(claims.Key)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_key", err.Error())
		return
	}
	etag, err := lm.writeBodyAtomic(r.Body, dst)
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			writeErr(w, http.StatusInsufficientStorage, "insufficient_storage", "target storage drive is full")
			return
		}
		writeErr(w, http.StatusInternalServerError, "storage_io", err.Error())
		return
	}
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

func (s *server) handleLocalMediaPart(w http.ResponseWriter, r *http.Request) {
	writeLocalMediaCORS(w)
	lm, ok := s.activeLocalStore()
	if !ok {
		writeErr(w, http.StatusConflict, "wrong_backend", "local storage backend is not active")
		return
	}
	if err := lm.checkMounted(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
		return
	}
	claims, err := lm.verifyToken(r.URL.Query().Get("token"), "part")
	if err != nil {
		writeErr(w, http.StatusForbidden, "bad_signature", err.Error())
		return
	}
	dir, err := lm.safeMultipartDir(claims.UploadID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_upload", err.Error())
		return
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		writeErr(w, http.StatusNotFound, "not_found", "multipart upload missing or aborted")
		return
	}
	dst := filepath.Join(dir, partFileName(claims.Part))
	etag, err := lm.writeBodyAtomic(r.Body, dst)
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			writeErr(w, http.StatusInsufficientStorage, "insufficient_storage", "target storage drive is full")
			return
		}
		writeErr(w, http.StatusInternalServerError, "storage_io", err.Error())
		return
	}
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

func (s *server) handleLocalMediaGet(w http.ResponseWriter, r *http.Request) {
	writeLocalMediaCORS(w)
	lm, ok := s.activeLocalStore()
	if !ok {
		writeErr(w, http.StatusConflict, "wrong_backend", "local storage backend is not active")
		return
	}
	if err := lm.checkMounted(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
		return
	}
	claims, err := lm.verifyToken(r.URL.Query().Get("token"), "get")
	if err != nil {
		writeErr(w, http.StatusForbidden, "bad_signature", err.Error())
		return
	}
	src, err := lm.safeObjectPath(claims.Key)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_key", err.Error())
		return
	}
	f, err := os.Open(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "object not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "storage_io", err.Error())
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "storage_io", err.Error())
		return
	}
	w.Header().Set("Content-Type", contentTypeForKey(src))
	http.ServeContent(w, r, filepath.Base(src), info.ModTime(), f)
}
