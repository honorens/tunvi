#pragma once

#include <stdint.h>

typedef enum {
    TunviProfileLoad, TunviProfileSave, TunviProfileDelete,
    TunviProfileImportImage, TunviProfileScanCamera,
} TunviProfileOp;

typedef enum {
    TunviProfileOK, TunviProfileCanceled, TunviProfileUnavailable,
    TunviProfileInvalid, TunviProfilePermissionDenied, TunviProfileBusy,
    TunviProfileStorageError,
} TunviProfileCode;

typedef void (*TunviProfileCompletion)(uint64_t id, int32_t code, const char *link);

// Copies a Save input before returning. Completion is asynchronous and exactly
// once. The returned NUL-terminated UTF-8 link is borrowed only during the
// callback. Successful loads with no saved profile, saves and deletes return
// NULL. Image and camera imports never save a profile or start the VPN.
void TunviProfileRequest(uint64_t id, int32_t op, const char *link, TunviProfileCompletion completion);

// Dismisses the matching import picker and discards any in-flight image result.
// Does not undo a Keychain operation already explicitly requested by the user.
void TunviProfileCancel(uint64_t id);
