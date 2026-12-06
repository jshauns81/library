# Domain docs

How the engineering skills use this repository's domain documentation. The layout is single-context: one
`GLOSSARY.md` and one `docs/adr/` at the root.

## Before exploring, read these

- **`GLOSSARY.md`**: the project's language.
- **`docs/adr/`**: the decision records that touch the area you are about to work in.

## Use the glossary's vocabulary

When your output names a domain concept (an issue title, a proposal, a hypothesis, a test name), use the term as
`GLOSSARY.md` defines it, and stay clear of the alternatives it lists under _Avoid_.

A concept the glossary lacks is a signal: either you are inventing language the project does not use, or there is a
real gap to note for `/domain-modeling`.

## Flag ADR conflicts

If your output contradicts an existing ADR, say so explicitly:

> _Contradicts ADR 0007 (the hub keeps its own Followed series list), but worth reopening because…_
