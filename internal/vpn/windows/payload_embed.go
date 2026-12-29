//go:build windows && tunvi_windows_vpn

package windows

import _ "embed"

// Built by scripts/windows-payload.sh for the architecture of the app.
//
//go:embed payload.zip
var embeddedArchive []byte
