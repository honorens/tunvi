//go:build darwin && !ios

#import "SystemExtension.h"
#import "CredentialIPC.h"

@import Security;

BOOL TunviSystemExtensionAvailable(NSString *identifier) {
    if (![identifier isEqualToString:@"io.github.honorens.tunvi.packet"] ||
        !TunviCredentialIPCClientAvailable()) {
        return NO;
    }
    NSURL *directory = [NSBundle.mainBundle.bundleURL
        URLByAppendingPathComponent:@"Contents/Library/SystemExtensions" isDirectory:YES];
    NSURL *url = [directory URLByAppendingPathComponent:[identifier stringByAppendingString:@".systemextension"]
                                           isDirectory:YES];
    NSBundle *bundle = [NSBundle bundleWithURL:url];
    if (![bundle.bundleIdentifier isEqualToString:identifier] || bundle.executableURL == nil) {
        return NO;
    }
    SecTaskRef task = SecTaskCreateFromSelf(kCFAllocatorDefault);
    if (task == NULL) return NO;
    id install = CFBridgingRelease(SecTaskCopyValueForEntitlement(
        task, CFSTR("com.apple.developer.system-extension.install"), NULL));
    id providers = CFBridgingRelease(SecTaskCopyValueForEntitlement(
        task, CFSTR("com.apple.developer.networking.networkextension"), NULL));
    CFRelease(task);
    return [install isEqual:@YES] && [providers isKindOfClass:NSArray.class] &&
        [providers containsObject:@"packet-tunnel-provider-systemextension"];
}

@interface TunviExtensionActivation : NSObject <OSSystemExtensionRequestDelegate>
@property(nonatomic, copy) void (^reply)(TunviVPNCode);
@end

@implementation TunviExtensionActivation
- (void)finish:(TunviVPNCode)code {
    void (^reply)(TunviVPNCode) = self.reply;
    self.reply = nil;
    if (reply != nil) reply(code);
}

- (OSSystemExtensionReplacementAction)request:(OSSystemExtensionRequest *)request
        actionForReplacingExtension:(OSSystemExtensionProperties *)existing
                      withExtension:(OSSystemExtensionProperties *)replacement {
    // Never roll back a newer installed provider.
    NSComparisonResult order = [replacement.bundleVersion compare:existing.bundleVersion options:NSNumericSearch];
    return order == NSOrderedDescending ? OSSystemExtensionReplacementActionReplace :
                                          OSSystemExtensionReplacementActionCancel;
}

- (void)requestNeedsUserApproval:(OSSystemExtensionRequest *)request {
    // The OS presents approval. The start remains AwaitingPermission and
    // cannot save settings or stage credentials until activation completes.
}

- (void)request:(OSSystemExtensionRequest *)request didFinishWithResult:(OSSystemExtensionRequestResult)result {
    [self finish:result == OSSystemExtensionRequestCompleted ? TunviVPNOK : TunviVPNUnsupported];
}

- (void)request:(OSSystemExtensionRequest *)request didFailWithError:(NSError *)error {
    TunviVPNCode code = TunviVPNConnectFailed;
    if ([error.domain isEqualToString:OSSystemExtensionErrorDomain]) {
        switch (error.code) {
            case OSSystemExtensionErrorMissingEntitlement:
            case OSSystemExtensionErrorUnsupportedParentBundleLocation:
            case OSSystemExtensionErrorExtensionNotFound:
                code = TunviVPNUnsupported;
                break;
            case OSSystemExtensionErrorForbiddenBySystemPolicy:
            case OSSystemExtensionErrorRequestCanceled:
            case OSSystemExtensionErrorAuthorizationRequired:
                code = TunviVPNPermissionDenied;
                break;
            default:
                break;
        }
    }
    [self finish:code];
}
@end

id<OSSystemExtensionRequestDelegate> TunviActivateSystemExtension(
    NSString *identifier, void (^reply)(TunviVPNCode)) {
    TunviExtensionActivation *activation = [TunviExtensionActivation new];
    activation.reply = reply;
    OSSystemExtensionRequest *request = [OSSystemExtensionRequest activationRequestForExtension:identifier
                                                                                         queue:dispatch_get_main_queue()];
    request.delegate = activation;
    [OSSystemExtensionManager.sharedManager submitRequest:request];
    return activation;
}
