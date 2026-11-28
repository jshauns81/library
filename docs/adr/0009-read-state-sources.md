# Where "Read" comes from

A Book is Read for a Reader when Audiobookshelf marks it finished for them (read with an admin token), when BookBridge
reports it finished on their e-reader, or when they Mark it as read in the hub. Grimmory was the obvious source for
ebooks, but it only exposes read status to the signed-in reader, so a service account cannot read anyone else's.
The hub reads BookBridge positions from its dashboard feed through remote auth as the Reader because the e-reader
sync endpoints change BookBridge's own sync bookkeeping (rewind protection, manifest building) for real devices.
