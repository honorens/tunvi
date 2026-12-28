//go:build darwin && !ios

#import "TunviCamera.h"

@import AVFoundation;
@import CoreMedia;
@import CoreVideo;
#if TARGET_OS_IOS
@import UIKit;
#else
@import AppKit;
#endif
#include <stdatomic.h>

static dispatch_queue_t CaptureQueue(void) {
    static dispatch_queue_t queue;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        queue = dispatch_queue_create("io.github.honorens.tunvi.camera", DISPATCH_QUEUE_SERIAL);
    });
    return queue;
}

static AVAuthorizationStatus CameraAuthorization(void) {
    return [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
}

static AVCaptureDevice *CameraDevice(void) {
#if TARGET_OS_IOS
    AVCaptureDevice *rear = [AVCaptureDevice defaultDeviceWithDeviceType:AVCaptureDeviceTypeBuiltInWideAngleCamera
                                                            mediaType:AVMediaTypeVideo
                                                             position:AVCaptureDevicePositionBack];
    if (rear != nil) return rear;
#endif
    return [AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeVideo];
}

#if TARGET_OS_IOS
typedef UIInterfaceOrientation CameraOrientation;

static UIWindowScene *CameraScene(void) {
    UIWindowScene *inactive = nil;
    for (UIScene *scene in UIApplication.sharedApplication.connectedScenes) {
        if (![scene isKindOfClass:UIWindowScene.class]) continue;
        if (scene.activationState == UISceneActivationStateForegroundActive) return (UIWindowScene *)scene;
        if (scene.activationState == UISceneActivationStateForegroundInactive) inactive = (UIWindowScene *)scene;
    }
    return inactive;
}

static UIInterfaceOrientation SceneOrientation(UIWindowScene *scene) {
#if __IPHONE_OS_VERSION_MAX_ALLOWED >= 260000
    if (@available(iOS 26.0, *)) return scene.effectiveGeometry.interfaceOrientation;
#endif
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    return scene.interfaceOrientation;
#pragma clang diagnostic pop
}
#else
typedef NSInteger CameraOrientation;
#endif

static BOOL OrientConnection(AVCaptureConnection *connection, CameraOrientation orientation) {
#if TARGET_OS_IOS
    // The data output rotates the buffers, not just metadata. Use the
    // absolute interface orientation (also works with a front-camera fallback).
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    AVCaptureVideoOrientation videoOrientation;
    switch (orientation) {
        case UIInterfaceOrientationPortraitUpsideDown: videoOrientation = AVCaptureVideoOrientationPortraitUpsideDown; break;
        case UIInterfaceOrientationLandscapeLeft: videoOrientation = AVCaptureVideoOrientationLandscapeLeft; break;
        case UIInterfaceOrientationLandscapeRight: videoOrientation = AVCaptureVideoOrientationLandscapeRight; break;
        default: videoOrientation = AVCaptureVideoOrientationPortrait; break;
    }
    if (!connection.isVideoOrientationSupported) return NO;
    if (connection.videoOrientation != videoOrientation) connection.videoOrientation = videoOrientation;
#pragma clang diagnostic pop
#endif
    return YES;
}

@interface TunviLiveCamera : NSObject <AVCaptureVideoDataOutputSampleBufferDelegate> {
    // Main publishes the desired epoch even when startRunning is blocking.
    _Atomic uint64_t _revision;
}
@property(nonatomic) uint64_t requestID;
@property(nonatomic) TunviCameraFrame frame;
@property(nonatomic) TunviCameraFailure failure;

// Main queue.
@property(nonatomic) BOOL authorized;
@property(nonatomic) BOOL waitingForPermission;
@property(nonatomic) BOOL foreground;
@property(nonatomic) BOOL capturing;
@property(nonatomic) CameraOrientation orientation;
#if TARGET_OS_IOS
@property(nonatomic, weak) UIWindowScene *scene;
- (void)sceneUpdated;
#endif
- (void)begin:(BOOL)request;
- (void)permissionResolved:(BOOL)granted;
- (void)updateCapture;
- (void)finish:(BOOL)report code:(TunviCameraError)code;

// Capture queue (also the sample buffer delegate queue).
@property(nonatomic, strong) AVCaptureSession *session;
@property(nonatomic, strong) AVCaptureVideoDataOutput *output;
@property(nonatomic, strong) id runtimeObserver;
@property(nonatomic) uint64_t captureRevision;
@property(nonatomic) NSTimeInterval lastFrame;
- (void)startCapture:(uint64_t)revision orientation:(CameraOrientation)orientation;
- (void)stopCapture;
- (void)captureFailed:(uint64_t)revision;
- (void)watchCapture:(uint64_t)revision;
@end

// Single viewfinder and a single system permission prompt for the host app.
static TunviLiveCamera *ActiveCamera;
static BOOL PermissionPending;
// Go orders start/stop calls. Publish cancellation before their queued work runs.
static _Atomic uint64_t RequestedCamera;

@implementation TunviLiveCamera

- (void)begin:(BOOL)request {
    atomic_init(&_revision, 0);
    // A raw Go executable (without the app's Info.plist) must not invoke TCC.
    id usage = [NSBundle.mainBundle objectForInfoDictionaryKey:@"NSCameraUsageDescription"];
    if (![usage isKindOfClass:NSString.class] || [usage length] == 0) {
        [self finish:YES code:TunviCameraUnavailable];
        return;
    }
    NSNotificationCenter *notifications = NSNotificationCenter.defaultCenter;
#if TARGET_OS_IOS
    UIWindowScene *scene = CameraScene();
    if (scene == nil) {
        [self finish:YES code:TunviCameraUnavailable];
        return;
    }
    self.scene = scene;
    self.orientation = UIInterfaceOrientationPortrait;
    [self sceneUpdated];
    self.foreground = scene.activationState == UISceneActivationStateForegroundActive;
    [notifications addObserver:self selector:@selector(didActivate:) name:UISceneDidActivateNotification object:scene];
    [notifications addObserver:self selector:@selector(willDeactivate:) name:UISceneWillDeactivateNotification object:scene];
    [notifications addObserver:self selector:@selector(disconnected:) name:UISceneDidDisconnectNotification object:scene];
#else
    self.foreground = NSApp.isActive;
    [notifications addObserver:self selector:@selector(didActivate:) name:NSApplicationDidBecomeActiveNotification object:NSApp];
    [notifications addObserver:self selector:@selector(willDeactivate:) name:NSApplicationDidResignActiveNotification object:NSApp];
#endif
    AVAuthorizationStatus status = CameraAuthorization();
    if (status == AVAuthorizationStatusAuthorized) {
        [self permissionResolved:YES];
    } else if (status == AVAuthorizationStatusNotDetermined && request) {
        if (self.requestID != atomic_load(&RequestedCamera)) return;
        if (!self.foreground && !PermissionPending) {
            [self finish:YES code:TunviCameraUnavailable];
            return;
        }
        self.waitingForPermission = YES;
        if (PermissionPending) return;
        PermissionPending = YES;
        [AVCaptureDevice requestAccessForMediaType:AVMediaTypeVideo completionHandler:^(BOOL granted) {
            dispatch_async(dispatch_get_main_queue(), ^{
                PermissionPending = NO;
                if (ActiveCamera.waitingForPermission) [ActiveCamera permissionResolved:granted];
            });
        }];
    } else {
        [self finish:YES code:TunviCameraPermission];
    }
}

- (void)permissionResolved:(BOOL)granted {
    self.waitingForPermission = NO;
    if (!granted) {
        [self finish:YES code:TunviCameraPermission];
        return;
    }
    self.authorized = YES;
    [self updateCapture];
}

- (void)updateCapture {
    BOOL desired = self.foreground && self.authorized;
    if (desired == self.capturing) return;
    if (desired && self.requestID != atomic_load(&RequestedCamera)) return;
    if (desired && CameraAuthorization() != AVAuthorizationStatusAuthorized) {
        [self finish:YES code:TunviCameraPermission];
        return;
    }
    self.capturing = desired;
    uint64_t revision = atomic_fetch_add(&_revision, 1) + 1;
    CameraOrientation orientation = self.orientation;
    dispatch_async(CaptureQueue(), ^{
        if (desired) {
            [self startCapture:revision orientation:orientation];
        } else {
            [self stopCapture];
        }
    });
}

- (void)didActivate:(NSNotification *)notification {
#if TARGET_OS_IOS
    [self sceneUpdated];
#endif
    self.foreground = YES;
    [self updateCapture];
}

- (void)willDeactivate:(NSNotification *)notification {
    self.foreground = NO;
    [self updateCapture];
}

#if TARGET_OS_IOS
- (void)disconnected:(NSNotification *)notification {
    [self finish:YES code:TunviCameraUnavailable];
}

- (void)sceneUpdated {
    CameraOrientation orientation = SceneOrientation(self.scene);
    if (orientation == UIInterfaceOrientationUnknown || orientation == self.orientation) return;
    self.orientation = orientation;
    if (!self.capturing) return;
    uint64_t revision = atomic_load(&_revision);
    dispatch_async(CaptureQueue(), ^{
        if (revision != atomic_load(&self->_revision) || self.session == nil) return;
        if (!OrientConnection([self.output connectionWithMediaType:AVMediaTypeVideo], orientation)) {
            [self captureFailed:revision];
        }
    });
}
#endif

- (void)finish:(BOOL)report code:(TunviCameraError)code {
    if (ActiveCamera != self) return;
    TunviCameraFailure failure = self.failure;
    uint64_t requestID = self.requestID;
    atomic_fetch_add(&_revision, 1);
    [NSNotificationCenter.defaultCenter removeObserver:self];
    dispatch_async(CaptureQueue(), ^{ [self stopCapture]; });
    ActiveCamera = nil;
    if (report) failure(requestID, code);
}

- (void)startCapture:(uint64_t)revision orientation:(CameraOrientation)orientation {
    if (revision != atomic_load(&_revision) || self.requestID != atomic_load(&RequestedCamera)) return;
    AVCaptureDevice *device = CameraDevice();
    AVCaptureDeviceInput *input = device == nil ? nil : [AVCaptureDeviceInput deviceInputWithDevice:device error:NULL];
    AVCaptureSession *session = [AVCaptureSession new];
    AVCaptureVideoDataOutput *output = [AVCaptureVideoDataOutput new];
    if (input == nil || ![session canAddInput:input]) {
        [self captureFailed:revision];
        return;
    }
    [session beginConfiguration];
    [session addInput:input];
    if ([session canSetSessionPreset:AVCaptureSessionPreset1280x720]) {
        session.sessionPreset = AVCaptureSessionPreset1280x720;
    } else if ([session canSetSessionPreset:AVCaptureSessionPreset640x480]) {
        session.sessionPreset = AVCaptureSessionPreset640x480;
    } else {
        [session commitConfiguration];
        [self captureFailed:revision];
        return;
    }
    if (![session canAddOutput:output]) {
        [session commitConfiguration];
        [self captureFailed:revision];
        return;
    }
    [session addOutput:output];
    [session commitConfiguration];

    NSArray<NSNumber *> *formats = output.availableVideoCVPixelFormatTypes;
    NSNumber *format = @(kCVPixelFormatType_420YpCbCr8BiPlanarFullRange);
    if (![formats containsObject:format]) format = @(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange);
    AVCaptureConnection *connection = [output connectionWithMediaType:AVMediaTypeVideo];
    if (![formats containsObject:format] || connection == nil || !OrientConnection(connection, orientation)) {
        [self captureFailed:revision];
        return;
    }
    output.videoSettings = @{(__bridge id)kCVPixelBufferPixelFormatTypeKey: format};
    output.alwaysDiscardsLateVideoFrames = YES;
    if (connection.isVideoMirroringSupported) {
        connection.automaticallyAdjustsVideoMirroring = NO;
        connection.videoMirrored = NO;
    }
    if (revision != atomic_load(&_revision) || self.requestID != atomic_load(&RequestedCamera)) return;
    self.captureRevision = revision;
    self.session = session;
    self.output = output;
    [output setSampleBufferDelegate:self queue:CaptureQueue()];

    __weak TunviLiveCamera *weakSelf = self;
    self.runtimeObserver = [NSNotificationCenter.defaultCenter
        addObserverForName:AVCaptureSessionRuntimeErrorNotification object:session queue:nil usingBlock:^(NSNotification *note) {
            dispatch_async(CaptureQueue(), ^{ [weakSelf captureFailed:revision]; });
        }];
    [session startRunning];
    if (revision != atomic_load(&_revision) || self.requestID != atomic_load(&RequestedCamera)) {
        [self stopCapture];
    } else {
        self.lastFrame = NSProcessInfo.processInfo.systemUptime;
        [self watchCapture:revision];
    }
}

- (void)stopCapture {
    if (self.runtimeObserver != nil) {
        [NSNotificationCenter.defaultCenter removeObserver:self.runtimeObserver];
        self.runtimeObserver = nil;
    }
    [self.output setSampleBufferDelegate:nil queue:NULL];
    // Also cancels a pending automatic restart after an interruption.
    [self.session stopRunning];
    self.output = nil;
    self.session = nil;
}

- (void)captureFailed:(uint64_t)revision {
    if (revision != atomic_load(&_revision)) return;
    [self stopCapture];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ActiveCamera == self && revision == atomic_load(&self->_revision)) {
            [self finish:YES code:CameraAuthorization() == AVAuthorizationStatusAuthorized ?
                          TunviCameraUnavailable : TunviCameraPermission];
        }
    });
}

- (void)watchCapture:(uint64_t)revision {
    __weak TunviLiveCamera *weakSelf = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC), CaptureQueue(), ^{
        TunviLiveCamera *camera = weakSelf;
        if (camera == nil || camera.session == nil || revision != atomic_load(&camera->_revision)) return;
        if (NSProcessInfo.processInfo.systemUptime - camera.lastFrame > 5) {
            [camera captureFailed:revision];
        } else {
            [camera watchCapture:revision];
        }
    });
}

- (void)captureOutput:(AVCaptureOutput *)output
    didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer fromConnection:(AVCaptureConnection *)connection {
    if (output != self.output || self.captureRevision != atomic_load(&_revision)) return;
    NSTimeInterval now = NSProcessInfo.processInfo.systemUptime;
    if (now - self.lastFrame < 0.09) return;
    CVPixelBufferRef pixels = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (pixels == NULL || CVPixelBufferGetPlaneCount(pixels) != 2) return;
    size_t width = CVPixelBufferGetWidthOfPlane(pixels, 0);
    size_t height = CVPixelBufferGetHeightOfPlane(pixels, 0);
    size_t stride = CVPixelBufferGetBytesPerRowOfPlane(pixels, 0);
    if (width == 0 || width > 1280 || height == 0 || height > 1280 || stride < width || stride > 8192) return;
    if (CVPixelBufferLockBaseAddress(pixels, kCVPixelBufferLock_ReadOnly) != kCVReturnSuccess) return;
    void *luma = CVPixelBufferGetBaseAddressOfPlane(pixels, 0);
    if (luma != NULL) {
        self.lastFrame = now;
        self.frame(self.requestID, luma, width, height, stride);
    }
    CVPixelBufferUnlockBaseAddress(pixels, kCVPixelBufferLock_ReadOnly);
}

@end

void TunviCameraStart(uint64_t requestID, bool request, TunviCameraFrame frame, TunviCameraFailure failure) {
    atomic_store(&RequestedCamera, requestID);
    dispatch_async(dispatch_get_main_queue(), ^{
        if (requestID != atomic_load(&RequestedCamera)) return;
        if (ActiveCamera != nil) {
            failure(requestID, TunviCameraUnavailable);
            return;
        }
        TunviLiveCamera *camera = [TunviLiveCamera new];
        camera.requestID = requestID;
        camera.frame = frame;
        camera.failure = failure;
        ActiveCamera = camera;
        [camera begin:request];
    });
}

void TunviCameraStop(uint64_t requestID) {
    uint64_t expected = requestID;
    atomic_compare_exchange_strong(&RequestedCamera, &expected, 0);
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ActiveCamera != nil && ActiveCamera.requestID == requestID) {
            [ActiveCamera finish:NO code:TunviCameraUnavailable];
        }
    });
}

#if TARGET_OS_IOS
void TunviCameraSceneUpdated(UIWindowScene *scene) {
    if (ActiveCamera.scene == scene) [ActiveCamera sceneUpdated];
}
#endif
