// Package samba (this file): S.M.A.R.T. disk health, read via smartctl
// (smartmontools) rather than talking to /dev/sdX or /dev/nvmeX directly --
// smartctl already handles the real protocol differences between SATA/ATA
// (an open-ended attribute table) and NVMe (a fixed-shape health log), and
// per-vendor attribute naming, which would be pointless and error-prone to
// re-implement here.
//
// The exported model (SMARTDevice) deliberately keeps the two protocols'
// raw data separate (NVMe vs Attributes) but normalizes a handful of
// concepts both protocols have -- health percent, total bytes written/read,
// temperature, power-on hours, power cycles -- into the *same* fields, so
// the frontend can render one design for both instead of two. See
// Sambly-SMART-Implementation-Spec.md sec5 for the full rationale.
package samba

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// smartctlTimeout bounds one smartctl invocation -- a spun-down disk
	// can take several real seconds to spin up and answer.
	smartctlTimeout = 20 * time.Second

	// nvmeDataUnitBytes: the NVMe spec's own "data unit" is 512,000 bytes,
	// not 512 -- an easy off-by-1000 mistake if copied from the SATA/LBA
	// constant below.
	nvmeDataUnitBytes = 512000

	// sataLBABytesPerUnit: Total_LBAs_Written/Read (common SATA/ATA
	// attribute IDs 241/242) report a raw LBA count; general-purpose SMART
	// tooling treats one LBA as 512 bytes for this specific pair of
	// attributes.
	sataLBABytesPerUnit = 512
)

// wearIndicatorNamePatterns matches smartctl's own normalized attribute
// *name* (case-insensitive substring), never a numeric attribute ID --
// different vendors report a drive's remaining SSD life under different
// IDs (Samsung 177, Intel 233, Kingston/Toshiba 231, SanDisk 202, ...), but
// smartctl's own drive database already resolves the correct name for
// each. Matching by name means a model released after this code was
// written still works, as long as smartctl's own database recognizes it --
// an ID table would need constant, never-quite-complete upkeep instead.
var wearIndicatorNamePatterns = []string{
	"wear_leveling", "ssd_life_left", "media_wearout",
	"percent_lifetime_remain", "remaining_lifetime", "lifetime_remaining",
}

var lbaWrittenNamePatterns = []string{"total_lbas_written", "lba_written"}
var lbaReadNamePatterns = []string{"total_lbas_read", "lba_read"}

// skipBlockDevicePrefixes are /sys/block entries that are never a real,
// separately-monitorable physical disk: loopback, RAM disks, zram,
// device-mapper/software-RAID/CD-ROM/floppy pseudo-devices. Partitions
// (sda1, nvme0n1p1) need no filtering here at all -- /sys/block only lists
// whole disks at its own top level; a partition lives one level down
// (/sys/block/sda/sda1), so it's never a candidate in the first place.
var skipBlockDevicePrefixes = []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd"}

// sysBlockPath is a var, not a const, so tests can point it at a temporary
// directory instead of the real (Linux-only) /sys/block.
var sysBlockPath = "/sys/block"

// SMARTDevice is Sambly's own protocol-independent view of one physical
// disk's S.M.A.R.T. health, normalized from smartctl's raw JSON output.
// Every numeric field a disk might simply not report is a pointer:
// distinguishing "reported as zero" from "never reported at all" matters
// (a mechanical HDD has no wear-leveling concept at all -- HealthPercent
// must be nil, never a fabricated 0 or 100).
type SMARTDevice struct {
	Device string `json:"device"`
	Type   string `json:"type"` // "sata" | "nvme" | "sas" (catch-all: SCSI, USB bridges, ...)
	Model  string `json:"model"`
	Serial string `json:"serial"`
	// Capacity is 0 (not a pointer) when unknown -- a disk with genuinely
	// zero capacity isn't a real scenario worth a nil distinction over.
	Capacity uint64 `json:"capacity_bytes"`

	// Status is always exactly one of: "available" (a real read
	// succeeded, every field below may be populated), "unsupported" (the
	// disk itself doesn't support SMART at all -- it stays listed, never
	// dropped), "unavailable" (SMART is supported but couldn't be read
	// right now -- permissions, a sleeping disk, ...), "error" (smartctl
	// ran but its output didn't parse as JSON at all).
	Status string `json:"status"`
	Health string `json:"health"` // "PASSED" | "FAILED" | "UNKNOWN" -- meaningful only when Status == "available"

	// FirmwareVersion/Interface/DriveKind are best-effort facts, empty when
	// smartctl's own JSON didn't report them -- never guessed at. DriveKind
	// is "ssd" | "hdd" | "nvme", derived from the real rotation_rate field
	// (0 means solid-state; a real RPM value means spinning media), not a
	// separate lookup table.
	FirmwareVersion string `json:"firmware_version,omitempty"`
	Interface       string `json:"interface,omitempty"`
	DriveKind       string `json:"drive_kind,omitempty"`

	Temperature       *int    `json:"temperature_c,omitempty"`
	PowerOnHours      *uint64 `json:"power_on_hours,omitempty"`
	PowerCycles       *uint64 `json:"power_cycles,omitempty"`
	HealthPercent     *int    `json:"health_percent,omitempty"`
	TotalWrittenBytes *uint64 `json:"total_written_bytes,omitempty"`
	TotalReadBytes    *uint64 `json:"total_read_bytes,omitempty"`

	// Exactly one of these is populated, matching Type -- never both, and
	// never guessed at when neither protocol's data was present.
	NVMe       *SMARTNVMeInfo   `json:"nvme,omitempty"`
	Attributes []SMARTAttribute `json:"attributes,omitempty"`
}

// SMARTAttribute is one row of a SATA/ATA disk's open-ended attribute
// table, exactly as smartctl reports it -- Value/Worst/Threshold are the
// protocol's own normalized 0-253-ish scale (every ATA attribute carries
// these three by construction, never optional), and Raw is smartctl's own
// human-readable raw value (e.g. "21486" for power-on hours, "48.2 TB" for
// a vendor-formatted lifetime-written counter). Name is deliberately
// untranslated (see the implementation spec sec9.2): a fixed dictionary of
// vendor attribute names would never be complete, and an admin who already
// knows what "Reallocated_Sector_Ct" means doesn't need it translated
// anyway. WhenFailed ("" normally, "In_the_past" or "FAILING_NOW" when
// smartctl's own threshold check has ever tripped) drives the frontend's
// value-colored-red styling -- it is not rendered as its own column.
type SMARTAttribute struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      int    `json:"value"`
	Worst      int    `json:"worst"`
	Threshold  int    `json:"threshold"`
	Raw        string `json:"raw"`
	WhenFailed string `json:"when_failed,omitempty"`
}

// SMARTNVMeInfo is NVMe's own fixed-shape health log, field-for-field --
// every one is a pointer because smartctl's own JSON genuinely omits some
// of these on certain USB-NVMe bridges, and a silently-substituted 0 would
// be indistinguishable from a real zero reading (see the implementation
// spec sec7's "known bug class" note: this is exactly the mistake being
// deliberately avoided here).
type SMARTNVMeInfo struct {
	CriticalWarning         *int    `json:"critical_warning,omitempty"`
	PercentageUsed          *int    `json:"percentage_used,omitempty"`
	AvailableSpare          *int    `json:"available_spare,omitempty"`
	AvailableSpareThreshold *int    `json:"available_spare_threshold,omitempty"`
	DataUnitsRead           *uint64 `json:"data_units_read,omitempty"`
	DataUnitsWritten        *uint64 `json:"data_units_written,omitempty"`
	HostReadCommands        *uint64 `json:"host_reads,omitempty"`
	HostWriteCommands       *uint64 `json:"host_writes,omitempty"`
	UnsafeShutdowns         *uint64 `json:"unsafe_shutdowns,omitempty"`
	MediaErrors             *uint64 `json:"media_errors,omitempty"`
	NumErrLogEntries        *uint64 `json:"num_err_log_entries,omitempty"`
}

// --- raw smartctl -j shapes, parsed before anything is normalized above.
// Every field that might genuinely be absent from a given disk's JSON is a
// pointer here too -- this is the one and only place that distinction can
// still be recovered; once a value has been copied out into a plain
// uint64/int on SMARTDevice/SMARTNVMeInfo, "absent" and "zero" can no
// longer be told apart. See the implementation spec sec7.

type smartctlOutput struct {
	ModelName    string `json:"model_name"`
	SerialNumber string `json:"serial_number"`
	UserCapacity *struct {
		Bytes *uint64 `json:"bytes"`
	} `json:"user_capacity"`
	Device *struct {
		Type string `json:"type"`
	} `json:"device"`
	SmartSupport *struct {
		Available *bool `json:"available"`
	} `json:"smart_support"`
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	Temperature *struct {
		Current *int `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours *uint64 `json:"hours"`
	} `json:"power_on_time"`
	PowerCycleCount *uint64 `json:"power_cycle_count"`
	FirmwareVersion string  `json:"firmware_version"`
	RotationRate    *int    `json:"rotation_rate"`
	SataVersion     *struct {
		String string `json:"string"`
	} `json:"sata_version"`
	InterfaceSpeed *struct {
		Current *struct {
			String string `json:"string"`
		} `json:"current"`
	} `json:"interface_speed"`

	NVMeSmartHealthInformationLog *nvmeHealthLog `json:"nvme_smart_health_information_log"`
	ATASmartAttributes            *struct {
		Table []ataAttribute `json:"table"`
	} `json:"ata_smart_attributes"`
}

type nvmeHealthLog struct {
	CriticalWarning         *int    `json:"critical_warning"`
	AvailableSpare          *int    `json:"available_spare"`
	AvailableSpareThreshold *int    `json:"available_spare_threshold"`
	PercentageUsed          *int    `json:"percentage_used"`
	DataUnitsRead           *uint64 `json:"data_units_read"`
	DataUnitsWritten        *uint64 `json:"data_units_written"`
	HostReads               *uint64 `json:"host_reads"`
	HostWrites              *uint64 `json:"host_writes"`
	UnsafeShutdowns         *uint64 `json:"unsafe_shutdowns"`
	MediaErrors             *uint64 `json:"media_errors"`
	NumErrLogEntries        *uint64 `json:"num_err_log_entries"`
}

type ataAttribute struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      int    `json:"value"`
	Worst      int    `json:"worst"`
	Thresh     int    `json:"thresh"`
	WhenFailed string `json:"when_failed"`
	Raw        struct {
		Value  uint64 `json:"value"`
		String string `json:"string"`
	} `json:"raw"`
}

// ReadSMARTDevice runs smartctl against one device path (which must come
// only from DiscoverBlockDevices -- never from client input, see the
// implementation spec sec4/sec10) and normalizes its output.
func ReadSMARTDevice(ctx context.Context, device string) SMARTDevice {
	stdout, _, _ := run(ctx, smartctlTimeout, "smartctl", "-a", "-j", device)
	// smartctl's exit code is deliberately ignored here: a purely
	// informational condition (e.g. "an attribute failed at some point in
	// the past") can set a non-zero exit code even though stdout still
	// carries perfectly usable JSON. Whether stdout parses as JSON at all
	// is the real signal -- see parseSmartctlJSON.
	return parseSmartctlJSON(device, []byte(stdout))
}

// parseSmartctlJSON is ReadSMARTDevice's pure, testable half: given
// smartctl -j's raw stdout, decide Status and fill in every field parse
// alone can tell it should have.
func parseSmartctlJSON(device string, stdout []byte) SMARTDevice {
	d := SMARTDevice{Device: device, Status: "error", Health: "UNKNOWN"}

	var raw smartctlOutput
	if err := json.Unmarshal(stdout, &raw); err != nil {
		return d
	}

	d.Model = strings.TrimSpace(raw.ModelName)
	d.Serial = strings.TrimSpace(raw.SerialNumber)
	if raw.UserCapacity != nil && raw.UserCapacity.Bytes != nil {
		d.Capacity = *raw.UserCapacity.Bytes
	}
	if raw.Device != nil {
		d.Type = normalizeDeviceType(raw.Device.Type)
	}
	d.FirmwareVersion = strings.TrimSpace(raw.FirmwareVersion)
	d.Interface = deriveInterface(d.Type, &raw)
	d.DriveKind = deriveDriveKind(d.Type, raw.RotationRate)

	if raw.SmartSupport == nil || raw.SmartSupport.Available == nil || !*raw.SmartSupport.Available {
		d.Status = "unsupported"
		return d
	}
	if raw.SmartStatus == nil || raw.SmartStatus.Passed == nil {
		d.Status = "unavailable"
		return d
	}

	d.Status = "available"
	if *raw.SmartStatus.Passed {
		d.Health = "PASSED"
	} else {
		d.Health = "FAILED"
	}

	if raw.Temperature != nil && raw.Temperature.Current != nil {
		t := *raw.Temperature.Current
		d.Temperature = &t
	}
	if raw.PowerOnTime != nil && raw.PowerOnTime.Hours != nil {
		h := *raw.PowerOnTime.Hours
		d.PowerOnHours = &h
	}
	if raw.PowerCycleCount != nil {
		c := *raw.PowerCycleCount
		d.PowerCycles = &c
	}

	switch {
	case raw.NVMeSmartHealthInformationLog != nil:
		applyNVMe(&d, raw.NVMeSmartHealthInformationLog)
	case raw.ATASmartAttributes != nil:
		applyATA(&d, raw.ATASmartAttributes.Table)
	}

	return d
}

func normalizeDeviceType(smartctlType string) string {
	t := strings.ToLower(smartctlType)
	switch {
	case strings.Contains(t, "nvme"):
		return "nvme"
	case strings.Contains(t, "sat") || strings.Contains(t, "ata"):
		return "sata"
	default:
		// scsi, usbjmicron, and any other smartctl transport name --
		// covers SAS and USB-bridge disks without pretending to know
		// which. Never hidden from the list, per the implementation
		// spec's "SAS/USB-bridge disks... sessizce gizlemeden" goal.
		return "sas"
	}
}

// deriveInterface never fabricates a bus speed/lane count that smartctl
// itself didn't report -- for NVMe there is no reliably-present "PCIe 4.0
// x4"-style field across smartctl versions, so a generic, still-truthful
// "NVMe" is used instead of guessing.
func deriveInterface(deviceType string, raw *smartctlOutput) string {
	if deviceType == "nvme" {
		return "NVMe"
	}
	if raw.InterfaceSpeed != nil && raw.InterfaceSpeed.Current != nil && raw.InterfaceSpeed.Current.String != "" {
		return raw.InterfaceSpeed.Current.String
	}
	if raw.SataVersion != nil && raw.SataVersion.String != "" {
		return raw.SataVersion.String
	}
	if deviceType == "sata" {
		return "SATA"
	}
	return ""
}

// deriveDriveKind reads the real rotation_rate field (0 = solid-state, a
// real RPM value = spinning media) rather than guessing from the model
// name -- absent entirely on some transports (SAS, some USB bridges),
// which correctly yields "" rather than a guess.
func deriveDriveKind(deviceType string, rotationRate *int) string {
	if deviceType == "nvme" {
		return "nvme"
	}
	if rotationRate == nil {
		return ""
	}
	if *rotationRate == 0 {
		return "ssd"
	}
	return "hdd"
}

func applyNVMe(d *SMARTDevice, log *nvmeHealthLog) {
	d.NVMe = &SMARTNVMeInfo{
		CriticalWarning:         log.CriticalWarning,
		PercentageUsed:          log.PercentageUsed,
		AvailableSpare:          log.AvailableSpare,
		AvailableSpareThreshold: log.AvailableSpareThreshold,
		DataUnitsRead:           log.DataUnitsRead,
		DataUnitsWritten:        log.DataUnitsWritten,
		HostReadCommands:        log.HostReads,
		HostWriteCommands:       log.HostWrites,
		UnsafeShutdowns:         log.UnsafeShutdowns,
		MediaErrors:             log.MediaErrors,
		NumErrLogEntries:        log.NumErrLogEntries,
	}

	// health_percent = 100 - percentage_used -- an NVMe-spec-guaranteed
	// field, vendor-independent (unlike SATA's name-matched attributes
	// below).
	if log.PercentageUsed != nil {
		hp := clampPercent(100 - *log.PercentageUsed)
		d.HealthPercent = &hp
	}

	// data_units_read/written are only copied through the multiplier
	// when the source pointer is non-nil -- a nil here must stay nil, not
	// collapse to a computed 0 (see the implementation spec sec7's "known
	// bug class").
	if log.DataUnitsWritten != nil {
		v := *log.DataUnitsWritten * nvmeDataUnitBytes
		d.TotalWrittenBytes = &v
	}
	if log.DataUnitsRead != nil {
		v := *log.DataUnitsRead * nvmeDataUnitBytes
		d.TotalReadBytes = &v
	}
}

func applyATA(d *SMARTDevice, table []ataAttribute) {
	d.Attributes = make([]SMARTAttribute, 0, len(table))
	for _, a := range table {
		raw := a.Raw.String
		if raw == "" {
			raw = strconv.FormatUint(a.Raw.Value, 10)
		}
		d.Attributes = append(d.Attributes, SMARTAttribute{
			ID:         a.ID,
			Name:       a.Name,
			Value:      a.Value,
			Worst:      a.Worst,
			Threshold:  a.Thresh,
			Raw:        raw,
			WhenFailed: a.WhenFailed,
		})

		name := strings.ToLower(a.Name)
		if d.HealthPercent == nil && matchesAny(name, wearIndicatorNamePatterns) {
			hp := clampPercent(a.Value)
			d.HealthPercent = &hp
		}
		if d.TotalWrittenBytes == nil && matchesAny(name, lbaWrittenNamePatterns) {
			v := a.Raw.Value * sataLBABytesPerUnit
			d.TotalWrittenBytes = &v
		}
		if d.TotalReadBytes == nil && matchesAny(name, lbaReadNamePatterns) {
			v := a.Raw.Value * sataLBABytesPerUnit
			d.TotalReadBytes = &v
		}
	}
}

func matchesAny(name string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(name, p) {
			return true
		}
	}
	return false
}

func clampPercent(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// DiscoverBlockDevices lists every real, whole physical disk Sambly should
// probe with smartctl. Reading /sys/block directly (rather than shelling
// out to lsblk) needs no extra binary dependency and, as a side effect,
// already excludes every partition -- /sys/block only lists whole disks at
// its own top level; a partition (sda1, nvme0n1p1) lives one directory
// down (/sys/block/sda/sda1) and is never a candidate here.
//
// A missing /sys/block (any non-Linux host) is not an error -- it just
// means there is nothing to discover, matching this feature's overall
// "degrade quietly" posture.
func DiscoverBlockDevices() ([]string, error) {
	entries, err := os.ReadDir(sysBlockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var devices []string
	for _, e := range entries {
		name := e.Name()
		skip := false
		for _, prefix := range skipBlockDevicePrefixes {
			if strings.HasPrefix(name, prefix) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		devices = append(devices, path.Join("/dev", name))
	}
	sort.Strings(devices)
	return devices, nil
}
