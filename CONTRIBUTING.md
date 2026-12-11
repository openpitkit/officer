# Contributing to Pit Officer

Use [Discussions](https://github.com/openpitkit/officer/discussions) for help,
proposals and questions about integration. For a reproducible defect, open an
[issue](https://github.com/openpitkit/officer/issues) with your version,
environment, expected behavior, actual result and a small example. Use the
execution simulator and invented account data. Keep credentials and trading
records private.

Follow the [code of conduct](CODE_OF_CONDUCT.md). Report vulnerabilities
through the [private security channel](SECURITY.md).

## Submit a change

1. Discuss changes to risk behavior, storage or public interfaces before
   starting. Fork the repository and create a topic branch from `main`.
2. Follow the [build instructions](README.md) and
   [development notes](docs/development.md). Keep the patch focused on one
   behavior. Include a regression test that fails before the fix.
3. For the Go control plane, exercise the affected HTTP or MCP interface and
   the underlying state change, including the refusal path. For the web panel,
   cover the interaction and its error state, update each locale and include
   screenshots with synthetic data. Update the public contract and examples
   when behavior changes.
4. Run `just check` from the repository root. Describe what you tested and
   any checks you could not run in the pull request.
5. Sign off each commit yourself with `git commit -s`. By signing off you
   certify the [Developer Certificate of Origin 1.1](https://developercertificate.org/).
   The pull request check looks for a `Signed-off-by` trailer matching the
   author name and email on each commit, except merge commits and Dependabot
   commits. To correct your own latest commit,
   use `git commit --amend --no-edit -s`.

## Review and decisions

Open the pull request against `main` and link the relevant discussion or
issue. Anyone can review it. Explain trade-offs and provide a way to verify
each reported problem. Address review feedback on the same branch and rerun
the affected checks. Maintainers review behavior, compatibility, tests and
documentation and make the final merge and release decisions. If a design
question remains open, summarize the alternatives in the public discussion
so other contributors can weigh in.
