package windows

import (
	"testing"

	win "golang.org/x/sys/windows"
)

func TestProtectedACL(t *testing.T) {
	for _, tc := range []struct {
		name, sddl string
		root, ok   bool
	}{
		{"read only", "O:SYD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)", false, true},
		{"inherit only", "O:BAD:(A;;FA;;;BA)(A;OICIIO;FA;;;CO)", false, true},
		{"untrusted owner", "O:BUD:(A;;FA;;;SY)", false, false},
		{"absent DACL", "O:SY", false, false},
		{"null DACL", "O:SYD:NO_ACCESS_CONTROL", false, false},
		{"untrusted file write", "O:SYD:(A;;0x2;;;BU)", false, false},
		{"untrusted child delete", "O:SYD:(A;;0x40;;;AU)", true, false},
		{"untrusted DACL rewrite", "O:SYD:(A;;WD;;;AU)", false, false},
		{"root unrelated directory creation", "O:SYD:(A;;0x4;;;BU)", true, true},
		{"installation directory creation", "O:SYD:(A;;0x4;;;BU)", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := win.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			if err := protectedACL(sd, tc.root); (err == nil) != tc.ok {
				t.Fatalf("protectedACL: %v; want accepted=%t", err, tc.ok)
			}
		})
	}
}

func TestComponentPath(t *testing.T) {
	want := `C:\Program Files\Tunvi\VPN\wintun.dll`
	if !sameComponentPath(`\\?\c:\Program Files\Tunvi\VPN\WINTUN.DLL`, want) {
		t.Fatal("rejected normalized path")
	}
	for _, path := range []string{
		`wintun.dll`, `.\wintun.dll`, `D:\Program Files\Tunvi\VPN\wintun.dll`,
		`\\server\share\wintun.dll`, `C:\Users\public\wintun.dll`,
		`C:\PROGRA~1\Tunvi\VPN\wintun.dll`, want + ":other",
	} {
		if sameComponentPath(path, want) {
			t.Fatalf("accepted alternate path %q", path)
		}
	}
}
