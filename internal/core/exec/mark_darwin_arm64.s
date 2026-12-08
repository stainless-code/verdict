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

TEXT procPidinfo<>(SB),NOSPLIT,$0-0
	JMP	libc_proc_pidinfo(SB)

GLOBL ·procPidinfoAddr(SB), RODATA, $8
DATA ·procPidinfoAddr(SB)/8, $procPidinfo<>(SB)

TEXT procListpids<>(SB),NOSPLIT,$0-0
	JMP	libc_proc_listpids(SB)

GLOBL ·procListpidsAddr(SB), RODATA, $8
DATA ·procListpidsAddr(SB)/8, $procListpids<>(SB)

TEXT procSignal<>(SB),NOSPLIT,$0-0
	JMP	libc_proc_signal_with_audittoken(SB)

GLOBL ·procSignalAddr(SB), RODATA, $8
DATA ·procSignalAddr(SB)/8, $procSignal<>(SB)

TEXT sysctl<>(SB),NOSPLIT,$0-0
	JMP	libc_sysctl(SB)

GLOBL ·sysctlAddr(SB), RODATA, $8
DATA ·sysctlAddr(SB)/8, $sysctl<>(SB)

TEXT procRusage<>(SB),NOSPLIT,$0-0
	JMP	libc_proc_pid_rusage(SB)

GLOBL ·procRusageAddr(SB), RODATA, $8
DATA ·procRusageAddr(SB)/8, $procRusage<>(SB)
