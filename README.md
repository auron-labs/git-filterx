# git-filter

Removes every trace of a configured set of paths from a git repository, in place, with a verified backup taken first. Invoke as `git-filter` or `git filter`.

## Configuration

Config file: `$XDG_CONFIG_HOME/git-filter/config.toml` (default `~/.config`). `git filter config init` writes a starter file; `--config` or `GIT_FILTER_CONFIG` selects another.

Precedence, lowest to highest: built-in defaults, config file, `GIT_FILTER_*` environment variables, flags. With no config file the built-in templates are available but none is active.

Paths are selected when they match an active template entry or an `--include` glob and do not match an `--exclude` glob. `--template` replaces the configured default templates. Template entries are RE2 regexes (unanchored), or globs when prefixed with `glob:`, with the same semantics as `--include` (anchored at the repository root; `*` does not cross `/`, `**` does).

`strip_coauthors` lists RE2 regexes matched against the value (`Name <email>`) of each `Co-authored-by:` trailer; matching trailers are removed from every commit message whenever `run` executes, alone or alongside path removal.

`replace_authors` lists tables with `find` (an RE2 regex) and `replace` (its replacement text, where `$1` and `$name` expand to capture groups). Entries apply in order to the `Name <email>` identity of every commit's author and committer whenever `run` executes, alone or alongside path removal; timestamps are kept. Anchor `find` so it does not match its own replacement — a rule that still matches after applying would rewrite on every run and is refused before anything changes. Example: `[[replace_authors]] find = '@old.example.com>' replace = '@new.example.com>'`.

## Limiting the range

`scan`, `run` and `find` look at the whole history by default. `--since <commit|date>` limits them to commits after that commit, or since that date; `--local` limits them to commits no remote-tracking branch contains. Both can be combined. Commits outside the range keep their ids; a selected file they hold is removed by the first rewritten commit after them, and its content stays in the history left alone.

## Conventional commit messages

`git filter conventional` rewrites the subject of every commit that is not already a conventional commit, preserving the body and footers exactly. Merge-commit messages are left alone, though their hashes still change when an ancestor is rewritten. `--dry-run` only lists the rewrites; like `run`, a real run backs up first and honours `--since` and `--local`.

The subject is rewritten by fixed rules, so the same message always gives the same result:

- One to three words before a colon become the scope as a slug: `Docker: add x` becomes `feat(docker): add x`, and `Language packs: fix x` becomes `fix(language-packs): fix x`. A `README:` prefix is always `docs(readme)`.
- A prefix that opens with a verb is part of the sentence, not a scope: `Remove dead code: x` becomes `feat: remove dead code: x`, and `Add: x` becomes `feat: add x`. Prefixes holding an issue reference, such as `Fix #33:`, are kept whole too.
- A near-conventional subject such as `feat:x`, `feat (core): x` or `Bugfix: x` keeps its type and scope.

Otherwise the earliest keyword after the prefix decides the type, then any keyword in the prefix, then `chore`:

| Type | Keywords |
| --- | --- |
| `feat` | add, create, remove, change, replace, new, implement, improve, allow, enable, support |
| `fix` | fix |
| `refactor` | refactor, rename, simplify |
| `revert` | revert |
| `docs` | doc, docs, documentation, readme |
| `ci` | ci, "github actions" |
| `test`, `perf`, `style`, `chore` | the type word itself |

## Finding unwanted files

`git filter find` lists every path in history, including commits only the reflogs reach, that no `find_allow` regex matches, plus every path any template matches (active or not). The default `find_allow` covers common source, documentation and configuration files. Nothing is changed.

## Shell completion

`git filter completion <bash|zsh|fish|powershell>` prints a completion script covering flags and template names.

## Requirements

git is the only runtime dependency. The minimum supported version is git 2.36; Linux and macOS are supported. CI runs `go vet` and `go test -race` on both platforms against the minimum and the latest git release.
