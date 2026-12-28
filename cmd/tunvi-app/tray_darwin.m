//go:build darwin && !ios

#import <AppKit/AppKit.h>
#include "_cgo_export.h"

@interface TunviReopenHandler : NSObject
@end

@implementation TunviReopenHandler
- (void)reopen:(NSAppleEventDescriptor *)event reply:(NSAppleEventDescriptor *)reply {
    tunviReopen();
}
@end

// Without a window the app is only in the menu bar, not in the Dock.
void TunviShowInDock(int visible) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp setActivationPolicy:visible ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
        if (visible) {
            [NSApp activateIgnoringOtherApps:YES];
        }
    });
}

void TunviStartTray(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        static TunviReopenHandler *handler;
        handler = [TunviReopenHandler new];
        [NSAppleEventManager.sharedAppleEventManager setEventHandler:handler
                                                         andSelector:@selector(reopen:reply:)
                                                       forEventClass:kCoreEventClass
                                                          andEventID:kAEReopenApplication];
        tunviTrayStart();
    });
}
