package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// ---- cloud trash lifecycle ----
//
// Per plan: user-visible deletion creates a tombstone with a 30-day retention
// window; the scheduled purge job hard-deletes rows afterwards and best-effort
// deletes the S3 objects. Trash NEVER implies local-device deletion, and local
// cleanup NEVER implies cloud deletion (those live in the native clients).

const trashWindow = 30 * 24 * time.Hour

// POST /v1/assets/{assetId}/trash
func (s *server) handleAssetTrash(w http.ResponseWriter, r *http.Request, userID string) {
	assetID := r.PathValue("assetId")
	deletedAt, err := s.store.trashAsset(r.Context(), userID, assetID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "no such asset")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"purgeAfter": deletedAt.Add(trashWindow).UTC().Format(time.RFC3339),
	})
}

// POST /v1/assets/{assetId}/restore
func (s *server) handleAssetRestore(w http.ResponseWriter, r *http.Request, userID string) {
	assetID := r.PathValue("assetId")
	if err := s.store.restoreAsset(r.Context(), userID, assetID); err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "no such asset in trash")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type stagedPart struct {
	file   *os.File
	size   int64
	shaHex string
}

// POST /v1/assets/{assetId}/decrypt-migrate converts one legacy E2EE asset to standard readable
// Photos/ storage once a client unlocks and decrypts it locally.
func (s *server) handleAssetDecryptMigrate(w http.ResponseWriter, r *http.Request, userID string) {
	assetID := r.PathValue("assetId")
	asset, err := s.store.assetByID(r.Context(), userID, assetID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "no such asset")
		return
	}
	if asset.KeyEnvelope == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"seq":             asset.Seq,
			"path":            asset.Resources["original"].ObjectKey,
			"alreadyMigrated": true,
		})
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "multipart/form-data required")
		return
	}

	staged := map[string]*stagedPart{}
	defer func() {
		for _, p := range staged {
			if p.file != nil {
				name := p.file.Name()
				_ = p.file.Close()
				_ = os.Remove(name)
			}
		}
	}()

	var manifest map[string]any
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "invalid multipart stream")
			return
		}
		field := part.FormName()
		if field == "manifest" {
			raw, readErr := io.ReadAll(io.LimitReader(part, 1<<20))
			_ = part.Close()
			if readErr != nil || json.Unmarshal(raw, &manifest) != nil {
				writeErr(w, http.StatusBadRequest, "bad_request", "valid JSON manifest required")
				return
			}
			continue
		}
		if field != "original" && field != "preview" && field != "thumbnail" && field != "original_motion" {
			_ = part.Close()
			continue
		}
		if _, dup := staged[field]; dup {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, "bad_request", "duplicate part "+field)
			return
		}
		tmp, err := os.CreateTemp("", "fp-migrate-*")
		if err != nil {
			_ = part.Close()
			writeErr(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		h := sha256.New()
		maxBytes := int64(32 << 20)
		if field == "original" || field == "original_motion" {
			maxBytes = 2 << 30
		}
		n, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(part, maxBytes+1))
		_ = part.Close()
		if copyErr != nil || n > maxBytes {
			name := tmp.Name()
			_ = tmp.Close()
			_ = os.Remove(name)
			writeErr(w, http.StatusBadRequest, "bad_request", "failed reading "+field)
			return
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			name := tmp.Name()
			_ = tmp.Close()
			_ = os.Remove(name)
			writeErr(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		staged[field] = &stagedPart{file: tmp, size: n, shaHex: hex.EncodeToString(h.Sum(nil))}
	}

	if manifest == nil || staged["original"] == nil || staged["original"].size <= 0 {
		writeErr(w, http.StatusBadRequest, "bad_request", "manifest and non-empty original are required")
		return
	}
	wantSHA, _ := manifest["originalSha256"].(string)
	if strings.TrimSpace(wantSHA) != "" && !strings.EqualFold(wantSHA, staged["original"].shaHex) {
		writeErr(w, http.StatusBadRequest, "sha_mismatch", "decrypted original does not match recorded SHA-256")
		return
	}

	fileName, _ := manifest["fileName"].(string)
	mimeType, _ := manifest["mimeType"].(string)
	capturedAt, _ := manifest["capturedAt"].(string)
	sizes := map[string]int64{}
	for v, p := range staged {
		sizes[v] = p.size
	}
	media := s.getMedia()
	keys := buildPlaintextKeys(
		assetID,
		uploadItemReq{
			FileName:       fileName,
			MimeType:       mimeType,
			CapturedAt:     capturedAt,
			EncryptedSizes: sizes,
		},
		func(candidate string) bool {
			if taken, err := s.store.objectKeyTaken(r.Context(), candidate); err == nil && taken {
				return true
			}
			if _, err := media.statObject(r.Context(), candidate); err == nil {
				return true
			}
			return false
		},
	)

	writtenKeys := make([]string, 0, len(staged))
	cleanupWritten := func() {
		for _, k := range writtenKeys {
			_ = media.deleteObject(context.Background(), k)
		}
	}

	resources := make([]Resource, 0, len(staged))
	for variant, sp := range staged {
		key := keys[variant]
		if key == "" {
			cleanupWritten()
			writeErr(w, http.StatusInternalServerError, "keys", "missing target key for "+variant)
			return
		}
		if err := media.putObject(r.Context(), key, sp.file, sp.size); err != nil {
			cleanupWritten()
			if errors.Is(err, errStorageUnavailable) || errors.Is(err, errStorageUnconfigured) {
				writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
				return
			}
			writeErr(w, http.StatusInternalServerError, "storage", err.Error())
			return
		}
		writtenKeys = append(writtenKeys, key)
		res := Resource{
			Variant:        variant,
			ObjectKey:      key,
			CiphertextSize: sp.size,
		}
		if variant == "original" {
			res.PlaintextSHA = sp.shaHex
		}
		resources = append(resources, res)
	}

	manifest["mode"] = "plaintext"
	manifest["path"] = keys["original"]
	manifest["originalSize"] = staged["original"].size
	manifest["originalSha256"] = staged["original"].shaHex
	manifest["previewAvailable"] = staged["preview"] != nil || staged["thumbnail"] != nil
	manifest["crypto"] = map[string]any{"payload": "none", "v": 1}
	if manifestNeedsLocation(manifest) {
		if _, err := staged["original"].file.Seek(0, io.SeekStart); err == nil {
			if hdr, err := io.ReadAll(io.LimitReader(staged["original"].file, exifReadLimit)); err == nil {
				if lat, lon, ok := extractExifGPS(hdr); ok {
					manifest["latitude"] = lat
					manifest["longitude"] = lon
				}
			}
		}
	}

	seq, oldKeys, err := s.store.convertAssetToPlaintext(r.Context(), userID, assetID, manifest, resources)
	if err != nil {
		cleanupWritten()
		writeErr(w, http.StatusInternalServerError, "db", fmt.Sprintf("commit migrated asset: %v", err))
		return
	}

	newKeySet := map[string]bool{}
	for _, k := range writtenKeys {
		newKeySet[k] = true
	}
	for _, oldKey := range oldKeys {
		if !newKeySet[oldKey] {
			_ = media.deleteObject(r.Context(), oldKey)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"seq":  seq,
		"path": keys["original"],
	})
}

// startPurgeWorker runs the scheduled permanent purge: every 6h (plus once at
// startup) hard-delete assets whose 30-day trash window elapsed, then best-effort
// delete their S3 objects. Needs s3:DeleteObject on the application role; object
// deletion failures are logged and retried by the next tick (the catalog row is
// already gone, so the object becomes an orphan the reconciliation pass flags).
func (s *server) startPurgeWorker(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		run := func() {
			purged, err := s.store.purgeExpiredTrash(ctx, time.Now().Add(-trashWindow))
			if err != nil {
				log.Printf("purge: db error: %v", err)
				return
			}
			if len(purged) == 0 {
				return
			}
			media := s.getMedia()
			objects := 0
			for _, pa := range purged {
				for _, key := range pa.Keys {
					if err := media.deleteObject(ctx, key); err != nil {
						log.Printf("purge: object delete failed (orphan): %s: %v", key, err)
						continue
					}
					objects++
				}
			}
			log.Printf("purge: removed %d assets, %d objects", len(purged), objects)
		}
		run()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()
}
