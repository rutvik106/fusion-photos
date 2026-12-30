package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type hostDrive struct {
	Path            string `json:"path"`
	Name            string `json:"name"`
	Kind            string `json:"kind"` // "internal" | "external" | "network" | "folder"
	TotalBytes      int64  `json:"totalBytes"`
	FreeBytes       int64  `json:"freeBytes"`
	Writable        bool   `json:"writable"`
	HasExistingData bool   `json:"hasExistingData"`
	SuggestedPath   string `json:"suggestedPath"`
}

type dirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type browseResult struct {
	Path       string     `json:"path"`
	Parent     string     `json:"parent"`
	Writable   bool       `json:"writable"`
	TotalBytes int64      `json:"totalBytes"`
	FreeBytes  int64      `json:"freeBytes"`
	Dirs       []dirEntry `json:"dirs"`
}

func probeDirWritable(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".fusion-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func hasFusionMarker(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, localStorageMarker))
	return err == nil
}

func browseHostDirectory(rawPath string) (browseResult, error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			p = "/"
		} else {
			p = home
		}
	}
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return browseResult{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return browseResult{}, err
	}
	if !info.IsDir() {
		return browseResult{}, fmt.Errorf("not a directory: %s", abs)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return browseResult{}, err
	}
	dirs := make([]dirEntry, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if ent.IsDir() {
			dirs = append(dirs, dirEntry{Name: name, Path: filepath.Join(abs, name)})
			continue
		}
		// Follow directory symlinks (such as drive shortcuts) safely when inspecting folders.
		if ent.Type()&os.ModeSymlink != 0 {
			if targetInfo, statErr := os.Stat(filepath.Join(abs, name)); statErr == nil && targetInfo.IsDir() {
				dirs = append(dirs, dirEntry{Name: name, Path: filepath.Join(abs, name)})
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	total, free, _ := fsSpace(abs)
	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	return browseResult{
		Path:       abs,
		Parent:     parent,
		Writable:   probeDirWritable(abs),
		TotalBytes: total,
		FreeBytes:  free,
		Dirs:       dirs,
	}, nil
}

func createHostSubdir(parent, name string) (string, error) {
	cleanParent, err := filepath.Abs(filepath.Clean(strings.TrimSpace(parent)))
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
		return "", fmt.Errorf("invalid folder name")
	}
	target := filepath.Join(cleanParent, trimmed)
	if err := os.MkdirAll(target, 0o750); err != nil {
		return "", err
	}
	return target, nil
}
