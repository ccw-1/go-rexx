#include "textflag.h"

TEXT ·svc8(SB), NOSPLIT|NOFRAME, $0
	MOVD r0+0(FP), R0
	MOVD r1+8(FP), R1
	MOVD R15, R2
	BYTE $0x0A
	BYTE $0x08
	MOVD R15, R3
	MOVD R2, R15
	MOVD R0, rr0+16(FP)
	MOVD R1, rr1+24(FP)
	MOVD R3, rr15+32(FP)
	RET

TEXT ·svc9(SB), NOSPLIT|NOFRAME, $0
	MOVD name+0(FP), R0
	MOVD R15, R2
	BYTE $0x0A
	BYTE $0x09
	MOVD R15, R3
	MOVD R2, R15
	MOVD R3, r15+8(FP)
	RET

TEXT ·call31raw(SB), NOSPLIT|NOFRAME, $0
	// Save the Go state in the per-call 31-bit DSA, not in package globals.
	// DSA layout: 0..71 standard save area, 72..131 high halves of R14..R12,
	// 144 old g (R13), 152 old R14, 160 old R15, 168 return code.
	MOVD dsa+24(FP), R7
	MOVD g, 144(R7)
	MOVD R14, 152(R7)
	MOVD R15, 160(R7)
	MOVD r0+8(FP), R0
	MOVD r1+16(FP), R1
	MOVD entry+0(FP), R6
	MOVD R7, g
	MOVD R6, R15
	BYTE $0xEB; BYTE $0xEC; BYTE $0xD0; BYTE $0x48; BYTE $0x00; BYTE $0x26
	BYTE $0x01; BYTE $0x0D
	BYTE $0x0D; BYTE $0xEF
	BYTE $0x01; BYTE $0x0E
	BYTE $0xEB; BYTE $0xEC; BYTE $0xD0; BYTE $0x48; BYTE $0x00; BYTE $0x96
	MOVD R15, 168(g)
	MOVD 160(g), R15
	MOVD 152(g), R14
	MOVD 168(g), R7
	MOVD R7, rc+32(FP)
	MOVD 144(g), R7
	MOVD R7, g
	RET
