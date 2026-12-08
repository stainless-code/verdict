#include "textflag.h"

// amd64 passes a variadic argument as it passes any other, and the runtime's
// call has already said no vector register holds one.
TEXT sandboxCheck<>(SB),NOSPLIT,$0-0
	JMP	libc_sandbox_check(SB)

GLOBL ·sandboxCheckAddr(SB), RODATA, $8
DATA ·sandboxCheckAddr(SB)/8, $sandboxCheck<>(SB)
