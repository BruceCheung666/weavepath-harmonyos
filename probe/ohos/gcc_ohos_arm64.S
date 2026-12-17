// ARM64 TLSDESC uses x0 as input/output, preserving the other registers.
// Go reserves x28 for g. Keep the TLS cell private to this shared object.
.section .tbss,"awT",@nobits
.p2align 3
.type harmony_g,%tls_object
harmony_g:
    .zero 8
.size harmony_g,8

.text
.macro access_g name, op
.global \name
.hidden \name
.type \name,%function
\name:
    hint #34
    // Go ARM64 callers keep saved x29 at [sp, #-8]. Leave that slot untouched.
    stp x1, x30, [sp, #-32]!
    adrp x0, :tlsdesc:harmony_g
    ldr x1, [x0, #:tlsdesc_lo12:harmony_g]
    add x0, x0, #:tlsdesc_lo12:harmony_g
    .tlsdesccall harmony_g
    blr x1
    mrs x1, tpidr_el0
    \op x28, [x1, x0]
    ldp x1, x30, [sp], #32
    ret
.size \name, .-\name
.endm
access_g ohos_load_g, ldr
access_g ohos_save_g, str
.section .note.GNU-stack,"",%progbits
