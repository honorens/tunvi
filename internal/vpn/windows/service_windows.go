package windows

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// ServiceName is the fixed SCM name for the installed LocalSystem service.
const ServiceName = "TunviVPN"

// RunService enters the SCM dispatcher. There is no interactive or elevated
// console mode and no command-line configuration.
func RunService() error {
	if len(os.Args) == 2 && os.Args[1] == uninstallArgument {
		return Uninstall()
	}
	if len(os.Args) != 1 {
		return errors.New("TunviVPN takes no other command-line arguments")
	}
	return svc.Run(ServiceName, ownerService{})
}

type ownerService struct{}

func (ownerService) Execute(args []string, requests <-chan svc.ChangeRequest, statuses chan<- svc.Status) (bool, uint32) {
	const (
		badInstallation = 1
		ipcFailure      = 2
		cleanupFailure  = 3
	)
	statuses <- svc.Status{State: svc.StartPending, WaitHint: uint32((adapterRemovalTime + 5*time.Second) / time.Millisecond)}
	if len(args) != 1 || !strings.EqualFold(args[0], ServiceName) {
		return true, badInstallation
	}
	if err := withVerifiedWintun(func(string) error { return nil }); err != nil {
		return true, badInstallation
	}
	owner, err := configuredOwner()
	if err != nil {
		return true, badInstallation
	}
	tunnel, closeOwner, err := newNativeOwner()
	if err != nil {
		return true, badInstallation
	}
	defer closeOwner()
	pipe, err := ownerPipe(owner)
	if err != nil {
		return true, ipcFailure
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- errors.Join(servePipe(ctx, pipe, owner, tunnel), win.CloseHandle(pipe))
	}()

	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	statuses <- running
	stop := func() vpn.Code {
		var progress uint32
		report := func() {
			progress++
			statuses <- svc.Status{State: svc.StopPending, WaitHint: 5000, CheckPoint: progress}
		}
		report()
		return tunnel.shutdown(report)
	}
	for {
		select {
		case <-done:
			if stop() == vpn.CodeCleanupFailed {
				return true, cleanupFailure
			}
			return true, ipcFailure
		case <-tunnel.broken:
			cancel()
			<-done
			return true, cleanupFailure // the recovery actions start it again
		case request, ok := <-requests:
			switch {
			case !ok || request.Cmd == svc.Stop || request.Cmd == svc.Shutdown:
				statuses <- svc.Status{State: svc.StopPending, WaitHint: 5000, CheckPoint: 1}
				cancel()
				err := <-done
				if stop() == vpn.CodeCleanupFailed {
					return true, cleanupFailure
				}
				if err != nil {
					return true, ipcFailure
				}
				return false, 0
			case request.Cmd == svc.Interrogate:
				statuses <- running
			}
		}
	}
}

func configuredOwner() (*win.SID, error) {
	services := win.StringToUTF16Ptr(`SYSTEM\CurrentControlSet\Services`)
	var servicesKey win.Handle
	if err := win.RegOpenKeyEx(win.HKEY_LOCAL_MACHINE, services, 0, win.KEY_READ, &servicesKey); err != nil {
		return nil, err
	}
	defer win.RegCloseKey(servicesKey)
	if err := checkRegistryACL(servicesKey); err != nil {
		return nil, err
	}
	serviceKey, err := openProtectedKey(servicesKey, ServiceName)
	if err != nil {
		return nil, err
	}
	defer win.RegCloseKey(serviceKey)
	key, err := openProtectedKey(serviceKey, "Parameters")
	if err != nil {
		return nil, err
	}
	defer win.RegCloseKey(key)

	// SID strings are bounded; no implicit expansion, unterminated values or
	// extra content after the one required NUL.
	sid, err := readServiceString(key, "OwnerSID")
	if err != nil {
		return nil, err
	}
	return parseOwnerSID(sid)
}

func openProtectedKey(parent win.Handle, name string) (_ win.Handle, err error) {
	return openProtectedKeyAccess(parent, name, win.KEY_READ)
}

func openProtectedKeyAccess(parent win.Handle, name string, access uint32) (_ win.Handle, err error) {
	const openLink = 0x00000008 // REG_OPTION_OPEN_LINK; inspect the key, never follow a link.
	var key win.Handle
	if err := win.RegOpenKeyEx(parent, win.StringToUTF16Ptr(name), openLink, access, &key); err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = win.RegCloseKey(key)
		}
	}()
	var size uint32
	if err := win.RegQueryValueEx(key, win.StringToUTF16Ptr("SymbolicLinkValue"), nil, nil, nil, &size); !errors.Is(err, win.ERROR_FILE_NOT_FOUND) {
		return 0, errors.New("registry link or unreadable service key")
	}
	if err := checkRegistryACL(key); err != nil {
		return 0, err
	}
	return key, nil
}

func checkRegistryACL(key win.Handle) error {
	sd, err := win.GetSecurityInfo(key, win.SE_REGISTRY_KEY, win.OWNER_SECURITY_INFORMATION|win.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return protectedObjectACL(sd, win.KEY_SET_VALUE|win.KEY_CREATE_SUB_KEY|win.KEY_CREATE_LINK|
		win.DELETE|win.WRITE_DAC|win.WRITE_OWNER|win.GENERIC_WRITE|win.GENERIC_ALL|win.MAXIMUM_ALLOWED)
}

func parseOwnerSID(text string) (*win.SID, error) {
	sid, err := win.StringToSid(text)
	if err != nil || !sid.IsValid() || sid.String() != text {
		return nil, errors.New("OwnerSID must be a canonical Windows account SID")
	}
	// Local/AD account SID (domain components + RID), or Entra account SID.
	// Reject well-known system accounts, service identities and logon SIDs.
	parts := strings.Split(text, "-")
	if len(parts) == 8 && (strings.HasPrefix(text, "S-1-5-21-") ||
		strings.HasPrefix(text, "S-1-12-1-")) {
		return sid, nil
	}
	return nil, errors.New("OwnerSID must identify a local, AD or Entra account")
}
