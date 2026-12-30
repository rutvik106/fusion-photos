//go:build !windows

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func fsSpace(path string) (int64, int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := int64(st.Bsize)
	total := int64(st.Blocks) * bsize
	free := int64(st.Bavail) * bsize
	return total, free, nil
}

func listHostDrives() []hostDrive {
	var drives []hostDrive
	seen := map[string]bool{}

	add := func(path, name, kind, suggested string) {
		abs, err := filepath.Abs(filepath.Clean(path))
		if err != nil || seen[abs] {
			return
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return
		}
		seen[abs] = true
		total, free, _ := fsSpace(abs)
		writable := probeDirWritable(abs)
		hasData := hasFusionMarker(abs) || hasFusionMarker(suggested)
		drives = append(drives, hostDrive{
			Path:            abs,
			Name:            name,
			Kind:            kind,
			TotalBytes:      total,
			FreeBytes:       free,
			Writable:        writable,
			HasExistingData: hasData,
			SuggestedPath:   suggested,
		})
	}

	if home, err := os.UserHomeDir(); err == nil {
		suggested := filepath.Join(home, "FusionPhotos")
		add(home, "Home Folder ("+filepath.Base(home)+")", "folder", suggested)
	}

	switch runtime.GOOS {
	case "darwin":
		if ents, err := os.ReadDir("/Volumes"); err == nil {
			for _, ent := range ents {
				name := ent.Name()
				if strings.HasPrefix(name, ".") || isDarwinSystemVolume(name) {
					continue
				}
				full := filepath.Join("/Volumes", name)
				// macOS creates a symlink in /Volumes pointing to "/" for the boot drive.
				if target, err := os.Readlink(full); err == nil && target == "/" {
					continue
				}
				add(full, name, "external", filepath.Join(full, "FusionPhotos"))
			}
		}
		add("/", "System Disk", "internal", "/FusionPhotos")
	default:
		// Linux / containers: inspect /proc/mounts for real filesystems and common mount roots.
		if f, err := os.Open("/proc/mounts"); err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				fields := strings.Fields(sc.Text())
				if len(fields) < 3 {
					continue
				}
				mp, fstype := fields[1], fields[2]
				if isVirtualFS(fstype) || isNoiseMount(mp) {
					continue
				}
				kind := "external"
				name := filepath.Base(mp)
				if mp == "/" {
					kind = "internal"
					name = "System Disk (/)"
				} else if fstype == "nfs" || fstype == "nfs4" || fstype == "cifs" || fstype == "smb3" {
					kind = "network"
				}
				add(mp, name, kind, filepath.Join(mp, "FusionPhotos"))
			}
		}
		// Docker containers often bind host drives directly at /storage or /mnt/*.
		for _, root := range []string{"/storage", "/mnt", "/media"} {
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				if root == "/storage" {
					add(root, "Mounted Storage (/storage)", "external", filepath.Join(root, "FusionPhotos"))
				} else if ents, err := os.ReadDir(root); err == nil {
					for _, ent := range ents {
						if ent.IsDir() && !strings.HasPrefix(ent.Name(), ".") {
							p := filepath.Join(root, ent.Name())
							add(p, ent.Name(), "external", filepath.Join(p, "FusionPhotos"))
						}
					}
				}
			}
		}
		add("/", "System Disk (/)", "internal", "/FusionPhotos")
	}

	return drives
}

func isDarwinSystemVolume(name string) bool {
	switch name {
	case "Recovery", "Preboot", "VM", "Update", "xarts", "iSCPreboot", "Hardware":
		return true
	default:
		return false
	}
}

func isVirtualFS(fstype string) bool {
	switch fstype {
	case "proc", "sysfs", "tmpfs", "devtmpfs", "devpts", "cgroup", "cgroup2",
		"pstore", "securityfs", "debugfs", "tracefs", "configfs", "fusectl",
		"hugetlbfs", "mqueue", "squashfs", "nsfs", "ramfs", "autofs", "rpc_pipefs":
		return true
	default:
		return false
	}
}

func isNoiseMount(mp string) bool {
	for _, prefix := range []string{"/proc", "/sys", "/dev", "/run/credentials", "/snap", "/boot"} {
		if mp == prefix || strings.HasPrefix(mp, prefix+"/") {
			return true
		}
	}
	return false
}
