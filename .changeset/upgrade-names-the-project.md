---
"@stainless-code/verdict": patch
---

`verdict upgrade` and `verdict uninstall` print a command that fits the install. In a project they name the folder whose `package.json` names verdict, workspaces included, and use the project's own package manager; before, they named a folder inside the installed package, where the command changed nothing. For a global install under nvm, fnm, mise, asdf, volta or a prefix of your own, they print the global command for exactly that folder. When no manifest says who installed verdict, they say so and print no command. On Windows the lines fit both `cmd.exe` and PowerShell: for a project they name the folder first and then the command to run there.
