# GitHub-hosted CI only

CI runs only on GitHub-hosted runners with read-only default token permissions and no repository secrets. A
self-hosted runner must never be attached: on a public repository, anyone's pull request would execute on household
hardware. Releases publish to GitHub Container Registry with the workflow token, scoped to the tagged release job.
