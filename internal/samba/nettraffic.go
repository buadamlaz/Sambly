package samba

import (
	"bufio"
	"context"
	"os/exec"
	"strconv"
	"strings"
)

// smbTrafficPorts are the TCP ports Samba's file-sharing service listens on.
// 445 is the direct-TCP transport almost every client uses today; 139
// carries legacy NetBIOS-session SMB traffic that some old clients still
// negotiate.
var smbTrafficPorts = []string{":445", ":139"}

// SocketSample is one established SMB TCP connection's cumulative byte
// counters at a point in time, as reported by the kernel via `ss`. Samba
// itself never exposes byte counters -- smbstatus reports connections and
// locks, not throughput -- so this reads the kernel's own TCP accounting
// for smbd's ports instead.
type SocketSample struct {
	Key     string // local+peer address:port, stable across polls for the same connection
	RxBytes uint64 // bytes_received -- data the client sent to smbd
	TxBytes uint64 // bytes_acked -- data smbd sent that the client has acknowledged
}

// ReadSMBSockets shells out to ss for the byte counters of every
// established SMB connection, then filters to SMB ports itself
// (hasSMBPort) rather than asking ss to do it.
//
// Critically, it does NOT pass `state established` to ss: confirmed
// against a real production box, that filter makes ss drop the State
// column from its output entirely (every remaining row is known to be
// the same state, so it's redundant) -- header becomes "Recv-Q Send-Q
// Local Address:Port ..." instead of "State Recv-Q Send-Q ...", and
// parseSSOutput's fields[0] == "ESTAB" check then never matches anything,
// silently producing zero samples forever with no error. Asking for
// every socket and checking the state ourselves keeps the column
// present and portable across ss/iproute2 builds.
//
// ReadSMBSockets returns the matched SMB samples, plus a count of *every*
// established TCP socket ss reported (SMB or not) -- a diagnostic so a
// persistently-empty samples slice can be told apart from "ss itself sees
// nothing" (totalEstablished == 0, something more fundamental than SMB is
// wrong) versus "ss sees connections, just none on 445/139" (a port-
// matching problem instead).
func ReadSMBSockets(ctx context.Context) (samples []SocketSample, totalEstablished int, err error) {
	cmd := exec.CommandContext(ctx, "ss", "-tni")
	out, err := cmd.Output()
	if err != nil {
		return nil, 0, err
	}
	samples, totalEstablished = parseSSOutput(out)
	return samples, totalEstablished, nil
}

// parseSSOutput reads `ss -tni` output, which pairs each connection's
// header line (state, local/peer address:port) with an indented metrics
// line right below it (bytes_acked, bytes_received, ...).
func parseSSOutput(out []byte) (samples []SocketSample, totalEstablished int) {
	pendingKey := ""
	trackingSMB := false

	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			pendingKey = ""
			trackingSMB = false
			fields := strings.Fields(line)
			if len(fields) < 5 || fields[0] != "ESTAB" {
				continue
			}
			totalEstablished++
			if !hasSMBPort(fields[3]) {
				continue
			}
			trackingSMB = true
			pendingKey = fields[3] + "-" + fields[4]
			continue
		}
		if !trackingSMB || pendingKey == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		samples = append(samples, SocketSample{
			Key:     pendingKey,
			RxBytes: extractUint(trimmed, "bytes_received:"),
			TxBytes: extractUint(trimmed, "bytes_acked:"),
		})
		pendingKey = ""
		trackingSMB = false
	}
	return samples, totalEstablished
}

func hasSMBPort(localAddr string) bool {
	for _, p := range smbTrafficPorts {
		if strings.HasSuffix(localAddr, p) {
			return true
		}
	}
	return false
}

func extractUint(line, key string) uint64 {
	i := strings.Index(line, key)
	if i < 0 {
		return 0
	}
	rest := line[i+len(key):]
	if end := strings.IndexByte(rest, ' '); end >= 0 {
		rest = rest[:end]
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(rest), 10, 64)
	return v
}
