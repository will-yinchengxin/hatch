//go:build cgo

package hostmonitor

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <IOKit/pwr_mgt/IOPMLib.h>

static IOReturn holdIdleSleep(int display, int seconds, IOPMAssertionID *id) {
    CFStringRef type = display ? kIOPMAssertionTypePreventUserIdleDisplaySleep
                               : kIOPMAssertionTypePreventUserIdleSystemSleep;
    return IOPMAssertionCreateWithDescription(type, CFSTR("Hatch Keep Awake"),
        NULL, NULL, NULL, seconds, kIOPMAssertionTimeoutActionRelease, id);
}
*/
import "C"

import "fmt"

func acquireSleepAssertions(seconds int, display bool) (func(), error) {
	var system, screen C.IOPMAssertionID
	if rc := C.holdIdleSleep(0, C.int(seconds), &system); rc != 0 {
		return nil, fmt.Errorf("macOS 拒绝防休眠请求 (0x%x)", uint32(rc))
	}
	if display {
		if rc := C.holdIdleSleep(1, C.int(seconds), &screen); rc != 0 {
			C.IOPMAssertionRelease(system)
			return nil, fmt.Errorf("macOS 拒绝保持亮屏请求 (0x%x)", uint32(rc))
		}
	}
	return func() {
		if display {
			C.IOPMAssertionRelease(screen)
		}
		C.IOPMAssertionRelease(system)
	}, nil
}
