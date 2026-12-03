package storage

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SysFS reads the disk inventory from a Linux /sys tree (docs/modules/storage.md §2). It is read-only and never
// opens a block device.
type SysFS struct {
	SysRoot   string // default /sys
	Mounts    string // default /proc/mounts
	ByIDDir   string // default /dev/disk/by-id
	SMART     Runner // nil: no SMART probing
	PoolDisks map[string]string
}

func (s SysFS) sysRoot() string {
	if s.SysRoot == "" {
		return "/sys"
	}
	return s.SysRoot
}

// Disks returns the physical block devices, their mounts and pool membership.
func (s SysFS) Disks(ctx context.Context) ([]Disk, error) {
	blockDir := filepath.Join(s.sysRoot(), "block")
	entries, err := os.ReadDir(blockDir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", blockDir, err)
	}
	mounts := s.mounts()
	byID := s.byID()
	out := []Disk{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram") ||
			strings.HasPrefix(name, "dm-") || strings.HasPrefix(name, "md") || strings.HasPrefix(name, "sr") {
			continue
		}
		dev := filepath.Join(blockDir, name)
		if !isPhysical(dev) {
			continue
		}
		d := Disk{Device: "/dev/" + name, Tags: []string{}}
		d.SizeBytes = readInt(filepath.Join(dev, "size")) * 512
		d.Rotational = readText(filepath.Join(dev, "queue", "rotational")) == "1"
		d.Removable = readText(filepath.Join(dev, "removable")) == "1"
		d.Model = strings.TrimSpace(readText(filepath.Join(dev, "device", "model")))
		d.Serial = strings.TrimSpace(readText(filepath.Join(dev, "device", "serial")))
		if d.Serial == "" {
			d.Serial = strings.TrimSpace(readText(filepath.Join(dev, "device", "wwid")))
		}
		d.Transport = transportOf(dev)
		switch {
		case strings.HasPrefix(name, "nvme"):
			d.Type, d.Transport = "NVMe", "NVMe"
		case d.Rotational:
			d.Type = "HDD"
		default:
			d.Type = "SSD"
		}
		d.ID = byID[dev]
		if d.ID == "" {
			d.ID = d.Device
		}
		if parts, err := os.ReadDir(dev); err == nil {
			for _, p := range parts {
				if _, err := os.Stat(filepath.Join(dev, p.Name(), "partition")); err == nil {
					d.Partitions++
				}
			}
		}
		// Mounts of the disk, of its partitions and of anything stacked on them (LVM, LUKS, md): a disk that carries
		// the root filesystem through a mapper device must never look free.
		d.Mountpoints = appendUnique([]string{}, mounts[d.Device]...)
		d.Mountpoints = appendUnique(d.Mountpoints, s.holderMounts(dev, mounts, 0)...)
		for _, mp := range d.Mountpoints {
			if mp == "/" || mp == "/boot" || mp == "/boot/efi" || mp == "/usr" {
				d.Boot = true
			}
		}
		if s.PoolDisks != nil {
			d.Pool = s.PoolDisks[d.ID]
			if d.Pool == "" {
				d.Pool = s.PoolDisks[d.Device]
			}
		}
		if s.SMART != nil && d.Type != "USB" {
			applySMART(ctx, s.SMART, &d)
		}
		out = append(out, d)
	}
	return out, nil
}

// isPhysical skips virtual devices: only SCSI/NVMe/virtio hosts expose a "device" subdirectory.
func isPhysical(dev string) bool {
	if _, err := os.Stat(filepath.Join(dev, "device")); err == nil {
		return true
	}
	return false
}

func (s SysFS) mounts() map[string][]string {
	file := s.Mounts
	if file == "" {
		file = "/proc/mounts"
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	out := map[string][]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 || !strings.HasPrefix(fields[0], "/dev/") {
			continue
		}
		dev := fields[0]
		mp := strings.ReplaceAll(fields[1], `\040`, " ")
		out[dev] = append(out[dev], mp)
		// partition mount → attribute to the whole disk too
		if base := wholeDisk(dev); base != dev {
			out[base] = append(out[base], mp)
		}
	}
	return out
}

// wholeDisk maps a partition node to its disk: /dev/sda3 → /dev/sda, /dev/nvme0n1p2 → /dev/nvme0n1,
// /dev/mmcblk0p1 → /dev/mmcblk0. Anything that is not a partition (including nvme0n1 itself and /dev/mapper/*)
// is returned unchanged.
func wholeDisk(dev string) string {
	name, ok := strings.CutPrefix(dev, "/dev/")
	if !ok || strings.Contains(name, "/") {
		return dev
	}
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	if i == len(name) || i == 0 {
		return dev // no trailing number
	}
	// nvme0n1p2, mmcblk0p1: the partition number follows a "p" that itself follows a digit
	if i >= 2 && name[i-1] == 'p' && name[i-2] >= '0' && name[i-2] <= '9' {
		return "/dev/" + name[:i-1]
	}
	if strings.HasPrefix(name, "nvme") || strings.HasPrefix(name, "mmcblk") {
		return dev // nvme0n1, mmcblk0: the trailing number belongs to the disk name
	}
	return "/dev/" + name[:i]
}

// holderMounts lists the mount points of devices stacked on a disk or on one of its partitions (device-mapper,
// md), following /sys/block/<dev>/**/holders. A holder that is not mounted (an LVM physical volume, a LUKS or
// RAID member) is still reported, as "holder:<name>", so the disk is not offered as free.
func (s SysFS) holderMounts(dev string, mounts map[string][]string, depth int) []string {
	if depth > 4 {
		return nil
	}
	dirs := []string{dev}
	if parts, err := os.ReadDir(dev); err == nil {
		for _, p := range parts {
			if _, err := os.Stat(filepath.Join(dev, p.Name(), "partition")); err == nil {
				dirs = append(dirs, filepath.Join(dev, p.Name()))
			}
		}
	}
	var out []string
	for _, dir := range dirs {
		holders, err := os.ReadDir(filepath.Join(dir, "holders"))
		if err != nil {
			continue
		}
		for _, h := range holders {
			name := h.Name()
			hdev := filepath.Join(s.sysRoot(), "block", name)
			found := append([]string{}, mounts["/dev/"+name]...)
			if dm := readText(filepath.Join(hdev, "dm", "name")); dm != "" {
				found = append(found, mounts["/dev/mapper/"+dm]...)
			}
			found = append(found, s.holderMounts(hdev, mounts, depth+1)...)
			if len(found) == 0 {
				found = []string{"holder:" + name}
			}
			out = appendUnique(out, found...)
		}
	}
	return out
}

func appendUnique(dst []string, add ...string) []string {
	for _, a := range add {
		dup := false
		for _, d := range dst {
			if d == a {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, a)
		}
	}
	return dst
}

func (s SysFS) byID() map[string]string {
	dir := s.ByIDDir
	if dir == "" {
		dir = "/dev/disk/by-id"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, e := range entries {
		n := e.Name()
		if strings.Contains(n, "-part") {
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		if _, ok := out[target]; ok {
			continue // keep the first (ata-/wwn-/nvme- ordering)
		}
		out[target] = filepath.Join(dir, n)
	}
	return out
}

func readText(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readInt(p string) int64 {
	n, _ := strconv.ParseInt(readText(p), 10, 64)
	return n
}

func transportOf(dev string) string {
	if target, err := filepath.EvalSymlinks(dev); err == nil {
		switch {
		case strings.Contains(target, "/nvme"):
			return "NVMe"
		case strings.Contains(target, "/usb"):
			return "USB"
		case strings.Contains(target, "/virtio"):
			return "virtio"
		}
	}
	if readText(filepath.Join(dev, "device", "transport")) == "sas" {
		return "SAS"
	}
	return "SATA"
}

// applySMART reads the SMART health, temperature and power-on hours when smartctl is available. Failure is silent:
// SMART is optional and many virtual disks do not support it.
func applySMART(ctx context.Context, run Runner, d *Disk) {
	out, err := run.Run(ctx, "smartctl", "-j", "-H", "-A", d.Device)
	if err != nil || len(out) == 0 {
		return
	}
	passed, temp, hours, ok := ParseSMARTJSON(out)
	if !ok {
		return
	}
	d.SMARTPassed = &passed
	if temp > 0 {
		d.TemperatureC = &temp
	}
	if hours > 0 {
		d.PowerOnHours = &hours
	}
}
