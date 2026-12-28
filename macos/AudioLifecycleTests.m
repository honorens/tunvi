// Exercise the native main-queue teardown without accessing a microphone.
#import "../cmd/tunvi-app/audio_darwin.m"
#include <assert.h>
#include <stdlib.h>

static uint64_t completedID;
static int32_t completedCode;
static unsigned completions;

static void Completed(uint64_t requestID, int32_t code) {
    assert(ActiveAudio == nil);
    completedID = requestID;
    completedCode = code;
    ++completions;
}

static void Start(uint64_t requestID) {
    @autoreleasepool {
        atomic_store(&RequestedAudio, requestID);
        assert(BeginAudio(requestID, Completed) != nil);
    }
    // With the autorelease pool drained, ActiveAudio is the sole owner.
}

int main(void) {
    Start(1);
    TunviAudioStop(1);
    TunviAudioStop(1);
    dispatch_async(dispatch_get_main_queue(), ^{
        assert(completions == 1 && completedID == 1 && completedCode == TunviAudioCanceled);
        Start(2);
        TunviAudioStop(1); // A stale cancellation cannot affect a new operation.
        dispatch_async(dispatch_get_main_queue(), ^{
            assert(completions == 1 && [ActiveAudio requested]);
            TunviAudioStop(2);
            dispatch_async(dispatch_get_main_queue(), ^{
                assert(completions == 2 && completedID == 2 && completedCode == TunviAudioCanceled);
                assert(atomic_load(&RequestedAudio) == 0);
                exit(EXIT_SUCCESS);
            });
        });
    });
    dispatch_main();
}
