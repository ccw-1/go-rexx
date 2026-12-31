//go:build zos

// Package zsys contains the small z/OS system-programming layer used by
// package rexx: SVC 8/9 module load, 31-bit calls with an AMODE switch,
// below-the-bar allocation, and EBCDIC conversion.
//
// The calling pattern follows go-recordio/v2/utils (Call31, Svc8, Malloc31,
// AtoE/EtoA). It is kept local so go-rexx has no external module dependency.
package zsys

import (
	"fmt"
	"runtime"
	"unsafe"
)

const (
	SysMalloc     = 0x56
	SysFree       = 0x59
	SysMemset     = 0xA3
	SysE2aL       = 0x6E3
	SysA2eL       = 0x741
	SysMalloc24   = 0x7FC
	SysMalloc31   = 0x7FD
	SysThreadMode = 0x791
)

const (
	Amode24 = 1
	Amode31 = 2
	Amode64 = 3
)

// Clib calls an LE library vector entry.
func Clib(off uintptr, parms ...uintptr) uintptr {
	return runtime.CallLeFuncByPtr(runtime.XplinkLibvec+off<<4, parms)
}

func Cfunc(fp uintptr, parms ...uintptr) uintptr {
	return runtime.CallLeFuncByPtr(fp, parms)
}

func ThreadAsciiMode()  { Clib(SysThreadMode, 1) }
func ThreadEbcdicMode() { Clib(SysThreadMode, 0) }

// ptr converts an address returned by the C runtime or the hardware to a
// pointer. The addresses point to non-Go memory, so the garbage collector
// never sees them; going through a pointer-typed load keeps go vet quiet
// without changing the generated value.
func ptr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

func Malloc31(size int) unsafe.Pointer {
	p := ptr(Cfunc(runtime.XplinkLibvec+SysMalloc31<<4, uintptr(size)))
	if p != nil {
		Cfunc(runtime.XplinkLibvec+SysMemset<<4, uintptr(p), 0, uintptr(size))
	}
	return p
}

func Malloc24(size int) unsafe.Pointer {
	p := ptr(Cfunc(runtime.XplinkLibvec+SysMalloc24<<4, uintptr(size)))
	if p != nil {
		Cfunc(runtime.XplinkLibvec+SysMemset<<4, uintptr(p), 0, uintptr(size))
	}
	return p
}

func Free(p unsafe.Pointer) {
	if p != nil {
		Cfunc(runtime.XplinkLibvec+SysFree<<4, uintptr(p))
	}
}

// EtoA converts an EBCDIC (IBM-1047) buffer to ASCII in place.
func EtoA(b []byte) {
	if len(b) == 0 {
		return
	}
	Cfunc(runtime.XplinkLibvec+SysE2aL<<4, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
}

// AtoE converts an ASCII buffer to EBCDIC (IBM-1047) in place.
func AtoE(b []byte) {
	if len(b) == 0 {
		return
	}
	Cfunc(runtime.XplinkLibvec+SysA2eL<<4, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
}

//go:nosplit
func svc8(r0 unsafe.Pointer, r1 uintptr) (rr0 unsafe.Pointer, rr1, rr15 uintptr)

//go:nosplit
func svc9(name unsafe.Pointer) (r15 uintptr)

//go:nosplit
func call31raw(entry, r0, r1, dsa uintptr) (rc uintptr)

// The runtime exports these two functions to packages that make blocking
// system calls. They tell the scheduler that the thread leaves Go code, so a
// long REXX service call does not hold up garbage collection or other
// stop-the-world phases.
//
//go:linkname entersyscall runtime.entersyscall
func entersyscall()

//go:linkname exitsyscall runtime.exitsyscall
func exitsyscall()

// call31 runs call31raw as a system call. Like syscall.Syscall, it must stay
// nosplit and call entersyscall directly so the runtime records this frame.
//
//go:nosplit
func call31(entry, r0, r1, dsa uintptr) uintptr {
	entersyscall()
	rc := call31raw(entry, r0, r1, dsa)
	exitsyscall()
	return rc
}

// Module is an MVS load module loaded with SVC 8. It lives below 16MB,
// matching the go-recordio/v2 LoadMod layout.
type Module struct {
	Name  [8]byte
	Entry uintptr
	R1    uintptr
	R13   unsafe.Pointer
	R15   uintptr
	Amode uintptr
	DSA   [192]byte
	mem   unsafe.Pointer
}

// Load loads a module by MVS name (1-8 characters, uppercase), pads the name
// with blanks, converts it to EBCDIC, and issues SVC 8.
func Load(name string) (*Module, error) {
	if len(name) == 0 || len(name) > 8 {
		return nil, fmt.Errorf("zsys: invalid module name %q", name)
	}
	p := (*Module)(Malloc24(int(unsafe.Sizeof(Module{}))))
	if p == nil {
		return nil, fmt.Errorf("zsys: Malloc24 failed for module %s", name)
	}
	p.mem = unsafe.Pointer(p)
	for i := range p.Name {
		p.Name[i] = ' '
	}
	copy(p.Name[:], name)
	AtoE(p.Name[:])
	r0, _, r15 := svc8(unsafe.Pointer(&p.Name[0]), 0x0000000080000000)
	p.R15 = r15 & 0xffffffff
	if p.R15 != 0 {
		Free(p.mem)
		return nil, fmt.Errorf("zsys: SVC 8 LOAD %s failed, R15=%#x", name, p.R15)
	}
	p.R13 = unsafe.Pointer(&p.DSA[0])
	raw := uintptr(r0)
	switch {
	case raw&1 == 1:
		p.Amode = Amode64
		p.Entry = raw &^ 1
	case raw&0x80000000 != 0:
		p.Amode = Amode31
		p.Entry = raw & 0x7fffffff
	default:
		p.Amode = Amode24
		p.Entry = raw & 0x7fffffff
	}
	return p, nil
}

func (p *Module) Free() {
	if p == nil || p.mem == nil {
		return
	}
	svc9(unsafe.Pointer(&p.Name[0]))
	Free(p.mem)
	p.mem = nil
}

// Call31 invokes the module entry point in AMODE 31 with R0, R1 and a
// caller-owned 144-byte DSA area. entry is normally p.Entry, but callers
// may pass any 31-bit entry address (for example an address from IRXEXTE).
func Call31(entry, r0, r1 uintptr, dsa unsafe.Pointer) uintptr {
	return call31(entry, r0, r1, uintptr(dsa))
}

// CallModule31 invokes a loaded module with R0 and R1.
func (p *Module) CallModule31(r0, r1 uintptr) uintptr {
	return call31(p.Entry, r0, r1, uintptr(p.R13))
}

// NewDSA allocates a 31-bit call save area.
func NewDSA() unsafe.Pointer { return Malloc31(192) }

// U32 returns the low 32 bits of a below-the-bar pointer.
func U32(p unsafe.Pointer) uint32 { return uint32(uintptr(p)) }

// Ptr returns a Go pointer from a 31-bit address.
func Ptr(a uint32) unsafe.Pointer { return ptr(uintptr(a)) }
