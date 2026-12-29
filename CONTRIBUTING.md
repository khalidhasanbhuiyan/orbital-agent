# Contributing

Orbital is mostly a one-person project, so bug reports help more than
anything. If something breaks, open an issue with your Windows version,
what you asked Orbital to do, and what happened instead. A screenshot
saves a lot of guessing.

Feature ideas are welcome too. Tell me the task you want Orbital to
handle, not just the button you want added.

For code: fork, make your change, run `go vet ./...` and
`go test ./...`, then open a pull request. English/Bangla wording
fixes are also welcome.

A few things I try to keep:

- Keep it light. If your change adds animation or effects, check it
  doesn't eat RAM. That has bitten me before.
- Please don't add buttons that don't do anything yet. I have removed
  a few of those myself.
- Manual work stays visible. The cursor moves, scrolls and searches
  in front of the user instead of doing things invisibly.
- No secrets, tokens or personal data in commits.
