# Where "Read" comes from

A Book is Read for a Reader when Audiobookshelf marks it finished for them (read with an admin token), when BookBridge
reports it finished on their e-reader, or when they Mark it as read in the hub. Grimmory was the obvious source for
ebooks, but it only exposes read status to the signed-in reader, so a service account cannot read anyone else's.
Hub polling of BookBridge must mark its requests as internal so it never alters BookBridge's own sync state.
