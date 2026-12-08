// Package match resolves Book identities shared by catalogues and Journey observers.
package match

type Identity struct {
	Title, Series string
	Authors       []string
	HardcoverID   int
	ISBNs, ASINs  []string
}

const (
	Hardcover             = "hardcover_id"
	Edition               = "isbn_asin"
	TitleAuthor           = "title_author"
	NormalizedTitleAuthor = "normalized_title_author"
	Confirmed             = "confirmed"
	ModelAccepted         = "model_accepted"
	// AuthorOnly marks a Proposal that rests only on the copy's author: the
	// rules found no candidate, so every Book by that author is offered.
	AuthorOnly = "author_only"

	Ambiguous = "ambiguous"
	Conflict  = "failed"
)

type strength int

const (
	questionScore strength = iota + 1
	normalizedScore
	surnameScore
	fullNameScore
	editionScore
	hardcoverScore
)

// ProvenanceRank orders stored Matches. Older records use the same provenance
// for full-name and surname Matches.
func ProvenanceRank(provenance string) int {
	switch provenance {
	case Confirmed:
		return 6
	case ModelAccepted:
		return 1
	case NormalizedTitleAuthor:
		return 2
	case Hardcover:
		return 5
	case Edition:
		return 4
	case TitleAuthor:
		return 3
	}
	return 0
}

// StrongProvenance reports whether a Match rests on an identifier or a
// Reader's confirmation, not on a title and an author.
func StrongProvenance(provenance string) bool {
	return ProvenanceRank(provenance) >= ProvenanceRank(Edition)
}

type seriesTitleAuthor struct {
	series string
	titleAuthor
}

type titleAuthor struct {
	title, author string
}

type normalizedCandidate[K comparable] struct {
	id         K
	number     string
	standalone bool
}

type Index[K comparable] struct {
	books            map[K]int
	hardcover        map[int]map[K]bool
	editions         map[string]map[K]bool
	fullNames        map[titleAuthor]map[K]bool
	shortNames       map[titleAuthor]map[K]bool
	surnames         map[titleAuthor]map[K]bool
	byAuthor         map[string]map[K]bool
	normalized       map[titleAuthor]map[normalizedCandidate[K]]bool
	seriesNames      map[string]bool
	seriesNormalized map[seriesTitleAuthor]map[normalizedCandidate[K]]bool
}

func NewIndex[K comparable]() *Index[K] {
	return &Index[K]{
		books: make(map[K]int), hardcover: make(map[int]map[K]bool), editions: make(map[string]map[K]bool),
		fullNames: make(map[titleAuthor]map[K]bool), shortNames: make(map[titleAuthor]map[K]bool),
		surnames:    make(map[titleAuthor]map[K]bool),
		byAuthor:    make(map[string]map[K]bool),
		seriesNames: make(map[string]bool), normalized: make(map[titleAuthor]map[normalizedCandidate[K]]bool),
		seriesNormalized: make(map[seriesTitleAuthor]map[normalizedCandidate[K]]bool),
	}
}

func add[K, T comparable](index map[T]map[K]bool, key T, id K) {
	if index[key] == nil {
		index[key] = make(map[K]bool)
	}
	index[key][id] = true
}

// Add may supply several identities for the same Book.
func (x *Index[K]) Add(id K, book Identity) {
	if known := x.books[id]; known != 0 {
		book.HardcoverID = known
	}
	x.books[id] = book.HardcoverID
	if book.HardcoverID > 0 {
		add(x.hardcover, book.HardcoverID, id)
	}
	book.editionKeys(func(key string) { add(x.editions, key, id) })

	title := titleKey(book.Title)
	series := titleKey(book.Series)
	normalized, number := normalizedTitle(book.Title, book.Series)
	for _, author := range book.Authors {
		name := authorKey(author)
		if name.last == "" {
			continue
		}
		add(x.byAuthor, name.last, id)
		if title == "" {
			continue
		}
		key := titleAuthor{title, name.last}
		add(x.surnames, key, id)
		if name.full == "" {
			add(x.shortNames, key, id)
		} else {
			add(x.fullNames, titleAuthor{title, name.full}, id)
			if normalized != "" {
				key := titleAuthor{normalized, name.full}
				candidate := normalizedCandidate[K]{id: id, number: number, standalone: series == ""}
				add(x.normalized, key, candidate)
				if series != "" {
					x.seriesNames[series] = true
					add(x.seriesNormalized, seriesTitleAuthor{series, key}, candidate)
				}
			}
		}
	}
}

func (x *Index[K]) Contains(id K) bool {
	_, found := x.books[id]
	return found
}

func (x *Index[K]) Len() int { return len(x.books) }

func (x *Index[K]) IDs() []K {
	ids := make([]K, 0, len(x.books))
	for id := range x.books {
		ids = append(ids, id)
	}
	return ids
}

func (x *Index[K]) IncludesAuthor(author string) bool {
	return len(x.byAuthor[authorKey(author).last]) != 0
}

// ByAuthor returns every indexed Book whose author shares a surname with one
// of authors. It is evidence for a question, never for a Match.
func (x *Index[K]) ByAuthor(authors ...string) map[K]bool {
	ids := make(map[K]bool)
	for _, author := range authors {
		for id := range x.byAuthor[authorKey(author).last] {
			ids[id] = true
		}
	}
	return ids
}

func provenance(score strength) string {
	switch score {
	case hardcoverScore:
		return Hardcover
	case editionScore:
		return Edition
	case normalizedScore, questionScore:
		return NormalizedTitleAuthor
	default:
		return TitleAuthor
	}
}

type Decision[K comparable] struct {
	ID         K
	Provenance string
	Candidates map[K]bool
	Issue      string
	Evidence   string
}

type evidence[K comparable] struct {
	score strength
	ids   map[K]bool
}

func (e *evidence[K]) add(id K, score strength) {
	if score < e.score {
		return
	}
	if score > e.score {
		e.ids = make(map[K]bool)
		e.score = score
	}
	e.ids[id] = true
}

// Resolve weighs evidence across alternative metadata records. A conflicting
// Hardcover ID can explain a failed Match but can never identify a Book.
func (x *Index[K]) Resolve(alternatives ...Identity) Decision[K] {
	scores := make(map[K]strength)
	disqualified := make(map[K]bool)
	var conflicts evidence[K]
	for _, book := range alternatives {
		considerOne := func(id K, score strength) {
			if known := x.books[id]; known > 0 && book.HardcoverID > 0 && known != book.HardcoverID {
				conflicts.add(id, score)
				disqualified[id] = true
			} else {
				scores[id] = max(scores[id], score)
			}
		}
		consider := func(ids map[K]bool, score strength) {
			for id := range ids {
				considerOne(id, score)
			}
		}
		considerNormalized := func(candidates map[normalizedCandidate[K]]bool, number string) {
			for candidate := range candidates {
				// Unnumbered standalone titles still require an exact title.
				if candidate.standalone && number == "" && candidate.number == "" {
					continue
				}
				score := normalizedScore
				if number != candidate.number {
					score = questionScore
				}
				considerOne(candidate.id, score)
			}
		}
		hardcover := x.hardcover[book.HardcoverID]
		consider(hardcover, hardcoverScore)
		editionFound := false
		book.editionKeys(func(key string) {
			ids := x.editions[key]
			editionFound = editionFound || len(ids) != 0
			consider(ids, editionScore)
		})
		title := titleKey(book.Title)
		if title == "" || len(hardcover) != 0 || editionFound {
			continue
		}
		for _, author := range book.Authors {
			name := authorKey(author)
			key := titleAuthor{title, name.last}
			if name.full == "" {
				consider(x.surnames[key], surnameScore)
			} else {
				consider(x.fullNames[titleAuthor{title, name.full}], fullNameScore)
				consider(x.shortNames[key], surnameScore)
				prefix := TitleSeriesPrefix(book.Title)
				prefixKey := titleKey(prefix)
				series := prefixKey
				if !x.seriesNames[series] {
					series = titleKey(seriesNumber.ReplaceAllString(prefix, ""))
				}
				if x.seriesNames[series] {
					title, number := normalizedTitle(book.Title, prefix)
					key := titleAuthor{title, name.full}
					considerNormalized(x.seriesNormalized[seriesTitleAuthor{series, key}], number)
					// The apparent Series prefix may be the Book's title.
					title, number = normalizedTitle(book.Title, "")
					key = titleAuthor{title, name.full}
					considerNormalized(x.seriesNormalized[seriesTitleAuthor{series, key}], number)
					if prefixKey != title {
						key = titleAuthor{prefixKey, name.full}
						considerNormalized(x.seriesNormalized[seriesTitleAuthor{series, key}], number)
					}
				} else {
					title, number := normalizedTitle(book.Title, book.Series)
					considerNormalized(x.normalized[titleAuthor{title, name.full}], number)
				}
			}
		}
	}

	var matched evidence[K]
	for id, score := range scores {
		// An edition conflict rules out title and author as a fallback,
		// even when that evidence came from a different metadata record.
		if !disqualified[id] && (conflicts.score < editionScore || score >= editionScore) {
			matched.add(id, score)
		}
	}
	switch len(matched.ids) {
	case 0:
		if len(conflicts.ids) > 0 {
			return Decision[K]{Candidates: conflicts.ids, Issue: Conflict, Evidence: provenance(conflicts.score)}
		}
	case 1:
		if matched.score == questionScore {
			return Decision[K]{Candidates: matched.ids, Issue: Ambiguous, Evidence: provenance(matched.score)}
		}
		for id := range matched.ids {
			return Decision[K]{ID: id, Provenance: provenance(matched.score)}
		}
	default:
		return Decision[K]{Candidates: matched.ids, Issue: Ambiguous, Evidence: provenance(matched.score)}
	}
	return Decision[K]{}
}

func (b Identity) editionKeys(emit func(string)) {
	for _, raw := range b.ISBNs {
		if key := isbnKey(raw); key != "" {
			emit(key)
		}
	}
	for _, raw := range b.ASINs {
		if key := asinKey(raw); key != "" {
			emit(key)
		}
	}
}
