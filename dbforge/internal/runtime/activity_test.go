package runtime

import "testing"

func TestTCPActivityIncludesIPv6AndIgnoresTimeWait(t *testing.T) {
	const listeners = `  sl  local_address rem_address st
   0: 00000000:18EB 00000000:0000 0A
   1: 0100007F:18EB 0100007F:E014 06
  sl  local_address remote_address st
   0: 00000000000000000000000000000000:18EB 00000000000000000000000000000000:0000 0A
`
	const connected = "   1: 00000000000000000000000001000000:18EB 00000000000000000000000001000000:B512 01\n"
	const counters = "Tcp: ActiveOpens PassiveOpens InSegs OutSegs\nTcp: 0 1 42 39\n"
	for _, tc := range []struct {
		name, rows string
		connected  bool
	}{{"with IPv6 client", connected, true}, {"without clients", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			sample, err := parseTCPActivity(listeners+tc.rows+counters, 6379)
			if err != nil || sample.Connected != tc.connected || sample.Segments != 42 {
				t.Fatalf("unexpected sample: %+v, %v", sample, err)
			}
		})
	}
	if _, err := parseTCPActivity(listeners, 6379); err == nil {
		t.Fatal("missing counters must be treated as unavailable")
	}
	if _, err := parseTCPActivity(listeners+counters, 5432); err == nil {
		t.Fatal("a missing database listener must be treated as unavailable")
	}
}
