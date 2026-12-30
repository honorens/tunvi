//go:build darwin && !ios

#import <AppKit/AppKit.h>
#import <ServiceManagement/ServiceManagement.h>

static dispatch_semaphore_t launched;
static BOOL atLogin;

// The event that opened the app says who did it, but only during the launch.
__attribute__((constructor)) static void WatchLaunch(void) {
    launched = dispatch_semaphore_create(0);
    __block id observer = [NSNotificationCenter.defaultCenter
        addObserverForName:NSApplicationDidFinishLaunchingNotification object:nil queue:nil
                usingBlock:^(NSNotification *notification) {
        NSAppleEventDescriptor *event = NSAppleEventManager.sharedAppleEventManager.currentAppleEvent;
        atLogin = event.eventID == kAEOpenApplication &&
            [event paramDescriptorForKeyword:keyAEPropData].enumCodeValue == keyAELaunchedAsLogInItem;
        dispatch_semaphore_signal(launched);
        [NSNotificationCenter.defaultCenter removeObserver:observer];
    }];
}

// Waits for the launch; never call it on the main thread.
int TunviStartedAtLogin(void) {
    if (dispatch_semaphore_wait(launched, dispatch_time(DISPATCH_TIME_NOW, 10 * NSEC_PER_SEC)) != 0) {
        return 0;
    }
    dispatch_semaphore_signal(launched); // the answer stays
    return atLogin;
}

int TunviSetLoginItem(int on) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            SMAppService *service = SMAppService.mainAppService;
            if (on) {
                return service.status == SMAppServiceStatusEnabled || [service registerAndReturnError:NULL];
            }
            return service.status == SMAppServiceStatusNotRegistered || service.status == SMAppServiceStatusNotFound ||
                [service unregisterAndReturnError:NULL];
        }
        return 0;
    }
}
