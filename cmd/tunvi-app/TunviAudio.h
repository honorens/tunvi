#pragma once

#include <stddef.h>
#include <stdint.h>

typedef enum {
    TunviAudioOK,
    TunviAudioPermission,
    TunviAudioCanceled,
    TunviAudioUnavailable,
} TunviAudioCode;

typedef void (*TunviAudioCompletion)(uint64_t id, int32_t code);
// PCM is borrowed during the callback. Return zero if the receiver has stopped.
typedef int (*TunviAudioSamples)(uint64_t id, void *pcm, size_t length);

void TunviAudioListen(uint64_t id, uint32_t rate, TunviAudioSamples samples, TunviAudioCompletion completion);
// Copies the WAV before returning. The buffer is needed only for this call.
void TunviAudioPlay(uint64_t id, const void *wav, size_t length, TunviAudioCompletion completion);
void TunviAudioStop(uint64_t id);

#ifdef __APPLE__
#include <TargetConditionals.h>
#if TARGET_OS_OSX
// Copies the data and the suggested file name before returning.
void TunviFileSave(uint64_t id, const char *name, const void *data, size_t length, TunviAudioCompletion completion);
void TunviFileCancelSave(uint64_t id);
#endif
#endif
