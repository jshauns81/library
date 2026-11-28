package app

import (
	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

type matchIndex = *match.Index[int]

func indexSeries(series []store.CachedSeries) matchIndex {
	index := match.NewIndex[int]()
	for _, entry := range series {
		for _, member := range entry.Books {
			book := member.Book
			keys := match.Identity{HardcoverID: book.ID, Title: book.Title,
				Authors: memberAuthors(member, entry.SeriesInfo)}
			for _, edition := range book.Editions {
				keys.ISBNs = append(keys.ISBNs, edition.ISBN10, edition.ISBN13)
				keys.ASINs = append(keys.ASINs, edition.ASIN)
			}
			index.Add(book.ID, keys)
		}
	}
	return index
}

func memberAuthors(member adapters.SeriesBook, series adapters.SeriesInfo) []string {
	var authors []string
	for _, contribution := range member.Book.Contributions {
		if name := contribution.Author.Name; name != "" {
			authors = append(authors, name)
		}
	}
	if len(authors) == 0 && series.Author.Name != "" {
		authors = append(authors, series.Author.Name)
	}
	return authors
}
