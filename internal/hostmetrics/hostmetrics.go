// Package hostmetrics reads host-level CPU, memory, disk I/O, temperature,
// and volume data directly from /proc and /sys -- the same dependency-free
// approach internal/sysinfo and internal/diskstat already use, deliberately
// not github.com/shirou/gopsutil/v3 (this project keeps a small dependency
// footprint everywhere, and every value read here already has a well-known plain-text kernel interface, so a library buys
// nothing but a new dependency).
//
// Every reader here degrades to a zero value (or an error the caller is
// expected to treat as "unknown," not fatal) rather than panicking or
// blocking -- this is monitoring telemetry, not a load-bearing signal, same
// contract as sysinfo/diskstat. In particular this makes every reader here
// safely callable on a host with no /proc or /sys at all (this project's
// own Windows dev machine).
package hostmetrics

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/buadamlaz/sambly/internal/diskstat"
	"github.com/buadamlaz/sambly/internal/samba"
)

// diskSectorBytes is the kernel's own fixed accounting unit for
// /proc/diskstats' sector counters -- independent of a device's real
// physical sector size (512e/4Kn drives report sectors in this unit
// regardless).
const diskSectorBytes = 512

// Package-level, not const, so tests can point these at fixture files
// instead of the real /proc and /sys trees (the same pattern smart.go uses
// for sysBlockPath).
var (
	procStatPath      = "/proc/stat"
	procMeminfoPath   = "/proc/meminfo"
	procDiskstatsPath = "/proc/diskstats"
	procMountsPath    = "/proc/mounts"
	hwmonGlobPattern  = "/sys/class/hwmon/hwmon*/temp*_input"
)

// CPUTicks is a raw cumulative sample from /proc/stat's "cpu " line. A
// single sample means nothing on its own -- the sampler subtracts two
// samples a known interval apart to derive a percentage.
type CPUTicks struct {
	Idle  uint64
	Total uint64
}

// ReadCPUTicks parses /proc/stat's first line: "cpu user nice system idle
// iowait irq softirq steal guest guest_nice" (guest/guest_nice are already
// counted inside user/nice by the kernel, not summed again here).
func ReadCPUTicks() (CPUTicks, error) {
	data, err := os.ReadFile(procStatPath)
	if err != nil {
		return CPUTicks{}, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return parseCPUStatLine(line)
}

func parseCPUStatLine(line string) (CPUTicks, error) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return CPUTicks{}, fmt.Errorf("hostmetrics: unexpected /proc/stat format")
	}
	var ticks CPUTicks
	for i, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			continue
		}
		ticks.Total += v
		if i == 3 { // idle is the 4th value after "cpu"
			ticks.Idle = v
		}
	}
	return ticks, nil
}

// MemoryReading is a point-in-time memory snapshot -- no delta needed,
// unlike CPU/disk ticks.
type MemoryReading struct {
	TotalBytes uint64
	UsedBytes  uint64
}

// ReadMemory parses /proc/meminfo. "Used" is TotalBytes-MemAvailable
// (MemAvailable already accounts for reclaimable page cache/buffers the
// kernel would actually give back under memory pressure -- the same
// definition `free -h`'s "available" column and htop use, and simpler and
// more accurate than re-deriving it from MemFree+Buffers+Cached by hand).
func ReadMemory() (MemoryReading, error) {
	f, err := os.Open(procMeminfoPath)
	if err != nil {
		return MemoryReading{}, err
	}
	defer f.Close()
	return parseMeminfo(f)
}

func parseMeminfo(r io.Reader) (MemoryReading, error) {
	var totalKB, availableKB uint64
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "MemTotal:"):
			totalKB = parseMeminfoKB(line)
		case strings.HasPrefix(line, "MemAvailable:"):
			availableKB = parseMeminfoKB(line)
		}
	}
	if totalKB == 0 {
		return MemoryReading{}, fmt.Errorf("hostmetrics: MemTotal not found in /proc/meminfo")
	}
	usedKB := uint64(0)
	if totalKB > availableKB {
		usedKB = totalKB - availableKB
	}
	return MemoryReading{TotalBytes: totalKB * 1024, UsedBytes: usedKB * 1024}, nil
}

func parseMeminfoKB(line string) uint64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	v, _ := strconv.ParseUint(fields[1], 10, 64)
	return v
}

// DiskIOTicks is a raw cumulative sector counter, summed across every real
// physical block device.
type DiskIOTicks struct {
	ReadSectors  uint64
	WriteSectors uint64
}

// ReadDiskIOTicks sums the read/write sector counters in /proc/diskstats
// across every real physical block device Sambly's own SMART discovery
// already knows about (internal/samba.DiscoverBlockDevices reads
// /sys/block, which already excludes partitions and virtual devices --
// loop/dm/md/ram/zram/sr/fd). Summing the underlying member disks rather
// than reading a single md/RAID device's own counters is deliberate: a
// software-RAID write fans out to every member anyway, and this avoids
// double-counting a partition against its whole disk or an md array
// against its own members.
func ReadDiskIOTicks() (DiskIOTicks, error) {
	devices, err := samba.DiscoverBlockDevices()
	if err != nil {
		return DiskIOTicks{}, err
	}
	names := make(map[string]bool, len(devices))
	for _, d := range devices {
		names[strings.TrimPrefix(d, "/dev/")] = true
	}

	f, err := os.Open(procDiskstatsPath)
	if err != nil {
		return DiskIOTicks{}, err
	}
	defer f.Close()
	return parseDiskstats(f, names), nil
}

func parseDiskstats(r io.Reader, names map[string]bool) DiskIOTicks {
	var ticks DiskIOTicks
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 || !names[fields[2]] {
			continue
		}
		readSectors, _ := strconv.ParseUint(fields[5], 10, 64)
		writeSectors, _ := strconv.ParseUint(fields[9], 10, 64)
		ticks.ReadSectors += readSectors
		ticks.WriteSectors += writeSectors
	}
	return ticks
}

// TemperatureSensor is one hwmon-reported temperature reading.
type TemperatureSensor struct {
	Key     string // stable across polls: the sensor file's own directory+name
	Label   string // the sensor's own label file, or "<chip> <name>" as a fallback
	Celsius float64
}

// hwmonChip is every temp*_input sensor exposed by one hwmon driver
// instance (one directory under /sys/class/hwmon), grouped by that
// driver's own "name" file -- e.g. "coretemp", "nvme", "pch_skylake".
// Grouping by chip (not just a flat sensor list) is what lets
// ReadCPUTemperature/ReadChipsetTemperature identify a sensor by which
// real driver reported it, rather than guessing from a label string alone.
type hwmonChip struct {
	Name    string
	Sensors []TemperatureSensor
}

// readHwmonChips walks /sys/class/hwmon directly, the same tree
// lm-sensors reads. Returns an empty (never nil) slice on a host with no
// exposed hwmon sensors -- common on VMs/containers -- since that is a
// real, valid answer, not a failure.
func readHwmonChips() []hwmonChip {
	matches, _ := filepath.Glob(hwmonGlobPattern)
	sort.Strings(matches)

	chipsByDir := map[string]*hwmonChip{}
	var order []string
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		milliC, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			continue
		}
		celsius := float64(milliC) / 1000
		if celsius <= 0 || celsius > 150 {
			continue // a lot of drivers report a bogus 0 (or occasionally a garbage huge value) for an absent/unsupported sensor
		}

		dir := filepath.Dir(m)
		chip, ok := chipsByDir[dir]
		if !ok {
			name := dir
			if b, err := os.ReadFile(filepath.Join(dir, "name")); err == nil {
				name = strings.TrimSpace(string(b))
			}
			chip = &hwmonChip{Name: name}
			chipsByDir[dir] = chip
			order = append(order, dir)
		}

		base := strings.TrimSuffix(filepath.Base(m), "_input")
		label := base
		if b, err := os.ReadFile(filepath.Join(dir, base+"_label")); err == nil && strings.TrimSpace(string(b)) != "" {
			label = strings.TrimSpace(string(b))
		} else {
			label = chip.Name + " " + base
		}
		chip.Sensors = append(chip.Sensors, TemperatureSensor{Key: dir + "/" + base, Label: label, Celsius: celsius})
	}

	chips := make([]hwmonChip, 0, len(order))
	for _, dir := range order {
		chips = append(chips, *chipsByDir[dir])
	}
	return chips
}

// cpuChipNamePattern matches the hwmon driver names Linux actually uses
// for a CPU package/die sensor -- coretemp (Intel), k10temp/zenpower
// (AMD), cpu_thermal/cpu-thermal (ARM SoCs). Unlike Chipset below, this is
// specific and reliable: every mainstream x86 CPU exposes one of these.
var cpuChipNamePattern = regexp.MustCompile(`(?i)^(coretemp|k10temp|zenpower|cpu[_-]thermal)$`)

// cpuLabelPreference picks the single most representative sensor when a
// CPU chip reports several (e.g. coretemp exposes "Package id 0" plus one
// sensor per core) -- checked in order, first match wins.
var cpuLabelPreference = []string{"package", "tdie", "tctl"}

// ReadCPUTemperature returns the host's real CPU package/die temperature,
// or nil if no known CPU-temperature driver is exposing one (e.g. running
// in a container, or a CPU/kernel combination coretemp/k10temp doesn't
// support).
func ReadCPUTemperature() *TemperatureSensor {
	for _, chip := range readHwmonChips() {
		if !cpuChipNamePattern.MatchString(chip.Name) {
			continue
		}
		if s := preferredSensor(chip.Sensors, cpuLabelPreference); s != nil {
			return s
		}
	}
	return nil
}

// chipsetChipNamePattern matches Linux's own PCH (Platform Controller
// Hub) hwmon drivers -- pch_skylake, pch_cannonlake, etc. Deliberately
// narrow: there is no universal "motherboard chipset" hwmon sensor the way
// there is for CPU. Generic super-I/O chips (nct6775 and similar) DO
// often expose a board-level sensor, but under board-specific, unverified
// labels ("SYSTIN", "AUXTIN", ...) that vary per motherboard model and
// can't be reliably identified as "the chipset" without guessing --
// deliberately not matched here, so this returns nil (never a fabricated
// value) on the large majority of boards with no real PCH sensor exposed.
var chipsetChipNamePattern = regexp.MustCompile(`(?i)^pch_`)

// ReadChipsetTemperature returns the host's real PCH temperature, or nil
// if this host's motherboard doesn't expose one via a Linux PCH driver
// (true for most boards).
func ReadChipsetTemperature() *TemperatureSensor {
	for _, chip := range readHwmonChips() {
		if !chipsetChipNamePattern.MatchString(chip.Name) {
			continue
		}
		if len(chip.Sensors) > 0 {
			s := chip.Sensors[0]
			return &s
		}
	}
	return nil
}

// preferredSensor returns the first sensor whose label contains one of
// labelSubstrings (checked in order), falling back to the chip's first
// sensor if none match, or nil if the chip reported no sensors at all.
func preferredSensor(sensors []TemperatureSensor, labelSubstrings []string) *TemperatureSensor {
	for _, want := range labelSubstrings {
		for _, s := range sensors {
			if strings.Contains(strings.ToLower(s.Label), want) {
				cp := s
				return &cp
			}
		}
	}
	if len(sensors) > 0 {
		cp := sensors[0]
		return &cp
	}
	return nil
}

// partitionSuffixPattern strips a partition suffix off a device path to
// get the whole physical disk: "/dev/sda2" -> "/dev/sda", "/dev/nvme0n1p2"
// -> "/dev/nvme0n1", "/dev/mmcblk0p1" -> "/dev/mmcblk0". A device that
// doesn't match either shape (already a whole disk, or a naming scheme
// this doesn't recognize) is returned unchanged.
var partitionSuffixPattern = regexp.MustCompile(`^(/dev/(?:nvme\d+n\d+|mmcblk\d+))p\d+$|^(/dev/[a-z]+)\d+$`)

func wholeDiskDevice(partition string) string {
	m := partitionSuffixPattern.FindStringSubmatch(partition)
	if m == nil {
		return partition
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// RootDiskDevice returns the whole physical disk backing the "/" mount
// (e.g. "/dev/sda", not "/dev/sda2"), matching the device naming
// samba.DiscoverBlockDevices/SMART already use -- this is what lets the
// Monitoring screen's Temperature card show the real temperature of the
// disk the OS is actually installed on, sourced from SMART rather than a
// hwmon sensor (SATA/NVMe temperature isn't reliably exposed via hwmon at
// all without the right kernel module loaded, whereas smartctl already
// reads it directly). Returns "" if /proc/mounts has no "/" entry -- see
// ReadVolumes for the same underlying parse.
func RootDiskDevice() string {
	data, err := os.ReadFile(procMountsPath)
	if err != nil {
		return ""
	}
	for _, e := range parsePhysicalMounts(data) {
		if e.MountPoint == "/" {
			return wholeDiskDevice(e.Device)
		}
	}
	return ""
}

// Volume is one real, physical filesystem mount.
type Volume struct {
	MountPoint string
	Device     string
	FSType     string
	TotalBytes uint64
	FreeBytes  uint64
	ReadOnly   bool // mounted "ro": being full is normal, there is nothing to free up
}

// virtualFSTypes denylists mount types that aren't a real disk-backed
// filesystem -- the same "physical only" distinction gopsutil's
// disk.PartitionsWithContext(ctx, false) makes, done here with the kernel's
// own /proc/mounts instead of a library.
var virtualFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "tmpfs": true, "devtmpfs": true, "devpts": true,
	"cgroup": true, "cgroup2": true, "overlay": true, "squashfs": true, "efivarfs": true,
	"mqueue": true, "pstore": true, "bpf": true, "tracefs": true, "debugfs": true,
	"configfs": true, "fusectl": true, "autofs": true, "binfmt_misc": true,
	"securityfs": true, "hugetlbfs": true, "rpc_pipefs": true, "nsfs": true, "ramfs": true,
}

// mountEntry is one physical mount as parsed from /proc/mounts, before its
// usage is looked up.
type mountEntry struct {
	Device     string
	MountPoint string
	FSType     string
	ReadOnly   bool
}

// parsePhysicalMounts reads /proc/mounts and keeps only real, physical
// mounts: device path starts with "/dev/" and its fstype isn't in the
// virtual denylist above. Deduped by BOTH mount point and device -- a bind
// mount of an already-listed device (e.g. `mount --bind /mnt/storage
// /mnt/storage/bind`) reuses the same device string at a second mount
// point, and keeping it as a second "volume" would double-count the same
// underlying space in the UI.
func parsePhysicalMounts(data []byte) []mountEntry {
	seenMountPoint := map[string]bool{}
	seenDevice := map[string]bool{}
	var entries []mountEntry
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		device, mountPoint, fsType := fields[0], fields[1], fields[2]
		if !strings.HasPrefix(device, "/dev/") || virtualFSTypes[fsType] {
			continue
		}
		if seenMountPoint[mountPoint] || seenDevice[device] {
			continue
		}
		seenMountPoint[mountPoint] = true
		seenDevice[device] = true
		readOnly := len(fields) > 3 && slices.Contains(strings.Split(fields[3], ","), "ro")
		entries = append(entries, mountEntry{Device: device, MountPoint: mountPoint, FSType: fsType, ReadOnly: readOnly})
	}
	return entries
}

// ReadVolumes lists real, physical filesystem mounts from /proc/mounts,
// with each one's total/free space read via internal/diskstat.Stat (the
// same statfs-based reader the Shares screen's own per-share usage bar
// already uses).
func ReadVolumes() ([]Volume, error) {
	data, err := os.ReadFile(procMountsPath)
	if err != nil {
		return nil, err
	}

	var volumes []Volume
	for _, e := range parsePhysicalMounts(data) {
		usage, err := diskstat.Stat(e.MountPoint)
		if err != nil {
			continue
		}
		volumes = append(volumes, Volume{
			MountPoint: e.MountPoint, Device: e.Device, FSType: e.FSType,
			TotalBytes: usage.TotalBytes, FreeBytes: usage.FreeBytes, ReadOnly: e.ReadOnly,
		})
	}

	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].MountPoint == "/" {
			return true
		}
		if volumes[j].MountPoint == "/" {
			return false
		}
		return volumes[i].MountPoint < volumes[j].MountPoint
	})
	return volumes, nil
}
