# Hardcover is the source of series data

Series membership, Reading order (including fractional Positions) and Novella/Omnibus flags come from the Hardcover API,
cached in the hub's database and refreshed daily. LazyLibrarian looked like the natural source, since it already pulls
series from Hardcover, but its API cannot list series, their status or stored positions, and its lookups drop
omnibuses and position-0 prequels. Hardcover IDs are also the strongest key for matching Books across Services.
