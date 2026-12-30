package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const serverVersion = "0.2.0"

type serverInfoResp struct {
	SetupCompleted    bool        `json:"setupCompleted"`
	ServerName        string      `json:"serverName"`
	StorageMode       string      `json:"storageMode"`
	EncryptionEnabled bool        `json:"encryptionEnabled"`
	Storage           storageInfo `json:"storage"`
	AuthMethods       []string    `json:"authMethods"`
	OTPEmailEnabled   bool        `json:"otpEmailEnabled"`
	DevMode           bool        `json:"devMode"`
	SuggestedURLs     []string    `json:"suggestedUrls"`
	Version           string      `json:"version"`
}

func (s *server) buildMediaAndMailer(ctx context.Context, rc runtimeConfig, initializeLocal bool) (mediaBackend, mailer, error) {
	var media mediaBackend = unconfiguredMediaStore{}
	if rc.SetupCompleted {
		switch rc.StorageMode {
		case "local":
			lm, err := newLocalMediaStore(rc.LocalRoot, []byte(rc.SigningSecret), initializeLocal)
			if err != nil {
				return nil, nil, err
			}
			media = lm
		case "s3":
			s3cfg := s.cfg
			s3cfg.S3Endpoint = rc.S3.Endpoint
			s3cfg.S3PublicEndpoint = rc.S3.PublicEndpoint
			s3cfg.S3AccessKey = rc.S3.AccessKey
			s3cfg.S3SecretKey = rc.S3.SecretKey
			s3cfg.S3Bucket = rc.S3.Bucket
			s3cfg.S3UseSSL = rc.S3.UseSSL
			s3cfg.S3Region = rc.S3.Region
			if s3cfg.S3Region == "" {
				s3cfg.S3Region = "us-east-1"
			}
			s3cfg.S3ReplicaBucket = rc.S3.ReplicaBucket
			s3cfg.S3ReplicaEndpoint = rc.S3.ReplicaEndpoint
			s3cfg.S3ReplicaAccessKey = rc.S3.ReplicaAccessKey
			s3cfg.S3ReplicaSecretKey = rc.S3.ReplicaSecretKey
			s3cfg.S3ReplicaRegion = rc.S3.ReplicaRegion
			ms, err := newMediaStore(s3cfg)
			if err != nil {
				return nil, nil, err
			}
			media = ms
		default:
			return nil, nil, fmt.Errorf("unknown storage mode %q", rc.StorageMode)
		}
	}

	var mail mailer = logMailer{}
	if rc.Auth.SESEnabled {
		m, err := newSESMailer(ctx, rc.Auth.SESRegion, rc.Auth.SESFrom)
		if err != nil {
			return nil, nil, err
		}
		mail = m
	} else if strings.TrimSpace(rc.Auth.SMTPHost) != "" {
		m, err := newSMTPMailer(
			rc.Auth.SMTPHost,
			rc.Auth.SMTPPort,
			rc.Auth.SMTPUser,
			rc.Auth.SMTPPass,
			rc.Auth.SMTPFrom,
			rc.Auth.SMTPUseTLS,
		)
		if err != nil {
			return nil, nil, err
		}
		mail = m
	}

	return media, mail, nil
}

func (s *server) applyRuntimeConfig(ctx context.Context, rc runtimeConfig, initializeLocal bool) error {
	media, mail, err := s.buildMediaAndMailer(ctx, rc, initializeLocal)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.rc = rc
	s.media = media
	s.mail = mail
	if rc.OTPPepper != "" {
		s.pepper = rc.OTPPepper
	}
	s.mu.Unlock()
	return nil
}

func (s *server) serverInfo(ctx context.Context, r *http.Request) serverInfoResp {
	s.mu.RLock()
	rc := s.rc
	m := s.media
	s.mu.RUnlock()

	otpEmailEnabled := rc.Auth.SESEnabled || strings.TrimSpace(rc.Auth.SMTPHost) != ""
	methods := []string{"password"}
	if otpEmailEnabled || rc.Auth.DevMode {
		methods = append(methods, "otp")
	}
	mode := m.mode()
	if !rc.SetupCompleted {
		mode = "unconfigured"
	}
	return serverInfoResp{
		SetupCompleted:    rc.SetupCompleted,
		ServerName:        rc.ServerName,
		StorageMode:       mode,
		EncryptionEnabled: false,
		Storage:           m.describe(ctx),
		AuthMethods:       methods,
		OTPEmailEnabled:   otpEmailEnabled,
		DevMode:           rc.Auth.DevMode,
		SuggestedURLs:     suggestedServerURLs(s.cfg.Addr, r),
		Version:           serverVersion,
	}
}

func (s *server) setupOrAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isSetupCompleted() {
			next(w, r)
			return
		}
		s.adminOnly(func(w http.ResponseWriter, r *http.Request, _ string) {
			next(w, r)
		})(w, r)
	}
}

func (s *server) adminOnly(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, userID string) {
		role, err := s.store.roleFor(r.Context(), userID)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid session")
			return
		}
		// Allow existing headless-setup users (when only one user or legacy 'user' in
		// headless dev) or explicit admin role.
		if role != "admin" {
			n, _ := s.store.userCount(r.Context())
			if n > 1 || !s.getRuntimeConfig().Auth.DevMode {
				writeErr(w, http.StatusForbidden, "forbidden", "owner administrator access required")
				return
			}
		}
		next(w, r, userID)
	})
}

// GET /v1/server/info — public server capabilities & setup state.
func (s *server) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.serverInfo(r.Context(), r))
}

// GET /v1/setup/status
func (s *server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	info := s.serverInfo(r.Context(), r)
	drives := listHostDrives()
	home, _ := os.UserHomeDir()
	writeJSON(w, http.StatusOK, map[string]any{
		"server":  info,
		"drives":  drives,
		"homeDir": home,
		"dataDir": s.cfg.DataDir,
	})
}

// GET /v1/setup/drives
func (s *server) handleSetupDrives(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"drives": listHostDrives()})
}

// GET /v1/setup/browse?path=...
func (s *server) handleSetupBrowse(w http.ResponseWriter, r *http.Request) {
	res, err := browseHostDirectory(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_path", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// POST /v1/setup/mkdir  {parent, name}
func (s *server) handleSetupMkdir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	created, err := createHostSubdir(body.Parent, body.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "mkdir_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": created})
}

type storageTestReq struct {
	StorageMode string          `json:"storageMode"`
	LocalRoot   string          `json:"localRoot"`
	S3          s3RuntimeConfig `json:"s3"`
}

func (s *server) testStorageConfig(ctx context.Context, req storageTestReq) (storageInfo, error) {
	switch req.StorageMode {
	case "local":
		if strings.TrimSpace(req.LocalRoot) == "" {
			return storageInfo{}, fmt.Errorf("local folder path is required")
		}
		lm, err := newLocalMediaStore(req.LocalRoot, []byte(s.getRuntimeConfig().SigningSecret), true)
		if err != nil {
			return storageInfo{}, err
		}
		if !probeDirWritable(lm.root) {
			return storageInfo{}, fmt.Errorf("folder %s is not writable", lm.root)
		}
		return lm.describe(ctx), nil
	case "s3":
		if strings.TrimSpace(req.S3.Endpoint) == "" || strings.TrimSpace(req.S3.Bucket) == "" ||
			strings.TrimSpace(req.S3.AccessKey) == "" || strings.TrimSpace(req.S3.SecretKey) == "" {
			return storageInfo{}, fmt.Errorf("S3 endpoint, bucket, access key, and secret key are required")
		}
		s3cfg := s.cfg
		s3cfg.S3Endpoint = strings.TrimSpace(req.S3.Endpoint)
		s3cfg.S3PublicEndpoint = strings.TrimSpace(req.S3.PublicEndpoint)
		s3cfg.S3AccessKey = strings.TrimSpace(req.S3.AccessKey)
		s3cfg.S3SecretKey = req.S3.SecretKey
		s3cfg.S3Bucket = strings.TrimSpace(req.S3.Bucket)
		s3cfg.S3UseSSL = req.S3.UseSSL
		s3cfg.S3Region = strings.TrimSpace(req.S3.Region)
		if s3cfg.S3Region == "" {
			s3cfg.S3Region = "us-east-1"
		}
		s3cfg.S3ReplicaBucket = strings.TrimSpace(req.S3.ReplicaBucket)
		s3cfg.S3ReplicaEndpoint = strings.TrimSpace(req.S3.ReplicaEndpoint)
		s3cfg.S3ReplicaAccessKey = strings.TrimSpace(req.S3.ReplicaAccessKey)
		s3cfg.S3ReplicaSecretKey = req.S3.ReplicaSecretKey
		s3cfg.S3ReplicaRegion = strings.TrimSpace(req.S3.ReplicaRegion)
		ms, err := newMediaStore(s3cfg)
		if err != nil {
			return storageInfo{}, err
		}
		info := ms.describe(ctx)
		if !info.Available {
			return info, fmt.Errorf("could not verify S3 bucket: %s", info.Error)
		}
		return info, nil
	default:
		return storageInfo{}, fmt.Errorf("storageMode must be 'local' or 's3'")
	}
}

// POST /v1/setup/test-storage
func (s *server) handleSetupTestStorage(w http.ResponseWriter, r *http.Request) {
	var body storageTestReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	info, err := s.testStorageConfig(r.Context(), body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "storage_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "storage": info})
}

// POST /v1/setup/complete — one-time initial configuration of owner account + primary storage.
func (s *server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	if s.isSetupCompleted() {
		writeErr(w, http.StatusConflict, "already_configured", "server setup is already completed; sign in to change settings")
		return
	}
	var body struct {
		ServerName        string            `json:"serverName"`
		Email             string            `json:"email"`
		Password          string            `json:"password"`
		StorageMode       string            `json:"storageMode"`
		EncryptionEnabled bool              `json:"encryptionEnabled"`
		LocalRoot         string            `json:"localRoot"`
		S3                s3RuntimeConfig   `json:"s3"`
		Auth              authRuntimeConfig `json:"auth"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	email, ok := normalizeEmail(body.Email)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad_request", "valid owner email required")
		return
	}
	passHash, err := hashPassword(body.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if _, err := s.testStorageConfig(r.Context(), storageTestReq{
		StorageMode: body.StorageMode,
		LocalRoot:   body.LocalRoot,
		S3:          body.S3,
	}); err != nil {
		writeErr(w, http.StatusBadRequest, "storage_invalid", err.Error())
		return
	}

	rc := s.getRuntimeConfig()
	rc.SetupCompleted = true
	if name := strings.TrimSpace(body.ServerName); name != "" {
		rc.ServerName = name
	}
	rc.EncryptionEnabled = false
	rc.StorageMode = body.StorageMode
	if body.StorageMode == "local" {
		rc.LocalRoot = strings.TrimSpace(body.LocalRoot)
		rc.S3 = s3RuntimeConfig{}
	} else {
		rc.LocalRoot = ""
		rc.S3 = body.S3
		if rc.S3.Region == "" {
			rc.S3.Region = "us-east-1"
		}
	}
	rc.Auth = body.Auth

	if err := s.applyRuntimeConfig(r.Context(), rc, true); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_apply", err.Error())
		return
	}
	if err := saveRuntimeConfig(s.cfgPath, rc); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_save", err.Error())
		return
	}

	userID, err := s.store.createUserWithPassword(r.Context(), email, passHash, "admin")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	token, err := s.store.createSession(r.Context(), userID, s.cfg.SessionExpiry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	vault, _ := s.store.getVault(r.Context(), userID)

	writeJSON(w, http.StatusOK, map[string]any{
		"sessionToken": token,
		"userId":       userID,
		"email":        email,
		"role":         "admin",
		"hasVault":     vault != nil,
		"server":       s.serverInfo(r.Context(), r),
	})
}

// GET /v1/admin/config — owner view of server configuration (secrets redacted).
func (s *server) handleAdminGetConfig(w http.ResponseWriter, r *http.Request, _ string) {
	rc := s.getRuntimeConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"server":            s.serverInfo(r.Context(), r),
		"serverName":        rc.ServerName,
		"encryptionEnabled": false,
		"localRoot":         rc.LocalRoot,
		"s3": map[string]any{
			"endpoint":       rc.S3.Endpoint,
			"publicEndpoint": rc.S3.PublicEndpoint,
			"bucket":         rc.S3.Bucket,
			"region":         rc.S3.Region,
			"useSsl":         rc.S3.UseSSL,
			"hasAccessKey":   rc.S3.AccessKey != "",
			"hasSecretKey":   rc.S3.SecretKey != "",
			"replicaBucket":  rc.S3.ReplicaBucket,
		},
		"auth": map[string]any{
			"allowSignup": rc.Auth.AllowSignup,
			"devMode":     rc.Auth.DevMode,
			"smtpHost":    rc.Auth.SMTPHost,
			"smtpPort":    rc.Auth.SMTPPort,
			"smtpUser":    rc.Auth.SMTPUser,
			"smtpFrom":    rc.Auth.SMTPFrom,
			"smtpUseTls":  rc.Auth.SMTPUseTLS,
			"hasSmtpPass": rc.Auth.SMTPPass != "",
			"sesEnabled":  rc.Auth.SESEnabled,
			"sesRegion":   rc.Auth.SESRegion,
			"sesFrom":     rc.Auth.SESFrom,
		},
	})
}

// PUT /v1/admin/storage — switch or update primary storage location from Settings.
func (s *server) handleAdminUpdateStorage(w http.ResponseWriter, r *http.Request, _ string) {
	var body storageTestReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	rc := s.getRuntimeConfig()
	if body.StorageMode == "s3" {
		if body.S3.AccessKey == "" {
			body.S3.AccessKey = rc.S3.AccessKey
		}
		if body.S3.SecretKey == "" {
			body.S3.SecretKey = rc.S3.SecretKey
		}
		if body.S3.ReplicaAccessKey == "" {
			body.S3.ReplicaAccessKey = rc.S3.ReplicaAccessKey
		}
		if body.S3.ReplicaSecretKey == "" {
			body.S3.ReplicaSecretKey = rc.S3.ReplicaSecretKey
		}
	}
	if _, err := s.testStorageConfig(r.Context(), body); err != nil {
		writeErr(w, http.StatusBadRequest, "storage_invalid", err.Error())
		return
	}
	rc.SetupCompleted = true
	rc.StorageMode = body.StorageMode
	if body.StorageMode == "local" {
		rc.LocalRoot = strings.TrimSpace(body.LocalRoot)
	} else {
		rc.S3 = body.S3
		if rc.S3.Region == "" {
			rc.S3.Region = "us-east-1"
		}
	}
	if err := s.applyRuntimeConfig(r.Context(), rc, true); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_apply", err.Error())
		return
	}
	if err := saveRuntimeConfig(s.cfgPath, rc); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_save", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": s.serverInfo(r.Context(), r)})
}

// PUT /v1/admin/auth — update server name and optional SMTP/SES email OTP settings.
func (s *server) handleAdminUpdateAuth(w http.ResponseWriter, r *http.Request, _ string) {
	var body struct {
		ServerName string            `json:"serverName"`
		Auth       authRuntimeConfig `json:"auth"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	rc := s.getRuntimeConfig()
	if name := strings.TrimSpace(body.ServerName); name != "" {
		rc.ServerName = name
	}
	if body.Auth.SMTPPass == "" {
		body.Auth.SMTPPass = rc.Auth.SMTPPass
	}
	rc.Auth = body.Auth

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.applyRuntimeConfig(ctx, rc, false); err != nil {
		writeErr(w, http.StatusBadRequest, "auth_invalid", err.Error())
		return
	}
	if err := saveRuntimeConfig(s.cfgPath, rc); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_save", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": s.serverInfo(r.Context(), r)})
}

// PUT /v1/admin/encryption — client-side encryption for new backups has been removed.
func (s *server) handleAdminUpdateEncryption(w http.ResponseWriter, r *http.Request, _ string) {
	var body struct {
		EncryptionEnabled bool `json:"encryptionEnabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if body.EncryptionEnabled {
		writeErr(w, http.StatusBadRequest, "encryption_removed", "encryption for new backups has been removed; all backups use standard readable storage")
		return
	}
	rc := s.getRuntimeConfig()
	rc.EncryptionEnabled = false
	if err := s.applyRuntimeConfig(r.Context(), rc, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_apply", err.Error())
		return
	}
	if err := saveRuntimeConfig(s.cfgPath, rc); err != nil {
		writeErr(w, http.StatusInternalServerError, "config_save", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": s.serverInfo(r.Context(), r)})
}
