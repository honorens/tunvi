package windows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// SetupArgument makes the app install the service and exit. Windows asks
	// for an administrator before it runs. The account that may use the
	// service follows as a second argument.
	SetupArgument = "-setup-vpn-service"

	uninstallArgument = "-uninstall"
	uninstallKey      = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\TunviVPN`

	directorySDDL = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"
	fileSDDL      = "O:BAG:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)"
	registrySDDL  = "O:BAG:BAD:P(A;;KA;;;SY)(A;;KA;;;BA)"

	serviceStopTime  = 40 * time.Second // includes the rollback of a tunnel
	serviceStartTime = adapterRemovalTime + 10*time.Second
)

var errElevation = errors.New("installing the VPN service needs an administrator")

// The archive is unpacked once per process, on the first question about it.
var embeddedPayload = sync.OnceValues(func() (payload, error) { return readPayload(embeddedArchive) })

// CurrentUser returns the account that a service would be installed for.
func CurrentUser() (string, error) {
	user, err := win.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

// Setup installs or updates the service for one account. It may be repeated
// after any interruption. Program Files protects the installed files; their
// content comes from the program that the administrator has approved.
func Setup(ownerSID string) error {
	if !win.GetCurrentProcessToken().IsElevated() {
		return errElevation
	}
	owner, err := parseOwnerSID(ownerSID)
	if err != nil {
		return err
	}
	files, err := embeddedPayload()
	if err != nil {
		return err
	}
	dir, release, err := openInstallation()
	if err != nil {
		return err
	}
	defer release()

	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	exe := filepath.Join(dir, serviceExe)
	s, err := openOwnService(m, exe)
	if err != nil {
		return err
	}
	if s != nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
	}
	for _, name := range installedFiles {
		if err := writeProtected(filepath.Join(dir, name), files[name]); err != nil {
			return fmt.Errorf("install %s: %w", name, err)
		}
	}
	if s == nil {
		s, err = m.CreateService(ServiceName, exe, mgr.Config{
			ServiceType: win.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal,
			DisplayName: "Tunvi VPN", Description: "Runs the VPN tunnel of the Tunvi app.",
		})
		if err != nil {
			return fmt.Errorf("register the service: %w", err)
		}
		defer s.Close()
	}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Second}, {Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
	}, 10*60); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if err := writeOwner(owner); err != nil {
		return fmt.Errorf("store the owner: %w", err)
	}
	if err := registerUninstall(exe); err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	return waitForService(s, svc.Running, serviceStartTime)
}

// Uninstall removes the service. Windows runs it from its list of apps.
func Uninstall() error {
	if !win.GetCurrentProcessToken().IsElevated() {
		_, err := runElevated(uninstallArgument)
		return err
	}
	dir, release, err := openInstallation()
	if err != nil {
		return err
	}
	defer release()
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	exe := filepath.Join(dir, serviceExe)
	s, err := openOwnService(m, exe)
	if err != nil {
		return err
	}
	if s != nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
		if unresolvedJournal() {
			return errors.New("the last tunnel was not cleaned up; restart Windows and try again")
		}
		if err := s.Delete(); err != nil && !errors.Is(err, win.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return err
		}
	}
	err = registry.DeleteKey(registry.LOCAL_MACHINE, uninstallKey)
	if errors.Is(err, registry.ErrNotExist) {
		err = nil
	}
	for _, path := range []string{filepath.Join(dir, noticesName), filepath.Join(dir, dllName), exe, dir, filepath.Dir(dir)} {
		err = errors.Join(err, removeSoon(path))
	}
	return err
}

// removeSoon deletes a file or an empty directory, at the latest when Windows
// starts again. This program itself may be the file. It gets another name first,
// so that the delayed removal cannot hit a service that is installed meanwhile.
func removeSoon(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if info, err := os.Lstat(path); err == nil && !info.IsDir() {
		id, err := win.GenerateGUID()
		if err != nil {
			return err
		}
		old := filepath.Join(filepath.Dir(path), "removed-"+id.String())
		if err := os.Rename(path, old); err != nil {
			return err
		}
		path = old
	}
	return win.MoveFileEx(win.StringToUTF16Ptr(path), nil, win.MOVEFILE_DELAY_UNTIL_REBOOT)
}

// openInstallation creates the protected directory and pins its ancestors
// while it is in use.
func openInstallation() (dir string, release func(), err error) {
	programFiles, err := win.KnownFolderPath(win.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", nil, err
	}
	dir, err = protectedServiceDir(programFiles)
	if err != nil {
		return "", nil, err
	}
	var pinned []win.Handle
	release = func() {
		for _, h := range pinned {
			_ = win.CloseHandle(h)
		}
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	pin := func(path string, root bool) error {
		h, err := openProtected(path, true, root)
		if err == nil {
			pinned = append(pinned, h)
		}
		return err
	}
	for _, path := range ancestors(programFiles) {
		if err = pin(path, filepath.Dir(path) == path); err != nil {
			return "", nil, err
		}
	}
	for _, path := range []string{filepath.Dir(dir), dir} {
		sa, saErr := securityAttributes(directorySDDL)
		if saErr != nil {
			return "", nil, saErr
		}
		if err = win.CreateDirectory(win.StringToUTF16Ptr(path), sa); err != nil && !errors.Is(err, win.ERROR_ALREADY_EXISTS) {
			return "", nil, err
		}
		if err = pin(path, false); err != nil {
			return "", nil, err // an existing directory of somebody else
		}
	}
	return dir, release, nil
}

// ancestors lists a directory and its parents, the root first.
func ancestors(dir string) []string {
	if parent := filepath.Dir(dir); parent != dir {
		return append(ancestors(parent), dir)
	}
	return []string{dir}
}

func securityAttributes(sddl string) (*win.SecurityAttributes, error) {
	sd, err := win.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	sa := &win.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

func writeProtected(path string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	sa, err := securityAttributes(fileSDDL)
	if err != nil {
		return err
	}
	h, err := win.CreateFile(win.StringToUTF16Ptr(path), win.GENERIC_WRITE, 0, sa, win.CREATE_NEW, win.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

// openOwnService returns nil if there is no service yet.
func openOwnService(m *mgr.Mgr, exe string) (*mgr.Service, error) {
	s, err := m.OpenService(ServiceName)
	if errors.Is(err, win.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	config, err := s.Config()
	if err == nil && (config.BinaryPathName != syscall.EscapeArg(exe) || config.ServiceStartName != "LocalSystem") {
		err = errors.New("another program uses the name of the service")
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func stopService(s *mgr.Service) error {
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, win.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("stop the service: %w", err)
	}
	return waitForService(s, svc.Stopped, serviceStopTime)
}

func waitForService(s *mgr.Service, want svc.State, limit time.Duration) error {
	for deadline := time.Now().Add(limit); ; time.Sleep(100 * time.Millisecond) {
		status, err := s.Query()
		if err != nil {
			return err
		}
		if status.State == want {
			return nil
		}
		if want == svc.Running && status.State == svc.Stopped {
			return fmt.Errorf("the service stopped with code %d/%d", status.Win32ExitCode, status.ServiceSpecificExitCode)
		}
		if time.Now().After(deadline) {
			return errors.New("the service did not answer in time")
		}
	}
}

const parametersKey = `SYSTEM\CurrentControlSet\Services\` + ServiceName + `\Parameters`

// writeOwner keeps other values: the service may still need its journal.
func writeOwner(owner *win.SID) error {
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, parametersKey, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer key.Close()
	sd, err := win.SecurityDescriptorFromString(registrySDDL)
	if err != nil {
		return err
	}
	admins, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := win.SetSecurityInfo(win.Handle(key), win.SE_REGISTRY_KEY,
		win.OWNER_SECURITY_INFORMATION|win.DACL_SECURITY_INFORMATION|win.PROTECTED_DACL_SECURITY_INFORMATION,
		admins, nil, dacl, nil); err != nil {
		return err
	}
	return key.SetStringValue("OwnerSID", owner.String())
}

func unresolvedJournal() bool {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, parametersKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	_, _, err = key.GetValue(journalName, nil)
	return !errors.Is(err, registry.ErrNotExist)
}

func registerUninstall(exe string) error {
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return errors.Join(
		key.SetStringValue("DisplayName", "Tunvi VPN"),
		key.SetStringValue("Publisher", "Tunvi"),
		key.SetStringValue("DisplayIcon", exe),
		key.SetStringValue("UninstallString", syscall.EscapeArg(exe)+" "+uninstallArgument),
		key.SetDWordValue("NoModify", 1),
		key.SetDWordValue("NoRepair", 1),
	)
}

type presence uint8

const (
	serviceMissing presence = iota
	serviceStopped
	serviceOutdated
	serviceReady
)

// installedService needs no administrator.
func installedService() presence {
	if state := registeredService(); state != serviceReady {
		return state
	}
	files, err := embeddedPayload()
	if err != nil {
		return serviceReady // nothing newer to offer
	}
	programFiles, err := win.KnownFolderPath(win.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return serviceOutdated
	}
	dir, err := protectedServiceDir(programFiles)
	if err != nil {
		return serviceOutdated
	}
	f, err := os.Open(filepath.Join(dir, serviceExe))
	if err != nil {
		return serviceOutdated
	}
	defer f.Close()
	if !files.matches(serviceExe, f) {
		return serviceOutdated
	}
	return serviceReady
}

// registeredService only asks the service manager.
func registeredService() presence {
	scm, err := win.OpenSCManager(nil, nil, win.SC_MANAGER_CONNECT)
	if err != nil {
		return serviceMissing
	}
	defer win.CloseServiceHandle(scm)
	s, err := win.OpenService(scm, win.StringToUTF16Ptr(ServiceName), win.SERVICE_QUERY_STATUS)
	if err != nil {
		return serviceMissing
	}
	defer win.CloseServiceHandle(s)
	var status win.SERVICE_STATUS
	if win.QueryServiceStatus(s, &status) != nil || status.CurrentState != win.SERVICE_RUNNING {
		return serviceStopped
	}
	return serviceReady
}

// The layout of SHELLEXECUTEINFOW on 64-bit Windows.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     win.HWND
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   win.Handle
	idList     uintptr
	class      *uint16
	classKey   win.Handle
	hotKey     uint32
	icon       win.Handle
	process    win.Handle
}

var shellExecuteEx = win.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// runElevated runs this program again after Windows has asked the person.
// It returns the exit code, or ERROR_CANCELLED if they refused.
func runElevated(args ...string) (uint32, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	parameters := ""
	for i, arg := range args {
		if i > 0 {
			parameters += " "
		}
		parameters += syscall.EscapeArg(arg)
	}
	const noCloseProcess, noAsync, noUI = 0x40, 0x100, 0x400
	info := shellExecuteInfo{
		mask: noCloseProcess | noAsync | noUI, window: win.GetForegroundWindow(),
		verb: win.StringToUTF16Ptr("runas"), file: win.StringToUTF16Ptr(exe), parameters: win.StringToUTF16Ptr(parameters),
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, err
	}
	if info.process == 0 {
		return 0, errElevation
	}
	defer win.CloseHandle(info.process)
	if _, err := win.WaitForSingleObject(info.process, win.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err = win.GetExitCodeProcess(info.process, &code)
	return code, err
}
