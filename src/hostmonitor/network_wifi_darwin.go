//go:build cgo

package hostmonitor

/*
#cgo LDFLAGS: -framework Foundation -framework CoreWLAN
#include <stdlib.h>
void hatch_wifi_radio(const char *name, long *mode, long *channel, long *rssi);
*/
import "C"

import (
	"strconv"
	"unsafe"
)

func fillWiFiRadio(wifi *WiFiInfo) {
	name := C.CString(wifi.Interface)
	defer C.free(unsafe.Pointer(name))
	var mode, channel, rssi C.long
	C.hatch_wifi_radio(name, &mode, &channel, &rssi)
	if wifi.PHYMode == "" {
		wifi.PHYMode = map[C.long]string{1: "802.11a", 2: "802.11b", 3: "802.11g", 4: "802.11n", 5: "802.11ac", 6: "802.11ax", 7: "802.11be"}[mode]
	}
	if wifi.Channel == "" && channel > 0 {
		wifi.Channel = strconv.Itoa(int(channel))
	}
	if wifi.RSSI == nil && rssi < 0 {
		value := int(rssi)
		wifi.RSSI = &value
	}
}
