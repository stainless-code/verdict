# What the sandbox cannot hide

Verdict runs a review, and `verify --sandbox`, in a sandbox of your operating
system. Three messages of Verdict lead here. Each names something the sandbox
of your machine cannot do by itself, and this page says what helps.

## macOS: other processes' environments

On macOS a program in the sandbox can still read the environment variables of
your other programs: your editor, `node`, `python`, an agent CLI. No sandbox
rule stops that without breaking the program inside. So a pull request that
talks the agent into running code could read a token from there, and a review has
a network to send it out.

Verdict warns when its own environment carries a variable with a secret-looking
name, such as `GH_TOKEN`. It cannot see what your other programs hold, so no
warning does not mean that there is nothing.

Before you review a pull request you do not trust:

- Unset the variables the warning names, and start your editor and shells
  without tokens in their environment. Tokens in the stores of `gh`, `aws` and
  the like are hidden from the sandbox.
- Or review in a Linux VM. There the sandbox has its own process list and sees
  none of your programs.

## Linux: a sandbox that only removes the network

`verify --sandbox-network-only` is for a host without `bubblewrap`. It takes the
network away and nothing else. The command can still read and change your files,
tokens in them included, reach local services through their sockets, and read the
command lines of your other programs in `/proc`. It cannot read their
environments: it runs in a user namespace of its own, and Linux keeps those from
it.

Before you verify a pull request you do not trust:

- Install `bubblewrap` and use `verdict verify <owner/repo> <pr> --sandbox`. It
  hides your credentials and your other processes too.
- Or run the command in a Linux VM or a throwaway container that holds no
  credentials.

## Linux: what a review on a CI runner needs

A review needs `bubblewrap` and permission to make user namespaces. Ubuntu 24.04,
which `ubuntu-latest` is on GitHub, gives that only to programs whose AppArmor
profile allows it. The files `verdict init --ci` writes and the GitHub action
prepare both. For a runner or a workflow of your own, see
[the review sandbox on a runner](ci-recipe.md#the-review-sandbox-on-a-runner).

Without them the review refuses `review-sandbox-unavailable`
([cause and fix](troubleshooting.md#review-sandbox-unavailable)).
`verdict run --allow-unsandboxed-review` reviews without a sandbox. Use it only
for pull requests you trust.
