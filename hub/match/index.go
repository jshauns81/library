// Package match resolves Book identities shared by catalogues and Journey observers.
package match

type Identity struct {
	Title        string
	Authors      []string
	HardcoverID  int
	ISBNs, ASINs []string
}

const (
	Hardcover   = "hardcover_id"
	Edition     = "isbn_asin"
	TitleAuthor = "title_author"

	Ambiguous = "ambiguous"
	Conflict  = "failed"
)

type strength int

const (
	surnameScore strength = iota + 1
	fullNameScore
	editionScore
	hardcoverScore
)

// ProvenanceRank orders stored Matches. Older records use the same provenance
// for full-name and surname Matches.
func ProvenanceRank(provenance string) int {
	switch provenance {
	case Hardcover:
		return int(hardcoverScore)
	case Edition:
		return int(editionScore)
	case TitleAuthor:
		return int(fullNameScore)
	}
	return 0
}

type titleAuthor struct {
	title, author string
}

type Index[K comparable] struct {
	books       map[K]int
	hardcover   map[int]map[K]bool
	editions    map[string]map[K]bool
	fullNames   map[titleAuthor]map[K]bool
	shortNames  map[titleAuthor]map[K]bool
	surnames    map[titleAuthor]map[K]bool
	authorLasts map[string]bool
}

func NewIndex[K comparable]() *Index[K] {
	return &Index[K]{
		books: make(map[K]int), hardcover: make(map[int]map[K]bool), editions: make(map[string]map[K]bool),
		fullNames: make(map[titleAuthor]map[K]bool), shortNames: make(map[titleAuthor]map[K]bool),
		surnames: make(map[titleAuthor]map[K]bool), authorLasts: make(map[string]bool),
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
	for _, author := range book.Authors {
		name := authorKey(author)
		if name.last == "" {
			continue
		}
		x.authorLasts[name.last] = true
		if title == "" {
			continue
		}
		key := titleAuthor{title, name.last}
		add(x.surnames, key, id)
		if name.full == "" {
			add(x.shortNames, key, id)
		} else {
			add(x.fullNames, titleAuthor{title, name.full}, id)
		}
	}
}

func (x *Index[K]) Contains(id K) bool {
	_, found := x.books[id]
	return found
}

func (x *Index[K]) Len() int { return len(x.books) }

func (x *Index[K]) IncludesAuthor(author string) bool { return x.authorLasts[authorKey(author).last] }

type Decision[K comparable] struct {
	ID         K
	Provenance string
	Candidates map[K]bool
	Issue      string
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
		consider := func(ids map[K]bool, score strength) {
			for id := range ids {
				if known := x.books[id]; known > 0 && book.HardcoverID > 0 && known != book.HardcoverID {
					conflicts.add(id, score)
					disqualified[id] = true
				} else {
					scores[id] = max(scores[id], score)
				}
			}
		}
		hardcover := x.hardcover[book.HardcoverID]
		consider(hardcover, hardcoverScore)
		editionFound := false
		book.editionKeys(func(key string) {
			ids := x.editions[key]
			editionFound = editionFound || len(ids) > 0
			consider(ids, editionScore)
		})
		title := titleKey(book.Title)
		if title == "" || len(hardcover) > 0 || editionFound {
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
			return Decision[K]{Candidates: conflicts.ids, Issue: Conflict}
		}
	case 1:
		for id := range matched.ids {
			provenance := TitleAuthor
			switch matched.score {
			case hardcoverScore:
				provenance = Hardcover
			case editionScore:
				provenance = Edition
			}
			return Decision[K]{ID: id, Provenance: provenance}
		}
	default:
		return Decision[K]{Candidates: matched.ids, Issue: Ambiguous}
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
