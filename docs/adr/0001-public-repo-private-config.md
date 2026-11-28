# Public repository, private configuration

The repository is public so CI runs free on GitHub-hosted runners. Every environment-specific value (hostnames, URLs,
network addresses, the real `services.json`, credentials) lives only in the deployment environment; the repository
carries `.env.example` and `services.example.json` with reserved placeholder names, and test data is synthetic. A
generic leak scan runs in CI, and commits use a neutral author with a no-reply address.

## Consequences

- History was rewritten and the GitHub repository recreated once, before going public, to remove an identifying
  commit author. Retained hosting copies are why identities must never reach a commit in the first place.
