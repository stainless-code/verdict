---
"@stainless-code/verdict": patch
---

The TypeScript client (`@stainless-code/verdict/client`) now finds the binary from the installed platform package. Before, it always fell back to `PATH`, so a project-local install with no global `verdict` refused with "no binary … and none on PATH".
