# Tsunagu contribution workflow

Use this page after following [setup](setup.md). It focuses on the steps for
turning a small, understood change into a pull request.

## Before coding

1. Read the [Tsunagu README](../../README.md) and search existing issues and
   pull requests.
2. For a broad feature or behavior change, open or comment on an issue to
   agree on the approach before starting a large implementation.
3. Identify the owning subsystem from the [architecture map](architecture.md).
4. Check whether Moku or the sandbox protocol also needs to change.

Tsunagu currently has no repository-specific issue template, pull request
template, branch naming rule, or commit-message format documented. Treat the
steps here as practical guidance, not extra project policy.

## Fork and branch

Replace `YOUR-NAME` with your GitHub account name:

```sh
git clone https://github.com/YOUR-NAME/Tsunagu.git
cd Tsunagu
git remote add upstream https://github.com/moku-project/Tsunagu.git
git switch -c fix/short-description
```

Keep the change focused. Avoid committing local database files, downloaded
extension jars, compiled binaries, Gradle output, or generated files that
should be produced from source definitions.

## Pull request checklist

- [ ] Explain the user-visible or internal problem being fixed.
- [ ] Keep schema, database, or protocol source and generated outputs aligned.
- [ ] Add/update tests for the behavior.
- [ ] Run the relevant checks from [Testing](testing.md).
- [ ] Mention manual checks and any platform limitations.
- [ ] Link related Moku or Tsunagu pull requests.

The PR description should state what changed, why it changed, how it was
verified, and any compatibility or migration implications. Include the
failing test or command context if something could not be run; do not describe
unrun checks as passing.

## Pause and resume

Before stopping, run `git status --short` and note your branch, changed files,
last passing check, and next small action in your issue or task notes. When you
return, check status first and resume from that checkpoint.
