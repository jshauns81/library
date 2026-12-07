package store

import (
	"path/filepath"
	"testing"
)

func TestJacketsAreKeptUnderTheRuleThatReadThem(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	first := Jacket{Ground: "#101418", Lettering: "#f0a020"}
	for id, jacket := range map[string]Jacket{"h101": first, "cgrimmory:7": {}} {
		if err := db.SaveJacket(t.Context(), id, jacket, 1); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := db.Jackets(t.Context(), 1)
	if err != nil || len(kept) != 2 || kept["h101"] != first {
		t.Fatalf("jackets = %+v, %v", kept, err)
	}
	if empty, read := kept["cgrimmory:7"]; !read || empty != (Jacket{}) {
		t.Errorf("a cover that gave nothing = %+v, read %v", empty, read)
	}
	// A new rule sees none of the old colours, and replaces them as it reads.
	if stale, err := db.Jackets(t.Context(), 2); err != nil || len(stale) != 0 {
		t.Fatalf("jackets under a new rule = %+v, %v", stale, err)
	}
	again := Jacket{Ground: "#f0e9db", Lettering: "#201717"}
	if err := db.SaveJacket(t.Context(), "h101", again, 2); err != nil {
		t.Fatal(err)
	}
	if kept, err := db.Jackets(t.Context(), 2); err != nil || len(kept) != 1 || kept["h101"] != again {
		t.Fatalf("jackets = %+v, %v", kept, err)
	}
	if old, err := db.Jackets(t.Context(), 1); err != nil || len(old) != 1 {
		t.Fatalf("old rule = %+v, %v", old, err)
	}
}
