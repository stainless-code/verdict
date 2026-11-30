---
"@stainless-code/verdict": patch
---

`verdict loop` and other commands with a time limit no longer wait about a second after each command finishes. A command that has already exited when its time limit lands, leaving no process running, is no longer reported as timed out; processes left running are reported as before. Canceling a command, or reaching its time limit, after its main process has exited also ends the processes it left running. `verdict doctor` drops its `ps` row, and `verdict verify` drops its `no ps(1)` warning: time limits do not depend on `ps`.
