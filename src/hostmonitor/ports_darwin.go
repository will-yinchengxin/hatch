package hostmonitor

import (
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type Port struct {
	PID        int    `json:"pid"`
	Process    string `json:"process"`
	Protocol   string `json:"protocol"`
	Address    string `json:"address"`
	Scope      string `json:"scope"`
	LocalURL   string `json:"localUrl"`
	StartToken string `json:"startToken"`
	Service    string `json:"service"`
}

func parsePorts(output string) []Port {
	ports := make([]Port, 0)
	seen := make(map[Port]bool)
	var pid int
	var process, protocol string
	for _, line := range strings.Split(output, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
			process, protocol = "", ""
		case 'c':
			process = line[1:]
		case 'f':
			protocol = ""
		case 'P':
			protocol = line[1:]
		case 'n':
			address := line[1:]
			if pid <= 0 || process == "" || (protocol != "TCP" && protocol != "UDP") || strings.Contains(address, "->") {
				continue
			}
			host, number, err := net.SplitHostPort(address)
			port, parseErr := strconv.Atoi(number)
			if err != nil || parseErr != nil || port < 1 || port > 65535 {
				continue
			}
			entry := Port{PID: pid, Process: process, Protocol: protocol, Address: address, Scope: "interface"}
			ip := net.ParseIP(strings.SplitN(host, "%", 2)[0])
			switch {
			case host == "*" || (ip != nil && ip.IsUnspecified()):
				entry.Scope = "all"
				if host == "::" {
					host = "::1"
				} else {
					host = "127.0.0.1"
				}
			case ip != nil && ip.IsLoopback():
				entry.Scope = "loopback"
			case ip == nil:
				continue
			}
			if protocol == "TCP" {
				entry.LocalURL = "http://" + net.JoinHostPort(host, number)
			}
			if !seen[entry] {
				seen[entry] = true
				ports = append(ports, entry)
			}
		}
	}
	return ports
}

func ReadPorts(includeUDP bool) ([]Port, error) {
	tokens := ownedProcessTimes()
	read := func(args ...string) ([]Port, error) {
		data, err := command(12*time.Second, "/usr/sbin/lsof", append([]string{"-nP", "-FpcPn"}, args...)...)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(exit.Stderr) > 0 {
				return nil, fmt.Errorf("端口信息不可用或采集超时: %w", err)
			}
		}
		return parsePorts(string(data)), nil
	}
	ports, err := read("-a", "-iTCP", "-sTCP:LISTEN")
	if err != nil {
		return nil, err
	}
	if includeUDP {
		udp, err := read("-iUDP")
		if err != nil {
			return nil, err
		}
		ports = append(ports, udp...)
	}
	for i := range ports {
		ports[i].StartToken = tokens[ports[i].PID]
	}
	return ports, nil
}
