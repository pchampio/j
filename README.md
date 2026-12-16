# j

j changes to a directory that you used recently. It is one static binary with fzf inside.

```
j [<query>]        jump to a recent directory
j .. [<query>]     jump to a parent directory
j . [<query>]      jump to a subdirectory
j --purge          remove the directories that do not exist from the history
```

If only one directory matches the query, j goes there without a picker.

## Install

Download the archive for your system from the releases page, and put `j` on your `PATH`. Then add this line to `~/.zshrc`:

```zsh
eval "$(j init zsh)"
```

To build it from source, run `go build` (Go 1.23 or later).

## How it works

The zsh hook appends the new directory to the history file on each `cd`. The hook uses a zsh builtin, so no process starts.

When you run `j`, the binary does these steps:

1. It reads the history file and keeps the newest line of each directory.
2. It does a check, in parallel, that each directory exists.
3. It sends the directories to the embedded fzf in recency order, while the check continues.
4. If the file has many duplicate lines or too many directories, it writes a compact copy.

A directory on a network mount that does not answer in 300 ms stays in the list without a check.

At the first `j init zsh`, j imports the history of the zsh `cdr` function (`~/.chpwd-recent-dirs`), if it exists.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `J_DATA` | `${XDG_DATA_HOME:-~/.local/share}/j/dirs` | The history file. |
| `J_MAX` | `10000` | The number of directories that j keeps. |
| `J_IMPORT` | `~/.chpwd-recent-dirs` | The `cdr` file to import. |
| `J_FZF_OPTS` | | More fzf options. `FZF_DEFAULT_OPTS` applies too. |

If the zsh functions `j-before-pick` and `j-after-pick` exist, `j` runs them before and after the picker.

## Release

Push a tag `v*`. The GitHub workflow builds the Linux and macOS binaries (amd64 and arm64) and publishes them as a release.
