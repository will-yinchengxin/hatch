package hostmonitor

import (
	"slices"
	"testing"
)

func TestNetworkSummaryParsers(t *testing.T) {
	ports := parseHardwarePorts("Hardware Port: Wi-Fi\nDevice: en0\nEthernet Address: ignored\n\nHardware Port: USB 10/100/1000 LAN\nDevice: en7\n")
	for name, want := range map[string]string{"en0": "wifi", "en7": "ethernet", "utun4": "vpn", "bridge0": "bridge", "awdl0": "awdl", "anpi0": "other"} {
		if _, kind := classifyInterface(name, ports[name]); kind != want {
			t.Errorf("%s kind = %q, want %q", name, kind, want)
		}
	}
	if name, gateway := parseDefaultRoute(" gateway: 192.0.2.1\n interface: en0"); name != "en0" || gateway != "192.0.2.1" {
		t.Fatalf("route = %q, %q", name, gateway)
	}
	dns := parsePrimaryDNS("DNS configuration\nresolver #1\n nameserver[0] : 192.0.2.1\n nameserver[1] : 192.0.2.1\n nameserver[2] : 2001:db8::1\nresolver #2\n nameserver[0] : 203.0.113.1")
	if !slices.Equal(dns, []string{"192.0.2.1", "2001:db8::1"}) {
		t.Fatalf("DNS = %v", dns)
	}
	wifi := parseWiFiSummary("en0", "SSID : <redacted>\n PHY Mode : 802.11ax\n Channel : 149 (5GHz)\n RSSI : -52 dBm")
	if wifi == nil || !wifi.Redacted || wifi.SSID != "" || wifi.PHYMode != "802.11ax" || wifi.Channel != "149 (5GHz)" || wifi.RSSI == nil || *wifi.RSSI != -52 {
		t.Fatalf("Wi-Fi = %+v", wifi)
	}
	if wifi := parseWiFiSummary("en0", "LinkStatusActive : FALSE\nSSID : <redacted>"); wifi != nil {
		t.Fatalf("disconnected Wi-Fi = %+v", wifi)
	}
}
