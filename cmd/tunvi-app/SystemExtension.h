#pragma once

#import "TunviVPN.h"
@import Foundation;
@import SystemExtensions;

BOOL TunviSystemExtensionAvailable(NSString *identifier);

// Keep the returned delegate alive while activation is wanted. Releasing it
// fences later callbacks, but does not undo the OS's installation decision.
id<OSSystemExtensionRequestDelegate> TunviActivateSystemExtension(
    NSString *identifier, void (^reply)(TunviVPNCode code));
