---
"@stainless-code/verdict": patch
---

`verdict run` compares every copy with what verdict wrote into it, whatever the size of a file, and ends sooner.

After each agent, `run` names what changed in the agent's copy outside its answer. For that it now reads every file of the copy again, on every system, without a limit on size or number. The first copy, which the copies of the agents are made from, is compared the same way each time it is used, and a difference ends the run before an agent starts.

It is faster all the same: several folders are compared at once, and deleting a copy no longer changes the mode of every file first. A whole `run` with one reviewer that answers at once, on the TypeScript repository (70,190 files), on the machines of GitHub Actions, the middle one of three runs:

|         | 0.12.0     | now        |
| ------- | ---------- | ---------- |
| Linux   | 18.9 s     | 14.5 s     |
| macOS   | 1 min 35 s | 1 min 23 s |
| Windows | 2 min 55 s | 2 min 29 s |

The times vary from run to run and from machine to machine: on macOS from 77 to 86 s now, on Windows from 145 to 157 s.
