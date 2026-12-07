package adapters

// Placeholder: package D (Read) replaces this file.

// GrimmoryReader calls Grimmory as one Reader, with the login the hub keeps
// sealed for them.
type GrimmoryReader struct {
	client
	username, password string
}

// AsReader returns a client that signs in to the same Grimmory as a Reader.
func (g *Grimmory) AsReader(username, password string) *GrimmoryReader {
	return &GrimmoryReader{client: g.client, username: username, password: password}
}
