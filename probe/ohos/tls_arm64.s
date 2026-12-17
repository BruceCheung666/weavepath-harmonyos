#include "textflag.h"

// Tail calls preserve LR. The native helpers only clobber R0 and flags.
TEXT runtime·load_g(SB),NOSPLIT|NOFRAME,$0
    MOVD ·ohosLoad(SB), R0
    JMP (R0)

TEXT runtime·save_g(SB),NOSPLIT|NOFRAME,$0
    MOVD ·ohosSave(SB), R0
    JMP (R0)
