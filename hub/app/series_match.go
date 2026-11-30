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
			book := seriesCatalogBook(member, entry.SeriesInfo)
			identity := book.Identity()
			identity.Series = entry.Name
			index.Add(book.HardcoverID, identity)
		}
	}
	return index
}

func seriesCatalogBook(member adapters.SeriesBook, series adapters.SeriesInfo) adapters.CatalogBook {
	book := adapters.CatalogBook{HardcoverID: member.Book.ID, Title: member.Book.Title, Authors: memberAuthors(member, series)}
	for _, edition := range member.Book.Editions {
		book.ISBNs = append(book.ISBNs, edition.ISBN10, edition.ISBN13)
		book.ASINs = append(book.ASINs, edition.ASIN)
	}
	return book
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
