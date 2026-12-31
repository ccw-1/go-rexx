//go:build zos

package rexx

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"github.com/ccw-1/go-rexx/internal/zsys"
)

const (
	irxExecFlagsCommand       = 0x80000000 // bit 0
	irxExecFlagsFunction      = 0x40000000 // bit 1
	irxExecFlagsSubroutine    = 0x20000000 // bit 2
	irxExecFlagsExtendedRC    = 0x10000000 // bit 3
	irxEvalNoResult           = int32(-0x80000000)
	instBlkHeaderLen          = 128
	instBlkVectorEntryLen     = 8
	evalBlkHeaderLen          = 16
	defaultEvalBlkSize        = 65536
	argSentinel               = uint64(0xffffffffffffffff)
	irxExecMaxArgsWithCommand = 1
)

// rexxMu serializes every REXX service call in the process. The services share
// one ENVBLOCK per address space, and each Session has a single call save area.
var rexxMu sync.Mutex

// tsoEnv records the TSO/E environment that the first successful New creates.
// IKJTSOEV fails with RC 16 when a REXX environment already exists, so later
// sessions, including one created after Close, reuse it. Guarded by rexxMu.
var tsoEnv struct {
	ready    bool
	cppl     uint32
	envBlock uint32
}

// Offsets in the ENVBLOCK and in the IRXEXTE vector of external entry points
// (irxenvb.h, irxexte.h).
const (
	envBlockIRXEXTE = 28
	exteIRXEXCOM    = 16
	exteIRXEXEC     = 20
	exteIRXRLT      = 36
	exteMinEntries  = 10 // the vector must reach the IRXRLT word
)

// Session holds the REXX entry points for one TSO/E environment. IRXEXEC,
// IRXEXCOM, and IRXRLT come from the IRXEXTE vector of the ENVBLOCK.
//
// New locks the calling goroutine to its OS thread until Close, and the
// goroutine that calls Close releases the lock. Methods may be called from any
// goroutine; calls are serialized. TSO/E resources that belong to the calling
// task, such as data sets allocated with ADDRESS TSO ALLOCATE, belong to the
// OS thread that ran the call. Keep such resources inside one exec, or call
// runtime.LockOSThread yourself.
type Session struct {
	opts Options
	dsa  unsafe.Pointer

	modTSOEV   *zsys.Module
	modIRXINIT *zsys.Module

	irxinit uintptr
	irxexec uintptr
	irxcom  uintptr
	irxrlt  uintptr

	cppl     uint32
	envBlock uint32
	closed   bool
}

// New creates a TSO/E environment with IKJTSOEV. IKJTSOEV must run before any
// REXX language processor environment exists in the address space; this call
// establishes the integrated environment in which ADDRESS TSO works. The
// environment lives until the task ends, so a later New, for example after
// Close, reuses it.
func New(opts Options) (*Session, error) {
	if opts.Host == "" {
		opts.Host = "TSO"
	}
	if len(opts.Host) > 8 {
		return nil, fmt.Errorf("rexx: host name %q exceeds 8 bytes", opts.Host)
	}
	if opts.WorkArea != 0 && opts.WorkArea < 0x1800 {
		return nil, fmt.Errorf("rexx: work area %d is smaller than 0x1800", opts.WorkArea)
	}

	rexxMu.Lock()
	defer rexxMu.Unlock()
	runtime.LockOSThread()

	s := &Session{opts: opts}
	s.dsa = zsys.NewDSA()
	if s.dsa == nil {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("rexx: cannot allocate 31-bit call save area")
	}

	var err error
	if tsoEnv.ready {
		s.cppl, s.envBlock = tsoEnv.cppl, tsoEnv.envBlock
	} else {
		if s.modTSOEV, err = zsys.Load("IKJTSOEV"); err != nil {
			s.cleanup()
			return nil, err
		}
		if err = s.initTSOEnv(); err != nil {
			s.cleanup()
			return nil, err
		}
		if s.modIRXINIT, err = zsys.Load("IRXINIT"); err != nil {
			s.cleanup()
			return nil, err
		}
		s.irxinit = s.modIRXINIT.Entry
		if err = s.findEnv(); err != nil {
			s.cleanup()
			return nil, err
		}
		tsoEnv.cppl, tsoEnv.envBlock, tsoEnv.ready = s.cppl, s.envBlock, true
	}
	if err = s.loadEntries(); err != nil {
		s.cleanup()
		return nil, err
	}
	return s, nil
}

// loadEntries reads the IRXEXEC, IRXEXCOM, and IRXRLT entry points from the
// IRXEXTE vector of the ENVBLOCK.
func (s *Session) loadEntries() error {
	vec := get32(zsys.Ptr(s.envBlock), envBlockIRXEXTE)
	if vec == 0 {
		return &Error{Op: "IRXEXTE", Msg: "ENVBLOCK has no vector of external entry points"}
	}
	if n := int32(get32(zsys.Ptr(vec), 0)); n < exteMinEntries {
		return &Error{Op: "IRXEXTE", Msg: fmt.Sprintf("vector has %d entries, need at least %d", n, exteMinEntries)}
	}
	entry := func(off int) uintptr { return uintptr(get32(zsys.Ptr(vec), off) & 0x7fffffff) }
	s.irxcom, s.irxexec, s.irxrlt = entry(exteIRXEXCOM), entry(exteIRXEXEC), entry(exteIRXRLT)
	if s.irxcom == 0 || s.irxexec == 0 || s.irxrlt == 0 {
		return &Error{Op: "IRXEXTE", Msg: "vector has a zero IRXEXEC, IRXEXCOM, or IRXRLT entry"}
	}
	return nil
}

func (s *Session) cleanup() {
	if s.modIRXINIT != nil {
		s.modIRXINIT.Free()
		s.modIRXINIT = nil
	}
	if s.modTSOEV != nil {
		s.modTSOEV.Free()
		s.modTSOEV = nil
	}
	if s.dsa != nil {
		zsys.Free(s.dsa)
		s.dsa = nil
	}
	if !s.closed {
		s.closed = true
		runtime.UnlockOSThread()
	}
}

// Close releases the loaded modules and the locked OS thread. IKJTSOEV's
// TSO/E environment and its REXX language processor environment live until
// the task ends; they are not terminated here, and a later New reuses them.
// Call Close from the goroutine that called New so its OS thread is unlocked.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	rexxMu.Lock()
	defer rexxMu.Unlock()
	if s.closed {
		return nil
	}
	s.cleanup()
	return nil
}

var errClosed = fmt.Errorf("rexx: session is closed")

func put32(p unsafe.Pointer, off int, v uint32) {
	b := unsafe.Slice((*byte)(p), off+4)
	binary.BigEndian.PutUint32(b[off:], v)
}

func get32(p unsafe.Pointer, off int) uint32 {
	b := unsafe.Slice((*byte)(p), off+4)
	return binary.BigEndian.Uint32(b[off:])
}

func put64(p unsafe.Pointer, off int, v uint64) {
	b := unsafe.Slice((*byte)(p), off+8)
	binary.BigEndian.PutUint64(b[off:], v)
}

func putBytes(p unsafe.Pointer, off int, b []byte) {
	copy(unsafe.Slice((*byte)(p), off+len(b))[off:], b)
}

func ebcdic(s string) []byte {
	b := make([]byte, len(s))
	copy(b, s)
	zsys.AtoE(b)
	return b
}

func ascii(b []byte) string {
	c := make([]byte, len(b))
	copy(c, b)
	zsys.EtoA(c)
	return string(c)
}

func padEBCDIC(s string, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	copy(b, s)
	zsys.AtoE(b)
	return b
}

// initTSOEnv calls IKJTSOEV with parm1..parm5. Parameter 5 returns CPPL.
func (s *Session) initTSOEnv() error {
	const nparams = 5
	block := zsys.Malloc31(nparams*4 + nparams*4)
	if block == nil {
		return fmt.Errorf("rexx: cannot allocate IKJTSOEV block")
	}
	defer zsys.Free(block)

	// Parameter values live at offset 0..19; the address list at 20..39.
	for i := 0; i < nparams; i++ {
		put32(block, i*4, 0)
		addr := uintptr(block) + uintptr(i*4)
		v := uint32(addr)
		if i == nparams-1 {
			v |= 0x80000000
		}
		put32(block, nparams*4+i*4, v)
	}
	r1 := uintptr(block) + uintptr(nparams*4)
	rc := int(s.modTSOEV.CallModule31(0, r1) & 0xffffffff)
	ret := int(int32(get32(block, 1*4)))
	reason := int(int32(get32(block, 2*4)))
	abend := int(int32(get32(block, 3*4)))
	cppl := get32(block, 4*4)
	if ret != 0 || rc != 0 {
		return &Error{Op: "IKJTSOEV", RC: ret, Reason: reason, Abend: abend,
			Msg: fmt.Sprintf("register 15=%d", rc)}
	}
	s.cppl = cppl
	return nil
}

// findEnv calls IRXINIT FINDENVB to get the current REXX environment block.
func (s *Session) findEnv() error {
	const nparams = 9
	block := zsys.Malloc31(256)
	if block == nil {
		return fmt.Errorf("rexx: cannot allocate IRXINIT block")
	}
	defer zsys.Free(block)

	fn := padEBCDIC("FINDENVB", 8)
	parmMod := padEBCDIC("", 8)
	// Store the EBCDIC function and blank module name in the same block.
	putBytes(block, 0, fn)
	putBytes(block, 8, parmMod)

	// Addresses to each parameter value. Parameter 1 is at 0, parameter 2 at
	// 8, and parameters 3..9 are fullwords starting at 16.
	valAddr := func(i int) uintptr {
		switch i {
		case 0:
			return uintptr(block) + 0
		case 1:
			return uintptr(block) + 8
		default:
			return uintptr(block) + 16 + uintptr(i-2)*4
		}
	}
	// Clear parameters 3..9.
	for i := 2; i < nparams; i++ {
		put32(block, 16+(i-2)*4, 0)
	}
	plistOff := 56
	for i := 0; i < nparams; i++ {
		v := uint32(valAddr(i))
		if i == nparams-1 {
			v |= 0x80000000
		}
		put32(block, plistOff+i*4, v)
	}
	rc := int(s.irxinitCall(0, uintptr(block)+uintptr(plistOff)) & 0xffffffff)
	env := get32(block, 16+(5-2)*4) // parameter 6
	reason := int(int32(get32(block, 16+(6-2)*4)))
	outrc := int(int32(get32(block, 16+(8-2)*4)))
	if rc != 0 && rc != 4 {
		if outrc != 0 {
			rc = outrc
		}
		return &Error{Op: "IRXINIT FINDENVB", RC: rc, Reason: reason}
	}
	if env == 0 {
		return &Error{Op: "IRXINIT FINDENVB", RC: rc, Reason: reason, Msg: "zero environment block"}
	}
	s.envBlock = env
	return nil
}

func (s *Session) irxinitCall(r0, r1 uintptr) uintptr {
	return zsys.Call31(s.irxinit, r0, r1, s.dsa)
}

// call31 calls a REXX service in AMODE 31 with R0=0.
func (s *Session) call31(entry, r1 uintptr) uintptr {
	return zsys.Call31(entry, 0, r1, s.dsa)
}

// Run executes an in-memory REXX exec in ADDRESS TSO command mode. arg is the
// single command argument string; pass "" for no argument.
func (s *Session) Run(source, arg string) (Result, error) {
	return s.execSource(source, arg, irxExecFlagsCommand|irxExecFlagsExtendedRC, 0)
}

// Exec runs an in-memory REXX exec with options for invocation mode, initial
// variables, and captured variables.
func (s *Session) Exec(source string, opts RunOptions) (Result, error) {
	var flags uint32 = irxExecFlagsExtendedRC
	switch opts.Invoke {
	case InvokeFunction:
		flags |= irxExecFlagsFunction
	case InvokeCommand:
		flags |= irxExecFlagsCommand
	default:
		flags |= irxExecFlagsSubroutine
	}
	for name := range opts.Vars {
		if !validVarName(name) {
			return Result{}, &Error{Op: "Exec", Msg: fmt.Sprintf("invalid variable name %q", name)}
		}
	}
	for _, name := range opts.Capture {
		if !validVarName(name) {
			return Result{}, &Error{Op: "Exec", Msg: fmt.Sprintf("invalid capture name %q", name)}
		}
	}
	for _, name := range opts.CaptureStems {
		if !validVarName(strings.TrimSuffix(rexxStemBase(name), ".")) {
			return Result{}, &Error{Op: "Exec", Msg: fmt.Sprintf("invalid stem name %q", name)}
		}
	}
	if len(opts.Vars) == 0 && len(opts.Capture) == 0 && len(opts.CaptureStems) == 0 {
		return s.execSource(source, opts.Arg, flags, opts.ResultSize)
	}
	if opts.Invoke == InvokeCommand {
		return Result{}, &Error{Op: "Exec", Msg: "InvokeCommand cannot be combined with Vars, Capture, or CaptureStems; the wrapper returns a non-numeric string"}
	}
	wrapped, specs := wrapSource(source, opts.Vars, opts.Capture, opts.CaptureStems)
	res, err := s.execSource(wrapped, opts.Arg, flags, opts.ResultSize)
	if err != nil {
		return res, err
	}
	if len(specs) > 0 && res.HasValue {
		vals, stems, ok := parseCapture(res.Value, specs)
		if !ok {
			return res, &Error{Op: "Exec capture", RC: 0,
				Msg: "malformed capture payload; the source probably ended with EXIT, which skips capture (res.Value holds the EXIT value)"}
		}
		res.Vars = vals
		res.Stems = stems
		// If the user source returned a value, restore it from the wrapper.
		if res.Vars["__GORX_HASRET__"] == "1" {
			res.Value = res.Vars["__GORX_RET__"]
			res.HasValue = true
		} else {
			res.Value = ""
			res.HasValue = false
		}
		delete(res.Vars, "__GORX_RET__")
		delete(res.Vars, "__GORX_HASRET__")
	}
	return res, nil
}

func validVarName(name string) bool {
	if name == "" || len(name) > 250 {
		return false
	}
	first := true
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '.' {
			if first || i == len(name)-1 {
				return false
			}
			continue
		}
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') || c == '@' || c == '#' || c == '$' || c == '_'
		if !ok {
			return false
		}
		if first && c >= '0' && c <= '9' {
			return false
		}
		first = false
	}
	return true
}

// rexxQuote returns a REXX expression for s. Control bytes (including
// newline, which would otherwise split the source record) become hex literals
// holding the EBCDIC byte, so they convert back to the same byte in Go.
func rexxQuote(s string) string {
	var parts []string
	var cur []byte
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, "'"+string(cur)+"'")
			cur = cur[:0]
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c < 0x20:
			flush()
			parts = append(parts, fmt.Sprintf("'%02X'x", ebcdic(string([]byte{c}))[0]))
		case c == '\'':
			cur = append(cur, '\'', '\'')
		default:
			cur = append(cur, c)
		}
	}
	flush()
	if len(parts) == 0 {
		return "''"
	}
	return strings.Join(parts, "||")
}

type captureSpec struct {
	name string
	stem bool
}

func rexxStemBase(name string) string {
	u := strings.ToUpper(name)
	if strings.HasSuffix(u, ".") {
		return u
	}
	return u + "."
}

func wrapSource(source string, vars map[string]string, capture, stems []string) (string, []captureSpec) {
	var b strings.Builder
	b.WriteString("/* REXX */\n")
	keys := make([]string, 0, len(vars))
	for name := range vars {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if !validVarName(name) {
			continue
		}
		fmt.Fprintf(&b, "%s = %s\n", name, rexxQuote(vars[name]))
	}
	b.WriteString("if arg(1, 'E') then call __GORX_MAIN arg(1)\n")
	b.WriteString("else call __GORX_MAIN\n")
	b.WriteString("if symbol('RESULT') = 'VAR' then do\n")
	b.WriteString("  __GORX_RET__ = RESULT\n")
	b.WriteString("  __GORX_HASRET__ = 1\n")
	b.WriteString("end\nelse do\n")
	b.WriteString("  __GORX_RET__ = ''\n")
	b.WriteString("  __GORX_HASRET__ = 0\n")
	b.WriteString("end\n")
	specs := []captureSpec{{name: "__GORX_HASRET__"}, {name: "__GORX_RET__"}}
	for _, name := range capture {
		if !validVarName(name) {
			continue
		}
		specs = append(specs, captureSpec{name: name})
	}
	for _, name := range stems {
		base := rexxStemBase(name)
		if !validVarName(strings.TrimSuffix(base, ".")) {
			continue
		}
		specs = append(specs, captureSpec{name: name, stem: true})
	}

	b.WriteString("__GORX_OUT = ''\n")
	for _, spec := range specs {
		if !spec.stem {
			name := strings.ToUpper(spec.name)
			fmt.Fprintf(&b, "if symbol('%s') = 'VAR' then do\n", name)
			fmt.Fprintf(&b, "  __GORX_V = value('%s')\n", name)
			fmt.Fprintf(&b, "  __GORX_OUT = __GORX_OUT || length(__GORX_V) || ':' || __GORX_V\n")
			b.WriteString("end\nelse __GORX_OUT = __GORX_OUT || '-1:'\n")
			continue
		}
		base := rexxStemBase(spec.name)
		countVar := base + "0"
		fmt.Fprintf(&b, "if symbol('%s') = 'VAR' then do\n", countVar)
		fmt.Fprintf(&b, "  __GORX_V = value('%s')\n", countVar)
		fmt.Fprintf(&b, "  __GORX_OUT = __GORX_OUT || length(__GORX_V) || ':' || __GORX_V\n")
		fmt.Fprintf(&b, "  do __GORX_I = 1 to __GORX_V\n")
		fmt.Fprintf(&b, "    if symbol('%s' || __GORX_I) = 'VAR' then do\n", base)
		fmt.Fprintf(&b, "      __GORX_V = value('%s' || __GORX_I)\n", base)
		fmt.Fprintf(&b, "      __GORX_OUT = __GORX_OUT || length(__GORX_V) || ':' || __GORX_V\n")
		fmt.Fprintf(&b, "    end\n")
		fmt.Fprintf(&b, "    else __GORX_OUT = __GORX_OUT || '-1:'\n")
		fmt.Fprintf(&b, "  end\n")
		b.WriteString("end\nelse __GORX_OUT = __GORX_OUT || '-1:'\n")
	}
	b.WriteString("return __GORX_OUT\n")
	b.WriteString("exit\n__GORX_MAIN:\n")
	b.WriteString(source)
	if !strings.HasSuffix(source, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("return\n")
	return b.String(), specs
}

func parseCapture(payload string, specs []captureSpec) (map[string]string, map[string][]string, bool) {
	vars := make(map[string]string)
	stems := make(map[string][]string)
	pos := 0
	readField := func() (val string, present bool, ok bool) {
		colon := strings.IndexByte(payload[pos:], ':')
		if colon < 0 {
			return "", false, false
		}
		colon += pos
		if colon == pos+2 && payload[pos] == '-' && payload[pos+1] == '1' {
			pos = colon + 1
			return "", false, true
		}
		n := 0
		for i := pos; i < colon; i++ {
			c := payload[i]
			if c < '0' || c > '9' {
				return "", false, false
			}
			n = n*10 + int(c-'0')
		}
		pos = colon + 1
		if pos+n > len(payload) {
			return "", false, false
		}
		v := payload[pos : pos+n]
		pos += n
		return v, true, true
	}
	for _, spec := range specs {
		if !spec.stem {
			val, present, ok := readField()
			if !ok {
				return nil, nil, false
			}
			if present {
				vars[spec.name] = val
			}
			continue
		}
		countStr, present, ok := readField()
		if !ok {
			return nil, nil, false
		}
		if !present {
			continue
		}
		count := 0
		for i := 0; i < len(countStr); i++ {
			if countStr[i] < '0' || countStr[i] > '9' {
				return nil, nil, false
			}
			count = count*10 + int(countStr[i]-'0')
		}
		vals := make([]string, 0, count)
		for i := 0; i < count; i++ {
			v, _, ok := readField()
			if !ok {
				return nil, nil, false
			}
			vals = append(vals, v)
		}
		stems[spec.name] = vals
	}
	return vars, stems, true
}

// evalBlockSize returns the EVALBLOCK size for a ResultSize option: the
// default for zero, otherwise the value rounded up to a multiple of 8.
func evalBlockSize(n int) (int, error) {
	const maxSize = 0x7ffffff0
	switch {
	case n == 0:
		return defaultEvalBlkSize, nil
	case n < 0 || n > maxSize:
		return 0, &Error{Op: "Exec", Msg: fmt.Sprintf("invalid ResultSize %d", n)}
	}
	return (n + 7) &^ 7, nil
}

func (s *Session) execSource(source, arg string, flags uint32, resultSize int) (Result, error) {
	rexxMu.Lock()
	defer rexxMu.Unlock()
	if s.closed {
		return Result{}, errClosed
	}
	evalSize, err := evalBlockSize(resultSize)
	if err != nil {
		return Result{}, err
	}
	// Convert source lines to EBCDIC records below the 2GB line.
	src := strings.ReplaceAll(source, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	// Drop a trailing empty line produced by a final newline; an empty line
	// in the middle is still a record.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		lines = []string{""}
	}

	records := make([]unsafe.Pointer, len(lines))
	recordLens := make([]uint32, len(lines))
	defer func() {
		for _, p := range records {
			zsys.Free(p)
		}
	}()
	for i, line := range lines {
		b := ebcdic(line)
		p := zsys.Malloc31(max(len(b), 1)) // malloc(0) can return NULL
		if p == nil {
			return Result{}, fmt.Errorf("rexx: cannot allocate source record")
		}
		copy(unsafe.Slice((*byte)(p), len(b)), b)
		records[i] = p
		recordLens[i] = uint32(len(b))
	}

	// Vector of records: each entry is address (4) and length (4).
	vec := zsys.Malloc31(len(records) * instBlkVectorEntryLen)
	if vec == nil {
		return Result{}, fmt.Errorf("rexx: cannot allocate INSTBLK vector")
	}
	defer zsys.Free(vec)
	for i := range records {
		put32(vec, i*8, zsys.U32(records[i]))
		put32(vec, i*8+4, recordLens[i])
	}

	// INSTBLK header: 128 bytes.
	inst := zsys.Malloc31(instBlkHeaderLen)
	if inst == nil {
		return Result{}, fmt.Errorf("rexx: cannot allocate INSTBLK")
	}
	defer zsys.Free(inst)
	putBytes(inst, 0, ebcdic("IRXINSTB"))
	put32(inst, 8, instBlkHeaderLen)
	put32(inst, 12, 0)
	put32(inst, 16, zsys.U32(vec))
	put32(inst, 20, uint32(len(records)*instBlkVectorEntryLen))
	putBytes(inst, 24, padEBCDIC("", 8)) // MEMBER
	putBytes(inst, 32, padEBCDIC("", 8)) // DDNAME
	putBytes(inst, 40, padEBCDIC(s.opts.Host, 8))
	put32(inst, 48, 0)
	put32(inst, 52, 0)
	putBytes(inst, 56, padEBCDIC("", 54))
	put32(inst, 112, 0)
	put32(inst, 116, 0)

	// Argument vector: address/length pairs plus X'FFFFFFFFFFFFFFFF'.
	var argBlock unsafe.Pointer
	if arg != "" {
		argBlock = zsys.Malloc31(16)
	} else {
		argBlock = zsys.Malloc31(8)
	}
	if argBlock == nil {
		return Result{}, fmt.Errorf("rexx: cannot allocate argument vector")
	}
	defer zsys.Free(argBlock)
	if arg != "" {
		ab := ebcdic(arg)
		argBuf := zsys.Malloc31(len(ab))
		if argBuf == nil {
			return Result{}, fmt.Errorf("rexx: cannot allocate argument")
		}
		defer zsys.Free(argBuf)
		copy(unsafe.Slice((*byte)(argBuf), len(ab)), ab)
		put32(argBlock, 0, zsys.U32(argBuf))
		put32(argBlock, 4, uint32(len(ab)))
		put64(argBlock, 8, argSentinel)
	} else {
		put64(argBlock, 0, argSentinel)
	}

	// EVALBLOCK: header + data, EVSIZE in doublewords.
	eval := zsys.Malloc31(evalSize)
	if eval == nil {
		return Result{}, fmt.Errorf("rexx: cannot allocate %d byte EVALBLOCK", evalSize)
	}
	defer zsys.Free(eval)
	put32(eval, 0, 0)
	put32(eval, 4, uint32(evalSize/8))
	put32(eval, 8, 0)
	put32(eval, 12, 0)

	// Optional work area pointer/length pair.
	var workParm unsafe.Pointer
	if s.opts.WorkArea != 0 {
		workParm = zsys.Malloc31(8)
		if workParm == nil {
			return Result{}, fmt.Errorf("rexx: cannot allocate IRXEXEC work parameter")
		}
		defer zsys.Free(workParm)
		wa := zsys.Malloc31(s.opts.WorkArea)
		if wa == nil {
			return Result{}, fmt.Errorf("rexx: cannot allocate IRXEXEC work area")
		}
		defer zsys.Free(wa)
		put32(workParm, 0, zsys.U32(wa))
		put32(workParm, 4, uint32(s.opts.WorkArea))
	}

	// IRXEXEC parameter list (10 pointers, last address has high bit set).
	// Values are stored in a contiguous block: 10 addresses at offset 0..39,
	// fullword parameters at 40..79.
	params := zsys.Malloc31(10*4 + 10*4)
	if params == nil {
		return Result{}, fmt.Errorf("rexx: cannot allocate IRXEXEC parameters")
	}
	defer zsys.Free(params)
	vals := uintptr(params) + 40
	plist := uintptr(params)
	for i := 0; i < 10; i++ {
		put32(params, 40+i*4, 0)
	}
	// p1 EXECBLK = 0, p2 ARG, p3 FLAGS, p4 INSTBLK, p5 CPPL, p6 EVAL,
	// p7 WORKPAIR, p8 USERFIELD, p9 ENVBLOCK, p10 RC.
	put32(params, 40+0*4, 0)
	put32(params, 40+1*4, zsys.U32(argBlock))
	put32(params, 40+2*4, flags)
	put32(params, 40+3*4, zsys.U32(inst))
	put32(params, 40+4*4, s.cppl)
	put32(params, 40+5*4, zsys.U32(eval))
	if workParm != nil {
		put32(params, 40+6*4, zsys.U32(workParm))
	}
	put32(params, 40+7*4, 0)
	put32(params, 40+8*4, s.envBlock)
	put32(params, 40+9*4, 0)
	for i := 0; i < 10; i++ {
		v := uint32(vals) + uint32(i*4)
		if i == 9 {
			v |= 0x80000000
		}
		put32(params, i*4, v)
	}

	rc := int(s.call31(s.irxexec, plist) & 0xffffffff)
	rcParam := int(int32(get32(params, 40+9*4)))
	if rcParam != 0 {
		rc = rcParam
	}
	res := Result{RC: rc}
	if rc >= 20001 && rc <= 20099 {
		res.SyntaxError = rc
		return res, &Error{Op: "IRXEXEC", RC: rc, Msg: "REXX syntax error"}
	}
	if rc != 0 {
		return res, &Error{Op: "IRXEXEC", RC: rc}
	}
	evlen := int32(get32(eval, 8))
	switch {
	case evlen == 0:
		res.Value = ""
		res.HasValue = true
	case evlen == irxEvalNoResult:
		res.HasValue = false
	case evlen < 0:
		// The EVALBLOCK was too small. IRXEXEC keeps the result, and IRXRLT
		// GETRLT copies it into a larger EVALBLOCK.
		val, err := s.getResult(int(-int64(evlen)))
		if err != nil {
			return res, err
		}
		res.Value = val
		res.HasValue = true
	default:
		data := unsafe.Slice((*byte)(eval), evalBlkHeaderLen+int(evlen))[evalBlkHeaderLen:]
		res.Value = ascii(data)
		res.HasValue = true
	}
	return res, nil
}

// getResult calls IRXRLT GETRLT to fetch the result of the last exec into an
// EVALBLOCK whose data area holds need bytes. The caller holds rexxMu.
func (s *Session) getResult(need int) (string, error) {
	const maxData = 0x7fffff00
	if need <= 0 || need > maxData {
		return "", &Error{Op: "IRXRLT", Msg: fmt.Sprintf("invalid result length %d", need)}
	}
	size := (evalBlkHeaderLen + need + 7) &^ 7
	eval := zsys.Malloc31(size)
	if eval == nil {
		return "", fmt.Errorf("rexx: cannot allocate %d byte EVALBLOCK for the result", size)
	}
	defer zsys.Free(eval)
	put32(eval, 0, 0)
	put32(eval, 4, uint32(size/8))
	put32(eval, 8, 0)
	put32(eval, 12, 0)

	// Block layout: 0 function, 8 EVALBLOCK address, 12 length (unused by
	// GETRLT), 16 ENVBLOCK, 20 return code, 24 address list (5 entries).
	blk := zsys.Malloc31(64)
	if blk == nil {
		return "", fmt.Errorf("rexx: cannot allocate IRXRLT parameters")
	}
	defer zsys.Free(blk)
	putBytes(blk, 0, padEBCDIC("GETRLT", 8))
	put32(blk, 8, zsys.U32(eval))
	put32(blk, 12, 0)
	put32(blk, 16, s.envBlock)
	put32(blk, 20, 0)
	base := zsys.U32(blk)
	for i, off := range []uint32{0, 8, 12, 16, 20} {
		v := base + off
		if i == 4 {
			v |= 0x80000000
		}
		put32(blk, 24+i*4, v)
	}
	rc := int(int32(s.call31(s.irxrlt, uintptr(base)+24) & 0xffffffff))
	if outRC := int(int32(get32(blk, 20))); outRC != 0 {
		rc = outRC
	}
	if rc != 0 {
		return "", &Error{Op: "IRXRLT", RC: rc}
	}
	evlen := int32(get32(eval, 8))
	if evlen < 0 {
		return "", &Error{Op: "IRXRLT", Msg: fmt.Sprintf("result needs %d bytes but the EVALBLOCK holds %d", -int64(evlen), size-evalBlkHeaderLen)}
	}
	data := unsafe.Slice((*byte)(eval), evalBlkHeaderLen+int(evlen))[evalBlkHeaderLen:]
	return ascii(data), nil
}

// IRXEXCOM shared-variable block layout (32 bytes).
const shvBlockLen = 32

// SHVRET bits that report a failed request (irxshv.h). IRXEXCOM returns RC 0
// when it processed the whole chain, so a bad name or function code appears
// only in the block. SHVNEWV (0x01), SHVLVAR (0x02), and SHVTRUNC (0x04) are
// not failures and the callers handle them.
const (
	shvBadName = 0x08 // SHVBADN
	shvBadFunc = 0x80 // SHVBADF
)

// shvError converts the SHVRET byte of one SHVBLOCK to an error.
func shvError(op string, ret byte) error {
	switch {
	case ret&shvBadName != 0:
		return &Error{Op: op, RC: int(ret), Msg: "invalid variable name (SHVBADN)"}
	case ret&shvBadFunc != 0:
		return &Error{Op: op, RC: int(ret), Msg: "invalid function code (SHVBADF)"}
	}
	return nil
}

// varRequest performs one single-block IRXEXCOM request.
func (s *Session) varRequest(code byte, name string, value string, find bool) (out string, found bool, trunc bool, err error) {
	rexxMu.Lock()
	defer rexxMu.Unlock()
	if s.closed {
		return "", false, false, errClosed
	}
	blk := zsys.Malloc31(shvBlockLen)
	if blk == nil {
		return "", false, false, fmt.Errorf("rexx: cannot allocate SHVBLOCK")
	}
	defer zsys.Free(blk)

	nb := ebcdic(name)
	nameBuf := zsys.Malloc31(len(nb))
	if nameBuf == nil {
		return "", false, false, fmt.Errorf("rexx: cannot allocate variable name")
	}
	defer zsys.Free(nameBuf)
	copy(unsafe.Slice((*byte)(nameBuf), len(nb)), nb)

	var vb []byte
	var valBuf unsafe.Pointer
	if code == 'F' {
		vb = make([]byte, 4096)
	} else if code == 'S' {
		vb = ebcdic(value)
	}
	if vb != nil {
		valBuf = zsys.Malloc31(len(vb) + 1)
		if valBuf == nil {
			return "", false, false, fmt.Errorf("rexx: cannot allocate variable value")
		}
		defer func() {
			if valBuf != nil {
				zsys.Free(valBuf)
			}
		}()
		if code == 'S' {
			copy(unsafe.Slice((*byte)(valBuf), len(vb)), vb)
		}
	}

	for {
		put32(blk, 0, 0) // SHVNEXT
		put32(blk, 4, 0) // SHVUSER
		b := unsafe.Slice((*byte)(blk), shvBlockLen)
		b[8] = ebcdic(string(code))[0] // SHVCODE
		b[9] = 0                       // SHVRET
		put32(blk, 12, uint32(len(vb)))
		put32(blk, 16, zsys.U32(nameBuf))
		put32(blk, 20, uint32(len(nb)))
		if valBuf != nil {
			put32(blk, 24, zsys.U32(valBuf))
			put32(blk, 28, uint32(len(vb)))
		} else {
			put32(blk, 24, 0)
			put32(blk, 28, 0)
		}

		// IRXEXCOM parameter block (64 bytes):
		// 0..7   "IRXEXCOM"
		// 8..11  shared p2/p3 zero fullword
		// 12..15 environment block
		// 16..19 return code
		// 20..43 six-entry address list
		params := zsys.Malloc31(64)
		if params == nil {
			return "", false, false, fmt.Errorf("rexx: cannot allocate IRXEXCOM parameters")
		}
		putBytes(params, 0, ebcdic("IRXEXCOM"))
		put32(params, 8, 0)
		put32(params, 12, s.envBlock)
		put32(params, 16, 0)
		base := uint32(uintptr(params))
		plist := uintptr(params) + 20
		put32(params, 20+0*4, base+0)
		put32(params, 20+1*4, base+8)
		put32(params, 20+2*4, base+8)
		put32(params, 20+3*4, zsys.U32(blk))
		put32(params, 20+4*4, base+12)
		put32(params, 20+5*4, base+16|0x80000000)

		prc := int(int32(s.call31(s.irxcom, plist) & 0xffffffff))
		outRC := int(int32(get32(params, 16)))
		if outRC != 0 {
			prc = outRC
		}
		retByte := unsafe.Slice((*byte)(blk), shvBlockLen)[9]
		zsys.Free(params)
		if prc != 0 {
			return "", false, false, &Error{Op: "IRXEXCOM", RC: prc}
		}
		if err := shvError("IRXEXCOM", retByte); err != nil {
			return "", false, false, err
		}
		trunc = retByte&0x04 != 0
		newVal := retByte&0x01 != 0
		found = !newVal
		if code == 'F' {
			l := int(get32(blk, 28))
			if trunc && l > len(vb) {
				vb = make([]byte, l)
				zsys.Free(valBuf)
				valBuf = zsys.Malloc31(l + 1)
				if valBuf == nil {
					return "", false, false, fmt.Errorf("rexx: cannot allocate variable value")
				}
				continue
			}
			if l > len(vb) {
				l = len(vb)
			}
			if !found {
				return "", false, trunc, nil
			}
			data := append([]byte(nil), unsafe.Slice((*byte)(valBuf), l)...)
			return ascii(data), true, trunc, nil
		}
		return "", found, trunc, nil
	}
}

// VarFetch reads a REXX variable with IRXEXCOM. It is valid while a REXX
// exec is active and enabled for variable access, for example from an
// external function/subroutine called by the exec.
func (s *Session) VarFetch(name string) (string, bool, error) {
	v, found, _, err := s.varRequest('F', name, "", true)
	return v, found, err
}

// VarSet sets a REXX variable with IRXEXCOM.
func (s *Session) VarSet(name, value string) error {
	_, _, _, err := s.varRequest('S', name, value, false)
	return err
}

// VarDrop drops a REXX variable with IRXEXCOM.
func (s *Session) VarDrop(name string) error {
	_, _, _, err := s.varRequest('D', name, "", false)
	return err
}

// VarList enumerates all variables using IRXEXCOM fetch-next (N).
func (s *Session) VarList() (map[string]string, error) {
	rexxMu.Lock()
	defer rexxMu.Unlock()
	if s.closed {
		return nil, errClosed
	}
	out := make(map[string]string)
	for {
		blk := zsys.Malloc31(shvBlockLen)
		nameBuf := zsys.Malloc31(256)
		valBuf := zsys.Malloc31(8192)
		params := zsys.Malloc31(64)
		if blk == nil || nameBuf == nil || valBuf == nil || params == nil {
			zsys.Free(blk)
			zsys.Free(nameBuf)
			zsys.Free(valBuf)
			zsys.Free(params)
			return nil, fmt.Errorf("rexx: cannot allocate fetch-next blocks")
		}
		put32(blk, 0, 0)
		put32(blk, 4, 256) // SHVUSER = name buffer length for N
		b := unsafe.Slice((*byte)(blk), shvBlockLen)
		b[8] = ebcdic("N")[0]
		b[9] = 0
		put32(blk, 12, 8192)
		put32(blk, 16, zsys.U32(nameBuf))
		put32(blk, 24, zsys.U32(valBuf))
		put32(blk, 28, 0)

		putBytes(params, 0, ebcdic("IRXEXCOM"))
		put32(params, 8, 0)
		put32(params, 12, s.envBlock)
		put32(params, 16, 0)
		base := uint32(uintptr(params))
		plist := uintptr(params) + 20
		put32(params, 20+0*4, base+0)
		put32(params, 20+1*4, base+8)
		put32(params, 20+2*4, base+8)
		put32(params, 20+3*4, zsys.U32(blk))
		put32(params, 20+4*4, base+12)
		put32(params, 20+5*4, base+16|0x80000000)

		rc := int(int32(s.call31(s.irxcom, plist) & 0xffffffff))
		outRC := int(int32(get32(params, 16)))
		if outRC != 0 {
			rc = outRC
		}
		retByte := unsafe.Slice((*byte)(blk), shvBlockLen)[9]
		nameLen := int(get32(blk, 20))
		valLen := int(get32(blk, 28))
		if nameLen > 256 {
			nameLen = 256
		}
		if valLen > 8192 {
			valLen = 8192
		}
		var name, val string
		if retByte&0x02 == 0 {
			name = ascii(append([]byte(nil), unsafe.Slice((*byte)(nameBuf), nameLen)...))
			val = ascii(append([]byte(nil), unsafe.Slice((*byte)(valBuf), valLen)...))
		}
		zsys.Free(blk)
		zsys.Free(nameBuf)
		zsys.Free(valBuf)
		zsys.Free(params)
		if rc != 0 {
			return out, &Error{Op: "IRXEXCOM N", RC: rc}
		}
		if err := shvError("IRXEXCOM N", retByte); err != nil {
			return out, err
		}
		if retByte&0x02 != 0 {
			break
		}
		if retByte&0x04 != 0 {
			return out, &Error{Op: "IRXEXCOM N", Msg: "variable name or value truncated"}
		}
		out[name] = val
	}
	return out, nil
}
