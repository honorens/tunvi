#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef enum {
    TunviCameraPermission, TunviCameraUnavailable,
} TunviCameraError;

// The luma plane is borrowed only during the callback.
typedef void (*TunviCameraFrame)(uint64_t id, void *luma, size_t width, size_t height, size_t stride);
typedef void (*TunviCameraFailure)(uint64_t id, int32_t code);

// Requests are asynchronous. Only request=true may prompt for authorization.
void TunviCameraStart(uint64_t id, bool request, TunviCameraFrame frame, TunviCameraFailure failure);
// Stops the matching stream without reporting a failure.
void TunviCameraStop(uint64_t id);

#ifdef __OBJC__
#include <TargetConditionals.h>
#if TARGET_OS_IOS
@class UIWindowScene;
// Called by the scene delegate on the main queue when interface orientation can change.
void TunviCameraSceneUpdated(UIWindowScene *scene);
#endif
#endif
