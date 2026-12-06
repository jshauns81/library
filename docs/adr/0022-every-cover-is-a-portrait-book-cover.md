# Every cover is a portrait Book cover

The bookcase shows one cover shape, two wide by three tall, for every Book in either Format. A cover comes from
Grimmory, then BL Catalog, then Hardcover, and an image wider than four to five is treated as no cover at all.
Audiobookshelf is never asked: its covers are square audiobook covers. A Book held only as an audiobook borrows the
cover of the ebook with the same title and author, then falls back to the other sources. When no source has a
portrait cover the page draws its own.

Covers are kept beside the database in a folder of their own, `covers-2`. The folder an earlier release filled also
held square covers; it is left in place and never read.

A cover that could not be looked up is not a cover that does not exist. When every fetch is busy or a source does
not answer, the hub replies "not yet" and keeps nothing, the page asks again a few times, and the log names the
reason. Only a lookup that every source answered with "none" is remembered as missing, for six hours.

## Considered options

- **Crop a square audiobook cover to portrait.** It cuts the title or the art on most covers.
- **Letterbox a square cover inside the portrait shape.** Shelves then mix full covers with small squares on bars.
- **Measure each image in the page and size the Book to it.** Shelves moved as covers loaded, and one square cover
  broke the row. The shape is now fixed in the stylesheet and checked by the hub before a cover is kept.

## Consequences

- An audiobook with no ebook, no BL Catalog work and no Hardcover cover shows a drawn cover.
- A cover changed in Grimmory does not replace one the hub already keeps. Refreshing kept covers is separate work.
