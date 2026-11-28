# Merge by fast-forwarding main

Pull requests are rebased onto `main` and merged by fast-forwarding `main` from the command line, and the repository
allows only rebase merges. GitHub's web merge records the merging account's profile name as committer, which would put
a personal name into public history. Releases are annotated `vX.Y.Z` tags created in UTC with the neutral identity.
