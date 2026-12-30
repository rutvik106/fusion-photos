package main

import (
	"context"
	"errors"
	"io"
)

var (
	errStorageUnconfigured = errors.New("storage backend is not configured; complete initial server setup")
	errStorageUnavailable  = errors.New("configured storage drive is unavailable or disconnected")
)

type mediaPart struct {
	PartNumber int
	ETag       string
	Size       int64
}

type mediaCompletePart struct {
	PartNumber int
	ETag       string
}

type storageInfo struct {
	Mode              string `json:"mode"`
	Location          string `json:"location"`
	Bucket            string `json:"bucket,omitempty"`
	Available         bool   `json:"available"`
	TotalBytes        int64  `json:"totalBytes,omitempty"`
	FreeBytes         int64  `json:"freeBytes,omitempty"`
	ReplicaConfigured bool   `json:"replicaConfigured"`
	Error             string `json:"error,omitempty"`
}

// mediaBackend abstracts encrypted object storage across local/portable drives and S3-compatible
// (or future cloud) object stores so the control plane stays identical regardless of backend.
type mediaBackend interface {
	mode() string
	describe(ctx context.Context) storageInfo
	presignPut(baseURL, key string) (string, error)
	presignGet(baseURL, key string) (string, error)
	statObject(ctx context.Context, key string) (int64, error)
	createUploadID(ctx context.Context, key string) (string, error)
	presignPartPut(ctx context.Context, baseURL, key, uploadID string, partNumber int) (string, error)
	listUploadParts(ctx context.Context, key, uploadID string) ([]mediaPart, error)
	completeMultipart(ctx context.Context, key, uploadID string, parts []mediaCompletePart) (int64, error)
	abortMultipart(ctx context.Context, key, uploadID string) error
	putObject(ctx context.Context, key string, r io.Reader, size int64) error
	openObjectRange(ctx context.Context, key string, limit int64) ([]byte, error)
	deleteObject(ctx context.Context, key string) error
	replicaConfigured() bool
	replicaBucketName() string
	verifyReplica(ctx context.Context, key string, wantSize int64) error
}

// unconfiguredMediaStore fails closed until the owner finishes the Setup Wizard.
type unconfiguredMediaStore struct{}

func (unconfiguredMediaStore) mode() string { return "unconfigured" }
func (unconfiguredMediaStore) describe(context.Context) storageInfo {
	return storageInfo{Mode: "unconfigured", Available: false, Error: errStorageUnconfigured.Error()}
}
func (unconfiguredMediaStore) presignPut(string, string) (string, error) {
	return "", errStorageUnconfigured
}
func (unconfiguredMediaStore) presignGet(string, string) (string, error) {
	return "", errStorageUnconfigured
}
func (unconfiguredMediaStore) statObject(context.Context, string) (int64, error) {
	return 0, errStorageUnconfigured
}
func (unconfiguredMediaStore) createUploadID(context.Context, string) (string, error) {
	return "", errStorageUnconfigured
}
func (unconfiguredMediaStore) presignPartPut(context.Context, string, string, string, int) (string, error) {
	return "", errStorageUnconfigured
}
func (unconfiguredMediaStore) listUploadParts(context.Context, string, string) ([]mediaPart, error) {
	return nil, errStorageUnconfigured
}
func (unconfiguredMediaStore) completeMultipart(context.Context, string, string, []mediaCompletePart) (int64, error) {
	return 0, errStorageUnconfigured
}
func (unconfiguredMediaStore) abortMultipart(context.Context, string, string) error {
	return errStorageUnconfigured
}
func (unconfiguredMediaStore) putObject(context.Context, string, io.Reader, int64) error {
	return errStorageUnconfigured
}
func (unconfiguredMediaStore) openObjectRange(context.Context, string, int64) ([]byte, error) {
	return nil, errStorageUnconfigured
}
func (unconfiguredMediaStore) deleteObject(context.Context, string) error {
	return errStorageUnconfigured
}
func (unconfiguredMediaStore) replicaConfigured() bool   { return false }
func (unconfiguredMediaStore) replicaBucketName() string { return "" }
func (unconfiguredMediaStore) verifyReplica(context.Context, string, int64) error {
	return errReplicaUnconfigured
}
