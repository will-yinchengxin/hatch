package hostmonitor

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type NetworkInterfaceInfo struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Kind      string   `json:"kind"`
	Up        bool     `json:"up"`
	IPv4      []string `json:"ipv4"`
	IPv6      []string `json:"ipv6"`
	IsDefault bool     `json:"isDefault"`
}

type WiFiInfo struct {
	Interface string `json:"interface"`
	SSID      string `json:"ssid,omitempty"`
	Redacted  bool   `json:"redacted,omitempty"`
	PHYMode   string `json:"phyMode,omitempty"`
	Channel   string `json:"channel,omitempty"`
	RSSI      *int   `json:"rssi,omitempty"`
}

type NetworkSummary struct {
	DefaultInterface string                 `json:"defaultInterface"`
	Gateway          string                 `json:"gateway"`
	DNSServers       []string               `json:"dnsServers"`
	WiFi             *WiFiInfo              `json:"wifi,omitempty"`
	Interfaces       []NetworkInterfaceInfo `json:"interfaces"`
	VPNActive        bool                   `json:"vpnActive"`
}

func ReadNetworkSummary() (NetworkSummary, error) {
	summary := NetworkSummary{Interfaces: []NetworkInterfaceInfo{}}
	interfaces, err := net.Interfaces()
	if err != nil {
		return summary, err
	}
	var ports map[string]string
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		raw, _ := command(3*time.Second, "/usr/sbin/networksetup", "-listallhardwareports")
		ports = parseHardwarePorts(string(raw))
	}()
	go func() {
		defer wg.Done()
		raw, _ := command(3*time.Second, "/sbin/route", "-n", "get", "default")
		summary.DefaultInterface, summary.Gateway = parseDefaultRoute(string(raw))
		if summary.DefaultInterface == "" {
			raw, _ = command(3*time.Second, "/sbin/route", "-n", "get", "-inet6", "default")
			summary.DefaultInterface, summary.Gateway = parseDefaultRoute(string(raw))
		}
	}()
	go func() {
		defer wg.Done()
		raw, _ := command(3*time.Second, "/usr/sbin/scutil", "--dns")
		summary.DNSServers = parsePrimaryDNS(string(raw))
	}()
	wg.Wait()
	for _, iface := range interfaces {
		label, kind := classifyInterface(iface.Name, ports[iface.Name])
		entry := NetworkInterfaceInfo{
			Name: iface.Name, Label: label, Kind: kind, Up: iface.Flags&net.FlagUp != 0,
			IsDefault: iface.Name == summary.DefaultInterface, IPv4: []string{}, IPv6: []string{},
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err != nil {
				continue
			}
			if ip.To4() != nil {
				entry.IPv4 = append(entry.IPv4, ip.String())
			} else if ip.IsGlobalUnicast() {
				entry.IPv6 = append(entry.IPv6, ip.String())
			}
		}
		// macOS keeps several utun devices up with only link-local IPv6.
		if entry.Kind == "vpn" && entry.Up && (entry.IsDefault || len(entry.IPv4)+len(entry.IPv6) > 0) {
			summary.VPNActive = true
		}
		summary.Interfaces = append(summary.Interfaces, entry)
		if kind == "wifi" && entry.Up && (summary.WiFi == nil || entry.IsDefault) {
			raw, _ := command(3*time.Second, "/usr/sbin/ipconfig", "getsummary", iface.Name)
			if wifi := parseWiFiSummary(iface.Name, string(raw)); wifi != nil {
				fillWiFiRadio(wifi)
				summary.WiFi = wifi
			}
		}
	}
	return summary, nil
}

func parseHardwarePorts(output string) map[string]string {
	ports := make(map[string]string)
	var label string
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch key {
		case "Hardware Port":
			label = strings.TrimSpace(value)
		case "Device":
			if label != "" {
				ports[strings.TrimSpace(value)] = label
				label = ""
			}
		}
	}
	return ports
}

func classifyInterface(name, hardware string) (string, string) {
	switch {
	case strings.HasPrefix(name, "utun"), strings.HasPrefix(name, "ipsec"), strings.HasPrefix(name, "ppp"):
		return "VPN 隧道", "vpn"
	case strings.HasPrefix(name, "bridge"):
		return "桥接", "bridge"
	case strings.HasPrefix(name, "awdl"), strings.HasPrefix(name, "llw"):
		return "近场通信", "awdl"
	case strings.HasPrefix(name, "anpi"):
		return "系统内部", "other"
	case strings.HasPrefix(name, "lo"):
		return "回环", "other"
	}
	switch label := strings.ToLower(hardware); {
	case label == "wi-fi" || label == "airport":
		return "Wi-Fi", "wifi"
	case strings.Contains(label, "ethernet"), strings.HasSuffix(label, " lan"), strings.Contains(label, "lan adapter"):
		return "以太网", "ethernet"
	case hardware != "":
		return hardware, "other"
	default:
		return "其他", "other"
	}
}

func parseDefaultRoute(output string) (name, gateway string) {
	for _, line := range strings.Split(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch key {
		case "interface":
			name = strings.TrimSpace(value)
		case "gateway":
			gateway = strings.TrimSpace(value)
		}
	}
	return name, gateway
}

func parsePrimaryDNS(output string) []string {
	servers := []string{}
	primary := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "resolver #") || strings.HasPrefix(line, "DNS configuration") {
			if primary {
				break
			}
			primary = line == "resolver #1"
			continue
		}
		if primary && strings.HasPrefix(line, "nameserver[") {
			_, value, _ := strings.Cut(line, ":")
			value = strings.TrimSpace(value)
			ip, _, _ := strings.Cut(value, "%")
			if net.ParseIP(ip) != nil && !slices.Contains(servers, value) {
				servers = append(servers, value)
			}
		}
	}
	return servers
}

func parseWiFiSummary(name, output string) *WiFiInfo {
	info := &WiFiInfo{Interface: name}
	active := false
	for _, line := range strings.Split(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), " ", "")) {
		case "linkstatusactive":
			if strings.EqualFold(value, "false") {
				return nil
			}
			active = strings.EqualFold(value, "true")
		case "ssid":
			info.Redacted = strings.EqualFold(value, "<redacted>")
			if !info.Redacted {
				info.SSID = value
			}
		case "phymode":
			info.PHYMode = value
		case "channel":
			info.Channel = value
		case "rssi":
			if fields := strings.Fields(value); len(fields) != 0 {
				if number, err := strconv.Atoi(fields[0]); err == nil && number < 0 {
					info.RSSI = &number
				}
			}
		}
	}
	if active || info.SSID != "" || info.Redacted || info.Channel != "" || info.RSSI != nil {
		return info
	}
	return nil
}
