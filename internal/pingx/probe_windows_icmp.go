package pingx

import (
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIphlpapi         = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile  = modIphlpapi.NewProc("IcmpCreateFile")
	procIcmpCloseHandle = modIphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = modIphlpapi.NewProc("IcmpSendEcho")
)

type icmpHandle windows.Handle

func icmpCreateFile() (icmpHandle, error) {
	r1, _, e := procIcmpCreateFile.Call()
	if r1 == 0 {
		if e != nil && e != windows.ERROR_SUCCESS {
			return 0, e
		}
		return 0, errors.New("IcmpCreateFile failed")
	}
	return icmpHandle(r1), nil
}

func icmpClose(h icmpHandle) {
	_, _, _ = procIcmpCloseHandle.Call(uintptr(h))
}

type icmpEchoReply struct {
	Address       uint32
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          *byte
	Options       [8]byte
}

func icmpSendEcho(h icmpHandle, ip uint32, timeout time.Duration) (latencyMs int, err error) {
	// Minimal payload
	data := []byte("jms-ping")
	reply := make([]byte, 1024)

	r1, _, e := procIcmpSendEcho.Call(
		uintptr(h),
		uintptr(ip),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		0,
		uintptr(unsafe.Pointer(&reply[0])),
		uintptr(len(reply)),
		uintptr(uint32(timeout.Milliseconds())),
	)
	if r1 == 0 {
		if e != nil && e != windows.ERROR_SUCCESS {
			return 0, e
		}
		return 0, errors.New("icmp timeout")
	}

	rep := (*icmpEchoReply)(unsafe.Pointer(&reply[0]))
	if rep.Status != 0 {
		return 0, errors.New("icmp status non-zero")
	}
	return int(rep.RoundTripTime), nil
}
