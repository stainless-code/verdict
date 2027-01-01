#include "textflag.h"

TEXT getattrlist<>(SB),NOSPLIT,$0-0
	JMP	libc_getattrlist(SB)

GLOBL ·getattrlistAddr(SB), RODATA, $8
DATA ·getattrlistAddr(SB)/8, $getattrlist<>(SB)

TEXT uidToUUID<>(SB),NOSPLIT,$0-0
	JMP	libc_mbr_uid_to_uuid(SB)

GLOBL ·uidToUUIDAddr(SB), RODATA, $8
DATA ·uidToUUIDAddr(SB)/8, $uidToUUID<>(SB)

TEXT clonefile<>(SB),NOSPLIT,$0-0
	JMP	libc_clonefile(SB)

GLOBL ·clonefileAddr(SB), RODATA, $8
DATA ·clonefileAddr(SB)/8, $clonefile<>(SB)
