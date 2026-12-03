package runtime

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// TCPActivity reports whether clients are connected and a counter that also
// detects traffic from clients that connect and disconnect between samples.
type TCPActivity struct {
	Connected bool
	Segments  uint64
}

func (p *Podman) TCPActivity(ctx context.Context, id string, port int) (TCPActivity, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "podman", "--remote", "--url", p.socket,
		"exec", id, "/bin/cat", "/proc/net/tcp", "/proc/net/tcp6", "/proc/net/snmp").Output()
	if err != nil {
		return TCPActivity{}, fmt.Errorf("reading container network counters: %w", err)
	}
	return parseTCPActivity(string(out), port)
}

func parseTCPActivity(out string, port int) (TCPActivity, error) {
	var sample TCPActivity
	var tables, tcpLines int
	var listening bool
	segmentIndex := -1
	databasePort := fmt.Sprintf(":%04X", port)
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "sl" {
			tables++
			continue
		}
		if fields[0] == "Tcp:" {
			tcpLines++
			switch tcpLines {
			case 1:
				for i, field := range fields {
					if field == "InSegs" {
						segmentIndex = i
					}
				}
			case 2:
				if segmentIndex < 0 || segmentIndex >= len(fields) {
					return TCPActivity{}, errors.New("missing TCP segment counter")
				}
				var err error
				sample.Segments, err = strconv.ParseUint(fields[segmentIndex], 10, 64)
				if err != nil {
					return TCPActivity{}, fmt.Errorf("invalid TCP segment counter: %w", err)
				}
			}
			continue
		}
		if !strings.HasSuffix(fields[0], ":") || fields[0][0] < '0' || fields[0][0] > '9' {
			continue
		}
		if len(fields) < 4 {
			return TCPActivity{}, errors.New("incomplete TCP socket entry")
		}
		if strings.HasSuffix(fields[1], databasePort) && fields[3] == "0A" {
			listening = true
		}
		switch fields[3] {
		case "0A", "06", "07": // listening, time-wait, closed
		default:
			sample.Connected = true
		}
	}
	if tables != 2 || tcpLines != 2 || !listening {
		return TCPActivity{}, errors.New("database TCP listener or activity data unavailable")
	}
	return sample, nil
}
