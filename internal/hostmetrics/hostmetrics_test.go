package hostmetrics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCPUStatLine(t *testing.T) {
	// A real /proc/stat first line: user nice system idle iowait irq softirq steal guest guest_nice
	ticks, err := parseCPUStatLine("cpu  10132153 290696 3084719 46828483 16683 0 25195 0 175628 0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantTotal := uint64(10132153 + 290696 + 3084719 + 46828483 + 16683 + 0 + 25195 + 0 + 175628 + 0)
	if ticks.Total != wantTotal {
		t.Errorf("Total = %d, want %d", ticks.Total, wantTotal)
	}
	if ticks.Idle != 46828483 {
		t.Errorf("Idle = %d, want 46828483", ticks.Idle)
	}
}

func TestParseCPUStatLine_NotCPULine(t *testing.T) {
	if _, err := parseCPUStatLine("intr 12345 0 0"); err == nil {
		t.Fatal("expected an error for a non-cpu line")
	}
}

func TestParseMeminfo(t *testing.T) {
	const sample = `MemTotal:       16384000 kB
MemFree:         1000000 kB
MemAvailable:   10000000 kB
Buffers:          200000 kB
Cached:          5000000 kB
`
	got, err := parseMeminfo(strings.NewReader(sample))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.TotalBytes != 16384000*1024 {
		t.Errorf("TotalBytes = %d, want %d", got.TotalBytes, uint64(16384000*1024))
	}
	wantUsed := uint64((16384000 - 10000000) * 1024)
	if got.UsedBytes != wantUsed {
		t.Errorf("UsedBytes = %d, want %d", got.UsedBytes, wantUsed)
	}
}

func TestParseMeminfo_MissingMemTotalIsError(t *testing.T) {
	if _, err := parseMeminfo(strings.NewReader("MemFree: 100 kB\n")); err == nil {
		t.Fatal("expected an error when MemTotal is absent")
	}
}

func TestParseDiskstats_OnlySumsKnownRealDevices(t *testing.T) {
	// Real /proc/diskstats shape: major minor name reads_completed
	// reads_merged sectors_read ms_reading writes_completed writes_merged
	// sectors_written ms_writing ...
	const sample = `   8       0 sda 1000 0 20000 0 500 0 10000 0 0 0 0
   8       1 sda1 10 0 200 0 5 0 100 0 0 0 0
   9       0 md0 1000 0 20000 0 500 0 10000 0 0 0 0
 259       0 nvme0n1 2000 0 40000 0 900 0 30000 0 0 0 0
`
	names := map[string]bool{"sda": true, "nvme0n1": true} // matches internal/samba.DiscoverBlockDevices' own filtering (partitions and md excluded)
	ticks := parseDiskstats(strings.NewReader(sample), names)
	wantRead := uint64(20000 + 40000)
	wantWrite := uint64(10000 + 30000)
	if ticks.ReadSectors != wantRead {
		t.Errorf("ReadSectors = %d, want %d (sda1/md0 must be excluded)", ticks.ReadSectors, wantRead)
	}
	if ticks.WriteSectors != wantWrite {
		t.Errorf("WriteSectors = %d, want %d", ticks.WriteSectors, wantWrite)
	}
}

func TestParsePhysicalMounts_SkipsVirtualAndBindMounts(t *testing.T) {
	const sample = `/dev/sda2 / ext4 rw,relatime 0 0
proc /proc proc rw,nosuid,nodev,noexec 0 0
tmpfs /run tmpfs rw,nosuid 0 0
/dev/sdb1 /mnt/storage ext4 rw,relatime 0 0
overlay /var/lib/docker/overlay2/abc/merged overlay rw 0 0
/dev/sda2 /mnt/storage/bind ext4 rw,bind 0 0
`
	entries := parsePhysicalMounts([]byte(sample))
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2 (/ and /mnt/storage): %+v", len(entries), entries)
	}
	if entries[0].MountPoint != "/" || entries[0].Device != "/dev/sda2" {
		t.Errorf("entries[0] = %+v, want / on /dev/sda2", entries[0])
	}
	if entries[1].MountPoint != "/mnt/storage" || entries[1].Device != "/dev/sdb1" {
		t.Errorf("entries[1] = %+v, want /mnt/storage on /dev/sdb1", entries[1])
	}
}

func TestParsePhysicalMounts_DedupesRepeatedMountPoint(t *testing.T) {
	const sample = `/dev/sda2 / ext4 rw 0 0
/dev/sda2 / ext4 rw 0 0
`
	entries := parsePhysicalMounts([]byte(sample))
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1 (deduped)", len(entries))
	}
}

func TestParsePhysicalMounts_ReadOnly(t *testing.T) {
	// errors=remount-ro is an ordinary option on a writable ext4 root and
	// must not be mistaken for the mount being read-only.
	const sample = `/dev/sdd / ext4 rw,relatime,errors=remount-ro 0 0
/dev/sdb /usr/src/headers ext4 ro,relatime 0 0
`
	entries := parsePhysicalMounts([]byte(sample))
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(entries), entries)
	}
	if entries[0].ReadOnly {
		t.Errorf("/ reported read-only: %+v", entries[0])
	}
	if !entries[1].ReadOnly {
		t.Errorf("ro mount not reported read-only: %+v", entries[1])
	}
}

func TestReadHwmonChips_SkipsZeroAndReadsLabel(t *testing.T) {
	dir := t.TempDir()
	hwmonDir := filepath.Join(dir, "hwmon0")
	if err := os.MkdirAll(hwmonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(hwmonDir, "temp1_input"), "45000")
	writeFile(t, filepath.Join(hwmonDir, "temp1_label"), "Package id 0")
	writeFile(t, filepath.Join(hwmonDir, "temp2_input"), "0") // a lot of drivers report a bogus 0 for an absent sensor
	writeFile(t, filepath.Join(hwmonDir, "name"), "coretemp")

	orig := hwmonGlobPattern
	hwmonGlobPattern = filepath.Join(dir, "hwmon*", "temp*_input")
	defer func() { hwmonGlobPattern = orig }()

	sensors := allSensors()
	if len(sensors) != 1 {
		t.Fatalf("got %d sensors, want 1 (temp2's bogus 0 must be excluded): %+v", len(sensors), sensors)
	}
	if sensors[0].Celsius != 45 {
		t.Errorf("Celsius = %v, want 45", sensors[0].Celsius)
	}
	if sensors[0].Label != "Package id 0" {
		t.Errorf("Label = %q, want the temp1_label contents", sensors[0].Label)
	}
}

func TestReadHwmonChips_FallsBackToChipNameWhenNoLabel(t *testing.T) {
	dir := t.TempDir()
	hwmonDir := filepath.Join(dir, "hwmon0")
	if err := os.MkdirAll(hwmonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(hwmonDir, "temp1_input"), "38000")
	writeFile(t, filepath.Join(hwmonDir, "name"), "nvme")

	orig := hwmonGlobPattern
	hwmonGlobPattern = filepath.Join(dir, "hwmon*", "temp*_input")
	defer func() { hwmonGlobPattern = orig }()

	sensors := allSensors()
	if len(sensors) != 1 {
		t.Fatalf("got %d sensors, want 1", len(sensors))
	}
	if sensors[0].Label != "nvme temp1" {
		t.Errorf("Label = %q, want \"nvme temp1\"", sensors[0].Label)
	}
}

func TestReadHwmonChips_NoHwmonTreeIsEmptyNotError(t *testing.T) {
	orig := hwmonGlobPattern
	hwmonGlobPattern = filepath.Join(t.TempDir(), "nonexistent", "temp*_input")
	defer func() { hwmonGlobPattern = orig }()

	sensors := allSensors()
	if sensors == nil {
		t.Fatal("expected a non-nil empty slice, got nil")
	}
	if len(sensors) != 0 {
		t.Errorf("got %d sensors, want 0", len(sensors))
	}
}

func withHwmonTree(t *testing.T, setup func(dir string)) {
	t.Helper()
	dir := t.TempDir()
	setup(dir)
	orig := hwmonGlobPattern
	hwmonGlobPattern = filepath.Join(dir, "hwmon*", "temp*_input")
	t.Cleanup(func() { hwmonGlobPattern = orig })
}

func TestReadCPUTemperature_PrefersPackageLabelOverCoreSensors(t *testing.T) {
	withHwmonTree(t, func(dir string) {
		chip := filepath.Join(dir, "hwmon0")
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(chip, "name"), "coretemp")
		writeFile(t, filepath.Join(chip, "temp1_input"), "50000")
		writeFile(t, filepath.Join(chip, "temp1_label"), "Package id 0")
		writeFile(t, filepath.Join(chip, "temp2_input"), "48000")
		writeFile(t, filepath.Join(chip, "temp2_label"), "Core 0")
	})

	got := ReadCPUTemperature()
	if got == nil {
		t.Fatal("got nil, want the coretemp Package sensor")
	}
	if got.Celsius != 50 {
		t.Errorf("Celsius = %v, want 50 (the Package sensor, not Core 0)", got.Celsius)
	}
}

func TestReadCPUTemperature_MatchesK10temp(t *testing.T) {
	withHwmonTree(t, func(dir string) {
		chip := filepath.Join(dir, "hwmon0")
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(chip, "name"), "k10temp")
		writeFile(t, filepath.Join(chip, "temp1_input"), "42000")
		writeFile(t, filepath.Join(chip, "temp1_label"), "Tdie")
	})

	got := ReadCPUTemperature()
	if got == nil || got.Celsius != 42 {
		t.Fatalf("got %+v, want an AMD k10temp Tdie reading of 42", got)
	}
}

func TestReadCPUTemperature_NilWhenNoKnownCPUChip(t *testing.T) {
	withHwmonTree(t, func(dir string) {
		chip := filepath.Join(dir, "hwmon0")
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(chip, "name"), "nvme") // a real chip, just not a CPU one
		writeFile(t, filepath.Join(chip, "temp1_input"), "55000")
	})

	if got := ReadCPUTemperature(); got != nil {
		t.Errorf("got %+v, want nil (nvme is not a CPU-temperature driver)", got)
	}
}

func TestReadChipsetTemperature_OnlyMatchesPCHDriver(t *testing.T) {
	withHwmonTree(t, func(dir string) {
		chip := filepath.Join(dir, "hwmon0")
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(chip, "name"), "pch_cannonlake")
		writeFile(t, filepath.Join(chip, "temp1_input"), "44000")
	})

	got := ReadChipsetTemperature()
	if got == nil || got.Celsius != 44 {
		t.Fatalf("got %+v, want a pch_cannonlake reading of 44", got)
	}
}

func TestReadChipsetTemperature_NilForGenericSuperIOChip(t *testing.T) {
	// A super-I/O chip (nct6775 and similar) often exposes a board sensor,
	// but under board-specific labels that can't be reliably identified as
	// "the chipset" without guessing -- must stay nil, not a guessed value.
	withHwmonTree(t, func(dir string) {
		chip := filepath.Join(dir, "hwmon0")
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(chip, "name"), "nct6775")
		writeFile(t, filepath.Join(chip, "temp1_input"), "40000")
		writeFile(t, filepath.Join(chip, "temp1_label"), "SYSTIN")
	})

	if got := ReadChipsetTemperature(); got != nil {
		t.Errorf("got %+v, want nil (nct6775 is not a recognized PCH driver)", got)
	}
}

func TestWholeDiskDevice(t *testing.T) {
	cases := map[string]string{
		"/dev/sda2":      "/dev/sda",
		"/dev/sda":       "/dev/sda",
		"/dev/nvme0n1p2": "/dev/nvme0n1",
		"/dev/nvme0n1":   "/dev/nvme0n1",
		"/dev/mmcblk0p1": "/dev/mmcblk0",
		"/dev/vda1":      "/dev/vda",
		"tmpfs":          "tmpfs", // not a /dev path at all -- returned unchanged, never guessed at
	}
	for in, want := range cases {
		if got := wholeDiskDevice(in); got != want {
			t.Errorf("wholeDiskDevice(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRootDiskDevice_StripsPartitionSuffix(t *testing.T) {
	dir := t.TempDir()
	mountsFile := filepath.Join(dir, "mounts")
	writeFile(t, mountsFile, "/dev/nvme0n1p2 / ext4 rw,relatime 0 0\ntmpfs /run tmpfs rw 0 0\n")

	orig := procMountsPath
	procMountsPath = mountsFile
	defer func() { procMountsPath = orig }()

	if got := RootDiskDevice(); got != "/dev/nvme0n1" {
		t.Errorf("RootDiskDevice() = %q, want /dev/nvme0n1", got)
	}
}

func TestRootDiskDevice_EmptyWhenNoRootMount(t *testing.T) {
	dir := t.TempDir()
	mountsFile := filepath.Join(dir, "mounts")
	writeFile(t, mountsFile, "tmpfs /run tmpfs rw 0 0\n")

	orig := procMountsPath
	procMountsPath = mountsFile
	defer func() { procMountsPath = orig }()

	if got := RootDiskDevice(); got != "" {
		t.Errorf("RootDiskDevice() = %q, want \"\"", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// allSensors flattens every hwmon sensor into one list.
func allSensors() []TemperatureSensor {
	sensors := []TemperatureSensor{}
	for _, chip := range readHwmonChips() {
		sensors = append(sensors, chip.Sensors...)
	}
	return sensors
}
