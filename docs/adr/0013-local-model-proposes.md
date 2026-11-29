# A local model proposes Matches; it acts alone only when hard evidence agrees

Matches the rules cannot settle go to an optional local model, reached through `OLLAMA_URL` and `OLLAMA_MODEL`. It
ranks a shortlist found by embeddings and returns a Proposal with its reasons. The hub applies a Proposal without
asking only when the model's choice and the hard evidence (author, Series Position, plausible length) agree. Otherwise
it asks the Reader. Only Book data is sent to the model, never Reader names or progress, and the hub calls no cloud
model at runtime. Rule changes are made in development sessions from the exported Proposal log. Asking the Reader every
time was safer, but it turned a reading dashboard into a review queue. Applying model answers unchecked was quieter, but
it would be wrong without anyone noticing. When the model host is off, work waits and retries; the Reader is asked only
after a day without it.
