#import "../cmd/tunvi-app/CredentialIPC.h"

@import Foundation;
@import NetworkExtension;

int main(void) {
    @autoreleasepool {
        [NEProvider startSystemExtensionMode];
        TunviCredentialIPCInstallListener();
    }
    dispatch_main();
}
