package main

import (
	"context"
	"log"
	"time"
)

// replicationBatch bounds how many assets one tick verifies, so one pass cannot scan
// an unbounded library or hammer the replica endpoint.
const replicationBatch = 200

// remoteProtected reports whether every resource of an asset was confirmed present in
// the replica. An asset with zero resources can never be protected — there would be
// nothing to recover.
func remoteProtected(verified, total int) bool {
	return total > 0 && verified == total
}

// verifyAssetReplication checks every resource of one asset in the replica bucket and
// records the outcome (per-resource evidence + asset status). It returns true when the
// asset is now fully protected. Extracted from the worker loop so it is directly
// exercisable by the DB+S3 integration test.
func (s *server) verifyAssetReplication(ctx context.Context, t replicaTarget) (bool, error) {
	media := s.getMedia()
	verified := make(map[string]int64, len(t.Resources))
	for variant, size := range t.Resources {
		if err := media.verifyReplica(ctx, objectKey(t.UserID, t.AssetID, variant), size); err != nil {
			break // partial pass: keep the evidence so far, retry next tick
		}
		verified[variant] = size
	}
	complete := remoteProtected(len(verified), len(t.Resources))
	if err := s.store.recordReplication(ctx, t.AssetID, verified, complete); err != nil {
		return false, err
	}
	return complete, nil
}

// ---- scheduled reconciliation ----
//
// Expires abandoned upload reservations and aborts their orphaned multipart uploads so
// incomplete uploads stop accruing storage charges (plan § backup workflow: set an
// incomplete-upload expiry, reconcile with the backend). Expired pending rows were
// already ignored by the quota ledger; this moves them out of 'pending' and reclaims
// the S3 parts.

func (s *server) startReconcileWorker(ctx context.Context) {
	log.Printf("reconcile: running every %s", s.cfg.ReconcileInterval)
	go func() {
		ticker := time.NewTicker(s.cfg.ReconcileInterval)
		defer ticker.Stop()
		run := func() {
			if err := s.store.pruneExpiredAuth(ctx, time.Now()); err != nil {
				log.Printf("reconcile: auth cleanup failed: %v", err)
			}
			if n, err := s.store.releaseExpiredExportSnapshots(ctx, time.Now()); err != nil {
				log.Printf("reconcile: export snapshot cleanup failed: %v", err)
			} else if n > 0 {
				log.Printf("reconcile: released %d expired export snapshot(s)", n)
			}
			stale, err := s.store.expireStaleUploadSessions(ctx, time.Now())
			if err != nil {
				log.Printf("reconcile: expire sessions failed: %v", err)
				return
			}
			media := s.getMedia()
			aborted := 0
			for _, st := range stale {
				for variant, uploadID := range st.MultipartIDs {
					if uploadID == "" {
						continue
					}
					key := st.keyFor(variant)
					if err := media.abortMultipart(ctx, key, uploadID); err != nil {
						log.Printf("reconcile: abort multipart failed for %s: %v", key, err)
						continue
					}
					aborted++
				}
			}
			if len(stale) > 0 {
				log.Printf("reconcile: expired %d stale upload session(s), aborted %d multipart upload(s)", len(stale), aborted)
			}
			s.backfillPlaintextLocations(ctx)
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

// ---- replication verification ----
//
// This is what makes "Protected remotely" honest: an asset is marked replicated only
// after every one of its resources has been observed in the independent replica bucket
// at the expected ciphertext size. With no replica configured nothing is ever marked
// protected, and the UI must say so.

func (s *server) startReplicationWorker(ctx context.Context) {
	if !s.getMedia().replicaConfigured() {
		log.Printf("replication: no replica bucket configured — no asset will be reported as protected")
	} else {
		log.Printf("replication: verifying against replica bucket %q every %s", s.getMedia().replicaBucketName(), s.cfg.ReplicationInterval)
	}
	go func() {
		ticker := time.NewTicker(s.cfg.ReplicationInterval)
		defer ticker.Stop()
		run := func() {
			if !s.getMedia().replicaConfigured() {
				return
			}
			targets, err := s.store.assetsNeedingReplication(ctx, replicationBatch)
			if err != nil {
				log.Printf("replication: list failed: %v", err)
				return
			}
			protected := 0
			for _, t := range targets {
				complete, err := s.verifyAssetReplication(ctx, t)
				if err != nil {
					log.Printf("replication: record failed for %s: %v", t.AssetID, err)
					continue
				}
				if complete {
					protected++
				}
			}
			if len(targets) > 0 {
				log.Printf("replication: checked %d asset(s), %d now protected", len(targets), protected)
			}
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

// backfillPlaintextLocations scans existing unencrypted originals once to populate
// missing EXIF GPS coordinates inside their plaintext manifest JSON so synced web
// and mobile views can display capture locations without altering the stored image.
func (s *server) backfillPlaintextLocations(ctx context.Context) int {
	media := s.getMedia()
	if media.mode() == "unconfigured" {
		return 0
	}
	updated := 0
	afterID := ""
	for {
		if ctx.Err() != nil {
			break
		}
		batch, err := s.store.plaintextAssetsMissingLocation(ctx, afterID, 200)
		if err != nil {
			log.Printf("exif: list missing-location assets failed: %v", err)
			break
		}
		if len(batch) == 0 {
			break
		}
		for _, c := range batch {
			afterID = c.AssetID
			if ctx.Err() != nil {
				break
			}
			if !manifestNeedsLocation(c.Manifest) || s.wasScannedNoGPS(c.AssetID) {
				continue
			}
			hdr, err := media.openObjectRange(ctx, c.ObjectKey, exifReadLimit)
			if err != nil {
				continue
			}
			lat, lon, ok := extractExifGPS(hdr)
			if !ok {
				s.markScannedNoGPS(c.AssetID)
				continue
			}
			c.Manifest["latitude"] = lat
			c.Manifest["longitude"] = lon
			if _, err := s.store.updatePlaintextManifestLocation(ctx, c.UserID, c.AssetID, c.Manifest); err != nil {
				log.Printf("exif: update location failed for %s: %v", c.AssetID, err)
				continue
			}
			updated++
		}
	}
	if updated > 0 {
		log.Printf("exif: populated GPS location for %d backed-up photo(s)", updated)
	}
	return updated
}
