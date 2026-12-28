#pragma once

#include <stdint.h>

typedef enum {
    TunviServersLoad, TunviServersSave,
    TunviProfileImportImage, TunviClipboardRead,
} TunviProfileOp;

typedef enum {
    TunviProfileOK, TunviProfileCanceled, TunviProfileUnavailable,
    TunviProfileInvalid, TunviProfileBusy,
    TunviProfileStorageError,
} TunviProfileCode;

typedef void (*TunviProfileCompletion)(uint64_t id, int32_t code, const char *text);

enum { TunviServersMaxBytes = 1024 * 1024 };

// Copies the text to save before returning. Completion is asynchronous and
// exactly once. The returned NUL-terminated UTF-8 text is borrowed only during
// the callback: the server list, the text on the clipboard, NULL if there is none, or an
// imported link.
// Saving an empty text erases the list. Image imports never save a profile or
// start the VPN.
void TunviProfileRequest(uint64_t id, int32_t op, const char *text, TunviProfileCompletion completion);

// Dismisses the matching import picker and discards any in-flight image result.
// Does not undo a Keychain operation already explicitly requested by the user.
void TunviProfileCancel(uint64_t id);
