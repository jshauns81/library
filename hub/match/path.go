package match

import (
	"slices"
	"strings"
)

// PathIndex matches a transfer path's title and unordered author words.
// A surname-only folder requires a unique Book with the same title.
type PathIndex[K comparable] struct {
	names map[titleAuthor]map[K]bool
}

func NewPathIndex[K comparable]() *PathIndex[K] {
	return &PathIndex[K]{names: make(map[titleAuthor]map[K]bool)}
}

func (x *PathIndex[K]) Add(id K, title string, authors []string) {
	title = titleKey(title)
	if title == "" {
		return
	}
	for _, raw := range authors {
		author := authorKey(raw)
		if author.last == "" {
			continue
		}
		add(x.names, titleAuthor{title, author.last}, id)
		if author.full != "" {
			add(x.names, titleAuthor{title, pathAuthorKey(author)}, id)
		}
	}
}

func (x *PathIndex[K]) Find(title, author string) (id K) {
	ids := x.names[titleAuthor{titleKey(title), pathAuthorKey(authorKey(author))}]
	if len(ids) == 1 {
		for id := range ids {
			return id
		}
	}
	return id
}

func pathAuthorKey(author nameKey) string {
	if author.full == "" {
		return author.last
	}
	words := strings.Fields(author.full)
	slices.Sort(words)
	return strings.Join(words, " ")
}
