#include "textflag.h"

// sandbox_check is variadic, and arm64 passes a variadic argument on the stack
// where a plain library call leaves it in a register: move the fourth there.
TEXT sandboxCheck<>(SB),NOSPLIT|NOFRAME,$0-0
	SUB	$32, RSP
	MOVD	R30, 16(RSP)
	MOVD	R3, 0(RSP)
	CALL	libc_sandbox_check(SB)
	MOVD	16(RSP), R30
	ADD	$32, RSP
	RET

GLOBL ·sandboxCheckAddr(SB), RODATA, $8
DATA ·sandboxCheckAddr(SB)/8, $sandboxCheck<>(SB)
