//go:build windows

package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/otfabric/go-profinet/ethernet"
	"github.com/otfabric/go-profinet/l2"
	"github.com/otfabric/go-profinet/l2/npcap"
	"golang.org/x/sys/windows"
)

// A packet capture driver may keep wpcap.dll in a folder of its own under System32 instead of
// System32 itself, out of the DLL search path; go-profinet loads it by name (on first use). That
// folder goes first: a wpcap.dll in System32 may be an older driver's, left behind.
func init() {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return
	}
	dir := filepath.Join(sys, "Npcap")
	if _, err := os.Stat(filepath.Join(dir, "wpcap.dll")); err != nil {
		if _, err := os.Stat(filepath.Join(sys, "wpcap.dll")); err == nil {
			return
		}
		found, _ := filepath.Glob(filepath.Join(sys, "*", "wpcap.dll"))
		if len(found) == 0 {
			return
		}
		dir = filepath.Dir(found[0])
	}
	if err := windows.SetDllDirectory(dir); err != nil {
		log.Printf("wpcap.dll in %s: %v", dir, err)
	}
}

// Windows runs a process without a window (the tray app) as it sees fit: behind every program of
// normal priority, and on Windows 11 throttled (low clock, slow cores, coarse timers: "EcoQoS").
// A station's cyclic frames come late then, and the PLC ends the connection. The process asks for
// high priority, out of the throttling, and for 1 ms timers (best effort: older Windows lacks some);
// the interface's reader gets a thread of its own at time-critical priority.
func init() {
	if err := windows.SetPriorityClass(windows.CurrentProcess(), windows.HIGH_PRIORITY_CLASS); err != nil {
		log.Printf("process priority: %v", err)
	}
	if setInfo := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation"); setInfo.Find() == nil {
		const processPowerThrottling = 4 // (PROCESS_INFORMATION_CLASS)
		// EXECUTION_SPEED (Windows 10 1709 and later), IGNORE_TIMER_RESOLUTION (Windows 11), each off
		for _, control := range []uint32{0x1, 0x4} {
			state := struct{ version, control, state uint32 }{1, control, 0}
			_, _, _ = setInfo.Call(uintptr(windows.CurrentProcess()), processPowerThrottling, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
		}
	}
	if p := windows.NewLazySystemDLL("winmm.dll").NewProc("timeBeginPeriod"); p.Find() == nil {
		_, _, _ = p.Call(1)
	}
	setThreadPriority := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadPriority")
	raiseReader = func() {
		runtime.LockOSThread()  // (for good: the thread ends with the reader)
		const timeCritical = 15 // (THREAD_PRIORITY_TIME_CRITICAL)
		if setThreadPriority.Find() == nil {
			_, _, _ = setThreadPriority.Call(uintptr(windows.CurrentThread()), timeCritical)
		}
	}
}

// go-profinet looks an interface ("LAN") up among the Npcap devices by their description, the
// adapter's model, which an interface's name seldom matches (and "Ethernet" matches any Intel
// adapter); the device's name carries the adapter's GUID instead: \Device\NPF_{GUID}.
func init() {
	openPort = func(name string, promiscuous bool) (l2.Port, error) {
		ifi, err := net.InterfaceByName(name)
		if err != nil {
			return nil, err
		}
		guid, err := adapterGUID(ifi.Index)
		if err != nil {
			return nil, fmt.Errorf("interface %s: %w", name, err)
		}
		var mac ethernet.MAC // (none: npcap.Open refuses the zero MAC)
		copy(mac[:], ifi.HardwareAddr)
		dev := `\Device\NPF_` + guid
		// Promiscuous whenever the adapter allows it: go-profinet's Npcap port joins no multicast
		// group, and without it Npcap passes only the computer's own groups, not DCP's and LLDP's.
		p, err := npcap.Open(dev, npcap.Options{Promiscuous: true, MAC: mac})
		if err != nil && !promiscuous {
			p, err = npcap.Open(dev, npcap.Options{MAC: mac})
		}
		if err != nil {
			return nil, err
		}
		mtu := ifi.MTU
		if mtu <= 0 || mtu > 65535 { // (an adapter that tells none)
			mtu = p.MTU()
		}
		return &winPort{Port: p, name: name, mtu: mtu}, nil
	}
}

// winPort is an Npcap port with what go-profinet's lacks: the adapter's MTU (it takes 1500 for a
// device name) and its link state (a station reports a pulled cable, and says Hello when it is back).
type winPort struct {
	*npcap.Port
	name string
	mtu  int

	mu      sync.Mutex
	up      bool
	checked time.Time
}

func (p *winPort) MTU() int { return p.mtu }

// LinkUp asks Windows once a second at most: every station polls it every 50 ms, and an adapter
// query takes milliseconds.
func (p *winPort) LinkUp() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.checked) >= time.Second {
		ifi, err := net.InterfaceByName(p.name)
		p.up, p.checked = err == nil && ifi.Flags&net.FlagUp != 0, time.Now()
	}
	return p.up
}

// adapterGUID tells the GUID of the network adapter with the index (net.Interface.Index).
func adapterGUID(index int) (string, error) {
	for size := uint32(16 << 10); ; {
		b := make([]byte, size)
		aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, 0, 0, aa, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("GetAdaptersAddresses: %w", err)
		}
		for ; aa != nil; aa = aa.Next {
			i := aa.IfIndex
			if i == 0 { // (as net.Interfaces does)
				i = aa.Ipv6IfIndex
			}
			if int(i) == index {
				return windows.BytePtrToString(aa.AdapterName), nil
			}
		}
		return "", fmt.Errorf("no network adapter with index %d", index)
	}
}
