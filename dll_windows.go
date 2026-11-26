//go:build windows

package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/otfabric/go-profinet/ethernet"
	"github.com/otfabric/go-profinet/l2"
	"github.com/otfabric/go-profinet/l2/npcap"
	"golang.org/x/sys/windows"
)

// A packet capture driver may keep wpcap.dll in a folder of its own under System32 instead of
// System32 itself, out of the DLL search path; go-profinet loads it by name (on first use). The
// folder joins the search path here.
func init() {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(sys, "wpcap.dll")); err == nil {
		return
	}
	found, _ := filepath.Glob(filepath.Join(sys, "*", "wpcap.dll"))
	if len(found) == 0 {
		return
	}
	if err := windows.SetDllDirectory(filepath.Dir(found[0])); err != nil {
		log.Printf("wpcap.dll in %s: %v", filepath.Dir(found[0]), err)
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
		return npcap.Open(`\Device\NPF_`+guid, npcap.Options{Promiscuous: promiscuous, MAC: mac})
	}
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
