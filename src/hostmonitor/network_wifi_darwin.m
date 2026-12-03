//go:build cgo

#import <CoreWLAN/CoreWLAN.h>

void hatch_wifi_radio(const char *name, long *mode, long *channel, long *rssi) {
    @autoreleasepool {
        CWInterface *interface = [[CWWiFiClient sharedWiFiClient] interfaceWithName:[NSString stringWithUTF8String:name]];
        *mode = interface.activePHYMode;
        *channel = interface.wlanChannel.channelNumber;
        *rssi = interface.rssiValue;
    }
}
