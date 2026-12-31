package samba

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseSmartctlJSON_NVMeHappyPath(t *testing.T) {
	raw := `{
		"model_name": "Samsung SSD 970 EVO Plus 1TB",
		"serial_number": "S123456",
		"user_capacity": {"bytes": 1000204886016},
		"device": {"type": "nvme"},
		"smart_support": {"available": true},
		"smart_status": {"passed": true},
		"temperature": {"current": 38},
		"power_on_time": {"hours": 5000},
		"power_cycle_count": 120,
		"nvme_smart_health_information_log": {
			"critical_warning": 0,
			"available_spare": 100,
			"available_spare_threshold": 10,
			"percentage_used": 3,
			"data_units_read": 1000000,
			"data_units_written": 2000000,
			"host_reads": 500000,
			"host_writes": 600000,
			"unsafe_shutdowns": 2,
			"media_errors": 0,
			"num_err_log_entries": 0
		}
	}`

	d := parseSmartctlJSON("/dev/nvme0n1", []byte(raw))

	if d.Status != "available" || d.Health != "PASSED" {
		t.Fatalf("status/health = %q/%q, want available/PASSED", d.Status, d.Health)
	}
	if d.Type != "nvme" {
		t.Errorf("type = %q, want nvme", d.Type)
	}
	if d.Interface != "NVMe" {
		t.Errorf("interface = %q, want NVMe -- no fabricated PCIe lane/speed detail", d.Interface)
	}
	if d.DriveKind != "nvme" {
		t.Errorf("drive kind = %q, want nvme", d.DriveKind)
	}
	if d.Temperature == nil || *d.Temperature != 38 {
		t.Errorf("temperature = %v, want 38", d.Temperature)
	}
	if d.PowerOnHours == nil || *d.PowerOnHours != 5000 {
		t.Errorf("power on hours = %v, want 5000", d.PowerOnHours)
	}
	if d.PowerCycles == nil || *d.PowerCycles != 120 {
		t.Errorf("power cycles = %v, want 120", d.PowerCycles)
	}
	if d.HealthPercent == nil || *d.HealthPercent != 97 {
		t.Fatalf("health percent = %v, want 97 (100 - percentage_used)", d.HealthPercent)
	}
	if d.NVMe == nil {
		t.Fatal("nvme info missing")
	}
	if d.Attributes != nil {
		t.Errorf("attributes should be nil for an NVMe device, got %v", d.Attributes)
	}

	const wantWritten = uint64(2000000) * nvmeDataUnitBytes
	const wantRead = uint64(1000000) * nvmeDataUnitBytes
	if d.TotalWrittenBytes == nil || *d.TotalWrittenBytes != wantWritten {
		t.Errorf("total written = %v, want %d (512,000 bytes/unit, not 512)", d.TotalWrittenBytes, wantWritten)
	}
	if d.TotalReadBytes == nil || *d.TotalReadBytes != wantRead {
		t.Errorf("total read = %v, want %d", d.TotalReadBytes, wantRead)
	}
}

func TestParseSmartctlJSON_SATAHappyPath(t *testing.T) {
	raw := `{
		"model_name": "Samsung SSD 860 EVO 500GB",
		"serial_number": "S987654",
		"user_capacity": {"bytes": 500107862016},
		"device": {"type": "sat"},
		"smart_support": {"available": true},
		"smart_status": {"passed": true},
		"temperature": {"current": 34},
		"power_on_time": {"hours": 8760},
		"power_cycle_count": 45,
		"firmware_version": "SVT02B6Q",
		"rotation_rate": 0,
		"sata_version": {"string": "SATA 3.2"},
		"interface_speed": {"current": {"string": "6.0 Gb/s"}},
		"ata_smart_attributes": {
			"table": [
				{"id":9,"name":"Power_On_Hours","value":97,"worst":97,"thresh":0,"when_failed":"","raw":{"value":8760,"string":"8760"}},
				{"id":177,"name":"Wear_Leveling_Count","value":87,"worst":87,"thresh":0,"when_failed":"","raw":{"value":87,"string":"87"}},
				{"id":241,"name":"Total_LBAs_Written","value":99,"worst":99,"thresh":0,"when_failed":"","raw":{"value":123456789,"string":"123456789"}}
			]
		}
	}`

	d := parseSmartctlJSON("/dev/sda", []byte(raw))

	if d.Status != "available" || d.Health != "PASSED" {
		t.Fatalf("status/health = %q/%q, want available/PASSED", d.Status, d.Health)
	}
	if d.Type != "sata" {
		t.Errorf("type = %q, want sata (normalized from smartctl's own \"sat\")", d.Type)
	}
	if d.NVMe != nil {
		t.Errorf("nvme info should be nil for a SATA device, got %+v", d.NVMe)
	}
	if d.FirmwareVersion != "SVT02B6Q" {
		t.Errorf("firmware version = %q, want SVT02B6Q", d.FirmwareVersion)
	}
	if d.Interface != "6.0 Gb/s" {
		t.Errorf("interface = %q, want the real interface_speed.current.string, not a fabricated value", d.Interface)
	}
	if d.DriveKind != "ssd" {
		t.Errorf("drive kind = %q, want ssd (rotation_rate: 0)", d.DriveKind)
	}
	if len(d.Attributes) != 3 {
		t.Fatalf("attributes = %d rows, want 3 (untranslated, one per smartctl table row)", len(d.Attributes))
	}
	wl := d.Attributes[1]
	if wl.Value != 87 || wl.Worst != 87 || wl.Threshold != 0 || wl.Raw != "87" {
		t.Errorf("Wear_Leveling_Count row = %+v, want value/worst/threshold/raw straight from smartctl's own columns", wl)
	}
	if d.HealthPercent == nil || *d.HealthPercent != 87 {
		t.Fatalf("health percent = %v, want 87 (from Wear_Leveling_Count's own value column, matched by name not ID)", d.HealthPercent)
	}

	const wantWritten = uint64(123456789) * sataLBABytesPerUnit
	if d.TotalWrittenBytes == nil || *d.TotalWrittenBytes != wantWritten {
		t.Errorf("total written = %v, want %d (512 bytes/LBA)", d.TotalWrittenBytes, wantWritten)
	}
	if d.TotalReadBytes != nil {
		t.Errorf("total read = %v, want nil -- this drive's own JSON never reported Total_LBAs_Read at all (a real firmware limitation, e.g. some Samsung 860 EVOs), so it must stay nil, never fall back to 0", d.TotalReadBytes)
	}
}

func TestParseSmartctlJSON_MechanicalHDDHasNoHealthPercent(t *testing.T) {
	raw := `{
		"model_name": "WD Red 4TB",
		"device": {"type": "ata"},
		"smart_support": {"available": true},
		"smart_status": {"passed": true},
		"rotation_rate": 5400,
		"ata_smart_attributes": {
			"table": [
				{"id":9,"name":"Power_On_Hours","value":100,"when_failed":"","raw":{"value":30000,"string":"30000"}},
				{"id":5,"name":"Reallocated_Sector_Ct","value":100,"when_failed":"","raw":{"value":0,"string":"0"}}
			]
		}
	}`

	d := parseSmartctlJSON("/dev/sdb", []byte(raw))

	if d.HealthPercent != nil {
		t.Errorf("health percent = %v, want nil -- a mechanical HDD has no wear-leveling concept, a fabricated number would be worse than none", d.HealthPercent)
	}
	if d.TotalWrittenBytes != nil || d.TotalReadBytes != nil {
		t.Errorf("total written/read = %v/%v, want nil/nil -- no LBA attribute present", d.TotalWrittenBytes, d.TotalReadBytes)
	}
	if d.DriveKind != "hdd" {
		t.Errorf("drive kind = %q, want hdd (rotation_rate: 5400)", d.DriveKind)
	}
}

func TestParseSmartctlJSON_NVMeMissingDataUnitsStaysNil(t *testing.T) {
	// A real case on some USB-NVMe bridges: the health log object exists
	// but omits data_units_read/written entirely -- this must never
	// silently become 0. See the implementation spec sec7's "known bug
	// class" note.
	raw := `{
		"model_name": "USB NVMe Bridge",
		"device": {"type": "nvme"},
		"smart_support": {"available": true},
		"smart_status": {"passed": true},
		"nvme_smart_health_information_log": {
			"critical_warning": 0
		}
	}`

	d := parseSmartctlJSON("/dev/nvme1n1", []byte(raw))

	if d.NVMe == nil {
		t.Fatal("nvme info missing")
	}
	if d.NVMe.DataUnitsWritten != nil || d.NVMe.DataUnitsRead != nil {
		t.Errorf("nvme data units = %v/%v, want nil/nil -- absent from the source JSON entirely", d.NVMe.DataUnitsWritten, d.NVMe.DataUnitsRead)
	}
	if d.TotalWrittenBytes != nil || d.TotalReadBytes != nil {
		t.Errorf("total written/read = %v/%v, want nil/nil, not a computed 0", d.TotalWrittenBytes, d.TotalReadBytes)
	}
	if d.HealthPercent != nil {
		t.Errorf("health percent = %v, want nil -- percentage_used absent too", d.HealthPercent)
	}
}

func TestParseSmartctlJSON_Unsupported(t *testing.T) {
	raw := `{"model_name": "Old Drive", "smart_support": {"available": false}}`

	d := parseSmartctlJSON("/dev/sdc", []byte(raw))

	if d.Status != "unsupported" {
		t.Errorf("status = %q, want unsupported", d.Status)
	}
	if d.Model != "Old Drive" {
		t.Errorf("model = %q, want it still populated even though SMART itself isn't supported", d.Model)
	}
}

func TestParseSmartctlJSON_Unavailable(t *testing.T) {
	raw := `{"model_name": "Sleepy Drive", "smart_support": {"available": true}}`

	d := parseSmartctlJSON("/dev/sdd", []byte(raw))

	if d.Status != "unavailable" {
		t.Errorf("status = %q, want unavailable (smart_status missing -- e.g. disk asleep or a permissions issue)", d.Status)
	}
}

func TestParseSmartctlJSON_UnparsableIsError(t *testing.T) {
	d := parseSmartctlJSON("/dev/sde", []byte("not json at all {{{"))

	if d.Status != "error" {
		t.Errorf("status = %q, want error", d.Status)
	}
}

func TestParseSmartctlJSON_EmptyOutputIsError(t *testing.T) {
	d := parseSmartctlJSON("/dev/sdf", []byte(""))

	if d.Status != "error" {
		t.Errorf("status = %q, want error (e.g. smartctl timed out with no output at all)", d.Status)
	}
}

func TestDiscoverBlockDevices_SkipsVirtualDevicesAndKeepsRealDisks(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"sda", "sdb", "nvme0n1", "loop0", "loop1", "ram0", "zram0", "dm-0", "md0", "sr0", "fd0"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	orig := sysBlockPath
	sysBlockPath = dir
	defer func() { sysBlockPath = orig }()

	got, err := DiscoverBlockDevices()
	if err != nil {
		t.Fatalf("DiscoverBlockDevices: %v", err)
	}

	want := []string{"/dev/nvme0n1", "/dev/sda", "/dev/sdb"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got, want)
			break
		}
	}
}

func TestDiscoverBlockDevices_MissingSysBlockIsNotAnError(t *testing.T) {
	orig := sysBlockPath
	sysBlockPath = filepath.Join(t.TempDir(), "does-not-exist")
	defer func() { sysBlockPath = orig }()

	got, err := DiscoverBlockDevices()
	if err != nil {
		t.Fatalf("DiscoverBlockDevices: %v, want nil error (e.g. a non-Linux host)", err)
	}
	if len(got) != 0 {
		t.Errorf("got %v, want empty", got)
	}
}
