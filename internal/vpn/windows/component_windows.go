package windows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	win "golang.org/x/sys/windows"
)

const (
	serviceExe = "tunvi-windows-service.exe"
	dllName    = "wintun.dll"

	fileDeleteChild     = 0x40
	trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// loadWintun intentionally has no path or search override. The file and
// its directory chain are pinned open while checking and mapping the image.
func loadWintun() (win.Handle, error) {
	var module win.Handle
	err := withVerifiedWintun(func(path string) error {
		loadedModule, err := win.LoadLibraryEx(path, 0, win.LOAD_LIBRARY_SEARCH_SYSTEM32)
		if err != nil {
			return fmt.Errorf("load verified %s: %w", dllName, err)
		}
		var loaded [32768]uint16
		n, err := win.GetModuleFileName(loadedModule, &loaded[0], uint32(len(loaded)))
		if err != nil || n >= uint32(len(loaded)) || !sameComponentPath(win.UTF16ToString(loaded[:n]), path) {
			return errors.Join(errors.New("Wintun loaded an unexpected module path"), win.FreeLibrary(loadedModule))
		}
		module = loadedModule
		return nil
	})
	return module, err
}

// withVerifiedWintun can also validate a service installation without mapping
// the DLL or starting a driver. Any use of the path must complete in use.
func withVerifiedWintun(use func(path string) error) error {
	digest := wintunSHA256(runtime.GOARCH)
	if digest == "" {
		return errors.New("unsupported Wintun architecture")
	}
	var sessionID uint32
	user, err := win.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if err := win.ProcessIdToSessionId(win.GetCurrentProcessId(), &sessionID); err != nil {
		return err
	}
	if !user.User.Sid.IsWellKnown(win.WinLocalSystemSid) || sessionID != 0 {
		return errors.New("Wintun requires the isolated LocalSystem service")
	}

	programFiles, err := win.KnownFolderPath(win.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return fmt.Errorf("locate Program Files: %w", err)
	}
	serviceDir, err := protectedServiceDir(programFiles)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	wantExe := filepath.Join(serviceDir, serviceExe)
	if !sameComponentPath(exe, wantExe) {
		return errors.New("Wintun may only be loaded beside the installed Tunvi service")
	}

	// Walk top-down so a checked ancestor cannot be swapped while examining
	// its children or while the loader opens the verified path.
	var chain []string
	for dir := serviceDir; ; dir = filepath.Dir(dir) {
		chain = append(chain, dir)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		dir, err := openProtected(chain[i], true, i == len(chain)-1)
		if err != nil {
			return err
		}
		defer win.CloseHandle(dir)
	}
	service, err := openProtected(wantExe, false, false)
	if err != nil {
		return err
	}
	defer win.CloseHandle(service)
	// Windows DLL redirection (.local) can override even a full path.
	if _, err := os.Lstat(wantExe + ".local"); !errors.Is(err, os.ErrNotExist) {
		return errors.New("Wintun does not support service DLL redirection")
	}

	path := filepath.Join(serviceDir, dllName)
	handle, err := openProtected(path, false, false)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	if err := verifyComponent(file, digest); err != nil {
		return fmt.Errorf("verify %s: %w", dllName, err)
	}
	return use(path)
}

func protectedServiceDir(programFiles string) (string, error) {
	if !filepath.IsAbs(programFiles) || filepath.Clean(programFiles) != programFiles {
		return "", errors.New("Program Files must be an absolute, canonical installation path")
	}
	drive := filepath.VolumeName(programFiles)
	if len(drive) != 2 || drive[1] != ':' || len(programFiles) <= 3 ||
		strings.Contains(programFiles[2:], ":") {
		return "", errors.New("Program Files must be on a local drive")
	}
	root, err := win.UTF16PtrFromString(drive + `\`)
	if err != nil || win.GetDriveType(root) != win.DRIVE_FIXED {
		return "", errors.New("Program Files must be on a fixed drive")
	}
	return filepath.Join(programFiles, "Tunvi", "VPN"), nil
}

func sameComponentPath(actual, expected string) bool {
	return strings.EqualFold(strings.TrimPrefix(actual, `\\?\`), expected)
}

func openProtected(path string, directory, root bool) (win.Handle, error) {
	name, err := win.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	access := uint32(win.FILE_READ_ATTRIBUTES | win.READ_CONTROL)
	flags := uint32(win.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= win.FILE_FLAG_BACKUP_SEMANTICS
	} else {
		access |= win.GENERIC_READ
	}
	h, err := win.CreateFile(name, access, win.FILE_SHARE_READ, nil, win.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, fmt.Errorf("open protected path %q: %w", path, err)
	}
	if err := checkProtected(h, path, directory, root); err != nil {
		return 0, errors.Join(fmt.Errorf("reject path %q: %w", path, err), win.CloseHandle(h))
	}
	return h, nil
}

func checkProtected(h win.Handle, path string, directory, root bool) error {
	var info win.ByHandleFileInformation
	if err := win.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	attrs := info.FileAttributes
	if attrs&win.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		directory != (attrs&win.FILE_ATTRIBUTE_DIRECTORY != 0) ||
		(!directory && info.NumberOfLinks != 1) {
		return errors.New("unexpected file type, reparse point or hard link")
	}
	var canonical [32768]uint16
	n, err := win.GetFinalPathNameByHandle(h, &canonical[0], uint32(len(canonical)), 0)
	if err != nil {
		return err
	}
	if n >= uint32(len(canonical)) || !sameComponentPath(win.UTF16ToString(canonical[:n]), path) {
		return errors.New("filesystem path does not match the installation path")
	}
	if root {
		var flags uint32
		if err := win.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, nil, 0); err != nil {
			return err
		}
		if flags&win.FILE_PERSISTENT_ACLS == 0 {
			return errors.New("installation volume does not enforce ACLs")
		}
	}
	sd, err := win.GetSecurityInfo(h, win.SE_FILE_OBJECT, win.OWNER_SECURITY_INFORMATION|win.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return protectedACL(sd, root)
}

func trustedSID(sid *win.SID) bool {
	return sid != nil && (sid.IsWellKnown(win.WinLocalSystemSid) ||
		sid.IsWellKnown(win.WinBuiltinAdministratorsSid) ||
		sid.String() == trustedInstallerSID)
}

func protectedACL(sd *win.SECURITY_DESCRIPTOR, root bool) error {
	// Conservatively reject grants even if a deny ACE could neutralize
	// them. Ignore inherit-only ACEs: each descendant is checked itself.
	mutation := win.ACCESS_MASK(win.DELETE | win.WRITE_DAC | win.WRITE_OWNER |
		win.FILE_WRITE_ATTRIBUTES | win.FILE_WRITE_EA | fileDeleteChild |
		win.GENERIC_ALL | win.GENERIC_WRITE | win.MAXIMUM_ALLOWED)
	if !root {
		// A normal system-volume root lets users create unrelated folders.
		// That does not let them replace existing protected children.
		mutation |= win.FILE_WRITE_DATA | win.FILE_APPEND_DATA
	}
	return protectedObjectACL(sd, mutation)
}

func protectedObjectACL(sd *win.SECURITY_DESCRIPTOR, mutation win.ACCESS_MASK) error {
	owner, _, err := sd.Owner()
	if err != nil || !trustedSID(owner) {
		return errors.New("object owner is not trusted")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errors.New("object has no restrictive DACL")
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *win.ACCESS_ALLOWED_ACE
		if err := win.GetAce(dacl, uint32(i), &ace); err != nil {
			return err
		}
		if ace.Header.AceFlags&win.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == win.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != win.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported DACL entry")
		}
		if ace.Mask&mutation != 0 && !trustedSID((*win.SID)(unsafe.Pointer(&ace.SidStart))) {
			return errors.New("object grants modification to an untrusted principal")
		}
	}
	return nil
}
