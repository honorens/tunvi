#pragma once

#include <stddef.h>
#include <stdint.h>

typedef enum {
    TunviServersLoad, TunviServersSave,
    TunviProfileImport, TunviClipboardRead, TunviProfileExport,
} TunviProfileOp;

typedef enum {
    TunviProfileOK, TunviProfileCanceled, TunviProfileUnavailable,
    TunviProfileInvalid, TunviProfileBusy,
    TunviProfileStorageError,
} TunviProfileCode;

typedef void (*TunviProfileCompletion)(uint64_t id, int32_t code, const void *bytes, size_t length);

enum { TunviServersMaxBytes = 1024 * 1024 };

// Copies the input before returning. Completion receives borrowed bytes:
// the UTF-8 server list or clipboard text, the selected file, or no data.
// Saving an empty server list erases the list. A selected file is not persisted.
// The name is the suggested file name of an export, otherwise NULL.
void TunviProfileRequest(uint64_t id, int32_t op, const char *name, const void *bytes, size_t length,
                         TunviProfileCompletion completion);

// Dismisses the matching document picker and discards any in-flight result.
// Does not undo a Keychain operation already explicitly requested by the user.
void TunviProfileCancel(uint64_t id);
