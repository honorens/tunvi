//go:build darwin && !ios

#import "TunviAudio.h"
#include <Availability.h>

@import AVFoundation;
#if TARGET_OS_IOS
@import UIKit;
#else
@import AppKit;
@import UniformTypeIdentifiers;
#endif
#include <math.h>
#include <stdatomic.h>

@interface TunviAudioOperation : NSObject <AVAudioPlayerDelegate>
@property(nonatomic) uint64_t requestID;
@property(nonatomic) TunviAudioSamples samples;
@property(nonatomic) TunviAudioCompletion completion;
@property(nonatomic, strong) AVAudioEngine *engine;
@property(nonatomic, strong) AVAudioPlayer *player;
@property(nonatomic) BOOL tapInstalled;
@property(nonatomic) BOOL waitingForPermission;
@property(nonatomic) BOOL sessionActive;
@property(nonatomic) uint32_t rate;
- (void)listen;
- (void)permissionResolved:(BOOL)granted;
- (void)play:(NSData *)wav;
- (void)finish:(TunviAudioCode)code;
@end

// Native state lives on the main queue; the engine tap only uses captured
// locals and the atomic request ID. Go serializes the play/listen requests.
static TunviAudioOperation *ActiveAudio;
static BOOL MicrophonePromptPending;
static _Atomic uint64_t RequestedAudio;

static BOOL InstallInputTap(AVAudioInputNode *input, double sampleRate, AVAudioNodeTapBlock tap) {
#if (TARGET_OS_OSX && __MAC_OS_X_VERSION_MAX_ALLOWED >= 270000) || \
    (TARGET_OS_IOS && __IPHONE_OS_VERSION_MAX_ALLOWED >= 270000)
    if (@available(macOS 27.0, iOS 27.0, *)) {
        // The new API accepts only 100–400 ms, at the input route's rate.
        AVAudioFrameCount frames = (AVAudioFrameCount)ceil(sampleRate / 8);
        return [input installTapOnBus:0 bufferSize:frames format:nil error:NULL block:tap];
    }
#endif
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    [input installTapOnBus:0 bufferSize:2048 format:nil block:tap];
#pragma clang diagnostic pop
    return YES;
}

@implementation TunviAudioOperation

- (BOOL)requested {
    return ActiveAudio == self && self.requestID == atomic_load(&RequestedAudio);
}

- (BOOL)activateSessionForRecording:(BOOL)recording {
#if TARGET_OS_IOS
    if (UIApplication.sharedApplication.applicationState == UIApplicationStateBackground) return NO;
    AVAudioSession *session = AVAudioSession.sharedInstance;
    // Measurement mode turns off voice processing, which would suppress the tones as noise.
    if (![session setCategory:recording ? AVAudioSessionCategoryRecord : AVAudioSessionCategoryPlayback
                         mode:recording ? AVAudioSessionModeMeasurement : AVAudioSessionModeDefault
                      options:0 error:NULL] || ![session setActive:YES error:NULL]) return NO;
    self.sessionActive = YES;
    NSNotificationCenter *notes = NSNotificationCenter.defaultCenter;
    [notes addObserver:self selector:@selector(interrupted:) name:AVAudioSessionInterruptionNotification object:session];
    [notes addObserver:self selector:@selector(audioLost:) name:AVAudioSessionMediaServicesWereLostNotification object:session];
    [notes addObserver:self selector:@selector(audioLost:) name:AVAudioSessionMediaServicesWereResetNotification object:session];
    [notes addObserver:self selector:@selector(audioLost:) name:UIApplicationDidEnterBackgroundNotification object:nil];
#endif
    return YES;
}

- (void)listen {
    // Do not invoke TCC from an unpackaged executable with no usage string.
    id usage = [NSBundle.mainBundle objectForInfoDictionaryKey:@"NSMicrophoneUsageDescription"];
    if (![usage isKindOfClass:NSString.class] || [usage length] == 0) {
        [self finish:TunviAudioUnavailable];
        return;
    }
    switch ([AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio]) {
        case AVAuthorizationStatusAuthorized:
            [self permissionResolved:YES];
            break;
        case AVAuthorizationStatusNotDetermined:
#if TARGET_OS_IOS
            if (UIApplication.sharedApplication.applicationState != UIApplicationStateActive && !MicrophonePromptPending) {
                [self finish:TunviAudioPermission];
                return;
            }
#endif
            self.waitingForPermission = YES;
            if (MicrophonePromptPending) return;
            MicrophonePromptPending = YES;
            [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    MicrophonePromptPending = NO;
                    if (ActiveAudio.waitingForPermission) [ActiveAudio permissionResolved:granted];
                });
            }];
            break;
        default:
            [self finish:TunviAudioPermission];
            break;
    }
}

- (void)permissionResolved:(BOOL)granted {
    if (![self requested]) return;
    self.waitingForPermission = NO;
    if (!granted) {
        [self finish:TunviAudioPermission];
        return;
    }
    if (![self activateSessionForRecording:YES]) {
        [self finish:TunviAudioUnavailable];
        return;
    }

    self.engine = [AVAudioEngine new];
    AVAudioInputNode *input = self.engine.inputNode;
    AVAudioFormat *source = [input outputFormatForBus:0];
    AVAudioFormat *target = [[AVAudioFormat alloc] initWithCommonFormat:AVAudioPCMFormatInt16
        sampleRate:self.rate channels:1 interleaved:YES];
    if (source.sampleRate <= 0 || source.channelCount == 0 || target == nil) {
        [self finish:TunviAudioUnavailable];
        return;
    }
    uint64_t requestID = self.requestID;
    TunviAudioSamples samples = self.samples;
    __weak TunviAudioOperation *weakSelf = self;
    // The input route may differ from the invite format (e.g. Bluetooth);
    // use the actual tap format and maintain a single converter across buffers.
    __block AVAudioConverter *converter;
    __block AVAudioPCMBuffer *converted;
    AVAudioNodeTapBlock tap = ^(AVAudioPCMBuffer *buffer, AVAudioTime *time) {
        if (requestID != atomic_load(&RequestedAudio) || buffer.frameLength == 0) return;
        if (converter == nil) {
            converter = [[AVAudioConverter alloc] initFromFormat:buffer.format toFormat:target];
            converter.downmix = YES;
        }
        double frames = ceil(buffer.frameLength * target.sampleRate / buffer.format.sampleRate) + 16;
        BOOL valid = converter != nil && [converter.inputFormat isEqual:buffer.format] && frames <= 192000;
        if (valid && converted.frameCapacity < (AVAudioFrameCount)frames) {
            converted = [[AVAudioPCMBuffer alloc] initWithPCMFormat:target frameCapacity:(AVAudioFrameCount)frames];
        }
        if (valid && converted != nil) {
            converted.frameLength = 0;
            __block BOOL provided = NO;
            AVAudioConverterOutputStatus status = [converter convertToBuffer:converted error:NULL
                withInputFromBlock:^AVAudioBuffer *(AVAudioPacketCount packets, AVAudioConverterInputStatus *state) {
                    *state = provided ? AVAudioConverterInputStatus_NoDataNow : AVAudioConverterInputStatus_HaveData;
                    if (provided) return nil;
                    provided = YES;
                    return buffer;
                }];
            if (status != AVAudioConverterOutputStatus_Error &&
                (converted.frameLength == 0 ||
                 (converted.int16ChannelData != NULL &&
                  samples(requestID, converted.int16ChannelData[0], converted.frameLength * sizeof(int16_t))))) return;
        }
        // Stop delivering on a conversion failure or receiver overrun.
        uint64_t expected = requestID;
        if (atomic_compare_exchange_strong(&RequestedAudio, &expected, 0)) {
            dispatch_async(dispatch_get_main_queue(), ^{ [weakSelf finish:TunviAudioUnavailable]; });
        }
    };
    self.tapInstalled = InstallInputTap(input, source.sampleRate, tap);
    if (!self.tapInstalled) {
        [self finish:TunviAudioUnavailable];
        return;
    }
    [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(audioLost:)
        name:AVAudioEngineConfigurationChangeNotification object:self.engine];
    if (![self requested] || ![self.engine startAndReturnError:NULL]) [self finish:TunviAudioUnavailable];
}

- (void)play:(NSData *)wav {
    if (![self activateSessionForRecording:NO]) {
        [self finish:TunviAudioUnavailable];
        return;
    }
    self.player = [[AVAudioPlayer alloc] initWithData:wav fileTypeHint:AVFileTypeWAVE error:NULL];
    self.player.delegate = self;
    if (![self requested] || ![self.player play]) [self finish:TunviAudioUnavailable];
}

- (void)audioPlayerDidFinishPlaying:(AVAudioPlayer *)player successfully:(BOOL)flag {
    dispatch_async(dispatch_get_main_queue(), ^{ [self finish:flag ? TunviAudioOK : TunviAudioUnavailable]; });
}

- (void)audioPlayerDecodeErrorDidOccur:(AVAudioPlayer *)player error:(NSError *)error {
    [self audioLost:nil];
}

- (void)audioLost:(NSNotification *)notification {
    dispatch_async(dispatch_get_main_queue(), ^{ [self finish:TunviAudioUnavailable]; });
}

#if TARGET_OS_IOS
- (void)interrupted:(NSNotification *)notification {
    if ([notification.userInfo[AVAudioSessionInterruptionTypeKey] unsignedIntegerValue] == AVAudioSessionInterruptionTypeBegan) {
        // Never resume the microphone or retransmit after a call/interrupt.
        [self audioLost:notification];
    }
}
#endif

- (void)finish:(TunviAudioCode)code {
    if (ActiveAudio != self) return;
    uint64_t requestID = self.requestID;
    TunviAudioCompletion completion = self.completion;
    uint64_t expected = requestID;
    atomic_compare_exchange_strong(&RequestedAudio, &expected, 0);
    [NSNotificationCenter.defaultCenter removeObserver:self];
    self.player.delegate = nil;
    [self.player stop];
    self.player = nil;
    [self.engine stop];
    if (self.tapInstalled) [self.engine.inputNode removeTapOnBus:0];
    self.engine = nil;
#if TARGET_OS_IOS
    if (self.sessionActive) {
        [AVAudioSession.sharedInstance setActive:NO withOptions:AVAudioSessionSetActiveOptionNotifyOthersOnDeactivation error:NULL];
    }
#endif
    // Clearing the owner can deallocate self. The callback must use only
    // values saved above, and must run after the native resources are gone.
    ActiveAudio = nil;
    completion(requestID, code);
}

@end

static TunviAudioOperation *BeginAudio(uint64_t requestID, TunviAudioCompletion completion) {
    if (requestID != atomic_load(&RequestedAudio)) return nil;
    if (ActiveAudio != nil) {
        completion(requestID, TunviAudioUnavailable);
        return nil;
    }
    TunviAudioOperation *op = [TunviAudioOperation new];
    op.requestID = requestID;
    op.completion = completion;
    ActiveAudio = op;
    return op;
}

void TunviAudioListen(uint64_t requestID, uint32_t rate, TunviAudioSamples samples, TunviAudioCompletion completion) {
    atomic_store(&RequestedAudio, requestID);
    dispatch_async(dispatch_get_main_queue(), ^{
        TunviAudioOperation *op = BeginAudio(requestID, completion);
        op.samples = samples;
        op.rate = rate;
        [op listen];
    });
}

void TunviAudioPlay(uint64_t requestID, const void *wav, size_t length, TunviAudioCompletion completion) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:wav length:length];
        atomic_store(&RequestedAudio, requestID);
        dispatch_async(dispatch_get_main_queue(), ^{
            [BeginAudio(requestID, completion) play:data];
        });
    }
}

void TunviAudioStop(uint64_t requestID) {
    uint64_t expected = requestID;
    atomic_compare_exchange_strong(&RequestedAudio, &expected, 0);
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ActiveAudio.requestID == requestID) [ActiveAudio finish:TunviAudioCanceled];
    });
}

#if TARGET_OS_OSX
static NSSavePanel *ActiveSavePanel;
static uint64_t ActiveSaveID;
static _Atomic uint64_t RequestedSave;

void TunviFileSave(uint64_t requestID, const char *name, const void *bytes, size_t length, TunviAudioCompletion completion) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:bytes length:length];
        NSString *fileName = @(name);
        atomic_store(&RequestedSave, requestID);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (requestID != atomic_load(&RequestedSave)) return;
            if (ActiveSavePanel != nil || NSApp.keyWindow == nil) {
                completion(requestID, TunviAudioUnavailable);
                return;
            }
            NSSavePanel *panel = [NSSavePanel savePanel];
            if (@available(macOS 11, *)) {
                UTType *type = [UTType typeWithFilenameExtension:fileName.pathExtension];
                if (type != nil) panel.allowedContentTypes = @[type];
            } else {
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                panel.allowedFileTypes = @[fileName.pathExtension];
#pragma clang diagnostic pop
            }
            panel.nameFieldStringValue = fileName;
            ActiveSavePanel = panel;
            ActiveSaveID = requestID;
            [panel beginSheetModalForWindow:NSApp.keyWindow completionHandler:^(NSModalResponse result) {
                ActiveSavePanel = nil;
                ActiveSaveID = 0;
                NSURL *destination = panel.URL;
                if (result != NSModalResponseOK || requestID != atomic_load(&RequestedSave)) {
                    completion(requestID, TunviAudioCanceled);
                    return;
                }
                dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                    if (requestID != atomic_load(&RequestedSave)) {
                        completion(requestID, TunviAudioCanceled);
                        return;
                    }
                    BOOL saved = [data writeToURL:destination options:NSDataWritingAtomic error:NULL];
                    completion(requestID, saved ? TunviAudioOK : TunviAudioUnavailable);
                });
            }];
        });
    }
}

void TunviFileCancelSave(uint64_t requestID) {
    uint64_t expected = requestID;
    atomic_compare_exchange_strong(&RequestedSave, &expected, 0);
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ActiveSaveID == requestID) [ActiveSavePanel cancel:nil];
    });
}
#endif
