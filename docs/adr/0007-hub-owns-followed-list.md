# The hub keeps its own Followed series list

Followed series are stored in the hub, separate from LazyLibrarian's "Active" series setting that drives downloading.
Reusing LazyLibrarian's setting was the first choice, but its API can neither list nor change series status, so the two
lists cannot be kept in step automatically. Admins follow in the hub and set downloading in LazyLibrarian.
