package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type s3RuntimeConfig struct {
	Endpoint         string `json:"endpoint"`
	PublicEndpoint   string `json:"publicEndpoint"`
	AccessKey        string `json:"accessKey"`
	SecretKey        string `json:"secretKey"`
	Bucket           string `json:"bucket"`
	UseSSL           bool   `json:"useSsl"`
	Region           string `json:"region"`
	ReplicaBucket    string `json:"replicaBucket,omitempty"`
	ReplicaEndpoint  string `json:"replicaEndpoint,omitempty"`
	ReplicaAccessKey string `json:"replicaAccessKey,omitempty"`
	ReplicaSecretKey string `json:"replicaSecretKey,omitempty"`
	ReplicaRegion    string `json:"replicaRegion,omitempty"`
}

type authRuntimeConfig struct {
	AllowSignup bool   `json:"allowSignup"`
	DevMode     bool   `json:"devMode"`
	SMTPHost    string `json:"smtpHost,omitempty"`
	SMTPPort    int    `json:"smtpPort,omitempty"`
	SMTPUser    string `json:"smtpUser,omitempty"`
	SMTPPass    string `json:"smtpPass,omitempty"`
	SMTPFrom    string `json:"smtpFrom,omitempty"`
	SMTPUseTLS  bool   `json:"smtpUseTls,omitempty"`
	SESEnabled  bool   `json:"sesEnabled,omitempty"`
	SESRegion   string `json:"sesRegion,omitempty"`
	SESFrom     string `json:"sesFrom,omitempty"`
}

// runtimeConfig holds self-hosted server settings persisted in fusion-config.json so users
// never need to hand-edit environment files after finishing the Web Setup Wizard.
type runtimeConfig struct {
	Version           int               `json:"version"`
	SetupCompleted    bool              `json:"setupCompleted"`
	ServerName        string            `json:"serverName"`
	StorageMode       string            `json:"storageMode"` // "local" | "s3"
	EncryptionEnabled bool              `json:"encryptionEnabled"`
	LocalRoot         string            `json:"localRoot,omitempty"`
	S3                s3RuntimeConfig   `json:"s3,omitempty"`
	Auth              authRuntimeConfig `json:"auth"`
	SigningSecret     string            `json:"signingSecret"`
	OTPPepper         string            `json:"otpPepper"`
}

func defaultDataDir() string {
	if v := strings.TrimSpace(os.Getenv("DATA_DIR")); v != "" {
		return v
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "fusion-photos")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".fusion-photos")
	}
	return "./data"
}

func defaultHostLabel() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "Fusion Photos Server"
	}
	h = strings.TrimSuffix(h, ".local")
	return h
}

func newRandomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func loadOrInitRuntimeConfig(cfg Config) (runtimeConfig, string, error) {
	path := cfg.ConfigPath
	if path == "" {
		path = filepath.Join(cfg.DataDir, "fusion-config.json")
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		var rc runtimeConfig
		if err := json.Unmarshal(raw, &rc); err != nil {
			return rc, path, fmt.Errorf("parse %s: %w", path, err)
		}
		if rc.SigningSecret == "" {
			rc.SigningSecret = newRandomHex(32)
		}
		if rc.OTPPepper == "" {
			rc.OTPPepper = newRandomHex(32)
		}
		if rc.ServerName == "" {
			rc.ServerName = defaultHostLabel()
		}
		rc.EncryptionEnabled = false
		return rc, path, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return runtimeConfig{}, path, err
	}

	rc := runtimeConfig{
		Version:           1,
		ServerName:        defaultHostLabel(),
		EncryptionEnabled: false,
		SigningSecret:     newRandomHex(32),
		OTPPepper:         cfg.OTPPepper,
		Auth: authRuntimeConfig{
			DevMode:    cfg.DevMode,
			SESEnabled: cfg.SESEnabled,
			SESRegion:  cfg.SESRegion,
			SESFrom:    cfg.SESFrom,
		},
	}
	if rc.OTPPepper == "" {
		rc.OTPPepper = newRandomHex(32)
	}
	// Headless / CI mode: when FUSION_HEADLESS_SETUP=true (or explicit S3_BUCKET without
	// wizard), pre-seed S3 from env so automated tests and scripts work immediately.
	if cfg.HeadlessSetup && cfg.S3Bucket != "" {
		rc.SetupCompleted = true
		rc.StorageMode = "s3"
		rc.S3 = s3RuntimeConfig{
			Endpoint:         cfg.S3Endpoint,
			PublicEndpoint:   cfg.S3PublicEndpoint,
			AccessKey:        cfg.S3AccessKey,
			SecretKey:        cfg.S3SecretKey,
			Bucket:           cfg.S3Bucket,
			UseSSL:           cfg.S3UseSSL,
			Region:           cfg.S3Region,
			ReplicaBucket:    cfg.S3ReplicaBucket,
			ReplicaEndpoint:  cfg.S3ReplicaEndpoint,
			ReplicaAccessKey: cfg.S3ReplicaAccessKey,
			ReplicaSecretKey: cfg.S3ReplicaSecretKey,
			ReplicaRegion:    cfg.S3ReplicaRegion,
		}
	}
	return rc, path, nil
}

func saveRuntimeConfig(path string, rc runtimeConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	rc.Version = 1
	data, err := json.MarshalIndent(rc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "fusion-cfg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	return os.Rename(tmpName, path)
}

func isTailscaleIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	// CGNAT 100.64.0.0/10 (100.64.0.0 - 100.127.255.255) used by Tailscale.
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

func isPrivateLANIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4[0] == 10 {
		return true
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return true
	}
	return v4[0] == 192 && v4[1] == 168
}

// suggestedServerURLs detects reachable Tailscale and LAN IPv4 addresses so the Web Setup
// Wizard and Settings page can show copyable URLs and QR codes for the Android app.
func suggestedServerURLs(listenAddr string, r *http.Request) []string {
	port := "8080"
	if _, p, err := net.SplitHostPort(listenAddr); err == nil && p != "" {
		port = p
	} else if strings.HasPrefix(listenAddr, ":") {
		port = strings.TrimPrefix(listenAddr, ":")
	}

	var tailscale []string
	var lan []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil {
				continue
			}
			u := fmt.Sprintf("http://%s:%s", v4.String(), port)
			if isTailscaleIP(v4) {
				tailscale = append(tailscale, u)
			} else if isPrivateLANIP(v4) {
				lan = append(lan, u)
			}
		}
	}
	sort.Strings(tailscale)
	sort.Strings(lan)

	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, u := range tailscale {
		add(u)
	}
	for _, u := range lan {
		add(u)
	}
	if r != nil {
		reqBase := requestBaseURL(r)
		if reqBase != "" && !strings.Contains(reqBase, "127.0.0.1") && !strings.Contains(reqBase, "localhost") {
			add(reqBase)
		}
	}
	if len(out) == 0 {
		add("http://localhost:" + port)
	}
	return out
}

func requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	if pub := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); pub != "" {
		return strings.TrimRight(pub, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if xfProto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); xfProto == "https" || xfProto == "http" {
		scheme = xfProto
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}
