# Go standard library, no frontend build

The hub is a single Go binary using the standard library HTTP server, `html/template`, a small amount of hand-written
JavaScript and pure-Go SQLite, with every asset embedded via `go:embed`. Node and Rust were considered; Go gave the
smallest dependency surface, a static distroless image and fast CI. There is deliberately no frontend framework or
build step: the page is a few server-rendered sections, and a toolchain would bring back the upkeep the choice avoids.
