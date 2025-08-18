package wintunInterface

import (
	"fmt"
	"log"
	"net"
	"os/exec"
	"reflect"
	"syscall"
	"time"
	"unsafe"
)

const (
	WINTUN_MAX_RING_SIZE = 0x400000 //4MB
	WINTUN_MIN_RING_SIZE = 0x20000  //128KB
	SOURCE_IP            = "192.168.23.23"
)

type WINTUN_ADAPTER_HANDLE uintptr
type WINTUN_SESSION_HANDLE uintptr

var (
	wintunDLL *syscall.DLL

	wintunCreateAdapter        *syscall.Proc
	wintunCloseAdapter         *syscall.Proc
	wintunStartSession         *syscall.Proc
	wintunEndSession           *syscall.Proc
	wintunReceivePacket        *syscall.Proc
	wintunReleaseReceivePacket *syscall.Proc
	wintunAllocateSendPacket   *syscall.Proc
	wintunSendPacket           *syscall.Proc
	wintunGetAdapterLUID       *syscall.Proc
)

func LoadRequiredDLLOptions() {
	wintunDLL, err := syscall.LoadDLL("wintun.dll")

	if err != nil {
		log.Fatal("Can't open dll file")
	}

	//load wintun functions
	wintunCreateAdapter = wintunDLL.MustFindProc("WintunCreateAdapter")
	wintunCloseAdapter = wintunDLL.MustFindProc("WintunCloseAdapter")
	wintunStartSession = wintunDLL.MustFindProc("WintunStartSession")
	wintunEndSession = wintunDLL.MustFindProc("WintunEndSession")
	wintunReceivePacket = wintunDLL.MustFindProc("WintunReceivePacket")
	wintunReleaseReceivePacket = wintunDLL.MustFindProc("WintunReleaseReceivePacket")
	wintunAllocateSendPacket = wintunDLL.MustFindProc("WintunAllocateSendPacket")
	wintunSendPacket = wintunDLL.MustFindProc("WintunSendPacket")
	//wintunGetAdapterLUID = wintunDLL.MustFindProc("WintunGetAdapterLuid")

}

func CreateWintunAdapter(adapterName string, adapterPoolName string, CustomGUID *syscall.GUID) (WINTUN_ADAPTER_HANDLE, error) {
	adapterNamePtr, _ := syscall.UTF16PtrFromString(adapterName)
	adapterPoolNamePtr, _ := syscall.UTF16PtrFromString(adapterPoolName)

	adapter1, _, err := wintunCreateAdapter.Call(
		uintptr(unsafe.Pointer(adapterPoolNamePtr)),
		uintptr(unsafe.Pointer(adapterNamePtr)),
		uintptr(unsafe.Pointer(CustomGUID)),
	)
	if adapter1 == 0 {
		return 0, fmt.Errorf("WintunCreateAdapter failed to run: %v", err)
	}

	return WINTUN_ADAPTER_HANDLE(adapter1), nil
}

func ReleaseAdapter(adapterID WINTUN_ADAPTER_HANDLE) error {
	resp, _, err := wintunCloseAdapter.Call(uintptr(adapterID))

	if resp == 0 {
		return fmt.Errorf("Error while closing adpater: %v", err)
	}
	return nil
}

func ConfigureAdapterIP(adapterName string, ipNet *net.IPNet) error {
	cmd := exec.Command("netsh", "interface", "ip", "set", "address", "name="+adapterName, "static", ipNet.IP.String(), net.IP(ipNet.Mask).String())

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to set IP address: %v \n %s", err, out)
	}

	//disable adapter don't know why

	cmd = exec.Command("netsh", "interface", "set", "interface", "name="+adapterName, "admin=disable")

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Failed to disable interface: %v\n%s", err, out)
	}

	cmd = exec.Command("netsh", "interface", "set", "interface", "name="+adapterName, "admin=enable")

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Failed to enable interface: %v\n%s", err, out)
	}

	log.Printf("Configured adapter '%s' with IP %s\n", adapterName, ipNet.String())
	return nil
}

func StartSession(adapterID WINTUN_ADAPTER_HANDLE, ringCapacity uint32) (WINTUN_SESSION_HANDLE, error) {
	resp, _, err := wintunStartSession.Call(
		uintptr(adapterID),
		uintptr(ringCapacity),
	)
	if resp == 0 {
		return 0, fmt.Errorf("Wintun session failed to start: %v", err)
	}

	return WINTUN_SESSION_HANDLE(resp), nil
}
func EndSession(session WINTUN_SESSION_HANDLE) {
	wintunEndSession.Call(uintptr(session))
}

func ReceivePacket(session WINTUN_SESSION_HANDLE, timeout time.Duration) ([]byte, error) {
	var packetSize uint32
	var packet []byte
	var resp uintptr
	var err error

	done := make(chan struct{})

	go func() {
		resp, _, err = wintunReceivePacket.Call(
			uintptr(session),
			uintptr(unsafe.Pointer(&packetSize)),
		)
		close(done)
	}()

	select {
	case <-done:
		if resp == 0 {
			return nil, fmt.Errorf("WintunReceivePacket error: %v", err)
		}
		hdr := (*reflect.SliceHeader)(unsafe.Pointer(&packet))

		hdr.Data = resp
		hdr.Len = int(packetSize)
		hdr.Cap = int(packetSize)

		copiedPacket := make([]byte, packetSize)
		copy(copiedPacket, packet)

		wintunReleaseReceivePacket.Call(uintptr(session), resp)
		return copiedPacket, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("WintunReceivePacket timed out after %v", timeout)
	}
}

func SendPacket(session WINTUN_SESSION_HANDLE, packet []byte) error {
	packetSize := uint32(len(packet))

	resp, _, err := wintunAllocateSendPacket.Call(
		uintptr(session),
		uintptr(packetSize),
	)

	if resp == 0 {
		return fmt.Errorf("WintunAllocateSendPacket failed: %v\n", err)
	}

	dst := (*[1 << 30]byte)(unsafe.Pointer(resp))[:packetSize:packetSize]

	copy(dst, packet)

	wintunSendPacket.Call(
		uintptr(session),
		resp,
	)
	return nil
}

func GetAdapterLUID(adapter WINTUN_ADAPTER_HANDLE) (uint64, error) {
	var luid uint64
	resp, _, err := wintunGetAdapterLUID.Call(
		uintptr(adapter),
		uintptr(unsafe.Pointer(&luid)),
	)

	if resp == 0 {
		return 0, fmt.Errorf("WintunGetAdapterLUID failed: %v\n", err)
	}
	return luid, nil
}

func GetWintunDLL() *syscall.DLL {
	return wintunDLL
}
