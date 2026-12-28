#import "TunviProfile.h"
#import "../cmd/tunvi-app/TunviVPN.h"

@import ImageIO;
@import Security;
@import UIKit;
@import UniformTypeIdentifiers;
@import Vision;

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

static const NSUInteger MaxImageBytes = 16 * 1024 * 1024;
static const NSUInteger MaxSourcePixels = 64 * 1000 * 1000;
static const NSUInteger ScanPixels = 2048;

static void Reply(TunviProfileCompletion completion, uint64_t requestID, TunviProfileCode code, NSString *link) {
    __attribute__((objc_precise_lifetime)) NSString *borrowed = link;
    completion(requestID, code, borrowed.UTF8String);
}

// Go validates the full profile. Never hand it unbounded or ambiguous text.
static NSString *Candidate(NSString *value) {
    if (![value isKindOfClass:NSString.class]) return nil;
    NSString *link = [value stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];
    NSUInteger length = [link lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
    const char *bytes = length <= TunviVPNMaxProfileBytes ? link.UTF8String : NULL;
    if (bytes == NULL || [link hasPrefix:@"vless://"] == NO || memchr(bytes, 0, length) != NULL) {
        return nil;
    }
    return link;
}

static NSDictionary *ServersQuery(void) {
    NSString *group = [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviProfileAccessGroup"];
    if (![group hasSuffix:@".io.github.honorens.tunvi.profiles"] ||
        [group containsString:@"$("] || [group hasPrefix:@"."]) {
        return nil;
    }
    return @{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: @"io.github.honorens.tunvi",
        (__bridge id)kSecAttrAccount: @"server-list",
        (__bridge id)kSecAttrAccessGroup: group,
        (__bridge id)kSecAttrSynchronizable: @NO,
    };
}

static void VaultRequest(uint64_t requestID, int32_t op, NSData *data, TunviProfileCompletion completion) {
    NSDictionary *query = ServersQuery();
    NSString *text = nil;
    OSStatus status = errSecParam;
    if (query != nil && op == TunviServersLoad) {
        NSMutableDictionary *read = [query mutableCopy];
        read[(__bridge id)kSecReturnData] = @YES;
        read[(__bridge id)kSecMatchLimit] = (__bridge id)kSecMatchLimitOne;
        CFTypeRef value = NULL;
        status = SecItemCopyMatching((__bridge CFDictionaryRef)read, &value);
        if (status == errSecSuccess) {
            text = [[NSString alloc] initWithData:CFBridgingRelease(value) encoding:NSUTF8StringEncoding];
        }
    } else if (query != nil && data.length == 0) {
        status = SecItemDelete((__bridge CFDictionaryRef)query);
    } else if (query != nil) {
        NSDictionary *attributes = @{
            (__bridge id)kSecValueData: data,
            (__bridge id)kSecAttrAccessible: (__bridge id)kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        };
        status = SecItemUpdate((__bridge CFDictionaryRef)query, (__bridge CFDictionaryRef)attributes);
        if (status == errSecItemNotFound) {
            NSMutableDictionary *item = [query mutableCopy];
            [item addEntriesFromDictionary:attributes];
            status = SecItemAdd((__bridge CFDictionaryRef)item, NULL);
        }
    }
    if (status == errSecItemNotFound) {
        status = errSecSuccess; // nothing to load or to erase
    }
    Reply(completion, requestID, status == errSecSuccess ? TunviProfileOK : TunviProfileStorageError, text);
}

static BOOL SafeDimensions(NSUInteger width, NSUInteger height) {
    return width != 0 && height != 0 && width <= MaxSourcePixels / height;
}

static NSString *ScanImage(CGImageRef image) {
    if (image == NULL) {
        return nil;
    }
    VNDetectBarcodesRequest *request = [VNDetectBarcodesRequest new];
    request.symbologies = @[VNBarcodeSymbologyQR];
    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:image options:@{}];
    if (![handler performRequests:@[request] error:NULL]) {
        return nil;
    }
    NSString *selected = nil;
    for (VNBarcodeObservation *result in request.results) {
        NSString *link = Candidate(result.payloadStringValue);
        if (link != nil) {
            if (selected != nil && ![link isEqualToString:selected]) {
                return nil;
            }
            selected = link;
        }
    }
    return selected;
}

static NSData *ReadImage(NSURL *url) {
    const char *path = url.fileSystemRepresentation;
    if (path == NULL) return nil;
    // Validate the opened file, not a separately resolved path. A provider
    // must not turn a raced link or named pipe into a blocking image read.
    int fd = open(path, O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (fd < 0) {
        return nil;
    }
    struct stat info;
    if (fstat(fd, &info) != 0 || !S_ISREG(info.st_mode) || info.st_size > (off_t)MaxImageBytes) {
        close(fd);
        return nil;
    }
    NSFileHandle *file = [[NSFileHandle alloc] initWithFileDescriptor:fd closeOnDealloc:YES];
    NSMutableData *bytes = [NSMutableData new];
    while (bytes.length <= MaxImageBytes) {
        NSError *error = nil;
        NSData *chunk = [file readDataUpToLength:MIN(64 * 1024, MaxImageBytes + 1 - bytes.length) error:&error];
        if (error != nil) {
            bytes = nil;
            break;
        }
        if (chunk.length == 0) {
            break;
        }
        [bytes appendData:chunk];
    }
    [file closeAndReturnError:NULL];
    return bytes.length > 0 && bytes.length <= MaxImageBytes ? bytes : nil;
}

static NSString *ScanFile(NSURL *url, NSFileCoordinator *coordinator) {
    BOOL scoped = [url startAccessingSecurityScopedResource];
    __block NSString *link = nil;
    [coordinator coordinateReadingItemAtURL:url options:NSFileCoordinatorReadingWithoutChanges error:NULL
                                 byAccessor:^(NSURL *readURL) {
        NSData *data = ReadImage(readURL);
        if (data == nil) {
            return;
        }
        NSDictionary *uncached = @{(__bridge id)kCGImageSourceShouldCache: @NO};
        CGImageSourceRef source = CGImageSourceCreateWithData((__bridge CFDataRef)data,
                                                             (__bridge CFDictionaryRef)uncached);
        if (source == NULL) {
            return;
        }
        NSDictionary *properties = CFBridgingRelease(CGImageSourceCopyPropertiesAtIndex(source, 0, NULL));
        NSUInteger width = [properties[(__bridge id)kCGImagePropertyPixelWidth] unsignedIntegerValue];
        NSUInteger height = [properties[(__bridge id)kCGImagePropertyPixelHeight] unsignedIntegerValue];
        if (SafeDimensions(width, height)) {
            NSDictionary *thumbnail = @{
                (__bridge id)kCGImageSourceCreateThumbnailFromImageAlways: @YES,
                (__bridge id)kCGImageSourceCreateThumbnailWithTransform: @YES,
                (__bridge id)kCGImageSourceThumbnailMaxPixelSize: @(ScanPixels),
            };
            CGImageRef image = CGImageSourceCreateThumbnailAtIndex(source, 0, (__bridge CFDictionaryRef)thumbnail);
            if (image != NULL) {
                link = ScanImage(image);
                CGImageRelease(image);
            }
        }
        CFRelease(source);
    }];
    if (scoped) {
        [url stopAccessingSecurityScopedResource];
    }
    return link;
}

static UIViewController *Presenter(void) {
    for (UIScene *scene in UIApplication.sharedApplication.connectedScenes) {
        if ([scene isKindOfClass:UIWindowScene.class] && scene.activationState == UISceneActivationStateForegroundActive) {
            for (UIWindow *window in ((UIWindowScene *)scene).windows) {
                UIViewController *root = window.rootViewController;
                if (window.isKeyWindow && root.viewIfLoaded.window == window &&
                    root.presentedViewController == nil && !root.isBeingDismissed) {
                    return root;
                }
            }
        }
    }
    return nil;
}

static dispatch_queue_t ImageQueue(void) {
    static dispatch_queue_t queue;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        queue = dispatch_queue_create("io.github.honorens.tunvi.profile-image", DISPATCH_QUEUE_SERIAL);
    });
    return queue;
}

@interface TunviProfilePicker : NSObject <UIDocumentPickerDelegate, UIAdaptivePresentationControllerDelegate>
@property(nonatomic) uint64_t requestID;
@property(nonatomic) TunviProfileCompletion completion;
@property(nonatomic, strong) UIViewController *picker;
@property(nonatomic, strong) NSFileCoordinator *coordinator;
@property(nonatomic, copy) dispatch_block_t onDismiss;
@property(nonatomic) BOOL finishing;
@property(nonatomic) BOOL processing;
- (void)begin;
- (void)finish:(TunviProfileCode)code link:(NSString *)link;
@end

// All picker state and presentations are confined to the main queue.
static TunviProfilePicker *ActivePicker;
static BOOL ImageWorkerBusy;

@implementation TunviProfilePicker

- (void)didDismiss {
    dispatch_block_t next = self.onDismiss;
    self.onDismiss = nil;
    self.picker = nil;
    if (next != nil) {
        next();
    }
}

- (void)afterDismiss:(dispatch_block_t)action {
    if (self.onDismiss != nil) {
        self.onDismiss = action;
    } else if (self.picker.presentingViewController != nil && self.picker.viewIfLoaded.window != nil) {
        self.onDismiss = action;
        if (!self.picker.isBeingDismissed) {
            [self.picker dismissViewControllerAnimated:YES completion:^{ [self didDismiss]; }];
        } else if (![self.picker.transitionCoordinator animateAlongsideTransition:nil
                completion:^(id<UIViewControllerTransitionCoordinatorContext> context) { [self didDismiss]; }]) {
            [self didDismiss];
        }
    } else {
        self.picker = nil;
        action();
    }
}

- (void)finish:(TunviProfileCode)code link:(NSString *)link {
    if (self.finishing) {
        return;
    }
    self.finishing = YES;
    [self.coordinator cancel];
    self.coordinator = nil;
    [self afterDismiss:^{
        [NSNotificationCenter.defaultCenter removeObserver:self];
        if (ActivePicker == self) ActivePicker = nil;
        Reply(self.completion, self.requestID, code, link);
    }];
}

- (void)sceneDisconnected:(NSNotification *)notification {
    [self finish:TunviProfileCanceled link:nil];
    if (self.onDismiss != nil) {
        [self didDismiss];
    }
}

- (void)present:(UIViewController *)picker {
    if (self.finishing) {
        return;
    }
    UIViewController *presenter = Presenter();
    if (presenter == nil) {
        [self finish:TunviProfileUnavailable link:nil];
        return;
    }
    self.picker = picker;
    picker.presentationController.delegate = self;
    [presenter presentViewController:picker animated:YES completion:nil];
}

- (void)begin {
    UIWindowScene *scene = Presenter().viewIfLoaded.window.windowScene;
    if (scene == nil) {
        [self finish:TunviProfileUnavailable link:nil];
        return;
    }
    [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(sceneDisconnected:)
                                               name:UISceneDidDisconnectNotification object:scene];
    UIDocumentPickerViewController *picker = [[UIDocumentPickerViewController alloc]
        initForOpeningContentTypes:@[UTTypeImage] asCopy:NO];
    picker.delegate = self;
    picker.allowsMultipleSelection = NO;
    [self present:picker];
}

- (void)process:(NSString *(^)(void))work {
    if (self.processing || self.finishing) {
        return;
    }
    self.processing = YES;
    // A cloud provider or image decoder must not leave the app waiting for a
    // reply. Limit worker concurrency and ignore results after cancellation.
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 20 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
        [self finish:TunviProfileUnavailable link:nil];
    });
    [self afterDismiss:^{
        if (ImageWorkerBusy) {
            [self finish:TunviProfileBusy link:nil];
            return;
        }
        ImageWorkerBusy = YES;
        dispatch_async(ImageQueue(), ^{
            @autoreleasepool {
                NSString *link = work();
                dispatch_async(dispatch_get_main_queue(), ^{
                    ImageWorkerBusy = NO;
                    [self finish:link == nil ? TunviProfileInvalid : TunviProfileOK link:link];
                });
            }
        });
    }];
}

- (void)documentPicker:(UIDocumentPickerViewController *)picker didPickDocumentsAtURLs:(NSArray<NSURL *> *)urls {
    if (self.processing || self.finishing) {
        return;
    }
    NSURL *url = urls.firstObject;
    if (urls.count != 1 || !url.isFileURL) {
        [self finish:TunviProfileInvalid link:nil];
        return;
    }
    NSFileCoordinator *coordinator = [[NSFileCoordinator alloc] initWithFilePresenter:nil];
    self.coordinator = coordinator;
    [self process:^NSString *{ return ScanFile(url, coordinator); }];
}

- (void)documentPickerWasCancelled:(UIDocumentPickerViewController *)picker {
    [self finish:TunviProfileCanceled link:nil];
}

- (void)presentationControllerDidDismiss:(UIPresentationController *)controller {
    if (self.onDismiss != nil) {
        [self didDismiss];
    } else if (!self.processing) {
        [self finish:TunviProfileCanceled link:nil];
    }
}

@end

void TunviProfileRequest(uint64_t requestID, int32_t op, const char *text, TunviProfileCompletion completion) {
    if (completion == NULL) {
        return;
    }
    @autoreleasepool {
        if (op == TunviServersLoad || op == TunviServersSave) {
            size_t length = text != NULL ? strnlen(text, TunviServersMaxBytes + 1) : 0;
            if (length > TunviServersMaxBytes) {
                Reply(completion, requestID, TunviProfileStorageError, nil);
                return;
            }
            NSData *data = [NSData dataWithBytes:text length:length];
            static dispatch_queue_t queue;
            static dispatch_once_t once;
            dispatch_once(&once, ^{
                queue = dispatch_queue_create("io.github.honorens.tunvi.profile-vault", DISPATCH_QUEUE_SERIAL);
            });
            dispatch_async(queue, ^{ VaultRequest(requestID, op, data, completion); });
            return;
        }
        dispatch_async(dispatch_get_main_queue(), ^{
            if (op == TunviClipboardRead) {
                // The string is nil without text, and if the person refuses the paste.
                NSString *copied = UIPasteboard.generalPasteboard.string;
                Reply(completion, requestID, TunviProfileOK, copied.length <= TunviServersMaxBytes ? copied : nil);
            } else if (op != TunviProfileImportImage) {
                Reply(completion, requestID, TunviProfileUnavailable, nil);
            } else if (ActivePicker != nil) {
                Reply(completion, requestID, TunviProfileBusy, nil);
            } else {
                TunviProfilePicker *picker = [TunviProfilePicker new];
                picker.requestID = requestID;
                picker.completion = completion;
                ActivePicker = picker;
                [picker begin];
            }
        });
    }
}

void TunviProfileCancel(uint64_t requestID) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ActivePicker != nil && ActivePicker.requestID == requestID) {
            [ActivePicker finish:TunviProfileCanceled link:nil];
        }
    });
}
