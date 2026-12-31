package samba

import "testing"

// sample ss -tni output shape. This is a representative fixture (iproute2's
// ss -i line format has been stable for well over a decade) rather than a
// verbatim production capture -- unlike smbstatus, `ss` output can't be
// exercised against the real box over the HTTP API this project's testing
// is scoped to.
const sampleSSOutput = `State  Recv-Q Send-Q  Local Address:Port    Peer Address:Port  Process
ESTAB  0      0       192.168.1.2:445       192.168.1.50:52344
	 cubic wscale:7,7 rto:204 rtt:0.531/0.265 mss:1448 pmtu:1500 rcvmss:536 advmss:1448 cwnd:10 bytes_sent:48213 bytes_acked:48213 bytes_received:102934 segs_out:120 segs_in:130 data_segs_out:40 data_segs_in:60 send 218176000bps lastsnd:20 lastrcv:8 lastack:8
ESTAB  0      0       192.168.1.2:139       192.168.1.51:60022
	 cubic wscale:7,7 rto:204 rtt:1.1/0.4 mss:1448 cwnd:10 bytes_acked:1000 bytes_received:500 segs_out:5 segs_in:5
LISTEN 0      128     0.0.0.0:445           0.0.0.0:*
ESTAB  0      0       192.168.1.2:22        192.168.1.9:41000
	 cubic wscale:7,7 bytes_acked:99999 bytes_received:99999
`

func TestParseSSOutputSMBSockets(t *testing.T) {
	samples, _ := parseSSOutput([]byte(sampleSSOutput))
	if len(samples) != 2 {
		t.Fatalf("expected 2 SMB sockets (port 445 + 139), got %d: %+v", len(samples), samples)
	}
	if samples[0].RxBytes != 102934 || samples[0].TxBytes != 48213 {
		t.Errorf("port 445 socket: got rx=%d tx=%d", samples[0].RxBytes, samples[0].TxBytes)
	}
	if samples[1].RxBytes != 500 || samples[1].TxBytes != 1000 {
		t.Errorf("port 139 socket: got rx=%d tx=%d", samples[1].RxBytes, samples[1].TxBytes)
	}
	for _, s := range samples {
		if s.Key == "" {
			t.Errorf("expected a non-empty correlation key, got sample %+v", s)
		}
	}
}

func TestParseSSOutputIgnoresNonSMBAndListening(t *testing.T) {
	samples, _ := parseSSOutput([]byte(sampleSSOutput))
	for _, s := range samples {
		if s.RxBytes == 99999 || s.TxBytes == 99999 {
			t.Errorf("port 22 connection leaked into SMB samples: %+v", s)
		}
	}
}

func TestParseSSOutputTotalEstablishedCountsEverything(t *testing.T) {
	// 2 SMB (445 + 139) + 1 non-SMB (22) ESTAB rows; the LISTEN row must
	// not count -- this is the diagnostic that tells "ss found nothing at
	// all" apart from "ss found connections, just none on SMB ports".
	_, total := parseSSOutput([]byte(sampleSSOutput))
	if total != 3 {
		t.Fatalf("expected 3 total established sockets, got %d", total)
	}
}

func TestParseSSOutputEmpty(t *testing.T) {
	samples, total := parseSSOutput([]byte(""))
	if len(samples) != 0 || total != 0 {
		t.Fatalf("expected no samples/total from empty output, got samples=%d total=%d", len(samples), total)
	}
}

func TestExtractUintMissingKey(t *testing.T) {
	if v := extractUint("cubic wscale:7,7 rto:204", "bytes_acked:"); v != 0 {
		t.Errorf("expected 0 for a missing key, got %d", v)
	}
}
